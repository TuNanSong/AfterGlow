package webauthn

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"unicode/utf8"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
)

const (
	FlagUserPresent   byte = 0x01
	FlagUserVerified  byte = 0x04
	FlagAttestedData  byte = 0x40
	FlagExtensionData byte = 0x80

	maxCBORDepth     = 12
	maxCBORContainer = 128
)

var (
	ErrInvalidCBOR         = errors.New("webauthn: invalid or unsupported CBOR encoding")
	ErrInvalidClientData   = errors.New("webauthn: invalid clientDataJSON, type, origin, or challenge")
	ErrInvalidAuthData     = errors.New("webauthn: invalid authenticatorData")
	ErrRPIDMismatch        = errors.New("webauthn: rpIdHash mismatch")
	ErrUserNotVerified     = errors.New("webauthn: user verification (Face ID / Touch ID / PIN) is required")
	ErrCredentialMismatch  = errors.New("webauthn: credential ID mismatch")
	ErrUnsupportedAlg      = errors.New("webauthn: unsupported COSE public key algorithm")
	ErrInvalidSignature    = errors.New("webauthn: assertion signature verification failed")
	ErrSignCountRegression = errors.New("webauthn: authenticator sign_count did not advance (possible cloned key)")
)

// PublicKey represents a normalized COSE public key stored in SQLite (ES256, Ed25519, or RS256).
type PublicKey struct {
	Kty string `json:"kty"` // "EC" | "OKP" | "RSA"
	Alg int64  `json:"alg"` // -7 (ES256) | -8 (EdDSA) | -257 (RS256)
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
}

type RegistrationInput struct {
	ExpectedChallenge string
	ExpectedOrigin    string
	ExpectedRPID      string
	CredentialID      string
	ClientDataJSONB64 string
	AttestationObjB64 string
}

type RegistrationResult struct {
	CredentialID string
	PublicKey    PublicKey
	SignCount    uint32
}

type AssertionInput struct {
	ExpectedChallenge string
	ExpectedOrigin    string
	ExpectedRPID      string
	StoredPublicKey   PublicKey
	StoredSignCount   uint32
	ClientDataJSONB64 string
	AuthDataB64       string
	SignatureB64      string
}

type AssertionResult struct {
	NewSignCount uint32
}

// VerifyRegistration strictly validates a WebAuthn navigator.credentials.create() response:
// - clientDataJSON type == "webauthn.create", exact origin, constant-time challenge, crossOrigin != true
// - attestationObject CBOR authData rpIdHash == SHA-256(rpID), flags UP+UV+AT set
// - attestedCredentialData credentialId matches CredentialID and COSE public key is valid ES256/Ed25519/RS256.
func VerifyRegistration(in RegistrationInput) (*RegistrationResult, error) {
	if _, err := verifyClientData(in.ClientDataJSONB64, "webauthn.create", in.ExpectedChallenge, in.ExpectedOrigin); err != nil {
		return nil, err
	}
	attBytes, err := agcrypto.DecodeBase64URL(in.AttestationObjB64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid attestationObject base64url", ErrInvalidAuthData)
	}
	attVal, attEnd, err := cborDecode(attBytes, 0, 0)
	if err != nil || attEnd != len(attBytes) {
		return nil, ErrInvalidCBOR
	}
	attMap, ok := attVal.(map[any]any)
	if !ok {
		return nil, ErrInvalidCBOR
	}
	fmtStr, ok := attMap["fmt"].(string)
	if !ok {
		return nil, ErrInvalidAuthData
	}
	switch fmtStr {
	case "none", "packed", "apple", "android-key", "fido-u2f", "tpm":
	default:
		return nil, ErrInvalidAuthData
	}
	authData, ok := attMap["authData"].([]byte)
	if !ok || len(authData) < 55 {
		return nil, ErrInvalidAuthData
	}

	wantRPHash := sha256.Sum256([]byte(in.ExpectedRPID))
	if subtle.ConstantTimeCompare(authData[:32], wantRPHash[:]) != 1 {
		return nil, ErrRPIDMismatch
	}
	flags := authData[32]
	if (flags & (FlagUserPresent | FlagUserVerified | FlagAttestedData)) != (FlagUserPresent | FlagUserVerified | FlagAttestedData) {
		return nil, ErrUserNotVerified
	}
	signCount := binary.BigEndian.Uint32(authData[33:37])
	credLen := int(binary.BigEndian.Uint16(authData[53:55]))
	if credLen < 8 || credLen > 512 || 55+credLen >= len(authData) {
		return nil, ErrInvalidAuthData
	}
	rawCredID := authData[55 : 55+credLen]
	if agcrypto.EncodeBase64URL(rawCredID) != in.CredentialID {
		return nil, ErrCredentialMismatch
	}
	hasExtensions := (flags & FlagExtensionData) != 0
	pub, err := parseCOSEPublicKey(authData[55+credLen:], hasExtensions)
	if err != nil {
		return nil, err
	}
	return &RegistrationResult{
		CredentialID: in.CredentialID,
		PublicKey:    pub,
		SignCount:    signCount,
	}, nil
}

