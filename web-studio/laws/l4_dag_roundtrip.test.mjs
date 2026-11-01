import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const engineUrl = pathToFileURL(path.resolve(__dirname, '..', 'build', 'dag-engine.js')).href;

function assertDagPreserved(original, roundTripped, label) {
  assert.equal(roundTripped.schema, original.schema, `${label}: schema mismatch`);
  assert.equal(roundTripped.name, original.name, `${label}: name mismatch`);
  assert.equal(roundTripped.description, original.description, `${label}: description mismatch`);
  assert.deepEqual(roundTripped.envelope, original.envelope, `${label}: top-level Z3 envelope mismatch`);
  assert.equal(roundTripped.steps.length, original.steps.length, `${label}: step count mismatch`);

  for (let i = 0; i < original.steps.length; i++) {
    const a = original.steps[i];
    const b = roundTripped.steps[i];
    assert.equal(b.id, a.id, `${label} step ${i}: id`);
    assert.equal(b.label, a.label, `${label} step ${i}: label`);
    assert.equal(b.kind, a.kind, `${label} step ${i}: kind`);
    assert.equal(b.tier, a.tier, `${label} step ${i}: tier`);
    assert.deepEqual(b.depends_on, a.depends_on, `${label} step ${i}: edges/depends_on`);
    assert.deepEqual(b.inputs, a.inputs, `${label} step ${i}: inputs`);
    assert.deepEqual(b.outputs, a.outputs, `${label} step ${i}: outputs`);
    assert.deepEqual(b.envelope_scope, a.envelope_scope, `${label} step ${i}: Z3 envelope_scope`);
    assert.equal(b.cost_usd, a.cost_usd, `${label} step ${i}: cost_usd`);
    assert.equal(b.baseline_cost_usd, a.baseline_cost_usd, `${label} step ${i}: baseline_cost_usd`);
    assert.equal(b.tokens, a.tokens, `${label} step ${i}: tokens`);
    assert.equal(b.baseline_tokens, a.baseline_tokens, `${label} step ${i}: baseline_tokens`);
    assert.equal(b.latency_ms, a.latency_ms, `${label} step ${i}: latency_ms`);
    assert.deepEqual(b.shadow_checks, a.shadow_checks, `${label} step ${i}: shadow_checks`);
    assert.equal(b.body, a.body, `${label} step ${i}: body`);
    assert.equal(b.x, a.x, `${label} step ${i}: x`);
    assert.equal(b.y, a.y, `${label} step ${i}: y`);
  }
}

test('L4: DAG JSON and YAML round-trip preserves every node, edge, tier, and Z3 envelope bound', async () => {
  const {
    SAMPLE_DAGS,
    serializeDagJson,
    parseDagJson,
    serializeDagYaml,
    parseDagYaml,
    validateDag,
  } = await import(engineUrl);

  assert.ok(SAMPLE_DAGS.length >= 3, 'expected at least 3 preloaded sample DAGs');

  for (const sample of SAMPLE_DAGS) {
    const jsonText = serializeDagJson(sample);
    const fromJson = parseDagJson(jsonText);
    assert.equal(validateDag(fromJson).valid, true, `JSON round-trip invalid for ${sample.name}`);
    assertDagPreserved(sample, fromJson, `JSON(${sample.name})`);

    const yamlText = serializeDagYaml(sample);
    assert.match(yamlText, /^schema:\s*dag\.v1/m, `YAML must start with schema: dag.v1`);
    const fromYaml = parseDagYaml(yamlText);
    assert.equal(validateDag(fromYaml).valid, true, `YAML round-trip invalid for ${sample.name}`);
    assertDagPreserved(sample, fromYaml, `YAML(${sample.name})`);
  }
});

test('L4b: YAML/JSON round-trip preserves multiline script bodies and special characters', async () => {
  const { serializeDagYaml, parseDagYaml, serializeDagJson, parseDagJson } = await import(engineUrl);

  const custom = {
    schema: 'dag.v1',
    name: 'edge-case-dag',
    description: 'Checks quotes: "strict" & colons: true',
    envelope: {
      file_read: ['workspace/**', 'data/2026/*.csv'],
      file_write: ['workspace/out/**'],
      network: false,
      shell_allowlist: ['scripts/classify.py', 'scripts/audit.py'],
      max_execution_time_s: 300,
    },
    steps: [
      {
        id: 'extract-csv',
        label: 'Extract: Bank CSV (v2)',
        kind: 'script',
        tier: 'cpu_arc_script',
        depends_on: [],
        inputs: ['data/2026/oct.csv'],
        outputs: ['workspace/out/rows.json'],
        envelope_scope: {
          file_read: ['data/2026/*.csv'],
          file_write: ['workspace/out/**'],
          network: false,
          shell_allowlist: ['scripts/classify.py'],
          max_execution_time_s: 45,
        },
        cost_usd: 0,
        baseline_cost_usd: 0.038,
        tokens: 0,
        baseline_tokens: 2450,
        latency_ms: 42,
        shadow_checks: { passed: 20, total: 20, misses: 0 },
        body: 'def solve(params):\n    # strict bounds\n    return {"total": params["amount"] * 100}',
        x: 120,
        y: 160,
      },
      {
        id: 'human-signoff',
        label: 'Owner Sign-Off',
        kind: 'human',
        tier: 'human_gate',
        depends_on: ['extract-csv'],
        inputs: ['workspace/out/rows.json'],
        outputs: ['workspace/out/approved.json'],
        envelope_scope: {
          file_read: ['workspace/out/**'],
          file_write: ['workspace/out/approved.json'],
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
        body: 'Confirm ledger commit for 2026-11?',
        x: 420,
        y: 160,
      },
    ],
  };

  assertDagPreserved(custom, parseDagJson(serializeDagJson(custom)), 'custom JSON');
  assertDagPreserved(custom, parseDagYaml(serializeDagYaml(custom)), 'custom YAML');
});
