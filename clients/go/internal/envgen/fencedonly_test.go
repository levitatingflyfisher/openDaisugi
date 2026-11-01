package envgen

import (
	"path/filepath"
	"testing"

	"daisugi-verify/internal/pathways"
)

// tests/test_fenced_only_readers.py: a fenced_only local body is a hit only
// for a fenced caller (security condition 3); for any other caller envelope_for
// generates fresh, as if nothing matched.

// fencedStore is twoHalfStore with its pathway marked fenced_only.
func fencedStore(t *testing.T) *pathways.Store {
	t.Helper()
	s := twoHalfStore(t)
	l, err := pathways.OpenLocal(pathways.LocalPath(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	body, err := l.Get("pw")
	if err != nil || body == nil {
		t.Fatalf("%v %v", body, err)
	}
	body.Obj.Set("fenced_only", true)
	if why, err := pathways.StorePathway(s, body); why != "" || err != nil {
		t.Fatalf("%q %v", why, err)
	}
	return s
}

func TestEnvelopeForHitsAFencedOnlyBodyOnlyForAFencedCaller(t *testing.T) {
	for _, fenced := range []bool{false, true} {
		s := fencedStore(t)
		cache, err := OpenCache(filepath.Join(t.TempDir(), "envelope_cache.db"))
		if err != nil {
			t.Fatal(err)
		}
		o := Options{Task: "anything", Store: s, MatcherKey: "lexical", Stakes: "medium", MaxTaskChars: 4000,
			Cache: cache, FencedCaller: fenced}
		o.Defaults()
		fresh := envOf(t, `{"generated_by": "fresh", "task": "anything", "permissions": {"file_read": ["/srv/**"]}}`)
		cache.Put(fresh, o.key(o.Models[0], nil))
		res, err := Generate(o)
		if err != nil {
			t.Fatal(err)
		}
		want, hits := "fresh", int64(0)
		if fenced {
			want, hits = "compiled-pathway:pw", 1
		}
		if res.Envelope.Value("generated_by") != want {
			t.Fatalf("fenced=%v: %v", fenced, res.Envelope.Value("generated_by"))
		}
		if row, err := s.Get("pw"); err != nil || row["hit_count"] != hits {
			t.Fatalf("fenced=%v: hits %v %v", fenced, row["hit_count"], err)
		}
	}
}
