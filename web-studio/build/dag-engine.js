/**
 * dag-engine.js
 * Pure ES module for openDaisugi Action-DAG validation, deterministic cycle detection,
 * topological generations, JIT compilation simulation (ADR-0036 CPU-ARC / folding /
 * miss-triggered deoptimization), cost rollups, and lossless dag.v1 JSON & YAML I/O.
 */

export const TIER_ORDER = [
  'frontier_llm',
  'local_llm',
  'cpu_arc_script',
  'plain_script',
];

export const TIERS = {
  frontier_llm: {
    id: 'frontier_llm',
    label: 'Frontier LLM',
    short: 'Frontier LLM',
    kind: 'llm',
    defaultCostUsd: 0.042,
    defaultTokens: 3200,
    defaultLatencyMs: 4200,
    compiledZeroCost: false,
  },
  local_llm: {
    id: 'local_llm',
    label: 'Local LLM',
    short: 'Local LLM',
    kind: 'llm',
    defaultCostUsd: 0.004,
    defaultTokens: 1850,
    defaultLatencyMs: 2100,
    compiledZeroCost: false,
  },
  cpu_arc_script: {
    id: 'cpu_arc_script',
    label: 'CPU-ARC Script · $0',
    short: 'CPU-ARC · $0',
    kind: 'script',
    defaultCostUsd: 0,
    defaultTokens: 0,
    defaultLatencyMs: 38,
    compiledZeroCost: true,
  },
  plain_script: {
    id: 'plain_script',
    label: 'Plain Script · $0',
    short: 'Plain Script · $0',
    kind: 'script',
    defaultCostUsd: 0,
    defaultTokens: 0,
    defaultLatencyMs: 22,
    compiledZeroCost: true,
  },
  pathway: {
    id: 'pathway',
    label: 'Pathway · $0',
    short: 'Pathway · $0',
    kind: 'pathway',
    defaultCostUsd: 0,
    defaultTokens: 0,
    defaultLatencyMs: 45,
    compiledZeroCost: true,
  },
  human: {
    id: 'human',
    label: 'Human approval',
    short: 'Human approval',
    kind: 'human',
    defaultCostUsd: 0,
    defaultTokens: 0,
    defaultLatencyMs: 0,
    compiledZeroCost: false,
  },
};

export function cloneDag(dag) {
  return JSON.parse(JSON.stringify(dag));
}

export function createEmptyDag(name = 'untitled-action-dag') {
  return {
    schema: 'dag.v1',
    name,
    description: 'Custom self-compiling action graph under a Z3 envelope.',
    envelope: {
      file_read: ['workspace/**'],
      file_write: ['workspace/out/**'],
      network: false,
      shell_allowlist: ['scripts/run.py'],
      max_execution_time_s: 300,
    },
    steps: [],
  };
}

function buildGraph(steps) {
  const succ = new Map();
  for (const s of steps) {
    if (!succ.has(s.id)) succ.set(s.id, []);
  }
  for (const s of steps) {
    const deps = Array.isArray(s.depends_on) ? s.depends_on : [];
    for (const dep of deps) {
      if (!succ.has(dep)) succ.set(dep, []);
      const list = succ.get(dep);
      if (!list.includes(s.id)) list.push(s.id);
    }
  }
  return succ;
}

function edgeDfs(succ, start) {
  const out = [];
  const visited = new Set();
  const nxt = new Map();
  const stack = [start];
  while (stack.length > 0) {
    const cur = stack[stack.length - 1];
    const k = nxt.get(cur) || 0;
    const targets = succ.get(cur) || [];
    if (k >= targets.length) {
      stack.pop();
      continue;
    }
    const to = targets[k];
    nxt.set(cur, k + 1);
    const key = `${cur}\u0000${to}`;
    if (!visited.has(key)) {
      visited.add(key);
      stack.push(to);
      out.push([cur, to]);
    }
  }
  return out;
}

/**
 * Deterministic cycle detection matching src/opendaisugi/dag.py (_find_cycle).
 * Returns array of node IDs in the cycle, or null when acyclic.
 */
export function findCycle(steps) {
  const succ = buildGraph(steps);
  const explored = new Set();
  for (const start of succ.keys()) {
    if (explored.has(start)) continue;
    const edges = [];
    const seen = new Set([start]);
    const active = new Set([start]);
    let prevHead = null;
    for (const [tail, head] of edgeDfs(succ, start)) {
      if (explored.has(head)) continue;
      if (prevHead !== null && tail !== prevHead) {
        while (true) {
          if (edges.length === 0) {
            active.clear();
            active.add(tail);
            break;
          }
          const popped = edges.pop();
          active.delete(popped[1]);
          if (edges.length > 0 && tail === edges[edges.length - 1][1]) {
            break;
          }
        }
      }
      edges.push([tail, head]);
      if (active.has(head)) {
        const idx = edges.findIndex((e) => e[0] === head);
        const startIdx = idx >= 0 ? idx : 0;
        return edges.slice(startIdx).map((e) => e[0]);
      }
      seen.add(head);
      active.add(head);
      prevHead = head;
    }
    for (const n of seen) explored.add(n);
  }
  return null;
}

/**
 * Structural validation matching src/opendaisugi/dag.py (check_dag).
 */
export function validateDag(dag) {
  const errors = [];
  if (!dag || typeof dag !== 'object' || !Array.isArray(dag.steps)) {
    return { valid: false, errors: [{ stage: 'schema', message: 'DAG must contain a steps array' }] };
  }

  const seen = new Set();
  const dupes = [];
  for (const step of dag.steps) {
    if (!step.id || typeof step.id !== 'string') {
      errors.push({ stage: 'schema', message: 'Every step must have a non-empty string id' });
      continue;
    }
    if (seen.has(step.id) && !dupes.includes(step.id)) {
      dupes.push(step.id);
    }
    seen.add(step.id);
  }
  for (const dup of dupes) {
    errors.push({
      stage: 'dag',
      message: `Duplicate step id '${dup}': step ids must be unique`,
      step: dup,
    });
  }
  if (errors.length > 0) return { valid: false, errors };

  for (const step of dag.steps) {
    for (const dep of step.depends_on || []) {
      if (!seen.has(dep)) {
        errors.push({
          stage: 'dag',
          message: `Step '${step.id}' depends on unknown step '${dep}'`,
          step: step.id,
          missing_dep: dep,
        });
      }
    }
  }
  if (errors.length > 0) return { valid: false, errors };

  const cycle = findCycle(dag.steps);
  if (cycle) {
    const loopDisplay = [...cycle, cycle[0]].join(' -> ');
    errors.push({
      stage: 'dag',
      message: `Plan contains a cycle: ${loopDisplay}`,
      cycle,
    });
  }

  return { valid: errors.length === 0, errors };
}

