package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/room"
)

func TestRoomCLIEndToEnd(t *testing.T) {
	home := t.TempDir()
	rootA := filepath.Join(home, "roomsA")
	rootB := filepath.Join(home, "roomsB")

	// Top-level --help displays willow visibly and does not list hidden room alias.
	code, rootOut, errOut := run(t, home, "", "--help")
	if code != 0 || !strings.Contains(rootOut, "  willow ") {
		t.Fatalf("--help missing visible willow command: exit=%d err=%q\n%s", code, errOut, rootOut)
	}
	if strings.Contains(rootOut, "\n  room ") {
		t.Fatalf("--help should keep room hidden as alias:\n%s", rootOut)
	}

	// Help flags write nothing and exit 0 for both willow and hidden room alias across all 11 subcommands.
	for _, top := range []string{"willow", "room"} {
		for _, sub := range [][]string{
			{"--help"},
			{"-h"},
			{"init", "--help"},
			{"post", "-h"},
			{"sync", "--help"},
			{"serve", "-h"},
			{"view", "--help"},
			{"show", "-h"},
			{"status", "-h"},
			{"log", "--help"},
			{"invite", "--help"},
			{"join", "-h"},
			{"mcp", "--help"},
			{"mcp", "-h"},
		} {
			args := append([]string{top}, sub...)
			code, out, errOut := run(t, home, "", args...)
			if code != 0 || !strings.Contains(out, "Usage: daisugi willow") {
				t.Fatalf("%v: exit=%d out=%q err=%q", args, code, out, errOut)
			}
		}
	}

	// Init room A with no local Pando store -> stderr notice, stdout JSON stays clean.
	code, out, errOut := run(t, home, "", "willow", "init", "sprint-1", "--root", rootA, "--json")
	if code != 0 {
		t.Fatalf("willow init A failed: exit=%d err=%q", code, errOut)
	}
	if !strings.Contains(errOut, room.PandoMissingNotice) {
		t.Fatalf("expected Pando missing notice on stderr, got %q", errOut)
	}
	var initInfo map[string]any
	if err := json.Unmarshal([]byte(out), &initInfo); err != nil {
		t.Fatalf("parse willow init json: %v\n%s", err, out)
	}
	if initInfo["room_id"] != "sprint-1" || initInfo["pando_detected"] != false || initInfo["pando_stores"] != float64(0) {
		t.Fatalf("unexpected init info: %v", initInfo)
	}

	// Hidden alias `room init` also works.
	code, _, errOut = run(t, home, "", "room", "init", "sprint-1", "--root", rootB)
	if code != 0 {
		t.Fatalf("room init B failed: exit=%d err=%q", code, errOut)
	}

	// Missing summary on bot_reply and system fails closed with exit 2 and structured JSON error on stderr.
	for _, strictKind := range []string{"bot_reply", "system"} {
		code, out, errOut = run(t, home, "", "willow", "post", "sprint-1",
			"--author", "bot-1", "--kind", strictKind, "--root", rootA, "--json", "no summary here")
		if code != 2 || out != "" {
			t.Fatalf("kind=%s: expected exit 2 and empty stdout on missing summary, got code=%d out=%q err=%q", strictKind, code, out, errOut)
		}
		var errDoc map[string]any
		if err := json.Unmarshal([]byte(errOut), &errDoc); err != nil {
			t.Fatalf("kind=%s: expected structured error JSON on stderr: %v\n%s", strictKind, err, errOut)
		}
		if errDoc["ok"] != false || errDoc["code"] != "missing_summary" || errDoc["hint"] != room.SummaryHint {
			t.Fatalf("kind=%s: unexpected missing_summary error doc: %v", strictKind, errDoc)
		}
	}

	// Explicit invalid --summary on human STILL fails closed with exit 2.
	for _, tc := range []struct {
		sum  string
		code string
	}{
		{"", "missing_summary"},
		{"   ", "missing_summary"},
		{"line1\nline2", "invalid_summary"},
		{strings.Repeat("x", 241), "summary_too_long"},
	} {
		code, out, errOut = run(t, home, "", "willow", "post", "sprint-1",
			"--author", "alice", "--summary", tc.sum, "--root", rootA, "--json", "Valid body text")
		if code != 2 || out != "" {
			t.Fatalf("bad summary %q: expected exit 2 and empty stdout, got code=%d out=%q err=%q", tc.sum, code, out, errOut)
		}
		var badDoc map[string]any
		if err := json.Unmarshal([]byte(errOut), &badDoc); err != nil || badDoc["code"] != tc.code {
			t.Fatalf("bad summary %q: expected code=%s, got err=%v doc=%v", tc.sum, tc.code, err, badDoc)
		}
	}

	// Human post without --summary auto-derives a clean single-line summary with no extra payload keys.
	code, out, errOut = run(t, home, "", "willow", "post", "sprint-1",
		"--author", "alice", "--root", rootA, "--json", "## Auto summary headline\n\nSecond paragraph details.")
	if code != 0 {
		t.Fatalf("willow post human auto-summary failed: exit=%d err=%q", code, errOut)
	}
	var autoEv map[string]any
	if err := json.Unmarshal([]byte(out), &autoEv); err != nil {
		t.Fatalf("parse human auto-summary json: %v\n%s", err, out)
	}
	autoPayload := autoEv["payload"].(map[string]any)
	if autoEv["kind"] != "human" || autoPayload["summary"] != "Auto summary headline" || len(autoPayload) != 2 {
		t.Fatalf("unexpected human auto-summary event: %v", autoEv)
	}

	// Post event to A using --summary.
	code, out, errOut = run(t, home, "", "willow", "post", "sprint-1",
		"--author", "alice", "--summary", "Greeting with unicode", "--root", rootA, "--json", "hello <world> & 日本語")
	if code != 0 {
		t.Fatalf("willow post A failed: exit=%d err=%q", code, errOut)
	}
	var evA map[string]any
	if err := json.Unmarshal([]byte(out), &evA); err != nil {
		t.Fatalf("parse willow post json: %v\n%s", err, out)
	}
	evAID := evA["event_id"].(string)

	// Post reply to A using inline <summary> tag and a 100 KiB blob.
	blobBody := strings.Repeat("BUILD LOG LINE 0123456789abcdef\n", 3200)
	code, out, errOut = run(t, home, "", "willow", "post", "sprint-1",
		"--author", "bot-1", "--kind", "bot_reply", "--model", "claude",
		"--reply-to", evAID, "--root", rootA, "--json",
		blobBody+"\n<summary>100 KiB build log attached</summary>")
	if code != 0 {
		t.Fatalf("willow post blob reply failed: exit=%d err=%q", code, errOut)
	}
	var evBlob map[string]any
	if err := json.Unmarshal([]byte(out), &evBlob); err != nil {
		t.Fatalf("parse blob post json: %v\n%s", err, out)
	}
	evBlobID := evBlob["event_id"].(string)

	// View compacts the 100 KiB blob while keeping summary intact and staying <= 32 KiB.
	code, viewMD, errOut := run(t, home, "", "willow", "view", "sprint-1", "--format", "md", "--root", rootA)
	if code != 0 || len(viewMD) > room.DefaultMaxViewBytes ||
		!strings.Contains(viewMD, "100 KiB build log attached") ||
		!strings.Contains(viewMD, "daisugi willow show sprint-1 "+evBlobID) {
		t.Fatalf("willow view md blob compaction failed: exit=%d len=%d err=%q\n%s", code, len(viewMD), errOut, viewMD)
	}
	code, viewJSON, errOut := run(t, home, "", "willow", "view", "sprint-1", "--json", "--root", rootA)
	if code != 0 || len(viewJSON) > room.DefaultMaxViewBytes || !strings.Contains(viewJSON, `"compacted":true`) {
		t.Fatalf("willow view json blob compaction failed: exit=%d len=%d err=%q\n%s", code, len(viewJSON), errOut, viewJSON)
	}

	// `willow show` retrieves the complete verbatim blob by 6-char hex prefix (text and --json).
	code, showText, errOut := run(t, home, "", "willow", "show", "sprint-1", evBlobID[:6], "--root", rootA)
	if code != 0 || strings.TrimRight(showText, "\n") != strings.TrimRight(blobBody, "\n") {
		t.Fatalf("willow show prefix text failed: exit=%d len=%d err=%q", code, len(showText), errOut)
	}
	code, showJSON, errOut := run(t, home, "", "willow", "show", "sprint-1", evBlobID, "--root", rootA, "--json")
	if code != 0 || !strings.Contains(showJSON, evBlobID) {
		t.Fatalf("willow show --json failed: exit=%d err=%q", code, errOut)
	}

	// Sync B with A via --dir (default --save stores remote in B's room.json).
	code, out, errOut = run(t, home, "", "willow", "sync", "sprint-1",
		"--dir", filepath.Join(rootA, "sprint-1"), "--root", rootB, "--json")
	if code != 0 {
		t.Fatalf("willow sync --dir failed: exit=%d err=%q", code, errOut)
	}
	var syncRes map[string]any
	if err := json.Unmarshal([]byte(out), &syncRes); err != nil {
		t.Fatalf("parse sync json: %v\n%s", err, out)
	}
	if syncRes["pulled_events"] != float64(3) {
		t.Fatalf("expected 3 pulled_events, got %v", syncRes)
	}

	// Post on B using trailing `Summary:` line, then flagless sync using saved remote!
	code, _, errOut = run(t, home, "", "willow", "post", "sprint-1",
		"--author", "bob", "--root", rootB, "Looks good!\nSummary: Bob approved build log")
	if code != 0 {
		t.Fatalf("willow post trailing Summary: failed: exit=%d err=%q", code, errOut)
	}
	code, out, errOut = run(t, home, "", "willow", "sync", "sprint-1", "--root", rootB, "--json")
	if code != 0 {
		t.Fatalf("flagless willow sync failed: exit=%d err=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &syncRes); err != nil || syncRes["pushed_events"] != float64(1) {
		t.Fatalf("expected 1 pushed_events from flagless sync, got %s", out)
	}

	// Invite from B (using saved remote), then join on peer C in 1 line!
	code, invOut, errOut := run(t, home, "", "willow", "invite", "sprint-1", "--root", rootB, "--json")
	if code != 0 {
		t.Fatalf("willow invite failed: exit=%d err=%q", code, errOut)
	}
	var invDoc map[string]any
	if err := json.Unmarshal([]byte(invOut), &invDoc); err != nil {
		t.Fatalf("parse invite json: %v\n%s", err, invOut)
	}
	inviteURI := invDoc["uri"].(string)
	if !strings.HasPrefix(inviteURI, "willow://dir/sprint-1?target=") {
		t.Fatalf("unexpected invite URI: %s", inviteURI)
	}

	rootC := filepath.Join(home, "roomsC")
	code, joinOut, errOut := run(t, home, "", "willow", "join", inviteURI, "--root", rootC, "--json")
	if code != 0 {
		t.Fatalf("willow join failed: exit=%d err=%q", code, errOut)
	}
	if !strings.Contains(errOut, room.PandoMissingNotice) {
		t.Fatalf("expected Pando missing notice on join stderr, got %q", errOut)
	}
	var joinDoc map[string]any
	if err := json.Unmarshal([]byte(joinOut), &joinDoc); err != nil {
		t.Fatalf("parse join json: %v\n%s", err, joinOut)
	}
	if joinDoc["room_id"] != "sprint-1" || joinDoc["latest_summary"] != "Bob approved build log" || joinDoc["pando_detected"] != false {
		t.Fatalf("unexpected join json: %v", joinDoc)
	}

	// Create a local Pando store under <home>/.opendaisugi/pando/work -> notice disappears and pando_detected=true!
	pandoStore := filepath.Join(home, ".opendaisugi", "pando", "work")
	if err := os.MkdirAll(pandoStore, 0o700); err != nil {
		t.Fatal(err)
	}
	code, outA, errA := run(t, home, "", "willow", "status", "sprint-1", "--root", rootA, "--json")
	if code != 0 {
		t.Fatalf("status A exit=%d err=%q", code, errA)
	}
	if strings.Contains(errA, room.PandoMissingNotice) {
		t.Fatalf("unexpected Pando notice when store exists: %q", errA)
	}
	code, outC, _ := run(t, home, "", "willow", "status", "sprint-1", "--root", rootC, "--json")
	if code != 0 {
		t.Fatalf("status C exit=%d", code)
	}
	var stA, stC map[string]any
	_ = json.Unmarshal([]byte(outA), &stA)
	_ = json.Unmarshal([]byte(outC), &stC)
	if stA["digest"] != stC["digest"] {
		t.Fatalf("status digest mismatch: A=%v C=%v", stA["digest"], stC["digest"])
	}
	if stA["pando_detected"] != true || stA["pando_stores"] != float64(1) {
		t.Fatalf("expected pando_detected=true pando_stores=1, got %v", stA)
	}

	// Invite accepts both --auth-token and --token aliases on --http.
	for _, tokFlag := range []string{"--auth-token", "--token"} {
		code, hInvOut, hErr := run(t, home, "", "willow", "invite", "sprint-1",
			"--http", "http://127.0.0.1:8097", tokFlag, "tok-xyz", "--json")
		if code != 0 || !strings.Contains(hInvOut, "token=tok-xyz") {
			t.Fatalf("willow invite %s failed: exit=%d out=%q err=%q", tokFlag, code, hInvOut, hErr)
		}
	}

	// Log with --limit 1 and --json.
	code, logOut, errOut := run(t, home, "", "willow", "log", "sprint-1", "--limit", "1", "--root", rootC, "--json")
	if code != 0 {
		t.Fatalf("willow log failed: exit=%d err=%q", code, errOut)
	}
	var logList []map[string]any
	if err := json.Unmarshal([]byte(logOut), &logList); err != nil || len(logList) != 1 {
		t.Fatalf("expected 1 event from --limit 1, got err=%v out=%s", err, logOut)
	}

	// Reject sync with no saved remote (rootA has no saved remote) or 2 transports.
	if code, _, _ := run(t, home, "", "willow", "sync", "sprint-1", "--root", rootA); code != 2 {
		t.Fatalf("expected exit 2 for missing saved remote, got %d", code)
	}
	if code, _, _ := run(t, home, "", "willow", "sync", "sprint-1", "--dir", "/tmp/a", "--git", "/tmp/b", "--root", rootA); code != 2 {
		t.Fatalf("expected exit 2 for two transports, got %d", code)
	}

	// Reject path traversal room name.
	if code, _, _ := run(t, home, "", "willow", "init", "../escape", "--root", rootA); code != 2 {
		t.Fatalf("expected exit 2 for traversal room name, got %d", code)
	}

	// Verify real PATH env works cleanly via Main for hidden room alias status.
	var stdout, stderr bytes.Buffer
	rc := Main(&Env{
		Args:    []string{"room", "status", "sprint-1", "--root", rootC},
		Stdin:   strings.NewReader(""),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Environ: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")},
	})
	if rc != 0 || !strings.Contains(stdout.String(), "room: sprint-1") || !strings.Contains(stdout.String(), "remote: dir ") {
		t.Fatalf("room status text failed: rc=%d out=%q err=%q", rc, stdout.String(), stderr.String())
	}
}

func TestRoomCLIMCPStdioE2E(t *testing.T) {
	home := t.TempDir()
	rootDir := filepath.Join(home, "rooms")
	sharedDir := filepath.Join(home, "shared")

	// Invalid --room fails closed with exit 2 before entering stdio loop.
	if code, _, _ := run(t, home, "", "willow", "mcp", "--room", "../evil", "--root", rootDir); code != 2 {
		t.Fatalf("expected exit 2 for invalid --room, got %d", code)
	}
	if code, _, _ := run(t, home, "", "willow", "mcp", "--room", "", "--root", rootDir); code != 2 {
		t.Fatalf("expected exit 2 for empty --room, got %d", code)
	}

	if code, _, errOut := run(t, home, "", "willow", "init", "live-mcp", "--root", rootDir); code != 0 {
		t.Fatalf("willow init live-mcp failed: code=%d err=%q", code, errOut)
	}

	messages := []map[string]any{
		{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params":  map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{}},
		},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "ping"},
		{"jsonrpc": "2.0", "id": 3, "method": "tools/list"},
		{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "willow_post",
				"arguments": map[string]any{
					"author": "alice",
					"kind":   "human",
					"text":   "Hello from live Go MCP stdio session!",
				},
			},
		},
		{
			"jsonrpc": "2.0",
			"id":      5,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "willow_view",
				"arguments": map[string]any{"format": "markdown"},
			},
		},
		{
			"jsonrpc": "2.0",
			"id":      6,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "willow_sync",
				"arguments": map[string]any{"remote_kind": "dir", "target": sharedDir},
			},
		},
	}

	var stdinBuf strings.Builder
	for _, m := range messages {
		raw, err := room.CanonicalJSON(m)
		if err != nil {
			t.Fatal(err)
		}
		stdinBuf.WriteString(raw)
		stdinBuf.WriteByte('\n')
	}

	var stdout, stderr bytes.Buffer
	rc := Main(&Env{
		Args:    []string{"willow", "mcp", "--room", "live-mcp", "--root", rootDir},
		Stdin:   strings.NewReader(stdinBuf.String()),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Environ: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")},
	})
	if rc != 0 || stderr.Len() != 0 {
		t.Fatalf("willow mcp failed: rc=%d stderr=%q", rc, stderr.String())
	}

	outLines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(outLines) != 6 {
		t.Fatalf("expected 6 JSON-RPC responses on stdout, got %d:\n%s", len(outLines), stdout.String())
	}
	var responses []map[string]any
	for i, line := range outLines {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("stdout line %d invalid JSON: %v\n%s", i, err, line)
		}
		if r["id"] != float64(i+1) {
			t.Fatalf("response %d id=%v want %d", i, r["id"], i+1)
		}
		responses = append(responses, r)
	}

	tools := responses[2]["result"].(map[string]any)["tools"].([]any)
	wantTools := []string{"willow_view", "willow_post", "willow_show", "willow_sync"}
	if len(tools) != len(wantTools) {
		t.Fatalf("tools count=%d want %d", len(tools), len(wantTools))
	}
	for i, want := range wantTools {
		if tools[i].(map[string]any)["name"] != want {
			t.Fatalf("tool[%d]=%v want %s", i, tools[i].(map[string]any)["name"], want)
		}
	}

	postText := responses[3]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var postDoc map[string]any
	if err := json.Unmarshal([]byte(postText), &postDoc); err != nil {
		t.Fatal(err)
	}
	if postDoc["ok"] != true || postDoc["summary"] != "Hello from live Go MCP stdio session!" {
		t.Fatalf("unexpected postDoc: %v", postDoc)
	}
	eventID := postDoc["event_id"].(string)

	viewMD := responses[4]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(viewMD, "# Willow Room: live-mcp") || !strings.Contains(viewMD, "Hello from live Go MCP stdio session!") {
		t.Fatalf("unexpected viewMD:\n%s", viewMD)
	}

	syncText := responses[5]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var syncDoc map[string]any
	if err := json.Unmarshal([]byte(syncText), &syncDoc); err != nil {
		t.Fatal(err)
	}
	if syncDoc["pushed_events"] != float64(1) || syncDoc["digest"] != postDoc["digest"] {
		t.Fatalf("unexpected syncDoc: %v", syncDoc)
	}

	// Follow-up willow_show by 6-char prefix via hidden `room mcp` alias.
	showReq, _ := room.CanonicalJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "willow_show",
			"arguments": map[string]any{"room": "live-mcp", "event_id": eventID[:6]},
		},
	})
	var showOut, showErr bytes.Buffer
	rc = Main(&Env{
		Args:    []string{"room", "mcp", "--root", rootDir},
		Stdin:   strings.NewReader(showReq + "\n"),
		Stdout:  &showOut,
		Stderr:  &showErr,
		Environ: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")},
	})
	if rc != 0 || showErr.Len() != 0 {
		t.Fatalf("room mcp show failed: rc=%d stderr=%q", rc, showErr.String())
	}
	var showResp map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(showOut.String())), &showResp); err != nil {
		t.Fatalf("unmarshal room mcp show: %v\n%s", err, showOut.String())
	}
	gotShow := showResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if gotShow != "Hello from live Go MCP stdio session!" {
		t.Fatalf("willow_show mismatch: got %q", gotShow)
	}
}

