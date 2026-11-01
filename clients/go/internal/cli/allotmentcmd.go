package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/config"
	"daisugi-verify/internal/wardenroot"
)

const allotmentUsage = `usage: daisugi allotment status [--json | --yields N]
       daisugi allotment ads
       daisugi allotment config [--json]
       daisugi allotment claim [--band B] [--holder H] [--model M] [--gpu G] [--vram-mb N] [--ram SIZE] [--estimate S] [--due-in S] [--hold | --serve URL]
       daisugi allotment renew TOKEN
       daisugi allotment release TOKEN
       daisugi allotment run [--band B] [--holder H] [--model M] [--gpu G] [--vram-mb N] [--ram SIZE] [--estimate S] [--due-in S] [--hold | --serve URL] -- COMMAND ...
       daisugi allotment grants [--json]
       daisugi allotment tokens [--dir DIR]
       daisugi allotment statusline
       daisugi allotment door --upstream URL [--listen HOST:PORT] [--band B] [--wait S]
       daisugi allotment door --record NAME

door is the one way to the model server at URL: a call that can load a
model passes only beside a live lease for that model, and a caller with
none gets a claim of band B (lead) in the queue. Without --listen the
socket comes from a systemd socket unit.

door --record NAME is the record door allotment.record_doors.NAME of the
config: it listens on its listen address, sends each call to its upstream
with the caller's own key, and claims nothing. Every door writes one line
for each model call to the call record, DATA_HOME/calls/YYYY-MM.jsonl,
never a key (daisugi calls reads it).

tokens prints what each model used in the last 1h, 5h, 24h and 7d, from the Claude Code
transcripts under DIR (default ~/.claude/projects), and each limit hit with what was used
before it. It reads the token counts only, never the text.

statusline is a Claude Code statusLine command: it reads the session JSON on
stdin and prints "cache 98.7% · $4.12 · ctx 31%", the cache share of the last
call, the cost so far (Claude Code's estimate at list price, not a bill) and
context use, yellow above 70% and red above 90%.

--ram SIZE (5G, 5000M) asks for memory. Alone it asks for no graphics card;
with --gpu, --vram-mb or --model it asks for both, and run starts COMMAND only
when both are granted. run starts COMMAND in a systemd scope of its own, capped
at SIZE. --ram auto
asks the ledger for the grant it learned for that kind of COMMAND: the
largest peak of its last runs that ended by themselves, with room, or after a
kill at the cap twice that cap. With fewer than three such runs it takes the
size measured for that kind, or 5G when none is known. run reads its scope's
memory peak and tells the ledger at release (ADR-0035).

run --serve URL is for a model server that answers on URL for as long as it
runs. Its leases are serving: a waiter of its own band never asks them to
yield, and only a higher band preempts them. A caller of URL makes no claim
of its own while the server holds or waits for the card.

status --yields N prints the last N yields the ledger asked for, the newest
last: the lease that had to yield, the waiter that caused it and the rule
(preempted by a higher band, the hold rule with its limit, or the host's RAM
guard). The ledger keeps the last 50.

grants prints the run book: each kind of command, its runs, the largest peak
of those that ended by themselves, and the grant --ram auto gets for it now.
`

func (e *Env) allotmentUsage() error {
	fmt.Fprint(e.Stderr, allotmentUsage)
	return exit(2)
}

// allotmentCmd is the one CLI noun of the GPU lease ledger (ADR-0031).
func (e *Env) allotmentCmd(args []string) error {
	if len(args) == 0 {
		return e.allotmentUsage()
	}
	verb, rest := args[0], args[1:]
	// The status line runs on every pane update: it reads stdin only and
	// needs no config.
	if verb == "statusline" {
		return e.allotStatusLineCmd()
	}
	cfg, err := e.allotmentConfig()
	if err != nil {
		return e.refuse("allotment", err)
	}
	switch verb {
	case "config":
		return e.allotConfigCmd(cfg, rest)
	case "status":
		return e.allotStatusCmd(cfg, rest)
	case "ads":
		return e.allotAdsCmd(cfg)
	case "grants":
		return e.allotGrantsCmd(cfg, rest)
	case "claim":
		return e.allotClaimCmd(cfg, rest)
	case "renew", "release":
		return e.allotTokenCmd(cfg, verb, rest)
	case "run":
		return e.allotRunCmd(cfg, rest)
	case "door":
		return e.allotDoorCmd(cfg, rest)
	case "tokens":
		return e.allotTokensCmd(rest, time.Now())
	}
	return e.allotmentUsage()
}

