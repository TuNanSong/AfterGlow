package crypto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"
)

const (
	BundleSchemaVersion = "afterglow.bundle.v1"
	CryptoSuiteV1       = "ag-v1"
	WrapModeClaimKeyV1  = "claim_key_v1"
	BundleSigDomain     = "afterglow-bundle-sig-v1"

	MaxBundleJSONBytes       = 36 * 1024 * 1024 // 36 MiB JSON wrapper limit
	MaxPayloadCiphertextSize = 32 * 1024 * 1024 // 32 MiB decoded ciphertext limit
	MaxRecipientLabelBytes   = 256
)

var (
	safeIDRegexp     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	claimKeyIDRegexp = regexp.MustCompile(`^[0-9a-f]{16}$`)

	ErrUnsupportedSchema   = errors.New("crypto: unsupported bundle schema version")
	ErrUnsupportedSuite    = errors.New("crypto: unsupported crypto suite")
	ErrUnsupportedWrapMode = errors.New("crypto: unsupported wrapped DEK mode")
	ErrOwnerPubMismatch    = errors.New("crypto: bundle owner public key does not match expected key")
	ErrInvalidSignature    = errors.New("crypto: owner Ed25519 signature verification failed")
	ErrPayloadHashMismatch = errors.New("crypto: payload ciphertext sha256 mismatch")
	ErrPayloadAADMismatch  = errors.New("crypto: payload AAD does not match manifest metadata")
	ErrClaimKeyIDMismatch  = errors.New("crypto: claim key does not match bundle claim_key_id")
	ErrInvalidTimestamp    = errors.New("crypto: created_at must be valid RFC3339 UTC seconds")
	ErrInvalidBundleField  = errors.New("crypto: missing or invalid bundle field")
	ErrBundleTooLarge      = errors.New("crypto: bundle or payload exceeds maximum allowed size")
	ErrUnknownBundleField  = errors.New("crypto: bundle contains unknown or duplicate JSON fields")
)

type WrappedDEK struct {
	Mode             string `json:"mode"`
	ClaimKeyID       string `json:"claim_key_id"`
	NonceB64URL      string `json:"nonce_b64url"`
	CiphertextB64URL string `json:"ciphertext_b64url"`
}

type EncryptedPayload struct {
	NonceB64URL            string `json:"nonce_b64url"`
	CiphertextB64URL       string `json:"ciphertext_b64url"`
	AADB64URL              string `json:"aad_b64url"`
	CiphertextSHA256B64URL string `json:"ciphertext_sha256_b64url"`
}

type BundleManifest struct {
	SchemaVersion      string           `json:"schema_version"`
	CryptoSuite        string           `json:"crypto_suite"`
	BundleID           string           `json:"bundle_id"`
	ReleaseID          string           `json:"release_id"`
	IsDrill            bool             `json:"is_drill"`
	ItemID             string           `json:"item_id"`
	ItemVersion        int64            `json:"item_version"`
	CreatedAt          string           `json:"created_at"`
	OwnerSignPubB64URL string           `json:"owner_sign_pub_b64url"`
	RecipientID        string           `json:"recipient_id"`
	RecipientLabel     string           `json:"recipient_label"`
	WrappedDEK         WrappedDEK       `json:"wrapped_dek"`
	Payload            EncryptedPayload `json:"payload"`
}

type SignedBundle struct {
	Manifest             BundleManifest `json:"manifest"`
	OwnerSignatureB64URL string         `json:"owner_signature_b64url"`
}

// KeyWrapEnvelope represents an AES-256-GCM wrapped 32-byte key (e.g. Owner_Vault_KEK, DEK, or OwnerSignPriv).
type KeyWrapEnvelope struct {
	NonceB64URL      string `json:"nonce_b64url"`
	CiphertextB64URL string `json:"ciphertext_b64url"`
}

// GenerateOwnerSignKeyPair creates a fresh Ed25519 key pair for signing bundle manifests.
func GenerateOwnerSignKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("crypto: ed25519 keygen failed: %w", err)
	}
	return pub, priv, nil
}

