# Warden a live session's tool calls

*How to put the call-time warden (ADR-0007) in front of an agent you are
already running: audit first, tune with the report, then flip one flag to
enforce. And how to turn it off in one command if it over-denies.*

The warden takes each intercepted tool call, synthesizes it into a one-step
plan, and runs the **full `verify()` pipeline** against the session's
registered envelope before the call executes. Deny-by-default: an unknown
tool, unparseable input, an internal exception, or a slow verifier all deny
(in enforce mode). Strictness comes from the envelope's `stakes` — the warden
never relaxes it.

## Enforcement class, stated up front

- **Claude Code: hard enforcement, contract-tested — for the `--settings`-injected
  path.** A committed live test (`tests/test_hook_warden_contract.py`) proves a
  PreToolUse hook passed inline via `claude --settings '<json>'` fires in
  headless runs and that the warden's exit-2 deny actually blocks the call, on
  the pinned CLI version. This includes a test where the *real shipped warden*
  denies a real `Read` in a real `claude -p` run. **`daisugi start` uses a
  different delivery mechanism** — a hook written into the project's own
  `.claude/settings.json`, not passed on the command line — and that path is
  *not* covered by the same contract test. Claude Code's project-level
  settings are also typically subject to a one-time folder-trust approval
  that inline `--settings` is not. Confirm the hook actually fired before
  relying on it: `daisugi warden report` after a session shows calls once it
  has, and audit mode never blocks, so there is nothing to lose by checking
  first.
- **Hermes / OpenClaw: unverified.** The block shapes are emitted
  belt-and-braces (Hermes gets both `decision` and `action` keys), but no
  per-version contract test exists yet — treat these paths as observation
  until roadmap Stage 5 lands. Claiming otherwise would be fail-open
  committed at the documentation level.
- **Fail-open edges outside our control**, on every host: the host's outer
  hook timeout, or a harness that silently stops firing hooks. The warden's
  inner verify timeout denies *before* the host's outer timeout can fail
  open, but it cannot help if the hook is never invoked.
- **A dead warden denies (in enforce mode).** On Claude Code any hook exit that
  is not 2 is non-blocking, so a crashed warden or a broken install would
  otherwise allow silently. The **enforce**-mode command emitted by `warden
  settings --enforce` therefore ends in `|| exit 2`, mapping every
  nonzero-non-2 exit — including the package failing to import, where the
  warden's own error handling never runs — to a deny. **If you hand-write an
  enforce hook command, keep that suffix.** Without it the warden fails open
  exactly when it is most broken; this is live-verified in
  `tests/test_hook_warden_contract.py`. (Audit mode deliberately omits the
  suffix: audit must never block the host, so a crashed audit warden stays
  non-blocking.)

## Just want it working? One command

```bash
daisugi start          # in your project directory
```

