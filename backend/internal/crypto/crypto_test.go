package crypto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBase64URLStrict(t *testing.T) {
	raw := []byte("afterglow-strict-b64url-test-\x00\xff")
	enc := EncodeBase64URL(raw)
	if strings.ContainsAny(enc, "=+/") {
		t.Fatalf("unexpected padding or std chars in %q", enc)
	}
	dec, err := DecodeBase64URL(enc)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if !bytes.Equal(raw, dec) {
		t.Fatalf("roundtrip mismatch")
	}

	invalid := []string{
		enc + "=",
		"abc+def",
		"abc/def",
		"abc def",
		"AB", // non-canonical trailing bits
	}
	for _, s := range invalid {
		if _, err := DecodeBase64URL(s); err == nil {
			t.Errorf("expected error for invalid base64url %q", s)
		}
	}
}

func TestLenPrefixDisambiguation(t *testing.T) {
	a := LenPrefix([]byte("ab"), []byte("c"))
	b := LenPrefix([]byte("a"), []byte("bc"))
	if bytes.Equal(a, b) {
		t.Fatal("LenPrefix failed to disambiguate boundary split")
	}
}

func TestCanonicalJSONDeterminismUnicodeAndValidation(t *testing.T) {
	// Include U+2028, U+2029, non-BMP emoji, HTML chars, quotes, backslashes, C0 control chars
	special := "A\u2028B\u2029C<>\"&\\/\t\n\x01🔐"
	m1 := map[string]any{"b": 2, "a": special, "c": map[string]any{"z": true, "m": []any{1, "x"}}}
	m2 := map[string]any{"c": map[string]any{"m": []any{1, "x"}, "z": true}, "a": special, "b": 2}
	c1, err := MarshalCanonicalJSON(m1)
	if err != nil {
		t.Fatalf("marshal m1: %v", err)
	}
	c2, err := MarshalCanonicalJSON(m2)
	if err != nil {
		t.Fatalf("marshal m2: %v", err)
	}
	if !bytes.Equal(c1, c2) {
		t.Fatalf("canonical mismatch: %s vs %s", c1, c2)
	}
	// U+2028 and U+2029 MUST be emitted verbatim as UTF-8 bytes (NOT \u2028), matching JS JSON.stringify
	if !bytes.Contains(c1, []byte("\u2028")) || !bytes.Contains(c1, []byte("\u2029")) {
		t.Fatalf("expected raw UTF-8 U+2028/U+2029 in canonical JSON, got %s", c1)
	}
	if bytes.Contains(c1, []byte(`\u2028`)) || bytes.Contains(c1, []byte(`\u2029`)) {
		t.Fatalf("must not escape U+2028/U+2029: %s", c1)
	}

	// Reject floating point numbers
	if _, err := MarshalCanonicalJSON(map[string]any{"v": 1.25}); !errors.Is(err, ErrUnsupportedFloat) {
		t.Fatalf("expected ErrUnsupportedFloat, got %v", err)
	}
	// Reject non-ASCII object keys
	if _, err := MarshalCanonicalJSON(map[string]any{"键": 1}); !errors.Is(err, ErrNonASCIIObjectKey) {
		t.Fatalf("expected ErrNonASCIIObjectKey, got %v", err)
	}
	// Reject invalid UTF-8 strings BEFORE json.Marshal replaces them with U+FFFD
	invalidUTF8 := string([]byte{0xff, 0xfe, 'a'})
	if _, err := MarshalCanonicalJSON(map[string]any{"a": invalidUTF8}); !errors.Is(err, ErrInvalidUTF8) {
		t.Fatalf("expected ErrInvalidUTF8 for raw invalid UTF-8 string, got %v", err)
	}
	// Reject lone surrogate JSON escapes in strict parser
	if _, err := ParseSignedBundleStrict([]byte(`{"manifest":{"recipient_label":"\ud800"}}`)); !errors.Is(err, ErrInvalidUTF8) {
		t.Fatalf("expected ErrInvalidUTF8 for lone surrogate JSON escape, got %v", err)
	}
}

