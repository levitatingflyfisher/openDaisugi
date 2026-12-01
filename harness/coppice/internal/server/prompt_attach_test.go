package server

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/opendaisugi/coppice/internal/adapters"
	"github.com/opendaisugi/coppice/internal/pane"
	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/toolchain"
)

// attachingProc is a headless harness that takes attachments, as sprig
// does. It records every attachment list it is handed.
type attachingProc struct {
	*fakeProc
	mu  sync.Mutex
	got [][]string
}

func (p *attachingProc) PromptWithAttachments(_ string, atts []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, append([]string(nil), atts...))
	return nil
}

func (p *attachingProc) seen() [][]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][]string(nil), p.got...)
}

type attachingAdapter struct {
	name string
	proc *attachingProc
}

func (a *attachingAdapter) Name() string { return a.name }

func (a *attachingAdapter) Start(_ context.Context, _ pane.StartOpts, _ *pane.Grid) (pane.Proc, error) {
	return a.proc, nil
}

// An attachment on agent.prompt is a media handle and nothing else. A path
// would make the harness read a file outside its warden (sprig reads any
// path given to --attach), so it is refused before the harness sees it.
func TestAgentPromptTakesOnlyMediaHandles(t *testing.T) {
	toolchain.RequireOrSkip(t)
	s := newAgentServer(t)
	proc := &attachingProc{fakeProc: newFakeProc()}
	adapters.Register(&attachingAdapter{name: "fake-attaching", proc: proc})
	id := createHeadlessPane(t, s, "fake-attaching", "attach pane")
	t.Cleanup(func() { proc.closeIn() })

	good := "media://sha256:" + strings.Repeat("ab", 32)
	for _, bad := range []string{
		"/etc/passwd",
		"./scan.jpg",
		"media://sha256:" + strings.Repeat("AB", 32),
		"media://sha256:" + strings.Repeat("a", 63),
		"media://sha256:../../x",
		" " + good,
		"",
	} {
		resps := roundTrip(t, s, `{"id":"1","cmd":"agent.prompt","pane":"`+id+
			`","text":"describe","attachments":["`+good+`",`+jsonString(bad)+`]}`)
		if len(resps) != 1 || resps[0].OK || resps[0].Error == nil || resps[0].Error.Code != proto.ErrBadRequest {
			t.Fatalf("attachment %q: want a bad_request refusal, got %+v", bad, resps)
		}
	}
	if got := proc.seen(); len(got) != 0 {
		t.Fatalf("a refused prompt reached the harness: %v", got)
	}

	resps := roundTrip(t, s, `{"id":"2","cmd":"agent.prompt","pane":"`+id+
		`","text":"describe","attachments":["`+good+`"]}`)
	if len(resps) != 1 || !resps[0].OK {
		t.Fatalf("a media handle was refused: %+v", resps)
	}
	if got := proc.seen(); len(got) != 1 || len(got[0]) != 1 || got[0][0] != good {
		t.Fatalf("harness got %v, want [[%s]]", got, good)
	}
}

func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
