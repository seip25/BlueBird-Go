// Package admin provides an automatic CRUD administration panel mounted on a
// BlueBird App from registered models (model.Registered() or explicit Models).
package admin

import (
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"
	"unicode"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/assets"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/csrf"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/i18n"
	"github.com/seip25/bluebird-go/model"
	"github.com/seip25/bluebird-go/ratelimit"
	"github.com/seip25/bluebird-go/render"
	"github.com/seip25/bluebird-go/table"
)

//go:embed views
var embeddedViews embed.FS

// Options configure Mount.
type Options struct {
	Prefix     string              // URL prefix (default "/admin")
	Title      string              // Panel title (default "Admin")
	Models     []any               // Models to expose (default model.Registered())
	Guard      bluebird.Middleware // Route guard (default auth.Role("admin"))
	ReadOnly   bool                // When true, disables create/edit/delete routes
	Require2FA bool                // Enforce Google Authenticator 2FA for all /admin access (also ADMIN_REQUIRE_2FA=true)
}

// FieldSpec describes an editable field in the admin form.
type FieldSpec struct {
	Name        string
	Column      string
	Label       string
	Kind        string // "text" | "number" | "bool" | "textarea" | "password" | "datetime" | "email"
	Required    bool
	Placeholder string
	Hint        string
	Value       string
	Checked     bool
}

// Resource describes a registered admin model.
type Resource struct {
	Meta       *model.Meta
	Title      string
	Slug       string
	Columns    string
	Sortable   []string
	Searchable []string
	Fields     []FieldSpec
}

// Panel holds the mounted admin configuration and resources.
type Panel struct {
	Prefix     string
	Title      string
	ReadOnly   bool
	Require2FA bool
	Resources  []*Resource
	bySlug     map[string]*Resource
	app        *bluebird.App
	views      *render.Engine
	attempts   *ratelimit.Limiter // 2FA codes checked per account
}

// Mount registers the admin panel routes on a and returns the configured Panel.
func Mount(a *bluebird.App, opts ...Options) *Panel {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Prefix == "" {
		o.Prefix = "/admin"
	}
	o.Prefix = "/" + strings.Trim(o.Prefix, "/")
	if o.Prefix == "/" {
		o.Prefix = "/admin"
	}
	if o.Title == "" {
		o.Title = "Admin"
	}
	if o.Guard == nil {
		o.Guard = auth.Role("admin")
	}

	var metas []*model.Meta
	if len(o.Models) > 0 {
		for _, m := range o.Models {
			metas = append(metas, model.MustMeta(m))
		}
	} else {
		metas = model.Registered()
	}

	viewsSub, _ := fs.Sub(embeddedViews, "views")
	views := render.New(render.Config{
		Sources:       []fs.FS{viewsSub, assets.Views()},
		Public:        a.Public,
		Debug:         a.Debug,
		DefaultLayout: "admin",
		Globals: func(r *http.Request) map[string]any {
			return map[string]any{
				"User":      auth.Current(r),
				"CSRFToken": csrf.Token(r),
				"Lang":      i18n.FromContext(r.Context()),
				"Flashes":   bluebird.FlashesFromContext(r.Context()),
				"AppName":   config.Get("APP_TITLE", config.AppName()),
				"AppURL":    config.AppURL(),
				"Desktop":   config.IsDesktop(),
			}
		},
	})

	p := &Panel{
		Prefix:     o.Prefix,
		Title:      o.Title,
		ReadOnly:   o.ReadOnly,
		Require2FA: o.Require2FA || config.Bool("ADMIN_REQUIRE_2FA", false),
		bySlug:     map[string]*Resource{},
		app:        a,
		views:      views,
		attempts:   ratelimit.New(admin2FAMaxAttempts, admin2FAWindow),
	}

	for _, meta := range metas {
		res := buildResource(meta)
		p.Resources = append(p.Resources, res)
		p.bySlug[res.Slug] = res
	}

	g := a.Group(p.Prefix, o.Guard, p.twoFactorMiddleware)
	perIP := ratelimit.PerIP(20, time.Minute)
	g.Get("", p.indexHandler).NoIndex()
	g.Get("/2fa", p.twoFactorPageHandler).NoIndex()
	g.Post("/2fa/enable", p.enableTwoFactorHandler, perIP).NoIndex()
	g.Post("/2fa/disable", p.disableTwoFactorHandler, perIP).NoIndex()
	g.Get("/2fa/verify", p.verifyTwoFactorPageHandler).NoIndex()
	g.Post("/2fa/verify", p.verifyTwoFactorHandler, perIP).NoIndex()
	g.Get("/{resource}", p.listPageHandler).NoIndex()
	g.Get("/{resource}/rows", p.apiListHandler).NoIndex()
	if !p.ReadOnly {
		g.Get("/{resource}/new", p.newPageHandler).NoIndex()
		g.Post("/{resource}", p.createHandler).NoIndex()
		g.Get("/{resource}/{id}/edit", p.editPageHandler).NoIndex()
		g.Post("/{resource}/{id}", p.updateHandler).NoIndex()
		g.Delete("/{resource}/{id}", p.deleteHandler).NoIndex()
	}

	return p
}

