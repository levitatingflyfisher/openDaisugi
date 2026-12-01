package cli

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/internal/room"
)

const roomUsage = `Usage: daisugi willow [OPTIONS] COMMAND [ARGS]...

  Willow BFT hash-graph CRDT rooms for multi-human and multi-model sync.

Commands:
  init    Create a local Willow CRDT room directory (idempotent).
  post    Append an immutable content-addressed event to a Willow room.
  sync    Sync a Willow room over Git, SSH, a shared directory, or HTTP.
  serve   Run a zero-dependency in-memory persistent HTTP JSON relay for one Willow room.
  view    Render a bounded room view (default <= 32 KiB) for humans or models.
  show    Print the complete verbatim text (or full JSON) of any room event/blob.
  status  Show Willow room digest, heads, event counts, and rejections.
  log     Print room events in deterministic causal order.
  invite  Build a copy-pasteable willow:// invite URI and 1-line join command.
  join    Join a Willow room from an invite URI, save its default remote, and sync.
  mcp     Run an opt-in stdio JSON-RPC 2.0 MCP server exposing 4 Willow room tools.
`

const roomInitUsage = `Usage: daisugi willow init [OPTIONS] NAME

  Create a local Willow CRDT room directory (idempotent).

Options:
  --root PATH   Rooms directory. Default: <data_dir>/rooms.
  --json        Machine-readable JSON output.
  -h, --help    Show this message and exit.
`

const roomPostUsage = `Usage: daisugi willow post [OPTIONS] NAME TEXT

  Append an immutable content-addressed event to a Willow room.

Options:
  --author ID        Author identifier (human or bot id). [required]
  --summary TEXT     One-line summary (1-240 chars). Auto-derived for human posts if omitted; required for bot_reply and system posts (or inline via <summary>...</summary>).
  --kind KIND        Event kind: human | bot_reply | system | lease.
  --reply-to ID      Parent event_id this message replies to (checked in before(u)).
  --model ID         Optional model identifier for bot replies.
  --root PATH        Rooms directory. Default: <data_dir>/rooms.
  --json             Machine-readable JSON output.
  -h, --help         Show this message and exit.
`

const roomSyncUsage = `Usage: daisugi willow sync [OPTIONS] NAME

  Sync a Willow room over Git, SSH, a shared directory, or HTTP.

Options:
  --git REMOTE            Sync via a Git remote URL or bare repo path.
  --ssh TARGET            Sync via SSH rsync target ([user@]host:/remote/path).
  --dir PATH              Sync via a shared local or mounted directory.
  --http URL              Sync via a self-hosted HTTP relay URL.
  --branch NAME           Git branch name for --git sync (default: main).
  --auth-token, --token   Optional Bearer auth secret for --http sync.
  --save / --no-save      Save the explicit transport as this room's default remote (default: --save).
  --root PATH             Rooms directory. Default: <data_dir>/rooms.
  --json                  Machine-readable JSON output.
  -h, --help              Show this message and exit.
`

const roomServeUsage = `Usage: daisugi willow serve [OPTIONS] NAME

  Run a zero-dependency in-memory persistent HTTP JSON relay for one Willow room.

Options:
  --bind ADDR             Bind address as host:port (default: 127.0.0.1:8097).
  --auth-token, --token   Optional Bearer auth secret required on /manifest, /sync, /status, /view, and /events.
  --root PATH             Rooms directory. Default: <data_dir>/rooms.
  -h, --help              Show this message and exit.
`

const roomViewUsage = `Usage: daisugi willow view [OPTIONS] NAME

  Render a bounded room view (default <= 32 KiB) for humans or models.

Options:
  --format FMT       Output format: md | json (default: md).
  --max-bytes INT    Strict UTF-8 byte ceiling for rendered view (default: 32768).
  --root PATH        Rooms directory. Default: <data_dir>/rooms.
  --json             Alias for --format json.
  -h, --help         Show this message and exit.
`

const roomShowUsage = `Usage: daisugi willow show [OPTIONS] NAME EVENT_ID

  Print the complete verbatim text (or full JSON) of any room event/blob.

Options:
  --root PATH   Rooms directory. Default: <data_dir>/rooms.
  --json        Print complete event JSON record.
  -h, --help    Show this message and exit.
`