// VerifyAssertion strictly validates a WebAuthn navigator.credentials.get() response:
// - clientDataJSON type == "webauthn.get", exact origin, constant-time challenge, crossOrigin != true
// - authenticatorData rpIdHash == SHA-256(rpID), flags UP+UV set
// - cryptographic signature verification over authData || SHA-256(clientDataJSON)
// - signCount monotonicity check (allows synced passkeys where both stored & incoming are 0).
func VerifyAssertion(in AssertionInput) (*AssertionResult, error) {
	clientDataHash, err := verifyClientData(in.ClientDataJSONB64, "webauthn.get", in.ExpectedChallenge, in.ExpectedOrigin)
	if err != nil {
		return nil, err
	}
	authData, err := agcrypto.DecodeBase64URL(in.AuthDataB64)
	if err != nil || len(authData) < 37 {
		return nil, ErrInvalidAuthData
	}
	sig, err := agcrypto.DecodeBase64URL(in.SignatureB64)
	if err != nil || len(sig) == 0 {
		return nil, ErrInvalidSignature
	}

	wantRPHash := sha256.Sum256([]byte(in.ExpectedRPID))
	if subtle.ConstantTimeCompare(authData[:32], wantRPHash[:]) != 1 {
		return nil, ErrRPIDMismatch
	}
	flags := authData[32]
	if (flags & (FlagUserPresent | FlagUserVerified)) != (FlagUserPresent | FlagUserVerified) {
		return nil, ErrUserNotVerified
	}
	signCount := binary.BigEndian.Uint32(authData[33:37])

	signedData := make([]byte, 0, len(authData)+len(clientDataHash))
	signedData = append(signedData, authData...)
	signedData = append(signedData, clientDataHash...)

	if !VerifySignature(in.StoredPublicKey, signedData, sig) {
		return nil, ErrInvalidSignature
	}

	// W3C WebAuthn §7.2 step 21: synced passkeys (Apple iCloud Keychain) always emit 0;
	// hardware authenticators with non-zero counters must strictly increase.
	if (in.StoredSignCount > 0 || signCount > 0) && signCount <= in.StoredSignCount {
		return nil, ErrSignCountRegression
	}
	return &AssertionResult{NewSignCount: signCount}, nil
}

func verifyClientData(clientDataB64, expectedType, expectedChallenge, expectedOrigin string) ([]byte, error) {
	raw, err := agcrypto.DecodeBase64URL(clientDataB64)
	if err != nil || len(raw) == 0 || len(raw) > 8192 || !utf8.Valid(raw) {
		return nil, ErrInvalidClientData
	}
	var obj struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, ErrInvalidClientData
	}
	if obj.Type != expectedType || obj.CrossOrigin {
		return nil, ErrInvalidClientData
	}
	if !originsEqual(obj.Origin, expectedOrigin) {
		return nil, ErrInvalidClientData
	}
	if expectedChallenge == "" || subtle.ConstantTimeCompare([]byte(obj.Challenge), []byte(expectedChallenge)) != 1 {
		return nil, ErrInvalidClientData
	}
	h := sha256.Sum256(raw)
	return h[:], nil
}