// WrapKeyWithKEK wraps a 32-byte secret key under a 32-byte KEK with domain-separated AAD.
func WrapKeyWithKEK(kek, secretKey, aad []byte) (KeyWrapEnvelope, error) {
	if len(kek) != KeySize256 || len(secretKey) != KeySize256 {
		return KeyWrapEnvelope{}, ErrInvalidKeyLength
	}
	nonce, ct, err := SealAES256GCM(kek, secretKey, aad)
	if err != nil {
		return KeyWrapEnvelope{}, err
	}
	return KeyWrapEnvelope{
		NonceB64URL:      EncodeBase64URL(nonce),
		CiphertextB64URL: EncodeBase64URL(ct),
	}, nil
}

// UnwrapKeyWithKEK unwraps a 32-byte secret key from a KeyWrapEnvelope.
func UnwrapKeyWithKEK(kek []byte, env KeyWrapEnvelope, aad []byte) ([]byte, error) {
	if len(kek) != KeySize256 {
		return nil, ErrInvalidKeyLength
	}
	nonce, err := DecodeBase64URL(env.NonceB64URL)
	if err != nil {
		return nil, err
	}
	ct, err := DecodeBase64URL(env.CiphertextB64URL)
	if err != nil {
		return nil, err
	}
	if len(nonce) != AESGCMNonceSize {
		return nil, ErrInvalidNonceLength
	}
	if len(ct) != KeySize256+AESGCMTagSize {
		return nil, ErrInvalidKeyLength
	}
	key, err := OpenAES256GCM(kek, nonce, ct, aad)
	if err != nil {
		return nil, err
	}
	if len(key) != KeySize256 {
		clear(key)
		return nil, ErrInvalidKeyLength
	}
	return key, nil
}

// OpenWrappedDEKOwner unwraps an item's DEK using Owner_Vault_KEK.
func OpenWrappedDEKOwner(ownerVaultKEK []byte, itemID string, itemVersion int64, env KeyWrapEnvelope) ([]byte, error) {
	return UnwrapKeyWithKEK(ownerVaultKEK, env, BuildOwnerWrapAAD(itemID, itemVersion))
}

// RewrapVaultKEK re-wraps Owner_Vault_KEK from oldMasterKEK to newMasterKEK (used when rotating Owner passphrase).
func RewrapVaultKEK(oldMasterKEK, newMasterKEK []byte, oldEnv KeyWrapEnvelope) (KeyWrapEnvelope, error) {
	aad := LenPrefix([]byte("afterglow-vault-kek-v1"))
	vaultKEK, err := UnwrapKeyWithKEK(oldMasterKEK, oldEnv, aad)
	if err != nil {
		return KeyWrapEnvelope{}, err
	}
	defer clear(vaultKEK)
	return WrapKeyWithKEK(newMasterKEK, vaultKEK, aad)
}

// BuildPayloadAAD deterministically constructs the AEAD AAD for an item payload.
func BuildPayloadAAD(schemaVersion, itemID string, itemVersion int64) []byte {
	return LenPrefix(
		[]byte(schemaVersion),
		[]byte(itemID),
		[]byte(strconv.FormatInt(itemVersion, 10)),
		[]byte("payload"),
	)
}

// BuildRecipientWrapAAD deterministically constructs the AEAD AAD for wrapping a DEK to a recipient ClaimKey.
func BuildRecipientWrapAAD(itemID string, itemVersion int64, recipientID, claimKeyID string) []byte {
	return LenPrefix(
		[]byte(itemID),
		[]byte(strconv.FormatInt(itemVersion, 10)),
		[]byte(recipientID),
		[]byte(claimKeyID),
	)
}

// BuildOwnerWrapAAD deterministically constructs the AEAD AAD for wrapping an item DEK to Owner_Vault_KEK.
func BuildOwnerWrapAAD(itemID string, itemVersion int64) []byte {
	return LenPrefix(
		[]byte(itemID),
		[]byte(strconv.FormatInt(itemVersion, 10)),
		[]byte("owner"),
	)
}

