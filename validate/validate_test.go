package validate

import (
	"errors"
	"testing"
)

type addr struct {
	City string `json:"city" validate:"required"`
}

type form struct {
	Name     string   `json:"name" validate:"trim,required,min=2,max=5" label:"Nombre"`
	Email    string   `json:"email" validate:"trim,lower,required,email"`
	Age      int      `json:"age" validate:"min=18,max=99"`
	Role     string   `json:"role" validate:"in=user|admin"`
	Password string   `json:"password" validate:"password"`
	Confirm  string   `json:"confirm" validate:"match=Password"`
	Code     string   `json:"code" validate:"pattern=^[A-Z]{2,3}$"`
	Tags     []string `json:"tags" validate:"max=2"`
	Bio      string   `json:"bio" validate:"xss"`
	Address  addr     `json:"address"`
}

func TestStruct(t *testing.T) {
	f := form{Name: "  Ana  ", Email: " ANA@X.COM ", Age: 20, Role: "user", Password: "Secret123", Confirm: "Secret123", Code: "AR", Bio: "<b>", Address: addr{City: "Montevideo"}}
	if err := Struct(&f, "es"); err != nil {
		t.Fatal(err)
	}
	if f.Name != "Ana" || f.Email != "ana@x.com" || f.Bio != "&lt;b&gt;" {
		t.Fatalf("modifiers: %+v", f)
	}
	bad := form{Name: "A", Email: "x", Age: 10, Role: "root", Password: "abc", Confirm: "zzz", Code: "a,b", Tags: []string{"a", "b", "c"}}
	err := Struct(&bad, "es")
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("expected Errors, got %v", err)
	}
	for _, field := range []string{"name", "email", "age", "role", "password", "confirm", "code", "tags", "address.city"} {
		if !errs.Has(field) {
			t.Errorf("missing error for %s: %v", field, errs)
		}
	}
	if errs.Get("name") != "El campo Nombre debe tener al menos 2 caracteres" {
		t.Errorf("message: %s", errs.Get("name"))
	}
	if errs.Get("age") != "El campo age debe ser como mínimo 18" {
		t.Errorf("number message: %s", errs.Get("age"))
	}
	en := Struct(&form{Email: "x@y.co", Name: "Bob"}, "en").(Errors)
	if en.Get("address.city") != "The city field is required" {
		t.Errorf("en: %v", en)
	}
}

func TestOptionalAndCustom(t *testing.T) {
	type opt struct {
		Website string `json:"website" validate:"url"`
		DNI     string `json:"dni" validate:"required,dni"`
	}
	Register("dni", func(v reflectValue, _ string, _ reflectValue) bool { return len(v.String()) == 8 }, map[string]string{"es": "{field} inválido"})
	err := Struct(&opt{DNI: "123"}, "es").(Errors)
	if len(err) != 1 || err.Get("dni") != "dni inválido" {
		t.Fatalf("custom rule: %v", err)
	}
}

func TestListsAndMapsAreValidated(t *testing.T) {
	type item struct {
		Qty int `json:"qty" validate:"required,min=1"`
	}
	type order struct {
		Items []item          `json:"items" validate:"required"`
		By    map[string]item `json:"by"`
		Tags  []string        `json:"tags" validate:"max=2,dive,required,max=3"`
		Next  []*order        `json:"next"`
	}
	ok := order{Items: []item{{1}}, Tags: []string{"a"}, Next: []*order{nil}}
	if err := Struct(&ok, "en"); err != nil {
		t.Fatal(err)
	}
	bad := order{Items: []item{{1}, {0}}, By: map[string]item{"k": {0}}, Tags: []string{"", "long"}, Next: []*order{{}}}
	errs, _ := Struct(&bad, "en").(Errors)
	for _, field := range []string{"items.1.qty", "by.k.qty", "tags.0", "tags.1", "next.0.items"} {
		if errs.Get(field) == "" {
			t.Errorf("no error for %s in %v", field, errs)
		}
	}
	many := order{Items: make([]item, 5000)}
	if errs, _ := Struct(&many, "en").(Errors); len(errs) == 0 || len(errs) > 101 {
		t.Errorf("%d errors for a list of 5000", len(errs))
	}
}
