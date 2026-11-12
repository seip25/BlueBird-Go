package netutil

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "1.1.1.1, 2.2.2.2")
	if ip := ClientIPTrusted(r, 0); ip != "10.0.0.1" {
		t.Fatalf("no proxy must ignore headers: %s", ip)
	}
	if ip := ClientIPTrusted(r, 1); ip != "2.2.2.2" {
		t.Fatalf("1 proxy: %s", ip)
	}
	if ip := ClientIPTrusted(r, 2); ip != "1.1.1.1" {
		t.Fatalf("2 proxies: %s", ip)
	}
}