// BuildPasskeyVaultKEKAAD deterministically constructs the AEAD AAD for wrapping Owner_Vault_KEK under a Passkey PRF KEK.
func BuildPasskeyVaultKEKAAD(credentialID string) []byte {
	return LenPrefix(
		[]byte("afterglow-passkey-vault-kek-v1"),
		[]byte(credentialID),
	)
}

// BundleSigningBytes returns the exact domain-separated byte sequence signed by Ed25519.
func BundleSigningBytes(manifest BundleManifest) ([]byte, error) {
	canon, err := MarshalCanonicalJSON(manifest)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(BundleSigDomain)+len(canon))
	out = append(out, []byte(BundleSigDomain)...)
	out = append(out, canon...)
	return out, nil
}

// SignBundleManifest signs a canonicalized BundleManifest with the Owner's Ed25519 private key.
func SignBundleManifest(priv ed25519.PrivateKey, manifest BundleManifest) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%w: invalid ed25519 private key size", ErrInvalidKeyLength)
	}
	msg, err := BundleSigningBytes(manifest)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(priv, msg)
	return EncodeBase64URL(sig), nil
}

// ParseSignedBundleStrict strictly parses raw JSON into a SignedBundle, rejecting invalid UTF-8,
// lone surrogate escapes, unknown fields, duplicate object keys, trailing tokens, floats, and oversized documents.
func ParseSignedBundleStrict(raw []byte) (SignedBundle, error) {
	var zero SignedBundle
	if len(raw) == 0 {
		return zero, ErrInvalidBundleField
	}
	if len(raw) > MaxBundleJSONBytes {
		return zero, ErrBundleTooLarge
	}
	if !utf8.Valid(raw) {
		return zero, ErrInvalidUTF8
	}
	if err := rejectLoneSurrogateEscapes(raw); err != nil {
		return zero, err
	}
	if err := rejectDuplicateKeysAndFloats(raw); err != nil {
		return zero, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var b SignedBundle
	if err := dec.Decode(&b); err != nil {
		return zero, fmt.Errorf("%w: %v", ErrUnknownBundleField, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return zero, fmt.Errorf("%w: trailing tokens after JSON document", ErrUnknownBundleField)
	}
	return b, nil
}

func rejectLoneSurrogateEscapes(raw []byte) error {
	inStr := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !inStr {
			if c == '"' {
				inStr = true
			}
			continue
		}
		if c == '"' {
			inStr = false
			continue
		}
		if c != '\\' {
			continue
		}
		if i+1 >= len(raw) {
			return ErrInvalidBundleField
		}
		next := raw[i+1]
		if next != 'u' {
			i++
			continue
		}
		if i+6 > len(raw) {
			return ErrInvalidBundleField
		}
		code, err := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		if err != nil {
			return ErrInvalidBundleField
		}
		if code >= 0xD800 && code <= 0xDBFF {
			// High surrogate must be immediately followed by \uDC00..\uDFFF
			if i+12 > len(raw) || raw[i+6] != '\\' || raw[i+7] != 'u' {
				return ErrInvalidUTF8
			}
			low, err := strconv.ParseUint(string(raw[i+8:i+12]), 16, 16)
			if err != nil || low < 0xDC00 || low > 0xDFFF {
				return ErrInvalidUTF8
			}
			i += 11
			continue
		}
		if code >= 0xDC00 && code <= 0xDFFF {
			return ErrInvalidUTF8
		}
		i += 5
	}
	return nil
}

func rejectDuplicateKeysAndFloats(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return walkTokens(dec, 0)
}

func walkTokens(dec *json.Decoder, depth int) error {
	if depth > maxCanonicalDepth {
		return ErrCanonicalLimit
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			seen := make(map[string]struct{})
			for dec.More() {
				ktok, err := dec.Token()
				if err != nil {
					return err
				}
				key, ok := ktok.(string)
				if !ok {
					return ErrInvalidBundleField
				}
				if _, dup := seen[key]; dup {
					return fmt.Errorf("%w: duplicate key %q", ErrUnknownBundleField, key)
				}
				seen[key] = struct{}{}
				if err := walkTokens(dec, depth+1); err != nil {
					return err
				}
			}
			_, err := dec.Token() // consume '}'
			return err
		}
		if t == '[' {
			for dec.More() {
				if err := walkTokens(dec, depth+1); err != nil {
					return err
				}
			}
			_, err := dec.Token() // consume ']'
			return err
		}
	case json.Number:
		if bytes.ContainsAny([]byte(t.String()), ".eE") {
			return fmt.Errorf("%w: %s", ErrUnsupportedFloat, t.String())
		}
	}
	return nil
}