func originsEqual(got, expected string) bool {
	u1, err1 := url.Parse(strings.TrimSpace(got))
	u2, err2 := url.Parse(strings.TrimSpace(expected))
	if err1 != nil || err2 != nil || u1.Scheme == "" || u2.Scheme == "" || u1.Host == "" || u2.Host == "" {
		return false
	}
	if u1.User != nil || u2.User != nil || u1.Path != "" || u2.Path != "" || u1.RawQuery != "" || u2.RawQuery != "" || u1.Fragment != "" || u2.Fragment != "" {
		return false
	}
	s1, s2 := strings.ToLower(u1.Scheme), strings.ToLower(u2.Scheme)
	if s1 != s2 {
		return false
	}
	return normalizeOriginHost(s1, u1.Host) == normalizeOriginHost(s2, u2.Host)
}

func normalizeOriginHost(scheme, host string) string {
	h := strings.ToLower(host)
	if scheme == "https" && strings.HasSuffix(h, ":443") {
		return strings.TrimSuffix(h, ":443")
	}
	if scheme == "http" && strings.HasSuffix(h, ":80") {
		return strings.TrimSuffix(h, ":80")
	}
	return h
}

func parseCOSEPublicKey(coseBytes []byte, hasExtensions bool) (PublicKey, error) {
	val, end, err := cborDecode(coseBytes, 0, 0)
	if err != nil {
		return PublicKey{}, ErrInvalidCBOR
	}
	if hasExtensions {
		// W3C WebAuthn §6.1: when ED (0x80) flag is set (e.g. iOS Safari Passkey with PRF / hmac-secret / credProtect),
		// a CBOR-encoded extension map immediately follows the COSE public key inside authData.
		if end >= len(coseBytes) {
			return PublicKey{}, ErrInvalidCBOR
		}
		extVal, extEnd, extErr := cborDecode(coseBytes, end, 0)
		if extErr != nil || extEnd != len(coseBytes) {
			return PublicKey{}, ErrInvalidCBOR
		}
		if _, isMap := extVal.(map[any]any); !isMap {
			return PublicKey{}, ErrInvalidCBOR
		}
	} else if end != len(coseBytes) {
		return PublicKey{}, ErrInvalidCBOR
	}
	m, ok := val.(map[any]any)
	if !ok {
		return PublicKey{}, ErrInvalidCBOR
	}
	kty, ok1 := asInt64(m[int64(1)])
	alg, ok2 := asInt64(m[int64(3)])
	if !ok1 || !ok2 {
		return PublicKey{}, ErrUnsupportedAlg
	}

	switch {
	case kty == 2 && alg == -7: // EC2 P-256 ES256
		crv, ok := asInt64(m[int64(-1)])
		x, okX := m[int64(-2)].([]byte)
		y, okY := m[int64(-3)].([]byte)
		if !ok || crv != 1 || !okX || !okY || len(x) != 32 || len(y) != 32 {
			return PublicKey{}, ErrUnsupportedAlg
		}
		pub := PublicKey{
			Kty: "EC",
			Alg: -7,
			X:   agcrypto.EncodeBase64URL(x),
			Y:   agcrypto.EncodeBase64URL(y),
		}
		if _, err := toECDSAPublicKey(pub); err != nil {
			return PublicKey{}, err
		}
		return pub, nil

	case kty == 1 && alg == -8: // OKP Ed25519 EdDSA
		crv, ok := asInt64(m[int64(-1)])
		x, okX := m[int64(-2)].([]byte)
		if !ok || crv != 6 || !okX || len(x) != ed25519.PublicKeySize {
			return PublicKey{}, ErrUnsupportedAlg
		}
		return PublicKey{
			Kty: "OKP",
			Alg: -8,
			X:   agcrypto.EncodeBase64URL(x),
		}, nil

	case kty == 3 && alg == -257: // RSA RS256
		n, okN := m[int64(-1)].([]byte)
		e, okE := m[int64(-2)].([]byte)
		if !okN || !okE || len(n) < 256 || len(n) > 512 || len(e) < 1 || len(e) > 8 {
			return PublicKey{}, ErrUnsupportedAlg
		}
		pub := PublicKey{
			Kty: "RSA",
			Alg: -257,
			N:   agcrypto.EncodeBase64URL(n),
			E:   agcrypto.EncodeBase64URL(e),
		}
		if _, err := toRSAPublicKey(pub); err != nil {
			return PublicKey{}, err
		}
		return pub, nil

	default:
		return PublicKey{}, ErrUnsupportedAlg
	}
}

