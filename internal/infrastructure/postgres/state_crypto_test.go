package postgres_test

import (
	"bytes"
	"testing"

	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/postgres"
)

func testKey(fill byte) []byte {
	return bytes.Repeat([]byte{fill}, 32)
}

func TestStateCipherRoundTripAndRandomNonce(t *testing.T) {
	c, err := postgres.NewStateCipher(testKey(0x11))
	if err != nil {
		t.Fatalf("NewStateCipher: %v", err)
	}
	plain := []byte("synthetic-session-state-payload-with-cv-passage")

	ct1, err := c.Encrypt("sess-1", plain)
	if err != nil {
		t.Fatalf("Encrypt 1: %v", err)
	}
	ct2, err := c.Encrypt("sess-1", plain)
	if err != nil {
		t.Fatalf("Encrypt 2: %v", err)
	}
	if bytes.Contains(ct1, plain) {
		t.Fatalf("ciphertext must not contain plaintext")
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatalf("two encryptions of the same plaintext must use fresh random nonces")
	}

	got, err := c.Decrypt("sess-1", ct1)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("round-trip mismatch: got %q, want %q", got, plain)
	}
}

func TestStateCipherLegacyPlainAndEmpty(t *testing.T) {
	c, err := postgres.NewStateCipher(testKey(0x22))
	if err != nil {
		t.Fatalf("NewStateCipher: %v", err)
	}

	legacy := []byte("legacy-unencrypted-protobuf-bytes")
	got, err := c.Decrypt("sess-1", legacy)
	if err != nil {
		t.Fatalf("Decrypt legacy plain with cipher: %v", err)
	}
	if !bytes.Equal(got, legacy) {
		t.Fatalf("legacy mismatch: got %q, want %q", got, legacy)
	}

	// Nil cipher (no key configured) reads legacy plain and empty cleanly.
	var nilCipher *postgres.StateCipher
	got, err = nilCipher.Decrypt("sess-1", legacy)
	if err != nil || !bytes.Equal(got, legacy) {
		t.Fatalf("nil cipher Decrypt legacy: got %q err=%v", got, err)
	}
	got, err = c.Decrypt("sess-1", []byte{})
	if err != nil || len(got) != 0 {
		t.Fatalf("Decrypt empty with cipher: got %x err=%v", got, err)
	}
	got, err = nilCipher.Decrypt("sess-1", []byte{})
	if err != nil || len(got) != 0 {
		t.Fatalf("Decrypt empty with nil cipher: got %x err=%v", got, err)
	}
}

func TestStateCipherRejectsNoKeyWrongKeyTamperedAndMovedSession(t *testing.T) {
	c1, err := postgres.NewStateCipher(testKey(0x33))
	if err != nil {
		t.Fatalf("NewStateCipher 1: %v", err)
	}
	c2, err := postgres.NewStateCipher(testKey(0x44))
	if err != nil {
		t.Fatalf("NewStateCipher 2: %v", err)
	}

	ct, err := c1.Encrypt("sess-a", []byte("synthetic-secret-state"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	// Encrypted value with no key configured.
	var nilCipher *postgres.StateCipher
	if out, err := nilCipher.Decrypt("sess-a", ct); err == nil || len(out) != 0 {
		t.Fatalf("expected error with nil cipher, got out=%x err=%v", out, err)
	}

	// Wrong key.
	if out, err := c2.Decrypt("sess-a", ct); err == nil || len(out) != 0 {
		t.Fatalf("expected error with wrong key, got out=%x err=%v", out, err)
	}

	// Changed bytes (flip a byte in ciphertext).
	tampered := bytes.Clone(ct)
	tampered[len(tampered)-1] ^= 0xff
	if out, err := c1.Decrypt("sess-a", tampered); err == nil || len(out) != 0 {
		t.Fatalf("expected error for tampered ciphertext, got out=%x err=%v", out, err)
	}

	// Truncated ciphertext with valid prefix.
	if out, err := c1.Decrypt("sess-a", ct[:8]); err == nil || len(out) != 0 {
		t.Fatalf("expected error for truncated ciphertext, got out=%x err=%v", out, err)
	}

	// State moved to another session ID (AAD mismatch).
	if out, err := c1.Decrypt("sess-b", ct); err == nil || len(out) != 0 {
		t.Fatalf("expected error when decrypting under different session ID, got out=%x err=%v", out, err)
	}
}

func TestNewStateCipherRejectsInvalidKeyLength(t *testing.T) {
	if _, err := postgres.NewStateCipher([]byte("too-short")); err == nil {
		t.Fatalf("expected error for short key")
	}
}
