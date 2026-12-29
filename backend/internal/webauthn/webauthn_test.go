package webauthn

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"testing"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
)

func cborUint(major byte, n uint64) []byte {
	var b bytes.Buffer
	m := major << 5
	switch {
	case n < 24:
		b.WriteByte(m | byte(n))
	case n <= 0xFF:
		b.WriteByte(m | 24)
		b.WriteByte(byte(n))
	case n <= 0xFFFF:
		b.WriteByte(m | 25)
		_ = binary.Write(&b, binary.BigEndian, uint16(n))
	case n <= 0xFFFFFFFF:
		b.WriteByte(m | 26)
		_ = binary.Write(&b, binary.BigEndian, uint32(n))
	default:
		b.WriteByte(m | 27)
		_ = binary.Write(&b, binary.BigEndian, n)
	}
	return b.Bytes()
}

func cborInt(n int64) []byte {
	if n >= 0 {
		return cborUint(0, uint64(n))
	}
	return cborUint(1, uint64(-1-n))
}

func cborBytes(p []byte) []byte {
	out := cborUint(2, uint64(len(p)))
	return append(out, p...)
}

func cborText(s string) []byte {
	out := cborUint(3, uint64(len(s)))
	return append(out, []byte(s)...)
}

func buildAttestationObject(rpID string, flags byte, signCount uint32, credID, coseKey []byte) string {
	rpHash := sha256.Sum256([]byte(rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(flags)
	_ = binary.Write(&authData, binary.BigEndian, signCount)
	authData.Write(make([]byte, 16)) // AAGUID
	_ = binary.Write(&authData, binary.BigEndian, uint16(len(credID)))
	authData.Write(credID)
	authData.Write(coseKey)

	var att bytes.Buffer
	att.Write(cborUint(5, 2)) // map of 2
	att.Write(cborText("fmt"))
	att.Write(cborText("none"))
	att.Write(cborText("authData"))
	att.Write(cborBytes(authData.Bytes()))
	return agcrypto.EncodeBase64URL(att.Bytes())
}

func buildClientDataB64(typ, challenge, origin string, crossOrigin bool) string {
	raw, _ := json.Marshal(map[string]any{
		"type":        typ,
		"challenge":   challenge,
		"origin":      origin,
		"crossOrigin": crossOrigin,
	})
	return agcrypto.EncodeBase64URL(raw)
}

func buildAssertionAuthData(rpID string, flags byte, signCount uint32) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	var b bytes.Buffer
	b.Write(rpHash[:])
	b.WriteByte(flags)
	_ = binary.Write(&b, binary.BigEndian, signCount)
	return b.Bytes()
}

func TestWebAuthnES256RegistrationAssertionAndSecurityRejections(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xb := make([]byte, 32)
	yb := make([]byte, 32)
	priv.X.FillBytes(xb)
	priv.Y.FillBytes(yb)

	// COSE EC2 P-256 key: {1: 2, 3: -7, -1: 1, -2: x, -3: y}
	var cose bytes.Buffer
	cose.Write(cborUint(5, 5))
	cose.Write(cborInt(1))
	cose.Write(cborInt(2))
	cose.Write(cborInt(3))
	cose.Write(cborInt(-7))
	cose.Write(cborInt(-1))
	cose.Write(cborInt(1))
	cose.Write(cborInt(-2))
	cose.Write(cborBytes(xb))
	cose.Write(cborInt(-3))
	cose.Write(cborBytes(yb))

	credIDBytes := []byte("cred-es256-touch-id-01")
	credID := agcrypto.EncodeBase64URL(credIDBytes)
	chal := "test-challenge-es256-001"
	rpID := "afterglow.local"
	origin := "https://afterglow.local"

	regRes, err := VerifyRegistration(RegistrationInput{
		ExpectedChallenge: chal,
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		CredentialID:      credID,
		ClientDataJSONB64: buildClientDataB64("webauthn.create", chal, origin, false),
		AttestationObjB64: buildAttestationObject(rpID, FlagUserPresent|FlagUserVerified|FlagAttestedData, 0, credIDBytes, cose.Bytes()),
	})
	if err != nil {
		t.Fatalf("ES256 registration failed: %v", err)
	}
	if regRes.PublicKey.Kty != "EC" || regRes.PublicKey.Alg != -7 {
		t.Fatalf("unexpected COSE key: %+v", regRes.PublicKey)
	}

	// Reject missing User Verification (UV) flag
	if _, err := VerifyRegistration(RegistrationInput{
		ExpectedChallenge: chal,
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		CredentialID:      credID,
		ClientDataJSONB64: buildClientDataB64("webauthn.create", chal, origin, false),
		AttestationObjB64: buildAttestationObject(rpID, FlagUserPresent|FlagAttestedData, 0, credIDBytes, cose.Bytes()),
	}); err != ErrUserNotVerified {
		t.Fatalf("expected ErrUserNotVerified without UV flag, got %v", err)
	}

	// Synced Passkey assertion (sign_count 0 -> 0 allowed per W3C spec!)
	authChal := "auth-chal-001"
	cdB64 := buildClientDataB64("webauthn.get", authChal, origin, false)
	cdRaw, _ := agcrypto.DecodeBase64URL(cdB64)
	cdHash := sha256.Sum256(cdRaw)
	ad := buildAssertionAuthData(rpID, FlagUserPresent|FlagUserVerified, 0)
	signed := append(append([]byte{}, ad...), cdHash[:]...)
	digest := sha256.Sum256(signed)
	sigDER, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatal(err)
	}

	aRes, err := VerifyAssertion(AssertionInput{
		ExpectedChallenge: authChal,
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		StoredPublicKey:   regRes.PublicKey,
		StoredSignCount:   0,
		ClientDataJSONB64: cdB64,
		AuthDataB64:       agcrypto.EncodeBase64URL(ad),
		SignatureB64:      agcrypto.EncodeBase64URL(sigDER),
	})
	if err != nil || aRes.NewSignCount != 0 {
		t.Fatalf("synced passkey assertion failed: res=%+v err=%v", aRes, err)
	}

	// Hardware key with sign_count=5 -> incoming 5 must be rejected (anti-clone!)
	ad5 := buildAssertionAuthData(rpID, FlagUserPresent|FlagUserVerified, 5)
	signed5 := append(append([]byte{}, ad5...), cdHash[:]...)
	digest5 := sha256.Sum256(signed5)
	sig5, _ := ecdsa.SignASN1(rand.Reader, priv, digest5[:])
	if _, err := VerifyAssertion(AssertionInput{
		ExpectedChallenge: authChal,
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		StoredPublicKey:   regRes.PublicKey,
		StoredSignCount:   5,
		ClientDataJSONB64: cdB64,
		AuthDataB64:       agcrypto.EncodeBase64URL(ad5),
		SignatureB64:      agcrypto.EncodeBase64URL(sig5),
	}); err != ErrSignCountRegression {
		t.Fatalf("expected ErrSignCountRegression, got %v", err)
	}

	// Cross-origin phishing attempt must be rejected
	if _, err := VerifyAssertion(AssertionInput{
		ExpectedChallenge: authChal,
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		StoredPublicKey:   regRes.PublicKey,
		StoredSignCount:   0,
		ClientDataJSONB64: buildClientDataB64("webauthn.get", authChal, origin, true),
		AuthDataB64:       agcrypto.EncodeBase64URL(ad),
		SignatureB64:      agcrypto.EncodeBase64URL(sigDER),
	}); err != ErrInvalidClientData {
		t.Fatalf("expected ErrInvalidClientData for crossOrigin=true, got %v", err)
	}
}

