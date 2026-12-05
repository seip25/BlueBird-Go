package admin

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/hash"
	"github.com/seip25/bluebird-go/migrate"
	"github.com/seip25/bluebird-go/model"
)

type Article struct {
	model.Base
	model.SoftDeletes
	Title     string `db:"title,size:150" json:"title"`
	Body      string `db:"body,size:2000" json:"body"`
	Views     int    `db:"views,default:0" json:"views"`
	Published bool   `db:"published,default:false" json:"published"`
	Secret    string `db:"secret,hidden" json:"-"`
	Pin       string `db:"pin,hidden,hash" json:"-"`
}

func setupAdminTest(t *testing.T) *bluebird.TestApp {
	t.Helper()
	ta := bluebird.NewTestApp(t)
	meta := model.MustMeta(&Article{})
	for _, stmt := range migrate.CreateTable(db.SQLite, meta) {
		if _, err := ta.DB.Exec(context.Background(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	Mount(ta.App, Options{Models: []any{&Article{}}})
	return ta
}

func csrfFromHTML(t *testing.T, res *bluebird.TestResponse) (tok, cookie string) {
	t.Helper()
	for _, ck := range res.Cookies() {
		if ck.Name == "bb_csrf" {
			cookie = ck.Value
		}
	}
	if m := regexp.MustCompile(`name="_csrf"\s+value="([^"]+)"`).FindStringSubmatch(res.String()); m != nil {
		tok = m[1]
	} else if m := regexp.MustCompile(`name="csrf-token"\s+content="([^"]+)"`).FindStringSubmatch(res.String()); m != nil {
		tok = m[1]
	}
	if tok == "" || cookie == "" {
		t.Fatalf("missing CSRF token/cookie (tok=%q, cookie=%q)", tok, cookie)
	}
	return tok, cookie
}

func TestAdminGuardsAndCRUD(t *testing.T) {
	ta := setupAdminTest(t)
	adminID := &auth.Identity{ID: 1, Name: "Admin", Role: "admin"}
	userID := &auth.Identity{ID: 2, Name: "User", Role: "user"}

	// Guest is rejected (401/302).
	if res := ta.Call(http.MethodGet, "/admin", nil); res.Code == http.StatusOK {
		t.Fatalf("expected guest to be blocked from /admin, got 200")
	}
	// Non-admin user gets 403.
	if res := ta.DoAs(userID, ta.NewRequest(http.MethodGet, "/admin", nil)); res.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", res.Code)
	}

	// Admin index
	resIdx := ta.DoAs(adminID, ta.NewRequest(http.MethodGet, "/admin", nil))
	if resIdx.Code != http.StatusOK || !strings.Contains(resIdx.String(), "Articles") || strings.Contains(resIdx.String(), "<x-") {
		t.Fatalf("unexpected /admin index (code=%d):\n%s", resIdx.Code, resIdx.String())
	}

	// List page
	resList := ta.DoAs(adminID, ta.NewRequest(http.MethodGet, "/admin/articles", nil))
	if resList.Code != http.StatusOK || !strings.Contains(resList.String(), "data-bb-datatable") || strings.Contains(resList.String(), "<x-") {
		t.Fatalf("unexpected /admin/articles (code=%d):\n%s", resList.Code, resList.String())
	}

	// New form: shows title/published/pin, hides non-hash hidden secret
	resNew := ta.DoAs(adminID, ta.NewRequest(http.MethodGet, "/admin/articles/new", nil))
	if resNew.Code != http.StatusOK {
		t.Fatalf("/admin/articles/new = %d: %s", resNew.Code, resNew.String())
	}
	newHTML := resNew.String()
	for _, want := range []string{`name="_csrf"`, `name="title"`, `name="published"`, `name="pin"`} {
		if !strings.Contains(newHTML, want) {
			t.Errorf("new form missing %q:\n%s", want, newHTML)
		}
	}
	if strings.Contains(newHTML, `name="secret"`) {
		t.Errorf("new form should exclude non-hash hidden field secret")
	}

	// Create record via POST
	tok, ck := csrfFromHTML(t, resNew)
	form := url.Values{
		"_csrf":     {tok},
		"title":     {"Hola Mundo"},
		"body":      {"Contenido"},
		"views":     {"42"},
		"published": {"1"},
		"pin":       {"1234"},
	}
	reqCreate := ta.NewRequest(http.MethodPost, "/admin/articles", strings.NewReader(form.Encode()))
	reqCreate.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqCreate.AddCookie(&http.Cookie{Name: "bb_csrf", Value: ck})
	resCreate := ta.DoAs(adminID, reqCreate)
	if resCreate.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/articles = %d: %s", resCreate.Code, resCreate.String())
	}

	// Verify DB row: pin hashed, views=42, published=1
	dbRows, err := ta.DB.Query(context.Background(), `SELECT id, title, views, published, pin FROM articles`)
	if err != nil || len(dbRows) != 1 {
		t.Fatalf("db query articles: rows=%v err=%v", dbRows, err)
	}
	if dbRows[0]["title"] != "Hola Mundo" || toInt64(dbRows[0]["views"]) != 42 || !isTruthy(dbRows[0]["published"]) {
		t.Fatalf("unexpected created row: %v", dbRows[0])
	}
	pinHash, _ := dbRows[0]["pin"].(string)
	if !hash.Verify("1234", pinHash) {
		t.Fatalf("expected hashed pin to verify against 1234, got %q", pinHash)
	}

	// API search + hidden fields excluded
	resAPI := ta.DoAs(adminID, ta.NewRequest(http.MethodGet, "/admin/articles/rows?q=hola", nil))
	if resAPI.Code != http.StatusOK {
		t.Fatalf("GET /admin/articles/rows = %d", resAPI.Code)
	}
	var page struct {
		Data  []map[string]any `json:"data"`
		Total int64            `json:"total"`
	}
	if err := resAPI.JSON(&page); err != nil || page.Total != 1 || len(page.Data) != 1 {
		t.Fatalf("unexpected API list: %+v err=%v", page, err)
	}
	if _, hasSecret := page.Data[0]["secret"]; hasSecret {
		t.Fatal("API response must exclude hidden field secret")
	}
	if _, hasPin := page.Data[0]["pin"]; hasPin {
		t.Fatal("API response must exclude hidden field pin")
	}

	// Edit page & update leaving pin blank -> pin hash preserved
	resEdit := ta.DoAs(adminID, ta.NewRequest(http.MethodGet, "/admin/articles/1/edit", nil))
	if resEdit.Code != http.StatusOK || !strings.Contains(resEdit.String(), "Hola Mundo") {
		t.Fatalf("GET edit = %d: %s", resEdit.Code, resEdit.String())
	}
	tok2, ck2 := csrfFromHTML(t, resEdit)
	updForm := url.Values{
		"_csrf": {tok2},
		"title": {"Hola Editado"},
		"body":  {"Nuevo cuerpo"},
		"views": {"99"},
		"pin":   {""},
	}
	reqUpd := ta.NewRequest(http.MethodPost, "/admin/articles/1", strings.NewReader(updForm.Encode()))
	reqUpd.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqUpd.AddCookie(&http.Cookie{Name: "bb_csrf", Value: ck2})
	resUpd := ta.DoAs(adminID, reqUpd)
	if resUpd.Code != http.StatusSeeOther {
		t.Fatalf("POST update = %d: %s", resUpd.Code, resUpd.String())
	}
	dbRows2, _ := ta.DB.Query(context.Background(), `SELECT title, views, published, pin FROM articles WHERE id = 1`)
	if dbRows2[0]["title"] != "Hola Editado" || toInt64(dbRows2[0]["views"]) != 99 || isTruthy(dbRows2[0]["published"]) {
		t.Fatalf("unexpected updated row: %v", dbRows2[0])
	}
	if !hash.Verify("1234", dbRows2[0]["pin"].(string)) {
		t.Fatal("blank pin on edit should preserve existing pin hash")
	}

	// Soft-delete via DELETE
	reqDel := ta.NewRequest(http.MethodDelete, "/admin/articles/1", nil)
	reqDel.Header.Set("X-CSRF-Token", tok2)
	reqDel.AddCookie(&http.Cookie{Name: "bb_csrf", Value: ck2})
	resDel := ta.DoAs(adminID, reqDel)
	if resDel.Code != http.StatusOK {
		t.Fatalf("DELETE = %d: %s", resDel.Code, resDel.String())
	}
	resAPI2 := ta.DoAs(adminID, ta.NewRequest(http.MethodGet, "/admin/articles/rows", nil))
	var page2 struct {
		Total int64 `json:"total"`
	}
	_ = resAPI2.JSON(&page2)
	if page2.Total != 0 {
		t.Fatalf("expected 0 active articles after soft-delete, got %d", page2.Total)
	}
}