func (p *Panel) conn() *db.DB {
	if p.app != nil && p.app.DB != nil {
		return p.app.DB
	}
	return db.Default()
}

func (p *Panel) render(c *bluebird.Ctx, page string, data bluebird.M, title string, opts ...render.Option) error {
	twoFAEnabled := false
	if id := c.User(); id != nil {
		if rec, err := p.loadAdmin2FA(c, id.ID); err == nil {
			twoFAEnabled = rec.Enabled
		}
	}
	view := bluebird.M{
		"Prefix":          p.Prefix,
		"AdminName":       p.Title,
		"ReadOnly":        p.ReadOnly,
		"Require2FA":      p.Require2FA,
		"Admin2FAEnabled": twoFAEnabled,
		"Resources":       p.Resources,
	}
	for k, v := range data {
		view[k] = v
	}
	return p.views.Render(c.W, c.R, page, view, append([]render.Option{render.Title(title), render.NoIndex()}, opts...)...)
}

func (p *Panel) indexHandler(c *bluebird.Ctx) error {
	d := p.conn()
	type card struct {
		Title string
		Slug  string
		Count int64
	}
	cards := make([]card, 0, len(p.Resources))
	for _, r := range p.Resources {
		n, err := countRows(c, d, r.Meta)
		if err != nil {
			n = 0
		}
		cards = append(cards, card{Title: r.Title, Slug: r.Slug, Count: n})
	}
	return p.render(c, "index", bluebird.M{"Cards": cards}, p.Title)
}

func (p *Panel) listPageHandler(c *bluebird.Ctx) error {
	res := p.bySlug[c.Param("resource")]
	if res == nil {
		return bluebird.NotFound()
	}
	return p.render(c, "list", bluebird.M{"Resource": res}, res.Title+" — "+p.Title)
}

func (p *Panel) apiListHandler(c *bluebird.Ctx) error {
	res := p.bySlug[c.Param("resource")]
	if res == nil {
		return bluebird.NotFound()
	}
	q := table.Parse(c.QueryValues(), table.Options{
		Sortable:     res.Sortable,
		DefaultSort:  res.Meta.PK.Column,
		DefaultDir:   "desc",
		DefaultLimit: 15,
	})
	page, err := listRows(c, p.conn(), res.Meta, q.Q, q.Page, q.Limit, q.Sort, q.Dir, res.Searchable)
	if err != nil {
		return err
	}
	return c.JSON(page)
}

func (p *Panel) newPageHandler(c *bluebird.Ctx) error {
	res := p.bySlug[c.Param("resource")]
	if res == nil {
		return bluebird.NotFound()
	}
	fields := cloneFields(res.Fields, nil)
	return p.render(c, "form", bluebird.M{
		"Resource": res,
		"Fields":   fields,
		"Action":   p.Prefix + "/" + res.Slug,
		"IsEdit":   false,
	}, "Nuevo "+res.Meta.Name+" — "+p.Title)
}

func (p *Panel) createHandler(c *bluebird.Ctx) error {
	res := p.bySlug[c.Param("resource")]
	if res == nil {
		return bluebird.NotFound()
	}
	vals, errs := bindFormFields(c, res.Fields, false)
	if len(errs) > 0 {
		fields := cloneFieldsWithRaw(res.Fields, c)
		return p.renderFormErrors(c, res, fields, p.Prefix+"/"+res.Slug, false, errs, "Nuevo "+res.Meta.Name)
	}
	if err := insertRow(c, p.conn(), res.Meta, vals); err != nil {
		if errs := formErrors(err, res.Meta); errs != nil {
			return p.renderFormErrors(c, res, cloneFieldsWithRaw(res.Fields, c), p.Prefix+"/"+res.Slug, false, errs, "Nuevo "+res.Meta.Name)
		}
		return err
	}
	c.Flash(res.Meta.Name+" creado", "success")
	return c.Redirect(p.Prefix + "/" + res.Slug)
}

