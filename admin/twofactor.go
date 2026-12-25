package admin

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/otp"
	"github.com/seip25/bluebird-go/render"
)

const (
	admin2FACookie      = "bb_admin_2fa_ok"
	admin2FASetupCookie = "bb_admin_2fa_setup"
)

// Every request that checks a code counts for the account, whatever its IP, so
// a stolen password does not leave the 6 digits open to guessing.
const (
	admin2FAMaxAttempts = 5
	admin2FAWindow      = 15 * time.Minute
)

type admin2FARecord struct {
	otp.State
	UserID  int64
	Enabled bool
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
	switch d.Dialect() {
	case db.MySQL: // TEXT columns cannot have a default
		ddl = `CREATE TABLE IF NOT EXISTS bb_admin_2fa (
			user_id BIGINT PRIMARY KEY,
			totp_secret VARCHAR(512) NOT NULL DEFAULT '',
			totp_enabled TINYINT(1) NOT NULL DEFAULT 0,
			totp_last_step BIGINT NOT NULL DEFAULT 0,
			recovery_codes VARCHAR(2048) NOT NULL DEFAULT '',
			updated_at VARCHAR(40) NOT NULL DEFAULT ''
		)`
	case db.Postgres:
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
		UserID:  uid,
		Enabled: isTruthy(row["totp_enabled"]),
		State: otp.State{
			Secret:   fmt.Sprint(row["totp_secret"]),
			LastStep: toInt64(row["totp_last_step"]),
			Recovery: fmt.Sprint(row["recovery_codes"]),
		},
	}, nil
}

func (p *Panel) saveAdmin2FA(ctx context.Context, rec *admin2FARecord) error {
	d := p.conn()
	if err := ensureAdmin2FATable(ctx, d); err != nil {
		return err
	}
	return d.Tx(ctx, func(ctx context.Context) error {
		if _, err := d.Exec(ctx, `DELETE FROM bb_admin_2fa WHERE user_id = ?`, rec.UserID); err != nil {
			return err
		}
		if !rec.Enabled {
			return nil
		}
		var enabled any = 1
		if d.Dialect() == db.Postgres {
			enabled = true
		}
		_, err := d.Exec(ctx,
			`INSERT INTO bb_admin_2fa (user_id, totp_secret, totp_enabled, totp_last_step, recovery_codes, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			rec.UserID, rec.Secret, enabled, rec.LastStep, rec.Recovery, time.Now().UTC().Format(time.RFC3339))
		return err
	})
}

// check2FACode verifies a TOTP or recovery code and consumes it. It returns a
// 429 error when the account has too many attempts, from any IP.
func (p *Panel) check2FACode(c *bluebird.Ctx, rec *admin2FARecord, code string) (bool, error) {
	key := strconv.FormatInt(rec.UserID, 10)
	if err := c.Throttle(p.attempts, key); err != nil {
		return false, err
	}
	next, ok, err := rec.Check(code)
	if err != nil || !ok {
		return false, err
	}
	// Only one of several simultaneous requests can use the code.
	res, err := p.conn().Exec(c,
		`UPDATE bb_admin_2fa SET totp_last_step = ?, recovery_codes = ?, updated_at = ? WHERE user_id = ? AND totp_last_step = ? AND recovery_codes = ?`,
		next.LastStep, next.Recovery, time.Now().UTC().Format(time.RFC3339), rec.UserID, rec.LastStep, rec.Recovery)
	if err != nil {
		return false, err
	}
	if res.RowsAffected != 1 {
		return false, nil
	}
	rec.State = next
	p.attempts.Reset(key)
	return true, nil
}

// twoFactorMiddleware enforces 2FA verification (and optional mandatory enrollment)
// across all admin routes except the 2FA setup/verify routes themselves.
func (p *Panel) twoFactorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if base := p.Prefix + "/2fa"; r.URL.Path == base || strings.HasPrefix(r.URL.Path, base+"/") {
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
			// Without the 2FA state the panel stays closed: letting the request
			// through would turn a database error into a way around 2FA.
			slog.Error("admin: 2FA state not available, access denied", "error", err, "user", id.ID)
			http.Error(w, "2FA is not available, please try again later.", http.StatusServiceUnavailable)
			return
		}
		if rec.Enabled {
			if !p.hasVerified2FA(r, id) {
				target := p.Prefix + "/2fa/verify?from=" + url.QueryEscape(r.URL.RequestURI())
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
	if err := auth.DecryptFor("admin-2fa-verified", ck.Value, &tok); err != nil {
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
	tok, err := auth.EncryptFor("admin-2fa-verified", admin2FAVerifiedToken{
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
	if secret, ok := p.readSetupSecret(c, uid); ok {
		return secret, nil
	}
	secret := otp.GenerateSecret()
	tok, err := auth.EncryptFor("admin-2fa-setup", admin2FASetupToken{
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
	if err := auth.DecryptFor("admin-2fa-setup", raw, &s); err != nil || s.UID != uid || s.Secret == "" || time.Now().Unix() > s.Exp {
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
	state, plainCodes, valid, err := otp.Enroll(secret, c.FormValue("code"))
	if err != nil {
		return err
	}
	if !valid {
		issuer := config.Get("APP_TITLE", config.AppName()) + " Admin"
		account := id.Email
		if account == "" {
			account = fmt.Sprintf("admin-%d", id.ID)
		}
		qrSVG, _ := otp.QRSVG(otp.URI(issuer, account, secret))
		return p.render(c, "twofactor", bluebird.M{
			"Enabled":     false,
			"Secret":      secret,
			"QRSVG":       template.HTML(qrSVG),
			"Require2FA":  p.Require2FA,
			"EnforceNote": p.Require2FA,
			"Errors":      map[string]string{"code": "Código 2FA inválido. Verificá tu app autenticadora."},
		}, "Configurar 2FA — "+p.Title, render.Status(http.StatusUnprocessableEntity))
	}
	rec.State, rec.Enabled = state, true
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
	if err := p.setVerified2FA(c, id); err != nil {
		return err
	}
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
	valid, err := p.check2FACode(c, rec, c.FormValue("code"))
	if err != nil {
		return err
	}
	if !valid {
		return p.render(c, "twofactor", bluebird.M{
			"Enabled":    true,
			"Require2FA": p.Require2FA,
			"Errors":     map[string]string{"code": "Código 2FA inválido."},
		}, "Seguridad 2FA — "+p.Title, render.Status(http.StatusUnprocessableEntity))
	}
	rec.State, rec.Enabled = otp.State{}, false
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
	verified, err := p.check2FACode(c, rec, c.FormValue("code"))
	if err != nil {
		return err
	}
	if !verified {
		return p.render(c, "twofactor_verify", bluebird.M{
			"From":   c.FormValue("from"),
			"Errors": map[string]string{"code": "Código 2FA o código de recuperación inválido."},
		}, "Verificación 2FA — "+p.Title, render.Status(http.StatusUnprocessableEntity))
	}
	if err := p.setVerified2FA(c, id); err != nil {
		return err
	}
	dest := bluebird.LocalURL(c.FormValue("from"), p.Prefix)
	if dest != p.Prefix && !strings.HasPrefix(dest, p.Prefix+"/") && !strings.HasPrefix(dest, p.Prefix+"?") {
		dest = p.Prefix
	}
	return c.Redirect(dest)
}