func validateManifestMetadata(m BundleManifest) error {
	if m.SchemaVersion != BundleSchemaVersion {
		return fmt.Errorf("%w: %s", ErrUnsupportedSchema, m.SchemaVersion)
	}
	if m.CryptoSuite != CryptoSuiteV1 {
		return fmt.Errorf("%w: %s", ErrUnsupportedSuite, m.CryptoSuite)
	}
	if !safeIDRegexp.MatchString(m.BundleID) ||
		!safeIDRegexp.MatchString(m.ReleaseID) ||
		!safeIDRegexp.MatchString(m.ItemID) ||
		!safeIDRegexp.MatchString(m.RecipientID) ||
		m.ItemVersion <= 0 {
		return ErrInvalidBundleField
	}
	if len(m.RecipientLabel) > MaxRecipientLabelBytes || !utf8.ValidString(m.RecipientLabel) {
		return ErrInvalidBundleField
	}
	if _, err := time.Parse("2006-01-02T15:04:05Z", m.CreatedAt); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidTimestamp, m.CreatedAt)
	}
	if m.WrappedDEK.Mode != WrapModeClaimKeyV1 {
		return fmt.Errorf("%w: %s", ErrUnsupportedWrapMode, m.WrappedDEK.Mode)
	}
	if !claimKeyIDRegexp.MatchString(m.WrappedDEK.ClaimKeyID) {
		return fmt.Errorf("%w: invalid claim_key_id", ErrInvalidBundleField)
	}
	// Limit base64url encoded payload length before decoding or hashing.
	maxB64Len := ((MaxPayloadCiphertextSize + 2) / 3) * 4
	if len(m.Payload.CiphertextB64URL) > maxB64Len {
		return ErrBundleTooLarge
	}
	return nil
}

