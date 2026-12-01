package sprig

import (
	"net/url"
	"os"
	"strings"
)

// providerKey reads a provider's key from the environment for a call to
// base. The key goes to its provider's own host over https and nowhere else:
// any other server (a local model, a router, a mistyped address) gets a key
// only when the operator hands one over, with --key-fd or a profile's
// key_env. provider is the wire's default base; names are tried in order.
func providerKey(base, provider string, names ...string) string {
	if !sameProvider(base, provider) {
		return ""
	}
	for _, n := range names {
		if key := strings.TrimSpace(os.Getenv(n)); key != "" {
			return key
		}
	}
	return ""
}

// sameProvider says whether base is the provider's own host over https.
func sameProvider(base, provider string) bool {
	b, err := url.Parse(strings.TrimSpace(base))
	if err != nil || !strings.EqualFold(b.Scheme, "https") || b.User != nil || b.Opaque != "" {
		return false
	}
	p, err := url.Parse(provider)
	if err != nil || (b.Port() != "" && b.Port() != "443") {
		return false
	}
	return strings.EqualFold(b.Hostname(), p.Hostname())
}
