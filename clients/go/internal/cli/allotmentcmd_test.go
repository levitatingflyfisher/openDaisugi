package cli

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"daisugi-verify/allotment"
)

// allotArbiter is a fake coppice socket for the CLI tests. It answers
// each verb from a function and logs the requests.
type allotArbiter struct {
	path string
	mu   sync.Mutex
	got  []map[string]any
	// answerClaim, when set, answers a claim from the request itself.
	answerClaim func(req map[string]any) any
	// refuse, when it names a verb, answers that verb with this error.
	refuse map[string]string
}

func newAllotArbiter(t *testing.T, answer func(cmd string, n int) any) *allotArbiter {
	t.Helper()
	dir, err := os.MkdirTemp("", "al")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	a := &allotArbiter{path: filepath.Join(dir, "s.sock")}
	ln, err := net.Listen("unix", a.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go a.serve(c, answer)
		}
	}()
	return a
}

func (a *allotArbiter) serve(c net.Conn, answer func(string, int) any) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var m map[string]any
		json.Unmarshal(line, &m)
		cmd, _ := m["cmd"].(string)
		a.mu.Lock()
		n := 0
		for _, g := range a.got {
			if g["cmd"] == cmd {
				n++
			}
		}
		a.got = append(a.got, m)
		byReq := a.answerClaim
		why := a.refuse[cmd]
		a.mu.Unlock()
		if why != "" {
			b, _ := json.Marshal(map[string]any{"id": m["id"], "ok": false,
				"error": map[string]string{"code": "unauthorized", "message": why}})
			c.Write(append(b, '\n'))
			continue
		}
		res := answer(cmd, n)
		if cmd == "allotment.claim" && byReq != nil {
			res = byReq(m)
		}
		b, _ := json.Marshal(map[string]any{"id": m["id"], "ok": true, "result": res})
		c.Write(append(b, '\n'))
	}
}

func (a *allotArbiter) count(cmd string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, g := range a.got {
		if g["cmd"] == cmd {
			n++
		}
	}
	return n
}

func (a *allotArbiter) last(cmd string) map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := len(a.got) - 1; i >= 0; i-- {
		if a.got[i]["cmd"] == cmd {
			return a.got[i]
		}
	}
	return nil
}

// allotRun runs daisugi with a scratch home, a config section, and the
// socket given. "" means a socket path where nothing is.
func allotRun(t *testing.T, section, sock string, extra []string, args ...string) (int, string, string) {
	t.Helper()
	home := t.TempDir()
	if section != "" {
		dir := filepath.Join(home, ".opendaisugi")
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("allotment:\n"+section), 0o600)
	}
	if sock == "" {
		sock = filepath.Join(home, "none.sock")
	}
	var out, errb strings.Builder
	code := Main(&Env{Args: append([]string{"allotment"}, args...), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		Environ: append([]string{"HOME=" + home, "PATH=/usr/bin:/bin", "COPPICE_SOCK=" + sock}, extra...)})
	return code, out.String(), errb.String()
}

var allotLease = allotment.LeaseReply{
	Lease:      allotment.Lease{Token: 42, Owner: "local", Band: allotment.Lead, State: allotment.Held, Model: "gemma", GPU: "0"},
	RemainingS: 60, RenewInS: 20,
}

func TestAllotmentWithNoVerbPrintsUsageAndExits2(t *testing.T) {
	for _, args := range [][]string{{}, {"frob"}} {
		code, _, errb := allotRun(t, "", "", nil, args...)
		if code != 2 || !strings.Contains(errb, "usage: daisugi allotment") {
			t.Errorf("%v: exit %d, %q", args, code, errb)
		}
	}
}

