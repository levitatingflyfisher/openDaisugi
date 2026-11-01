package allotment

import "testing"

func TestOwnerKind(t *testing.T) {
	for _, c := range []struct {
		owner Owner
		kind  string
	}{
		{"pane:w1:p3", "pane"},
		{"plugin:notes", "plugin"},
		{"local", "local"},
		{"local:pando", "local"},
		{"token:laptop", "token"},
		{"token:operator", "token"},
		// Not an owner: an empty one, a kind alone that needs an id, an
		// unknown kind, and a kind with an empty id.
		{"", ""},
		{"pane", ""},
		{"plugin", ""},
		{"token", ""},
		{"root:x", ""},
		{"token:", ""},
		{"pane:", ""},
		{"local:", ""},
		{"LOCAL", ""},
	} {
		if got := c.owner.Kind(); got != c.kind {
			t.Errorf("Owner(%q).Kind() = %q, want %q", c.owner, got, c.kind)
		}
		if got := c.owner.Valid(); got != (c.kind != "") {
			t.Errorf("Owner(%q).Valid() = %v", c.owner, got)
		}
	}
}

func TestOnlyATokenOwnerIsRemote(t *testing.T) {
	for owner, want := range map[Owner]bool{
		"token:laptop": true, "pane:w1:p3": false, "plugin:x": false,
		"local": false, "local:pando": false, "": false,
	} {
		if got := owner.Remote(); got != want {
			t.Errorf("Owner(%q).Remote() = %v, want %v", owner, got, want)
		}
	}
}
