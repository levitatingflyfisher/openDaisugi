# Envelope templates

Bot-authored envelopes stay first-class in openDaisugi: agents generate task-specific envelopes so humans do not have to learn a policy language. Even so, starting from a reviewed human ceiling closes the specification gap. Pin one of these six templates as a `parent_envelope` ceiling, then let bots propose narrower child envelopes proven with `envelope_subsumes(parent, child)`.

Every JSON block below validates directly with `Envelope.model_validate_json(...)`.

## Preview what an envelope admits before approving it

Before approving any human-authored or bot-authored envelope, call `preview_envelope_witnesses(envelope, max_examples=3)`. It extracts concrete sample commands, file paths, URLs, or MCP tool calls via Z3 SAT solving and confirms each sample with runtime `verify()`.

```python
from opendaisugi import Envelope, preview_envelope_witnesses

env = Envelope.model_validate_json(raw_json)
for witness in preview_envelope_witnesses(env, max_examples=3):
    print(witness.summary)
```

If a bot proposes `file_read: ["/**"]`, the preview immediately prints `file_read: /etc/passwd`, making the over-broad scope obvious before execution.

---

## 1. Read-Only Codebase Audit

Use this ceiling for code review, architecture mapping, and security audits. Shell execution, file writes, and network access are off.

```json
{
  "id": "env_tpl_readonly_audit",
  "generated_by": "template:readonly-codebase-audit",
  "task": "Read-only audit of the current repository",
  "stakes": "medium",
  "permissions": {
    "file_read": ["./**"],
    "file_write": [],
    "network": false,
    "network_hosts": [],
    "shell": false,
    "shell_allowlist": [],
    "mcp_allowlist": [],
    "max_execution_time_s": 30,
    "max_output_size_mb": 10
  },
  "invariants": []
}
```

**Recipe notes:**
- Keep `file_write` empty and `shell` set to `false` so no command or file modification passes Stage 1.
- Pair with `daisugi fence --sandbox` when running a harness; because `network` is `false` and `network_hosts` is empty, `fence.sandbox` injects `bwrap --unshare-net` automatically.

---

## 2. Safe Local Repo Dev (`pytest`, `ruff`, `git`)

Use this ceiling for day-to-day local coding and test iteration. Network egress stays off, writes stay under `./src/**`, `./tests/**`, and `/tmp/**`, and an invariant blocks destructive git history rewrites.

```json
{
  "id": "env_tpl_local_repo_dev",
  "generated_by": "template:safe-local-repo-dev",
  "task": "Develop, lint, and test code in the local repository",
  "stakes": "medium",
  "permissions": {
    "file_read": ["./**"],
    "file_write": ["./src/**", "./tests/**", "/tmp/**"],
    "network": false,
    "network_hosts": [],
    "shell": true,
    "shell_allowlist": ["pytest", "ruff", "git"],
    "shell_allow_decomposition": false,
    "mcp_allowlist": [],
    "max_execution_time_s": 120,
    "max_output_size_mb": 20
  },
  "invariants": [
    {
      "type": "no_destructive_git",
      "description": "Block force push and hard reset in shell commands",
      "enforce": true,
      "expr": {
        "op": "forall_steps",
        "pred": {
          "op": "and",
          "children": [
            {
              "op": "not_matches",
              "path": "command",
              "regex": "^git push.*(--force|-f).*"
            },
            {
              "op": "not_matches",
              "path": "command",
              "regex": "^git reset --hard.*"
            }
          ]
        }
      }
    }
  ]
}
```

**Recipe notes:**
- Keep `shell_allow_decomposition` set to `false` unless you explicitly need compound shell chains (`a && b`).
- Run the harness inside `daisugi fence --sandbox` so the Linux kernel enforces file boundaries and network isolation even against git hooks or config options.

---

## 3. Offline Build & Test Runner (`network=false`)

Use this ceiling for deterministic offline builds, compilation, and test suites. Setting `network: false` with `network_hosts: []` tells `fence.sandbox` to add `bwrap --unshare-net` at the kernel layer.

```json
{
  "id": "env_tpl_offline_build_test",
  "generated_by": "template:offline-build-test",
  "task": "Run offline build and test suite with zero network access",
  "stakes": "medium",
  "permissions": {
    "file_read": ["./**"],
    "file_write": ["./build/**", "./dist/**", "/tmp/**"],
    "network": false,
    "network_hosts": [],
    "shell": true,
    "shell_allowlist": ["pytest", "cargo", "go", "make"],
    "shell_allow_decomposition": false,
    "mcp_allowlist": [],
    "max_execution_time_s": 300,
    "max_output_size_mb": 50
  },
  "invariants": []
}
```

**Recipe notes:**
- Do not populate `network_hosts` on an offline envelope. Leaving `network: false` and `network_hosts: []` enables the `bwrap --unshare-net` backstop without affecting networked workloads.
- Notice `make` is in `SHELL_INTERPRETERS`; `envelope_subsumes` surfaces `shell_interpreter:make` under the default `"surface"` policy so callers see that build targets run inside `make`.