/**
 * Topological generations matching src/opendaisugi/dag.py (_generations).
 * Throws on cycle.
 */
export function topologicalLevels(dag) {
  const check = validateDag(dag);
  if (!check.valid) {
    throw new Error(check.errors[0].message);
  }
  const succ = buildGraph(dag.steps);
  const indegree = new Map();
  for (const n of succ.keys()) indegree.set(n, 0);
  for (const [, children] of succ.entries()) {
    for (const c of children) indegree.set(c, (indegree.get(c) || 0) + 1);
  }

  let zero = [];
  const left = new Map();
  for (const [n, d] of indegree.entries()) {
    if (d === 0) zero.push(n);
    else left.set(n, d);
  }

  const out = [];
  while (zero.length > 0) {
    const current = zero;
    zero = [];
    for (const node of current) {
      for (const child of succ.get(node) || []) {
        const nextDeg = left.get(child) - 1;
        if (nextDeg === 0) {
          zero.push(child);
          left.delete(child);
        } else {
          left.set(child, nextDeg);
        }
      }
    }
    out.push(current);
  }
  if (left.size > 0) {
    throw new Error('Plan has a cycle');
  }
  return out;
}

export function wouldCreateCycle(dag, fromId, toId) {
  if (!fromId || !toId) return { createsCycle: false, cycle: null };
  if (fromId === toId) return { createsCycle: true, cycle: [fromId, toId] };

  const copy = cloneDag(dag);
  const target = copy.steps.find((s) => s.id === toId);
  if (!target) return { createsCycle: false, cycle: null };
  if (!target.depends_on.includes(fromId)) {
    target.depends_on.push(fromId);
  }
  const cycle = findCycle(copy.steps);
  return { createsCycle: cycle !== null, cycle };
}

export function addEdgeSafe(dag, fromId, toId) {
  if (fromId === toId) {
    return {
      ok: false,
      dag,
      error: `Cycle refused: self-loop ${fromId} -> ${toId}`,
      cycle: [fromId, toId],
    };
  }
  const srcExists = dag.steps.some((s) => s.id === fromId);
  const dstExists = dag.steps.some((s) => s.id === toId);
  if (!srcExists || !dstExists) {
    return { ok: false, dag, error: `Unknown step in edge ${fromId} -> ${toId}` };
  }

  const existingDst = dag.steps.find((s) => s.id === toId);
  if (existingDst.depends_on.includes(fromId)) {
    return { ok: false, dag, error: `Edge ${fromId} -> ${toId} already exists` };
  }

  const check = wouldCreateCycle(dag, fromId, toId);
  if (check.createsCycle) {
    const loopPath = [...check.cycle, check.cycle[0]].join(' -> ');
    return {
      ok: false,
      dag,
      error: `Cycle refused: ${loopPath}`,
      cycle: check.cycle,
    };
  }

  const next = cloneDag(dag);
  const target = next.steps.find((s) => s.id === toId);
  target.depends_on.push(fromId);
  return { ok: true, dag: next };
}

export function removeEdge(dag, fromId, toId) {
  const next = cloneDag(dag);
  const target = next.steps.find((s) => s.id === toId);
  if (target) {
    target.depends_on = target.depends_on.filter((d) => d !== fromId);
  }
  return next;
}

export function addNodeToDag(dag, tierKey = 'frontier_llm') {
  const meta = TIERS[tierKey] || TIERS.frontier_llm;
  const next = cloneDag(dag);
  const basePrefix =
    tierKey === 'human'
      ? 'approve'
      : tierKey === 'cpu_arc_script'
        ? 'arc-step'
        : tierKey === 'plain_script'
          ? 'script'
          : tierKey === 'pathway'
            ? 'pathway'
            : 'reason';
  let idx = next.steps.length + 1;
  let id = `${basePrefix}-${idx}`;
  while (next.steps.some((s) => s.id === id)) {
    idx += 1;
    id = `${basePrefix}-${idx}`;
  }

  const maxX = next.steps.reduce((acc, s) => Math.max(acc, s.x || 0), 40);
  const y = 90 + ((next.steps.length % 3) * 165);

  const defaultBody =
    tierKey === 'cpu_arc_script'
      ? `def solve(params):\n    # Synthesized CPU-ARC pure-stdlib routine\n    return {"ok": True, "item": params.get("id")}`
      : tierKey === 'plain_script'
        ? `#!/usr/bin/env python3\n# Verified deterministic script under Z3 envelope\nimport json, sys\nprint(json.dumps({"status": "ok"}))`
        : tierKey === 'human'
          ? 'Approve proceeding to the next stage?'
          : tierKey === 'pathway'
            ? 'pathway: signed://garden/standard-check@v1'
            : 'Inspect inputs, verify constraints, and emit structured JSON matching output schema.';

  const newStep = {
    id,
    label: `New ${meta.short.replace(' · $0', '')} ${idx}`,
    kind: meta.kind,
    tier: meta.id,
    depends_on: [],
    inputs: ['workspace/in.json'],
    outputs: [`workspace/out/${id}.json`],
    envelope_scope: {
      file_read: ['workspace/**'],
      file_write: ['workspace/out/**'],
      network: false,
      shell_allowlist: meta.kind === 'script' ? [`scripts/${id}.py`] : [],
      max_execution_time_s: meta.kind === 'human' ? 0 : 120,
    },
    cost_usd: meta.defaultCostUsd,
    baseline_cost_usd: meta.kind === 'human' ? 0 : Math.max(meta.defaultCostUsd, 0.036),
    tokens: meta.defaultTokens,
    baseline_tokens: meta.kind === 'human' ? 0 : Math.max(meta.defaultTokens, 2600),
    latency_ms: meta.defaultLatencyMs,
    shadow_checks:
      tierKey === 'cpu_arc_script' || tierKey === 'plain_script' || tierKey === 'pathway'
        ? { passed: 20, total: 20, misses: 0 }
        : tierKey === 'local_llm'
          ? { passed: 19, total: 20, misses: 1 }
          : { passed: 0, total: 0, misses: 0 },
    body: defaultBody,
    x: next.steps.length === 0 ? 90 : Math.min(maxX + 280, 1180),
    y,
  };

  next.steps.push(newStep);
  return { dag: next, node: newStep };
}

