package otp

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B test secret (ASCII "12345678901234567890" in base32).
const rfcSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestRFC6238Vectors(t *testing.T) {
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
	}
	for _, tc := range cases {
		got, err := Code(rfcSecret, time.Unix(tc.unix, 0))
		if err != nil {
			t.Fatalf("t=%d: %v", tc.unix, err)
		}
		if got != tc.want {
			t.Errorf("t=%d: got %s, want %s", tc.unix, got, tc.want)
		}
	}
}

func TestVerifySkewAndReplay(t *testing.T) {
	now := time.Unix(1_700_000_010, 0) // step = 56666667
	codeNow, _ := Code(rfcSecret, now)
	codePrev, _ := Code(rfcSecret, now.Add(-30*time.Second))
	codeNext, _ := Code(rfcSecret, now.Add(30*time.Second))
	codeTooOld, _ := Code(rfcSecret, now.Add(-60*time.Second))
	codeTooNew, _ := Code(rfcSecret, now.Add(60*time.Second))

	step, ok := Verify(rfcSecret, codeNow, now, 0)
	if !ok || step != now.Unix()/Period {
		t.Fatalf("expected current code to verify, got step=%d ok=%v", step, ok)
	}
	// Replay on same step must be rejected.
	if _, ok := Verify(rfcSecret, codeNow, now, step); ok {
		t.Fatal("expected replay on same step to fail")
	}
	// Skew +-1 accepted
	if _, ok := Verify(rfcSecret, codePrev, now, 0); !ok {
		t.Fatal("expected -1 step skew to verify")
	}
	if _, ok := Verify(rfcSecret, codeNext, now, 0); !ok {
		t.Fatal("expected +1 step skew to verify")
	}
	// Skew +-2 rejected
	if _, ok := Verify(rfcSecret, codeTooOld, now, 0); ok {
		t.Fatal("expected -2 step skew to fail")
	}
	if _, ok := Verify(rfcSecret, codeTooNew, now, 0); ok {
		t.Fatal("expected +2 step skew to fail")
	}
}

func TestURIAndQR(t *testing.T) {
	sec := GenerateSecret()
	if len(sec) != 32 {
		t.Fatalf("expected 32 base32 chars, got %d", len(sec))
	}
	u := URI("BlueBird App", "ana@example.com", sec)
	if !strings.HasPrefix(u, "otpauth://totp/BlueBird%20App:ana@example.com?") &&
		!strings.HasPrefix(u, "otpauth://totp/BlueBird%20App%3Aana%40example.com?") {
		t.Fatalf("unexpected URI prefix: %s", u)
	}
	for _, sub := range []string{"secret=" + sec, "issuer=BlueBird+App"} {
		if !strings.Contains(u, sub) {
			t.Fatalf("URI missing %q: %s", sub, u)
		}
	}
	qrURI, err := QRDataURI(u)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(qrURI, "data:image/png;base64,") {
		t.Fatalf("expected PNG data URI, got %q", qrURI[:min(40, len(qrURI))])
	}
}

func TestSealOpenAndRecovery(t *testing.T) {
	t.Setenv("APP_KEY", "0123456789abcdef0123456789abcdef")
	sec := GenerateSecret()
	sealed, err := SealSecret(sec)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := OpenSecret(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if opened != sec {
		t.Fatalf("got %q, want %q", opened, sec)
	}

	codes := RecoveryCodes(8)
	if len(codes) != 8 {
		t.Fatalf("expected 8 codes, got %d", len(codes))
	}
	hashes, err := HashRecovery(codes)
	if err != nil {
		t.Fatal(err)
	}
	rem, ok := CheckRecovery(" "+strings.ToUpper(codes[2])+" ", hashes)
	if !ok || len(rem) != 7 {
		t.Fatalf("expected recovery code match and 7 remaining, got ok=%v len=%d", ok, len(rem))
	}
	if _, ok := CheckRecovery(codes[2], rem); ok {
		t.Fatal("expected used recovery code to fail")
	}
}
