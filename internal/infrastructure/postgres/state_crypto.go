package postgres

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
)

// stateMagicV1 prefixes AES-256-GCM encrypted sessions.state blobs:
//
//	ISV1 (4 bytes) || nonce (12 bytes) || ciphertext+tag
//
// Any non-empty blob without this prefix is treated as legacy plaintext.
var stateMagicV1 = []byte("ISV1")

// StateCipher encrypts and decrypts sessions.state blobs at rest using
// AES-256-GCM with the session ID as additional authenticated data.
type StateCipher struct {
	gcm cipher.AEAD
}

// NewStateCipher constructs a StateCipher from a 32-byte AES-256 key.
func NewStateCipher(key []byte) (*StateCipher, error) {
	if len(key) != 32 {
		return nil, errors.New("state encryption key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm: %w", err)
	}
	return &StateCipher{gcm: gcm}, nil
}

// Encrypt encrypts plaintext for sessionID. A nil StateCipher or empty
// plaintext is returned unchanged (empty state stays 0 bytes).
func (c *StateCipher) Encrypt(sessionID string, plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return []byte{}, nil
	}
	if c == nil {
		return plaintext, nil
	}
	nonceSize := c.gcm.NonceSize()
	out := make([]byte, len(stateMagicV1)+nonceSize, len(stateMagicV1)+nonceSize+len(plaintext)+c.gcm.Overhead())
	copy(out, stateMagicV1)
	nonce := out[len(stateMagicV1) : len(stateMagicV1)+nonceSize]
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate state nonce: %w", err)
	}
	return c.gcm.Seal(out, nonce, plaintext, []byte(sessionID)), nil
}

// Decrypt decrypts stored state for sessionID. Empty blobs and legacy
// unprefixed plaintext blobs are returned as-is. Prefixed blobs require a
// configured StateCipher with the matching key and sessionID.
func (c *StateCipher) Decrypt(sessionID string, stored []byte) ([]byte, error) {
	if len(stored) == 0 {
		return []byte{}, nil
	}
	if !bytes.HasPrefix(stored, stateMagicV1) {
		return stored, nil
	}
	if c == nil {
		return nil, errors.New("session state is encrypted but INTERVIEW_ENCRYPTION_KEY is not configured")
	}
	nonceSize := c.gcm.NonceSize()
	minLen := len(stateMagicV1) + nonceSize + c.gcm.Overhead()
	if len(stored) < minLen {
		return nil, errors.New("decrypt session state: ciphertext is truncated")
	}
	nonce := stored[len(stateMagicV1) : len(stateMagicV1)+nonceSize]
	ciphertext := stored[len(stateMagicV1)+nonceSize:]
	plaintext, err := c.gcm.Open(nil, nonce, ciphertext, []byte(sessionID))
	if err != nil {
		return nil, errors.New("decrypt session state: authentication failed")
	}
	return plaintext, nil
}