// ValidateAndVerifySignedBundle enforces:
// 1. Mandatory expectedOwnerPub (never allows nil self-assertion)
// 2. Metadata bounds + Owner public key constant-time match
// 3. Owner Ed25519 signature verification FIRST (before decoding/hashing large payload ciphertext)
// 4. Payload Base64URL, nonce/ciphertext lengths, AAD binding, and SHA-256 integrity verification.
func ValidateAndVerifySignedBundle(expectedOwnerPub ed25519.PublicKey, bundle SignedBundle) error {
	if len(expectedOwnerPub) != ed25519.PublicKeySize {
		return ErrOwnerPubMismatch
	}
	m := bundle.Manifest
	if err := validateManifestMetadata(m); err != nil {
		return err
	}

	pubBytes, err := DecodeBase64URL(m.OwnerSignPubB64URL)
	if err != nil {
		return fmt.Errorf("%w: owner_sign_pub_b64url", ErrInvalidBase64URL)
	}
	if len(pubBytes) != ed25519.PublicKeySize || subtle.ConstantTimeCompare(pubBytes, expectedOwnerPub) != 1 {
		return ErrOwnerPubMismatch
	}

	// STEP 1 (Security Critical): Verify Owner Ed25519 signature BEFORE decoding or hashing untrusted payload bytes.
	sigBytes, err := DecodeBase64URL(bundle.OwnerSignatureB64URL)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}
	msg, err := BundleSigningBytes(m)
	if err != nil {
		return err
	}
	if !ed25519.Verify(expectedOwnerPub, msg, sigBytes) {
		return ErrInvalidSignature
	}

	// STEP 2: Verify wrapped DEK and payload encoding, lengths, AAD binding, and SHA-256.
	wrapNonce, err := DecodeBase64URL(m.WrappedDEK.NonceB64URL)
	if err != nil {
		return fmt.Errorf("%w: wrapped_dek.nonce_b64url", ErrInvalidBase64URL)
	}
	if len(wrapNonce) != AESGCMNonceSize {
		return ErrInvalidNonceLength
	}
	wrapCT, err := DecodeBase64URL(m.WrappedDEK.CiphertextB64URL)
	if err != nil {
		return fmt.Errorf("%w: wrapped_dek.ciphertext_b64url", ErrInvalidBase64URL)
	}
	if len(wrapCT) != KeySize256+AESGCMTagSize {
		return fmt.Errorf("%w: wrapped_dek ciphertext length", ErrInvalidBundleField)
	}

	payloadNonce, err := DecodeBase64URL(m.Payload.NonceB64URL)
	if err != nil {
		return fmt.Errorf("%w: payload.nonce_b64url", ErrInvalidBase64URL)
	}
	if len(payloadNonce) != AESGCMNonceSize {
		return ErrInvalidNonceLength
	}
	payloadCT, err := DecodeBase64URL(m.Payload.CiphertextB64URL)
	if err != nil {
		return fmt.Errorf("%w: payload.ciphertext_b64url", ErrInvalidBase64URL)
	}
	if len(payloadCT) < AESGCMTagSize {
		return ErrCiphertextTooShort
	}
	if len(payloadCT) > MaxPayloadCiphertextSize {
		return ErrBundleTooLarge
	}
	payloadAAD, err := DecodeBase64URL(m.Payload.AADB64URL)
	if err != nil {
		return fmt.Errorf("%w: payload.aad_b64url", ErrInvalidBase64URL)
	}
	expectedAAD := BuildPayloadAAD(m.SchemaVersion, m.ItemID, m.ItemVersion)
	if subtle.ConstantTimeCompare(payloadAAD, expectedAAD) != 1 {
		return ErrPayloadAADMismatch
	}

	gotHashBytes, err := DecodeBase64URL(m.Payload.CiphertextSHA256B64URL)
	if err != nil {
		return fmt.Errorf("%w: payload.ciphertext_sha256_b64url", ErrInvalidBase64URL)
	}
	if len(gotHashBytes) != sha256.Size {
		return fmt.Errorf("%w: ciphertext_sha256_b64url length", ErrInvalidBundleField)
	}
	actualHash := sha256.Sum256(payloadCT)
	if subtle.ConstantTimeCompare(gotHashBytes, actualHash[:]) != 1 {
		return ErrPayloadHashMismatch
	}
	return nil
}

type BundleCreateParams struct {
	BundleID         string
	ReleaseID        string
	IsDrill          bool
	ItemID           string
	ItemVersion      int64
	CreatedAt        time.Time
	RecipientID      string
	RecipientLabel   string
	OwnerSignPriv    ed25519.PrivateKey
	IncludeOwnerWrap bool
	OwnerVaultKEK    []byte
	ClaimKey         []byte
	Plaintext        []byte
}

type CreatedItemGrant struct {
	SignedBundle    SignedBundle
	WrappedDEKOwner *KeyWrapEnvelope
}

// CreateSignedBundle encrypts plaintext with a fresh random DEK, wraps DEK for Recipient (and Owner if requested),
// and signs the canonical manifest with the Owner's Ed25519 private key.
func CreateSignedBundle(p BundleCreateParams) (*CreatedItemGrant, error) {
	dek, err := RandomBytes(KeySize256)
	if err != nil {
		return nil, err
	}
	defer clear(dek)
	return createSignedBundleWithDEK(p, dek, nil, nil)
}