func (p *Panel) editPageHandler(c *bluebird.Ctx) error {
	res := p.bySlug[c.Param("resource")]
	if res == nil {
		return bluebird.NotFound()
	}
	id := c.Param("id")
	row, err := findRowByID(c, p.conn(), res.Meta, id)
	if err != nil {
		return err
	}
	if row == nil {
		return bluebird.NotFound()
	}
	fields := cloneFields(res.Fields, row)
	return p.render(c, "form", bluebird.M{
		"Resource": res,
		"Fields":   fields,
		"Action":   p.Prefix + "/" + res.Slug + "/" + id,
		"IsEdit":   true,
	}, "Editar "+res.Meta.Name+" — "+p.Title)
}

func (p *Panel) updateHandler(c *bluebird.Ctx) error {
	res := p.bySlug[c.Param("resource")]
	if res == nil {
		return bluebird.NotFound()
	}
	id := c.Param("id")
	existing, err := findRowByID(c, p.conn(), res.Meta, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return bluebird.NotFound()
	}
	vals, errs := bindFormFields(c, res.Fields, true)
	if len(errs) > 0 {
		fields := cloneFieldsWithRaw(res.Fields, c)
		return p.renderFormErrors(c, res, fields, p.Prefix+"/"+res.Slug+"/"+id, true, errs, "Editar "+res.Meta.Name)
	}
	if err := updateRow(c, p.conn(), res.Meta, id, vals); err != nil {
		if errs := formErrors(err, res.Meta); errs != nil {
			return p.renderFormErrors(c, res, cloneFieldsWithRaw(res.Fields, c), p.Prefix+"/"+res.Slug+"/"+id, true, errs, "Editar "+res.Meta.Name)
		}
		return err
	}
	if res.isAccount() && accessChanged(existing, vals) {
		p.closeSessions(existing[res.Meta.PK.Column])
	}
	c.Flash(res.Meta.Name+" actualizado", "success")
	return c.Redirect(p.Prefix + "/" + res.Slug)
}

func (p *Panel) deleteHandler(c *bluebird.Ctx) error {
	res := p.bySlug[c.Param("resource")]
	if res == nil {
		return bluebird.NotFound()
	}
	existing, err := findRowByID(c, p.conn(), res.Meta, c.Param("id"))
	if err != nil {
		return err
	}
	if err := deleteRowByID(c, p.conn(), res.Meta, c.Param("id")); err != nil {
		return err
	}
	if existing != nil && res.isAccount() {
		p.closeSessions(existing[res.Meta.PK.Column])
	}
	return c.OK("Eliminado")
}

// isAccount reports whether the rows of the resource log in: a password and a
// role or an active flag.
func (r *Resource) isAccount() bool {
	if r.Meta.Field("role") == nil && r.Meta.Field("active") == nil && r.Meta.Table != "users" {
		return false
	}
	for _, f := range r.Meta.Fields {
		if f.Hash {
			return true
		}
	}
	return false
}

// accessChanged reports whether an edit changes who can log in or what they
// can do. The session keeps the role it had: without closing it, a demoted or
// disabled user would keep the access until it expires.
func accessChanged(old map[string]any, vals map[string]string) bool {
	for col, v := range vals {
		switch col {
		case "password":
			if strings.TrimSpace(v) != "" {
				return true
			}
		case "active", "enabled":
			if isTruthy(old[col]) != isTruthy(v) {
				return true
			}
		case "role", "roles", "permissions", "perms", "email":
			if fmt.Sprint(old[col]) != v {
				return true
			}
		}
	}
	return false
}

func (p *Panel) closeSessions(id any) {
	uid := toInt64(id)
	if uid == 0 {
		return
	}
	if err := auth.RevokeUser(uid); err != nil {
		slog.Error("admin: the sessions of the user could not be closed", "user", uid, "error", err)
	}
}

func (p *Panel) renderFormErrors(c *bluebird.Ctx, res *Resource, fields []FieldSpec, action string, isEdit bool, errs map[string]string, title string) error {
	if c.WantsJSON() {
		list := make([]map[string]string, 0, len(errs))
		for k, msg := range errs {
			list = append(list, map[string]string{"field": k, "message": msg})
		}
		return c.Status(http.StatusUnprocessableEntity).JSON(bluebird.M{"success": false, "errors": list})
	}
	return p.render(c, "form", bluebird.M{
		"Resource": res,
		"Fields":   fields,
		"Action":   action,
		"IsEdit":   isEdit,
		"Errors":   errs,
	}, title+" — "+p.Title, render.Status(http.StatusUnprocessableEntity))
}