func TestWillowKeepsASavedSecretOutOfItsOutput(t *testing.T) {
	for _, c := range []struct{ transport, target, branch, token, note, name string }{
		{"http", "http://127.0.0.1:8097", "", "CANARY", room.InviteTokenNote, "token"},
		{"git", "https://u:CANARY@h.example/r.git", "main", "", room.InviteLoginNote, "login"},
	} {
		home := t.TempDir()
		root := filepath.Join(home, "rooms")
		if code, _, errOut := run(t, home, "", "willow", "init", "r", "--root", root); code != 0 {
			t.Fatalf("init: exit=%d err=%q", code, errOut)
		}
		if _, err := room.SaveRoomRemote(filepath.Join(root, "r"), c.transport, c.target, c.branch, c.token); err != nil {
			t.Fatal(err)
		}
		for _, format := range [][]string{nil, {"--json"}} {
			args := func(verb string, more ...string) []string {
				return append(append([]string{"willow", verb, "r", "--root", root}, more...), format...)
			}
			code, out, errOut := run(t, home, "", args("invite")...)
			if code != 0 || strings.Contains(out+errOut, "CANARY") || strings.TrimSpace(errOut) != c.note {
				t.Errorf("%s invite %v: exit=%d out=%q err=%q", c.transport, format, code, out, errOut)
			}
			if format != nil && !strings.Contains(out, `"left_out":["`+c.name+`"]`) {
				t.Errorf("%s invite json does not say what is left out: %s", c.transport, out)
			}
			// The flag shows the room's token, and never a login.
			code, out, errOut = run(t, home, "", args("invite", "--show-token")...)
			if c.token != "" {
				if code != 0 || !strings.Contains(out, "token=CANARY") || strings.Contains(out, "left_out") || errOut != "" {
					t.Errorf("invite --show-token %v: exit=%d out=%q err=%q", format, code, out, errOut)
				}
			} else if code != 0 || strings.Contains(out+errOut, "CANARY") || !strings.Contains(errOut, c.note) {
				t.Errorf("invite --show-token %v shows a login: exit=%d out=%q err=%q", format, code, out, errOut)
			}
			code, out, errOut = run(t, home, "", args("status")...)
			if code != 0 || strings.Contains(out+errOut, "CANARY") {
				t.Errorf("%s status %v: exit=%d out=%q err=%q", c.transport, format, code, out, errOut)
			}
		}
	}
}

