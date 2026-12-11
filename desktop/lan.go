package desktop

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/otp"
)

const (
	lanCookieName = "bb_desktop_lan"
	lanAuthPath   = "/_bb/desktop/lan-auth"
)

// LANBridge exposes a desktop instance to other devices on the local Wi-Fi/LAN
// behind a rotating 6-digit OTP and QR code. Direct loopback connections
// (127.0.0.1 / ::1) bypass the OTP gate automatically.
type LANBridge struct {
	mu      sync.RWMutex
	code    string
	secret  []byte
	baseURL string
	ttl     time.Duration
}

// NewLANBridge creates a LANBridge with a cryptographically random 6-digit OTP.
func NewLANBridge() *LANBridge {
	secret := []byte(config.Get("APP_KEY"))
	if len(secret) < 32 {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}
	b := &LANBridge{
		secret: secret,
		ttl:    12 * time.Hour,
	}
	b.code = generateSixDigitOTP()
	return b
}

// Code returns the active 6-digit LAN OTP.
func (b *LANBridge) Code() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.code
}

// Rotate generates a fresh 6-digit OTP and invalidates previously issued cookies.
func (b *LANBridge) Rotate() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.code = generateSixDigitOTP()
	return b.code
}

// SetBaseURL sets the LAN-reachable base URL (for example http://192.168.1.25:51234).
func (b *LANBridge) SetBaseURL(u string) {
	b.mu.Lock()
	b.baseURL = strings.TrimRight(u, "/")
	b.mu.Unlock()
}

// BaseURL returns the configured LAN URL.
func (b *LANBridge) BaseURL() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.baseURL
}

// Verify checks candidate against the active 6-digit OTP using constant-time comparison.
func (b *LANBridge) Verify(candidate string) bool {
	clean := strings.TrimSpace(strings.ReplaceAll(candidate, " ", ""))
	b.mu.RLock()
	expected := b.code
	b.mu.RUnlock()
	if len(clean) != len(expected) || len(expected) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(clean), []byte(expected)) == 1
}

// QRSVG returns an inline SVG QR code encoding the LAN URL (or custom targetURL).
func (b *LANBridge) QRSVG(targetURL string) (string, error) {
	if targetURL == "" {
		targetURL = b.BaseURL()
	}
	if targetURL == "" {
		return "", fmt.Errorf("desktop: LAN URL is not configured")
	}
	return otp.QRSVG(targetURL)
}

// Middleware protects non-loopback requests with the 6-digit LAN OTP.
// Loopback clients pass through untouched; LAN clients authenticate via the
// X-BB-LAN-OTP header or the built-in /_bb/desktop/lan-auth form.
func (b *LANBridge) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsLoopbackRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == lanAuthPath {
			b.serveAuthPage(w, r)
			return
		}
		if hdr := r.Header.Get("X-BB-LAN-OTP"); hdr != "" && b.Verify(hdr) {
			next.ServeHTTP(w, r)
			return
		}
		if b.hasValidCookie(r) {
			next.ServeHTTP(w, r)
			return
		}
		if wantsJSON(r) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":   "lan_otp_required",
				"message": "LAN access requires a valid 6-digit desktop OTP",
			})
			return
		}
		target := sanitizeNextPath(r.URL.RequestURI())
		http.Redirect(w, r, lanAuthPath+"?next="+url.QueryEscape(target), http.StatusFound)
	})
}

func (b *LANBridge) serveAuthPage(w http.ResponseWriter, r *http.Request) {
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	var errMsg string

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		if v := r.FormValue("next"); v != "" {
			nextPath = sanitizeNextPath(v)
		}
		code := r.FormValue("code")
		if b.Verify(code) {
			http.SetCookie(w, &http.Cookie{
				Name:     lanCookieName,
				Value:    b.signSessionToken(),
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
				MaxAge:   int(b.ttl.Seconds()),
			})
			http.Redirect(w, r, nextPath, http.StatusSeeOther)
			return
		}
		errMsg = "Código OTP inválido. Verifica los 6 dígitos en la aplicación de escritorio."
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if errMsg != "" {
		w.WriteHeader(http.StatusUnauthorized)
	}
	errHTML := ""
	if errMsg != "" {
		errHTML = `<div style="margin-bottom:14px;padding:10px 12px;border-radius:8px;background:#fef2f2;color:#b91c1c;border:1px solid #fecaca;font-size:13px;">` + html.EscapeString(errMsg) + `</div>`
	}
	fmt.Fprintf(w, `<!doctype html>
<html lang="es">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Acceso LAN · Verificación</title>
<style>
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#09090b;color:#fafafa;font-family:system-ui,-apple-system,sans-serif;padding:20px}
.card{width:100%%;max-width:380px;background:#18181b;border:1px solid #27272a;border-radius:14px;padding:28px;box-shadow:0 20px 50px rgba(0,0,0,.4)}
h1{margin:0 0 8px;font-size:20px;font-weight:600;letter-spacing:-.02em}
p{margin:0 0 20px;font-size:14px;color:#a1a1aa;line-height:1.5}
input{width:100%%;padding:12px 14px;font-size:22px;letter-spacing:.35em;text-align:center;border-radius:10px;border:1px solid #3f3f46;background:#09090b;color:#fafafa;outline:none}
input:focus{border-color:#e4e4e7}
button{margin-top:14px;width:100%%;padding:11px 16px;border-radius:10px;border:0;background:#fafafa;color:#09090b;font-weight:600;font-size:14px;cursor:pointer}
button:hover{background:#e4e4e7}
</style>
</head>
<body>
<main class="card">
<h1>Conectar dispositivo LAN</h1>
<p>Ingresa el código de 6 dígitos que aparece en la ventana de escritorio para continuar.</p>
%s
<form method="post" action="%s">
<input type="hidden" name="next" value="%s">
<input type="text" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" autocomplete="one-time-code" placeholder="000000" required autofocus>
<button type="submit">Verificar acceso</button>
</form>
</main>
</body>
</html>`, errHTML, lanAuthPath, html.EscapeString(nextPath))
}

func (b *LANBridge) signSessionToken() string {
	b.mu.RLock()
	code := b.code
	secret := b.secret
	b.mu.RUnlock()
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("bb-lan:" + code))
	return hex.EncodeToString(mac.Sum(nil))
}

func (b *LANBridge) hasValidCookie(r *http.Request) bool {
	c, err := r.Cookie(lanCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	expected := b.signSessionToken()
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(expected)) == 1
}

// IsLoopbackRequest reports whether the TCP peer address is strictly loopback.
// It intentionally ignores proxy headers (X-Forwarded-For, X-Real-IP).
func IsLoopbackRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// LocalIP detects the preferred non-loopback local IPv4 address for LAN access.
func LocalIP() string {
	// Prefer the OS routing decision without sending packets.
	if conn, err := net.Dial("udp4", "192.0.2.1:80"); err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil && !addr.IP.IsLoopback() {
			if v4 := addr.IP.To4(); v4 != nil {
				return v4.String()
			}
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				return v4.String()
			}
		}
	}
	return "127.0.0.1"
}

func lanBaseURL(listenAddr string) string {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil || port == "" {
		return ""
	}
	return "http://" + LocalIP() + ":" + port
}

func generateSixDigitOTP() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "000000"
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func sanitizeNextPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	return raw
}

func wantsJSON(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
}
