// Package otp implements RFC 6238 TOTP (Google Authenticator), recovery codes,
// secret encryption via auth.Encrypt, and QR data URI generation.
package otp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/hash"
)

const (
	Period = 30
	Digits = 6
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateSecret returns a random 160-bit base32 secret without padding.
func GenerateSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return b32.EncodeToString(b)
}

func decodeSecret(secret string) ([]byte, error) {
	clean := strings.ToUpper(strings.TrimSpace(secret))
	clean = strings.ReplaceAll(clean, " ", "")
	clean = strings.TrimRight(clean, "=")
	if clean == "" {
		return nil, errors.New("otp: empty secret")
	}
	return b32.DecodeString(clean)
}

func codeAtStep(key []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	bin := (int(sum[offset]&0x7f) << 24) |
		(int(sum[offset+1]) << 16) |
		(int(sum[offset+2]) << 8) |
		int(sum[offset+3])
	return fmt.Sprintf("%06d", bin%1_000_000)
}

// Code computes the 6-digit RFC 6238 TOTP code for t.
func Code(secret string, t time.Time) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	return codeAtStep(key, t.Unix()/Period), nil
}

// Verify checks code against secret at time t allowing a +-1 step skew window.
// Steps <= lastStep are rejected to prevent replay attacks.
func Verify(secret, code string, t time.Time, lastStep int64) (step int64, ok bool) {
	clean := strings.TrimSpace(code)
	if len(clean) != Digits {
		return 0, false
	}
	for i := 0; i < len(clean); i++ {
		if clean[i] < '0' || clean[i] > '9' {
			return 0, false
		}
	}
	key, err := decodeSecret(secret)
	if err != nil {
		return 0, false
	}
	base := t.Unix() / Period
	for _, delta := range []int64{0, -1, 1} {
		cand := base + delta
		if cand <= lastStep {
			continue
		}
		want := codeAtStep(key, cand)
		if subtle.ConstantTimeCompare([]byte(want), []byte(clean)) == 1 {
			return cand, true
		}
	}
	return 0, false
}

// URI builds an otpauth://totp/ URI suitable for Google Authenticator QR codes.
func URI(issuer, account, secret string) string {
	label := account
	if issuer != "" {
		label = issuer + ":" + account
	}
	q := url.Values{}
	q.Set("secret", strings.TrimRight(strings.ToUpper(strings.TrimSpace(secret)), "="))
	if issuer != "" {
		q.Set("issuer", issuer)
	}
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + url.PathEscape(label) + "?" + q.Encode()
}

// RecoveryCodes generates n single-use recovery codes formatted as xxxx-xxxx.
func RecoveryCodes(n int) []string {
	if n <= 0 {
		n = 8
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		var b [4]byte
		_, _ = rand.Read(b[:])
		h := hex.EncodeToString(b[:])
		out[i] = h[:4] + "-" + h[4:]
	}
	return out
}

// HashRecovery hashes recovery codes using argon2id via package hash.
func HashRecovery(codes []string) ([]string, error) {
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		h, err := hash.Make(strings.ToLower(strings.TrimSpace(c)))
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// CheckRecovery verifies a recovery code against stored hashes and returns the
// remaining unused hashes when matched.
func CheckRecovery(code string, hashes []string) (remaining []string, ok bool) {
	norm := strings.ToLower(strings.TrimSpace(code))
	if norm == "" {
		return hashes, false
	}
	for i, h := range hashes {
		if hash.Verify(norm, h) {
			out := make([]string, 0, len(hashes)-1)
			out = append(out, hashes[:i]...)
			out = append(out, hashes[i+1:]...)
			return out, true
		}
	}
	return hashes, false
}

// SealSecret encrypts a TOTP secret using auth.Encrypt (AES-256-GCM via APP_KEY).
func SealSecret(secret string) (string, error) {
	return auth.Encrypt(secret)
}

// OpenSecret decrypts a TOTP secret sealed by SealSecret.
func OpenSecret(sealed string) (string, error) {
	var secret string
	if err := auth.Decrypt(sealed, &secret); err != nil {
		return "", err
	}
	return secret, nil
}
