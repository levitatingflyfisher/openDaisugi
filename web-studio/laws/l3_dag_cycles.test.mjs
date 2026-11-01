import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const engineUrl = pathToFileURL(path.resolve(__dirname, '..', 'build', 'dag-engine.js')).href;

function makeDag(stepSpecs) {
  return {
    schema: 'dag.v1',
    name: 'test-dag',
    description: 'cycle test',
    envelope: {
      file_read: ['workspace/**'],
      file_write: ['workspace/out/**'],
      network: false,
      shell_allowlist: ['scripts/run.py'],
      max_execution_time_s: 120,
    },
    steps: stepSpecs.map(([id, depends_on = []], idx) => ({
      id,
      label: id,
      kind: 'script',
      tier: 'plain_script',
      depends_on,
      inputs: [],
      outputs: [`out/${id}.json`],
      envelope_scope: {
        file_read: ['workspace/**'],
        file_write: ['workspace/out/**'],
        network: false,
        shell_allowlist: ['scripts/run.py'],
        max_execution_time_s: 60,
      },
      cost_usd: 0,
      baseline_cost_usd: 0.02,
      tokens: 0,
      baseline_tokens: 1200,
      latency_ms: 80,
      shadow_checks: { passed: 10, total: 10, misses: 0 },
      body: 'print("ok")',
      x: 80 + idx * 180,
      y: 120,
    })),
  };
}

test('L3: cycle detector accepts empty, chain, diamond, multi-root, and all sample DAGs', async () => {
  const { validateDag, topologicalLevels, SAMPLE_DAGS } = await import(engineUrl);

  const validCases = [
    makeDag([]),
    makeDag([['a', []]]),
    makeDag([['a', []], ['b', ['a']], ['c', ['b']]]),
    makeDag([['a', []], ['b', ['a']], ['c', ['a']], ['d', ['b', 'c']]]),
    makeDag([['r1', []], ['r2', []], ['m1', ['r1']], ['m2', ['r2']], ['join', ['m1', 'm2']]]),
    ...SAMPLE_DAGS,
  ];

  for (const dag of validCases) {
    const res = validateDag(dag);
    assert.equal(res.valid, true, `expected valid DAG (${dag.name}), got errors: ${JSON.stringify(res.errors)}`);
    const levels = topologicalLevels(dag);
    const flat = levels.flat();
    assert.equal(flat.length, dag.steps.length);
  }
});

test('L3b: cycle detector deterministically rejects self-loops, 2-cycles, multi-node cycles, and disconnected cycles', async () => {
  const { validateDag, wouldCreateCycle, addEdgeSafe, topologicalLevels } = await import(engineUrl);

  const cyclicCases = [
    { name: 'self-loop', dag: makeDag([['a', ['a']]]) },
    { name: '2-node cycle', dag: makeDag([['a', ['b']], ['b', ['a']]]) },
    { name: '3-node cycle', dag: makeDag([['a', ['c']], ['b', ['a']], ['c', ['b']]]) },
    { name: 'disconnected cycle', dag: makeDag([['ok1', []], ['ok2', ['ok1']], ['x', ['z']], ['y', ['x']], ['z', ['y']]]) },
  ];

  for (const { name, dag } of cyclicCases) {
    const res1 = validateDag(dag);
    const res2 = validateDag(dag);
    assert.equal(res1.valid, false, `${name} must be rejected`);
    assert.ok(res1.errors.some((e) => e.stage === 'dag' && /cycle/i.test(e.message)), `${name} must report cycle`);
    assert.deepEqual(res1, res2, `${name} cycle detection must be deterministic`);
    assert.throws(() => topologicalLevels(dag), /cycle/i);
  }

  // Interactive edge guard must block creating a back-edge without mutating input DAG
  const chain = makeDag([['fetch', []], ['analyze', ['fetch']], ['publish', ['analyze']]]);
  const check = wouldCreateCycle(chain, 'publish', 'fetch');
  assert.equal(check.createsCycle, true);
  assert.ok(Array.isArray(check.cycle) && check.cycle.length >= 2);

  const attempted = addEdgeSafe(chain, 'publish', 'fetch');
  assert.equal(attempted.ok, false);
  assert.match(attempted.error, /cycle/i);
  assert.deepEqual(chain.steps.find((s) => s.id === 'fetch').depends_on, []);

  // Forward edge in same chain is allowed
  const okAdd = addEdgeSafe(chain, 'fetch', 'publish');
  assert.equal(okAdd.ok, true);
  assert.ok(okAdd.dag.steps.find((s) => s.id === 'publish').depends_on.includes('fetch'));
});
