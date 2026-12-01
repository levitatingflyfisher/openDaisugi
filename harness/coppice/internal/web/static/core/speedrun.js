// Canopy Speed-Run Triage queue builder, burst timing formatter, and
// Hands-Free Audio Brief generator using browser-native speechSynthesis.

const SMALL_WORDS = [
  'Zero',
  'One',
  'Two',
  'Three',
  'Four',
  'Five',
  'Six',
  'Seven',
  'Eight',
  'Nine',
  'Ten',
  'Eleven',
  'Twelve',
];

function spokenCount(n) {
  const num = Math.max(0, Math.floor(Number(n) || 0));
  return num < SMALL_WORDS.length ? SMALL_WORDS[num] : String(num);
}

/**
 * Organizes live Coppice state into three triage buckets for rapid 60-second
 * burst review: Needs Attention, Active, and Done.
 */
export function buildTriageQueue(state = {}) {
  const approvals = Array.isArray(state?.approvals) ? state.approvals : [];
  const conversations = Array.isArray(state?.conversations) ? state.conversations : [];
  const decided = Array.isArray(state?.decidedApprovals) ? state.decidedApprovals : [];

  const approvalConvIds = new Set();
  const needs = [];

  for (const ap of approvals) {
    const id = String(ap.id || ap.tool_use_id || '');
    if (!id) continue;
    if (ap.conversation_id) approvalConvIds.add(ap.conversation_id);
    needs.push({
      key: `approval:${id}`,
      bucket: 'needs',
      kind: 'approval',
      id,
      approval: ap,
      title: String(ap.conversation_title || ap.tool || ap.workspace || 'Approval'),
      workspace: String(ap.workspace || ''),
      agent: String(ap.agent || ''),
      tool: String(ap.tool || 'Tool'),
      tier: String(ap.tier || 'undoable'),
      summary: String(ap.summary || ap.command || 'Action waiting for review'),
      conversationId: String(ap.conversation_id || ''),
      priority: ap.tier === 'permanent' ? 0 : 1,
    });
  }

  for (const conv of conversations) {
    if (conv.state !== 'needs_you' && conv.state !== 'failed') continue;
    if (approvalConvIds.has(conv.id)) continue;
    needs.push({
      key: `conv:${conv.id}`,
      bucket: 'needs',
      kind: 'conversation',
      id: conv.id,
      conversation: conv,
      title: String(conv.title || conv.id),
      workspace: String(conv.workspace || ''),
      agent: String(conv.agent || 'agent'),
      state: String(conv.state || 'needs_you'),
      summary: String(conv.last_message || 'Session needs operator input'),
      conversationId: conv.id,
      priority: conv.state === 'failed' ? 2 : 3,
    });
  }

  needs.sort((a, b) => a.priority - b.priority);

  const active = conversations
    .filter((c) => c.state === 'working')
    .map((c) => ({
      key: `conv:${c.id}`,
      bucket: 'active',
      kind: 'conversation',
      id: c.id,
      conversation: c,
      title: String(c.title || c.id),
      workspace: String(c.workspace || ''),
      agent: String(c.agent || 'agent'),
      state: 'working',
      summary: String(c.last_message || 'Running in workspace'),
      conversationId: c.id,
    }));

  const done = conversations
    .filter((c) => c.state === 'done' || c.state === 'idle')
    .map((c) => ({
      key: `conv:${c.id}`,
      bucket: 'done',
      kind: 'conversation',
      id: c.id,
      conversation: c,
      title: String(c.title || c.id),
      workspace: String(c.workspace || ''),
      agent: String(c.agent || 'agent'),
      state: String(c.state || 'done'),
      summary: String(c.last_message || 'Ready for next task'),
      conversationId: c.id,
    }));

  const defaultBucket = needs.length > 0 ? 'needs' : active.length > 0 ? 'active' : 'done';
  return {
    needs,
    active,
    done,
    decidedCount: decided.length,
    defaultBucket,
  };
}

export function stepTriageIndex(currentIndex, delta, total) {
  const n = Number(total || 0);
  if (!Number.isFinite(n) || n <= 0) return -1;
  const cur = Number.isFinite(currentIndex) && currentIndex >= 0 ? currentIndex : 0;
  return ((cur + delta) % n + n) % n;
}

export function formatSpeedRunSummary(clearedCount, startedAtMs, nowMs = Date.now()) {
  const count = Math.max(0, Math.floor(Number(clearedCount) || 0));
  if (count === 0) return '';
  const elapsedSec = Math.max(1, Math.round(Math.max(0, Number(nowMs) - Number(startedAtMs || nowMs)) / 1000));
  return `${count} cleared in ${elapsedSec}s`;
}

export function formatRAMPillLabel(ram) {
  if (!ram || typeof ram !== 'object') return 'RAM --';
  const avail = Number(ram.mem_avail_gib);
  if (!Number.isFinite(avail)) return 'RAM --';
  return `${avail.toFixed(1)}G free`;
}

export function formatRAMTooltip(ram) {
  if (!ram || typeof ram !== 'object') return 'Host memory telemetry loading';
  const avail = Number(ram.mem_avail_gib || 0).toFixed(2);
  const total = Number(ram.mem_total_gib || 0).toFixed(2);
  const zram = Number(ram.zram0_ram_gib || 0).toFixed(2);
  const psi = Number(ram.psi_full_avg60 || 0).toFixed(2);
  const label = String(ram.label || ram.level || 'OK');
  return `${label}: ${avail} / ${total} GiB free · zram0 ${zram} GiB · PSI60 ${psi}`;
}