// Each sync fails without a network: a closed port, or a refused address.
func TestAWillowSyncErrorNeverQuotesTheLogin(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "rooms")
	if code, _, errOut := run(t, home, "", "willow", "init", "r", "--root", root); code != 0 {
		t.Fatalf("init: exit=%d err=%q", code, errOut)
	}
	for _, c := range [][2]string{
		{"http", "http://u:CANARY@127.0.0.1:1"},
		{"git", "http://u:CANARY@127.0.0.1:1/r.git"},
		{"git", "ext::https://u:CANARY@h/r.git"},
		{"git", "-https://u:CANARY@h/r.git"},
		{"http", "ftp://u:CANARY@h/r"},
	} {
		for _, format := range [][]string{nil, {"--json"}} {
			args := append([]string{"willow", "sync", "r", "--root", root, "--" + c[0] + "=" + c[1]}, format...)
			code, out, errOut := run(t, home, "", args...)
			if code == 0 || out+errOut == "" || strings.Contains(out+errOut, "CANARY") {
				t.Errorf("sync %s %v: exit=%d out=%q err=%q", c[1], format, code, out, errOut)
			}
		}
		call, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
			"name": "willow_sync", "arguments": map[string]any{"room": "r", "remote_kind": c[0], "target": c[1]},
		}})
		if err != nil {
			t.Fatal(err)
		}
		_, out, errOut := run(t, home, string(call)+"\n", "willow", "mcp", "--root", root)
		if !strings.Contains(out, `"isError":true`) || strings.Contains(out+errOut, "CANARY") {
			t.Errorf("mcp sync %s: out=%q err=%q", c[1], out, errOut)
		}
	}
}