// allotmentConfig reads the allotment section of config.yaml.
func (e *Env) allotmentConfig() (allotment.Config, error) {
	return allotmentConfigIn(e.dataHome())
}

// allotmentConfigIn reads the allotment section of dataDir/config.yaml.
func allotmentConfigIn(dataDir string) (allotment.Config, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		return allotment.DefaultConfig(), nil
	}
	doc, err := config.Parse(string(raw))
	if err != nil || doc == nil {
		return allotment.DefaultConfig(), nil
	}
	v, ok := doc.Vals["allotment"]
	if !ok {
		return allotment.DefaultConfig(), nil
	}
	text, err := config.PlainJSON(v)
	if err != nil {
		return allotment.Config{}, fmt.Errorf("the allotment section cannot be read")
	}
	return allotment.ParseConfig([]byte(text))
}

// allotmentSocket is this machine's coppice socket: COPPICE_SOCK, else
// the path the coppice server uses.
func (e *Env) allotmentSocket() string {
	if s := e.env["COPPICE_SOCK"]; s != "" {
		return s
	}
	base := wardenroot.Join(e.dataHome(), "coppice")
	if rt := e.env["XDG_RUNTIME_DIR"]; rt != "" {
		base = wardenroot.Join(wardenroot.PathStr(rt), "coppice")
	}
	return filepath.Join(base, "server.sock")
}

// allotmentClient is a client whose connection is named name, or
// unnamed: a name makes the owner local:<name>.
func (e *Env) allotmentClient(cfg allotment.Config, name string) *allotment.Client {
	return allotment.New(cfg, allotment.Env{
		SocketPath: e.allotmentSocket(), Pane: e.env["COPPICE_PANE"], Name: name,
		Getenv: func(k string) string { return e.env[k] },
		Log:    func(s string) { e.errf("%s\n", s) },
	})
}

func (e *Env) allotConfigCmd(cfg allotment.Config, args []string) error {
	asJSON := false
	for _, a := range args {
		if a != "--json" {
			return e.allotmentUsage()
		}
		asJSON = true
	}
	reply := allotment.ConfigReply{Mode: cfg.Mode, Policy: cfg.Policy, Cards: []allotment.Card{}}
	// The memory card, when the policy gives it a budget.
	if cfg.Policy.RAMBudgetMB > 0 {
		host, _ := os.Hostname()
		reply.Cards = append(reply.Cards, allotment.Card{Host: host, GPU: allotment.RAMCard,
			Backend: allotment.BackendRAM, VRAMTotalMB: cfg.Policy.RAMBudgetMB, Models: []string{}})
	}
	if vram := e.gpuMemGB(); vram > 0 {
		host, _ := os.Hostname()
		models := append([]string{}, cfg.Models...)
		reply.Cards = append(reply.Cards, allotment.Card{Host: host, GPU: "0", Endpoint: cfg.Endpoint, Backend: cfg.Backend,
			VRAMTotalMB: int(vram * 1024), Models: models})
	}
	b, err := json.Marshal(reply)
	if err != nil {
		return e.refuse("allotment config", err)
	}
	if asJSON {
		e.out("%s\n", b)
		return nil
	}
	e.out("mode %s, backend %s at %s, %d card(s)\n", cfg.Mode, cfg.Backend, cfg.Endpoint, len(reply.Cards))
	return nil
}