func TestPaperKeyEncodingAndErrorDetection(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i*7 + 3)
	}
	formatted, err := EncodePaperKey(ClaimKeyPrefix, key)
	if err != nil {
		t.Fatalf("encode paper key: %v", err)
	}
	if !strings.HasPrefix(formatted, "AGCK1-") {
		t.Fatalf("unexpected prefix: %s", formatted)
	}
	// Exact decode & lowercase expectedPrefix normalization (fixes P2-4/P2-8)
	dec, err := DecodePaperKey("agck1", formatted)
	if err != nil || !bytes.Equal(dec, key) {
		t.Fatalf("lowercase prefix decode failed: err=%v", err)
	}
	// Relaxed input with spaces & lowercase
	relaxed := strings.ToLower(strings.ReplaceAll(formatted, "-", " "))
	relaxed = strings.Replace(relaxed, "agck1 ", "agck1-", 1)
	dec2, err := DecodePaperKey(ClaimKeyPrefix, relaxed)
	if err != nil || !bytes.Equal(dec2, key) {
		t.Fatalf("relaxed decode failed: err=%v", err)
	}
	// Prefix separation
	if _, err := DecodePaperKey(RecoveryPrefix, formatted); err == nil {
		t.Fatal("expected prefix mismatch error")
	}
	// Non-ASCII characters (Unicode folding attack like 'ﬁ' or 'ı') must be rejected
	if _, err := DecodePaperKey(ClaimKeyPrefix, "AGCK1-ﬁ"+formatted[7:]); err == nil {
		t.Fatal("expected non-ASCII rejection")
	}
	// Wrong symbol lengths (54 / 56 chars)
	if _, err := DecodePaperKey(ClaimKeyPrefix, formatted[:len(formatted)-1]); err == nil {
		t.Fatal("expected length error for 54 symbols")
	}
	if _, err := DecodePaperKey(ClaimKeyPrefix, formatted+"A"); err == nil {
		t.Fatal("expected length error for 56 symbols")
	}
	// Single-character typo must trigger CRC-16 checksum failure
	corrupted := []byte(formatted)
	idx := len(corrupted) - 2
	if corrupted[idx] == 'A' {
		corrupted[idx] = 'B'
	} else {
		corrupted[idx] = 'A'
	}
	if _, err := DecodePaperKey(ClaimKeyPrefix, string(corrupted)); !errors.Is(err, ErrInvalidChecksum) && !errors.Is(err, ErrInvalidEncodedKey) {
		t.Fatalf("expected checksum/format error for single typo, got %v", err)
	}
}

func TestOpenAES256GCMNegativeCases(t *testing.T) {
	key, _ := RandomBytes(32)
	aad := []byte("aad-1")
	nonce, ct, err := SealAES256GCM(key, []byte("secret"), aad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAES256GCM(key, nonce, ct, []byte("aad-2")); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("wrong AAD should fail decryption, got %v", err)
	}
	if _, err := OpenAES256GCM(key, nonce[:11], ct, aad); !errors.Is(err, ErrInvalidNonceLength) {
		t.Fatalf("short nonce should fail, got %v", err)
	}
	if _, err := OpenAES256GCM(key, nonce, ct[:15], aad); !errors.Is(err, ErrCiphertextTooShort) {
		t.Fatalf("truncated tag should fail, got %v", err)
	}
}

