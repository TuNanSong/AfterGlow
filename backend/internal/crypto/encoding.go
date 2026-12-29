package crypto

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	ClaimKeyPrefix    = "AGCK1"
	RecoveryPrefix    = "AGRC1"

	maxCanonicalDepth = 16
	maxCanonicalKeys  = 64
)

var (
	ErrInvalidBase64URL  = errors.New("crypto: invalid unpadded base64url")
	ErrUnsupportedFloat  = errors.New("crypto: floating point numbers are forbidden in canonical JSON")
	ErrInvalidChecksum   = errors.New("crypto: checksum verification failed")
	ErrInvalidEncodedKey = errors.New("crypto: invalid encoded key format")
	ErrIntegerOutOfRange = errors.New("crypto: integer out of safe JSON range")
	ErrInvalidUTF8       = errors.New("crypto: string contains invalid UTF-8")
	ErrNonASCIIObjectKey = errors.New("crypto: canonical JSON object keys must be printable ASCII")
	ErrCanonicalLimit    = errors.New("crypto: canonical JSON exceeded nesting or key count limit")
	ErrFieldTooLarge     = errors.New("crypto: field length exceeds uint32 limit")
)

var crockfordDecodeMap = func() [128]int8 {
	var m [128]int8
	for i := range m {
		m[i] = -1
	}
	for i := 0; i < len(crockfordAlphabet); i++ {
		c := crockfordAlphabet[i]
		m[c] = int8(i)
		if c >= 'A' && c <= 'Z' {
			m[c-'A'+'a'] = int8(i)
		}
	}
	// Crockford human-typo normalization: I/i/L/l -> 1, O/o -> 0
	m['I'], m['i'], m['L'], m['l'] = 1, 1, 1, 1
	m['O'], m['o'] = 0, 0
	return m
}()

// EncodeBase64URL encodes bytes using unpadded RFC 4648 Section 5 Base64URL.
func EncodeBase64URL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeBase64URL strictly decodes unpadded Base64URL and rejects padding or non-canonical trailing bits.
func DecodeBase64URL(s string) ([]byte, error) {
	if strings.ContainsAny(s, "=+/ \t\r\n") {
		return nil, ErrInvalidBase64URL
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidBase64URL, err)
	}
	return b, nil
}

// LenPrefixChecked concatenates fields with 4-byte big-endian length prefixes, rejecting any part > math.MaxUint32.
func LenPrefixChecked(parts ...[]byte) ([]byte, error) {
	total := 0
	for _, p := range parts {
		if uint64(len(p)) > math.MaxUint32 {
			return nil, ErrFieldTooLarge
		}
		total += 4 + len(p)
	}
	out := make([]byte, 0, total)
	var lenBuf [4]byte
	for _, p := range parts {
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(p)))
		out = append(out, lenBuf[:]...)
		out = append(out, p...)
	}
	return out, nil
}

// LenPrefix concatenates short metadata fields with 4-byte big-endian length prefixes.
func LenPrefix(parts ...[]byte) []byte {
	out, err := LenPrefixChecked(parts...)
	if err != nil {
		panic(err)
	}
	return out
}

