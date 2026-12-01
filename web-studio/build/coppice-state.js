/**
 * coppice-state.js
 * Strict state provenance enforcement (VISION.md invariant: every state coppice shows
 * has a source; unknown when none), deterministic local Z3-style approval re-verification,
 * and initial operator console state.
 */

export const VALID_STATE_SOURCES = ['warden-hook', 'pane-poll'];

const VALID_STATES = new Set(['running', 'waiting', 'idle', 'blocked', 'done', 'denied']);

/**
 * Enforces the VISION.md invariant:
 * - Only explicitly recognized provenance sources ('warden-hook', 'pane-poll') may supply a state.
 * - Missing, empty, whitespace-only, or unrecognized sources (e.g. heuristic screen guesses)
 *   ALWAYS resolve to state: 'unknown', source: 'unknown', trusted: false.
 * - Never fakes 'running' or 'ok'.
 */
export function resolvePaneState(pane) {
  if (!pane || typeof pane !== 'object') {
    return {
      state: 'unknown',
      source: 'unknown',
      badgeText: 'unknown · no source',
      trusted: false,
      reason: 'pane record missing',
    };
  }

  const rawSource = typeof pane.source === 'string' ? pane.source.trim() : '';
  const rawState = typeof pane.rawState === 'string' ? pane.rawState.trim().toLowerCase() : '';

  if (!rawSource || !VALID_STATE_SOURCES.includes(rawSource)) {
    return {
      state: 'unknown',
      source: 'unknown',
      badgeText: 'unknown · no source',
      trusted: false,
      reason: rawSource
        ? `untrusted source '${rawSource}' rejected (fail-honest)`
        : 'no hook or poll source reporting',
    };
  }

  if (!rawState || !VALID_STATES.has(rawState)) {
    return {
      state: 'unknown',
      source: 'unknown',
      badgeText: 'unknown · invalid state',
      trusted: false,
      reason: rawState
        ? `unrecognized state '${rawState}'`
        : 'source reported empty state',
    };
  }

  return {
    state: rawState,
    source: rawSource,
    badgeText: `${rawState} · ${rawSource}`,
    trusted: true,
    reason: `verified by ${rawSource}`,
  };
}

/**
 * Local UI pre-check for Warden 'Edit & Re-verify' drafts.
 * Advisory only: real enforcement and Z3 proofs always run in the backend
 * daisugi-warden process, never in browser regexes.
 */