func TestArgon2idParamsBounds(t *testing.T) {
	salt, _ := RandomBytes(SaltSize)
	badCases := []Argon2idParams{
		{MemoryKiB: 16384, Time: 3, Threads: 1},  // below spec minimum
		{MemoryKiB: 65536, Time: 2, Threads: 1},  // time below minimum
		{MemoryKiB: 500000, Time: 3, Threads: 1}, // OOM DoS above max
		{MemoryKiB: 65536, Time: 99, Threads: 1}, // CPU DoS above max
		{MemoryKiB: 65536, Time: 3, Threads: 16}, // threads above max
		{MemoryKiB: 65536, Time: 3, Threads: 0},  // zero threads
	}
	for _, p := range badCases {
		if _, err := DeriveArgon2idKey([]byte("high-entropy-passphrase"), salt, p); !errors.Is(err, ErrInvalidKDFParams) {
			t.Errorf("expected ErrInvalidKDFParams for %+v, got %v", p, err)
		}
	}

	k1, err := DeriveArgon2idKey([]byte("high-entropy-passphrase"), salt, DefaultArgon2idParams())
	if err != nil || len(k1) != KeySize256 {
		t.Fatalf("default argon2id derive failed: %v", err)
	}
}

func TestOwnerKeyWrappingAndPassphraseRotation(t *testing.T) {
	oldMasterKEK, _ := RandomBytes(32)
	newMasterKEK, _ := RandomBytes(32)
	vaultKEK, _ := RandomBytes(32)

	aad := LenPrefix([]byte("afterglow-vault-kek-v1"))
	oldEnv, err := WrapKeyWithKEK(oldMasterKEK, vaultKEK, aad)
	if err != nil {
		t.Fatal(err)
	}
	newEnv, err := RewrapVaultKEK(oldMasterKEK, newMasterKEK, oldEnv)
	if err != nil {
		t.Fatal(err)
	}
	unwrapped, err := UnwrapKeyWithKEK(newMasterKEK, newEnv, aad)
	if err != nil || !bytes.Equal(unwrapped, vaultKEK) {
		t.Fatalf("rewrapped VaultKEK mismatch: %v", err)
	}
	if _, err := UnwrapKeyWithKEK(oldMasterKEK, newEnv, aad); err == nil {
		t.Fatal("old MasterKEK must not unwrap re-wrapped VaultKEK")
	}
}

