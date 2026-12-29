package engine

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"strings"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
)

const ephemeralTokenCipherPrefix = "agenc1:"

var ephemeralTokenAAD = []byte("afterglow-ephemeral-tok-v1")

// SetTokenEncryptionKey configures the 32-byte AES-256-GCM key used to encrypt
// ephemeral one-time tokens at rest in SQLite (outside the database file so a DB-only
// read leak cannot forge quick-checkin or witness verification links).
func (e *Engine) SetTokenEncryptionKey(key []byte) error {
	if len(key) != 32 {
		return fmt.Errorf("engine: token encryption key must be 32 bytes, got %d", len(key))
	}
	cp := make([]byte, 32)
	copy(cp, key)
	e.tokenEncKey = cp
	return nil
}

func (e *Engine) sealEphemeralToken(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if len(e.tokenEncKey) != 32 {
		return "", errors.New("engine: token encryption key not initialized")
	}
	block, err := aes.NewCipher(e.tokenEncKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce, err := agcrypto.RandomBytes(gcm.NonceSize())
	if err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(raw), ephemeralTokenAAD)
	combined := make([]byte, 0, len(nonce)+len(ct))
	combined = append(combined, nonce...)
	combined = append(combined, ct...)
	return ephemeralTokenCipherPrefix + agcrypto.EncodeBase64URL(combined), nil
}

func (e *Engine) openEphemeralToken(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	// Graceful backward compatibility for pre-upgrade plaintext rows.
	if !strings.HasPrefix(stored, ephemeralTokenCipherPrefix) {
		return stored, nil
	}
	if len(e.tokenEncKey) != 32 {
		return "", errors.New("engine: token encryption key not initialized")
	}
	rawBytes, err := agcrypto.DecodeBase64URL(strings.TrimPrefix(stored, ephemeralTokenCipherPrefix))
	if err != nil {
		return "", fmt.Errorf("engine: decode sealed token: %w", err)
	}
	block, err := aes.NewCipher(e.tokenEncKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(rawBytes) < gcm.NonceSize()+gcm.Overhead() {
		return "", errors.New("engine: sealed token truncated")
	}
	nonce := rawBytes[:gcm.NonceSize()]
	ct := rawBytes[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, ephemeralTokenAAD)
	if err != nil {
		return "", fmt.Errorf("engine: decrypt sealed token: %w", err)
	}
	return string(pt), nil
}
