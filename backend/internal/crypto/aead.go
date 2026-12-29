package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
)

const (
	AESGCMNonceSize = 12
	AESGCMTagSize   = 16
)

var (
	ErrInvalidNonceLength = errors.New("crypto: invalid AES-GCM nonce length")
	ErrCiphertextTooShort = errors.New("crypto: ciphertext shorter than authentication tag")
	ErrDecryptionFailed   = errors.New("crypto: authenticated decryption failed")
)

// SealAES256GCM encrypts plaintext with AES-256-GCM using a freshly generated 96-bit CSPRNG nonce.
func SealAES256GCM(key, plaintext, aad []byte) (nonce []byte, ciphertext []byte, err error) {
	nonce, err = RandomBytes(AESGCMNonceSize)
	if err != nil {
		return nil, nil, err
	}
	ct, err := sealAES256GCMWithExplicitNonce(key, nonce, plaintext, aad)
	if err != nil {
		return nil, nil, err
	}
	return nonce, ct, nil
}

// sealAES256GCMWithExplicitNonce is unexported so callers cannot accidentally reuse nonces in production.
// It is only used internally and by deterministic golden vector tests.
func sealAES256GCMWithExplicitNonce(key, nonce, plaintext, aad []byte) ([]byte, error) {
	if len(key) != KeySize256 {
		return nil, fmt.Errorf("%w: expected 32 bytes, got %d", ErrInvalidKeyLength, len(key))
	}
	if len(nonce) != AESGCMNonceSize {
		return nil, fmt.Errorf("%w: expected %d bytes, got %d", ErrInvalidNonceLength, AESGCMNonceSize, len(nonce))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("crypto: aes init failed: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("crypto: gcm init failed: %w", err)
	}
	return aead.Seal(nil, nonce, plaintext, aad), nil
}

// OpenAES256GCM authenticates and decrypts AES-256-GCM ciphertext.
func OpenAES256GCM(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	if len(key) != KeySize256 {
		return nil, fmt.Errorf("%w: expected 32 bytes, got %d", ErrInvalidKeyLength, len(key))
	}
	if len(nonce) != AESGCMNonceSize {
		return nil, fmt.Errorf("%w: expected %d bytes, got %d", ErrInvalidNonceLength, AESGCMNonceSize, len(nonce))
	}
	if len(ciphertext) < AESGCMTagSize {
		return nil, ErrCiphertextTooShort
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("crypto: aes init failed: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("crypto: gcm init failed: %w", err)
	}
	pt, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecryptionFailed
	}
	return pt, nil
}
