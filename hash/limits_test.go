package hash

import (
	"strings"
	"testing"
	"time"
)

func TestVerifyRejectsAbusiveParameters(t *testing.T) {
	key := strings.Repeat("A", 43)
	salt := strings.Repeat("A", 22)
	for _, h := range []string{
		"$argon2id$v=19$m=4294967295,t=1,p=1$" + salt + "$" + key,
		"$argon2id$v=19$m=19456,t=4294967295,p=1$" + salt + "$" + key,
		"$argon2id$v=19$m=19456,t=0,p=1$" + salt + "$" + key,
		"$argon2id$v=19$m=19456,t=2,p=1$" + salt + "$",
		"$2a$31$" + strings.Repeat("a", 53),
		"$scrypt$N=1073741824,r=8,p=1$" + salt + "$" + strings.Repeat("ab", 32),
		"$scrypt$N=16384,r=8,p=100000$" + salt + "$" + strings.Repeat("ab", 32),
		"$scrypt$N=0,r=8,p=1$" + salt + "$" + strings.Repeat("ab", 32),
	} {
		start := time.Now()
		if Verify("x", h) || time.Since(start) > 100*time.Millisecond {
			t.Errorf("not rejected quickly: %.60s (%s)", h, time.Since(start))
		}
	}
	if VerifyDummy("bluebird") {
		t.Error("VerifyDummy must be always false")
	}
}