const roomStatusUsage = `Usage: daisugi willow status [OPTIONS] NAME

  Show Willow room digest, heads, event counts, and rejections.

Options:
  --root PATH   Rooms directory. Default: <data_dir>/rooms.
  --json        Machine-readable JSON output.
  -h, --help    Show this message and exit.
`

const roomLogUsage = `Usage: daisugi willow log [OPTIONS] NAME

  Print room events in deterministic causal order.

Options:
  --limit INT   Show the newest N causal events (0 for all, default: 20).
  --root PATH   Rooms directory. Default: <data_dir>/rooms.
  --json        Machine-readable JSON output.
  -h, --help    Show this message and exit.
`

const roomInviteUsage = `Usage: daisugi willow invite [OPTIONS] NAME

  Build a copy-pasteable willow:// invite URI and 1-line join command.

Options:
  --git REMOTE            Git remote URL or bare repo path.
  --ssh TARGET            SSH rsync target ([user@]host:/remote/path).
  --dir PATH              Shared local or mounted directory.
  --http URL              Self-hosted HTTP relay URL.
  --branch NAME           Git branch name for --git invite (default: main).
  --auth-token, --token   Optional Bearer auth secret for --http invite.
  --show-token            Include the room's saved token.
  --root PATH             Rooms directory. Default: <data_dir>/rooms.
  --json                  Machine-readable JSON output.
  -h, --help              Show this message and exit.
`

const roomJoinUsage = `Usage: daisugi willow join [OPTIONS] URI

  Join a Willow room from an invite URI, save its default remote, and sync.

Options:
  --root PATH   Rooms directory. Default: <data_dir>/rooms.
  --json        Machine-readable JSON output.
  -h, --help    Show this message and exit.
`

const roomMCPUsage = `Usage: daisugi willow mcp [OPTIONS]

  Run an opt-in stdio JSON-RPC 2.0 MCP server exposing 4 Willow room tools.

Options:
  --room NAME   Optional default room name so MCP tool calls can omit 'room'.
  --root PATH   Rooms directory. Default: <data_dir>/rooms.
  -h, --help    Show this message and exit.
`

func (e *Env) roomGetenv(k string) string { return e.env[k] }

func (e *Env) echoRoomError(err error, jsonOutput bool) {
	var re *room.RoomError
	if errors.As(err, &re) {
		if jsonOutput {
			raw, _ := room.CanonicalJSON(re.ToErrorMap())
			e.errf("%s\n", raw)
			return
		}
		e.errf("error: %s\n", re.Msg)
		if re.Hint != "" {
			e.errf("hint: %s\n", re.Hint)
		}
		return
	}
	if jsonOutput {
		raw, _ := room.CanonicalJSON(map[string]any{"ok": false, "error": err.Error()})
		e.errf("%s\n", raw)
		return
	}
	e.errf("error: %v\n", err)
}

func (e *Env) roomCmd(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		e.out("%s", roomUsage)
		return nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "init":
		return e.roomInit(rest)
	case "post":
		return e.roomPost(rest)
	case "sync":
		return e.roomSync(rest)
	case "serve":
		return e.roomServe(rest)
	case "view":
		return e.roomView(rest)
	case "show":
		return e.roomShow(rest)
	case "status":
		return e.roomStatus(rest)
	case "log":
		return e.roomLog(rest)
	case "invite":
		return e.roomInvite(rest)
	case "join":
		return e.roomJoin(rest)
	case "mcp":
		return e.roomMCP(rest)
	}
	e.errf("Usage: daisugi willow [OPTIONS] COMMAND [ARGS]...\nTry 'daisugi willow --help' for help.\n\nError: No such command '%s'.\n", sub)
	return exit(2)
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