// An address saved before the check existed is refused, and not quoted.
func TestWillowRefusesABadSavedAddressWithoutQuotingIt(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "rooms")
	if code, _, errOut := run(t, home, "", "willow", "init", "r", "--root", root); code != 0 {
		t.Fatalf("init: exit=%d err=%q", code, errOut)
	}
	for _, c := range [][2]string{
		{"git", "https://u:CAN/ARY@host/r.git"},
		{"http", "http://host:1/?token=CANARY"},
		{"ssh", "u:CANARY@host:/srv"},
	} {
		meta, err := json.Marshal(map[string]any{"version": 1, "room_id": "r", "created_ms": 1,
			"remote": map[string]any{"transport": c[0], "target": c[1]}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "r", "room.json"), meta, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, verb := range []string{"invite", "sync"} {
			for _, format := range [][]string{nil, {"--json"}} {
				args := append([]string{"willow", verb, "r", "--root", root}, format...)
				code, out, errOut := run(t, home, "", args...)
				if code == 0 || !strings.Contains(errOut, "refusing the remote's address") || strings.Contains(out+errOut, "ARY") {
					t.Errorf("%s %s %v: exit=%d out=%q err=%q", verb, c[1], format, code, out, errOut)
				}
			}
		}
		for _, format := range [][]string{nil, {"--json"}} {
			args := append([]string{"willow", "status", "r", "--root", root}, format...)
			code, out, errOut := run(t, home, "", args...)
			if code != 0 || !strings.Contains(out, "refusing the remote's address") || strings.Contains(out+errOut, "ARY") {
				t.Errorf("status %s %v: exit=%d out=%q err=%q", c[1], format, code, out, errOut)
			}
		}
	}

	// The room still works, and a good address takes the bad one's place.
	if code, _, errOut := run(t, home, "", "willow", "post", "r", "--root", root, "--author", "alice", "hello"); code != 0 {
		t.Fatalf("post: exit=%d err=%q", code, errOut)
	}
	for _, verb := range []string{"log", "view"} {
		if code, _, errOut := run(t, home, "", "willow", verb, "r", "--root", root); code != 0 {
			t.Errorf("%s: exit=%d err=%q", verb, code, errOut)
		}
	}
	other := filepath.Join(home, "other")
	if code, _, errOut := run(t, home, "", "willow", "init", "r", "--root", other); code != 0 {
		t.Fatalf("init other: exit=%d err=%q", code, errOut)
	}
	if code, _, errOut := run(t, home, "", "willow", "sync", "r", "--root", root, "--dir", filepath.Join(other, "r")); code != 0 {
		t.Fatalf("sync: exit=%d err=%q", code, errOut)
	}
	if code, out, _ := run(t, home, "", "willow", "status", "r", "--root", root, "--json"); code != 0 || strings.Contains(out, "remote_error") {
		t.Errorf("status after the correction: exit=%d out=%q", code, out)
	}
}
