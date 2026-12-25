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
	"encoding/json"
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
	if !isCode(clean) {
		return 0, false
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

// ─── Two-factor state of an account ──────────────────────────────────────────

// State is the 2FA data stored with an account. Secret is sealed (SealSecret)
// and Recovery is a JSON list of hashes, so it can be saved as it is.
//
// Check does not save anything. The new state must be stored atomically, or two
// simultaneous requests could use the same code: update only if last_step and
// recovery still have the old values, and reject the login when no row changed.
type State struct {
	Secret   string
	LastStep int64
	Recovery string
}

// Enroll activates 2FA: it verifies the first code of the app against the plain
// secret and returns the state to store and the recovery codes to show once.
// ok is false when the code is wrong.
func Enroll(secret, code string) (st State, recovery []string, ok bool, err error) {
	step, valid := Verify(secret, code, time.Now(), 0)
	if !valid {
		return State{}, nil, false, nil
	}
	sealed, err := SealSecret(secret)
	if err != nil {
		return State{}, nil, false, err
	}
	recovery = RecoveryCodes(8)
	hashes, err := HashRecovery(recovery)
	if err != nil {
		return State{}, nil, false, err
	}
	b, err := json.Marshal(hashes)
	if err != nil {
		return State{}, nil, false, err
	}
	return State{Secret: sealed, LastStep: step, Recovery: string(b)}, recovery, true, nil
}

// Check verifies a TOTP or recovery code and returns the state with that code
// consumed. An error means that the stored secret cannot be opened (APP_KEY
// changed), not that the code is wrong.
func (s State) Check(code string) (next State, ok bool, err error) {
	code = strings.ToLower(strings.TrimSpace(code))
	if isCode(code) {
		secret, err := OpenSecret(s.Secret)
		if err != nil {
			return s, false, fmt.Errorf("otp: the 2FA secret cannot be opened (did APP_KEY change?): %w", err)
		}
		step, valid := Verify(secret, code, time.Now(), s.LastStep)
		if !valid {
			return s, false, nil
		}
		s.LastStep = step
		return s, true, nil
	}
	if s.Recovery == "" || !looksLikeRecovery(code) {
		return s, false, nil
	}
	var hashes []string
	if err := json.Unmarshal([]byte(s.Recovery), &hashes); err != nil {
		return s, false, fmt.Errorf("otp: invalid recovery codes: %w", err)
	}
	rest, valid := CheckRecovery(code, hashes)
	if !valid {
		return s, false, nil
	}
	b, err := json.Marshal(rest)
	if err != nil {
		return s, false, err
	}
	s.Recovery = string(b)
	return s, true, nil
}

func isCode(s string) bool {
	if len(s) != Digits {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// looksLikeRecovery avoids hashing (8 argon2id runs) input that cannot match.
func looksLikeRecovery(s string) bool { return len(s) == 9 && s[4] == '-' }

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
