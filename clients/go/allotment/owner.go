package allotment

import "strings"

// Owner is a proven identity, read from the connection and never from
// the claim: pane:<id> or plugin:<id> on the socket, local or
// local:<name> for any other process of the user on the socket, and
// token:<name> over HTTP. Ceilings and shares are keyed by it. A holder
// is only a label.
type Owner string

// The kinds of owner. A kind is also a key of the owners section, where
// it sets the rule for every owner of that kind.
const (
	KindPane   = "pane"
	KindPlugin = "plugin"
	KindLocal  = "local"
	KindToken  = "token"
)

// Kind is the owner's kind, or "" when the text is not an owner.
func (o Owner) Kind() string {
	s := string(o)
	if s == KindLocal {
		return KindLocal
	}
	kind, id, ok := strings.Cut(s, ":")
	if !ok || id == "" {
		return ""
	}
	switch kind {
	case KindPane, KindPlugin, KindLocal, KindToken:
		return kind
	}
	return ""
}

// Valid reports whether the text is an owner.
func (o Owner) Valid() bool { return o.Kind() != "" }

// Remote reports whether the owner came over HTTP. The guard of an
// offered card applies to such an owner.
func (o Owner) Remote() bool { return o.Kind() == KindToken }