// allotFail ends a command that could not reach the ledger.
func (e *Env) allotFail(err error) error {
	e.errf("daisugi allotment: %v\n", err)
	return exit(1)
}

const noAllotArbiter = "No allotment arbiter on this machine."

// allotDur is a time in seconds as the status block writes it.
func allotDur(s int) string { return allotment.HumanDur(s) }

func allotWho(o allotment.Owner, holder string) string {
	if holder == "" {
		return string(o)
	}
	return string(o) + "  " + holder
}

func (e *Env) allotStatusCmd(cfg allotment.Config, args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	yields := 0
	if len(args) == 2 && args[0] == "--yields" {
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 {
			return e.allotmentUsage()
		}
		yields = n
	} else if len(args) > 0 && !asJSON {
		return e.allotmentUsage()
	}
	var st allotment.StatusReply
	err := e.allotmentClient(cfg, "").Call(context.Background(), "allotment.status", struct{}{}, &st)
	switch {
	case errors.Is(err, allotment.ErrNoArbiter):
		e.out("%s\n", noAllotArbiter)
		return nil
	case err != nil:
		return e.allotFail(err)
	case st.Refused != nil:
		return e.allotFail(errors.New(st.Refused.Message))
	}
	if yields > 0 {
		recs := st.Yields
		if len(recs) == 0 {
			e.out("No yield is recorded.\n")
			return nil
		}
		for _, y := range recs[max(len(recs)-yields, 0):] {
			e.out("%s\n", y.Line())
		}
		return nil
	}
	if asJSON {
		b, err := json.Marshal(st)
		if err != nil {
			return e.allotFail(err)
		}
		e.out("%s\n", b)
		return nil
	}
	for _, c := range st.Cards {
		names := []string{}
		for _, l := range c.Loaded {
			names = append(names, l.Model)
		}
		loaded := "nothing loaded"
		if len(names) > 0 {
			loaded = "loaded " + strings.Join(names, ", ")
		}
		e.out("%s gpu%s  %.1f GB  %s (%s)\n", c.Host, c.GPU, float64(c.VRAMTotalMB)/1024, loaded, c.ResidentSource)
		for _, l := range c.Leases {
			when := allotDur(l.HeldS)
			if l.EstimateS > 0 {
				when += " of " + allotDur(l.EstimateS) + " declared"
			}
			word := "HELD"
			if l.Yield == allotment.YieldServe {
				word, when = "SERVING", when+", serves "+l.Serves
			}
			if l.State == allotment.Yielding {
				word, when = "YIELDING", when+", "+allotDur(l.GraceS)+" of grace left"
			}
			e.out("  %s  %s  %s  %s\n", word, l.Band, allotWho(l.Owner, l.Holder), when)
		}
		for _, q := range c.Queue {
			e.out("  QUEUE %d  %s  %s  waiting %s\n", q.Position, q.Band, allotWho(q.Owner, q.Holder), allotDur(q.WaitS))
		}
		for _, u := range c.Unleased {
			e.out("  NO LEASE  %s\n", u.Model)
		}
		if c.NextReleaseS != nil {
			e.out("  NEXT RELEASE  about %s (%s)\n", allotDur(*c.NextReleaseS), c.NextReleaseWhy)
		} else if len(c.Leases)+len(c.Queue) > 0 {
			e.out("  NEXT RELEASE  not known\n")
		}
	}
	host := "this machine"
	if len(st.Cards) > 0 {
		host = st.Cards[0].Host
	}
	e.out("%s\n", allotCPULine(host))
	for _, n := range st.Notes {
		e.out("%s\n", n)
	}
	return nil
}

func (e *Env) allotAdsCmd(cfg allotment.Config) error {
	var ads allotment.AdsReply
	err := e.allotmentClient(cfg, "").Call(context.Background(), "allotment.ads", struct{}{}, &ads)
	switch {
	case errors.Is(err, allotment.ErrNoArbiter):
		e.out("%s\n", noAllotArbiter)
		return nil
	case err != nil:
		return e.allotFail(err)
	}
	b, err := json.Marshal(ads)
	if err != nil {
		return e.allotFail(err)
	}
	e.out("%s\n", b)
	return nil
}