func TestConfigJSONHasThePolicyAndTheCard(t *testing.T) {
	bin := t.TempDir()
	smi := filepath.Join(bin, "nvidia-smi")
	os.WriteFile(smi, []byte("#!/bin/sh\necho '10240, RTX 3080'\n"), 0o700)
	code, out, errb := allotRun(t, "  mode: on\n  max_hold_s: 100\n  models: [gemma]\n", "", []string{"PATH=" + bin + ":/usr/bin:/bin"}, "config", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	reply := allotment.ConfigReply{Policy: allotment.DefaultPolicy()}
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reply); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if reply.Mode != "on" || reply.Policy.MaxHold != 100*time.Second || len(reply.Cards) != 1 {
		t.Fatalf("reply = %+v", reply)
	}
	c := reply.Cards[0]
	if c.GPU != "0" || c.Backend != "ollama" || c.Endpoint != allotment.DefaultEndpoint || c.VRAMTotalMB != 10240 || c.Host == "" || len(c.Models) != 1 {
		t.Fatalf("card = %+v", c)
	}
}

func TestConfigWithNoGPUHasNoCard(t *testing.T) {
	code, out, errb := allotRun(t, "", "", []string{"PATH=/nonexistent"}, "config", "--json")
	if code != 0 || !strings.Contains(out, `"cards":[]`) {
		t.Fatalf("exit %d, %q, %q", code, out, errb)
	}
}

func TestConfigNamesABadKeyAndExits2(t *testing.T) {
	code, _, errb := allotRun(t, "  max_call_s: 30\n", "", nil, "config", "--json")
	if code != 2 || !strings.Contains(errb, "max_call_s") {
		t.Fatalf("exit %d, %q", code, errb)
	}
}

func TestStatusWithNoArbiterSaysSoAndExits0(t *testing.T) {
	code, out, _ := allotRun(t, "", "", nil, "status")
	if code != 0 || !strings.Contains(out, "No allotment arbiter on this machine.") {
		t.Fatalf("exit %d, %q", code, out)
	}
	if code, _, errb := allotRun(t, "  mode: on\n", "", nil, "status"); code != 1 || !strings.Contains(errb, "did not answer") {
		t.Fatalf("mode on with no socket: exit %d, %q", code, errb)
	}
}