func (e *Env) roomInit(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomInitUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow init", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomInitUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow init", &usageError{"Missing argument 'NAME'."})
	}
	jsonOut := p.flag("--json")
	name := p.args[0]
	root := p.str("--root", "")
	rdir, err := room.InitRoom(name, root, nil, e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	rm, err := room.LoadRoom(rdir)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	pando := room.DetectPandoStatus("", e.roomGetenv, e.home)
	if !pando.PandoDetected {
		e.errf("%s\n", room.PandoMissingNotice)
	}
	info := map[string]any{
		"room_id":        rm.RoomID,
		"path":           rdir,
		"digest":         rm.Digest(),
		"events":         len(rm.Delivered),
		"summaries":      len(rm.Summaries),
		"heads":          rm.Heads(),
		"pando_detected": pando.PandoDetected,
		"pando_stores":   pando.PandoStores,
	}
	if jsonOut {
		raw, _ := room.CanonicalJSON(info)
		e.out("%s\n", raw)
		return nil
	}
	e.out("room: %s\n", rm.RoomID)
	e.out("path: %s\n", rdir)
	e.out("digest: %s\n", info["digest"])
	return nil
}

func (e *Env) roomPost(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomPostUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--author"}, value: true},
		{names: []string{"--summary"}, value: true},
		{names: []string{"--kind"}, value: true},
		{names: []string{"--reply-to"}, value: true},
		{names: []string{"--model"}, value: true},
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 2)
	if err != nil {
		return e.usage("willow post", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomPostUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow post", &usageError{"Missing argument 'NAME'."})
	}
	if len(p.args) < 2 {
		return e.usage("willow post", &usageError{"Missing argument 'TEXT'."})
	}
	author := p.str("--author", "")
	if author == "" {
		return e.usage("willow post", &usageError{"Missing option '--author'."})
	}
	jsonOut := p.flag("--json")
	name, text := p.args[0], p.args[1]
	rdir, err := room.RoomDir(name, p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	ev, err := room.PostEvent(rdir, room.PostEventOptions{
		Author:     author,
		Text:       text,
		Summary:    p.str("--summary", ""),
		HasSummary: p.has("--summary"),
		Kind:       p.str("--kind", "human"),
		ReplyTo:    p.str("--reply-to", ""),
		Model:      p.str("--model", ""),
	})
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	if jsonOut {
		raw, _ := room.CanonicalJSON(ev.ToMap())
		e.out("%s\n", raw)
		return nil
	}
	e.out("%s  %s  %s\n", ev.EventID, ev.Author, ev.Kind)
	return nil
}

func (e *Env) roomSync(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomSyncUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--git"}, value: true},
		{names: []string{"--ssh"}, value: true},
		{names: []string{"--dir"}, value: true},
		{names: []string{"--http"}, value: true},
		{names: []string{"--branch"}, value: true},
		{names: []string{"--auth-token", "--token"}, value: true},
		{names: []string{"--save"}, neg: "--no-save"},
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow sync", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomSyncUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow sync", &usageError{"Missing argument 'NAME'."})
	}
	chosen := 0
	for _, k := range []string{"--git", "--ssh", "--dir", "--http"} {
		if p.has(k) {
			chosen++
		}
	}
	if chosen > 1 {
		e.errf("error: pass at most one transport: --git, --ssh, --dir, or --http\n")
		return exit(2)
	}

	jsonOut := p.flag("--json")
	saveRemote := true
	if p.flagSet("--save") {
		saveRemote = p.flag("--save")
	}
	authToken := p.str("--auth-token", "")
	hasAuthToken := p.has("--auth-token")

	name := p.args[0]
	rdir, err := room.RoomDir(name, p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(1)
	}

	var res room.SyncResult
	if chosen == 0 {
		saved, rerr := room.ReadRoomRemote(rdir)
		if rerr != nil {
			e.echoRoomError(rerr, jsonOut)
			return exit(1)
		}
		if saved == nil {
			e.errf("error: no saved remote in room.json; pass one of --git, --ssh, --dir, or --http\n")
			return exit(2)
		}
		eff := *saved
		if hasAuthToken && eff.Transport == "http" {
			eff.AuthToken = authToken
		}
		res, err = room.SyncWithRemote(rdir, eff, 15*time.Second)
	} else {
		switch {
		case p.has("--git"):
			gitRemote := p.str("--git", "")
			branch := p.str("--branch", "main")
			res, err = room.SyncGit(rdir, gitRemote, branch, 4)
			if err == nil && saveRemote {
				_, err = room.SaveRoomRemote(rdir, "git", gitRemote, branch, "")
			}
		case p.has("--ssh"):
			sshTarget := p.str("--ssh", "")
			res, err = room.SyncSSH(rdir, sshTarget)
			if err == nil && saveRemote {
				_, err = room.SaveRoomRemote(rdir, "ssh", sshTarget, "", "")
			}
		case p.has("--dir"):
			dirTarget := p.str("--dir", "")
			res, err = room.SyncDir(rdir, dirTarget)
			if err == nil && saveRemote {
				_, err = room.SaveRoomRemote(rdir, "dir", dirTarget, "", "")
			}
		case p.has("--http"):
			httpURL := p.str("--http", "")
			res, err = room.SyncHTTP(rdir, httpURL, authToken, 15*time.Second)
			if err == nil && saveRemote {
				_, err = room.SaveRoomRemote(rdir, "http", httpURL, "", authToken)
			}
		}
	}
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(1)
	}

	if jsonOut {
		raw, _ := room.CanonicalJSON(res)
		e.out("%s\n", raw)
		return nil
	}
	shortDigest := res.Digest
	if len(shortDigest) > 16 {
		shortDigest = shortDigest[:16]
	}
	e.out("room: %s (%s) pulled=%de/%ds pushed=%de/%ds rejected=%de/%ds digest=%s\n",
		res.RoomID, res.Transport,
		res.PulledEvents, res.PulledSummaries,
		res.PushedEvents, res.PushedSummaries,
		res.RejectedEvents, res.RejectedSummaries,
		shortDigest)
	return nil
}

