package job

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
)

// The part of JSON Schema a job checks a model's answer against: a small
// closed set of keywords, so every port checks the same thing. A schema
// that uses any other keyword is refused by CheckSchema. Patterns are RE2.
//
// A problem line names the place and the rule, never the value.

var schemaNotes = []string{"$schema", "$id", "title", "description", "default", "examples"}
var schemaChecked = []string{"type", "enum", "const", "properties", "required", "additionalProperties",
	"items", "minItems", "maxItems", "minLength", "maxLength", "minimum", "maximum", "pattern"}
var schemaTypes = []string{"object", "array", "string", "integer", "number", "boolean", "null"}

func in(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func isInt(v any) bool {
	_, ok := v.(pyjson.Int)
	return ok
}

func floatOf(v any) (float64, bool) {
	switch x := v.(type) {
	case pyjson.Int:
		f, err := strconv.ParseFloat(x.Text, 64)
		return f, err == nil
	case pyjson.Float:
		return float64(x), true
	case float64:
		return x, true
	case int:
		return float64(x), true
	}
	return 0, false
}

// numText is str(v) of a number, as Python prints it in a problem line.
func numText(v any) string {
	switch x := v.(type) {
	case pyjson.Int:
		return x.Text
	case pyjson.Float:
		return pyjson.FloatRepr(float64(x))
	case float64:
		return pyjson.FloatRepr(x)
	}
	return fmt.Sprint(v)
}

// CheckSchema is the problems in a schema itself: a keyword outside the
// set, or a keyword with a value of the wrong shape.
func CheckSchema(schema any, at string) []string {
	s, ok := schema.(*pyjson.Object)
	if !ok {
		return []string{at + ": a schema must be an object"}
	}
	var out []string
	for _, key := range s.Keys() {
		if !in(schemaChecked, key) && !in(schemaNotes, key) {
			out = append(out, fmt.Sprintf("%s: the keyword `%s` is not checked here", at, key))
		}
	}
	if t := s.Value("type"); t != nil {
		if _, bad := typeNames(t); bad {
			out = append(out, at+": unknown type")
		}
	}
	for _, key := range []string{"enum", "required"} {
		if v, has := s.Get(key); has {
			if _, ok := v.([]any); !ok {
				out = append(out, fmt.Sprintf("%s: `%s` must be a list", at, key))
			}
		}
	}
	for _, key := range []string{"minItems", "maxItems", "minLength", "maxLength"} {
		if v, has := s.Get(key); has && !isInt(v) {
			out = append(out, fmt.Sprintf("%s: `%s` must be a whole number", at, key))
		}
	}
	for _, key := range []string{"minimum", "maximum"} {
		if v, has := s.Get(key); has {
			if _, ok := floatOf(v); !ok {
				out = append(out, fmt.Sprintf("%s: `%s` must be a number", at, key))
			}
		}
	}
	if v, has := s.Get("pattern"); has {
		p, ok := v.(string)
		if ok {
			_, err := regexp.Compile(p)
			ok = err == nil
		}
		if !ok {
			out = append(out, at+": `pattern` is not a regular expression RE2 reads")
		}
	}
	if props := s.Value("properties"); props != nil {
		po, ok := props.(*pyjson.Object)
		if !ok {
			out = append(out, at+": `properties` must be an object")
		} else {
			for _, name := range po.Keys() {
				out = append(out, CheckSchema(po.Value(name), at+"."+name)...)
			}
		}
	}
	if extra := s.Value("additionalProperties"); extra != nil {
		if _, isBool := extra.(bool); !isBool {
			out = append(out, CheckSchema(extra, at+".*")...)
		}
	}
	if items, has := s.Get("items"); has {
		out = append(out, CheckSchema(items, at+"[]")...)
	}
	return out
}

// typeNames is a schema's `type` as a list of names; bad is set when the
// list is empty or holds a name outside the set.
func typeNames(t any) (names []string, bad bool) {
	list, ok := t.([]any)
	if !ok {
		list = []any{t}
	}
	if len(list) == 0 {
		return nil, true
	}
	for _, n := range list {
		s, ok := n.(string)
		if !ok || !in(schemaTypes, s) {
			return nil, true
		}
		names = append(names, s)
	}
	return names, false
}

func hasType(v any, name string) bool {
	switch name {
	case "object":
		_, ok := v.(*pyjson.Object)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		if isInt(v) {
			return true
		}
		if f, ok := v.(pyjson.Float); ok {
			return float64(f) == math.Trunc(float64(f)) && !math.IsInf(float64(f), 0)
		}
		return false
	case "number":
		switch v.(type) {
		case pyjson.Int, pyjson.Float:
			return true
		}
		return false
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	}
	return false
}

// pyEq is Python's a == b for JSON values: true equals 1, 1 equals 1.0.
func pyEq(a, b any) bool {
	num := func(v any) (float64, bool) {
		if x, ok := v.(bool); ok {
			if x {
				return 1, true
			}
			return 0, true
		}
		return floatOf(v)
	}
	if x, ok := num(a); ok {
		y, ok2 := num(b)
		if ai, ok3 := a.(pyjson.Int); ok3 {
			if bi, ok4 := b.(pyjson.Int); ok4 {
				return ai.Text == bi.Text
			}
		}
		return ok2 && x == y
	}
	switch x := a.(type) {
	case nil:
		return b == nil
	case string:
		y, ok := b.(string)
		return ok && x == y
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !pyEq(x[i], y[i]) {
				return false
			}
		}
		return true
	case *pyjson.Object:
		y, ok := b.(*pyjson.Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for _, k := range x.Keys() {
			v, has := y.Get(k)
			if !has || !pyEq(x.Value(k), v) {
				return false
			}
		}
		return true
	}
	return false
}

// same is equal, with true never equal to 1.
func same(a, b any) bool {
	_, ab := a.(bool)
	_, bb := b.(bool)
	if ab || bb {
		return ab && bb && a == b
	}
	return pyEq(a, b)
}

// ValidateValue is the problems value has against schema, in a fixed
// order: the value's own rules, then its keys or items in the schema's
// order. The schema must have passed CheckSchema.
func ValidateValue(value any, schema any, at string) []string {
	s, _ := schema.(*pyjson.Object)
	if s == nil {
		return nil
	}
	var out []string
	if t := s.Value("type"); t != nil {
		names, _ := typeNames(t)
		ok := false
		for _, n := range names {
			ok = ok || hasType(value, n)
		}
		if !ok {
			return []string{at + ": not of type " + strings.Join(names, " or ")}
		}
	}
	if c, has := s.Get("const"); has && !pyEq(value, c) {
		out = append(out, at+": not the fixed value")
	}
	if e, has := s.Get("enum"); has {
		hit := false
		list, _ := e.([]any)
		for _, x := range list {
			hit = hit || same(value, x)
		}
		if !hit {
			out = append(out, at+": not one of the allowed values")
		}
	}
	bound := func(key string) (float64, string, bool) {
		v, has := s.Get(key)
		if !has {
			return 0, "", false
		}
		f, _ := floatOf(v)
		return f, numText(v), true
	}
	if text, ok := value.(string); ok {
		n := float64(pystr.Len(text))
		if b, t, has := bound("minLength"); has && n < b {
			out = append(out, at+": shorter than "+t)
		}
		if b, t, has := bound("maxLength"); has && n > b {
			out = append(out, at+": longer than "+t)
		}
		if p, has := s.Get("pattern"); has {
			if re, err := regexp.Compile(p.(string)); err != nil || !re.MatchString(text) {
				out = append(out, at+": does not match the pattern")
			}
		}
	}
	if _, isBool := value.(bool); !isBool {
		if f, ok := floatOf(value); ok {
			if b, t, has := bound("minimum"); has && f < b {
				out = append(out, at+": below the minimum "+t)
			}
			if b, t, has := bound("maximum"); has && f > b {
				out = append(out, at+": above the maximum "+t)
			}
		}
	}
	if list, ok := value.([]any); ok {
		n := float64(len(list))
		if b, t, has := bound("minItems"); has && n < b {
			out = append(out, fmt.Sprintf("%s: fewer than %s items", at, t))
		}
		if b, t, has := bound("maxItems"); has && n > b {
			out = append(out, fmt.Sprintf("%s: more than %s items", at, t))
		}
		if items, has := s.Get("items"); has {
			for i, item := range list {
				out = append(out, ValidateValue(item, items, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	}
	if o, ok := value.(*pyjson.Object); ok {
		props, _ := s.Value("properties").(*pyjson.Object)
		if props == nil {
			props = pyjson.NewObject()
		}
		extra, hasExtra := s.Get("additionalProperties")
		for _, key := range o.Keys() {
			if _, known := props.Get(key); !known && hasExtra && extra == false {
				out = append(out, fmt.Sprintf("%s.%s: not an allowed key", at, key))
			}
		}
		if req, _ := s.Value("required").([]any); req != nil {
			for _, k := range req {
				key, _ := k.(string)
				if _, has := o.Get(key); !has {
					out = append(out, fmt.Sprintf("%s: the key `%s` is missing", at, key))
				}
			}
		}
		for _, key := range props.Keys() {
			if v, has := o.Get(key); has {
				out = append(out, ValidateValue(v, props.Value(key), at+"."+key)...)
			}
		}
		if eo, ok := extra.(*pyjson.Object); ok {
			for _, key := range o.Keys() {
				if _, known := props.Get(key); !known {
					out = append(out, ValidateValue(o.Value(key), eo, at+"."+key)...)
				}
			}
		}
	}
	return out
}