func TestStatusTextShowsWhoHoldsAndWhoWaits(t *testing.T) {
	next := 1140
	a := newAllotArbiter(t, func(string, int) any {
		return allotment.StatusReply{Status: allotment.Status{Epoch: 3, Cards: []allotment.CardStatus{{
			Host: "box", GPU: "0", VRAMTotalMB: 10240, Loaded: []allotment.Loaded{{Model: "granite"}}, ResidentSource: "observed",
			Leases:       []allotment.LeaseStatus{{Lease: allotment.Lease{Owner: "pane:w1:p12", Holder: "bench", Band: allotment.Lead, State: allotment.Held, EstimateS: 2400}, HeldS: 1260}},
			Queue:        []allotment.QueueStatus{{Entry: allotment.Entry{Owner: "local:pando", Holder: "follower", Band: allotment.Scavenger}, Position: 1, WaitS: 180, Bucket: 5}},
			NextReleaseS: &next, NextReleaseWhy: "declared",
		}}}, Notes: []string{"a note"}}
	})
	code, out, errb := allotRun(t, "", a.path, nil, "status")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	for _, want := range []string{"box gpu0  10.0 GB  loaded granite (observed)", "HELD  lead  pane:w1:p12  bench  21 m of 40 m declared",
		"QUEUE 1  scavenger  local:pando  follower  waiting 3 m", "NEXT RELEASE  about 19 m (declared)", "a note"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

func TestClaimPrintsTheTokenAndSendsTheFlags(t *testing.T) {
	a := newAllotArbiter(t, func(string, int) any { return allotment.ClaimReply{Granted: true, Lease: &allotLease} })
	code, out, errb := allotRun(t, "", a.path, nil, "claim", "--band", "interactive", "--holder", "h", "--model", "gemma", "--vram-mb", "6870", "--estimate", "300", "--hold", "--gpu", "0", "--due-in", "60")
	if code != 0 || strings.TrimSpace(out) != "token 42" {
		t.Fatalf("exit %d, %q, %q", code, out, errb)
	}
	got := a.last("allotment.claim")
	for k, v := range map[string]any{"band": "interactive", "holder": "h", "model": "gemma", "vram_mb": 6870.0, "estimate_s": 300.0, "yield": "hold", "gpu": "0", "due_in_s": 60.0, "operator": true} {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func TestAClaimFromAPaneIsNotAnOperatorClaim(t *testing.T) {
	a := newAllotArbiter(t, func(string, int) any { return allotment.ClaimReply{Granted: true, Lease: &allotLease} })
	allotRun(t, "", a.path, []string{"COPPICE_PANE=w1:p3"}, "claim", "--band", "interactive")
	if got := a.last("allotment.claim"); got["operator"] != nil {
		t.Fatalf("claim = %v", got)
	}
}

func TestAQueuedClaimPrintsItsPlace(t *testing.T) {
	a := newAllotArbiter(t, func(string, int) any {
		return allotment.ClaimReply{Queued: &allotment.QueueStatus{Entry: allotment.Entry{Band: allotment.Lead}, Position: 2}, RetryInS: 20}
	})
	if code, out, _ := allotRun(t, "", a.path, nil, "claim"); code != 0 || !strings.Contains(out, "queued at 2") {
		t.Fatalf("exit %d, %q", code, out)
	}
}

func TestRenewAndReleaseTakeAToken(t *testing.T) {
	a := newAllotArbiter(t, func(cmd string, _ int) any {
		if cmd == "allotment.renew" {
			return allotment.RenewReply{Refused: &allotment.Refusal{Code: "lease_lost", Message: "lease 42 is gone."}}
		}
		return allotment.ReleaseReply{}
	})
	if code, _, errb := allotRun(t, "", a.path, nil, "renew", "42"); code != 1 || !strings.Contains(errb, "lease 42 is gone.") {
		t.Fatalf("renew: exit %d, %q", code, errb)
	}
	if code, out, _ := allotRun(t, "", a.path, nil, "release", "42"); code != 0 || !strings.Contains(out, "released") {
		t.Fatalf("release: exit %d, %q", code, out)
	}
	if code, _, _ := allotRun(t, "", a.path, nil, "renew", "x"); code != 2 {
		t.Fatalf("a token that is text: exit %d", code)
	}
}

// grantThenHeld answers a claim with a grant and every renew with held.
func grantThenHeld(cmd string, _ int) any {
	switch cmd {
	case "allotment.claim":
		return allotment.ClaimReply{Granted: true, Lease: &allotLease}
	case "allotment.renew":
		return allotment.RenewReply{Lease: &allotLease}
	}
	return allotment.ReleaseReply{}
}

func TestRunPassesTheExitCodeThroughAndReleases(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	code, _, errb := allotRun(t, "", a.path, nil, "run", "--band", "lead", "--", "/bin/sh", "-c", "exit 7")
	if code != 7 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if a.count("allotment.claim") != 1 || a.count("allotment.release") != 1 {
		t.Fatalf("claims %d, releases %d", a.count("allotment.claim"), a.count("allotment.release"))
	}
}

func TestRunNeedsACommand(t *testing.T) {
	if code, _, errb := allotRun(t, "", "", nil, "run", "--band", "lead"); code != 2 || !strings.Contains(errb, "usage") {
		t.Fatalf("exit %d, %q", code, errb)
	}
}

func TestRunWaitsInTheQueueBeforeItStartsTheChild(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	var a *allotArbiter
	a = newAllotArbiter(t, func(cmd string, n int) any {
		if cmd == "allotment.claim" && n == 0 {
			if _, err := os.Stat(marker); err == nil {
				t.Error("the child started before the grant")
			}
			return allotment.ClaimReply{Queued: &allotment.QueueStatus{Entry: allotment.Entry{Band: allotment.Lead}, Position: 1}, RetryInS: 1}
		}
		return grantThenHeld(cmd, n)
	})
	code, _, errb := allotRun(t, "", a.path, nil, "run", "--", "/bin/sh", "-c", "touch "+marker)
	if code != 0 || a.count("allotment.claim") != 2 {
		t.Fatalf("exit %d, %d claims: %s", code, a.count("allotment.claim"), errb)
	}
}

func TestRunWithAScavengerBandAndNoLedgerDoesNotStartTheChild(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	code, _, errb := allotRun(t, "  mode: on\n", "", nil, "run", "--band", "scavenger", "--", "/bin/sh", "-c", "touch "+marker)
	if code == 0 || !strings.Contains(errb, "did not answer") {
		t.Fatalf("exit %d, %q", code, errb)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the child started with no ledger")
	}
	// With no arbiter at all it runs as it does today.
	if code, _, errb := allotRun(t, "", "", nil, "run", "--band", "scavenger", "--", "/bin/sh", "-c", "exit 0"); code != 0 {
		t.Fatalf("no arbiter: exit %d, %q", code, errb)
	}
}

func TestRunPrintsOneLineWhenRevokedAndTheChildGoesOn(t *testing.T) {
	a := newAllotArbiter(t, func(cmd string, n int) any {
		if cmd == "allotment.renew" {
			return allotment.RenewReply{Refused: &allotment.Refusal{Code: "lease_lost", Message: "gone"}}
		}
		lease := allotLease
		lease.RenewInS = 1
		return allotment.ClaimReply{Granted: true, Lease: &lease}
	})
	code, _, errb := allotRun(t, "", a.path, nil, "run", "--", "/bin/sh", "-c", "sleep 2.5; exit 3")
	if code != 3 || strings.Count(errb, "lost its lease") != 1 {
		t.Fatalf("exit %d, %q", code, errb)
	}
}

func TestRunReleasesOnSIGTERM(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	marker := filepath.Join(t.TempDir(), "up")
	done := make(chan int, 1)
	go func() {
		code, _, _ := allotRun(t, "", a.path, nil, "run", "--", "/bin/sh", "-c", "touch "+marker+"; exec sleep 30")
		done <- code
	}()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the child did not start")
		}
	}
	syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {
	case code := <-done:
		if code != 143 || a.count("allotment.release") != 1 {
			t.Fatalf("exit %d, %d releases", code, a.count("allotment.release"))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end on SIGTERM")
	}
}

func TestModeOffInstallsNoLeaser(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".opendaisugi")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("allotment:\n  mode: off\n"), 0o600)
	e := &Env{home: home, env: map[string]string{"HOME": home}}
	if e.llmClient().Leaser != nil {
		t.Fatal("mode off installed a leaser")
	}
	on := &Env{home: t.TempDir(), env: map[string]string{}}
	if on.llmClient().Leaser == nil {
		t.Fatal("the default mode installed no leaser")
	}
}

// The memory guard: --ram asks for memory on the ram card, and run puts
// the job in a scope of its own, capped at the grant.

func TestParseRAMReadsGigabytesAndMegabytes(t *testing.T) {
	for in, want := range map[string]int{"5G": 5120, "5000M": 5000, "800": 800} {
		if got, ok := parseRAM(in); !ok || got != want {
			t.Errorf("parseRAM(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "0", "-1G", "5GB", "lots", "5 G", "1.5G"} {
		if _, ok := parseRAM(bad); ok {
			t.Errorf("parseRAM(%q) was taken", bad)
		}
	}
}

func TestClaimWithRAMAsksTheRamCardForThatMuch(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	code, _, errb := allotRun(t, "", a.path, nil, "claim", "--ram", "5G")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	got := a.last("allotment.claim")
	if got["gpu"] != "ram" || got["vram_mb"] != float64(5120) {
		t.Fatalf("the claim was %v", got)
	}
	if code, _, errb := allotRun(t, "", a.path, nil, "claim", "--ram", "plenty"); code != 2 || !strings.Contains(errb, "--ram takes a size") {
		t.Fatalf("a bad size: exit %d, %q", code, errb)
	}
}

func TestRunWithRAMStartsTheJobInACappedScopeOfItsOwn(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	// A stand-in for systemd-run: it records its arguments and runs what
	// follows "--". A test must not make a real scope.
	fake := filepath.Join(dir, "systemd-run")
	script := "#!/bin/sh\necho \"$@\" > " + log + "\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newAllotArbiter(t, grantThenHeld)
	code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + dir + ":/usr/bin:/bin"},
		"run", "--ram", "5G", "--", "/bin/sh", "-c", "exit 7")
	if code != 7 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	b, _ := os.ReadFile(log)
	for _, want := range []string{"--user --scope", "MemoryMax=5120M", "MemorySwapMax=1G", "CPUWeight=20", "-- /bin/sh -c exit 7"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the scope command has no %q: %s", want, b)
		}
	}
	got := a.last("allotment.claim")
	holder, _ := got["holder"].(string)
	// Two jobs of one owner must be two claims, so the holder is the run's own.
	if got["gpu"] != "ram" || !strings.HasPrefix(holder, "sh-") || holder == "sh-" {
		t.Fatalf("the claim was %v", got)
	}
	if a.count("allotment.release") != 1 {
		t.Fatalf("%d releases", a.count("allotment.release"))
	}
}