func VerifySignature(pub PublicKey, signedData, sig []byte) bool {
	switch {
	case pub.Kty == "EC" && pub.Alg == -7:
		ecPub, err := toECDSAPublicKey(pub)
		if err != nil {
			return false
		}
		digest := sha256.Sum256(signedData)
		if ecdsa.VerifyASN1(ecPub, digest[:], sig) {
			return true
		}
		if len(sig) == 64 {
			r := new(big.Int).SetBytes(sig[:32])
			s := new(big.Int).SetBytes(sig[32:])
			return ecdsa.Verify(ecPub, digest[:], r, s)
		}
		return false

	case pub.Kty == "OKP" && pub.Alg == -8:
		xBytes, err := agcrypto.DecodeBase64URL(pub.X)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return false
		}
		return ed25519.Verify(ed25519.PublicKey(xBytes), signedData, sig)

	case pub.Kty == "RSA" && pub.Alg == -257:
		rsaPub, err := toRSAPublicKey(pub)
		if err != nil {
			return false
		}
		digest := sha256.Sum256(signedData)
		return rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, digest[:], sig) == nil

	default:
		return false
	}
}

func toECDSAPublicKey(pub PublicKey) (*ecdsa.PublicKey, error) {
	xb, err := agcrypto.DecodeBase64URL(pub.X)
	if err != nil || len(xb) != 32 {
		return nil, ErrUnsupportedAlg
	}
	yb, err := agcrypto.DecodeBase64URL(pub.Y)
	if err != nil || len(yb) != 32 {
		return nil, ErrUnsupportedAlg
	}
	curve := elliptic.P256()
	x := new(big.Int).SetBytes(xb)
	y := new(big.Int).SetBytes(yb)
	if !curve.IsOnCurve(x, y) {
		return nil, ErrUnsupportedAlg
	}
	return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil
}

func toRSAPublicKey(pub PublicKey) (*rsa.PublicKey, error) {
	nb, err := agcrypto.DecodeBase64URL(pub.N)
	if err != nil || len(nb) < 256 || len(nb) > 512 {
		return nil, ErrUnsupportedAlg
	}
	eb, err := agcrypto.DecodeBase64URL(pub.E)
	if err != nil || len(eb) < 1 || len(eb) > 8 {
		return nil, ErrUnsupportedAlg
	}
	eBig := new(big.Int).SetBytes(eb)
	if !eBig.IsInt64() || eBig.Int64() < 3 || eBig.Int64()%2 == 0 {
		return nil, ErrUnsupportedAlg
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nb),
		E: int(eBig.Int64()),
	}, nil
}

func asInt64(v any) (int64, bool) {
	n, ok := v.(int64)
	return n, ok
}

