package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// CacheControl sets a Cache-Control header on responses if the handler has not
// already specified one.
func CacheControl(value string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if value != "" && w.Header().Get("Cache-Control") == "" {
				w.Header().Set("Cache-Control", value)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ETagOptions customizes the ETag middleware.
type ETagOptions struct {
	// Weak emits weak ETags (W/"...") when true (default true).
	Weak *bool
	// MaxBufferBytes skips ETag buffering for responses larger than this (default 4 MiB).
	MaxBufferBytes int
}

// ETag computes a SHA-256 ETag for GET/HEAD 200 responses and answers
// 304 Not Modified when If-None-Match matches.
//
// When CSPWithNonce is active on the request, ETag is automatically skipped so
// dynamic per-request script nonces are never falsely cached or broken by 304s.
func ETag(opts ...ETagOptions) func(http.Handler) http.Handler {
	weak := true
	maxBuf := 4 << 20
	if len(opts) > 0 {
		if opts[0].Weak != nil {
			weak = *opts[0].Weak
		}
		if opts[0].MaxBufferBytes > 0 {
			maxBuf = opts[0].MaxBufferBytes
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				next.ServeHTTP(w, r)
				return
			}
			// Never ETag responses carrying per-request CSP nonces.
			if CSPNonce(r.Context()) != "" {
				next.ServeHTTP(w, r)
				return
			}
			// Skip streaming / upgrade requests.
			if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") ||
				strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				next.ServeHTTP(w, r)
				return
			}

			bw := &etagBufferWriter{
				w:      w,
				header: make(http.Header),
				maxBuf: maxBuf,
			}
			next.ServeHTTP(bw, r)

			if bw.passthrough {
				return
			}

			status := bw.status
			if status == 0 {
				status = http.StatusOK
			}

			// Copy buffered headers to underlying ResponseWriter.
			copyHeaders(w.Header(), bw.header)

			cc := strings.ToLower(w.Header().Get("Cache-Control"))
			ct := strings.ToLower(w.Header().Get("Content-Type"))
			skipTag := status != http.StatusOK ||
				bw.buf.Len() == 0 ||
				strings.Contains(cc, "no-store") ||
				strings.Contains(ct, "text/event-stream")

			if !skipTag && w.Header().Get("ETag") == "" {
				sum := sha256.Sum256(bw.buf.Bytes())
				tag := `"` + hex.EncodeToString(sum[:16]) + `"`
				if weak {
					tag = "W/" + tag
				}
				w.Header().Set("ETag", tag)
			}

			if etag := w.Header().Get("ETag"); etag != "" && status == http.StatusOK && etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.Header().Del("Content-Length")
				w.WriteHeader(http.StatusNotModified)
				return
			}

			w.WriteHeader(status)
			if r.Method != http.MethodHead {
				_, _ = w.Write(bw.buf.Bytes())
			}
		})
	}
}

type etagBufferWriter struct {
	w           http.ResponseWriter
	header      http.Header
	buf         bytes.Buffer
	status      int
	maxBuf      int
	passthrough bool
}

func (b *etagBufferWriter) Header() http.Header {
	if b.passthrough {
		return b.w.Header()
	}
	return b.header
}

func (b *etagBufferWriter) WriteHeader(code int) {
	if b.passthrough {
		b.w.WriteHeader(code)
		return
	}
	if b.status == 0 {
		b.status = code
	}
}

func (b *etagBufferWriter) Write(p []byte) (int, error) {
	if b.passthrough {
		return b.w.Write(p)
	}
	if b.buf.Len()+len(p) > b.maxBuf {
		b.flushToUnderlying()
		return b.w.Write(p)
	}
	return b.buf.Write(p)
}

func (b *etagBufferWriter) Flush() {
	if !b.passthrough {
		b.flushToUnderlying()
	}
	if f, ok := b.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (b *etagBufferWriter) Unwrap() http.ResponseWriter {
	return b.w
}

func (b *etagBufferWriter) flushToUnderlying() {
	b.passthrough = true
	copyHeaders(b.w.Header(), b.header)
	status := b.status
	if status == 0 {
		status = http.StatusOK
	}
	b.w.WriteHeader(status)
	if b.buf.Len() > 0 {
		_, _ = b.w.Write(b.buf.Bytes())
		b.buf.Reset()
	}
}

func copyHeaders(dst, src http.Header) {
	for k, vv := range src {
		dst[k] = append([]string(nil), vv...)
	}
}

func etagMatches(inm, etag string) bool {
	if inm == "" {
		return false
	}
	clean := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimPrefix(s, "W/")
		s = strings.TrimPrefix(s, "w/")
		return strings.TrimSpace(s)
	}
	target := clean(etag)
	for _, part := range strings.Split(inm, ",") {
		p := strings.TrimSpace(part)
		if p == "*" || clean(p) == target {
			return true
		}
	}
	return false
}