// A sandboxed pane has no systemd user bus (ADR-0034), so run there asks
// the coppice server to put it in a scope capped at its lease: scope.join.
// The command it then starts is in that scope from its first instruction.
func TestRunInTheSandboxJoinsAScopeInsteadOfSystemdRun(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	fake := filepath.Join(dir, "systemd-run")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" > "+log+"\nexit 99\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newAllotArbiter(t, grantThenHeld)
	code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + dir + ":/usr/bin:/bin", "DAISUGI_FENCED=1"},
		"run", "--ram", "3G", "--", "/bin/sh", "-c", "exit 7")
	if code != 7 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("run used systemd-run in the sandbox")
	}
	join := a.last("scope.join")
	if join == nil || join["token"] != float64(allotLease.Token) {
		t.Fatalf("the join was %v; it must name the memory lease", join)
	}
	if a.count("allotment.release") != 1 {
		t.Fatalf("%d releases", a.count("allotment.release"))
	}
}

// A join the server refuses leaves the job in its pane's own memory limit:
// run says so in one line and goes on, as it does with no systemd-run.
func TestRunInTheSandboxSaysSoWhenTheJoinIsRefused(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	a.refuse = map[string]string{"scope.join": "scope.join: lease 42 is not yours"}
	code, _, errb := allotRun(t, "", a.path, []string{"DAISUGI_FENCED=1"},
		"run", "--ram", "1G", "--", "/bin/sh", "-c", "exit 0")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	for _, want := range []string{"lease 42 is not yours", "its pane's memory limit"} {
		if !strings.Contains(errb, want) {
			t.Fatalf("stderr has no %q: %q", want, errb)
		}
	}
}