func TestBundleSignVerifyStrictParsingAndSignatureFirstOrder(t *testing.T) {
	ownerPub, ownerPriv, _ := GenerateOwnerSignKeyPair()
	_, attackerPriv, _ := GenerateOwnerSignKeyPair()
	ownerKEK, _ := RandomBytes(32)
	claimKey, _ := RandomBytes(32)
	plaintext := []byte(`{"title":"给家人的信","body":"平安顺遂。"}`)

	created, err := CreateSignedBundle(BundleCreateParams{
		BundleID:         "bnd-001",
		ReleaseID:        "rel-001",
		IsDrill:          false,
		ItemID:           "item-001",
		ItemVersion:      1,
		CreatedAt:        time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC),
		RecipientID:      "rcpt-mom",
		RecipientLabel:   "母亲",
		OwnerSignPriv:    ownerPriv,
		IncludeOwnerWrap: true,
		OwnerVaultKEK:    ownerKEK,
		ClaimKey:         claimKey,
		Plaintext:        plaintext,
	})
	if err != nil {
		t.Fatalf("CreateSignedBundle: %v", err)
	}

	// Owner wrap envelope must roundtrip and decrypt the exact same payload
	if created.WrappedDEKOwner == nil {
		t.Fatal("expected non-nil WrappedDEKOwner")
	}
	ownerDEK, err := OpenWrappedDEKOwner(ownerKEK, "item-001", 1, *created.WrappedDEKOwner)
	if err != nil {
		t.Fatalf("OpenWrappedDEKOwner: %v", err)
	}
	pNonce, _ := DecodeBase64URL(created.SignedBundle.Manifest.Payload.NonceB64URL)
	pCT, _ := DecodeBase64URL(created.SignedBundle.Manifest.Payload.CiphertextB64URL)
	pAAD, _ := DecodeBase64URL(created.SignedBundle.Manifest.Payload.AADB64URL)
	ownerPT, err := OpenAES256GCM(ownerDEK, pNonce, pCT, pAAD)
	if err != nil || !bytes.Equal(ownerPT, plaintext) {
		t.Fatalf("owner DEK failed to decrypt payload: %v", err)
	}

	// 1. expectedOwnerPub == nil MUST be rejected (fixes P1-2 / P1-4)
	if err := ValidateAndVerifySignedBundle(nil, created.SignedBundle); !errors.Is(err, ErrOwnerPubMismatch) {
		t.Fatalf("nil expectedOwnerPub must fail with ErrOwnerPubMismatch, got %v", err)
	}

	// 2. Signature verification MUST happen BEFORE payload decoding/hashing (fixes P1-2)
	badSigAndBadPayload := created.SignedBundle
	badSigAndBadPayload.OwnerSignatureB64URL = EncodeBase64URL(bytes.Repeat([]byte{0xAA}, ed25519.SignatureSize))
	badSigAndBadPayload.Manifest.Payload.CiphertextB64URL = "!!!not-base64!!!"
	if err := ValidateAndVerifySignedBundle(ownerPub, badSigAndBadPayload); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature before touching invalid payload, got %v", err)
	}

	// 3. Forged bundle signed by attacker key must fail against paper card ownerPub
	forged, err := CreateSignedBundle(BundleCreateParams{
		BundleID:       "bnd-forged",
		ReleaseID:      "rel-forged",
		ItemID:         "item-001",
		ItemVersion:    1,
		CreatedAt:      time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC),
		RecipientID:    "rcpt-mom",
		RecipientLabel: "母亲",
		OwnerSignPriv:  attackerPriv,
		ClaimKey:       claimKey,
		Plaintext:      []byte("fake"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptSignedBundle(ownerPub, claimKey, forged.SignedBundle); !errors.Is(err, ErrOwnerPubMismatch) {
		t.Fatalf("expected ErrOwnerPubMismatch, got %v", err)
	}

	// 4. Strict JSON parser rejects unknown fields and duplicate keys
	rawOK, _ := json.Marshal(created.SignedBundle)
	if _, err := ParseSignedBundleStrict(rawOK); err != nil {
		t.Fatalf("ParseSignedBundleStrict valid: %v", err)
	}
	withExtra := strings.Replace(string(rawOK), `"is_drill":false`, `"is_drill":false,"_extra":1`, 1)
	if _, err := ParseSignedBundleStrict([]byte(withExtra)); !errors.Is(err, ErrUnknownBundleField) {
		t.Fatalf("expected ErrUnknownBundleField for extra field, got %v", err)
	}
	withDup := strings.Replace(string(rawOK), `"is_drill":false`, `"is_drill":false,"is_drill":true`, 1)
	if _, err := ParseSignedBundleStrict([]byte(withDup)); !errors.Is(err, ErrUnknownBundleField) {
		t.Fatalf("expected ErrUnknownBundleField for duplicate key, got %v", err)
	}
}

// TestRevocationAndRotationCryptoTruthTable verifies all cryptographic rows of CRYPTO_SPEC.md Section 4.
// (System side effects such as Outbox cancellation & SQLite transactions are tested in M2/M3.)
func TestRevocationAndRotationCryptoTruthTable(t *testing.T) {
	ownerPub, ownerPriv, _ := GenerateOwnerSignKeyPair()
	ownerKEK, _ := RandomBytes(32)
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)

	cardAOld, _ := RandomBytes(32)
	cardANew, _ := RandomBytes(32)
	cardB, _ := RandomBytes(32)

	// Row 1: Initial creation (v1) + Edit item without rotating cards (v2)
	v1, err := ReKeyItemForRecipients(ownerPriv, ownerKEK, "item-shared", 1, "rel-1", false, now, []byte("v1"), []RecipientGrantSpec{
		{BundleID: "b-a-v1", RecipientID: "rcpt-A", RecipientLabel: "A", ClaimKey: cardAOld},
		{BundleID: "b-b-v1", RecipientID: "rcpt-B", RecipientLabel: "B", ClaimKey: cardB},
	})
	if err != nil {
		t.Fatal(err)
	}
	v2Edit, err := ReKeyItemForRecipients(ownerPriv, ownerKEK, "item-shared", 2, "rel-2", false, now.Add(time.Minute), []byte("v2 edited"), []RecipientGrantSpec{
		{BundleID: "b-a-v2", RecipientID: "rcpt-A", RecipientLabel: "A", ClaimKey: cardAOld},
		{BundleID: "b-b-v2", RecipientID: "rcpt-B", RecipientLabel: "B", ClaimKey: cardB},
	})
	if err != nil {
		t.Fatal(err)
	}
	dek1, err := OpenWrappedDEKOwner(ownerKEK, "item-shared", 1, v1.WrappedDEKOwner)
	if err != nil {
		t.Fatal(err)
	}
	dek2, err := OpenWrappedDEKOwner(ownerKEK, "item-shared", 2, v2Edit.WrappedDEKOwner)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(dek1, dek2) {
		t.Fatal("editing an item MUST generate a brand-new DEK")
	}

	// Row 2: Rotate lost card for A (v3)
	v3Rot, err := ReKeyItemForRecipients(ownerPriv, ownerKEK, "item-shared", 3, "rel-3", false, now.Add(time.Hour), []byte("v3 rotated"), []RecipientGrantSpec{
		{BundleID: "b-a-v3", RecipientID: "rcpt-A", RecipientLabel: "A", ClaimKey: cardANew},
		{BundleID: "b-b-v3", RecipientID: "rcpt-B", RecipientLabel: "B", ClaimKey: cardB},
	})
	if err != nil {
		t.Fatal(err)
	}
	dek3, err := OpenWrappedDEKOwner(ownerKEK, "item-shared", 3, v3Rot.WrappedDEKOwner)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(dek2, dek3) {
		t.Fatal("rotating a card MUST generate a brand-new DEK")
	}
	if _, err := DecryptSignedBundle(ownerPub, cardAOld, v1.Grants["rcpt-A"]); err != nil {
		t.Fatalf("old card decrypts old leaked bundle: %v", err)
	}
	if _, err := DecryptSignedBundle(ownerPub, cardANew, v1.Grants["rcpt-A"]); err == nil {
		t.Fatal("new card must NOT decrypt old bundle")
	}
	if _, err := DecryptSignedBundle(ownerPub, cardAOld, v3Rot.Grants["rcpt-A"]); err == nil {
		t.Fatal("old card must NOT decrypt new bundle")
	}
	if pt, err := DecryptSignedBundle(ownerPub, cardANew, v3Rot.Grants["rcpt-A"]); err != nil || string(pt) != "v3 rotated" {
		t.Fatalf("new card must decrypt new bundle: %v", err)
	}
	if pt, err := DecryptSignedBundle(ownerPub, cardB, v3Rot.Grants["rcpt-B"]); err != nil || string(pt) != "v3 rotated" {
		t.Fatalf("B keeps card and decrypts v3: %v", err)
	}

	// Row 3: Revoke A completely (v4 only has B)
	v4Rev, err := ReKeyItemForRecipients(ownerPriv, ownerKEK, "item-shared", 4, "rel-4", false, now.Add(2*time.Hour), []byte("v4 revoked A"), []RecipientGrantSpec{
		{BundleID: "b-b-v4", RecipientID: "rcpt-B", RecipientLabel: "B", ClaimKey: cardB},
	})
	if err != nil {
		t.Fatal(err)
	}
	dek4, err := OpenWrappedDEKOwner(ownerKEK, "item-shared", 4, v4Rev.WrappedDEKOwner)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(dek3, dek4) {
		t.Fatal("revoking a recipient MUST generate a brand-new DEK")
	}
	if _, exists := v4Rev.Grants["rcpt-A"]; exists {
		t.Fatal("revoked A must not have a grant")
	}
	if _, err := DecryptSignedBundle(ownerPub, cardAOld, v4Rev.Grants["rcpt-B"]); err == nil {
		t.Fatal("revoked A old card must NOT decrypt v4")
	}
	if _, err := DecryptSignedBundle(ownerPub, cardANew, v4Rev.Grants["rcpt-B"]); err == nil {
		t.Fatal("revoked A new card must NOT decrypt v4")
	}
	if pt, err := DecryptSignedBundle(ownerPub, cardB, v4Rev.Grants["rcpt-B"]); err != nil || string(pt) != "v4 revoked A" {
		t.Fatalf("B must decrypt v4: %v", err)
	}
}

