package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/callimprove"
)

// allotDoor reads the flags of `daisugi allotment door` and makes the
// door. listen is the address to listen on, or "" when none was given
// and the socket must come from systemd.
func (e *Env) allotDoor(cfg allotment.Config, args []string) (*allotment.Door, string, error) {
	upstream, listen, band, wait := "", "", allotment.Lead, cfg.RouterWait
	if len(args) == 0 || len(args)%2 != 0 {
		return nil, "", errors.New("usage")
	}
	if args[0] == "--record" {
		if len(args) != 2 {
			return nil, "", errors.New("usage")
		}
		return e.recordDoor(cfg, args[1])
	}
	for i := 0; i < len(args); i += 2 {
		v := args[i+1]
		switch args[i] {
		case "--upstream":
			upstream = v
		case "--listen":
			listen = v
		case "--band":
			b, err := allotment.ParseBand(v)
			if err != nil {
				return nil, "", err
			}
			band = b
		case "--wait":
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return nil, "", fmt.Errorf("--wait takes a number of seconds above zero, not %q", v)
			}
			wait = time.Duration(n) * time.Second
		default:
			return nil, "", errors.New("usage")
		}
	}
	if upstream == "" {
		return nil, "", errors.New("usage")
	}
	if cfg.Mode == allotment.ModeOff {
		return nil, "", errors.New("the allotment is off in the config, so a door would close the model server to everybody")
	}
	if allotment.SameEndpoint(upstream, cfg.Endpoint) {
		return nil, "", fmt.Errorf("the model server must listen somewhere else than %s: that is the port the callers know, and the door's own", cfg.Endpoint)
	}
	// The door has an account of its own, whatever pane started it.
	c := allotment.New(cfg, allotment.Env{SocketPath: e.allotmentSocket(), Name: "door",
		Getenv: func(k string) string { return e.env[k] }, Log: func(s string) { e.errf("%s\n", s) }})
	sizes := allotment.NewModelSizes(upstream)
	door, err := allotment.NewDoor(upstream, allotment.NewDoorLedger(c, band, sizes))
	if err != nil {
		return nil, "", err
	}
	door.Sizes = sizes
	door.Wait = wait
	door.Log = func(s string) { e.errf("%s\n", s) }
	door.Recorder = e.callRecorder()
	door.Rules = e.doorRules()
	door.Self = cfg.Endpoint
	return door, listen, nil
}

// recordDoor is the door of allotment.record_doors.NAME: it records and
// claims nothing.
func (e *Env) recordDoor(cfg allotment.Config, name string) (*allotment.Door, string, error) {
	rc, ok := cfg.RecordDoors[name]
	if !ok {
		return nil, "", fmt.Errorf("allotment.record_doors has no door %q", name)
	}
	door, err := allotment.NewRecordDoor(name, rc.Upstream)
	if err != nil {
		return nil, "", err
	}
	door.Log = func(s string) { e.errf("%s\n", s) }
	door.Recorder = e.callRecorder()
	door.Rules = e.doorRules()
	if rc.Listen != "" {
		door.Self = "http://" + rc.Listen
	}
	return door, rc.Listen, nil
}

// doorRules is the improver's applied rules of the data home
// (DATA_HOME/improve/applied.json), read again when it changes. A rule's
// key comes from its profile's key_env in this process's environment.
// With no absolute data home there are none.
func (e *Env) doorRules() allotment.DoorRules {
	home := e.dataHome()
	if !filepath.IsAbs(home) {
		return nil
	}
	keyOf := func(profile string) string {
		p, _ := agentprof.Resolve(agentprof.ConfiguredTable(home), e.lookup).Lookup(&profile)
		if p == nil || p.Key == nil {
			return ""
		}
		return *p.Key
	}
	book := callimprove.NewBook(home, keyOf, func(s string) { e.errf("%s\n", s) })
	book.SetExtractorFactory(func(profile string) (callimprove.ModelClient, error) {
		p, why := agentprof.Resolve(agentprof.ConfiguredTable(home), e.lookup).Lookup(&profile)
		if p == nil {
			return nil, errors.New(why)
		}
		return e.improveModelClient(p)
	})
	return book
}

// callRecorder writes the call record to the data home's calls folder.
// With no absolute data home it records nothing and says so: a relative
// one would put chat text in whatever folder the door started in.
func (e *Env) callRecorder() *allotment.Recorder {
	home := e.dataHome()
	if !filepath.IsAbs(home) {
		e.errf("allotment door: no data home (%q), so no call is recorded\n", home)
		return nil
	}
	return allotment.NewRecorder(filepath.Join(home, "calls"), func(s string) { e.errf("%s\n", s) })
}

// systemdSocket is the one listening socket systemd handed to this
// process, as sd_listen_fds reads it: LISTEN_PID names the process and
// LISTEN_FDS the count, and the first socket is descriptor 3.
func systemdSocket(env map[string]string, pid int) (uintptr, bool) {
	if env["LISTEN_PID"] != strconv.Itoa(pid) || env["LISTEN_FDS"] != "1" {
		return 0, false
	}
	return 3, true
}

// allotDoorCmd runs the door until SIGINT or SIGTERM.
func (e *Env) allotDoorCmd(cfg allotment.Config, args []string) error {
	door, listen, err := e.allotDoor(cfg, args)
	if err != nil {
		if err.Error() != "usage" {
			e.errf("daisugi allotment: %v\n", err)
		}
		return e.allotmentUsage()
	}
	var ln net.Listener
	if fd, ok := systemdSocket(e.env, os.Getpid()); ok && listen == "" {
		// The socket unit listens where the callers are. This process
		// may sit in a network of its own, with the model server.
		ln, err = net.FileListener(os.NewFile(fd, "systemd socket"))
	} else if listen != "" {
		ln, err = net.Listen("tcp", listen)
	} else {
		err = errors.New("give --listen HOST:PORT, or start the door from a systemd socket unit")
	}
	if err != nil {
		return e.allotFail(err)
	}
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)
	sizing, stopSizing := context.WithCancel(context.Background())
	defer stopSizing()
	if door.Sizes != nil {
		go door.Sizes.Run(sizing, func(s string) { e.errf("%s\n", s) })
	}
	hs := &http.Server{Handler: door}
	done := make(chan error, 1)
	go func() { done <- hs.Serve(ln) }()
	e.errf("allotment door: listening on %s\n", ln.Addr())
	select {
	case <-sigs:
		hs.Shutdown(context.Background())
		door.StopShadows()
		door.WaitShadows()
		door.Recorder.Close()
		return nil
	case err := <-done:
		door.StopShadows()
		door.WaitShadows()
		door.Recorder.Close()
		return e.allotFail(err)
	}
}
