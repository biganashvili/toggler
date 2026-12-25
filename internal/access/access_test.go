package access

import "testing"

func key(s string) *string { return &s }

func TestGrantsCoverOnlyThePlacesTheyName(t *testing.T) {
	r := &Role{Grants: []Grant{
		{Project: key("shop"), Permissions: []Permission{Manage}},
		{Project: key("shop"), Environment: key("dev"), Permissions: []Permission{Edit}},
		{Environment: key("staging"), Permissions: []Permission{Edit, Review}},
	}}
	for _, c := range []struct {
		p            Permission
		project, env string
		want         bool
	}{
		{Manage, "shop", "", true},
		{Manage, "blog", "", false},
		{Manage, "", "", false}, // creating a project needs every project
		{Edit, "shop", "dev", true},
		{Edit, "shop", "prod", false},
		{Edit, "blog", "dev", false},
		{Edit, "blog", "staging", true},
		{Edit, "shop", "", false}, // every environment
		{Review, "shop", "dev", false},
		{Review, "shop", "staging", true},
	} {
		if got := r.Allows(c.p, c.project, c.env); got != c.want {
			t.Errorf("Allows(%s, %q, %q) = %v, want %v", c.p, c.project, c.env, got, c.want)
		}
	}
	if !r.AllowsAll(Edit, "shop", []string{"dev", "staging"}) || r.AllowsAll(Edit, "shop", []string{"dev", "prod"}) || r.AllowsAll(Edit, "shop", nil) {
		t.Error("AllowsAll must need every environment, by one grant or several")
	}
	var none *Role
	if !none.Allows(Manage, "", "") || !none.AllowsAll(Edit, "shop", nil) {
		t.Error("no custom role means no limits")
	}
	if (&Role{}).Allows(Edit, "shop", "dev") {
		t.Error("a role without grants allows nothing")
	}
}
