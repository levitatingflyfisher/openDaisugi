package steward

import (
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// randUTF8 generates deterministic random valid UTF-8 strings containing ASCII,
// 2-byte, 3-byte, and 4-byte runes (including CJK and emoji).
func randUTF8(rng *rand.Rand, minRunes, maxRunes int) string {
	alphabet := []rune{
		'a', 'Z', '0', ' ', '\n', '-', '_', '/', '.', ':',
		0x00E9,  // 2-byte e-acute
		0x03B1,  // 2-byte alpha
		0x2026,  // 3-byte ellipsis
		0x65E5,  // 3-byte CJK
		0x1F680, // 4-byte rocket
		0x1F9EA, // 4-byte test tube
	}
	n := minRunes
	if maxRunes > minRunes {
		n += rng.Intn(maxRunes - minRunes + 1)
	}
	var b strings.Builder
	b.Grow(n * 3)
	for i := 0; i < n; i++ {
		b.WriteRune(alphabet[rng.Intn(len(alphabet))])
	}
	return b.String()
}

// Property 1: UTF-8 truncation & byte-cap safety across clipBytes, clipLine,
// and fitView (2,000 deterministic seeded iterations).
func TestPotetoPropertyUTF8AndViewBudgetSafety(t *testing.T) {
	rng := rand.New(rand.NewSource(20261128))
	for i := 0; i < 2000; i++ {
		s := randUTF8(rng, 0, 120)
		capN := rng.Intn(200)
		got := clipBytes(s, capN)
		if !utf8.ValidString(got) {
			t.Fatalf("iter %d: clipBytes produced invalid UTF-8: %q", i, got)
		}
		if len(got) > capN {
			t.Fatalf("iter %d: len(clipBytes)=%d > cap=%d", i, len(got), capN)
		}
		if !strings.HasPrefix(s, got) {
			t.Fatalf("iter %d: clipBytes is not a prefix of input", i)
		}

		line := strings.ReplaceAll(s, "\n", " ") + "\n"
		lineCap := minViewLine + rng.Intn(160)
		cl := clipLine(line, lineCap)
		if !utf8.ValidString(cl) {
			t.Fatalf("iter %d: clipLine produced invalid UTF-8", i)
		}
		if len(cl) > lineCap {
			t.Fatalf("iter %d: len(clipLine)=%d > cap=%d", i, len(cl), lineCap)
		}
		if !strings.HasSuffix(cl, "\n") {
			t.Fatalf("iter %d: clipLine lost trailing newline: %q", i, cl)
		}
	}

	// fitView over 1,000 randomized views covering both tiny budgets [0..200]
	// and normal budgets [MinViewBytes, 16384].
	for i := 0; i < 1000; i++ {
		numLines := 1 + rng.Intn(120)
		lines := make([]string, numLines)
		for j := 0; j < numLines; j++ {
			body := strings.ReplaceAll(randUTF8(rng, 5, 80), "\n", " ")
			lines[j] = fmt.Sprintf("%d+1|%s\n", j, body)
		}
		budget := MinViewBytes + rng.Intn(12<<10)
		if i%4 == 0 {
			budget = rng.Intn(201)
		}
		fitted := fitView(lines, budget)
		if !utf8.ValidString(fitted) {
			t.Fatalf("iter %d: fitView produced invalid UTF-8", i)
		}
		if len(fitted) > budget {
			t.Fatalf("iter %d: fitView exceeded budget: len=%d > budget=%d", i, len(fitted), budget)
		}
	}
}

// Property 2: Steward event body cap (7168 bytes under DefaultCaps) and
// duplicate request_id idempotency (1,000 deterministic seeded iterations).
func TestPotetoPropertyBodyCapAndRequestIDIdempotency(t *testing.T) {
	caps := DefaultCaps()
	if got := MaxBody(caps); got != 7168 {
		t.Fatalf("MaxBody(DefaultCaps()) = %d, want 7168", got)
	}
	s, err := OpenStore(filepath.Join(t.TempDir(), "steward.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.MaxBody = MaxBody(caps)

	rng := rand.New(rand.NewSource(7168))
	seen := map[string]int64{}
	count := 0
	for i := 0; i < 1000; i++ {
		// Half boundary tests around 7168, half idempotency collision tests.
		if i%2 == 0 {
			delta := rng.Intn(21) - 10 // [7158..7178]
			bodyLen := 7168 + delta
			body := strings.Repeat("a", bodyLen)
			reqID := fmt.Sprintf("cap-%d", i)
			id, dup, err := s.Send(SourceLead, "worker", reqID, body)
			if bodyLen > 7168 {
				if !errors.Is(err, ErrTooLong) {
					t.Fatalf("iter %d: bodyLen=%d expected ErrTooLong, got (%d, %v, %v)", i, bodyLen, id, dup, err)
				}
			} else {
				if err != nil || dup || id <= 0 {
					t.Fatalf("iter %d: bodyLen=%d expected queued, got (%d, %v, %v)", i, bodyLen, id, dup, err)
				}
				count++
			}
		} else {
			key := fmt.Sprintf("idem-%d", rng.Intn(64))
			body := fmt.Sprintf("payload-%d", rng.Intn(1000))
			id, dup, err := s.Send(SourceLead, "worker", key, body)
			if err != nil {
				t.Fatalf("iter %d: send error %v", i, err)
			}
			if prev, exists := seen[key]; exists {
				if !dup || id != prev {
					t.Fatalf("iter %d: duplicate request_id %q returned (%d, dup=%v), want (%d, dup=true)", i, key, id, dup, prev)
				}
			} else {
				if dup || id <= 0 {
					t.Fatalf("iter %d: fresh request_id %q returned (%d, dup=%v)", i, key, id, dup)
				}
				seen[key] = id
				count++
			}
		}
	}
	evs, err := s.Events(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != count {
		t.Fatalf("stored event count = %d, want %d (duplicate request_ids leaked rows)", len(evs), count)
	}
}

// Property 3: Note and sender name sanitization rejects path traversal,
// leading dashes, NUL bytes, and oversized identifiers (2,000 iterations).
func TestPotetoPropertyPathAndNameSanitization(t *testing.T) {
	rng := rand.New(rand.NewSource(3535))
	poison := []string{"/", "\\", "..", "\x00", "\n", " ", "\t", "$", ";", "|", "`"}
	for i := 0; i < 2000; i++ {
		raw := randUTF8(rng, 0, 140)
		if ValidNoteName(raw) {
			if raw == "." || raw == ".." || strings.HasPrefix(raw, "-") || len(raw) == 0 || len(raw) > 128 {
				t.Fatalf("iter %d: ValidNoteName accepted forbidden name %q", i, raw)
			}
			for _, bad := range poison {
				if strings.Contains(raw, bad) {
					t.Fatalf("iter %d: ValidNoteName accepted poisoned char %q in %q", i, bad, raw)
				}
			}
		}
		if ValidName(raw) {
			if len(raw) == 0 || len(raw) > 32 || raw[0] < 'a' || raw[0] > 'z' {
				t.Fatalf("iter %d: ValidName accepted bad sender %q", i, raw)
			}
			for _, bad := range poison {
				if strings.Contains(raw, bad) {
					t.Fatalf("iter %d: ValidName accepted poisoned char %q in %q", i, bad, raw)
				}
			}
		}
	}
}

// Property 4: Frozen view prefix and refreeze triggers (1,000 iterations).
func TestPotetoPropertyFreezeDecisionInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(202020))
	for i := 0; i < 1000; i++ {
		baseCount := 1 + rng.Intn(30)
		base := make([]string, baseCount)
		for j := 0; j < baseCount; j++ {
			base[j] = fmt.Sprintf("%d+1|msg-%d\n", j, rng.Intn(1000))
		}
		budget := MinViewBytes + rng.Intn(8<<10)
		fr := &Frozen{Lines: append([]string(nil), base...), Budget: budget}

		// Identical view + same budget never triggers refreeze.
		if why := freezeFor(fr, base, budget); why != "" {
			t.Fatalf("iter %d: identical view triggered refreeze %q", i, why)
		}
		// Different budget always triggers FreezeBudget.
		if why := freezeFor(fr, base, budget+1); why != FreezeBudget {
			t.Fatalf("iter %d: budget change returned %q, want %q", i, why, FreezeBudget)
		}
		// Mutating any line inside the frozen prefix always triggers FreezeMerge.
		mut := append([]string(nil), base...)
		idx := rng.Intn(baseCount)
		mut[idx] = "merged|" + mut[idx]
		if why := freezeFor(fr, mut, budget); why != FreezeMerge {
			t.Fatalf("iter %d: mutated prefix returned %q, want %q", i, why, FreezeMerge)
		}
		// Appending > freezeGrowBytes always triggers FreezeGrown.
		grown := append([]string(nil), base...)
		grown = append(grown, strings.Repeat("x", freezeGrowBytes+1)+"\n")
		if why := freezeFor(fr, grown, budget); why != FreezeGrown {
			t.Fatalf("iter %d: oversized append returned %q, want %q", i, why, FreezeGrown)
		}
	}
}