func createSignedBundleWithDEK(p BundleCreateParams, dek, payloadNonceOverride, wrapNonceOverride []byte) (*CreatedItemGrant, error) {
	if !safeIDRegexp.MatchString(p.BundleID) ||
		!safeIDRegexp.MatchString(p.ReleaseID) ||
		!safeIDRegexp.MatchString(p.ItemID) ||
		!safeIDRegexp.MatchString(p.RecipientID) ||
		p.ItemVersion <= 0 ||
		p.CreatedAt.IsZero() ||
		len(p.RecipientLabel) > MaxRecipientLabelBytes ||
		!utf8.ValidString(p.RecipientLabel) {
		return nil, ErrInvalidBundleField
	}
	if len(p.Plaintext) > MaxPayloadCiphertextSize-AESGCMTagSize {
		return nil, ErrBundleTooLarge
	}
	if len(p.OwnerSignPriv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid owner Ed25519 private key", ErrInvalidKeyLength)
	}
	if len(p.ClaimKey) != KeySize256 || len(dek) != KeySize256 {
		return nil, ErrInvalidKeyLength
	}
	if p.IncludeOwnerWrap && len(p.OwnerVaultKEK) != KeySize256 {
		return nil, fmt.Errorf("%w: owner vault KEK required when IncludeOwnerWrap is true", ErrInvalidKeyLength)
	}

	payloadAAD := BuildPayloadAAD(BundleSchemaVersion, p.ItemID, p.ItemVersion)
	var payloadNonce, payloadCT []byte
	var err error
	if payloadNonceOverride != nil {
		payloadNonce = payloadNonceOverride
		payloadCT, err = sealAES256GCMWithExplicitNonce(dek, payloadNonce, p.Plaintext, payloadAAD)
	} else {
		payloadNonce, payloadCT, err = SealAES256GCM(dek, p.Plaintext, payloadAAD)
	}
	if err != nil {
		return nil, err
	}
	payloadHash := sha256.Sum256(payloadCT)

	claimEncKey, err := DeriveClaimEncKey(p.ClaimKey)
	if err != nil {
		return nil, err
	}
	defer clear(claimEncKey)

	claimKeyID, err := ComputeClaimKeyID(p.ClaimKey)
	if err != nil {
		return nil, err
	}
	wrapAAD := BuildRecipientWrapAAD(p.ItemID, p.ItemVersion, p.RecipientID, claimKeyID)
	var wrapNonce, wrapCT []byte
	if wrapNonceOverride != nil {
		wrapNonce = wrapNonceOverride
		wrapCT, err = sealAES256GCMWithExplicitNonce(claimEncKey, wrapNonce, dek, wrapAAD)
	} else {
		wrapNonce, wrapCT, err = SealAES256GCM(claimEncKey, dek, wrapAAD)
	}
	if err != nil {
		return nil, err
	}

	var ownerWrap *KeyWrapEnvelope
	if p.IncludeOwnerWrap {
		env, err := WrapKeyWithKEK(p.OwnerVaultKEK, dek, BuildOwnerWrapAAD(p.ItemID, p.ItemVersion))
		if err != nil {
			return nil, err
		}
		ownerWrap = &env
	}

	ownerPub := p.OwnerSignPriv.Public().(ed25519.PublicKey)
	manifest := BundleManifest{
		SchemaVersion:      BundleSchemaVersion,
		CryptoSuite:        CryptoSuiteV1,
		BundleID:           p.BundleID,
		ReleaseID:          p.ReleaseID,
		IsDrill:            p.IsDrill,
		ItemID:             p.ItemID,
		ItemVersion:        p.ItemVersion,
		CreatedAt:          p.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		OwnerSignPubB64URL: EncodeBase64URL(ownerPub),
		RecipientID:        p.RecipientID,
		RecipientLabel:     p.RecipientLabel,
		WrappedDEK: WrappedDEK{
			Mode:             WrapModeClaimKeyV1,
			ClaimKeyID:       claimKeyID,
			NonceB64URL:      EncodeBase64URL(wrapNonce),
			CiphertextB64URL: EncodeBase64URL(wrapCT),
		},
		Payload: EncryptedPayload{
			NonceB64URL:            EncodeBase64URL(payloadNonce),
			CiphertextB64URL:       EncodeBase64URL(payloadCT),
			AADB64URL:              EncodeBase64URL(payloadAAD),
			CiphertextSHA256B64URL: EncodeBase64URL(payloadHash[:]),
		},
	}

	sig, err := SignBundleManifest(p.OwnerSignPriv, manifest)
	if err != nil {
		return nil, err
	}
	return &CreatedItemGrant{
		SignedBundle: SignedBundle{
			Manifest:             manifest,
			OwnerSignatureB64URL: sig,
		},
		WrappedDEKOwner: ownerWrap,
	}, nil
}

