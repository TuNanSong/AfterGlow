package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/hkdf"
)

const (
	KeySize256 = 32
	SaltSize   = 32

	DefaultArgon2MemoryKiB = 65536
	DefaultArgon2Time      = 3
	DefaultArgon2Threads   = 1

	// Enforce CRYPTO_SPEC.md minimum security baseline AND upper bounds to prevent OOM/CPU DoS.
	MinArgon2MemoryKiB = 65536
	MaxArgon2MemoryKiB = 262144 // 256 MiB
	MinArgon2Time      = 3
	MaxArgon2Time      = 10
	MinArgon2Threads   = 1
	MaxArgon2Threads   = 4

	hkdfRecoverySalt     = "afterglow-rec-v1"
	hkdfRecoveryAuthInfo = "recovery-auth-v1"
	hkdfRecoveryKEKInfo  = "recovery-kek-v1"

	hkdfClaimSalt    = "afterglow-claim-v1"
	hkdfClaimDEKInfo = "dek-wrap-v1"
	claimIDDomain    = "afterglow-claim-id-v1"

	hkdfPasskeyKEKInfo = "afterglow-passkey-kek-v1"
)

var (
	ErrInvalidKeyLength  = errors.New("crypto: invalid key length")
	ErrInvalidSaltLength = errors.New("crypto: invalid salt length")
	ErrInvalidKDFParams  = errors.New("crypto: argon2id parameters outside allowed security bounds")
	ErrEmptyPassphrase   = errors.New("crypto: passphrase must not be empty")
)

type Argon2idParams struct {
	MemoryKiB uint32 `json:"memory_kib"`
	Time      uint32 `json:"time"`
	Threads   uint8  `json:"threads"`
}

func DefaultArgon2idParams() Argon2idParams {
	return Argon2idParams{
		MemoryKiB: DefaultArgon2MemoryKiB,
		Time:      DefaultArgon2Time,
		Threads:   DefaultArgon2Threads,
	}
}

func (p Argon2idParams) Validate() error {
	if p.MemoryKiB < MinArgon2MemoryKiB || p.MemoryKiB > MaxArgon2MemoryKiB ||
		p.Time < MinArgon2Time || p.Time > MaxArgon2Time ||
		p.Threads < MinArgon2Threads || p.Threads > MaxArgon2Threads {
		return ErrInvalidKDFParams
	}
	return nil
}

// RandomBytes returns n cryptographically secure random bytes.
func RandomBytes(n int) ([]byte, error) {
	if n <= 0 {
		return nil, fmt.Errorf("crypto: invalid random length %d", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return nil, fmt.Errorf("crypto: csprng failure: %w", err)
	}
	return b, nil
}

// DeriveArgon2idKey derives a 32-byte key from a passphrase using Argon2id with bounded parameters.
func DeriveArgon2idKey(passphrase []byte, salt []byte, params Argon2idParams) ([]byte, error) {
	if len(passphrase) == 0 {
		return nil, ErrEmptyPassphrase
	}
	if len(salt) != SaltSize {
		return nil, fmt.Errorf("%w: expected %d bytes, got %d", ErrInvalidSaltLength, SaltSize, len(salt))
	}
	if err := params.Validate(); err != nil {
		return nil, err
	}
	key := argon2.IDKey(passphrase, salt, params.Time, params.MemoryKiB, params.Threads, KeySize256)
	return key, nil
}

// DeriveRecoverySubkeys splits a 32-byte RecoveryCode into domain-separated RecoveryAuthKey and RecoveryKEK.
// RecoveryAuthKey is sent to the server for recovery authentication; RecoveryKEK never leaves the client.
func DeriveRecoverySubkeys(recoveryCode []byte) (authKey []byte, kek []byte, err error) {
	if len(recoveryCode) != KeySize256 {
		return nil, nil, fmt.Errorf("%w: recovery code must be 32 bytes", ErrInvalidKeyLength)
	}
	authKey, err = hkdfDerive32(recoveryCode, []byte(hkdfRecoverySalt), []byte(hkdfRecoveryAuthInfo))
	if err != nil {
		return nil, nil, err
	}
	kek, err = hkdfDerive32(recoveryCode, []byte(hkdfRecoverySalt), []byte(hkdfRecoveryKEKInfo))
	if err != nil {
		clear(authKey)
		return nil, nil, err
	}
	return authKey, kek, nil
}

// DeriveClaimEncKey derives the 32-byte AES-256-GCM wrapping key from a recipient's 32-byte ClaimKey.
func DeriveClaimEncKey(claimKey []byte) ([]byte, error) {
	if len(claimKey) != KeySize256 {
		return nil, fmt.Errorf("%w: claim key must be 32 bytes", ErrInvalidKeyLength)
	}
	return hkdfDerive32(claimKey, []byte(hkdfClaimSalt), []byte(hkdfClaimDEKInfo))
}

// ComputeClaimKeyID returns the 8-byte (16 lowercase hex chars) non-reversible identifier for a ClaimKey.
func ComputeClaimKeyID(claimKey []byte) (string, error) {
	if len(claimKey) != KeySize256 {
		return "", fmt.Errorf("%w: claim key must be 32 bytes", ErrInvalidKeyLength)
	}
	h := sha256.New()
	h.Write([]byte(claimIDDomain))
	h.Write(claimKey)
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8]), nil
}

// ComputePublicKeyFingerprint returns the 8-byte (16 lowercase hex chars) display fingerprint for an Ed25519 public key.
func ComputePublicKeyFingerprint(pub []byte) (string, error) {
	if len(pub) != KeySize256 {
		return "", fmt.Errorf("%w: public key must be 32 bytes", ErrInvalidKeyLength)
	}
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8]), nil
}

// DerivePasskeyKEK derives the 32-byte AES-256-GCM wrapping key from a 32-byte WebAuthn PRF output and credential salt.
func DerivePasskeyKEK(prfOutput, prfSalt []byte) ([]byte, error) {
	if len(prfOutput) != KeySize256 {
		return nil, fmt.Errorf("%w: WebAuthn PRF output must be 32 bytes", ErrInvalidKeyLength)
	}
	if len(prfSalt) != SaltSize {
		return nil, fmt.Errorf("%w: WebAuthn PRF salt must be 32 bytes", ErrInvalidSaltLength)
	}
	return hkdfDerive32(prfOutput, prfSalt, []byte(hkdfPasskeyKEKInfo))
}

func hkdfDerive32(ikm, salt, info []byte) ([]byte, error) {
	r := hkdf.New(sha256.New, ikm, salt, info)
	out := make([]byte, KeySize256)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, fmt.Errorf("crypto: hkdf derive failed: %w", err)
	}
	return out, nil
}