func TestWebAuthnEd25519AndRS256Support(t *testing.T) {
	rpID := "localhost"
	origin := "http://localhost:8080"

	// 1. Ed25519 (OKP, alg -8, crv 6)
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var coseEd bytes.Buffer
	coseEd.Write(cborUint(5, 4))
	coseEd.Write(cborInt(1))
	coseEd.Write(cborInt(1))
	coseEd.Write(cborInt(3))
	coseEd.Write(cborInt(-8))
	coseEd.Write(cborInt(-1))
	coseEd.Write(cborInt(6))
	coseEd.Write(cborInt(-2))
	coseEd.Write(cborBytes(edPub))

	credEd := []byte("cred-ed25519-01")
	regEd, err := VerifyRegistration(RegistrationInput{
		ExpectedChallenge: "chal-ed",
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		CredentialID:      agcrypto.EncodeBase64URL(credEd),
		ClientDataJSONB64: buildClientDataB64("webauthn.create", "chal-ed", origin, false),
		AttestationObjB64: buildAttestationObject(rpID, FlagUserPresent|FlagUserVerified|FlagAttestedData, 1, credEd, coseEd.Bytes()),
	})
	if err != nil {
		t.Fatalf("Ed25519 reg failed: %v", err)
	}
	cdB64 := buildClientDataB64("webauthn.get", "chal-ed-get", origin, false)
	cdRaw, _ := agcrypto.DecodeBase64URL(cdB64)
	cdHash := sha256.Sum256(cdRaw)
	ad := buildAssertionAuthData(rpID, FlagUserPresent|FlagUserVerified, 2)
	signed := append(append([]byte{}, ad...), cdHash[:]...)
	sigEd := ed25519.Sign(edPriv, signed)
	if _, err := VerifyAssertion(AssertionInput{
		ExpectedChallenge: "chal-ed-get",
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		StoredPublicKey:   regEd.PublicKey,
		StoredSignCount:   1,
		ClientDataJSONB64: cdB64,
		AuthDataB64:       agcrypto.EncodeBase64URL(ad),
		SignatureB64:      agcrypto.EncodeBase64URL(sigEd),
	}); err != nil {
		t.Fatalf("Ed25519 assertion failed: %v", err)
	}

	// 2. RS256 (RSA, alg -257)
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	eBytes := []byte{0x01, 0x00, 0x01} // 65537
	var coseRSA bytes.Buffer
	coseRSA.Write(cborUint(5, 4))
	coseRSA.Write(cborInt(1))
	coseRSA.Write(cborInt(3))
	coseRSA.Write(cborInt(3))
	coseRSA.Write(cborInt(-257))
	coseRSA.Write(cborInt(-1))
	coseRSA.Write(cborBytes(rsaPriv.N.Bytes()))
	coseRSA.Write(cborInt(-2))
	coseRSA.Write(cborBytes(eBytes))

	credRSA := []byte("cred-rsa-2048-01")
	regRSA, err := VerifyRegistration(RegistrationInput{
		ExpectedChallenge: "chal-rsa",
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		CredentialID:      agcrypto.EncodeBase64URL(credRSA),
		ClientDataJSONB64: buildClientDataB64("webauthn.create", "chal-rsa", origin, false),
		AttestationObjB64: buildAttestationObject(rpID, FlagUserPresent|FlagUserVerified|FlagAttestedData, 10, credRSA, coseRSA.Bytes()),
	})
	if err != nil {
		t.Fatalf("RS256 reg failed: %v", err)
	}
	cdRSAB64 := buildClientDataB64("webauthn.get", "chal-rsa-get", origin, false)
	cdRSARaw, _ := agcrypto.DecodeBase64URL(cdRSAB64)
	cdRSAHash := sha256.Sum256(cdRSARaw)
	adRSA := buildAssertionAuthData(rpID, FlagUserPresent|FlagUserVerified, 11)
	signedRSA := append(append([]byte{}, adRSA...), cdRSAHash[:]...)
	digestRSA := sha256.Sum256(signedRSA)
	sigRSA, err := rsa.SignPKCS1v15(rand.Reader, rsaPriv, crypto.SHA256, digestRSA[:])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAssertion(AssertionInput{
		ExpectedChallenge: "chal-rsa-get",
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		StoredPublicKey:   regRSA.PublicKey,
		StoredSignCount:   10,
		ClientDataJSONB64: cdRSAB64,
		AuthDataB64:       agcrypto.EncodeBase64URL(adRSA),
		SignatureB64:      agcrypto.EncodeBase64URL(sigRSA),
	}); err != nil {
		t.Fatalf("RS256 assertion failed: %v", err)
	}
}