// Outside the sandbox nothing changes: the scope is systemd-run's.
func TestRunOutsideTheSandboxNeverJoins(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	allotRun(t, "", a.path, []string{"PATH=" + t.TempDir()}, "run", "--ram", "1G", "--", "/bin/sh", "-c", "exit 0")
	if a.count("scope.join") != 0 {
		t.Fatal("run joined a scope outside the sandbox")
	}
}

func TestRunWithRAMAndNoSystemdRunSaysTheJobHasNoCap(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	empty := t.TempDir()
	code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + empty},
		"run", "--ram", "1G", "--", "/bin/sh", "-c", "exit 0")
	if code != 0 || !strings.Contains(errb, "no memory cap") {
		t.Fatalf("exit %d, %q", code, errb)
	}
}

func TestConfigListsTheRamCardWhenThePolicyGivesABudget(t *testing.T) {
	code, out, errb := allotRun(t, "  ram_budget_mb: 20000\n", "", nil, "config", "--json")
	if code != 0 || !strings.Contains(out, `"gpu":"ram"`) || !strings.Contains(out, `"vram_total_mb":20000`) || !strings.Contains(out, `"backend":"ram"`) {
		t.Fatalf("exit %d: %s %s", code, out, errb)
	}
	_, out, _ = allotRun(t, "", "", nil, "config", "--json")
	if strings.Contains(out, `"gpu":"ram"`) {
		t.Fatalf("a ram card with no budget: %s", out)
	}
}