// claimedLine says what a run claimed, so a lead sees at once a card job
// that claimed no card, or a heavy job that claimed no memory.
func claimedLine(job allotJob, ad allotment.JobAd) string {
	card := "the graphics card (all of it)"
	if ad.VRAMMB > 0 {
		card = fmt.Sprintf("the graphics card %d MiB", ad.VRAMMB)
	}
	if ad.Model != "" {
		card += " for " + ad.Model
	}
	switch {
	case job.cardAndRAM():
		return fmt.Sprintf("claimed memory %d MiB and %s", job.ramMB, card)
	case job.ramMB > 0:
		return fmt.Sprintf("claimed memory %d MiB and no graphics card", job.ramMB)
	default:
		return "claimed " + card + " and no memory"
	}
}

// allotJob is what the flags of claim and run ask for. ad is the claim on
// a graphics card; ramMB, when above zero, is a claim on the memory card
// too. card says the flags asked for a graphics card (--gpu, --vram-mb or
// --model): with --ram and none of them, the job claims memory alone.
type allotJob struct {
	ad    allotment.JobAd
	ramMB int
	card  bool
	// ramAuto is --ram auto: run asks the ledger for the grant of the
	// kind of command (ADR-0035), over the table's ramMB.
	ramAuto bool
}

// cardAndRAM reports whether the job claims a graphics card and memory.
func (j allotJob) cardAndRAM() bool { return j.ramMB > 0 && j.card }

// single is the job as one claim: memory alone when only --ram was given,
// else the graphics card. It is not for a job that claims both.
func (j allotJob) single() allotment.JobAd {
	ad := j.ad
	if j.ramMB > 0 && !j.card {
		ad.GPU, ad.VRAMMB = allotment.RAMCard, j.ramMB
	}
	return ad
}

// allotParseJob reads the flags of claim and run, up to a "--". --ram adds a
// claim on memory; it never takes the place of a claim on the card. On 11
// November it did, and a job that named both ran with no card claim.
func (e *Env) allotParseJob(args []string) (allotJob, []string, error) {
	var job allotJob
	ad := &job.ad
	bad := errors.New("usage")
	ramAuto := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if ramAuto {
				job.ramMB, job.ramAuto = allotment.DefaultGrantMB(args[i+1:]), true
			}
			return job, args[i+1:], nil
		}
		if a == "--hold" {
			ad.Yield = allotment.YieldHold
			continue
		}
		if i+1 >= len(args) {
			return job, nil, bad
		}
		v := args[i+1]
		i++
		num := func() (int, bool) { n, err := strconv.Atoi(v); return n, err == nil && n >= 0 }
		switch a {
		case "--band":
			b, err := allotment.ParseBand(v)
			if err != nil {
				return job, nil, err
			}
			ad.Band = b
		case "--holder":
			ad.Holder = v
		case "--serve":
			if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return job, nil, fmt.Errorf("--serve takes the http URL the server answers on, not %q", v)
			}
			ad.Yield, ad.Serves = allotment.YieldServe, v
		case "--model":
			ad.Model, job.card = v, true
		case "--gpu":
			ad.GPU, job.card = v, true
		case "--ram":
			mb, ok := parseRAM(v)
			if ramAuto = v == "auto"; ramAuto {
				// The size comes from the command, which is read last.
				mb, ok = allotment.FallbackGrantMB, true
			}
			if !ok {
				return job, nil, fmt.Errorf("--ram takes a size such as 5G or 5000M, or auto, not %q", v)
			}
			job.ramMB = mb
		case "--vram-mb", "--estimate", "--due-in":
			n, ok := num()
			if !ok {
				return job, nil, bad
			}
			switch a {
			case "--vram-mb":
				ad.VRAMMB, job.card = n, true
			case "--estimate":
				ad.EstimateS = n
			default:
				ad.DueIn = time.Duration(n) * time.Second
			}
		default:
			return job, nil, bad
		}
	}
	return job, nil, nil
}