func TestWebAuthnRegistrationWithTrailingExtensions(t *testing.T) {
	rpID := "afterglow.example.com"
	origin := "https://afterglow.example.com"
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	credID := []byte("ios-passkey-prf-01")
	xPad := make([]byte, 32)
	yPad := make([]byte, 32)
	priv.X.FillBytes(xPad)
	priv.Y.FillBytes(yPad)
	var coseBuf bytes.Buffer
	coseBuf.Write(cborUint(5, 5))
	coseBuf.Write(cborInt(1))
	coseBuf.Write(cborInt(2))
	coseBuf.Write(cborInt(3))
	coseBuf.Write(cborInt(-7))
	coseBuf.Write(cborInt(-1))
	coseBuf.Write(cborInt(1))
	coseBuf.Write(cborInt(-2))
	coseBuf.Write(cborBytes(xPad))
	coseBuf.Write(cborInt(-3))
	coseBuf.Write(cborBytes(yPad))
	coseKey := coseBuf.Bytes()

	// Simulate iOS Safari / Apple Passkey with ED=0x80 and trailing CBOR extension map {"hmac-secret": true}
	var extMap bytes.Buffer
	extMap.Write(cborUint(5, 1))
	extMap.Write(cborText("hmac-secret"))
	extMap.WriteByte(0xf5) // CBOR true

	coseWithExt := append(append([]byte{}, coseKey...), extMap.Bytes()...)
	flagsWithED := FlagUserPresent | FlagUserVerified | FlagAttestedData | FlagExtensionData
	regRes, err := VerifyRegistration(RegistrationInput{
		ExpectedChallenge: "ios-chal-01",
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		CredentialID:      agcrypto.EncodeBase64URL(credID),
		ClientDataJSONB64: buildClientDataB64("webauthn.create", "ios-chal-01", origin, false),
		AttestationObjB64: buildAttestationObject(rpID, flagsWithED, 0, credID, coseWithExt),
	})
	if err != nil {
		t.Fatalf("expected iOS registration with ED extension map to succeed, got %v", err)
	}
	if regRes.PublicKey.Kty != "EC" || regRes.PublicKey.Alg != -7 {
		t.Fatalf("unexpected parsed public key: %+v", regRes.PublicKey)
	}

	// Trailing bytes MUST still be rejected when ED flag is NOT set
	flagsNoED := FlagUserPresent | FlagUserVerified | FlagAttestedData
	if _, err := VerifyRegistration(RegistrationInput{
		ExpectedChallenge: "ios-chal-02",
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		CredentialID:      agcrypto.EncodeBase64URL(credID),
		ClientDataJSONB64: buildClientDataB64("webauthn.create", "ios-chal-02", origin, false),
		AttestationObjB64: buildAttestationObject(rpID, flagsNoED, 0, credID, coseWithExt),
	}); err != ErrInvalidCBOR {
		t.Fatalf("expected ErrInvalidCBOR when ED=0 with trailing bytes, got %v", err)
	}
}
