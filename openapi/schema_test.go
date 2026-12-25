package openapi

import (
	"reflect"
	"strings"
	"testing"
)

type embedded struct {
	ID int64 `json:"id"`
}
type page[T any] struct {
	Data []T `json:"data"`
}
type withBase struct {
	embedded
	File []byte `json:"file"`
}

func TestEmbeddedStructsAndNames(t *testing.T) {
	schemas := map[string]any{}
	ref := schemaFor(reflect.TypeOf(page[withBase]{}), schemas)["$ref"].(string)
	if strings.ContainsAny(strings.TrimPrefix(ref, "#/components/schemas/"), "[]/") {
		t.Errorf("invalid $ref %s", ref)
	}
	props := schemas["withBase"].(map[string]any)["properties"].(map[string]any)
	if props["id"] == nil || props["embedded"] != nil || props["file"].(map[string]any)["type"] != "string" {
		t.Errorf("%v", props)
	}
}