export function removeNodeFromDag(dag, nodeId) {
  const next = cloneDag(dag);
  next.steps = next.steps.filter((s) => s.id !== nodeId);
  for (const s of next.steps) {
    s.depends_on = s.depends_on.filter((d) => d !== nodeId);
  }
  return next;
}

export function autoLayoutDag(dag) {
  const next = cloneDag(dag);
  const levels = topologicalLevels(next);
  const colGap = 310;
  const rowGap = 190;
  const startX = 64;
  const startY = 64;

  const byId = new Map(next.steps.map((s) => [s.id, s]));
  levels.forEach((gen, colIdx) => {
    gen.forEach((id, rowIdx) => {
      const node = byId.get(id);
      if (node) {
        node.x = startX + colIdx * colGap;
        node.y = startY + rowIdx * rowGap;
      }
    });
  });
  return next;
}

/**
 * Promote node down 1 JIT tier (Frontier -> Local -> CPU-ARC Script $0 -> Plain Script $0).
 */
export function promoteNodeTier(dag, nodeId) {
  const next = cloneDag(dag);
  const node = next.steps.find((s) => s.id === nodeId);
  if (!node) return { ok: false, dag, message: `Node '${nodeId}' not found` };

  const curIdx = TIER_ORDER.indexOf(node.tier);
  if (curIdx === -1) {
    return {
      ok: false,
      dag,
      message: `Tier '${node.tier}' is not on the automatic JIT promotion ladder`,
    };
  }
  if (curIdx >= TIER_ORDER.length - 1) {
    return {
      ok: false,
      dag,
      message: `'${node.label}' is already at the lowest $0 tier (Plain Script)`,
    };
  }

  const prevTier = node.tier;
  const nextTier = TIER_ORDER[curIdx + 1];
  const meta = TIERS[nextTier];

  node.tier = nextTier;
  node.kind = meta.kind;
  node.baseline_cost_usd = Math.max(node.baseline_cost_usd || 0, node.cost_usd || 0.038);
  node.baseline_tokens = Math.max(node.baseline_tokens || 0, node.tokens || 2800);

  if (nextTier === 'local_llm') {
    node.cost_usd = 0.004;
    node.tokens = Math.round(node.baseline_tokens * 0.55);
    node.latency_ms = Math.max(900, Math.round((node.latency_ms || 3600) * 0.5));
    node.shadow_checks = { passed: 19, total: 20, misses: 0 };
  } else if (nextTier === 'cpu_arc_script') {
    node.cost_usd = 0;
    node.tokens = 0;
    node.latency_ms = 34;
    node.shadow_checks = { passed: 20, total: 20, misses: 0 };
    if (!node.envelope_scope.shell_allowlist.includes(`scripts/arc_${node.id}.py`)) {
      node.envelope_scope.shell_allowlist.push(`scripts/arc_${node.id}.py`);
    }
    node.body =
      `# CPU-ARC synthesized pure-stdlib script (ADR-0036)\n` +
      `# Verified on 10 stored calls + 10 held-out variants (20/20 PASS)\n` +
      `def solve(params):\n` +
      `    records = params.get("items", [])\n` +
      `    return {"step": "${node.id}", "count": len(records), "verified": True}`;
  } else if (nextTier === 'plain_script') {
    node.cost_usd = 0;
    node.tokens = 0;
    node.latency_ms = 18;
    node.shadow_checks = { passed: 20, total: 20, misses: 0 };
    node.body =
      `#!/usr/bin/env python3\n` +
      `# Promoted deterministic plain script ($0, zero extractor)\n` +
      `import json\n` +
      `print(json.dumps({"step": "${node.id}", "deterministic": True}))`;
  }

  return {
    ok: true,
    dag: next,
    prevTier,
    nextTier,
    message: `Promoted '${node.label}': ${TIERS[prevTier].short} -> ${meta.short} (shadow checks ${node.shadow_checks.passed}/${node.shadow_checks.total})`,
  };
}

/**
 * Demote node up 1 JIT tier (fail-closed deoptimization on miss).
 */
export function demoteNodeTier(dag, nodeId, reason = 'shadow-check miss bar exceeded') {
  const next = cloneDag(dag);
  const node = next.steps.find((s) => s.id === nodeId);
  if (!node) return { ok: false, dag, message: `Node '${nodeId}' not found` };

  const curIdx = TIER_ORDER.indexOf(node.tier);
  if (curIdx <= 0) {
    return {
      ok: false,
      dag,
      message: `'${node.label}' is already at Frontier LLM (or a human approval, which cannot be demoted)`,
    };
  }

  const prevTier = node.tier;
  const nextTier = TIER_ORDER[curIdx - 1];
  const meta = TIERS[nextTier];

  node.tier = nextTier;
  node.kind = meta.kind;
  if (nextTier === 'frontier_llm') {
    node.cost_usd = node.baseline_cost_usd || meta.defaultCostUsd;
    node.tokens = node.baseline_tokens || meta.defaultTokens;
    node.latency_ms = 4100;
    node.shadow_checks = { passed: 0, total: 0, misses: 0 };
  } else if (nextTier === 'local_llm') {
    node.cost_usd = 0.004;
    node.tokens = Math.round((node.baseline_tokens || 2400) * 0.6);
    node.latency_ms = 1950;
    node.shadow_checks = { passed: 10, total: 10, misses: 0 };
  } else if (nextTier === 'cpu_arc_script') {
    node.cost_usd = 0;
    node.tokens = 0;
    node.latency_ms = 42;
    node.shadow_checks = { passed: 10, total: 10, misses: 0 };
  }

  return {
    ok: true,
    dag: next,
    prevTier,
    nextTier,
    demoted: true,
    message: `Deoptimized '${node.label}' (${reason}): ${TIERS[prevTier].short} -> ${meta.short}`,
  };
}

/**
 * Simulate a shadow-check mismatch on a compiled/local node.
 * ADR-0036: when misses in the last 10 checks cross the bar (>= 2), auto-demote up 1 tier.
 */
