package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/internal/config"
	"daisugi-verify/pando"
)

// The night's Pando step. `pando follow` only logs; the summary nodes are
// built here, once a night, so the local model loads once a day and not
// during work. It builds the pending nodes of the work store and its
// branches with the background profile (`daisugi pando profile`), as a
// long run (pando.TendLong): the store is let go during each call, each
// call waits in the allotment queue for the card as a scavenger, a failed
// or timed-out call delays its node and never clips it, and the night's
// model calls are capped. What is left waits for the next night.

// PandoNightMaxCalls is the default cap on the night's Pando model calls
// (config: pando.night_max_calls). A local summary call takes up to about
// 90 s, so 160 calls is at most about four hours; at the faster pace of a
// short line it is far less.
const PandoNightMaxCalls = 160

// pandoNightCardWait is how long each call of the night waits in the
// allotment queue for the card. Past it the night's step ends; the card
// is someone else's tonight.
const pandoNightCardWait = 30 * time.Minute

// nightSummarizer builds the night's summarizer; a test replaces it.
var nightSummarizer = func(e *Env, profile string) (pando.Summarizer, error) { return e.pandoSummarizer(profile) }

// pandoNightCap is pando.night_max_calls from the config in dataDir: the
// default when the section or the key is not there, an error when it is
// not a whole number above 0.
func pandoNightCap(dataDir string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		return PandoNightMaxCalls, nil
	}
	doc, err := config.Parse(string(raw))
	if err != nil || doc == nil {
		return PandoNightMaxCalls, nil
	}
	v, ok := doc.Vals["pando"]
	if !ok || v.Kind == config.Null {
		return PandoNightMaxCalls, nil
	}
	if v.Kind != config.Map {
		return 0, errors.New("the pando section of config.yaml is not a mapping")
	}
	x, ok := v.Map["night_max_calls"]
	if !ok {
		return PandoNightMaxCalls, nil
	}
	n, err := strconv.Atoi(strings.ReplaceAll(x.Text, "_", ""))
	if x.Kind != config.Int || err != nil || n < 1 {
		return 0, errors.New("pando.night_max_calls must be a whole number above 0")
	}
	return n, nil
}

// autoTendPando is the night's Pando step. It prints a few lines of counts
// to the auto tend's log, never chat text, and never fails the auto tend.
func (e *Env) autoTendPando(dataDir string) {
	profile := pando.ReadProfile(dataDir, func(k string) string { return e.env[k] })
	switch profile {
	case "":
		e.out("pando: skipped: no profile is set (daisugi pando profile NAME)\n")
		return
	case "default":
		e.out("pando: skipped: the profile is default, Claude Code, which is paid; the night builds with an agent profile only\n")
		return
	}
	maxCalls, err := pandoNightCap(dataDir)
	if err != nil {
		e.out("pando: skipped: %v\n", err)
		return
	}
	dir, err := pando.StoreDir(dataDir, pando.DefaultStore)
	if err != nil {
		e.out("pando: skipped: %v\n", err)
		return
	}
	if _, err := os.Stat(filepath.Join(dir, "main")); err != nil {
		e.out("pando: skipped: no %s store yet\n", pando.DefaultStore)
		return
	}
	s, err := nightSummarizer(e, profile)
	if err != nil {
		e.out("pando: skipped: profile %s: %v\n", profile, err)
		return
	}
	if c, ok := s.(interface{ Close() }); ok {
		defer c.Close()
	}
	// A stop of the timer's service ends the step cleanly: the claim on
	// the card is released.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := pando.TendLong(ctx, pando.LongOpts{Dir: dir, S: s, MaxCalls: maxCalls, CardWait: pandoNightCardWait})
	if err != nil {
		e.out("pando: stopped: %v\n", err)
		return
	}
	e.out("pando: built %d nodes with %s (%d model calls, %d failed); %d pending\n", res.Built, profile, res.Calls, res.Failed, res.Pending)
	if res.Clipped > 0 {
		e.out("pando: %d nodes fell back to clipped text: daisugi pando tend --redo-clipped\n", res.Clipped)
	}
	if res.Stopped != "" {
		e.out("pando: stopped: %s; the rest waits for the next night\n", res.Stopped)
	}
}