export function verifyEditedAction(commandText, envelope = {}) {
  const cmd = String(commandText || '').trim();
  if (!cmd) {
    return {
      allowed: false,
      clause: 'command_nonempty == true',
      reason: 'Empty command rejected (fail-closed).',
    };
  }

  if (/(^|[\s/'"])\.\.(\/|$|\s)/.test(cmd)) {
    return {
      allowed: false,
      clause: 'file_write ⊆ workspace/**',
      reason: 'Parent directory traversal (..) escapes the workspace envelope.',
    };
  }

  if (/(\.env\b|id_rsa|id_ed25519|\/etc\/|\/root\/|~\/\.ssh|secrets?\.)/i.test(cmd)) {
    return {
      allowed: false,
      clause: 'deny_secret_paths == true',
      reason: 'Target references a protected secret or system path.',
    };
  }

  if (envelope.network === false && /\b(curl|wget|nc|ssh|scp|rsync|http:\/\/|https:\/\/)\b/i.test(cmd)) {
    return {
      allowed: false,
      clause: 'permissions.network == false',
      reason: 'Network egress is denied by the active Z3 envelope.',
    };
  }

  if (/\b(rm\s+-rf\s+\/|git\s+push\s+--force|git\s+push\s+--all|git\s+push\s+--mirror)\b/i.test(cmd)) {
    return {
      allowed: false,
      clause: 'standing_rule: no_destructive_push_or_root_rm',
      reason: 'Blocked by standing safety rule.',
    };
  }

  if (Array.isArray(envelope.allowedPrefixes) && envelope.allowedPrefixes.length > 0) {
    const firstToken = cmd.split(/\s+/)[0];
    const ok = envelope.allowedPrefixes.some(
      (p) => firstToken === p || cmd.startsWith(`${p} `)
    );
    if (!ok) {
      return {
        allowed: false,
        clause: `shell_allowlist ∋ ${firstToken}`,
        reason: `Command '${firstToken}' is not in shell_allowlist (${envelope.allowedPrefixes.join(', ')}).`,
      };
    }
  }

  return {
    allowed: true,
    verified: false,
    clause: 'ui-precheck: ok (pending backend daisugi-warden Z3 check)',
    reason: 'Draft passed local UI pre-check; backend daisugi-warden must still verify before execution.',
  };
}

export function createInitialCoppiceState() {
  return {
    selectedPaneId: 'pane-release',
    timelineFilter: 'all',
    panes: [
      {
        id: 'pane-release',
        name: 'release-checker',
        workspace: 'openDaisugi',
        harness: 'agy',
        model: 'gemini-2.5-pro',
        rawState: 'waiting',
        source: 'warden-hook',
        lastEventAt: '11:24:18',
        tokensToday: 42800,
        costTodayUsd: 0.18,
        compiledHits: 6,
        envelope: {
          name: 'repo-write',
          summary: 'fs: repo/dist/** · net: off',
          network: false,
          allowedPrefixes: ['git', 'uv', 'python3', 'scripts/tag_bundle.py', 'cp', 'cat'],
        },
        lastMessage: 'Waiting on Warden approval for dist bundle step.',
      },
      {
        id: 'pane-pando',
        name: 'pando-tender',
        workspace: 'pando-corpus',
        harness: 'sprig',
        model: 'qwen3-32b-local',
        rawState: 'running',
        source: 'warden-hook',
        lastEventAt: '11:25:02',
        tokensToday: 1920,
        costTodayUsd: 0,
        compiledHits: 18,
        envelope: {
          name: 'strict-ro',
          summary: 'fs: pando/summaries/** · net: off',
          network: false,
          allowedPrefixes: ['python3', 'scripts/scan_sessions.py', 'scripts/mask_pii.py', 'daisugi'],
        },
        lastMessage: '18/20 summary batches served via CPU-ARC script ($0).',
      },
      {
        id: 'pane-budget',
        name: 'budget-auditor',
        workspace: 'finance-ledger',
        harness: 'codex',
        model: 'gpt-5.3-codex',
        rawState: 'waiting',
        source: 'warden-hook',
        lastEventAt: '11:23:41',
        tokensToday: 19400,
        costTodayUsd: 0.09,
        compiledHits: 12,
        envelope: {
          name: 'ledger-staging',
          summary: 'fs: budget/staging/** · net: off',
          network: false,
          allowedPrefixes: ['hledger', 'python3', 'scripts/parse_csv.py', 'scripts/commit_hledger.py'],
        },
        lastMessage: 'Flagged 1 duplicate charge; waiting on Warden for journal write.',
      },
      {
        id: 'pane-preview',
        name: 'site-builder',
        workspace: 'demo-site',
        harness: 'agy',
        model: 'gemini-2.5-flash',
        rawState: 'idle',
        source: 'pane-poll',
        lastEventAt: '11:20:09',
        tokensToday: 8120,
        costTodayUsd: 0.03,
        compiledHits: 4,
        envelope: {
          name: 'preview-write',
          summary: 'fs: preview/** · net: off',
          network: false,
          allowedPrefixes: ['node', 'python3', 'cp', 'ls'],
        },
        lastMessage: 'Build finished cleanly; pane idle per pane-poll.',
      },
      {
        id: 'pane-detached',
        name: 'detached-runner',
        workspace: 'scratch-box',
        harness: 'codex',
        model: 'unknown',
        rawState: 'running',
        source: null,
        lastEventAt: 'none',
        tokensToday: 0,
        costTodayUsd: 0,
        compiledHits: 0,
        envelope: {
          name: 'unverified',
          summary: 'hook disconnected · fail-closed',
          network: false,
          allowedPrefixes: [],
        },
        lastMessage: 'Hook absent: coppice refuses to guess state (shows unknown).',
      },
    ],
    approvals: [
      {
        id: 'ask-901',
        paneId: 'pane-release',
        paneLabel: 'release-checker · openDaisugi',
        harness: 'agy',
        createdAt: '11:24:18',
        command: 'cp ../prod.env dist/release.env',
        clause: 'file_write ⊆ repo/dist/** ∧ file_read ⊆ repo/**',
        reason: 'Operand ../prod.env escapes workspace root and hits protected secret pattern.',
        suggestedFix: 'cp dist/notes.md dist/release_notes.md',
        envelope: {
          network: false,
          allowedPrefixes: ['cp', 'git', 'uv', 'python3', 'scripts/tag_bundle.py'],
        },
        status: 'pending',
      },
      {
        id: 'ask-902',
        paneId: 'pane-budget',
        paneLabel: 'budget-auditor · demo-ledger',
        harness: 'codex',
        createdAt: '11:23:41',
        command: 'curl https://api.rates.example/fx -o budget/staging/fx.json',
        clause: 'permissions.network == false',
        reason: 'Active envelope ledger-staging forbids outbound network calls.',
        suggestedFix: 'python3 scripts/parse_csv.py --offline budget/statements',
        envelope: {
          network: false,
          allowedPrefixes: ['python3', 'hledger', 'scripts/parse_csv.py'],
        },
        status: 'pending',
      },
    ],
    events: [
      {
        id: 'ev-105',
        time: '11:25:02',
        paneId: 'pane-pando',
        paneLabel: 'pando-tender',
        category: 'compiled',
        verdict: 'Compiled $0',
        summary: 'verify-id-retention ran as CPU-ARC script (20/20 shadow checks)',
        clause: 'Z3: file_write ⊆ pando/summaries/**',
        latencyMs: 29,
        costDelta: '$0.00 (saved $0.036)',
      },
      {
        id: 'ev-104',
        time: '11:24:18',
        paneId: 'pane-release',
        paneLabel: 'release-checker',
        category: 'waiting',
        verdict: 'Waiting',
        summary: 'Warden held cp ../prod.env dist/release.env for operator decision',
        clause: 'file_read ⊆ repo/**',
        latencyMs: 3,
        costDelta: '$0.00',
      },
      {
        id: 'ev-103',
        time: '11:23:41',
        paneId: 'pane-budget',
        paneLabel: 'budget-auditor',
        category: 'denied',
        verdict: 'Denied',
        summary: 'Blocked outbound curl under ledger-staging (network=false)',
        clause: 'permissions.network == false',
        latencyMs: 2,
        costDelta: '$0.00',
      },
      {
        id: 'ev-102',
        time: '11:21:55',
        paneId: 'pane-budget',
        paneLabel: 'budget-auditor',
        category: 'compiled',
        verdict: 'Compiled $0',
        summary: 'classify-merchants executed 47 rows on CPU-ARC cache (0 tokens)',
        clause: 'Z3: shell_allowlist ∋ scripts/arc_merchants.py',
        latencyMs: 31,
        costDelta: '$0.00 (saved $0.048)',
      },
      {
        id: 'ev-101',
        time: '11:20:09',
        paneId: 'pane-preview',
        paneLabel: 'site-builder',
        category: 'allowed',
        verdict: 'Allowed',
        summary: 'Verified static bundle check in preview/demo-site',
        clause: 'Z3: verify(plan ⊆ preview-write) == SAT',
        latencyMs: 4,
        costDelta: '$0.012',
      },
    ],
  };
}
