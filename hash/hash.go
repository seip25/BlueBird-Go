// Package hash hashes and verifies passwords.
//
// Make uses argon2id (PHC string format). Verify also understands bcrypt
// ($2a$, $2b$, $2y$ — Laravel, Node) and the scrypt format used by
// @seip/nextjs ($scrypt$N=16384,r=8,p=1$salt$hash), so users can be migrated
// from other systems and re-hashed on their next login (NeedsRehash).
package hash

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/scrypt"
)

// Params are the argon2id parameters. Defaults follow the OWASP
// recommendation (19 MiB, 2 iterations, 1 thread): safe and cheap enough for
// a small VPS.
type Params struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	SaltLen uint32
	KeyLen  uint32
}

// Default are the parameters used by Make.
var Default = Params{Memory: 19 * 1024, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}

// ErrInvalidHash is returned for strings that are not a known hash format.
var ErrInvalidHash = errors.New("hash: invalid or unsupported hash")

// Limits of the parameters accepted by Verify. A hash that asks for more is
// rejected: it could come from a user (a password that already looks like a
// hash) and would exhaust the memory or CPU of the server.
const (
	maxArgonMemory  = 256 * 1024 // KiB
	maxArgonTime    = 16
	maxArgonThreads = 16
	maxBcryptCost   = 15
	maxScryptMemory = 256 << 20 // bytes: 128·N·r
	maxScryptP      = 16
	maxKeyLen       = 128
)

var b64 = base64.RawStdEncoding

// Make hashes a password with argon2id.
func Make(password string) (string, error) {
	return MakeWith(password, Default)
}

// MakeWith hashes a password with custom argon2id parameters.
func MakeWith(password string, p Params) (string, error) {
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Time, p.Threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// MustMake is Make that panics on error (seeds, tests).
func MustMake(password string) string {
	h, err := Make(password)
	if err != nil {
		panic(err)
	}
	return h
}

// Bcrypt hashes a password with bcrypt (cost 0 = default 12).
func Bcrypt(password string, cost int) (string, error) {
	if cost == 0 {
		cost = 12
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	return string(h), err
}

// IsHashed reports whether s looks like a supported hash.
func IsHashed(s string) bool {
	return strings.HasPrefix(s, "$argon2id$") || strings.HasPrefix(s, "$2a$") ||
		strings.HasPrefix(s, "$2b$") || strings.HasPrefix(s, "$2y$") || strings.HasPrefix(s, "$scrypt$")
}

// Verify compares a password with a hash in constant time.
func Verify(password, hashed string) bool {
	switch {
	case strings.HasPrefix(hashed, "$argon2id$"):
		return verifyArgon(password, hashed)
	case strings.HasPrefix(hashed, "$2a$"), strings.HasPrefix(hashed, "$2b$"), strings.HasPrefix(hashed, "$2y$"):
		h := hashed
		if strings.HasPrefix(h, "$2y$") { // PHP variant, same algorithm
			h = "$2a$" + h[4:]
		}
		if cost, err := bcrypt.Cost([]byte(h)); err != nil || cost > maxBcryptCost {
			return false
		}
		return bcrypt.CompareHashAndPassword([]byte(h), []byte(password)) == nil
	case strings.HasPrefix(hashed, "$scrypt$"):
		return verifyScrypt(password, hashed)
	}
	return false
}

// NeedsRehash reports whether hashed should be replaced by a fresh Make()
// (other algorithm or weaker parameters).
func NeedsRehash(hashed string) bool {
	if !strings.HasPrefix(hashed, "$argon2id$") {
		return true
	}
	p, _, _, err := parseArgon(hashed)
	if err != nil {
		return true
	}
	return p.Memory < Default.Memory || p.Time < Default.Time || p.Threads < Default.Threads
}

func parseArgon(h string) (Params, []byte, []byte, error) {
	parts := strings.Split(h, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", salt, key
	if len(parts) != 6 {
		return Params{}, nil, nil, ErrInvalidHash
	}
	var p Params
	var t, m uint32
	var th uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &th); err != nil {
		return p, nil, nil, ErrInvalidHash
	}
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return p, nil, nil, ErrInvalidHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil {
		return p, nil, nil, ErrInvalidHash
	}
	p = Params{Memory: m, Time: t, Threads: th, SaltLen: uint32(len(salt)), KeyLen: uint32(len(key))}
	return p, salt, key, nil
}

func verifyArgon(password, hashed string) bool {
	p, salt, key, err := parseArgon(hashed)
	if err != nil || p.Threads == 0 || p.Threads > maxArgonThreads || p.Time == 0 || p.Time > maxArgonTime ||
		p.Memory > maxArgonMemory || len(key) < 16 || len(key) > maxKeyLen {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	return subtle.ConstantTimeCompare(got, key) == 1
}

// verifyScrypt accepts "$scrypt$N=16384,r=8,p=1$<salt>$<hash>" with salt and
// hash encoded as hex or base64 (best effort compatibility with Node apps).
func verifyScrypt(password, hashed string) bool {
	parts := strings.Split(hashed, "$")
	if len(parts) != 5 {
		return false
	}
	n, r, p := 16384, 8, 1
	for _, kv := range strings.Split(parts[2], ",") {
		k, v, _ := strings.Cut(kv, "=")
		iv, err := strconv.Atoi(v)
		if err != nil {
			return false
		}
		switch strings.ToLower(k) {
		case "n":
			n = iv
		case "r":
			r = iv
		case "p":
			p = iv
		}
	}
	want := decodeAny(parts[4])
	if len(want) < 16 || len(want) > maxKeyLen ||
		n < 2 || r < 1 || p < 1 || p > maxScryptP || n > maxScryptMemory/128 || r > maxScryptMemory/128/n {
		return false
	}
	salts := [][]byte{[]byte(parts[3])}
	if d := decodeAny(parts[3]); d != nil {
		salts = append([][]byte{d}, salts...)
	}
	for _, salt := range salts {
		got, err := scrypt.Key([]byte(password), salt, n, r, p, len(want))
		if err == nil && subtle.ConstantTimeCompare(got, want) == 1 {
			return true
		}
	}
	return false
}

func decodeAny(s string) []byte {
	if b, err := hex.DecodeString(s); err == nil && len(s)%2 == 0 {
		return b
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b
		}
	}
	return nil
}

var dummy = sync.OnceValue(func() string { return MustMake("bluebird") })

// VerifyDummy spends the same time as Verify. Call it when the account does not
// exist, so the response time does not reveal which emails are registered. It
// always returns false.
func VerifyDummy(password string) bool {
	Verify(password, dummy())
	return false
}
