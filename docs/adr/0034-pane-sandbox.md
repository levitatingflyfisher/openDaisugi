# ADR-0034: A bubblewrap sandbox in front of the fence

- **Status:** Accepted (2026-11-14). Built in Go; the frozen Rust port has the golden cases as
  its target.
- **Date:** 2026-11-14
- **Builds on:** [ADR-0028](0028-fenced-warden-records-file-accesses.md) (the fence),
  [ADR-0030](0030-one-default-permission.md) (the floor is Go only)

## Context

The fence (ADR-0028) is Landlock alone. It decides which paths a harness may open, but every
other path still exists, every pane sees the whole machine's processes in `/proc`, and nothing
stops the system calls an escape tends to need. A pane that can reach the systemd user bus can
also ask systemd to start a process outside the fence.

Claude Code's own sandbox and Codex use bubblewrap on Linux for the same job. Bubblewrap runs
without root where unprivileged user namespaces are on.

## Decision

1. **Bubblewrap goes in front of the fence; it does not replace it.** The order is: memory
   scope, then bwrap, then `daisugi fence`, then the harness. Landlock forbids mounts inside its
   domain, so bwrap must come first.
2. **One plan.** `opendaisugi.fence.sandbox` turns the fence's rule list into bwrap's
   arguments: one bind per rule, read-write for a `rw` rule and read-only otherwise. Only the
   granted paths exist inside. Landlock still applies each rule's exact mode, so a wrong bind
   is caught by the second lock. The golden fence cases carry each case's arguments.
3. **Its own namespaces:** user, PID, IPC and UTS. No nested user namespaces, no capabilities,
   a fresh `/proc` and `/dev`, an empty `/tmp`. The sandbox dies with the process that started
   it, so a pane leaves nothing behind.
4. **The warden still places a fenced caller.** `daisugi fence --sandbox` writes the fence-run
   record for its own pid, then execs bwrap, which keeps that pid. The harness descends from it
   on the host.
5. **A seccomp filter** refuses io_uring, the key calls, bpf, perf_event_open, userfaultfd,
   kexec, module loading and open_by_handle_at, and any x32 call, with EPERM. A call under
   another architecture kills the process.
6. **No systemd user bus inside.** A memory scope for a heavy job is made by the coppice server
   around the caller's own pid, capped at its allotment lease, so nothing starts outside.
7. **Coppice setting `sandbox = "auto"`** (the default): on when a probe says a sandbox can
   start here, else the floor says panes run under the fence only. `"on"` fails closed. `"off"`
   never. **The steward session is never sandboxed**; it stays fenced.
8. **The network stays open for now,** as under the fence. A host allowlist through a proxy is
   the next step, after a week of logs.

## Consequences

- A pane cannot see the owner's secrets, other projects or other panes' processes. It cannot
  start anything less confined than itself.
- `ttyname()` inside names a path the sandbox's own `/dev/pts` does not have. Tools that need it
  degrade. The pane's terminal itself works.
- Panes still run as the same user, so a bug in bubblewrap or in the kernel's namespaces is the
  boundary. That is the same trust Claude Code and Codex place in bubblewrap.
- A kernel without unprivileged user namespaces gets the fence only, and the floor says so.
