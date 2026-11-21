// Package secretbox encrypts secrets kept in the database (such as IMAP
// passwords) with AES-256-GCM under the key SECRET_ENCRYPTION_KEY.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// KeySize is the size of the key in bytes (AES-256).
const KeySize = 32

// keyIDBytes is how many bytes of the key's SHA-256 name it: enough to
// tell keys apart, too few to help guessing it.
const keyIDBytes = 8

// Box seals and opens secrets with one key. It is safe for concurrent use.
type Box struct {
	aead  cipher.AEAD
	keyID string
}

// New returns a Box for key, which must be KeySize bytes.
func New(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("secret encryption key must be %d bytes, got %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating GCM: %w", err)
	}
	sum := sha256.Sum256(append([]byte("universal-go-api secretbox key id\x00"), key...))
	return &Box{aead: aead, keyID: hex.EncodeToString(sum[:keyIDBytes])}, nil
}

// KeyID names the key, so secrets sealed with another key are recognised.
func (b *Box) KeyID() string { return b.keyID }

// Seal encrypts plaintext. aad (such as the owning entity's ID) is
// authenticated but not encrypted: the secret opens only with the same aad,
// so it cannot be moved to another entity.
func (b *Box) Seal(plaintext []byte, aad string) (domain.SealedSecret, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return domain.SealedSecret{}, fmt.Errorf("creating nonce: %w", err)
	}
	return domain.SealedSecret{
		KeyID: b.keyID, Nonce: nonce, Ciphertext: b.aead.Seal(nil, nonce, plaintext, []byte(aad)),
	}, nil
}

// ErrWrongKey means a secret was sealed with another key.
var ErrWrongKey = errors.New("the secret was encrypted with another SECRET_ENCRYPTION_KEY")

// Open decrypts s, sealed with aad.
func (b *Box) Open(s domain.SealedSecret, aad string) ([]byte, error) {
	if s.KeyID != b.keyID {
		return nil, ErrWrongKey
	}
	if len(s.Nonce) != b.aead.NonceSize() {
		return nil, errors.New("decrypting secret: invalid nonce")
	}
	out, err := b.aead.Open(nil, s.Nonce, s.Ciphertext, []byte(aad))
	if err != nil {
		return nil, fmt.Errorf("decrypting secret: %w", err)
	}
	return out, nil
}