export function simulateMiss(dag, nodeId) {
  const next = cloneDag(dag);
  const node = next.steps.find((s) => s.id === nodeId);
  if (!node) return { ok: false, dag, message: `Node '${nodeId}' not found` };

  const curIdx = TIER_ORDER.indexOf(node.tier);
  if (curIdx <= 0) {
    return {
      ok: false,
      dag,
      message: `'${node.label}' is already at Frontier LLM or Human approval (no compiled rule to demote)`,
    };
  }

  const sc = node.shadow_checks || { passed: 10, total: 10, misses: 0 };
  const total = Math.max(sc.total || 10, 10);
  const nextMisses = (sc.misses || 0) + 1;
  const nextPassed = Math.max(0, total - nextMisses);
  node.shadow_checks = { passed: nextPassed, total, misses: nextMisses };

  if (nextMisses >= 2) {
    const demoted = demoteNodeTier(next, nodeId, `${nextMisses}/${total} shadow misses`);
    return {
      ...demoted,
      misses: nextMisses,
    };
  }

  return {
    ok: true,
    dag: next,
    demoted: false,
    misses: nextMisses,
    message: `Shadow miss recorded on '${node.label}' (${nextPassed}/${total} passing; 1 more miss triggers auto-demote)`,
  };
}

/**
 * Fold two adjacent linearly-linked $0 script steps (plain_script / cpu_arc_script)
 * into a single fused $0 script step, preserving acyclicity and all downstream edges.
 */
export function foldAdjacentScripts(dag) {
  const isZeroScript = (s) => s.tier === 'plain_script' || s.tier === 'cpu_arc_script';
  const dependents = new Map();
  for (const s of dag.steps) dependents.set(s.id, []);
  for (const s of dag.steps) {
    for (const d of s.depends_on) {
      if (dependents.has(d)) dependents.get(d).push(s.id);
    }
  }

  // Find a pair (A -> B) where both are $0 scripts, A's only child is B, and B's only parent is A
  let pair = null;
  for (const b of dag.steps) {
    if (!isZeroScript(b)) continue;
    if (b.depends_on.length !== 1) continue;
    const aId = b.depends_on[0];
    const a = dag.steps.find((s) => s.id === aId);
    if (!a || !isZeroScript(a)) continue;
    if ((dependents.get(a.id) || []).length !== 1) continue;
    pair = [a, b];
    break;
  }

  if (!pair) {
    return {
      ok: false,
      dag,
      message: 'No adjacent linear $0 script pair available to fold (promote an LLM step first or wire two $0 scripts)',
    };
  }

  const [a, b] = pair;
  const next = cloneDag(dag);
  const fusedId = `${a.id}-x-${b.id}`.slice(0, 36);
  const fused = {
    id: fusedId,
    label: `Fused: ${a.label} + ${b.label}`,
    kind: 'script',
    tier: a.tier === 'plain_script' && b.tier === 'plain_script' ? 'plain_script' : 'cpu_arc_script',
    depends_on: [...a.depends_on],
    inputs: [...new Set([...a.inputs, ...b.inputs.filter((x) => !a.outputs.includes(x))])],
    outputs: [...b.outputs],
    envelope_scope: {
      file_read: [...new Set([...a.envelope_scope.file_read, ...b.envelope_scope.file_read])],
      file_write: [...new Set([...a.envelope_scope.file_write, ...b.envelope_scope.file_write])],
      network: Boolean(a.envelope_scope.network || b.envelope_scope.network),
      shell_allowlist: [
        ...new Set([...a.envelope_scope.shell_allowlist, ...b.envelope_scope.shell_allowlist]),
      ],
      max_execution_time_s: Math.max(
        a.envelope_scope.max_execution_time_s || 60,
        b.envelope_scope.max_execution_time_s || 60
      ),
    },
    cost_usd: 0,
    baseline_cost_usd: Number(((a.baseline_cost_usd || 0) + (b.baseline_cost_usd || 0)).toFixed(4)),
    tokens: 0,
    baseline_tokens: (a.baseline_tokens || 0) + (b.baseline_tokens || 0),
    latency_ms: Math.max(15, Math.round(((a.latency_ms || 30) + (b.latency_ms || 30)) * 0.72)),
    shadow_checks: { passed: 20, total: 20, misses: 0 },
    body: `# Fused $0 pipeline: ${a.id} -> ${b.id}\n# Stage 1 (${a.id}):\n${a.body}\n\n# Stage 2 (${b.id}):\n${b.body}`,
    x: Math.round(((a.x || 100) + (b.x || 380)) / 2),
    y: Math.round(((a.y || 120) + (b.y || 120)) / 2),
  };

  const insertIdx = next.steps.findIndex((s) => s.id === a.id);
  next.steps = next.steps.filter((s) => s.id !== a.id && s.id !== b.id);
  next.steps.splice(insertIdx, 0, fused);

  for (const s of next.steps) {
    s.depends_on = s.depends_on.map((d) => (d === b.id ? fused.id : d));
  }

  const savedMs = (a.latency_ms || 0) + (b.latency_ms || 0) - fused.latency_ms;
  return {
    ok: true,
    dag: next,
    fusedId: fused.id,
    message: `Folded '${a.label}' + '${b.label}' into 1 fused $0 script (-${savedMs} ms overhead)`,
  };
}

export function computeDagCost(dag) {
  let baselineFrontierUsd = 0;
  let compiledUsd = 0;
  let baselineTokens = 0;
  let totalTokens = 0;
  let totalLatencyMs = 0;
  let boundedNodes = 0;
  let zeroCostNodes = 0;

  for (const s of dag.steps || []) {
    const baseUsd = typeof s.baseline_cost_usd === 'number' ? s.baseline_cost_usd : s.cost_usd || 0;
    const curUsd = typeof s.cost_usd === 'number' ? s.cost_usd : 0;
    baselineFrontierUsd += baseUsd;
    compiledUsd += curUsd;
    baselineTokens += typeof s.baseline_tokens === 'number' ? s.baseline_tokens : s.tokens || 0;
    totalTokens += typeof s.tokens === 'number' ? s.tokens : 0;
    totalLatencyMs += typeof s.latency_ms === 'number' ? s.latency_ms : 0;

    if (
      s.envelope_scope &&
      (Array.isArray(s.envelope_scope.file_read) || Array.isArray(s.envelope_scope.file_write))
    ) {
      boundedNodes += 1;
    }
    if (TIERS[s.tier]?.compiledZeroCost) {
      zeroCostNodes += 1;
    }
  }

  const savedUsd = Math.max(0, baselineFrontierUsd - compiledUsd);
  const savedPct = baselineFrontierUsd > 0 ? Math.round((savedUsd / baselineFrontierUsd) * 100) : 0;

  return {
    baselineFrontierUsd: Number(baselineFrontierUsd.toFixed(4)),
    compiledUsd: Number(compiledUsd.toFixed(4)),
    savedUsd: Number(savedUsd.toFixed(4)),
    savedPct,
    baselineTokens,
    totalTokens,
    totalLatencyMs,
    boundedNodes,
    zeroCostNodes,
    totalNodes: (dag.steps || []).length,
  };
}