func TestRAMAutoTakesTheGrantOfTheKindOfJob(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	// A test must not make a real scope, so PATH has no systemd-run. It
	// must not run a real build either: the jobs are stand-ins that have
	// the names of the real tools and do nothing.
	dir := t.TempDir()
	env := []string{"PATH=" + t.TempDir()}
	for _, name := range []string{"go", "flutter"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	allotRun(t, "", a.path, env, "run", "--ram", "auto", "--", filepath.Join(dir, "go"), "test", "./...")
	if got := a.last("allotment.claim"); got["gpu"] != "ram" || got["vram_mb"] != float64(4096) {
		t.Fatalf("the claim for go test was %v", got)
	}
	allotRun(t, "", a.path, env, "run", "--ram", "auto", "--", filepath.Join(dir, "flutter"), "build", "apk")
	if got := a.last("allotment.claim"); got["vram_mb"] != float64(10240) {
		t.Fatalf("the claim for an apk build was %v", got)
	}
	// A claim has no command, so it gets the fallback.
	if code, _, errb := allotRun(t, "", a.path, nil, "claim", "--ram", "auto"); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if got := a.last("allotment.claim"); got["gpu"] != "ram" || got["vram_mb"] != float64(5120) {
		t.Fatalf("the claim with no command was %v", got)
	}
}

// A job that needs the graphics card and memory names both, and run claims
// both. On 11 November a run with --vram-mb 7000 and --ram 8G claimed only
// the memory: --ram took the place of the card claim. Thirty calls then
// started beside a model that filled the card, and each died for want of
// card memory.
func TestRunWithACardAndRAMClaimsBothAndCapsTheScope(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	fake := filepath.Join(dir, "systemd-run")
	script := "#!/bin/sh\necho \"$@\" > " + log + "\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newAllotArbiter(t, grantThenHeld)
	code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + dir + ":/usr/bin:/bin"},
		"run", "--band", "scavenger", "--model", "gemma3:4b", "--vram-mb", "7000", "--ram", "8G", "--", "/bin/sh", "-c", "exit 0")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	var card, ram map[string]any
	for _, g := range a.got {
		if g["cmd"] != "allotment.claim" {
			continue
		}
		if g["gpu"] == "ram" {
			ram = g
		} else {
			card = g
		}
	}
	if ram == nil || ram["vram_mb"] != float64(8192) {
		t.Fatalf("the memory claim was %v", ram)
	}
	if card == nil || card["vram_mb"] != float64(7000) || card["model"] != "gemma3:4b" || card["band"] != "scavenger" {
		t.Fatalf("the card claim was %v", card)
	}
	if a.count("allotment.release") != 2 {
		t.Fatalf("%d releases, want 2", a.count("allotment.release"))
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "MemoryMax=8192M") {
		t.Fatalf("the scope is not capped at the memory grant: %s", b)
	}
}

// The command starts only when both claims are granted. A card claim the
// ledger refuses leaves the command unstarted.
func TestRunWithACardAndRAMDoesNotStartWithoutTheCard(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	// A stand-in for systemd-run that runs what follows "--": a test never
	// makes a real scope, and the command must be able to run if a claim
	// lets it.
	fake := filepath.Join(dir, "systemd-run")
	script := "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newAllotArbiter(t, func(cmd string, n int) any {
		if cmd == "allotment.claim" {
			return nil // answered below by the claim's own card
		}
		return grantThenHeld(cmd, n)
	})
	a.answerClaim = func(req map[string]any) any {
		if req["gpu"] == "ram" {
			return allotment.ClaimReply{Granted: true, Lease: &allotLease}
		}
		return allotment.ClaimReply{Refused: &allotment.Refusal{Code: allotment.CodeBadClaim, Message: "the card is out"}}
	}
	code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + dir + ":/usr/bin:/bin"},
		"run", "--vram-mb", "7000", "--ram", "1G", "--", "/bin/sh", "-c", "touch "+marker)
	if code == 0 {
		t.Fatalf("exit 0 with the card refused: %s", errb)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the command ran without the card")
	}
	if a.count("allotment.release") != 1 {
		t.Fatalf("the memory grant was not given back: %d releases", a.count("allotment.release"))
	}
}

func TestClaimRefusesACardAndRAMTogether(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	code, _, errb := allotRun(t, "", a.path, nil, "claim", "--vram-mb", "7000", "--ram", "8G")
	if code != 2 || !strings.Contains(errb, "one card") {
		t.Fatalf("exit %d: %q", code, errb)
	}
	if a.count("allotment.claim") != 0 {
		t.Fatal("a claim was sent")
	}
}