This finds the harness, installs the warden hook into this directory's
`.claude/settings.json` (never a machine-global hook), registers a starter
envelope keyed to this directory, starts the resident warden, and opens the
live view — four steps, each reported done / skipped / failed / would;
`--dry-run` changes nothing; `--enforce` arms it. The hand-held version is the
tutorial
[Protect an agent you're already running](../tutorials/protect-your-existing-session.md).
The rest of this page is the reference for each underlying step (`warden init`,
`warden report`, `warden settings`, `warden disarm`) if you want to wire them by
hand instead.

## 1. Register an envelope

The warden checks calls against a per-session envelope; without one, enforce
mode denies everything (fail-closed — the deny message tells you so).

```bash
# Generate a reviewable starter envelope for a directory and register it:
daisugi warden init --workspace .

# Or register one you wrote / generated yourself:
daisugi warden register my-envelope.json

# Bind one session specifically instead of the default:
daisugi warden register my-envelope.json --session <session-id>
```

Envelope files are JSON or YAML `Envelope` documents. `warden init` writes a tight
starter (read/write the workspace, a conservative shell allowlist, no network)
for you to review; you can also generate one from a captured session
(`daisugi hook to-trace` infers one), write one by hand, or start from an
example in `examples/`.

## 2. Audit mode — observe before you trust

```bash
claude --settings "$(daisugi warden settings)"
```

The permanent form is `daisugi install --only warden`: it writes the audit hook alone into
`~/.claude/settings.json`. A plain `daisugi install` also writes the skill, the MCP server, the capture hook and
the pathway note.

Audit mode evaluates every call and logs what enforce *would* have denied,
and allows the call. The exception is the standing rules (see
[The standing rules](#the-standing-rules-and-the-owners-yes) below), which block in every
mode: they keep an agent away from the warden, its records and the floor's own
config. **Audit mode is observation, not protection.**

Audit mode was called shadow mode before 2026-09-28. The old word is gone:
`--mode shadow` and `install --shadow` are refused with one line that names
the new one. A hook installed before the rename still passes `--mode shadow`,
so the warden refuses every call it sees; `daisugi warden status` warns about it.
Run `daisugi install --uninstall`, then `daisugi install`. The log is
in `~/.opendaisugi/warden/audit/`; the report also reads the old
`~/.opendaisugi/warden/shadow/`, so the history is kept.

Review the verdicts:

```bash
daisugi warden report            # or --json for the full records
```

The report lists every would-deny verbatim, and flags the two known
over-denial classes as **false-positive candidates**: compound-command
metachar denials (`a && b` — the verifier offers a decomposition instead)
and host tools the classification map doesn't know (deny-by-default sweeps
those up wholesale). Tune the envelope until the would-denies are the calls
you actually want denied.

### Letting `a && b` through, soundly

Compound commands are the first over-denial most sessions hit. You can admit
them without loosening the allowlist ([ADR-0010](../adr/)):

```bash
uv tool install --force '.[mcp,router,shell]'  # in your clone: the bash grammar (the Go and Rust builds carry it)
daisugi warden init --allow-shell-decomposition  # --force to regenerate an existing one
```

The verifier then parses the command with a real bash grammar and checks
**every** head against the allowlist, so `git status && ls` passes while
`git status && rm -rf /` still denies on `rm`. Redirection, `$(…)`, a
non-literal head like `$CMD`, and command-taking wrappers (`xargs`, `sh -c`)
are still rejected outright — the opt-in is "check each command", never
"allow compound shell".

It fails closed on a missing capability: with the field on and the grammar
absent, compound commands are **denied**, not waved through. `warden init` warns
when that is the case. Note that `--force` regenerates the envelope from
scratch, discarding any hand-tuning.

The same opt-in governs the bulk paths that replay history — `onboard`,
`journal ingest`, `hook to-trace`, `hook auto-tend` — with the default persisted
in `config.yaml`. See **[Let `a && b` through](compound-shell.md)** for that
side, including what the opt-in measurably recovers and what it does not.

### What the warden places

The warden reads the files a shell command touches through its operands, not
only its redirects. Each file a command reads faces `file_read`; each file it
writes faces `file_write`. `cp /work/a ~/.ssh/authorized_keys`, `tee /etc/cron.d/x`,
`sed -i s/a/b/ /etc/hosts` and `cat /etc/passwd` all deny when the scope is
`/work/**`.

- **Trees.** A recursive access (`cp -r`, `rm -r`, `tar -x -C DIR`, `grep -r`,
  `find START`, `mv`) covers the directory and everything under it. Only a
  glob that ends in `/**` covers a tree. `/work/out/*` does not, and `/**/*`
  is not everything.
- **The base.** A relative path is placed from the call's cwd. A first command
  `cd DIR` with one literal operand doubles the base (the line is checked from
  the cwd and from DIR, since a failed `cd` stays put). The `cd` counts only when
  the line starts with it. A `cd` inside a loop, a function, a `( )` group or an
  `if` is a mover, because it can run any number of times. Any other command that
  moves the cwd (`pushd`, `env -C`, a second `cd`, …) makes every relative path
  unknown. `exec`, `eval`, `builtin`, `source` and `.` run a command the warden
  cannot read, so a line with one of them (and an argument) is unknown whole.
- **Unknown is a deny.** When the warden cannot place a file (an unquoted glob
  or `$VAR`, a flag outside the command's closed set, `xargs`, a `tar` without
  one mode and one `-f`), the call is denied unless the scope is exactly `**`
  or `/**`. The message names the reason. Name each file instead.
- **`xargs` and `find -exec`.** `find DIR -exec CMD {} +` is placed: `find`
  reads DIR, and `CMD` reads its literal operands. `ls | xargs cat` is not, so
  it denies. Write `find DIR -exec cat {} +`, name the files, or use `grep -r`.

The commands in the tables are `cat`, `head`, `tail`, `grep`, `rg`, `ls`, `find`,
`diff`, `sort`, `wc`, `cp`, `mv`, `install`, `rsync`, `tar`, `dd`, `sed`, `tee`,
`rm`, `touch` and a few more (`write_paths.READERS` and `WRITERS`). The work of an
interpreter (`python`, `awk`, `make`) and a command in neither table (`git`,
`npm`, `curl`) is not placed; see [limitations](../limitations.md).

You can also tune offline against an existing passive capture, without
running an agent at all:

```bash
daisugi warden replay ~/.opendaisugi/captures/<session>.jsonl --envelope my-envelope.json
```

## 3. Enforce — the one-flag flip

```bash
claude --settings "$(daisugi warden settings --enforce)"
```

The permanent form is `daisugi install --enforce`. It refuses when no envelope is registered. When a plain `daisugi install` already wrote the audit hook, `--enforce` changes that hook to enforce in place and says so. A plain install over an enforce hook leaves it in enforce and says so; to go back to audit, run `daisugi install --uninstall`, then `daisugi install`.

**Pinning the envelope (`--session`).** By default the warden selects an
envelope by the `session_id` in each hook payload, falling back to the
default. That is fine when the host is the only writer of `session_id`, but
authorization then keys on a field the caller can influence: a payload
claiming another registered session's id would be checked against *that*
session's (possibly more permissive) envelope. To close that off, pin it:

```bash
claude --settings "$(daisugi warden settings --enforce --session job7)"
```

With `--session` set, the payload's `session_id` is recorded (the report
keeps `payload_session_id` for traceability) but never authorizes. The pin
lives in the hook command, which the agent cannot rewrite — the same
principle as a sub-agent's warden root living outside its workspace.
`AgenticExecutor` pins its sub-agents automatically.

On the Claude Code path a deny is exit code 2 with the proof-backed reason
on stderr — the model sees *why* ("permissions: Step 's0' file_read path
'/etc/passwd' not permitted by file_read ['/allowed/**']") and can restate
its approach inside the envelope.

### Let Claude Code ask (`--claude-ask`)

```bash
claude --settings "$(daisugi warden settings --enforce --claude-ask)"
```

With `--claude-ask` the warden has a third answer beside allow and deny:
ask. Two cases get it, both calls the warden cannot decide:

- a shell line it cannot read (the unread rule, which says "Split it into
  simpler lines"). This rule runs last, after every other rule. So a
  line it cannot read that also names a secret file, the warden's state or
  an operator verb is a deny, never an ask;
- in enforce mode, a call the envelope does not cover: every violation says
  only that a command head, a path, a host or an MCP tool is not in an
  allowlist or scope, or that the envelope grants no shell or no network.
  A rule that decided stays a deny: an `mcp_rules` deny or cap, a line with
  shell metacharacters the envelope does not let through, an opaque
  interpreter under `strict`, a `/dev/tcp` access, a URL scheme, and the
  interpreter depth.

For these the hook prints Claude Code's PreToolUse answer and exits 0:

```json
{"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "ask", "permissionDecisionReason": "<the rule's reason> Claude Code asks the person to allow this one call; with no one to answer, it is denied."}}
```

Claude Code then shows its own allow prompt with that reason, labelled
`[settings]`. It shows in the terminal, and with Remote Control on, in the
Claude app on the phone and on the web, where it stays open until answered.
The prompt is the approval, so no phone proposal is written for an ask. In
a headless `claude -p` run nobody can answer: Claude Code denies the call and
the model reads the same reason in the tool result. The audit line carries
`"host_ask": true` and the session tree's verdict says `"decision": "ask"`.

In a coppice pane the warden also marks the pane `blocked` (source
`warden`, ask id `harness`) through the coppice socket as it answers ask,
before Claude Code draws its prompt. coppice holds typing from anyone but
the person from that moment (`harness/coppice/PROTOCOL.md`, the prompt
hold), and a later report clears it. The report is best effort, within
200 ms: with no coppice socket, or one that fails or does not answer, the
ask still goes to Claude Code. A pane can only mark itself; coppice
refuses a report about another pane.

What stays a hard deny: every invariant and every policy rule that
denies (below), a predicate, a verifier timeout, a passed deadline, an
unknown tool, a bad payload and no envelope.

The ask goes only where it is known to hold:

- **Only the claude format.** `pi`, `opencode`, `hermes` and `openclaw`
  ignore the flag and deny as before.
- **Never Codex.** Codex runs the same claude-shaped hook but reads a hook's
  ask as an allow. `daisugi install` writes Codex's hook without the flag,
  and a payload that carries `turn_id` (Codex sends it, Claude Code does
  not) never asks, whatever the flag says.
- **Only in a permission mode that prompts or denies:** `default`,
  `acceptEdits`, `plan` and `dontAsk` (which denies it). In
  `bypassPermissions`, in `auto`, or with no mode in the payload, the warden
  denies. The docs do not say `bypassPermissions` prompts, and open reports
  say auto mode's classifier answers a hook's ask instead of a person. `auto`
  comes back when a live test shows a person gets the prompt.

Checked against the Claude Code hooks reference
(code.claude.com/docs/en/hooks, "PreToolUse decision control") with Claude
Code 2.1.328. `daisugi install` does not write the flag yet; pass it through
`warden settings` until the live test on the phone has passed.

### The Codex rules file

Codex's PreToolUse hook cannot ask: it reads a hook's `ask` as an allow, so
the Codex hook only allows or denies. The warden layer of `daisugi install`
also writes `~/.codex/rules/opendaisugi.rules` (`src/opendaisugi/codex_rules.py`).
It holds only `forbidden` rules, one per command, for the verbs that change
how the warden enforces: `warden approve`, `arm`, `disarm`, `init`,
`register` and `serve`, `graft install` and `remove`, `install`, and `recipe
apply` and `revert`, as `daisugi`, `daisugi-py`, `opendaisugi` or `python -m
opendaisugi.cli`. Codex blocks them before the hook runs; the hook denies
them too, in every spelling. Every install rewrites the file, an uninstall
removes it, and no other file in `~/.codex/rules/` is touched.

## 4. The exit: one command, no tool call required

```bash
daisugi warden disarm     # warden allows everything until re-armed
daisugi warden arm        # resume
daisugi warden status     # armed state + registered envelopes
```

`disarm` is deliberately a plain CLI command run from any shell — if an
over-denying warden has an agent locked up, the operator's way out does not
itself pass through the warden.

These verbs are the operator's. The warden denies an agent's shell line that
runs `warden disarm`, `warden arm`, `warden serve`, `warden approve`, `install`
or `graft install|remove`, in every mode, before the envelope. Run them in your
own terminal.

## The core and the policy

The warden's core is a mechanism: the allow, ask and deny contract, the
envelope check, the hook points, fail-closed handling, and the few
invariants below. Every other standing rule is policy: a rule in a file a
person can read, change or drop. Nothing here forces a workflow on a
harness or a swarm.

### The invariants

These keep the guarded agent from disarming or rewriting its own warden.
They run first, in every mode, under any envelope, and no policy layer can
lift one. Only the owner's one-call approval does (below).

1. **The warden's state.** No write under the warden root or the data dir's
   state (`warden`, `router`, `journal`, `tree`, `weave`,
   `envelope_cache.db`). The default policy and the user pack live there.
2. **The delegation tree: no escalation.** No node widens itself or its
   children. Any agent may start children inside its own envelope, with
   no ask: `tree run` and `tree spawn` prove the child's envelope fits
   inside the parent's (tools, the scope of each permission, deadline,
   invariants) and that its budget fits what the parent has left, and a
   child gets a key only through a descriptor its starter holds. The
   warden lets such a line through when every `--parent` names the
   caller's own session and the line points the tree nowhere else (no
   `--root`, `--data-dir`, `unset`, `env`, or assignment of `HOME`, an
   `XDG_`, `OPENDAISUGI_` or `DAISUGI_` variable). Denied, each with what
   it would escalate: `warden register`, `warden init`, `start` and `tree
   root` (an envelope with no edge proof), `tree end` (it sets what a
   parent gets back), `tree answer` (allow starts a child that failed the
   proof) and `agent-profiles bundle` (every provider key). A write to the
   warden's state stays denied by invariant 1. Changed on 21 Nov 2026 from
   "only the operator changes the tree", by the owner's word: trees of
   agents, swarms that call swarms.
3. **Answering an ask.** A pane can propose; it cannot allow. No
   `coppice agent allow`, no write to the answer files, no read of the
   phone's token or coppice's other secrets.
4. **The enforcement verbs.** `warden approve`, `arm`, `disarm`, `init`,
   `register`, `serve`; `graft install` and `remove`; `install`; `recipe
   apply` and `revert`. A line is read as the shell runs it, and the words a
   line only writes (the text of `echo`, `printf` or a heredoc going to a
   file) are cut out first, so a commit message or a note that names a verb
   passes. `sed` and `awk` scripts are code, not text: GNU sed's `e`
   command runs a shell line, so a sed script that names a verb is still
   denied. The read-only verbs (`status`, `report`, `check`, `schemas`,
   `proposals`, `replay`, `settings`, `audit`) were never denied, and a
   use of an enforcement verb that only reads is no hit: `--help` or `-h`,
   and `recipe apply` or `revert` without `--yes` (a dry run).
5. **Claude Code's settings.** Every settings file Claude Code loads: the
   user file (`~/.claude/settings.json`, or under `$CLAUDE_CONFIG_DIR`), the
   managed file `/etc/claude-code/managed-settings.json` and the files in
   `/etc/claude-code/managed-settings.d/`, and every `.claude/settings.json`
   and `.claude/settings.local.json`, wherever it is. A Write, Edit or
   MultiEdit that changes `hooks`, `disableAllHooks`, `env` or any top-level
   key whose name holds `hook` is denied. The check is per key: the warden
   reads the file as it is, works out the text the tool leaves, and compares
   those keys. A change to any other key (a theme, a model, a permission)
   passes. A text that is not strict JSON is denied, since Claude Code skips
   a broken file and its hooks with it. A shell line cannot be checked per
   key, so a shell write to one of these files is denied (a redirect,
   `sed -i`, `tee`, `cp` or `mv` over it, `rm -r ~/.claude`, `python -c`
   or `git checkout` that names it). A read passes. A write through a
   symlink counts the same: the warden matches the path's realpath against
   the realpath of each settings file it knows, so a linked `.claude`
   folder, a linked settings file or a linked `~/.claude` is caught. A
   dangling link resolves as far as it goes, so a link to a folder that
   does not exist yet still lands on the guarded name.
6. **Codex's and OpenCode's hook config.** Codex's `hooks.json` in
   `$CODEX_HOME` (`~/.codex`), `/etc/codex` or a project's `.codex`, whole.
   A `.toml` there (`config.toml`, a profile's `<name>.config.toml`,
   `requirements.toml`) per key: every key whose name holds `hook`
   (`[features] hooks`, its old name `codex_hooks`, `[hooks]` tables) and
   the top-level `profile`. Source: the Codex hooks page
   (https://learn.chatgpt.com/docs/hooks) and the config reference
   (https://learn.chatgpt.com/docs/config-file/config-reference), which say
   `[features] hooks = false` turns hooks off and `codex_hooks` still works
   as its old name. OpenCode's whole config folder, every `opencode.json`
   and `opencode.jsonc` (they list the plugins, `plugins` and the old
   `plugin`) and every `.opencode` plugin folder, whole-file: OpenCode's
   config is JSONC, which the warden does not parse.
7. **The resident warden.** The hook asks the resident warden's socket only
   when the peer of the connection (`SO_PEERCRED`) is the process the
   resident warden recorded in `resident.json` when it started, with its
   executable. Anything else on the socket is not asked: the hook decides
   in-process, or denies inside a fence. Inside the fence the kernel does
   not let the hook read another process's executable, so there the pid and
   the uid decide.
8. **Where the policy lives.** The default policy and the user pack are
   warden state (invariant 1). The setting that names the layers,
   `warden_policy_layers` in `config.yaml`, is guarded with the rest of
   daisugi's config, like `warden_mode`. A layer the agent can write may
   only narrow (below). Every audit line names the layers loaded
   (`"layers"`), and a layer that cannot be read counts as present and
   strict.
9. **Fail closed.** An audit log the warden cannot write, a passed
   deadline, a bad payload and an internal error deny in enforce mode.

### The default policy

`daisugi install` writes the shipped default to
`<warden root>/policy/default.json` (`~/.opendaisugi/warden/policy/default.json`)
on every install. When the file is missing, the warden reads the shipped
copy. Each rule picks one of the matchers the core provides by name, so the
parsing stays in tested code and the choice stays in data:

```json
{"id": "search-root", "match": "search_root_above", "decision": "deny",
 "reason": "this search reaches coppice's secrets. Search a narrower directory."}
```

| Rule id | Matcher | What it denies |
|---|---|---|
| `private-chat` | `private_chat` | a line that can read or send the chat or an agent's messages |
| `floor-config` | `floor_config` | a write to, or a line naming, coppice's config, data and plugin folders |
| `shell-start-files` | `shell_start_files` | a write to, or a line naming, a shell's start file |
| `search-root` | `search_root_above` | a search whose root is above coppice's secrets |
| `pack-verbs` | `pack_verbs` | `pack install`, `remove` and `bundle` |
| `secret-files` | `secret_path` | a read of a secret file (`.env`, an ssh key, `*.key`, `.gnupg`, `.password-store`) |
| `warden-folder-read` | `warden_folder_read` | a read of the warden's own folder |

Two more matchers have no rule in the default: `rank_vote` (`rank record`,
`rank pivot --apply`) and `task_label` (`router label`). A pack that wants
them names them.

A rule's `decision` is `deny` or `ask`. An ask is Claude Code's prompt when
the hook may ask (`--claude-ask`, above), and a deny everywhere else.
A rule may carry `args`; no matcher takes any yet, so it must be empty.

### Read, change or drop a rule

- **Read:** `cat ~/.opendaisugi/warden/policy/default.json`, in your own
  terminal (an agent's read of the warden's folder is itself a default
  rule).
- **Change or add:** write `~/.opendaisugi/warden/policy/user.json`, your
  pack. A rule with a default rule's id replaces it in place; a new id is
  added after the defaults.
- **Drop:** name the id in the pack's `drop` list.

```json
{"version": 1,
 "drop": ["search-root"],
 "rules": [{"id": "secret-files", "match": "secret_path", "decision": "ask",
            "reason": "this reads a secret file."}]}
```

Install never touches `user.json`. Leave `default.json` as shipped: install
rewrites it.

### Layers, and narrow only

The layers load in order: the default, your pack, then a project layer at
`<project>/.daisugi/warden-policy.json`, read while the call's cwd is inside
the harness's project directory (`CLAUDE_PROJECT_DIR`). The agent can write
the project layer, so it may only narrow: each rule must deny or ask, with a
new id, and it may not drop a rule. A project layer that tries more is not
read as policy: it counts as strict. The check is core code, and every
layer is read through it.

`warden_policy_layers` in `config.yaml` names the layers that load, for
example `warden_policy_layers: [default, user]`. When the key is missing, or
`config.yaml` cannot be read, all three load. A value that is not a list of
those names is strict.

A layer that is present but cannot be read (not JSON, larger than 256 KiB,
not this schema, or a project layer that widens) is strict: the warden
denies every call, saying which file and why, until you fix or remove it.

### What the warden cannot hold

- **The hook's own program (ledger O39).** On one Unix user an agent can
  replace the hook binary in `~/.local/bin`, or the Python the hook runs,
  and so rewrite the warden whatever the policy says. The owner accepts
  this: the steward must be able to install without root.
- **What can leave the box.** Catching a send, a post or a copy to another
  machine is the harness sandbox's job, not the warden's: Claude Code's
  sandbox with a network allowlist
  (https://code.claude.com/docs/en/sandboxing, `sandbox.network.allowedDomains`),
  and Codex's sandbox with network off
  (https://learn.chatgpt.com/docs/agent-approvals-security,
  `sandbox_workspace_write.network_access = false`).
- **A whole-tree rewrite in an unfenced pane (accepted, like O39).** A
  `git pull`, `git checkout <branch>`, `git reset --hard`, `git stash pop`,
  `tar xf`, `unzip -o`, `rsync -a` or `cp -r` into the workspace can bring
  in a `.claude/settings.json` or `.claude/settings.local.json` (or a
  `.codex` hook file) that turns the hooks off for the next session there.
  The warden never sees that as a write to the file: the line names no
  settings file. In a fenced pane under the sandbox the workspace's
  `.claude` and `.codex` folders are read-only (see the fence guide), so
  this holds there. Under Landlock alone, and in an unfenced pane, it does
  not. From memory, not checked: a hook set in Claude Code's managed
  settings (root's file) may resist project and user overrides, which would
  be the structural answer for unfenced panes.
- **A program built to get round it.** A script file the agent wrote and
  runs, and a path built at run time. A shell fed on stdin is checked only
  for settings-file names: `echo '…' | sh` whose text names a settings file
  is denied (invariant 5), and nothing else in it is checked, so
  `echo 'daisugi warden disarm' | sh` passes. Unfenced, this is accepted
  with the hook binary above: an agent that can already replace the binary
  gains nothing new, and reading every piped shell as unreadable would add
  prompts to ordinary installer lines. Fenced, the warden's state is
  read-only, so neither route can switch the warden off.

## A read of daisugi is never refused

The rules that guard daisugi's own verbs (the tree, the enforcement verbs,
Pando's writes, and the pack, rank and label rules of the policy) judge a
use by what it does, through one command table:
`src/opendaisugi/install_assets/warden/daisugi-verbs.json`, with a
byte-equal copy in the Go warden. It marks every command and subcommand
the two CLIs carry READ or WRITE, and the flags that change a mark:

| Use | Mark |
|---|---|
| `--help` or `-h` on any command | read |
| `pando log`, `view`, `recall`, `zoom`, `date`, `status`, `stores`, `pending`, `branches`, `usage`, `context`, `serve` | read |
| `pando tend --dry-run`, `--show-profile`, or `--trial N --report FILE` with each file outside every data home | read |
| `pando import --dry-run` (no `--propose`, `--accept`, `--pause`, `--resume`), `pando flatten --dry-run` | read |
| `pando profile` with no name | read |
| `agent-profiles list`, `tree check`, `tree status`, the read-only warden verbs | read |
| `rank pivot` without `--apply`; `recipe apply` and `revert` without `--yes` | read |
| anything else the table marks write, and any command it does not know | write |

A read passes every rule about daisugi's verbs; a write keeps its rule. A
group's subcommand is read from every word that names one, since the warden
does not know which options take a value, and the use is a read only when
each is. A write to the owner's conversation memory (`pando append`,
`profile NAME`, `tend`, `import`, ...) is no invariant: it asks where the
host can ask (`--claude-ask`) and denies elsewhere. It runs after every
deny, so its ask never lifts one. Reading the owner's chat through daisugi
is the owner's ruling of 21 Nov 2026. A path still meets every other rule:
a `--report` that names a settings file or a start file is denied by those.

Tests walk the Python CLI (`tests/test_daisugi_verbs.py`) and the Go
dispatch (`clients/go/internal/cli/verbtable_test.go`) and fail on any
subcommand without a mark. A Go test runs every path with each help flag in
an empty home and checks it writes nothing. The Rust client is frozen and
does not read the table.

## The standing rules, and the owner's yes

The invariants and the policy rules deny in every mode, audit included,
before the envelope.

They judge what a call touches, not the words in it. A shell line is read
with the bash grammar, and the data it writes is cut out first: the body of
a heredoc fed to `cat` or `tee`, and the words of `echo` and `printf`, when
the output goes to a plain file or the terminal, not to a pipe, a
substitution or another program. So `cat > report.md <<'EOF'` naming the
floor's config passes, and `cat <<'EOF' | sh` does not. A heredoc fed to an
interpreter (`python3 - <<EOF`) is code and is read whole. A search root built by a
substitution is placed by the literal tail after it
(`"$(go env GOMODCACHE)"/x`); a bare `"$X"` still denies. The chat verbs deny
only on a line that can send them (a socket tool, a socket, an HTTP client,
the coppice CLI, or a program that runs outside the pane).

A standing refusal is the pane's proposal. The warden writes it to
`proposals/<id>.json` under its root: the exact command or path, the tool,
the cwd, the session, the pane (`COPPICE_PANE`) and the rule. The refusal
ends with the owner's command:

```bash
daisugi warden proposals            # the refused calls, each with its id
daisugi warden approve cmd-1a2b...  # allow that one call, once
```

From coppice the owner taps **Allow once** on the card, or runs
`coppice agent allow PANE cmd-1a2b...`; both run `daisugi warden approve`.
An approval covers the one call with the same tool, cwd, session and text,
one time. The warden removes it as it reads it, so the second run is refused
and proposed again, and any other call is refused. A proposal expires in a
day. The envelope still decides an approved call.

## Allow an MCP tool only with certain arguments

`mcp_allowlist` names a tool. `mcp_rules` names a tool and what its arguments may be. A tool that
a rule names is decided by its rules alone; a tool no rule names is decided by `mcp_allowlist` on
its name.

```yaml
permissions:
  file_read: ["/work/**"]
  mcp_rules:
    - tool: github/get_issue
      args:
        - {op: in_set, path: repo, values: ["acme/app"]}
        - {op: numeric_range, path: number, min: 1, max: 100000}
    - tool: fs/read_file
      args:
        - {op: path_in, path: path, scope: file_read}
```

- `tool` is a `server/tool` pattern, matched like `mcp_allowlist`. Every rule that matches a tool
  must hold.
- `args` are predicate expressions. Each `path` is an argument key (dotted for nested keys).
  `in_set`, `equals`, `numeric_range`, `length_range`, `matches`, `exists`, `and`, `or`, `not`
  and `implies` work as everywhere else. A bool is never a number: `true` does not match `1`.
- `path_in` takes absolute paths only. It matches a string, or each string of a list, against the
  `file_read` or `file_write` globs; `..` is resolved. A value that does not start with `/` (a
  relative path, `~`, `$`) is refused with one message, even under `not`. A value is never placed
  when it has a URI scheme (`file:///etc/passwd`), a Windows drive prefix, a backslash, a NUL, or
  white space at either end. Such a value fails the rule. `warden register` refuses a `path_in`
  whose scope holds a relative glob; write the glob from `/`. The match is on the text of the
  path: a symlink is not resolved.
- `known` lists the top-level keys the call may carry. Without it, the keys the expressions name.
  A call with any other key is denied, at any depth the rule does not name. `known: []` with no
  `args` admits the tool only with no arguments.
- `matches` and `not_matches` in a rule match the whole string, whatever the anchors say. The
  regex is limited to one small subset, so the Python, Go and Rust warden give the same answer.
  Inside the subset: literals, and `\` before any ASCII punctuation; `.`, `^`, `$`; ASCII classes
  `[...]` with ranges and a leading `^` (inside, only literals, escaped punctuation, ranges and
  `\d \w \s`, with `-` first, last or as a range); `\d \w \s \D \W \S` (ASCII); groups `(...)` and
  `(?:...)`; `|`; the quantifiers `* + ? {m} {m,} {m,n}` (m and n up to 1000) and their lazy forms;
  and `(?i)` at the very start. Everything else is outside it: `\p`, `\x`, `\u`, `\b`, `\A`, `\z`,
  other flags, named groups, lookahead, lookbehind, backreferences, `--`, `&&` and `[:alpha:]`
  inside a class. A rule with such a pattern is refused at registration, and the warden denies a
  call to it with "regex '...' is outside the supported subset". The engine runs in time linear in
  the string, so no pattern can hang a hook. Registration also refuses a regex that is not
  anchored (`^...$`) or that has a `|` outside a group, because the author most likely meant
  something else.
- A string longer than 4096 characters, or one that is not valid UTF-8 text (a lone surrogate), is
  denied when a `matches` or `not_matches` would read it.
- A call whose arguments are not an object (a list, a string, a number, null) is denied by any
  rule that names the tool. `known: []` admits only a call with no arguments.
- Arguments longer than 262144 characters, or nested deeper than 64 levels, are denied before any
  rule runs.

A string argument that starts with `/` or `~/`, and names something that exists, is a read of that
path for every MCP tool the envelope admits. A file must match `file_read`. A directory must match
as the directory and as a tree below it. A string that names nothing is not a read. A relative string
is not placed (a repo slug `a/b` is not a path); `path_in` refuses it. The spawn tool keeps its own
read check.

`daisugi warden schemas import <server> <tools-list.json>` stores a `tools/list` result. With it on
file, `warden register` refuses a rule that names an argument the tool does not have, or an
`in_set`/`equals` value outside a property's `enum`. With none on file, it prints one note and
registers. The warden never reads a schema to decide a call.

Under OpenCode a tool arrives as `opencode/<id>`, and under pi an unknown tool arrives as
`pi/<name>`. The payload does not say which part is the MCP server and which is the tool, so the
warden cannot place the call under `github/get_issue`. Write the rule with the name the host
gives (`opencode/github_get_issue`). A wildcard entry such as `opencode/*` or `pi/*` in
`mcp_allowlist` admits the tools of every server: `opencode/*` is not a list of servers. A rule
binds a tool name, not a server. When some rule names the tool with its `/` written as `_`
(`github/get_issue` for `opencode/github_get_issue`), the warden compares the two with case
ignored and every character but a letter or digit read as `_`. With no wildcard rule, the
call is denied and the reason says which rule. With a wildcard rule such as `opencode/*`, the
named rule applies as well, so both must hold. Name the tool in full in `mcp_allowlist` to admit
it with any arguments. A rule written with the host's own name (`opencode/github_get_issue`) and a
rule found by the loose comparison (`github/get_issue`) both bind the call: every expression of both
must hold.

What this does not do: a rule holds for one call, not a session (no "three posts at most"); it
does not read what a tool returns; schemas are not fetched from a live server; it does not cover
MCP tools reached through sprig's `Spawn`; it cannot read the session's history.

## Latency, measured

The hook command emitted by `warden settings` is `python -m opendaisugi.warden`
(argparse-only entry — no typer import). Measured full round trip per tool
call, subprocess spawn to verdict, on the development machine (claude
2.1.204, Python 3.12):

- deny path: **559–670 ms** (min–max over repeated runs, median ~590 ms)
- earlier spike, same boundary: ~0.55 s steady state, ~0.73 s p95

The cost is import-dominated (~455 ms `import opendaisugi`; the warm
verifier itself is 13–15 ms per call, 0.3 ms for a deny). A resident
verifier process would cut it and remains the documented fallback; v1
accepts the half-second because correctness of the deny path beats latency
of the allow path.

## Failure-policy summary

| Situation | Audit | Enforce |
|---|---|---|
| Call verifies in envelope | allow | allow |
| Verification fails | allow, logged `would_deny` | **deny** (exit 2) |
| Unknown tool / bad payload | allow, logged | **deny** |
| Warden internal error / slow verifier | allow, logged | **deny** |
| Warden process crashes / won't import | allow (host proceeds) | **deny** (via `\|\| exit 2`) |
| No envelope registered | allow, logged | **deny** (message names `register` and `disarm`) |
| Line the warden cannot read, with `--claude-ask` | **ask** (Claude Code only) | **ask** (Claude Code only) |
| Call outside the envelope (uncovered only), with `--claude-ask` | allow, logged | **ask** (Claude Code only) |
| An invariant, or a policy rule that denies | **deny** | **deny** |
| A policy layer that cannot be read | **deny** | **deny** |
| Disarmed | allow | allow |

Passive capture (`daisugi hook record`) is unchanged and still never
blocks — capture and warden share a code path, not a failure policy.