/**
 * Generates a concise 2-3 sentence spoken readout for hands-free floor check-ins.
 */
export function buildAudioBriefText(state = {}, ram = null) {
  const approvals = Array.isArray(state?.approvals) ? state.approvals : [];
  const conversations = Array.isArray(state?.conversations) ? state.conversations : [];
  const rooms = Array.isArray(state?.rooms) ? state.rooms : [];

  const apCount = approvals.length;
  const workingCount = conversations.filter((c) => c.state === 'working').length;
  const failedCount = conversations.filter((c) => c.state === 'failed').length;

  const s1 =
    apCount === 0
      ? 'Zero items waiting for approval.'
      : `${spokenCount(apCount)} item${apCount === 1 ? '' : 's'} waiting for approval.`;

  let s2 = '';
  if (workingCount > 0 && failedCount > 0) {
    s2 = `${spokenCount(workingCount)} active session${workingCount === 1 ? '' : 's'} running and ${spokenCount(failedCount).toLowerCase()} failed.`;
  } else if (workingCount > 0) {
    s2 = `${spokenCount(workingCount)} active session${workingCount === 1 ? '' : 's'} running across ${spokenCount(rooms.length).toLowerCase()} Willow room${rooms.length === 1 ? '' : 's'}.`;
  } else if (failedCount > 0) {
    s2 = `${spokenCount(failedCount)} session${failedCount === 1 ? '' : 's'} failed and needs a look.`;
  } else {
    s2 = `No active sessions running across ${spokenCount(rooms.length).toLowerCase()} Willow room${rooms.length === 1 ? '' : 's'}.`;
  }

  let s3 = 'Host memory telemetry is standing by.';
  if (ram && Number.isFinite(Number(ram.mem_avail_gib)) && Number(ram.mem_total_gib) > 0) {
    const avail = Number(ram.mem_avail_gib).toFixed(1);
    const level = String(ram.level || 'green').toLowerCase();
    const stateWord = level === 'red' ? 'under pressure' : level === 'amber' ? 'elevated' : 'healthy';
    s3 = `Host memory ${stateWord} at ${avail} gigabytes available.`;
  }

  return `${s1} ${s2} ${s3}`;
}

/**
 * Plays a crisp, unobtrusive wooden two-tone chime via Web Audio API.
 * Safe no-op in headless/muted environments.
 */
export function playCompletionChime(env = {}) {
  try {
    const Ctor =
      env.AudioContext ||
      (typeof window !== 'undefined' && (window.AudioContext || window.webkitAudioContext));
    if (!Ctor) return false;
    const ctx = new Ctor();
    const now = ctx.currentTime;
    const notes = [587.33, 880.0];
    notes.forEach((freq, i) => {
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = 'sine';
      osc.frequency.setValueAtTime(freq, now + i * 0.08);
      gain.gain.setValueAtTime(0.001, now + i * 0.08);
      gain.gain.exponentialRampToValueAtTime(0.06, now + i * 0.08 + 0.015);
      gain.gain.exponentialRampToValueAtTime(0.0001, now + i * 0.08 + 0.22);
      osc.connect(gain);
      gain.connect(ctx.destination);
      osc.start(now + i * 0.08);
      osc.stop(now + i * 0.08 + 0.24);
    });
    setTimeout(() => {
      try {
        ctx.close();
      } catch (_) {
        // Ignore audio close errors.
      }
    }, 450);
    return true;
  } catch (_) {
    return false;
  }
}

/**
 * Toggleable hands-free browser speechSynthesis controller.
 */
export function createSpeechController(env = {}) {
  const synth =
    'speechSynthesis' in env
      ? env.speechSynthesis
      : typeof window !== 'undefined' && 'speechSynthesis' in window
        ? window.speechSynthesis
        : null;
  const UtteranceCtor =
    'SpeechSynthesisUtterance' in env
      ? env.SpeechSynthesisUtterance
      : typeof window !== 'undefined' && 'SpeechSynthesisUtterance' in window
        ? window.SpeechSynthesisUtterance
        : null;

  let speaking = false;

  function stop() {
    speaking = false;
    if (synth && typeof synth.cancel === 'function') {
      try {
        synth.cancel();
      } catch (_) {
        // Ignore cancel errors.
      }
    }
  }

  function speak(text, { onStart, onEnd } = {}) {
    stop();
    if (!synth || !UtteranceCtor || typeof synth.speak !== 'function') {
      if (typeof onEnd === 'function') onEnd(false);
      return { spoken: false, text };
    }
    try {
      const utt = new UtteranceCtor(text);
      utt.rate = 1.05;
      utt.pitch = 1.0;
      utt.onend = () => {
        speaking = false;
        if (typeof onEnd === 'function') onEnd(true);
      };
      utt.onerror = () => {
        speaking = false;
        if (typeof onEnd === 'function') onEnd(false);
      };
      speaking = true;
      if (typeof onStart === 'function') onStart();
      synth.speak(utt);
      return { spoken: true, text };
    } catch (_) {
      speaking = false;
      if (typeof onEnd === 'function') onEnd(false);
      return { spoken: false, text };
    }
  }

  return {
    isSpeaking: () => speaking || Boolean(synth && synth.speaking),
    speak,
    stop,
  };
}