// The owner asked whether every lead listens to the allotment "for GPU and
// for RAM and CPU". The CPU is weighed and not queued, and status says so,
// with what the machine's CPU is doing now.
func TestStatusShowsTheCPUAndThatItIsWeighedNotQueued(t *testing.T) {
	proc := t.TempDir()
	os.MkdirAll(filepath.Join(proc, "pressure"), 0o755)
	os.WriteFile(filepath.Join(proc, "loadavg"), []byte("10.94 10.76 8.33 3/2181 2930717\n"), 0o644)
	os.WriteFile(filepath.Join(proc, "pressure", "cpu"), []byte("some avg10=12.50 avg60=0.84 avg300=1.66 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"), 0o644)
	old := allotProcRoot
	allotProcRoot = proc
	defer func() { allotProcRoot = old }()
	a := newAllotArbiter(t, func(cmd string, _ int) any { return allotment.StatusReply{} })
	code, out, errb := allotRun(t, "", a.path, nil, "status")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	for _, want := range []string{"cpu", "load 10.9", "pressure 12.5 %", "weighed, not queued"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	// With no pressure file (an old kernel) the line still comes, without it.
	os.Remove(filepath.Join(proc, "pressure", "cpu"))
	_, out, _ = allotRun(t, "", a.path, nil, "status")
	if !strings.Contains(out, "load 10.9") || strings.Contains(out, "pressure") {
		t.Fatalf("status without a pressure file:\n%s", out)
	}
}

// The memory guard sheds a job scope the allotment named after the ones
// nobody claimed for, so run names its scope with the prefix it reads.
func TestRunNamesItsScopeSoTheFloorKnowsItIsClaimed(t *testing.T) {
	argv := ramScopeArgv("/usr/bin/systemd-run", 4096, "suite/one:two", []string{"go", "test"})
	got := strings.Join(argv, " ")
	if !strings.Contains(got, "--unit=allotment-suite-one-two-") || !strings.HasSuffix(got, "-- go test") {
		t.Fatalf("argv = %s", got)
	}
}

// run says what it claimed before the command starts, so a lead sees at
// once a card job that claimed no card. On 11 November thirty calls ran
// with a memory claim only, and nothing said so.
func TestRunSaysWhatItClaimed(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "systemd-run")
	script := "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newAllotArbiter(t, grantThenHeld)
	env := []string{"PATH=" + dir + ":/usr/bin:/bin"}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "--ram", "8G", "--", "/bin/true"}, "claimed memory 8192 MiB and no graphics card"},
		{[]string{"run", "--vram-mb", "7000", "--ram", "8G", "--", "/bin/true"}, "claimed memory 8192 MiB and the graphics card 7000 MiB"},
		{[]string{"run", "--model", "gemma3:4b", "--", "/bin/true"}, "claimed the graphics card (all of it) for gemma3:4b"},
	} {
		code, _, errb := allotRun(t, "", a.path, env, c.args...)
		if code != 0 || !strings.Contains(errb, c.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", c.args, code, errb, c.want)
		}
	}
}

// A model server run with --serve holds both its claims as serving
// leases, each naming the endpoint, so a waiter of its own band never
// makes it yield.
func TestRunWithServeSendsServingClaims(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "systemd-run")
	script := "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newAllotArbiter(t, grantThenHeld)
	code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + dir + ":/usr/bin:/bin"},
		"run", "--band", "scavenger", "--vram-mb", "9000", "--ram", "16G", "--serve", "http://127.0.0.1:8091", "--", "/bin/sh", "-c", "exit 0")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	n := 0
	for _, g := range a.got {
		if g["cmd"] != "allotment.claim" {
			continue
		}
		n++
		if g["yield"] != "serve" || g["serves"] != "http://127.0.0.1:8091" {
			t.Errorf("claim %v is not a serving claim", g)
		}
	}
	if n != 2 {
		t.Fatalf("%d claims, want 2", n)
	}
	if code, _, errb := allotRun(t, "", a.path, nil, "run", "--serve", "8091", "--", "true"); code != 2 || !strings.Contains(errb, "--serve") {
		t.Fatalf("a bad --serve: exit %d, %q", code, errb)
	}
}

