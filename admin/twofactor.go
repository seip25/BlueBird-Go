package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/otp"
)

const (
	admin2FACookie      = "bb_admin_2fa_ok"
	admin2FASetupCookie = "bb_admin_2fa_setup"
)

type admin2FARecord struct {
	UserID        int64
	Secret        string
	Enabled       bool
	LastStep      int64
	RecoveryCodes string
}

type admin2FASetupToken struct {
	UID    int64  `json:"uid"`
	Secret string `json:"secret"`
	Exp    int64  `json:"exp"`
}

type admin2FAVerifiedToken struct {
	UID int64  `json:"uid"`
	SID string `json:"sid"`
	Exp int64  `json:"exp"`
}

var admin2FATables sync.Map // *db.DB -> bool

func ensureAdmin2FATable(ctx context.Context, d *db.DB) error {
	if d == nil {
		return errors.New("admin: database not configured")
	}
	if _, ok := admin2FATables.Load(d); ok {
		return nil
	}
	ddl := `CREATE TABLE IF NOT EXISTS bb_admin_2fa (
		user_id INTEGER PRIMARY KEY,
		totp_secret TEXT NOT NULL DEFAULT '',
		totp_enabled INTEGER NOT NULL DEFAULT 0,
		totp_last_step INTEGER NOT NULL DEFAULT 0,
		recovery_codes TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	)`
	if d.Dialect() == db.Postgres {
		ddl = `CREATE TABLE IF NOT EXISTS bb_admin_2fa (
			user_id BIGINT PRIMARY KEY,
			totp_secret TEXT NOT NULL DEFAULT '',
			totp_enabled BOOLEAN NOT NULL DEFAULT FALSE,
			totp_last_step BIGINT NOT NULL DEFAULT 0,
			recovery_codes TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		)`
	}
	if _, err := d.Exec(ctx, ddl); err != nil {
		return err
	}
	admin2FATables.Store(d, true)
	return nil
}

func (p *Panel) loadAdmin2FA(ctx context.Context, uid int64) (*admin2FARecord, error) {
	d := p.conn()
	if err := ensureAdmin2FATable(ctx, d); err != nil {
		return nil, err
	}
	row, err := d.First(ctx, `SELECT user_id, totp_secret, totp_enabled, totp_last_step, recovery_codes FROM bb_admin_2fa WHERE user_id = ?`, uid)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return &admin2FARecord{UserID: uid}, nil
		}
		return nil, err
	}
	return &admin2FARecord{
		UserID:        uid,
		Secret:        fmt.Sprint(row["totp_secret"]),
		Enabled:       isTruthy(row["totp_enabled"]),
		LastStep:      toInt64(row["totp_last_step"]),
		RecoveryCodes: fmt.Sprint(row["recovery_codes"]),
	}, nil
}