/* ---------------- Lossless dag.v1 JSON & YAML Serialization ---------------- */

export function serializeDagJson(dag) {
  return JSON.stringify(dag, null, 2);
}

export function parseDagJson(text) {
  const parsed = JSON.parse(text);
  const check = validateDag(parsed);
  if (!check.valid) {
    throw new Error(check.errors.map((e) => e.message).join('; '));
  }
  return parsed;
}

function yamlScalar(val) {
  if (val === null || val === undefined) return 'null';
  if (Array.isArray(val)) return val.length === 0 ? '[]' : JSON.stringify(val);
  if (typeof val === 'object') return Object.keys(val).length === 0 ? '{}' : JSON.stringify(val);
  if (typeof val === 'boolean' || typeof val === 'number') return String(val);
  const str = String(val);
  if (
    str === '' ||
    /^(true|false|null|~)$/i.test(str) ||
    /^-?\d+(\.\d+)?$/.test(str) ||
    /[:#\[\]{}&*!|>'"%@`\n\r]/.test(str) ||
    /^\s|\s$/.test(str)
  ) {
    return JSON.stringify(str);
  }
  return str;
}

function writeYamlValue(val, indent) {
  const pad = ' '.repeat(indent);
  if (Array.isArray(val)) {
    if (val.length === 0) return '[]';
    const lines = [];
    for (const item of val) {
      if (item !== null && typeof item === 'object' && !Array.isArray(item)) {
        const entries = Object.entries(item);
        if (entries.length === 0) {
          lines.push(`${pad}- {}`);
        } else {
          entries.forEach(([k, v], idx) => {
            const prefix = idx === 0 ? `${pad}- ${k}:` : `${pad}  ${k}:`;
            if (typeof v === 'string' && v.includes('\n')) {
              const blockPad = ' '.repeat(indent + 4);
              const blockBody = v.split('\n').map((l) => `${blockPad}${l}`).join('\n');
              lines.push(`${prefix} |\n${blockBody}`);
            } else if (Array.isArray(v) && v.length > 0) {
              lines.push(`${prefix}\n${writeYamlValue(v, indent + 4)}`);
            } else if (v !== null && typeof v === 'object' && !Array.isArray(v)) {
              lines.push(`${prefix}\n${writeYamlValue(v, indent + 4)}`);
            } else {
              lines.push(`${prefix} ${yamlScalar(v)}`);
            }
          });
        }
      } else {
        lines.push(`${pad}- ${yamlScalar(item)}`);
      }
    }
    return lines.join('\n');
  }

  if (val !== null && typeof val === 'object') {
    const entries = Object.entries(val);
    if (entries.length === 0) return '{}';
    const lines = [];
    for (const [k, v] of entries) {
      if (typeof v === 'string' && v.includes('\n')) {
        const blockPad = ' '.repeat(indent + 2);
        const blockBody = v.split('\n').map((l) => `${blockPad}${l}`).join('\n');
        lines.push(`${pad}${k}: |\n${blockBody}`);
      } else if (Array.isArray(v) && v.length > 0) {
        lines.push(`${pad}${k}:\n${writeYamlValue(v, indent + 2)}`);
      } else if (v !== null && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length > 0) {
        lines.push(`${pad}${k}:\n${writeYamlValue(v, indent + 2)}`);
      } else {
        lines.push(`${pad}${k}: ${yamlScalar(v)}`);
      }
    }
    return lines.join('\n');
  }

  return `${pad}${yamlScalar(val)}`;
}

export function serializeDagYaml(dag) {
  return `${writeYamlValue(dag, 0)}\n`;
}

function parseScalarValue(raw) {
  const s = raw.trim();
  if (s === '[]') return [];
  if (s === '{}') return {};
  if (s === 'null' || s === '~') return null;
  if (s === 'true') return true;
  if (s === 'false') return false;
  if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
  if (s.startsWith('"') && s.endsWith('"')) {
    return JSON.parse(s);
  }
  if (s.startsWith("'") && s.endsWith("'")) {
    return s.slice(1, -1).replace(/''/g, "'");
  }
  if (s.startsWith('[') && s.endsWith(']')) {
    const inner = s.slice(1, -1).trim();
    if (!inner) return [];
    return inner.split(',').map((part) => parseScalarValue(part));
  }
  return s;
}

function splitKeyVal(text) {
  let inDouble = false;
  let inSingle = false;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '"' && !inSingle && text[i - 1] !== '\\') inDouble = !inDouble;
    else if (ch === "'" && !inDouble) inSingle = !inSingle;
    else if (ch === ':' && !inDouble && !inSingle) {
      if (i === text.length - 1 || text[i + 1] === ' ') {
        return [text.slice(0, i).trim(), text.slice(i + 1).trim()];
      }
    }
  }
  return null;
}

/**
 * Self-contained parser for dag.v1 YAML documents (mappings, lists, inline arrays,
 * quoted scalars, and literal `|` multiline blocks). Zero dependencies.
 */