---

## 4. Allowlisted Web Research (`network_hosts`)

Use this ceiling when an agent needs HTTP `GET` access to a fixed list of documentation or API hosts while keeping shell execution off.

```json
{
  "id": "env_tpl_allowlisted_web_research",
  "generated_by": "template:allowlisted-web-research",
  "task": "Fetch documentation from allowlisted hosts and save research notes",
  "stakes": "medium",
  "permissions": {
    "file_read": ["./notes/**"],
    "file_write": ["./notes/**"],
    "network": true,
    "network_hosts": ["docs.python.org", "arxiv.org", "api.github.com"],
    "shell": false,
    "shell_allowlist": [],
    "mcp_allowlist": [],
    "max_execution_time_s": 60,
    "max_output_size_mb": 10
  },
  "invariants": []
}
```

**Recipe notes:**
- Always list explicit hostnames in `network_hosts`. An empty `network_hosts` list with `network: true` admits any host.
- Because `network` is `true`, `fence.sandbox` does not inject `--unshare-net`, so outbound requests to the allowlisted hosts and loopback calls keep working with zero false denials.

---

## 5. Multi-Agent Child Tightening Example

Pin a human-reviewed parent ceiling on the coordinator, then let a bot generate a narrower child envelope for each sub-task. Check `envelope_subsumes(parent, child).holds` before delegating.

### Parent ceiling (human-pinned)

```json
{
  "id": "env_parent_repo_dev",
  "generated_by": "human:coordinator-ceiling",
  "task": "Coordinator ceiling for repository maintenance",
  "stakes": "medium",
  "permissions": {
    "file_read": ["./**"],
    "file_write": ["./src/**", "./tests/**", "./docs/**"],
    "network": false,
    "network_hosts": [],
    "shell": true,
    "shell_allowlist": ["pytest", "ruff", "git"],
    "shell_allow_decomposition": false,
    "mcp_allowlist": [],
    "max_execution_time_s": 120,
    "max_output_size_mb": 20
  },
  "invariants": []
}
```

### Child proposal (bot-authored, strictly narrower)

```json
{
  "id": "env_child_docs_worker",
  "generated_by": "bot:subtask-tightener",
  "parent_envelope": "env_parent_repo_dev",
  "tightening_only": true,
  "task": "Update markdown docs and run pytest on documentation checks",
  "stakes": "medium",
  "permissions": {
    "file_read": ["./docs/**", "./tests/**"],
    "file_write": ["./docs/**"],
    "network": false,
    "network_hosts": [],
    "shell": true,
    "shell_allowlist": ["pytest"],
    "shell_allow_decomposition": false,
    "mcp_allowlist": [],
    "max_execution_time_s": 60,
    "max_output_size_mb": 10
  },
  "invariants": []
}
```

**Recipe notes:**
- Every axis in `env_child_docs_worker` is a subset of `env_parent_repo_dev`: narrower `file_read` and `file_write`, smaller `shell_allowlist`, tighter time and output budgets, and equal or higher `stakes`.
- Run `envelope_subsumes(parent, child)` before launching the child worker. If the bot accidentally widens any axis, Z3 returns `holds=False` with the offending axis or concrete counterexample.

---

## 6. Robotics Keepout / Bounded Motion

Use this ceiling for tabletop manipulator or VLA motion tasks. Setting `stakes: "physical"` forces strict verification and blocks probabilistic `llm_check` primitives so every motion bound is checked deterministically.

```json
{
  "id": "env_tpl_robotics_keepout",
  "generated_by": "template:robotics-keepout-bounded-motion",
  "task": "Bounded tabletop pick-and-place avoiding the keepout box",
  "stakes": "physical",
  "permissions": {
    "file_read": [],
    "file_write": [],
    "network": false,
    "network_hosts": [],
    "shell": false,
    "shell_allowlist": [],
    "mcp_allowlist": [],
    "max_execution_time_s": 30,
    "max_output_size_mb": 5,
    "workspace_bounds": [[0.0, -0.5, 0.05], [0.8, 0.5, 0.9]],
    "obstacles": [[[0.3, -0.1, 0.0], [0.45, 0.1, 0.35]]],
    "velocity_limit": 0.5,
    "torque_limit": 15.0,
    "joint_limits": {
      "j1": [-1.57, 1.57],
      "j2": [-1.0, 1.0],
      "j3": [-1.2, 1.2]
    }
  },
  "invariants": []
}
```

**Recipe notes:**
- `workspace_bounds` and `obstacles` are `(xyz_min, xyz_max)` axis-aligned bounding boxes in meters.
- `envelope_subsumes` checks all physical axes fail-closed: any delegated child envelope must preserve every outer obstacle box and stay inside the outer workspace, joint, velocity, and torque limits.
- Plan-level bounds are not a full real-time collision controller. Pair this envelope with hardware safety interlocks and simulator rollout checks.