func (p *Panel) saveAdmin2FA(ctx context.Context, rec *admin2FARecord) error {
	d := p.conn()
	if err := ensureAdmin2FATable(ctx, d); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	enabled := 0
	if rec.Enabled {
		enabled = 1
	}
	_, err := d.Exec(ctx, `DELETE FROM bb_admin_2fa WHERE user_id = ?`, rec.UserID)
	if err != nil {
		return err
	}
	if d.Dialect() == db.Postgres {
		_, err = d.Exec(ctx,
			`INSERT INTO bb_admin_2fa (user_id, totp_secret, totp_enabled, totp_last_step, recovery_codes, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			rec.UserID, rec.Secret, rec.Enabled, rec.LastStep, rec.RecoveryCodes, now)
	} else {
		_, err = d.Exec(ctx,
			`INSERT INTO bb_admin_2fa (user_id, totp_secret, totp_enabled, totp_last_step, recovery_codes, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			rec.UserID, rec.Secret, enabled, rec.LastStep, rec.RecoveryCodes, now)
	}
	return err
}

// twoFactorMiddleware enforces 2FA verification (and optional mandatory enrollment)
// across all admin routes except the 2FA setup/verify routes themselves.
func (p *Panel) twoFactorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, p.Prefix+"/2fa") {
			next.ServeHTTP(w, r)
			return
		}
		id := auth.Current(r)
		if id == nil {
			next.ServeHTTP(w, r)
			return
		}
		rec, err := p.loadAdmin2FA(r.Context(), id.ID)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		if rec.Enabled {
			if !p.hasVerified2FA(r, id) {
				target := p.Prefix + "/2fa/verify?from=" + r.URL.RequestURI()
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if p.Require2FA {
			http.Redirect(w, r, p.Prefix+"/2fa?enroll=1", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (p *Panel) hasVerified2FA(r *http.Request, id *auth.Identity) bool {
	if id == nil {
		return false
	}
	ck, err := r.Cookie(admin2FACookie)
	if err != nil || ck.Value == "" {
		return false
	}
	var tok admin2FAVerifiedToken
	if err := auth.Decrypt(ck.Value, &tok); err != nil {
		return false
	}
	if tok.UID != id.ID || time.Now().Unix() > tok.Exp {
		return false
	}
	if id.SessionID != "" && tok.SID != id.SessionID {
		return false
	}
	return true
}

func (p *Panel) setVerified2FA(c *bluebird.Ctx, id *auth.Identity) error {
	tok, err := auth.Encrypt(admin2FAVerifiedToken{
		UID: id.ID,
		SID: id.SessionID,
		Exp: time.Now().Add(12 * time.Hour).Unix(),
	})
	if err != nil {
		return err
	}
	c.SetCookie(&http.Cookie{
		Name:     admin2FACookie,
		Value:    tok,
		MaxAge:   int((12 * time.Hour).Seconds()),
		HttpOnly: true,
		Secure:   config.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (p *Panel) getOrCreateSetupSecret(c *bluebird.Ctx, uid int64) (string, error) {
	if raw := c.Cookie(admin2FASetupCookie); raw != "" {
		var s admin2FASetupToken
		if err := auth.Decrypt(raw, &s); err == nil && s.UID == uid && s.Secret != "" && time.Now().Unix() <= s.Exp {
			return s.Secret, nil
		}
	}
	secret := otp.GenerateSecret()
	tok, err := auth.Encrypt(admin2FASetupToken{
		UID:    uid,
		Secret: secret,
		Exp:    time.Now().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		return "", err
	}
	c.SetCookie(&http.Cookie{
		Name:     admin2FASetupCookie,
		Value:    tok,
		MaxAge:   600,
		HttpOnly: true,
		Secure:   config.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	return secret, nil
}

func (p *Panel) readSetupSecret(c *bluebird.Ctx, uid int64) (string, bool) {
	raw := c.Cookie(admin2FASetupCookie)
	if raw == "" {
		return "", false
	}
	var s admin2FASetupToken
	if err := auth.Decrypt(raw, &s); err != nil || s.UID != uid || s.Secret == "" || time.Now().Unix() > s.Exp {
		return "", false
	}
	return s.Secret, true
}

func (p *Panel) twoFactorPageHandler(c *bluebird.Ctx) error {
	id := c.User()
	rec, err := p.loadAdmin2FA(c, id.ID)
	if err != nil {
		return err
	}
	if rec.Enabled {
		return p.render(c, "twofactor", bluebird.M{
			"Enabled":     true,
			"Require2FA":  p.Require2FA,
			"EnforceNote": false,
		}, "Seguridad 2FA — "+p.Title)
	}
	secret, err := p.getOrCreateSetupSecret(c, id.ID)
	if err != nil {
		return err
	}
	issuer := config.Get("APP_TITLE", config.AppName()) + " Admin"
	account := id.Email
	if account == "" {
		account = id.Name
	}
	if account == "" {
		account = fmt.Sprintf("admin-%d", id.ID)
	}
	qrSVG, err := otp.QRSVG(otp.URI(issuer, account, secret))
	if err != nil {
		return err
	}
	return p.render(c, "twofactor", bluebird.M{
		"Enabled":     false,
		"Secret":      secret,
		"QRSVG":       template.HTML(qrSVG),
		"Require2FA":  p.Require2FA,
		"EnforceNote": c.Query("enroll") == "1" || p.Require2FA,
	}, "Configurar 2FA — "+p.Title)
}

func (p *Panel) enableTwoFactorHandler(c *bluebird.Ctx) error {
	id := c.User()
	rec, err := p.loadAdmin2FA(c, id.ID)
	if err != nil {
		return err
	}
	if rec.Enabled {
		return c.Redirect(p.Prefix + "/2fa")
	}
	secret, ok := p.readSetupSecret(c, id.ID)
	if !ok {
		return c.Redirect(p.Prefix + "/2fa")
	}
	code := strings.TrimSpace(c.FormValue("code"))
	step, valid := otp.Verify(secret, code, time.Now(), 0)
	if !valid {
		issuer := config.Get("APP_TITLE", config.AppName()) + " Admin"
		account := id.Email
		if account == "" {
			account = fmt.Sprintf("admin-%d", id.ID)
		}
		qrSVG, _ := otp.QRSVG(otp.URI(issuer, account, secret))
		c.Status(http.StatusUnprocessableEntity)
		return p.render(c, "twofactor", bluebird.M{
			"Enabled":     false,
			"Secret":      secret,
			"QRSVG":       template.HTML(qrSVG),
			"Require2FA":  p.Require2FA,
			"EnforceNote": p.Require2FA,
			"Errors":      map[string]string{"code": "Código 2FA inválido. Verificá tu app autenticadora."},
		}, "Configurar 2FA — "+p.Title)
	}
	sealed, err := otp.SealSecret(secret)
	if err != nil {
		return err
	}
	plainCodes := otp.RecoveryCodes(8)
	hashes, err := otp.HashRecovery(plainCodes)
	if err != nil {
		return err
	}
	hashesJSON, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	rec.Secret = sealed
	rec.Enabled = true
	rec.LastStep = step
	rec.RecoveryCodes = string(hashesJSON)
	if err := p.saveAdmin2FA(c, rec); err != nil {
		return err
	}
	c.SetCookie(&http.Cookie{
		Name:     admin2FASetupCookie,
		Value:    "",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   config.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	_ = p.setVerified2FA(c, id)
	return p.render(c, "twofactor", bluebird.M{
		"Enabled":       true,
		"JustEnabled":   true,
		"RecoveryCodes": plainCodes,
		"Require2FA":    p.Require2FA,
	}, "2FA Activado — "+p.Title)
}

func (p *Panel) disableTwoFactorHandler(c *bluebird.Ctx) error {
	id := c.User()
	rec, err := p.loadAdmin2FA(c, id.ID)
	if err != nil {
		return err
	}
	if !rec.Enabled {
		return c.Redirect(p.Prefix + "/2fa")
	}
	code := strings.TrimSpace(c.FormValue("code"))
	secret, err := otp.OpenSecret(rec.Secret)
	if err != nil {
		return err
	}
	if _, valid := otp.Verify(secret, code, time.Now(), rec.LastStep); !valid {
		c.Status(http.StatusUnprocessableEntity)
		return p.render(c, "twofactor", bluebird.M{
			"Enabled":    true,
			"Require2FA": p.Require2FA,
			"Errors":     map[string]string{"code": "Código 2FA inválido."},
		}, "Seguridad 2FA — "+p.Title)
	}
	rec.Secret = ""
	rec.Enabled = false
	rec.LastStep = 0
	rec.RecoveryCodes = ""
	if err := p.saveAdmin2FA(c, rec); err != nil {
		return err
	}
	c.SetCookie(&http.Cookie{
		Name:     admin2FACookie,
		Value:    "",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   config.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	c.Flash("2FA desactivado", "info")
	return c.Redirect(p.Prefix + "/2fa")
}

func (p *Panel) verifyTwoFactorPageHandler(c *bluebird.Ctx) error {
	id := c.User()
	rec, err := p.loadAdmin2FA(c, id.ID)
	if err != nil {
		return err
	}
	if !rec.Enabled {
		return c.Redirect(p.Prefix)
	}
	return p.render(c, "twofactor_verify", bluebird.M{
		"From": c.Query("from", p.Prefix),
	}, "Verificación 2FA — "+p.Title)
}

func (p *Panel) verifyTwoFactorHandler(c *bluebird.Ctx) error {
	id := c.User()
	rec, err := p.loadAdmin2FA(c, id.ID)
	if err != nil {
		return err
	}
	if !rec.Enabled {
		return c.Redirect(p.Prefix)
	}
	code := strings.ToLower(strings.TrimSpace(c.FormValue("code")))
	verified := false
	if len(code) == 6 && isDigits(code) {
		if secret, err := otp.OpenSecret(rec.Secret); err == nil {
			if step, ok := otp.Verify(secret, code, time.Now(), rec.LastStep); ok {
				rec.LastStep = step
				_ = p.saveAdmin2FA(c, rec)
				verified = true
			}
		}
	} else if rec.RecoveryCodes != "" {
		var hashes []string
		if json.Unmarshal([]byte(rec.RecoveryCodes), &hashes) == nil {
			if rem, ok := otp.CheckRecovery(code, hashes); ok {
				if b, err := json.Marshal(rem); err == nil {
					rec.RecoveryCodes = string(b)
					_ = p.saveAdmin2FA(c, rec)
				}
				verified = true
			}
		}
	}
	if !verified {
		c.Status(http.StatusUnprocessableEntity)
		return p.render(c, "twofactor_verify", bluebird.M{
			"From":   c.FormValue("from"),
			"Errors": map[string]string{"code": "Código 2FA o código de recuperación inválido."},
		}, "Verificación 2FA — "+p.Title)
	}
	if err := p.setVerified2FA(c, id); err != nil {
		return err
	}
	dest := c.FormValue("from")
	if !strings.HasPrefix(dest, p.Prefix) || strings.HasPrefix(dest, "//") {
		dest = p.Prefix
	}
	return c.Redirect(dest)
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