export function parseDagYaml(yamlText) {
  const rawLines = yamlText.replace(/\r\n/g, '\n').split('\n');
  let i = 0;

  function skipIgnorable() {
    while (i < rawLines.length) {
      const trimmed = rawLines[i].trim();
      if (trimmed === '' || trimmed.startsWith('#')) {
        i += 1;
      } else {
        break;
      }
    }
  }

  function indentOf(line) {
    let n = 0;
    while (n < line.length && line[n] === ' ') n += 1;
    return n;
  }

  function readBlockScalar(minIndent) {
    const blockLines = [];
    let baseIndent = null;
    while (i < rawLines.length) {
      const line = rawLines[i];
      if (line.trim() === '') {
        blockLines.push('');
        i += 1;
        continue;
      }
      const ind = indentOf(line);
      if (ind < minIndent) break;
      if (baseIndent === null) baseIndent = ind;
      if (ind < baseIndent) break;
      blockLines.push(line.slice(baseIndent));
      i += 1;
    }
    while (blockLines.length > 0 && blockLines[blockLines.length - 1] === '') {
      blockLines.pop();
    }
    return blockLines.join('\n');
  }

  function parseNode(expectedIndent) {
    skipIgnorable();
    if (i >= rawLines.length) return {};
    const first = rawLines[i];
    const ind = indentOf(first);
    if (ind < expectedIndent) return {};
    if (first.slice(ind).startsWith('- ') || first.slice(ind) === '-') {
      return parseSeq(ind);
    }
    return parseMap(ind);
  }

  function parseSeq(seqIndent) {
    const arr = [];
    while (i < rawLines.length) {
      skipIgnorable();
      if (i >= rawLines.length) break;
      const line = rawLines[i];
      const ind = indentOf(line);
      if (ind < seqIndent) break;
      const rest = line.slice(ind);
      if (ind !== seqIndent || (!rest.startsWith('- ') && rest !== '-')) break;

      const afterDash = rest.length > 2 ? rest.slice(2) : '';
      const kv = afterDash ? splitKeyVal(afterDash) : null;
      i += 1;

      if (kv) {
        const obj = {};
        const [k, vRaw] = kv;
        if (vRaw === '|') {
          obj[k] = readBlockScalar(seqIndent + 3);
        } else if (vRaw === '') {
          obj[k] = parseNode(seqIndent + 3);
        } else {
          obj[k] = parseScalarValue(vRaw);
        }
        // Parse remaining keys of this object at seqIndent + 2
        const tail = parseMap(seqIndent + 2, true);
        Object.assign(obj, tail);
        arr.push(obj);
      } else if (afterDash === '') {
        arr.push(parseNode(seqIndent + 2));
      } else {
        arr.push(parseScalarValue(afterDash));
      }
    }
    return arr;
  }

  function parseMap(mapIndent, allowEmpty = false) {
    const obj = {};
    while (i < rawLines.length) {
      skipIgnorable();
      if (i >= rawLines.length) break;
      const line = rawLines[i];
      const ind = indentOf(line);
      if (ind < mapIndent) break;
      if (ind > mapIndent) {
        if (allowEmpty) break;
        throw new Error(`Unexpected indentation at line ${i + 1}`);
      }
      const trimmed = line.slice(ind);
      if (trimmed.startsWith('- ')) break;
      const kv = splitKeyVal(trimmed);
      if (!kv) {
        throw new Error(`Invalid YAML mapping at line ${i + 1}: ${trimmed}`);
      }
      const [k, vRaw] = kv;
      i += 1;
      if (vRaw === '|') {
        obj[k] = readBlockScalar(mapIndent + 1);
      } else if (vRaw === '') {
        const nextLineIdx = i;
        skipIgnorable();
        if (i < rawLines.length && indentOf(rawLines[i]) > mapIndent) {
          obj[k] = parseNode(indentOf(rawLines[i]));
        } else {
          i = nextLineIdx;
          obj[k] = null;
        }
      } else {
        obj[k] = parseScalarValue(vRaw);
      }
    }
    return obj;
  }

  const parsed = parseNode(0);
  const check = validateDag(parsed);
  if (!check.valid) {
    throw new Error(check.errors.map((e) => e.message).join('; '));
  }
  return parsed;
}

/* ---------------- 3 Preloaded Realistic Sample DAGs ---------------- */