func (e *Env) roomServe(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomServeUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--bind"}, value: true},
		{names: []string{"--auth-token", "--token"}, value: true},
		{names: []string{"--root"}, value: true},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow serve", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomServeUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow serve", &usageError{"Missing argument 'NAME'."})
	}
	name := p.args[0]
	rdir, err := room.RoomDir(name, p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, false)
		return exit(2)
	}
	bind := p.str("--bind", room.DefaultHTTPBind)
	token := p.str("--auth-token", "")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	err = room.ServeHTTP(ctx, rdir, bind, token, func(roomID, addr string) {
		e.out("serving room %s on http://%s\n", roomID, addr)
	})
	if err != nil {
		e.echoRoomError(err, false)
		return exit(2)
	}
	return nil
}

func (e *Env) roomView(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomViewUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--format"}, value: true},
		{names: []string{"--max-bytes"}, value: true},
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow view", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomViewUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow view", &usageError{"Missing argument 'NAME'."})
	}
	selected := p.str("--format", "md")
	if p.flag("--json") {
		selected = "json"
	}
	if selected != "md" && selected != "json" {
		e.errf("error: --format must be 'md' or 'json', got %q\n", selected)
		return exit(2)
	}
	maxBytes := room.DefaultMaxViewBytes
	if p.has("--max-bytes") {
		parsed, perr := strconv.Atoi(p.str("--max-bytes", ""))
		if perr != nil {
			e.errf("error: invalid --max-bytes %q\n", p.str("--max-bytes", ""))
			return exit(2)
		}
		maxBytes = parsed
	}
	rdir, err := room.RoomDir(p.args[0], p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, selected == "json")
		return exit(2)
	}
	rm, err := room.LoadRoom(rdir)
	if err != nil {
		e.echoRoomError(err, selected == "json")
		return exit(2)
	}
	if selected == "json" {
		view, verr := rm.RenderView(maxBytes)
		if verr != nil {
			e.echoRoomError(verr, true)
			return exit(2)
		}
		raw, _ := room.CanonicalJSON(view)
		e.out("%s", raw)
		return nil
	}
	md, verr := rm.RenderMarkdown(maxBytes)
	if verr != nil {
		e.echoRoomError(verr, false)
		return exit(2)
	}
	e.out("%s", md)
	return nil
}

