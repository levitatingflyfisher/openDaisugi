package config

import (
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"daisugi-verify/internal/datahome"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pyyaml"
	"daisugi-verify/internal/wardenroot"
)

// This file is save_config(load_config(path).model_copy(update=...)):
// the whole Config, every field as pydantic dumps it in JSON mode, keys
// sorted, written with yaml.safe_dump. A value this package cannot turn
// into the form pydantic would dump is ErrUnsupported: the caller then
// refuses before it writes anything.

// defaults is Config() as model_dump(mode="json") gives it; data_dir is
// the data home (datahome.Dir) for this process's environment and home.
func defaults(home string) map[string]any {
	null := any(nil)
	return map[string]any{
		"model": "anthropic/claude-sonnet-4-20250514", "max_task_chars": pyjson.Int{Text: "4000"},
		"z3_timeout_ms": pyjson.Int{Text: "500"}, "data_dir": datahome.Dir(os.Getenv, home, datahome.Exists),
		"auto_tend": null, "auto_tend_model": null, "auto_tend_paid": false, "self_improve": false, "router_local_model": null, "routing_mode": "rules", "routing_model": null, "router_grader": null, "switchyard_route_id": "daisugi",
		"switchyard_capable_model": "claude-sonnet-5", "switchyard_efficient_model": null,
		"switchyard_api_key_env": null, "shell_allow_decomposition": false, "warden_mode": "audit", "warden_ask": false,
		"dialect_enforce": null,
		"verifier_client": "python", "matcher_model": "lexical", "llm_backend": null, "llm_base_url": null,
		"llm_host_kind": null, "llm_host_model": null, "llm_context_window": null,
		"envelope_source": "evidence-inferred", "pathway_store_backend": "sqlite", "floor_report": null,
		"floor":        floorObject(map[string]any{"backend": "auto", "notify_cmd": null, "tmux_socket": null, "coppice_socket": null}),
		"voice_engine": "faster-whisper", "voice_model": "tiny.en", "voice_device": "cpu", "voice_compute_type": "int8",
		"voice_cleanup": false, "voice_cleanup_model": null, "voice_cleanup_base_url": null,
		"voice_server_url": "http://127.0.0.1:7477",
	}
}

func floorObject(m map[string]any) *pyjson.Object {
	o := pyjson.NewObject()
	for _, k := range []string{"backend", "coppice_socket", "notify_cmd", "tmux_socket"} {
		o.Set(k, m[k])
	}
	return o
}

// plain is a YAML value as model_dump(mode="json") keeps an Any field:
// mappings with their keys sorted, as yaml.safe_dump(sort_keys=True)
// writes them.
func plain(v Value) (any, error) {
	switch v.Kind {
	case Null:
		return nil, nil
	case Bool:
		return v.B, nil
	case Int:
		n, ok := new(big.Int).SetString(strings.ReplaceAll(v.Text, "_", ""), 0)
		if !ok {
			return nil, ErrUnsupported
		}
		return pyjson.Int{Text: n.String()}, nil
	case Float:
		f, err := strconv.ParseFloat(strings.ReplaceAll(v.Text, "_", ""), 64)
		if err != nil {
			return nil, ErrUnsupported
		}
		return pyjson.Float(f), nil
	case Str:
		return v.Text, nil
	case Seq:
		out := []any{}
		for _, x := range v.Items {
			p, err := plain(x)
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, nil
	case Map:
		if v.NonStrKeys > 0 {
			return nil, ErrUnsupported
		}
		keys := append([]string{}, v.Keys...)
		sort.Strings(keys)
		o := pyjson.NewObjectCap(len(keys))
		for _, k := range keys {
			p, err := plain(v.Map[k])
			if err != nil {
				return nil, err
			}
			o.Set(k, p)
		}
		return o, nil
	}
	return nil, ErrUnsupported
}

// dumped is the value pydantic keeps for v in a field of type t.
func dumped(v Value, t fieldType) (any, error) {
	if v.Kind == Null {
		return nil, nil
	}
	switch t {
	case tAny:
		return plain(v)
	case tStr, tOptStr:
		return v.Text, nil
	case tPath:
		return wardenroot.PathStr(v.Text), nil
	case tInt, tOptInt:
		switch v.Kind {
		case Int:
			n, ok := new(big.Int).SetString(strings.ReplaceAll(v.Text, "_", ""), 10)
			if !ok {
				return nil, ErrUnsupported
			}
			return pyjson.Int{Text: n.String()}, nil
		case Bool:
			if v.B {
				return pyjson.Int{Text: "1"}, nil
			}
			return pyjson.Int{Text: "0"}, nil
		case Float:
			f, err := strconv.ParseFloat(v.Text, 64)
			if err != nil || f != float64(int64(f)) {
				return nil, ErrUnsupported
			}
			return pyjson.Int{Text: strconv.FormatInt(int64(f), 10)}, nil
		case Str:
			s := strings.ReplaceAll(strings.TrimSpace(v.Text), "_", "")
			if reIntFloat().MatchString(s) {
				s = s[:strings.IndexByte(s, '.')]
			}
			n, ok := new(big.Int).SetString(strings.TrimPrefix(s, "+"), 10)
			if !ok {
				return nil, ErrUnsupported
			}
			return pyjson.Int{Text: n.String()}, nil
		}
	case tBool, tOptBool:
		return boolOf(v), nil
	case tFloor:
		m := map[string]any{"backend": "auto", "notify_cmd": nil, "tmux_socket": nil, "coppice_socket": nil}
		for _, f := range FloorFields {
			if sub, present := v.Map[f.Name]; present {
				x, err := dumped(sub, f.Type)
				if err != nil {
					return nil, err
				}
				m[f.Name] = x
			}
		}
		return floorObject(m), nil
	}
	return nil, ErrUnsupported
}

// Save writes load_config(path).model_copy(update=updates) to path as
// save_config does. updates holds str values, or nil for None.
func Save(path, home string, updates map[string]any) error {
	text, err := Dump(path, home, updates)
	if err != nil {
		return err
	}
	// The data folder holds the commands as captured: a folder made here
	// is 0700, as make_private_dirs makes it.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return wardenroot.ReplaceFilePrivate(path, text)
}

// Dump is the text Save would write.
func Dump(path, home string, updates map[string]any) (string, error) {
	vals := defaults(home)
	raw, err := os.ReadFile(path)
	if err == nil {
		doc, perr := Parse(string(raw))
		var top *TopLevelError
		switch {
		case errors.As(perr, &top):
			if _, lerr := Load(path); lerr != nil {
				return "", lerr
			}
		case perr != nil:
			return "", perr
		default:
			if _, err := FromDoc(doc); err != nil {
				return "", err
			}
			for _, f := range Fields {
				v, present := doc.Vals[f.Name]
				if !present {
					continue
				}
				x, err := dumped(v, f.Type)
				if err != nil {
					return "", err
				}
				if (f.Type == tAny || f.Name == "default_profile") && x == nil {
					continue // left out of the dump when None
				}
				vals[f.Name] = x
			}
		}
	} else if !os.IsNotExist(err) {
		return "", ErrUnsupported
	}
	for k, v := range updates {
		vals[k] = v
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	o := pyjson.NewObjectCap(len(keys))
	for _, k := range keys {
		o.Set(k, vals[k])
	}
	text, why := pyyaml.SafeDump(o)
	if why != nil {
		return "", ErrUnsupported
	}
	return text, nil
}