// parseRAM reads a memory size in MiB: "5G", "5000M", or a bare number of
// MiB. It must be more than zero.
func parseRAM(v string) (int, bool) {
	mult := 1
	switch {
	case strings.HasSuffix(v, "G"):
		mult, v = 1024, strings.TrimSuffix(v, "G")
	case strings.HasSuffix(v, "M"):
		v = strings.TrimSuffix(v, "M")
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 || n > 1<<20 {
		return 0, false
	}
	return n * mult, true
}

// ramJobCPUWeight is the CPU weight of a heavy job's scope. A pane's is
// 100: nothing crashes for CPU, so a job is weighed down, not queued.
const ramJobCPUWeight = 20

// ramScopeArgv is the command that runs argv in a systemd scope of its
// own, capped at mb MiB. The cap is the grant: a job that takes more is
// killed by the kernel inside its scope (exit 137), and its pane lives.
// The scope is named allotment-<holder>-<pid>: the memory guard of the
// coppice server reads that prefix as a job that holds a claim, and sheds
// it after the jobs nobody claimed for.
func ramScopeArgv(runBin string, mb int, holder string, argv []string) []string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}
		return '-'
	}, holder)
	if len(clean) > 40 {
		clean = clean[:40]
	}
	unit := fmt.Sprintf("--unit=allotment-%s-%d", clean, os.Getpid())
	w := []string{runBin, "--user", "--scope", "-q", "--collect", unit,
		"-p", fmt.Sprintf("MemoryMax=%dM", mb), "-p", "MemorySwapMax=1G",
		"-p", fmt.Sprintf("CPUWeight=%d", ramJobCPUWeight), "--"}
	return append(w, argv...)
}

// lookIn finds an executable by name in the directories of a PATH value.
func lookIn(pathEnv, name string) (string, bool) {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}

// allotOperator marks the operator's explicit claim of the top band. A
// pane never makes one; the arbiter would not honour it either.
func (e *Env) allotOperator(ad *allotment.JobAd) {
	ad.Operator = ad.Band == allotment.Interactive && e.env["COPPICE_PANE"] == ""
}

func (e *Env) allotClaimCmd(cfg allotment.Config, args []string) error {
	job, rest, err := e.allotParseJob(args)
	if err == nil && job.cardAndRAM() {
		err = errors.New("claim takes one card and answers one token: claim the graphics card and the memory in two calls, or use run, which holds both")
	}
	if err != nil || len(rest) > 0 {
		if err != nil && err.Error() != "usage" {
			e.errf("daisugi allotment: %v\n", err)
		}
		return e.allotmentUsage()
	}
	ad := job.single()
	e.allotOperator(&ad)
	req := allotment.ClaimRequest{Holder: ad.Holder, GPU: ad.GPU, Model: ad.Model, VRAMMB: ad.VRAMMB, EstimateS: ad.EstimateS,
		DueInS: ad.DueIn.Seconds(), Yield: ad.Yield, Operator: ad.Operator}
	if ad.Band != allotment.BandUnset {
		req.Band = ad.Band.String()
	}
	var reply allotment.ClaimReply
	err = e.allotmentClient(cfg, "").Call(context.Background(), "allotment.claim", req, &reply)
	switch {
	case errors.Is(err, allotment.ErrNoArbiter):
		e.out("%s\n", noAllotArbiter)
		return nil
	case err != nil:
		return e.allotFail(err)
	case reply.Refused != nil:
		return e.allotFail(errors.New(reply.Refused.Message))
	}
	for _, n := range reply.Notes {
		e.errf("%s\n", n)
	}
	switch {
	case reply.Granted && reply.Lease != nil:
		e.out("token %d\n", reply.Lease.Token)
	case reply.Queued != nil:
		e.out("queued at %d; claim again every %d s to learn of the grant and to keep the place\n", reply.Queued.Position, reply.RetryInS)
	}
	return nil
}