func (e *Env) roomShow(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomShowUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 2)
	if err != nil {
		return e.usage("willow show", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomShowUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow show", &usageError{"Missing argument 'NAME'."})
	}
	if len(p.args) < 2 {
		return e.usage("willow show", &usageError{"Missing argument 'EVENT_ID'."})
	}
	jsonOut := p.flag("--json")
	rdir, err := room.RoomDir(p.args[0], p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	rm, err := room.LoadRoom(rdir)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	ev, err := rm.GetEvent(p.args[1])
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	if jsonOut {
		raw, _ := room.CanonicalJSON(ev.ToMap())
		e.out("%s\n", raw)
		return nil
	}
	text := ""
	if t, ok := ev.Payload["text"]; ok && t != nil {
		text = fmt.Sprint(t)
	}
	if strings.HasSuffix(text, "\n") {
		e.out("%s", text)
	} else {
		e.out("%s\n", text)
	}
	return nil
}

func (e *Env) roomStatus(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomStatusUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow status", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomStatusUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow status", &usageError{"Missing argument 'NAME'."})
	}
	jsonOut := p.flag("--json")
	rdir, err := room.RoomDir(p.args[0], p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	rm, err := room.LoadRoom(rdir)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	// A refused remote is no reason to keep the room shut.
	savedRemote, remoteErr := room.ReadRoomRemote(rdir)
	pando := room.DetectPandoStatus("", e.roomGetenv, e.home)
	if !pando.PandoDetected {
		e.errf("%s\n", room.PandoMissingNotice)
	}
	heads := rm.Heads()
	info := map[string]any{
		"room_id":        rm.RoomID,
		"path":           rdir,
		"digest":         rm.Digest(),
		"events":         len(rm.Delivered),
		"summaries":      len(rm.Summaries),
		"heads":          heads,
		"quarantined":    len(rm.Quarantine),
		"rejected":       len(rm.Rejected) + len(rm.RejectedSummaries),
		"pando_detected": pando.PandoDetected,
		"pando_stores":   pando.PandoStores,
	}
	if savedRemote != nil {
		safeRemote := map[string]any{
			"transport": savedRemote.Transport,
			"target":    room.HideURLSecrets(savedRemote.Target),
		}
		if savedRemote.Branch != "" {
			safeRemote["branch"] = savedRemote.Branch
		}
		if savedRemote.AuthToken != "" {
			safeRemote["auth_token_configured"] = true
		}
		info["remote"] = safeRemote
	}
	if remoteErr != nil {
		info["remote_error"] = remoteErr.Error()
	}
	if jsonOut {
		raw, _ := room.CanonicalJSON(info)
		e.out("%s\n", raw)
		return nil
	}
	headsDisplay := "(none)"
	if len(heads) > 0 {
		headsDisplay = strings.Join(heads, ", ")
	}
	e.out("room: %s\n", rm.RoomID)
	e.out("path: %s\n", rdir)
	e.out("digest: %s\n", info["digest"])
	e.out("events: %d\n", len(rm.Delivered))
	e.out("summaries: %d\n", len(rm.Summaries))
	e.out("heads: %s\n", headsDisplay)
	e.out("quarantined: %d\n", len(rm.Quarantine))
	e.out("rejected: %d\n", len(rm.Rejected)+len(rm.RejectedSummaries))
	if savedRemote != nil {
		e.out("remote: %s %s\n", savedRemote.Transport, room.HideURLSecrets(savedRemote.Target))
	}
	if remoteErr != nil {
		e.out("remote: %s\n", remoteErr)
	}
	return nil
}