// DecryptSignedBundle strictly verifies the Owner's Ed25519 signature BEFORE decrypting any ciphertext.
func DecryptSignedBundle(expectedOwnerPub ed25519.PublicKey, claimKey []byte, bundle SignedBundle) ([]byte, error) {
	if err := ValidateAndVerifySignedBundle(expectedOwnerPub, bundle); err != nil {
		return nil, err
	}
	m := bundle.Manifest
	claimKeyID, err := ComputeClaimKeyID(claimKey)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(claimKeyID), []byte(m.WrappedDEK.ClaimKeyID)) != 1 {
		return nil, ErrClaimKeyIDMismatch
	}
	claimEncKey, err := DeriveClaimEncKey(claimKey)
	if err != nil {
		return nil, err
	}
	defer clear(claimEncKey)

	wrapNonce, err := DecodeBase64URL(m.WrappedDEK.NonceB64URL)
	if err != nil {
		return nil, err
	}
	wrapCT, err := DecodeBase64URL(m.WrappedDEK.CiphertextB64URL)
	if err != nil {
		return nil, err
	}
	wrapAAD := BuildRecipientWrapAAD(m.ItemID, m.ItemVersion, m.RecipientID, m.WrappedDEK.ClaimKeyID)
	dek, err := OpenAES256GCM(claimEncKey, wrapNonce, wrapCT, wrapAAD)
	if err != nil {
		return nil, fmt.Errorf("crypto: unwrap DEK failed: %w", err)
	}
	defer clear(dek)
	if len(dek) != KeySize256 {
		return nil, ErrInvalidKeyLength
	}

	payloadNonce, err := DecodeBase64URL(m.Payload.NonceB64URL)
	if err != nil {
		return nil, err
	}
	payloadCT, err := DecodeBase64URL(m.Payload.CiphertextB64URL)
	if err != nil {
		return nil, err
	}
	payloadAAD, err := DecodeBase64URL(m.Payload.AADB64URL)
	if err != nil {
		return nil, err
	}
	pt, err := OpenAES256GCM(dek, payloadNonce, payloadCT, payloadAAD)
	if err != nil {
		return nil, fmt.Errorf("crypto: decrypt payload failed: %w", err)
	}
	return pt, nil
}

type RecipientGrantSpec struct {
	BundleID       string
	RecipientID    string
	RecipientLabel string
	ClaimKey       []byte
}

type MultiRecipientItem struct {
	ItemVersion     int64
	Payload         EncryptedPayload
	WrappedDEKOwner KeyWrapEnvelope
	Grants          map[string]SignedBundle // recipient_id -> SignedBundle sharing the same EncryptedPayload
}