// Minimal bounded RFC 8949 CBOR decoder supporting integers, byte/text strings, arrays, maps, booleans, and null.
func cborReadLen(buf []byte, pos int, ai byte) (uint64, int, error) {
	if ai < 24 {
		return uint64(ai), pos, nil
	}
	switch ai {
	case 24:
		if pos+1 > len(buf) {
			return 0, pos, ErrInvalidCBOR
		}
		return uint64(buf[pos]), pos + 1, nil
	case 25:
		if pos+2 > len(buf) {
			return 0, pos, ErrInvalidCBOR
		}
		return uint64(binary.BigEndian.Uint16(buf[pos : pos+2])), pos + 2, nil
	case 26:
		if pos+4 > len(buf) {
			return 0, pos, ErrInvalidCBOR
		}
		return uint64(binary.BigEndian.Uint32(buf[pos : pos+4])), pos + 4, nil
	case 27:
		if pos+8 > len(buf) {
			return 0, pos, ErrInvalidCBOR
		}
		return binary.BigEndian.Uint64(buf[pos : pos+8]), pos + 8, nil
	default:
		return 0, pos, ErrInvalidCBOR
	}
}

func cborDecode(buf []byte, pos int, depth int) (any, int, error) {
	if depth > maxCBORDepth || pos >= len(buf) {
		return nil, pos, ErrInvalidCBOR
	}
	initial := buf[pos]
	major := initial >> 5
	ai := initial & 0x1F
	pos++

	switch major {
	case 0: // unsigned int
		val, next, err := cborReadLen(buf, pos, ai)
		if err != nil || val > (1<<63-1) {
			return nil, next, ErrInvalidCBOR
		}
		return int64(val), next, nil
	case 1: // negative int (-1 - val)
		val, next, err := cborReadLen(buf, pos, ai)
		if err != nil || val > (1<<63-1) {
			return nil, next, ErrInvalidCBOR
		}
		return -1 - int64(val), next, nil
	case 2: // byte string
		ln, next, err := cborReadLen(buf, pos, ai)
		if err != nil || ln > uint64(len(buf)-next) {
			return nil, next, ErrInvalidCBOR
		}
		out := make([]byte, ln)
		copy(out, buf[next:next+int(ln)])
		return out, next + int(ln), nil
	case 3: // text string
		ln, next, err := cborReadLen(buf, pos, ai)
		if err != nil || ln > uint64(len(buf)-next) {
			return nil, next, ErrInvalidCBOR
		}
		chunk := buf[next : next+int(ln)]
		if !utf8.Valid(chunk) {
			return nil, next, ErrInvalidCBOR
		}
		return string(chunk), next + int(ln), nil
	case 4: // array
		cnt, next, err := cborReadLen(buf, pos, ai)
		if err != nil || cnt > maxCBORContainer || cnt > uint64(len(buf)-next) {
			return nil, next, ErrInvalidCBOR
		}
		arr := make([]any, 0, cnt)
		for i := uint64(0); i < cnt; i++ {
			v, n2, err := cborDecode(buf, next, depth+1)
			if err != nil {
				return nil, n2, err
			}
			arr = append(arr, v)
			next = n2
		}
		return arr, next, nil
	case 5: // map
		cnt, next, err := cborReadLen(buf, pos, ai)
		if err != nil || cnt > maxCBORContainer || cnt > uint64(len(buf)-next) {
			return nil, next, ErrInvalidCBOR
		}
		m := make(map[any]any, cnt)
		for i := uint64(0); i < cnt; i++ {
			k, n2, err := cborDecode(buf, next, depth+1)
			if err != nil {
				return nil, n2, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, n2, ErrInvalidCBOR
			}
			if _, dup := m[k]; dup {
				return nil, n2, ErrInvalidCBOR
			}
			v, n3, err := cborDecode(buf, n2, depth+1)
			if err != nil {
				return nil, n3, err
			}
			m[k] = v
			next = n3
		}
		return m, next, nil
	case 6: // semantic tag: read tag number and decode tagged item
		if _, next, err := cborReadLen(buf, pos, ai); err != nil {
			return nil, next, ErrInvalidCBOR
		} else {
			return cborDecode(buf, next, depth+1)
		}
	case 7: // simple values
		switch ai {
		case 20:
			return false, pos, nil
		case 21:
			return true, pos, nil
		case 22:
			return nil, pos, nil
		default:
			return nil, pos, ErrInvalidCBOR
		}
	default:
		return nil, pos, ErrInvalidCBOR
	}
}