func (e *Env) roomLog(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomLogUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--limit"}, value: true},
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow log", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomLogUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow log", &usageError{"Missing argument 'NAME'."})
	}
	limit := 20
	if p.has("--limit") {
		parsed, perr := strconv.Atoi(p.str("--limit", ""))
		if perr != nil {
			e.errf("error: invalid --limit %q\n", p.str("--limit", ""))
			return exit(2)
		}
		limit = parsed
	}
	if limit < 0 {
		e.errf("error: --limit must be >= 0\n")
		return exit(2)
	}
	jsonOut := p.flag("--json")
	rdir, err := room.RoomDir(p.args[0], p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	rm, err := room.LoadRoom(rdir)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	events := rm.OrderedEvents()
	if limit > 0 && len(events) > limit {
		events = events[len(events)-limit:]
	}
	if jsonOut {
		list := make([]map[string]any, 0, len(events))
		for _, ev := range events {
			list = append(list, ev.ToMap())
		}
		raw, _ := room.CanonicalJSON(list)
		e.out("%s\n", raw)
		return nil
	}
	for _, ev := range events {
		rawText := ""
		if t, ok := ev.Payload["text"]; ok && t != nil {
			rawText = fmt.Sprint(t)
		}
		summary := ""
		if s, ok := ev.Payload["summary"]; ok && s != nil {
			summary = strings.TrimSpace(fmt.Sprint(s))
		}
		var display string
		if len(rawText) > room.BlobInlineThresholdBytes && summary != "" {
			display = fmt.Sprintf("%s [blob: %d bytes]", summary, len(rawText))
		} else {
			normalized := strings.ReplaceAll(strings.ReplaceAll(rawText, "\r\n", "\n"), "\r", "\n")
			normalized = strings.TrimSuffix(normalized, "\n")
			display = strings.Join(strings.Split(normalized, "\n"), " ")
			if display == "" {
				display = summary
			}
		}
		var extra strings.Builder
		if m, ok := ev.Payload["model"]; ok && m != nil && fmt.Sprint(m) != "" {
			extra.WriteString(" model=")
			extra.WriteString(fmt.Sprint(m))
		}
		if rt, ok := ev.Payload["reply_to"]; ok && rt != nil && fmt.Sprint(rt) != "" {
			rs := fmt.Sprint(rt)
			if len(rs) > 8 {
				rs = rs[:8]
			}
			extra.WriteString(" reply_to=")
			extra.WriteString(rs)
		}
		shortID := ev.EventID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		e.out("%s  %s  %s%s  %s\n", shortID, ev.Author, ev.Kind, extra.String(), display)
	}
	return nil
}

func (e *Env) roomInvite(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomInviteUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--git"}, value: true},
		{names: []string{"--ssh"}, value: true},
		{names: []string{"--dir"}, value: true},
		{names: []string{"--http"}, value: true},
		{names: []string{"--branch"}, value: true},
		{names: []string{"--auth-token", "--token"}, value: true},
		{names: []string{"--show-token"}},
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow invite", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomInviteUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow invite", &usageError{"Missing argument 'NAME'."})
	}
	chosen := 0
	for _, k := range []string{"--git", "--ssh", "--dir", "--http"} {
		if p.has(k) {
			chosen++
		}
	}
	if chosen > 1 {
		e.errf("error: pass at most one transport: --git, --ssh, --dir, or --http\n")
		return exit(2)
	}

	jsonOut := p.flag("--json")
	rid, err := room.ValidateRoomName(p.args[0])
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}

	var transport, target, effBranch, effToken string
	tokenLeftOut := false
	authToken := p.str("--auth-token", "")
	hasAuthToken := p.has("--auth-token")

	if chosen == 0 {
		rdir, rerr := room.RoomDir(rid, p.str("--root", ""), e.roomGetenv, e.home)
		if rerr != nil {
			e.echoRoomError(rerr, jsonOut)
			return exit(2)
		}
		saved, rerr := room.ReadRoomRemote(rdir)
		if rerr != nil {
			e.echoRoomError(rerr, jsonOut)
			return exit(2)
		}
		if saved == nil {
			e.errf("error: no saved remote in room.json; pass one of --git, --ssh, --dir, or --http\n")
			return exit(2)
		}
		transport = saved.Transport
		target = saved.Target
		effBranch = saved.Branch
		if hasAuthToken {
			effToken = authToken
		} else {
			effToken = saved.AuthToken
		}
		if !p.flag("--show-token") && !hasAuthToken && effToken != "" {
			tokenLeftOut, effToken = true, ""
		}
	} else {
		switch {
		case p.has("--git"):
			transport = "git"
			target = p.str("--git", "")
			effBranch = p.str("--branch", "main")
		case p.has("--ssh"):
			transport = "ssh"
			target = p.str("--ssh", "")
		case p.has("--dir"):
			transport = "dir"
			target = p.str("--dir", "")
		case p.has("--http"):
			transport = "http"
			target = p.str("--http", "")
			effToken = authToken
		}
	}

	uri, err := room.BuildInviteURI(rid, transport, target, effBranch, effToken)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	command := fmt.Sprintf("daisugi willow join %q", uri)
	publicTarget := room.HideURLSecrets(target)
	info := map[string]any{
		"room_id":   rid,
		"transport": transport,
		"target":    publicTarget,
		"uri":       uri,
		"command":   command,
	}
	if transport == "git" && effBranch != "" {
		info["branch"] = effBranch
	}
	var leftOut []string
	if tokenLeftOut {
		leftOut = append(leftOut, "token")
		e.errf("%s\n", room.InviteTokenNote)
	}
	if publicTarget != target {
		leftOut = append(leftOut, "login")
		e.errf("%s\n", room.InviteLoginNote)
	}
	if leftOut != nil {
		info["left_out"] = leftOut
	}
	if jsonOut {
		raw, _ := room.CanonicalJSON(info)
		e.out("%s\n", raw)
		return nil
	}
	e.out("uri: %s\n", uri)
	e.out("join: %s\n", command)
	return nil
}

