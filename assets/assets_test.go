package assets

import (
	"io/fs"
	"testing"
)

func TestEmbeddedJSAndViews(t *testing.T) {
	jsFS := JS()
	for _, f := range []string{"bluebird.js", "tailwind.js"} {
		data, err := fs.ReadFile(jsFS, f)
		if err != nil {
			t.Fatalf("JS() missing %s: %v", f, err)
		}
		if len(data) == 0 {
			t.Fatalf("JS() %s is empty", f)
		}
	}

	viewsFS := Views()
	requiredViews := []string{
		"layouts/base.html",
		"errors/error.html",
		"components/ui/button.html",
		"components/ui/form.html",
		"components/ui/input.html",
		"components/ui/otp.html",
		"components/ui/toast.html",
		"components/ui/label.html",
		"components/ui/pagination.html",
	}
	for _, v := range requiredViews {
		data, err := fs.ReadFile(viewsFS, v)
		if err != nil {
			t.Fatalf("Views() missing %s: %v", v, err)
		}
		if len(data) == 0 {
			t.Fatalf("Views() %s is empty", v)
		}
	}
}

func TestHash(t *testing.T) {
	h1 := Hash("bluebird.js")
	if len(h1) != 10 {
		t.Fatalf("expected 10-char hex hash, got %q", h1)
	}
	for _, c := range h1 {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("hash %q contains non-lowercase-hex char %q", h1, c)
		}
	}
	h2 := Hash("bluebird.js")
	if h1 != h2 {
		t.Fatalf("cached hash mismatch: %q vs %q", h1, h2)
	}
	if missing := Hash("does-not-exist.js"); missing != "" {
		t.Fatalf("expected empty hash for missing asset, got %q", missing)
	}
}
