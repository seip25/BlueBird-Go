package model

import (
	"context"
	"fmt"
	"reflect"
)

// LoadMany loads the children C of each parent P in one query (no N+1).
// fk is the column of C that points to P's primary key.
//
//	type User struct { model.Base; Name string; Posts []Post `db:"-"` }
//	err := model.LoadMany(ctx, users, "user_id", func(u *User, posts []Post) { u.Posts = posts })
func LoadMany[P any, C any](ctx context.Context, parents []P, fk string, assign func(*P, []C)) error {
	if len(parents) == 0 {
		return nil
	}
	pm, err := MetaOf(new(P))
	if err != nil {
		return err
	}
	cm, err := MetaOf(new(C))
	if err != nil {
		return err
	}
	fkField := cm.Field(fk)
	if fkField == nil {
		return fmt.Errorf("model: %s has no column %q", cm.Name, fk)
	}
	ids := make([]any, 0, len(parents))
	for i := range parents {
		ids = append(ids, reflect.ValueOf(&parents[i]).Elem().FieldByIndex(pm.PK.Index).Interface())
	}
	children, err := Query[C](ctx).WhereIn(fk, ids).All()
	if err != nil {
		return err
	}
	groups := map[string][]C{}
	for _, c := range children {
		key := fmt.Sprint(reflect.ValueOf(c).FieldByIndex(fkField.Index).Interface())
		groups[key] = append(groups[key], c)
	}
	for i := range parents {
		key := fmt.Sprint(ids[i])
		list := groups[key]
		if list == nil {
			list = []C{}
		}
		assign(&parents[i], list)
	}
	return nil
}

// LoadOne loads the parent P of each child C (belongs-to) in one query.
// fk is the column of C that holds P's primary key.
//
//	err := model.LoadOne(ctx, posts, "user_id", func(p *Post, u *User) { p.User = u })
func LoadOne[C any, P any](ctx context.Context, children []C, fk string, assign func(*C, *P)) error {
	if len(children) == 0 {
		return nil
	}
	cm, err := MetaOf(new(C))
	if err != nil {
		return err
	}
	pm, err := MetaOf(new(P))
	if err != nil {
		return err
	}
	fkField := cm.Field(fk)
	if fkField == nil {
		return fmt.Errorf("model: %s has no column %q", cm.Name, fk)
	}
	seen := map[string]bool{}
	var ids []any
	for i := range children {
		fv := reflect.ValueOf(&children[i]).Elem().FieldByIndex(fkField.Index)
		if fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				continue
			}
			fv = fv.Elem()
		}
		k := fmt.Sprint(fv.Interface())
		if !seen[k] {
			seen[k] = true
			ids = append(ids, fv.Interface())
		}
	}
	if len(ids) == 0 {
		return nil
	}
	parents, err := Query[P](ctx).WhereIn(pm.PK.Column, ids).All()
	if err != nil {
		return err
	}
	byID := map[string]*P{}
	for i := range parents {
		byID[fmt.Sprint(reflect.ValueOf(&parents[i]).Elem().FieldByIndex(pm.PK.Index).Interface())] = &parents[i]
	}
	for i := range children {
		fv := reflect.ValueOf(&children[i]).Elem().FieldByIndex(fkField.Index)
		if fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				continue
			}
			fv = fv.Elem()
		}
		if p := byID[fmt.Sprint(fv.Interface())]; p != nil {
			assign(&children[i], p)
		}
	}
	return nil
}