func (e *Env) roomJoin(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomJoinUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--root"}, value: true},
		{names: []string{"--json"}},
		{names: []string{"-h"}},
	}, 1)
	if err != nil {
		return e.usage("willow join", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomJoinUsage)
		return nil
	}
	if len(p.args) < 1 {
		return e.usage("willow join", &usageError{"Missing argument 'URI'."})
	}
	jsonOut := p.flag("--json")
	rdir, res, rm, err := room.JoinRoom(p.args[0], p.str("--root", ""), 15*time.Second, e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, jsonOut)
		return exit(2)
	}
	pando := room.DetectPandoStatus("", e.roomGetenv, e.home)
	if !pando.PandoDetected {
		e.errf("%s\n", room.PandoMissingNotice)
	}
	latest := rm.LatestSummary()
	var latestVal any
	if latest != "" {
		latestVal = latest
	}
	digest := rm.Digest()
	info := map[string]any{
		"room_id": rm.RoomID,
		"path":    rdir,
		"sync":    res,
		"status": map[string]any{
			"digest":      digest,
			"events":      len(rm.Delivered),
			"summaries":   len(rm.Summaries),
			"heads":       rm.Heads(),
			"quarantined": len(rm.Quarantine),
			"rejected":    len(rm.Rejected) + len(rm.RejectedSummaries),
		},
		"latest_summary": latestVal,
		"pando_detected": pando.PandoDetected,
		"pando_stores":   pando.PandoStores,
	}
	if jsonOut {
		raw, _ := room.CanonicalJSON(info)
		e.out("%s\n", raw)
		return nil
	}
	e.out("joined: %s (%s)\n", rm.RoomID, res.Transport)
	e.out("path: %s\n", rdir)
	e.out("synced: pulled=%de/%ds pushed=%de/%ds\n",
		res.PulledEvents, res.PulledSummaries, res.PushedEvents, res.PushedSummaries)
	e.out("digest: %s\n", digest)
	e.out("events: %d  summaries: %d\n", len(rm.Delivered), len(rm.Summaries))
	if latest != "" {
		e.out("latest: %s\n", latest)
	}
	return nil
}

func (e *Env) roomMCP(args []string) error {
	if hasHelpFlag(args) {
		e.out("%s", roomMCPUsage)
		return nil
	}
	p, err := parseArgs(args, []opt{
		{names: []string{"--room"}, value: true},
		{names: []string{"--root"}, value: true},
		{names: []string{"-h"}},
	}, 0)
	if err != nil {
		return e.usage("willow mcp", err)
	}
	if p.help || p.flag("-h") {
		e.out("%s", roomMCPUsage)
		return nil
	}
	var defaultRoom string
	if p.has("--room") {
		valid, verr := room.ValidateRoomName(p.str("--room", ""))
		if verr != nil {
			e.echoRoomError(verr, false)
			return exit(2)
		}
		defaultRoom = valid
	}
	srv, err := room.NewMCPServer(defaultRoom, p.str("--root", ""), e.roomGetenv, e.home)
	if err != nil {
		e.echoRoomError(err, false)
		return exit(2)
	}
	if err := srv.Serve(e.Stdin, e.Stdout, e.Stderr); err != nil {
		e.echoRoomError(err, false)
		return exit(2)
	}
	return nil
}