export const SAMPLE_DAGS = [
  {
    schema: 'dag.v1',
    name: 'daily-release-pipeline',
    description: 'Daily Code-Review & Release Pipeline: deterministic lint + CPU-ARC header checks + LLM risk review + human tag approval.',
    envelope: {
      file_read: ['repo/**'],
      file_write: ['repo/dist/**', 'repo/CHANGELOG.md'],
      network: false,
      shell_allowlist: ['scripts/fetch_diff.py', 'scripts/lint_check.py', 'scripts/arc_license.py', 'scripts/tag_bundle.py'],
      max_execution_time_s: 300,
    },
    steps: [
      {
        id: 'fetch-pr-diff',
        label: 'Fetch PR Diff',
        kind: 'script',
        tier: 'plain_script',
        depends_on: [],
        inputs: ['repo/.git/HEAD'],
        outputs: ['dist/diff.patch'],
        envelope_scope: {
          file_read: ['repo/**'],
          file_write: ['dist/diff.patch'],
          network: false,
          shell_allowlist: ['scripts/fetch_diff.py'],
          max_execution_time_s: 30,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.015,
        tokens: 0,
        baseline_tokens: 1100,
        latency_ms: 45,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'git diff origin/master..HEAD > dist/diff.patch',
        x: 60,
        y: 165,
      },
      {
        id: 'lint-typecheck',
        label: 'Lint & Typecheck',
        kind: 'script',
        tier: 'plain_script',
        depends_on: ['fetch-pr-diff'],
        inputs: ['dist/diff.patch'],
        outputs: ['dist/lint.json'],
        envelope_scope: {
          file_read: ['repo/src/**'],
          file_write: ['dist/lint.json'],
          network: false,
          shell_allowlist: ['scripts/lint_check.py'],
          max_execution_time_s: 90,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.018,
        tokens: 0,
        baseline_tokens: 1300,
        latency_ms: 190,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'uv run ruff check . && uv run pytest -q --maxfail=1',
        x: 360,
        y: 65,
      },
      {
        id: 'check-license-headers',
        label: 'License & Attribution Audit',
        kind: 'script',
        tier: 'cpu_arc_script',
        depends_on: ['fetch-pr-diff'],
        inputs: ['dist/diff.patch'],
        outputs: ['dist/license_audit.json'],
        envelope_scope: {
          file_read: ['dist/diff.patch'],
          file_write: ['dist/license_audit.json'],
          network: false,
          shell_allowlist: ['scripts/arc_license.py'],
          max_execution_time_s: 20,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.044,
        tokens: 0,
        baseline_tokens: 3100,
        latency_ms: 28,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'def solve(params):\n    bad = [f for f in params["files"] if "Co-Authored-By" in f["text"]]\n    return {"pass": len(bad) == 0, "flagged": bad}',
        x: 360,
        y: 265,
      },
      {
        id: 'review-diff-risks',
        label: 'Review Security & Regression Risks',
        kind: 'llm',
        tier: 'frontier_llm',
        depends_on: ['lint-typecheck', 'check-license-headers'],
        inputs: ['dist/diff.patch', 'dist/lint.json'],
        outputs: ['dist/risk_report.json'],
        envelope_scope: {
          file_read: ['dist/**'],
          file_write: ['dist/risk_report.json'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 120,
        },
        cost_usd: 0.056,
        baseline_cost_usd: 0.056,
        tokens: 4120,
        baseline_tokens: 4120,
        latency_ms: 4600,
        shadow_checks: { passed: 0, total: 0, misses: 0 },
        body: 'Inspect patch for fail-open security regressions, race conditions, and Z3 invariant violations. Emit strict JSON.',
        x: 680,
        y: 95,
      },
      {
        id: 'draft-changelog',
        label: 'Draft Release Notes',
        kind: 'llm',
        tier: 'local_llm',
        depends_on: ['check-license-headers'],
        inputs: ['dist/diff.patch'],
        outputs: ['dist/notes.md'],
        envelope_scope: {
          file_read: ['dist/diff.patch'],
          file_write: ['dist/notes.md'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 60,
        },
        cost_usd: 0.004,
        baseline_cost_usd: 0.032,
        tokens: 1640,
        baseline_tokens: 2400,
        latency_ms: 1750,
        shadow_checks: { passed: 19, total: 20, misses: 1 },
        body: 'Summarize user-visible changes in plain STE100 English, 1 bullet per commit, no em-dashes.',
        x: 680,
        y: 290,
      },
      {
        id: 'release-approval',
        label: 'Owner Release Sign-Off',
        kind: 'human',
        tier: 'human',
        depends_on: ['review-diff-risks', 'draft-changelog'],
        inputs: ['dist/risk_report.json', 'dist/notes.md'],
        outputs: ['dist/release_approved.json'],
        envelope_scope: {
          file_read: ['dist/**'],
          file_write: ['dist/release_approved.json'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 0,
        },
        cost_usd: 0,
        baseline_cost_usd: 0,
        tokens: 0,
        baseline_tokens: 0,
        latency_ms: 0,
        shadow_checks: { passed: 0, total: 0, misses: 0 },
        body: 'Approve building release tarball for today?',
        x: 995,
        y: 175,
      },
      {
        id: 'tag-and-bundle',
        label: 'Build Verified Release Bundle',
        kind: 'script',
        tier: 'plain_script',
        depends_on: ['release-approval'],
        inputs: ['dist/release_approved.json', 'dist/notes.md'],
        outputs: ['dist/release.tar.gz'],
        envelope_scope: {
          file_read: ['repo/**'],
          file_write: ['repo/dist/**'],
          network: false,
          shell_allowlist: ['scripts/tag_bundle.py'],
          max_execution_time_s: 180,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.012,
        tokens: 0,
        baseline_tokens: 800,
        latency_ms: 340,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'scripts/tag_bundle.py --notes dist/notes.md --out dist/release.tar.gz',
        x: 1290,
        y: 175,
      },
    ],
  },
  {
    schema: 'dag.v1',
    name: 'pando-corpus-tending',
    description: 'Pando Corpus Tending DAG: scan captured transcripts, mask secrets, summarize threads (CPU-ARC promotion candidate), verify ID retention, and index.',
    envelope: {
      file_read: ['pando/raw/**'],
      file_write: ['pando/index/**', 'pando/summaries/**'],
      network: false,
      shell_allowlist: ['scripts/scan_sessions.py', 'scripts/mask_pii.py', 'scripts/arc_verify_ids.py', 'scripts/index_graph.py'],
      max_execution_time_s: 600,
    },
    steps: [
      {
        id: 'scan-sessions',
        label: 'Scan New Sessions',
        kind: 'script',
        tier: 'plain_script',
        depends_on: [],
        inputs: ['pando/raw/'],
        outputs: ['pando/work/batch.jsonl'],
        envelope_scope: {
          file_read: ['pando/raw/**'],
          file_write: ['pando/work/**'],
          network: false,
          shell_allowlist: ['scripts/scan_sessions.py'],
          max_execution_time_s: 45,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.012,
        tokens: 0,
        baseline_tokens: 900,
        latency_ms: 62,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'scripts/scan_sessions.py --since 24h --out pando/work/batch.jsonl',
        x: 60,
        y: 165,
      },
      {
        id: 'mask-secrets',
        label: 'Mask PII & Auth Tokens',
        kind: 'script',
        tier: 'plain_script',
        depends_on: ['scan-sessions'],
        inputs: ['pando/work/batch.jsonl'],
        outputs: ['pando/work/masked.jsonl'],
        envelope_scope: {
          file_read: ['pando/work/**'],
          file_write: ['pando/work/**'],
          network: false,
          shell_allowlist: ['scripts/mask_pii.py'],
          max_execution_time_s: 30,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.022,
        tokens: 0,
        baseline_tokens: 1600,
        latency_ms: 35,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'scripts/mask_pii.py --in pando/work/batch.jsonl --out pando/work/masked.jsonl',
        x: 365,
        y: 165,
      },
      {
        id: 'summarize-thread',
        label: 'Summarize Thread (Promote Me!)',
        kind: 'llm',
        tier: 'frontier_llm',
        depends_on: ['mask-secrets'],
        inputs: ['pando/work/masked.jsonl'],
        outputs: ['pando/summaries/threads.json'],
        envelope_scope: {
          file_read: ['pando/work/masked.jsonl'],
          file_write: ['pando/summaries/**'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 120,
        },
        cost_usd: 0.068,
        baseline_cost_usd: 0.068,
        tokens: 4950,
        baseline_tokens: 4950,
        latency_ms: 5100,
        shadow_checks: { passed: 0, total: 0, misses: 0 },
        body: 'Distill each session into 3 facts preserving every issue ID, file path, and ISO date verbatim.',
        x: 675,
        y: 70,
      },
      {
        id: 'extract-decisions',
        label: 'Extract Owner Decisions',
        kind: 'llm',
        tier: 'local_llm',
        depends_on: ['mask-secrets'],
        inputs: ['pando/work/masked.jsonl'],
        outputs: ['pando/summaries/decisions.json'],
        envelope_scope: {
          file_read: ['pando/work/masked.jsonl'],
          file_write: ['pando/summaries/**'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 90,
        },
        cost_usd: 0.005,
        baseline_cost_usd: 0.041,
        tokens: 1920,
        baseline_tokens: 3100,
        latency_ms: 1850,
        shadow_checks: { passed: 19, total: 20, misses: 1 },
        body: 'Extract explicit owner rulings with date and source thread ID using local Qwen3-32B under scavenger lease.',
        x: 675,
        y: 265,
      },
      {
        id: 'verify-id-retention',
        label: 'Verify ID & Date Retention',
        kind: 'script',
        tier: 'cpu_arc_script',
        depends_on: ['summarize-thread', 'extract-decisions'],
        inputs: ['pando/summaries/threads.json', 'pando/summaries/decisions.json'],
        outputs: ['pando/summaries/verified.json'],
        envelope_scope: {
          file_read: ['pando/summaries/**'],
          file_write: ['pando/summaries/verified.json'],
          network: false,
          shell_allowlist: ['scripts/arc_verify_ids.py'],
          max_execution_time_s: 20,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.036,
        tokens: 0,
        baseline_tokens: 2600,
        latency_ms: 29,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'def solve(params):\n    kept = [i for i in params["src_ids"] if i in params["summary_text"]]\n    return {"recall": len(kept) / max(1, len(params["src_ids"])), "ok": len(kept) == len(params["src_ids"])}',
        x: 990,
        y: 165,
      },
      {
        id: 'index-pando-graph',
        label: 'Update Pando Search Index',
        kind: 'pathway',
        tier: 'pathway',
        depends_on: ['verify-id-retention'],
        inputs: ['pando/summaries/verified.json'],
        outputs: ['pando/index/graph.sqlite'],
        envelope_scope: {
          file_read: ['pando/summaries/**'],
          file_write: ['pando/index/**'],
          network: false,
          shell_allowlist: ['scripts/index_graph.py'],
          max_execution_time_s: 60,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.025,
        tokens: 0,
        baseline_tokens: 1700,
        latency_ms: 54,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'pathway: signed://garden/pando-incremental-index@v3',
        x: 1295,
        y: 165,
      },
    ],
  },
  {
    schema: 'dag.v1',
    name: 'home-budget-audit',
    description: 'Home-Budget Ingest & Audit DAG (hledger): parse CSV statements, classify merchants at $0 CPU-ARC, reconcile transfers, flag anomalies, and commit after owner sign-off.',
    envelope: {
      file_read: ['budget/statements/**'],
      file_write: ['budget/staging/**', 'budget/2026.journal'],
      network: false,
      shell_allowlist: ['scripts/parse_csv.py', 'scripts/arc_merchants.py', 'scripts/commit_hledger.py'],
      max_execution_time_s: 180,
    },
    steps: [
      {
        id: 'parse-bank-csv',
        label: 'Parse Bank CSVs',
        kind: 'script',
        tier: 'plain_script',
        depends_on: [],
        inputs: ['budget/statements/*.csv'],
        outputs: ['budget/staging/raw_tx.json'],
        envelope_scope: {
          file_read: ['budget/statements/**'],
          file_write: ['budget/staging/**'],
          network: false,
          shell_allowlist: ['scripts/parse_csv.py'],
          max_execution_time_s: 20,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.016,
        tokens: 0,
        baseline_tokens: 1150,
        latency_ms: 24,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'scripts/parse_csv.py --dir budget/statements --out budget/staging/raw_tx.json',
        x: 60,
        y: 165,
      },
      {
        id: 'classify-merchants',
        label: 'Classify Merchants (CPU-ARC)',
        kind: 'script',
        tier: 'cpu_arc_script',
        depends_on: ['parse-bank-csv'],
        inputs: ['budget/staging/raw_tx.json'],
        outputs: ['budget/staging/categorized.json'],
        envelope_scope: {
          file_read: ['budget/staging/**'],
          file_write: ['budget/staging/categorized.json'],
          network: false,
          shell_allowlist: ['scripts/arc_merchants.py'],
          max_execution_time_s: 20,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.048,
        tokens: 0,
        baseline_tokens: 3450,
        latency_ms: 31,
        shadow_checks: { passed: 19, total: 20, misses: 1 },
        body: 'def solve(params):\n    rules = {"TRADER JOE": "expenses:groceries", "COSTCO": "expenses:household"}\n    return [{"id": tx["id"], "acct": rules.get(tx["merchant"], "expenses:uncategorized")} for tx in params["txs"]]',
        x: 365,
        y: 165,
      },
      {
        id: 'reconcile-transfers',
        label: 'Link Internal Transfers',
        kind: 'llm',
        tier: 'local_llm',
        depends_on: ['classify-merchants'],
        inputs: ['budget/staging/categorized.json'],
        outputs: ['budget/staging/reconciled.json'],
        envelope_scope: {
          file_read: ['budget/staging/**'],
          file_write: ['budget/staging/reconciled.json'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 60,
        },
        cost_usd: 0.003,
        baseline_cost_usd: 0.029,
        tokens: 1410,
        baseline_tokens: 2150,
        latency_ms: 1420,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'Match card payments and checking transfers within +/- 3 business days and equal magnitude.',
        x: 675,
        y: 85,
      },
      {
        id: 'detect-anomalies',
        label: 'Audit Subscriptions & Spikes',
        kind: 'llm',
        tier: 'frontier_llm',
        depends_on: ['classify-merchants'],
        inputs: ['budget/staging/categorized.json'],
        outputs: ['budget/staging/anomalies.json'],
        envelope_scope: {
          file_read: ['budget/staging/**'],
          file_write: ['budget/staging/anomalies.json'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 90,
        },
        cost_usd: 0.039,
        baseline_cost_usd: 0.039,
        tokens: 2890,
        baseline_tokens: 2890,
        latency_ms: 3400,
        shadow_checks: { passed: 0, total: 0, misses: 0 },
        body: 'Flag duplicate charges, unexpected recurring hikes (>15%), and uncategorized items above $50.',
        x: 675,
        y: 265,
      },
      {
        id: 'approve-ledger-commit',
        label: 'Approve Ledger Commit',
        kind: 'human',
        tier: 'human',
        depends_on: ['reconcile-transfers', 'detect-anomalies'],
        inputs: ['budget/staging/reconciled.json', 'budget/staging/anomalies.json'],
        outputs: ['budget/staging/approved.json'],
        envelope_scope: {
          file_read: ['budget/staging/**'],
          file_write: ['budget/staging/approved.json'],
          network: false,
          shell_allowlist: [],
          max_execution_time_s: 0,
        },
        cost_usd: 0,
        baseline_cost_usd: 0,
        tokens: 0,
        baseline_tokens: 0,
        latency_ms: 0,
        shadow_checks: { passed: 0, total: 0, misses: 0 },
        body: 'Append 47 balanced entries to budget/2026.journal?',
        x: 990,
        y: 165,
      },
      {
        id: 'write-hledger-journal',
        label: 'Append hledger Journal',
        kind: 'script',
        tier: 'plain_script',
        depends_on: ['approve-ledger-commit'],
        inputs: ['budget/staging/approved.json'],
        outputs: ['budget/2026.journal'],
        envelope_scope: {
          file_read: ['budget/staging/**'],
          file_write: ['budget/2026.journal'],
          network: false,
          shell_allowlist: ['scripts/commit_hledger.py'],
          max_execution_time_s: 30,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.011,
        tokens: 0,
        baseline_tokens: 720,
        latency_ms: 48,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'scripts/commit_hledger.py --verify-balance --append budget/2026.journal',
        x: 1295,
        y: 165,
      },
    ],
  },
];