func (e *Env) allotTokenCmd(cfg allotment.Config, verb string, args []string) error {
	if len(args) != 1 {
		return e.allotmentUsage()
	}
	token, err := strconv.ParseUint(args[0], 10, 64)
	if err != nil || token == 0 {
		return e.allotmentUsage()
	}
	c := e.allotmentClient(cfg, "")
	ctx := context.Background()
	if verb == "renew" {
		var reply allotment.RenewReply
		err := c.Call(ctx, "allotment.renew", allotment.RenewRequest{Token: token}, &reply)
		switch {
		case err != nil:
			return e.allotFail(err)
		case reply.Refused != nil:
			return e.allotFail(errors.New(reply.Refused.Message))
		case reply.Lease != nil:
			e.out("%s, %d s left\n", reply.Lease.State, reply.Lease.RemainingS)
		}
		return nil
	}
	var reply allotment.ReleaseReply
	if err := c.Call(ctx, "allotment.release", allotment.ReleaseRequest{Token: token}, &reply); err != nil {
		return e.allotFail(err)
	}
	if reply.Unload {
		b, err := allotment.BackendFor(reply.Backend)
		if err == nil {
			err = b.Release(ctx, reply.Endpoint, reply.Model)
		}
		if err != nil {
			e.errf("the unload of %s failed: %v\n", reply.Model, err)
		}
	}
	e.out("released\n")
	return nil
}