func TestStatusShowsAServingLease(t *testing.T) {
	a := newAllotArbiter(t, func(string, int) any {
		return allotment.StatusReply{Status: allotment.Status{Epoch: 3, Cards: []allotment.CardStatus{{
			Host: "box", GPU: "0", VRAMTotalMB: 10240, ResidentSource: "observed",
			Leases: []allotment.LeaseStatus{{Lease: allotment.Lease{Owner: "local", Holder: "llama-server", Band: allotment.Scavenger,
				State: allotment.Held, Yield: allotment.YieldServe, Serves: "http://127.0.0.1:8091"}, HeldS: 7500}},
		}}}}
	})
	code, out, errb := allotRun(t, "", a.path, nil, "status")
	if want := "SERVING  scavenger  local  llama-server  2 h 5 m, serves http://127.0.0.1:8091"; code != 0 || !strings.Contains(out, want) {
		t.Fatalf("exit %d %q: status lacks %q:\n%s", code, errb, want, out)
	}
}

// status --yields N prints the ledger's last N yields, the newest last.
func TestStatusYieldsPrintsTheLastYields(t *testing.T) {
	at := time.Date(2026, 11, 21, 23, 40, 5, 0, time.UTC)
	rec := func(token uint64) allotment.YieldRecord {
		return allotment.YieldRecord{At: at, GPU: "0", Token: token, Owner: "local", Holder: "llama-server", Band: allotment.Scavenger,
			Yield: allotment.YieldInterruptible, HeldS: 7260, WaiterOwner: "local:drain", WaiterHolder: "pando-7",
			WaiterBand: allotment.Scavenger, Rule: allotment.RuleHold, LimitS: 1800}
	}
	a := newAllotArbiter(t, func(string, int) any {
		return allotment.StatusReply{Status: allotment.Status{Epoch: 3, Yields: []allotment.YieldRecord{rec(1), rec(2), rec(3)}}}
	})
	code, out, errb := allotRun(t, "", a.path, nil, "status", "--yields", "2")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	want := "2026-11-21T23:40:05Z gpu0 lease 2 local llama-server (scavenger, interruptible, held 2 h 1 m) asked to yield to local:drain pando-7 (scavenger): the hold rule, past its limit of 30 m\n" +
		"2026-11-21T23:40:05Z gpu0 lease 3 local llama-server (scavenger, interruptible, held 2 h 1 m) asked to yield to local:drain pando-7 (scavenger): the hold rule, past its limit of 30 m\n"
	if out != want {
		t.Fatalf("out = %q", out)
	}
	if code, out, _ := allotRun(t, "", a.path, nil, "status", "--yields", "0"); code != 2 {
		t.Fatalf("--yields 0: exit %d, %q", code, out)
	}
	empty := newAllotArbiter(t, func(string, int) any { return allotment.StatusReply{} })
	if code, out, _ := allotRun(t, "", empty.path, nil, "status", "--yields", "5"); code != 0 || out != "No yield is recorded.\n" {
		t.Fatalf("no yields: exit %d, %q", code, out)
	}
}

// From a pane, `allotment run` with no --band claims the scavenger band, so
// a test, build or install can never pre-empt a serving lease (a model
// server). A job that needs priority says --band lead. Outside a pane the
// band is left to the arbiter, as before.
func TestRunFromAPaneDefaultsToScavenger(t *testing.T) {
	band := func(extra []string, args ...string) any {
		t.Helper()
		a := newAllotArbiter(t, grantThenHeld)
		code, _, errb := allotRun(t, "", a.path, extra, append([]string{"run"}, append(args, "--", "/bin/sh", "-c", "exit 0")...)...)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errb)
		}
		return a.last("allotment.claim")["band"]
	}
	pane := []string{"COPPICE_PANE=w1:p7"}
	if got := band(pane); got != "scavenger" {
		t.Fatalf("from a pane with no --band: band %v, want scavenger", got)
	}
	if got := band(pane, "--band", "lead"); got != "lead" {
		t.Fatalf("from a pane with --band lead: band %v, want lead", got)
	}
	if got := band(nil); got != nil {
		t.Fatalf("outside a pane with no --band: band %v, want none sent", got)
	}
}