// ReKeyItemForRecipients atomically encrypts plaintext with ONE brand-new DEK at newVersion
// and produces signed bundles for all currently active recipients plus a mandatory OwnerVaultKEK envelope.
func ReKeyItemForRecipients(
	ownerPriv ed25519.PrivateKey,
	ownerVaultKEK []byte,
	itemID string,
	newVersion int64,
	releaseID string,
	isDrill bool,
	createdAt time.Time,
	plaintext []byte,
	recipients []RecipientGrantSpec,
) (*MultiRecipientItem, error) {
	if len(recipients) == 0 ||
		!safeIDRegexp.MatchString(itemID) ||
		!safeIDRegexp.MatchString(releaseID) ||
		newVersion <= 0 ||
		createdAt.IsZero() {
		return nil, ErrInvalidBundleField
	}
	if len(plaintext) > MaxPayloadCiphertextSize-AESGCMTagSize {
		return nil, ErrBundleTooLarge
	}
	if len(ownerPriv) != ed25519.PrivateKeySize || len(ownerVaultKEK) != KeySize256 {
		return nil, ErrInvalidKeyLength
	}

	dek, err := RandomBytes(KeySize256)
	if err != nil {
		return nil, err
	}
	defer clear(dek)

	payloadAAD := BuildPayloadAAD(BundleSchemaVersion, itemID, newVersion)
	payloadNonce, payloadCT, err := SealAES256GCM(dek, plaintext, payloadAAD)
	if err != nil {
		return nil, err
	}
	payloadHash := sha256.Sum256(payloadCT)
	payload := EncryptedPayload{
		NonceB64URL:            EncodeBase64URL(payloadNonce),
		CiphertextB64URL:       EncodeBase64URL(payloadCT),
		AADB64URL:              EncodeBase64URL(payloadAAD),
		CiphertextSHA256B64URL: EncodeBase64URL(payloadHash[:]),
	}

	ownerWrap, err := WrapKeyWithKEK(ownerVaultKEK, dek, BuildOwnerWrapAAD(itemID, newVersion))
	if err != nil {
		return nil, err
	}

	ownerPub := ownerPriv.Public().(ed25519.PublicKey)
	ownerPubB64 := EncodeBase64URL(ownerPub)
	createdStr := createdAt.UTC().Format("2006-01-02T15:04:05Z")

	grants := make(map[string]SignedBundle, len(recipients))
	for _, r := range recipients {
		if !safeIDRegexp.MatchString(r.BundleID) ||
			!safeIDRegexp.MatchString(r.RecipientID) ||
			len(r.RecipientLabel) > MaxRecipientLabelBytes ||
			!utf8.ValidString(r.RecipientLabel) {
			return nil, ErrInvalidBundleField
		}
		if _, dup := grants[r.RecipientID]; dup {
			return nil, fmt.Errorf("%w: duplicate recipient_id %s", ErrInvalidBundleField, r.RecipientID)
		}
		claimEncKey, err := DeriveClaimEncKey(r.ClaimKey)
		if err != nil {
			return nil, err
		}
		claimKeyID, err := ComputeClaimKeyID(r.ClaimKey)
		if err != nil {
			clear(claimEncKey)
			return nil, err
		}
		wrapAAD := BuildRecipientWrapAAD(itemID, newVersion, r.RecipientID, claimKeyID)
		wrapNonce, wrapCT, err := SealAES256GCM(claimEncKey, dek, wrapAAD)
		clear(claimEncKey)
		if err != nil {
			return nil, err
		}
		manifest := BundleManifest{
			SchemaVersion:      BundleSchemaVersion,
			CryptoSuite:        CryptoSuiteV1,
			BundleID:           r.BundleID,
			ReleaseID:          releaseID,
			IsDrill:            isDrill,
			ItemID:             itemID,
			ItemVersion:        newVersion,
			CreatedAt:          createdStr,
			OwnerSignPubB64URL: ownerPubB64,
			RecipientID:        r.RecipientID,
			RecipientLabel:     r.RecipientLabel,
			WrappedDEK: WrappedDEK{
				Mode:             WrapModeClaimKeyV1,
				ClaimKeyID:       claimKeyID,
				NonceB64URL:      EncodeBase64URL(wrapNonce),
				CiphertextB64URL: EncodeBase64URL(wrapCT),
			},
			Payload: payload,
		}
		sig, err := SignBundleManifest(ownerPriv, manifest)
		if err != nil {
			return nil, err
		}
		grants[r.RecipientID] = SignedBundle{
			Manifest:             manifest,
			OwnerSignatureB64URL: sig,
		}
	}

	return &MultiRecipientItem{
		ItemVersion:     newVersion,
		Payload:         payload,
		WrappedDEKOwner: ownerWrap,
		Grants:          grants,
	}, nil
}
