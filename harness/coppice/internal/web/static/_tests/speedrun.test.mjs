import test from 'node:test';
import assert from 'node:assert/strict';
import {
  buildAudioBriefText,
  buildTriageQueue,
  createSpeechController,
  formatRAMPillLabel,
  formatRAMTooltip,
  formatSpeedRunSummary,
  stepTriageIndex,
} from '../core/speedrun.js';
import { resolveInitialSpeedRun } from '../views/canopy.js';

test('buildTriageQueue prioritizes permanent approvals and separates Needs, Active, Done', () => {
  const q = buildTriageQueue({
    approvals: [
      { id: 'ap-undo', conversation_id: 'c1', workspace: 'coppice', tool: 'Bash', tier: 'undoable', summary: 'go test' },
      { id: 'ap-perm', conversation_id: 'c2', workspace: 'sprig', tool: 'Bash', tier: 'permanent', summary: 'git push' },
    ],
    conversations: [
      { id: 'c1', title: 'test-runner', workspace: 'coppice', state: 'needs_you' },
      { id: 'c3', title: 'stuck-build', workspace: 'web', state: 'failed', last_message: 'exit 1' },
      { id: 'c4', title: 'indexer', workspace: 'willow', state: 'working', last_message: 'syncing' },
      { id: 'c5', title: 'lint-pass', workspace: 'docs', state: 'done', last_message: 'all green' },
    ],
    decidedApprovals: [{ id: 'old-1', decision: 'allow' }],
  });

  assert.equal(q.defaultBucket, 'needs');
  assert.equal(q.needs.length, 3);
  assert.equal(q.needs[0].id, 'ap-perm');
  assert.equal(q.needs[1].id, 'ap-undo');
  assert.equal(q.needs[2].id, 'c3');
  assert.equal(q.active.length, 1);
  assert.equal(q.active[0].id, 'c4');
  assert.equal(q.done.length, 1);
  assert.equal(q.done[0].id, 'c5');
  assert.equal(q.decidedCount, 1);
});

test('stepTriageIndex wraps cleanly forward and backward', () => {
  assert.equal(stepTriageIndex(0, 1, 3), 1);
  assert.equal(stepTriageIndex(2, 1, 3), 0);
  assert.equal(stepTriageIndex(0, -1, 3), 2);
  assert.equal(stepTriageIndex(0, 1, 0), -1);
});

test('formatSpeedRunSummary reports cleared count and elapsed seconds', () => {
  assert.equal(formatSpeedRunSummary(0, 1000, 15000), '');
  assert.equal(formatSpeedRunSummary(3, 1000, 15000), '3 cleared in 14s');
  assert.equal(formatSpeedRunSummary(1, 1000, 1100), '1 cleared in 1s');
});

test('buildAudioBriefText summarizes approvals, active sessions, and host RAM health', () => {
  const txt = buildAudioBriefText(
    {
      approvals: [{ id: 'a1' }, { id: 'a2' }, { id: 'a3' }],
      conversations: [
        { id: 'c1', state: 'working' },
        { id: 'c2', state: 'working' },
      ],
      rooms: [{ name: 'ops' }],
    },
    { level: 'green', mem_avail_gib: 12.4, mem_total_gib: 38.84 },
  );
  assert.ok(txt.includes('Three items waiting for approval.'));
  assert.ok(txt.includes('Two active sessions running across one Willow room.'));
  assert.ok(txt.includes('Host memory healthy at 12.4 gigabytes available.'));

  const pressureTxt = buildAudioBriefText(
    { approvals: [], conversations: [], rooms: [] },
    { level: 'red', mem_avail_gib: 10.14, mem_total_gib: 38.84 },
  );
  assert.ok(pressureTxt.includes('Zero items waiting for approval.'));
  assert.ok(pressureTxt.includes('Host memory under pressure at 10.1 gigabytes available.'));
});

test('formatRAMPillLabel and formatRAMTooltip produce compact readable strings', () => {
  const ram = {
    level: 'amber',
    label: 'ELEVATED',
    mem_avail_gib: 7.42,
    mem_total_gib: 38.84,
    zram0_ram_gib: 9.15,
    psi_full_avg60: 0.64,
  };
  assert.equal(formatRAMPillLabel(ram), '7.4G free');
  assert.ok(formatRAMTooltip(ram).includes('zram0 9.15 GiB'));
  assert.ok(formatRAMTooltip(ram).includes('PSI60 0.64'));
  assert.equal(formatRAMPillLabel(null), 'RAM --');
});

test('createSpeechController toggles speak/stop and degrades gracefully without speechSynthesis', () => {
  const spoken = [];
  let cancelled = 0;
  class FakeUtterance {
    constructor(text) {
      this.text = text;
    }
  }
  const fakeSynth = {
    speaking: false,
    speak(u) {
      this.speaking = true;
      spoken.push(u.text);
    },
    cancel() {
      this.speaking = false;
      cancelled += 1;
    },
  };
  const ctrl = createSpeechController({ speechSynthesis: fakeSynth, SpeechSynthesisUtterance: FakeUtterance });
  const r1 = ctrl.speak('Hello floor');
  assert.equal(r1.spoken, true);
  assert.equal(ctrl.isSpeaking(), true);
  assert.deepEqual(spoken, ['Hello floor']);
  ctrl.stop();
  assert.equal(ctrl.isSpeaking(), false);
  assert.ok(cancelled >= 2);

  const muted = createSpeechController({ speechSynthesis: null, SpeechSynthesisUtterance: null });
  const r2 = muted.speak('Fallback text');
  assert.equal(r2.spoken, false);
  assert.equal(r2.text, 'Fallback text');
});

test('resolveInitialSpeedRun parses query flag', () => {
  assert.equal(resolveInitialSpeedRun('?view=canopy&speedrun=1'), true);
  assert.equal(resolveInitialSpeedRun('?speedrun=true'), true);
  assert.equal(resolveInitialSpeedRun('?view=canopy'), false);
});
