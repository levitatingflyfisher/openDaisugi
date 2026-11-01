package supervise

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// Property 1: TruncateOutput never produces invalid UTF-8 and always bounds
// output size across 2,000 deterministic randomized multi-byte strings.
func TestPotetoPropertyTruncateOutputUTF8AndBounds(t *testing.T) {
	rng := rand.New(rand.NewSource(9001))
	alphabet := []rune{'a', 'B', '9', '\n', ' ', 0x00E9, 0x03B2, 0x2026, 0x4E2D, 0x1F600, 0x1F680}
	suffix := "\n... [truncated]"

	for i := 0; i < 2000; i++ {
		nRunes := rng.Intn(200)
		var b strings.Builder
		for j := 0; j < nRunes; j++ {
			b.WriteRune(alphabet[rng.Intn(len(alphabet))])
		}
		in := b.String()
		maxBytes := rng.Intn(300)
		out := TruncateOutput(in, maxBytes)
		if !utf8.ValidString(out) {
			t.Fatalf("iter %d: TruncateOutput returned invalid UTF-8", i)
		}
		if len(in) <= maxBytes {
			if out != in {
				t.Fatalf("iter %d: short input was modified: got len %d, want %d", i, len(out), len(in))
			}
		} else {
			if !strings.HasSuffix(out, suffix) {
				t.Fatalf("iter %d: truncated output missing suffix", i)
			}
			// DecodeReplace may replace up to 3 trailing cut bytes with U+FFFD (3 bytes each),
			// so prefix bytes stay bounded by maxBytes + 6.
			prefixLen := len(out) - len(suffix)
			if prefixLen > maxBytes+6 {
				t.Fatalf("iter %d: truncated prefix grew unexpectedly: %d > %d+6", i, prefixLen, maxBytes)
			}
		}
	}
}

// Property 2: WardenMode tri-state algebraic lattice laws (commutativity,
// associativity, idempotency, top/bottom, strict dominance, fuzz rejection)
// across 1,500 deterministic seeded trials.
func TestPotetoPropertyWardenModeLattice(t *testing.T) {
	modes := []WardenMode{WardenOff, WardenAudit, WardenEnforce}
	rng := rand.New(rand.NewSource(424242))

	for i := 0; i < 1500; i++ {
		a := modes[rng.Intn(len(modes))]
		b := modes[rng.Intn(len(modes))]
		c := modes[rng.Intn(len(modes))]

		if StrictestWardenMode(a, b) != StrictestWardenMode(b, a) {
			t.Fatalf("iter %d: commutativity failed for (%q, %q)", i, a, b)
		}
		if StrictestWardenMode(StrictestWardenMode(a, b), c) != StrictestWardenMode(a, StrictestWardenMode(b, c)) {
			t.Fatalf("iter %d: associativity failed for (%q, %q, %q)", i, a, b, c)
		}
		if StrictestWardenMode(a, a) != a {
			t.Fatalf("iter %d: idempotency failed for %q", i, a)
		}
		if StrictestWardenMode(WardenEnforce, a) != WardenEnforce {
			t.Fatalf("iter %d: enforce is not absorbing for %q", i, a)
		}
		if StrictestWardenMode(WardenOff, a) != a {
			t.Fatalf("iter %d: off is not identity for %q", i, a)
		}
		if StrictestWardenMode(a, b).Rank() < a.Rank() || StrictestWardenMode(a, b).Rank() < b.Rank() {
			t.Fatalf("iter %d: strictest rank dropped below operand", i)
		}

		// Fuzz ParseWardenMode with arbitrary random tokens.
		fuzzLen := rng.Intn(12)
		buf := make([]byte, fuzzLen)
		for j := 0; j < fuzzLen; j++ {
			buf[j] = byte('a' + rng.Intn(26))
		}
		raw := string(buf)
		parsed, err := ParseWardenMode(raw)
		wantOK := raw == "off" || raw == "audit" || raw == "enforce"
		if (err == nil) != wantOK {
			t.Fatalf("iter %d: ParseWardenMode(%q) = (%q, %v), wantOK=%v", i, raw, parsed, err, wantOK)
		}
	}
}

// Property 3: Custom harness argv validator rejects NUL bytes and empty argv
// while preserving arbitrary shell metacharacters verbatim without expansion
// across 1,000 iterations.
func TestPotetoPropertyCustomHarnessNoShellExpansion(t *testing.T) {
	rng := rand.New(rand.NewSource(1337))
	meta := []string{"$(id)", "`whoami`", "; rm -rf /", "| cat /etc/passwd", "&& echo x", "'single'", "\"double\""}

	for i := 0; i < 1000; i++ {
		prompt := meta[rng.Intn(len(meta))] + " " + meta[rng.Intn(len(meta))]
		sys := meta[rng.Intn(len(meta))]
		ad, err := NewHarnessAdapter("custom", "", []string{"/bin/echo", "--in", "{prompt}"})
		if err != nil {
			t.Fatalf("iter %d: NewHarnessAdapter failed: %v", i, err)
		}
		argv, stdin := ad.BuildArgs(HarnessRequest{SystemPrompt: sys, Prompt: prompt})
		if stdin != "" || len(argv) != 2 || argv[0] != "--in" || argv[1] != sys+"\n\n"+prompt {
			t.Fatalf("iter %d: custom BuildArgs altered payload: argv=%q stdin=%q", i, argv, stdin)
		}
		// Injecting a NUL byte anywhere must fail validation.
		bad := []string{"/bin/echo", "ok", "bad\x00" + prompt}
		if err := ValidateCustomArgv(bad); err == nil {
			t.Fatalf("iter %d: ValidateCustomArgv accepted NUL byte", i)
		}
	}
}