// MarshalCanonicalJSON serializes a value into deterministic Canonical JSON (RFC 8785 JCS subset):
// - Validates all Go strings contain valid UTF-8 BEFORE json.Marshal (prevents silent U+FFFD replacement)
// - Object keys must be ASCII and sorted in byte order (identical across Go UTF-8 and JS UTF-16)
// - Strings use exact RFC 8785 escaping (does NOT escape U+2028/U+2029 or < > &)
// - Floating point numbers explicitly rejected; integers must fit JS Number.MAX_SAFE_INTEGER
func MarshalCanonicalJSON(v any) ([]byte, error) {
	if err := validateUTF8Recursive(reflect.ValueOf(v), 0); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("crypto: json marshal failed: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("crypto: json decode failed: %w", err)
	}
	var buf bytes.Buffer
	if err := writeCanonicalValue(&buf, parsed, 0); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func validateUTF8Recursive(rv reflect.Value, depth int) error {
	if depth > maxCanonicalDepth {
		return ErrCanonicalLimit
	}
	if !rv.IsValid() {
		return nil
	}
	switch rv.Kind() {
	case reflect.Interface, reflect.Pointer:
		if rv.IsNil() {
			return nil
		}
		return validateUTF8Recursive(rv.Elem(), depth+1)
	case reflect.String:
		if !utf8.ValidString(rv.String()) {
			return ErrInvalidUTF8
		}
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return nil // byte slices are base64-encoded by json.Marshal
		}
		for i := 0; i < rv.Len(); i++ {
			if err := validateUTF8Recursive(rv.Index(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.Map:
		iter := rv.MapRange()
		for iter.Next() {
			if err := validateUTF8Recursive(iter.Key(), depth+1); err != nil {
				return err
			}
			if err := validateUTF8Recursive(iter.Value(), depth+1); err != nil {
				return err
			}
		}
	case reflect.Struct:
		for i := 0; i < rv.NumField(); i++ {
			if !rv.Type().Field(i).IsExported() {
				continue
			}
			if err := validateUTF8Recursive(rv.Field(i), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeCanonicalValue(buf *bytes.Buffer, v any, depth int) error {
	if depth > maxCanonicalDepth {
		return ErrCanonicalLimit
	}
	switch val := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if val {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		return writeCanonicalString(buf, val)
	case json.Number:
		s := val.String()
		if strings.ContainsAny(s, ".eE") {
			return fmt.Errorf("%w: %s", ErrUnsupportedFloat, s)
		}
		n, err := val.Int64()
		if err != nil {
			return fmt.Errorf("%w: %s", ErrIntegerOutOfRange, s)
		}
		const maxSafeInt = int64(1<<53 - 1)
		if n > maxSafeInt || n < -maxSafeInt {
			return fmt.Errorf("%w: %d", ErrIntegerOutOfRange, n)
		}
		buf.WriteString(fmt.Sprintf("%d", n))
	case []any:
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalValue(buf, elem, depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		if len(val) > maxCanonicalKeys {
			return ErrCanonicalLimit
		}
		keys := make([]string, 0, len(val))
		for k := range val {
			if !isPrintableASCII(k) {
				return fmt.Errorf("%w: %q", ErrNonASCIIObjectKey, k)
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeCanonicalValue(buf, val[k], depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("crypto: unsupported canonical JSON type %T", v)
	}
	return nil
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// writeCanonicalString implements exact RFC 8785 / ES2019 JSON.stringify string escaping:
// only quotes, backslashes, and C0 control chars (< 0x20) are escaped.
// U+2028 and U+2029 are emitted verbatim as UTF-8 bytes to match JavaScript JSON.stringify.
func writeCanonicalString(buf *bytes.Buffer, s string) error {
	if !utf8.ValidString(s) {
		return ErrInvalidUTF8
	}
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
	return nil
}

// CRC16CCITT computes CRC-16/CCITT-FALSE (poly 0x1021, init 0xFFFF, no reflection, no final XOR).
func CRC16CCITT(data []byte) uint16 {
	var crc uint16 = 0xFFFF
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if (crc & 0x8000) != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func normalizePaperPrefix(prefix string) (string, error) {
	if prefix == "" || len(prefix) > 16 {
		return "", fmt.Errorf("%w: invalid prefix", ErrInvalidEncodedKey)
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlphaNum {
			return "", fmt.Errorf("%w: prefix must be ASCII alphanumeric", ErrInvalidEncodedKey)
		}
	}
	return strings.ToUpper(prefix), nil
}

// EncodePaperKey encodes a 32-byte key into Crockford Base32 with 2-byte CRC-16/CCITT-FALSE
// over ASCII(UPPER(prefix) + ":") || key, grouped by 5 characters (e.g. "AGCK1-XXXXX-...").
func EncodePaperKey(prefix string, key []byte) (string, error) {
	if len(key) != 32 {
		return "", fmt.Errorf("%w: expected 32 bytes, got %d", ErrInvalidEncodedKey, len(key))
	}
	normPrefix, err := normalizePaperPrefix(prefix)
	if err != nil {
		return "", err
	}
	payload := make([]byte, 34)
	copy(payload[:32], key)

	crcInput := make([]byte, 0, len(normPrefix)+1+32)
	crcInput = append(crcInput, []byte(normPrefix)...)
	crcInput = append(crcInput, ':')
	crcInput = append(crcInput, key...)
	crc := CRC16CCITT(crcInput)
	binary.BigEndian.PutUint16(payload[32:], crc)

	// Encode 34 bytes (272 bits) into 55 base32 chars (55 * 5 = 275 bits; last 3 bits are zero-padded).
	var encoded strings.Builder
	encoded.Grow(55)
	var acc uint32
	var bits uint
	for _, b := range payload {
		acc = (acc << 8) | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			idx := (acc >> bits) & 0x1F
			encoded.WriteByte(crockfordAlphabet[idx])
		}
	}
	if bits > 0 {
		idx := (acc << (5 - bits)) & 0x1F
		encoded.WriteByte(crockfordAlphabet[idx])
	}

	raw := encoded.String()
	var grouped strings.Builder
	grouped.WriteString(normPrefix)
	for i := 0; i < len(raw); i += 5 {
		grouped.WriteByte('-')
		end := i + 5
		if end > len(raw) {
			end = len(raw)
		}
		grouped.WriteString(raw[i:end])
	}
	return grouped.String(), nil
}

// DecodePaperKey decodes a grouped Crockford Base32 paper key, enforcing ASCII-only input,
// normalized prefix match, zero trailing padding bits, and CRC-16/CCITT-FALSE verification.
func DecodePaperKey(expectedPrefix string, formatted string) ([]byte, error) {
	normPrefix, err := normalizePaperPrefix(expectedPrefix)
	if err != nil {
		return nil, err
	}
	cleaned := strings.TrimSpace(formatted)
	// Reject any non-ASCII code points BEFORE upper-casing (prevents Unicode folding like 'ﬁ'->'FI').
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] >= 128 {
			return nil, fmt.Errorf("%w: non-ASCII character at byte %d", ErrInvalidEncodedKey, i)
		}
	}
	upper := strings.ToUpper(cleaned)
	expectedHead := normPrefix + "-"
	if !strings.HasPrefix(upper, expectedHead) {
		return nil, fmt.Errorf("%w: expected prefix %s", ErrInvalidEncodedKey, normPrefix)
	}
	body := upper[len(expectedHead):]
	symbols := make([]byte, 0, 55)
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c == '-' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		v := crockfordDecodeMap[c]
		if v < 0 {
			return nil, fmt.Errorf("%w: invalid character %q", ErrInvalidEncodedKey, c)
		}
		symbols = append(symbols, byte(v))
	}
	if len(symbols) != 55 {
		return nil, fmt.Errorf("%w: expected 55 base32 chars, got %d", ErrInvalidEncodedKey, len(symbols))
	}
	if (symbols[54] & 0x07) != 0 {
		return nil, fmt.Errorf("%w: non-zero padding bits", ErrInvalidEncodedKey)
	}

	out := make([]byte, 0, 34)
	var acc uint32
	var bits uint
	for _, s := range symbols {
		acc = (acc << 5) | uint32(s)
		bits += 5
		if bits >= 8 {
			bits -= 8
			out = append(out, byte((acc>>bits)&0xFF))
		}
	}
	if len(out) != 34 {
		return nil, fmt.Errorf("%w: decoded length mismatch %d", ErrInvalidEncodedKey, len(out))
	}
	key := make([]byte, 32)
	copy(key, out[:32])
	gotCRC := binary.BigEndian.Uint16(out[32:])

	crcInput := make([]byte, 0, len(normPrefix)+1+32)
	crcInput = append(crcInput, []byte(normPrefix)...)
	crcInput = append(crcInput, ':')
	crcInput = append(crcInput, key...)
	wantCRC := CRC16CCITT(crcInput)
	clear(crcInput)
	clear(out)
	if gotCRC != wantCRC {
		clear(key)
		return nil, ErrInvalidChecksum
	}
	return key, nil
}
