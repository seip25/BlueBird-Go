package model_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/hash"
	"github.com/seip25/bluebird-go/migrate"
	"github.com/seip25/bluebird-go/model"
)

type Settings struct {
	Theme string `json:"theme"`
}

type User struct {
	model.Base
	model.SoftDeletes
	Name     string    `db:"name,size:150" json:"name"`
	Email    string    `db:"email,unique" json:"email"`
	Password string    `db:"password,hidden,hash" json:"-"`
	Role     string    `db:"role,default:user" json:"role"`
	Active   bool      `db:"active,default:true" json:"active"`
	Settings *Settings `db:"settings" json:"settings"`
	Tags     []string  `db:"tags,nullable" json:"tags"`
	Posts    []Post    `json:"posts"` // relation: skipped automatically
}

type Post struct {
	model.Base
	UserID int64  `db:"user_id,references:users,ondelete:cascade" json:"user_id"`
	Title  string `db:"title" json:"title"`
	User   *User  `json:"user,omitempty"`
}

func setup(t *testing.T) context.Context {
	t.Helper()
	d, err := db.Open(db.Config{Type: "sqlite", File: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	db.SetDefault(d)
	t.Cleanup(func() { d.Close(); db.SetDefault(nil) })
	ctx := context.Background()
	m := migrate.New(d, nil)
	dir := t.TempDir()
	file, err := m.Make(ctx, dir, "", []*model.Meta{model.MustMeta(&Post{}), model.MustMeta(&User{})})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.Base(file), "create_users") {
		t.Fatalf("unexpected migration name %s", file)
	}
	data := mustRead(t, file)
	up, down := migrate.ParseSQL(data)
	if strings.Index(up, `CREATE TABLE "users"`) > strings.Index(up, `CREATE TABLE "posts"`) {
		t.Fatalf("users must be created before posts:\n%s", up)
	}
	if !strings.Contains(down, `DROP TABLE IF EXISTS "posts"`) {
		t.Fatalf("missing down: %s", down)
	}
	for _, s := range migrate.SplitStatements(up) {
		if _, err := d.Exec(ctx, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	return ctx
}

func TestCRUD(t *testing.T) {
	ctx := setup(t)
	u := User{Name: "Ana", Email: "ana@x.com", Password: "Secreta123", Settings: &Settings{Theme: "dark"}, Tags: []string{"a", "b"}}
	if err := model.Create(ctx, &u); err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.Role != "user" || !u.Active || u.CreatedAt.IsZero() {
		t.Fatalf("defaults not applied: %+v", u)
	}
	if !hash.IsHashed(u.Password) || !hash.Verify("Secreta123", u.Password) {
		t.Fatal("password not hashed")
	}
	got, err := model.Find[User](ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Password != "" {
		t.Fatal("hidden column loaded")
	}
	if got.Settings == nil || got.Settings.Theme != "dark" || len(got.Tags) != 2 || !got.Active {
		t.Fatalf("json/bool fields not loaded: %+v", got)
	}
	withPw, _ := model.Query[User](ctx).WithHidden().Find(u.ID)
	if withPw.Password == "" {
		t.Fatal("WithHidden did not load password")
	}
	got.Name = "Ana María"
	if err := model.Save(ctx, &got); err != nil {
		t.Fatal(err)
	}
	again, _ := model.Query[User](ctx).WithHidden().Find(u.ID)
	if again.Name != "Ana María" || again.Password == "" {
		t.Fatalf("save broke data: %+v", again)
	}

	if err := model.Create(ctx, &User{Name: "Bob", Email: "ana@x.com"}); !db.IsUniqueViolation(err) {
		t.Fatalf("expected unique violation, got %v", err)
	}
	for i := 0; i < 15; i++ {
		_ = model.Create(ctx, &User{Name: "U", Email: "u" + string(rune('a'+i)) + "@x.com", Role: "admin"})
	}
	n, _ := model.Count[User](ctx, map[string]any{"role": "admin"})
	if n != 15 {
		t.Fatalf("count = %d", n)
	}
	page, err := model.Query[User](ctx).WhereEq("role", "admin").Order("id DESC").Paginate(2, 10)
	if err != nil || len(page.Data) != 5 || page.TotalPages != 2 {
		t.Fatalf("paginate: %+v %v", page, err)
	}
	found, _ := model.Query[User](ctx).Search("MAR", "name", "email").All()
	if len(found) != 1 {
		t.Fatalf("search found %d", len(found))
	}
	ids, _ := model.Query[User](ctx).WhereIn("id", []int64{1, 2, 3}).Count()
	if ids != 3 {
		t.Fatalf("where in = %d", ids)
	}
	if _, err := model.Query[User](ctx).Delete(); !errors.Is(err, model.ErrNoConditions) {
		t.Fatal("delete without conditions must fail")
	}
	if _, err := model.Query[User](ctx).Order("name; DROP TABLE users").All(); err == nil {
		t.Fatal("invalid order accepted")
	}

	// Soft delete + restore.
	if err := model.Delete(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Find[User](ctx, got.ID); !errors.Is(err, model.ErrNotFound) {
		t.Fatal("soft deleted row still visible")
	}
	trashed, _ := model.Query[User](ctx).OnlyDeleted().Count()
	if trashed != 1 {
		t.Fatal("only deleted")
	}
	if err := model.Restore(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Find[User](ctx, got.ID); err != nil {
		t.Fatal("restore failed", err)
	}
}

func TestRelationsAndTx(t *testing.T) {
	ctx := setup(t)
	u := User{Name: "Ana", Email: "ana@x.com"}
	if err := model.Create(ctx, &u); err != nil {
		t.Fatal(err)
	}
	err := db.Tx(ctx, func(ctx context.Context) error {
		for _, title := range []string{"a", "b"} {
			if err := model.Create(ctx, &Post{UserID: u.ID, Title: title}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Rolled back transaction.
	_ = db.Tx(ctx, func(ctx context.Context) error {
		_ = model.Create(ctx, &Post{UserID: u.ID, Title: "c"})
		return errors.New("boom")
	})
	users, _ := model.All[User](ctx)
	if err := model.LoadMany(ctx, users, "user_id", func(u *User, p []Post) { u.Posts = p }); err != nil {
		t.Fatal(err)
	}
	if len(users[0].Posts) != 2 {
		t.Fatalf("posts = %d (rollback failed?)", len(users[0].Posts))
	}
	posts, _ := model.All[Post](ctx)
	if err := model.LoadOne(ctx, posts, "user_id", func(p *Post, u *User) { p.User = u }); err != nil {
		t.Fatal(err)
	}
	if posts[0].User == nil || posts[0].User.Name != "Ana" {
		t.Fatal("belongs to not loaded")
	}
	// Cascade delete.
	if err := model.ForceDelete(ctx, &u); err != nil {
		t.Fatal(err)
	}
	if n, _ := model.Count[Post](ctx, nil); n != 0 {
		t.Fatalf("cascade failed: %d posts", n)
	}
}

type UserV2 struct {
	model.Base
	Name  string `db:"name,size:150"`
	Phone string `db:"phone,index"`
}

func (UserV2) TableName() string { return "users" }

func TestDiffAddsColumns(t *testing.T) {
	ctx := setup(t)
	d := db.Default()
	up, _, err := migrate.Diff(ctx, d, []*model.Meta{model.MustMeta(&User{})})
	if err != nil {
		t.Fatal(err)
	}
	if len(up) != 0 {
		t.Fatalf("expected no changes, got %v", up)
	}
	up, down, err := migrate.Diff(ctx, d, []*model.Meta{model.MustMeta(&UserV2{})})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(up, "\n")
	if !strings.Contains(joined, `ADD COLUMN "phone" VARCHAR(255) NOT NULL DEFAULT ''`) || !strings.Contains(joined, "idx_users_phone") {
		t.Fatalf("missing add column:\n%s", joined)
	}
	if !strings.Contains(joined, `-- ALTER TABLE "users" DROP COLUMN "email"`) {
		t.Fatalf("removed column must be commented:\n%s", joined)
	}
	for _, s := range migrate.SplitStatements(joined) {
		if _, err := d.Exec(ctx, s); err != nil {
			t.Fatal(err, s)
		}
	}
	for _, s := range migrate.SplitStatements(strings.Join(down, "\n")) {
		if _, err := d.Exec(ctx, s); err != nil {
			t.Fatal(err, s)
		}
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := readFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