// allotRunCmd holds a lease while a command runs. This is how a caller
// that is not in Go takes part. It cannot stop the child's calls: when
// the lease is lost it says so once, and the child goes on.
func (e *Env) allotRunCmd(cfg allotment.Config, args []string) error {
	job, argv, err := e.allotParseJob(args)
	if err != nil || len(argv) == 0 {
		if err != nil && err.Error() != "usage" {
			e.errf("daisugi allotment: %v\n", err)
		}
		return e.allotmentUsage()
	}
	// The kind of command, for the run book (ADR-0035). --ram auto takes the
	// grant the ledger learned for it, or the table's size.
	gitBin, _ := lookIn(e.env["PATH"], "git")
	cwd, _ := os.Getwd()
	kind := allotment.KindOf(argv, allotRepo(gitBin, cwd))
	if job.ramAuto && kind != "" {
		gctx, gcancel := context.WithTimeout(context.Background(), 5*time.Second)
		job.ramMB, _, _ = e.allotmentClient(cfg, "").Grant(gctx, kind, job.ramMB)
		gcancel()
	}
	ad := job.single()
	// From a pane, a run that names no band is a test, build or install:
	// it claims the scavenger band, so it can never pre-empt a serving
	// lease (a model server). A job that needs priority says --band lead.
	if ad.Band == allotment.BandUnset && e.env["COPPICE_PANE"] != "" {
		ad.Band = allotment.Scavenger
	}
	e.allotOperator(&ad)
	ramMB := job.ramMB
	if ad.Holder == "" {
		ad.Holder = filepath.Base(argv[0])
		if ramMB > 0 {
			// One owner may run several heavy jobs at once, and the same
			// owner and holder is the same claim. So each run is its own.
			ad.Holder += "-" + strconv.Itoa(os.Getpid())
		}
	}
	// The claims of this run, in the order they are taken. Memory comes
	// first and the graphics card last: the card is the scarcer of the two,
	// so it is never held idle while the job waits for memory.
	var ads []allotment.JobAd
	if job.cardAndRAM() {
		ram := ad
		ram.GPU, ram.VRAMMB, ram.Model = allotment.RAMCard, ramMB, ""
		ads = append(ads, ram, ad)
	} else {
		ads = append(ads, ad)
	}
	// In the pane sandbox there is no systemd user bus (ADR-0034): run asks
	// the coppice server for its scope, once it holds the memory lease.
	joinScope := ramMB > 0 && e.env["DAISUGI_FENCED"] != ""
	// scoped: the job runs in a scope of its own, which run can measure.
	scoped := joinScope
	if ramMB > 0 && !joinScope {
		// The job runs in a scope of its own, capped at its memory grant.
		if runBin, ok := lookIn(e.env["PATH"], "systemd-run"); ok {
			argv = ramScopeArgv(runBin, ramMB, ad.Holder, argv)
			scoped = true
		} else {
			e.errf("daisugi allotment: systemd-run is not on PATH, so the command runs with no memory cap.\n")
		}
	}
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var sessions []*allotment.Session
	// report is what run measured of its scope; the memory lease carries
	// it at release (ADR-0035).
	var report *allotment.RunReport
	defer func() {
		for i, s := range sessions {
			if ads[i].GPU == allotment.RAMCard {
				s.ReleaseRun(context.Background(), report)
			} else {
				s.Release(context.Background())
			}
		}
	}()
	for _, a := range ads {
		s := e.allotmentClient(cfg, "").Session(a)
		acquired := make(chan error, 1)
		go func() { acquired <- s.Acquire(ctx) }()
		select {
		case got := <-sigs:
			cancel()
			<-acquired
			return exit(128 + int(got.(syscall.Signal)))
		case err := <-acquired:
			if err != nil {
				return e.allotFail(err)
			}
		}
		sessions = append(sessions, s)
	}
	e.errf("daisugi allotment: %s %s.\n", ad.Holder, claimedLine(job, ad))
	if joinScope {
		// The memory lease is the first: memory is claimed before the card.
		e.allotJoinScope(ctx, cfg, sessions[0])
	}
	proceed := func() bool {
		for _, s := range sessions {
			if !s.Proceed() {
				return false
			}
		}
		return true
	}

	path, err := exec.LookPath(argv[0])
	if err != nil {
		return e.allotFail(err)
	}
	child := exec.Command(path, argv[1:]...)
	child.Env, child.Stdin, child.Stdout, child.Stderr = e.Environ, e.Stdin, e.Stdout, e.Stderr
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		return e.allotFail(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- child.Wait() }()
	var watch *scopeWatch
	if scoped {
		// Read at once and on each tick: a short job ends between ticks.
		// A read before systemd moved the job into its scope finds no job
		// scope and is ignored.
		watch = &scopeWatch{pid: child.Process.Pid}
		watch.read()
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	told := false
	for {
		select {
		case got := <-sigs:
			sig := got.(syscall.Signal)
			syscall.Kill(-child.Process.Pid, sig)
			report = watch.report(kind, <-waited)
			return exit(128 + int(sig))
		case <-tick.C:
			watch.read()
			if !told && !proceed() {
				told = true
				e.errf("daisugi allotment: the command lost its lease or was asked to yield; it goes on.\n")
			}
		case err := <-waited:
			report = watch.report(kind, err)
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				if code := ee.ExitCode(); code >= 0 {
					return exit(code)
				}
				return exit(1)
			}
			if err != nil {
				return e.allotFail(err)
			}
			return nil
		}
	}
}

// allotJoinScope puts this process in a systemd scope capped at its memory
// lease, through the coppice server (scope.join). The command run starts
// next inherits the scope. A join that fails leaves the job in its pane's
// own memory limit: run says so in one line and goes on, as it does when
// systemd-run is missing.
func (e *Env) allotJoinScope(ctx context.Context, cfg allotment.Config, s *allotment.Session) {
	token, ok := s.Token()
	if !ok {
		e.errf("daisugi allotment: no memory lease to join, so the command runs in its pane's memory limit only.\n")
		return
	}
	var reply struct {
		Unit string `json:"unit"`
	}
	if err := e.allotmentClient(cfg, "").Call(ctx, "scope.join", map[string]uint64{"token": token}, &reply); err != nil {
		msg := err.Error()
		var ce *allotment.CallError
		if errors.As(err, &ce) {
			msg = ce.Message
		}
		e.errf("daisugi allotment: %s. The command runs in its pane's memory limit only.\n", msg)
	}
}
