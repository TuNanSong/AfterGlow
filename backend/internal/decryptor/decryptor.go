package decryptor

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

//go:embed assets/afterglow-decrypt.html
var offlineHTML []byte

// HTMLBytes returns an immutable copy of the zero-external-dependency offline HTML decryptor.
func HTMLBytes() []byte {
	out := make([]byte, len(offlineHTML))
	copy(out, offlineHTML)
	return out
}

// SHA256Hex returns the lowercase hex SHA-256 digest of the embedded offline decryptor HTML.
func SHA256Hex() string {
	sum := sha256.Sum256(offlineHTML)
	return hex.EncodeToString(sum[:])
}
