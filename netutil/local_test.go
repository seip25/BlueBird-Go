package netutil

import (
	"net/http/httptest"
	"testing"
)

func TestLocalPath(t *testing.T) {
	for in, want := range map[string]string{
		"/orders?page=2": "/orders?page=2", "/": "/",
		"": "/f", "orders": "/f", "//evil.com": "/f", "/\\evil.com": "/f", "/\t/evil.com": "/f",
		"/\n/evil.com": "/f", "https://evil.com": "/f", "javascript:alert(1)": "/f",
	} {
		if got := LocalPath(in, "/f"); got != want {
			t.Errorf("LocalPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRateKey(t *testing.T) {
	key := func(addr string) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = addr
		return RateKey(r)
	}
	if key("[2001:db8:1:2::1]:80") != key("[2001:db8:1:2:ffff::9]:80") {
		t.Error("two addresses of one /64 must share the limit")
	}
	if key("[2001:db8:1:2::1]:80") == key("[2001:db8:1:3::1]:80") {
		t.Error("different networks must not share the limit")
	}
	if key("203.0.113.7:80") != "203.0.113.7" || key("[::ffff:203.0.113.7]:80") != "203.0.113.7" {
		t.Error("IPv4 must be used as it is")
	}
}

func TestPathHasPrefix(t *testing.T) {
	for _, c := range []struct {
		path, prefix string
		want         bool
	}{
		{"/api/hook", "/api/hook", true}, {"/api/hook/1", "/api/hook", true}, {"/api/hooks", "/api/hook", false},
		{"/api/hook/1", "/api/hook/", true}, {"/apix", "/api*", true}, {"/x", "/", true}, {"/x", "", false},
	} {
		if got := PathHasPrefix(c.path, c.prefix); got != c.want {
			t.Errorf("PathHasPrefix(%q, %q) = %v", c.path, c.prefix, got)
		}
	}
}