func buildResource(meta *model.Meta) *Resource {
	res := &Resource{
		Meta:  meta,
		Title: humanLabel(meta.Table),
		Slug:  meta.Table,
	}
	var cols []string
	for _, f := range meta.Fields {
		if f.Column == "deleted_at" {
			continue
		}
		if !f.Hidden {
			col := f.Column + ":" + humanLabel(f.Column)
			bt := baseReflectType(f.Type)
			switch {
			case bt.Kind() == reflect.Bool:
				col += ":bool"
			case bt == reflect.TypeOf(time.Time{}):
				col += ":datetime"
			}
			cols = append(cols, col)
			res.Sortable = append(res.Sortable, f.Column)
			if bt.Kind() == reflect.String {
				res.Searchable = append(res.Searchable, f.Column)
			}
		}

		// Editable fields: exclude auto PK, timestamps, and non-hash hidden fields (like totp_secret).
		if f.Auto || f.Column == "created_at" || f.Column == "updated_at" || f.Column == "deleted_at" {
			continue
		}
		if f.Hidden && !f.Hash {
			continue
		}
		if f.PK && f.UUID {
			continue
		}
		res.Fields = append(res.Fields, FieldSpec{
			Name:     f.Name,
			Column:   f.Column,
			Label:    humanLabel(f.Column),
			Kind:     fieldKind(f),
			Required: !f.Nullable && !f.HasDefault && !f.Hash && baseReflectType(f.Type).Kind() != reflect.Bool,
		})
	}
	res.Columns = strings.Join(cols, ",")
	return res
}

func fieldKind(f *model.Field) string {
	if f.Hash {
		return "password"
	}
	bt := baseReflectType(f.Type)
	switch {
	case bt.Kind() == reflect.Bool:
		return "bool"
	case bt == reflect.TypeOf(time.Time{}):
		return "datetime"
	case isNumericKind(bt.Kind()):
		return "number"
	case strings.Contains(f.Column, "email"):
		return "email"
	case f.Size >= 500 || f.Column == "body" || f.Column == "description" || f.Column == "content" || f.Column == "bio":
		return "textarea"
	default:
		return "text"
	}
}

func isNumericKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func baseReflectType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func humanLabel(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '-' || r == ' ' })
	for i, p := range parts {
		r := []rune(p)
		if len(r) > 0 {
			r[0] = unicode.ToUpper(r[0])
			parts[i] = string(r)
		}
	}
	return strings.Join(parts, " ")
}

func cloneFields(base []FieldSpec, row map[string]any) []FieldSpec {
	out := make([]FieldSpec, len(base))
	copy(out, base)
	if row == nil {
		return out
	}
	for i := range out {
		if out[i].Kind == "password" {
			out[i].Hint = "Dejar vacío para mantener sin cambios"
			out[i].Required = false
			continue
		}
		v := row[out[i].Column]
		if v == nil {
			continue
		}
		if out[i].Kind == "bool" {
			out[i].Checked = isTruthy(v)
			continue
		}
		if out[i].Kind == "datetime" {
			out[i].Value = formatDatetimeInput(v)
			continue
		}
		out[i].Value = fmt.Sprint(v)
	}
	return out
}

func cloneFieldsWithRaw(base []FieldSpec, c *bluebird.Ctx) []FieldSpec {
	out := make([]FieldSpec, len(base))
	copy(out, base)
	for i := range out {
		if out[i].Kind == "password" {
			continue
		}
		v := c.FormValue(out[i].Column)
		if out[i].Kind == "bool" {
			out[i].Checked = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "on")
		} else {
			out[i].Value = v
		}
	}
	return out
}

func bindFormFields(c *bluebird.Ctx, specs []FieldSpec, isEdit bool) (map[string]string, map[string]string) {
	vals := make(map[string]string, len(specs))
	errs := map[string]string{}
	for _, fs := range specs {
		raw := c.FormValue(fs.Column)
		if fs.Kind == "bool" {
			if raw == "1" || strings.EqualFold(raw, "true") || strings.EqualFold(raw, "on") {
				vals[fs.Column] = "true"
			} else {
				vals[fs.Column] = "false"
			}
			continue
		}
		if fs.Kind == "password" && isEdit && strings.TrimSpace(raw) == "" {
			continue
		}
		if fs.Required && strings.TrimSpace(raw) == "" {
			errs[fs.Column] = fs.Label + " es obligatorio"
			continue
		}
		vals[fs.Column] = raw
	}
	return vals, errs
}

func isTruthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case int:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x == "1" || strings.EqualFold(x, "true")
	}
	return false
}

func formatDatetimeInput(v any) string {
	switch x := v.(type) {
	case time.Time:
		return x.Format("2006-01-02T15:04")
	case string:
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
			if t, err := time.Parse(layout, x); err == nil {
				return t.Format("2006-01-02T15:04")
			}
		}
		return x
	}
	return fmt.Sprint(v)
}
