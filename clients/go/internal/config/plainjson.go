package config

import "daisugi-verify/internal/pyjson"

// PlainJSON is a YAML value as compact JSON, for a section another
// package reads as JSON.
func PlainJSON(v Value) (string, error) {
	p, err := plain(v)
	if err != nil {
		return "", err
	}
	return pyjson.Dumps(p, false), nil
}