type GoldenVectorFile struct {
	SchemaVersion      string       `json:"schema_version"`
	CryptoSuite        string       `json:"crypto_suite"`
	Description        string       `json:"description"`
	OwnerSeedHex       string       `json:"owner_ed25519_seed_hex"`
	OwnerSignPubB64URL string       `json:"owner_sign_pub_b64url"`
	OwnerPubFPHex      string       `json:"owner_pub_fingerprint_hex"`
	ClaimKeyHex        string       `json:"claim_key_hex"`
	ClaimKeyPaper      string       `json:"claim_key_paper"`
	ClaimKeyID         string       `json:"claim_key_id"`
	ClaimEncKeyHex     string       `json:"claim_enc_key_hex"`
	RecoveryCodeHex    string       `json:"recovery_code_hex"`
	RecoveryCodePaper  string       `json:"recovery_code_paper"`
	RecoveryAuthKeyHex string       `json:"recovery_auth_key_hex"`
	RecoveryKEKHex     string       `json:"recovery_kek_hex"`
	PlaintextUTF8      string       `json:"plaintext_utf8"`
	SignedBundle       SignedBundle `json:"signed_bundle"`
	TamperedBundle     SignedBundle `json:"tampered_bundle"`
	WrongOwnerPubB64   string       `json:"wrong_owner_pub_b64url"`
}

