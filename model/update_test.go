package model_test

import (
	"testing"

	"github.com/seip25/bluebird-go/model"
)

func TestQueryUpdateEncodesJSONAndKeepsTheMap(t *testing.T) {
	ctx := setup(t)
	u := User{Name: "Ana", Email: "ana@example.com", Password: "secret"}
	if err := model.Create(ctx, &u); err != nil {
		t.Fatal(err)
	}
	values := map[string]any{"settings": map[string]any{"theme": "dark"}}
	if n, err := model.Query[User](ctx).WhereEq("id", u.ID).Update(values); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if len(values) != 1 {
		t.Errorf("the map of the caller was modified: %v", values)
	}
	if _, err := model.Find[User](ctx, u.ID); err != nil {
		t.Fatalf("the stored JSON is not readable: %v", err)
	}
}
