package hash

import (
	"encoding/hex"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/scrypt"
)

func TestArgon(t *testing.T) {
	h, err := Make("Secreta123")
	if err != nil || !IsHashed(h) || !Verify("Secreta123", h) || Verify("otra", h) || NeedsRehash(h) {
		t.Fatalf("argon2id failed: %s %v", h, err)
	}
}

func TestLegacy(t *testing.T) {
	b, _ := bcrypt.GenerateFromPassword([]byte("pw"), 4)
	php := "$2y$" + string(b)[4:]
	if !Verify("pw", string(b)) || !Verify("pw", php) || !NeedsRehash(string(b)) {
		t.Fatal("bcrypt")
	}
	salt := []byte("0123456789abcdef")
	key, _ := scrypt.Key([]byte("pw"), salt, 16384, 8, 1, 64)
	s := "$scrypt$N=16384,r=8,p=1$" + hex.EncodeToString(salt) + "$" + hex.EncodeToString(key)
	if !Verify("pw", s) || Verify("x", s) {
		t.Fatal("scrypt")
	}
}