func TestGenerateAndVerifyGoldenVectors(t *testing.T) {
	ownerSeed := bytes.Repeat([]byte{0x11}, ed25519.SeedSize)
	ownerPriv := ed25519.NewKeyFromSeed(ownerSeed)
	ownerPub := ownerPriv.Public().(ed25519.PublicKey)
	ownerFP, _ := ComputePublicKeyFingerprint(ownerPub)

	wrongSeed := bytes.Repeat([]byte{0x22}, ed25519.SeedSize)
	wrongPub := ed25519.NewKeyFromSeed(wrongSeed).Public().(ed25519.PublicKey)

	claimKey := make([]byte, 32)
	recoveryCode := make([]byte, 32)
	dek := make([]byte, 32)
	for i := 0; i < 32; i++ {
		claimKey[i] = byte(0x30 + i)
		recoveryCode[i] = byte(0x60 + i)
		dek[i] = byte(0x90 + i)
	}
	payloadNonce := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c}
	wrapNonce := []byte{0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c}

	claimPaper, err := EncodePaperKey(ClaimKeyPrefix, claimKey)
	if err != nil {
		t.Fatal(err)
	}
	recPaper, err := EncodePaperKey(RecoveryPrefix, recoveryCode)
	if err != nil {
		t.Fatal(err)
	}
	claimKeyID, _ := ComputeClaimKeyID(claimKey)
	claimEncKey, _ := DeriveClaimEncKey(claimKey)
	recAuth, recKEK, _ := DeriveRecoverySubkeys(recoveryCode)

	// Deliberately include U+2028, U+2029, HTML chars, and non-BMP emoji in RecipientLabel to prove cross-lang Canonical JSON alignment!
	recipientLabel := "Family-Drill\u2028\u2029<>&\"🔐"
	plaintext := "Afterglow Golden Vector v1 — 愿你平安，所有重要线索与密码说明在此。"
	created, err := createSignedBundleWithDEK(BundleCreateParams{
		BundleID:       "00000000-0000-4000-8000-000000000101",
		ReleaseID:      "00000000-0000-4000-8000-000000000201",
		IsDrill:        true,
		ItemID:         "00000000-0000-4000-8000-000000000301",
		ItemVersion:    1,
		CreatedAt:      time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC),
		RecipientID:    "00000000-0000-4000-8000-000000000401",
		RecipientLabel: recipientLabel,
		OwnerSignPriv:  ownerPriv,
		ClaimKey:       claimKey,
		Plaintext:      []byte(plaintext),
	}, dek, payloadNonce, wrapNonce)
	if err != nil {
		t.Fatal(err)
	}

	got, err := DecryptSignedBundle(ownerPub, claimKey, created.SignedBundle)
	if err != nil || string(got) != plaintext {
		t.Fatalf("decrypt golden vector failed: err=%v got=%q", err, string(got))
	}

	tampered := created.SignedBundle
	tampered.Manifest.RecipientLabel = "Tampered-Label"

	vec := GoldenVectorFile{
		SchemaVersion:      BundleSchemaVersion,
		CryptoSuite:        CryptoSuiteV1,
		Description:        "Deterministic cross-language golden vectors (with U+2028/U+2029, non-BMP emoji, and recovery subkeys) for Go, Web Crypto, and offline HTML decryptor.",
		OwnerSeedHex:       hex.EncodeToString(ownerSeed),
		OwnerSignPubB64URL: EncodeBase64URL(ownerPub),
		OwnerPubFPHex:      ownerFP,
		ClaimKeyHex:        hex.EncodeToString(claimKey),
		ClaimKeyPaper:      claimPaper,
		ClaimKeyID:         claimKeyID,
		ClaimEncKeyHex:     hex.EncodeToString(claimEncKey),
		RecoveryCodeHex:    hex.EncodeToString(recoveryCode),
		RecoveryCodePaper:  recPaper,
		RecoveryAuthKeyHex: hex.EncodeToString(recAuth),
		RecoveryKEKHex:     hex.EncodeToString(recKEK),
		PlaintextUTF8:      plaintext,
		SignedBundle:       created.SignedBundle,
		TamperedBundle:     tampered,
		WrongOwnerPubB64:   EncodeBase64URL(wrongPub),
	}

	outPath := filepath.Join("..", "..", "..", "docs", "test-vectors", "crypto_v1_vectors.json")
	if os.Getenv("UPDATE_GOLDEN_VECTORS") == "1" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			t.Fatal(err)
		}
		data, err := json.MarshalIndent(vec, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, '\n')
		if err := os.WriteFile(outPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	diskBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("golden vector file missing (%s): %v", outPath, err)
	}
	var diskVec GoldenVectorFile
	if err := json.Unmarshal(diskBytes, &diskVec); err != nil {
		t.Fatalf("parse golden vector file: %v", err)
	}
	wantBytes, _ := json.Marshal(vec)
	gotBytes, _ := json.Marshal(diskVec)
	if !bytes.Equal(wantBytes, gotBytes) {
		t.Fatalf("committed golden vector drifted from current crypto implementation")
	}
}

func FuzzDecodePaperKey(f *testing.F) {
	f.Add("AGCK1", "AGCK1-00000-00000-00000-00000-00000-00000-00000-00000-00000-00000-00000")
	f.Add("AGRC1", "")
	f.Add("AGCK1", "AGCK1-ﬁ-bad")
	f.Fuzz(func(t *testing.T, prefix, input string) {
		_, _ = DecodePaperKey(prefix, input)
	})
}

func FuzzParseAndVerifyBundle(f *testing.F) {
	pub, _, _ := GenerateOwnerSignKeyPair()
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"manifest":{"schema_version":"afterglow.bundle.v1"}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		b, err := ParseSignedBundleStrict(raw)
		if err == nil {
			_ = ValidateAndVerifySignedBundle(pub, b)
		}
	})
}
