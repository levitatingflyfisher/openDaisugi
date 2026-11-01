// The Status view's rows: the steward's status page, one row per lead,
// each joined to the lead's neediest live pane.

// NO_PANE is the state of a row whose lead has no live pane.
export const NO_PANE = 'no pane';

// ASLEEP is the state of a row whose lead has no live pane but one asleep:
// the floor ended it while it was quiet, and a send wakes it.
export const ASLEEP = 'asleep';

// NEED orders the live states: the one that needs you first.
const NEED = { blocked: 0, working: 1, idle: 2, unknown: 3 };

const low = (s) => (typeof s === 'string' ? s.trim().toLowerCase() : '');

// statusRows joins each of the page's lead rows to a live pane: one whose
// venture is the row's venture, or whose label is the row's lead, the
// neediest first. A row with none is kept: with state ASLEEP and the time
// it fell asleep when a pane of its label sleeps, or with state NO_PANE.
export function statusRows(leads, panes, asleep) {
  const sleeping = Array.isArray(asleep) ? asleep.filter((p) => p && p.id) : [];
  const live = (Array.isArray(panes) ? panes : []).filter((p) => p && p.id && p.state !== 'done');
  return (Array.isArray(leads) ? leads : []).map((r) => {
    const v = low(r.venture);
    const l = low(r.lead);
    const mine = live.filter((p) => (v && low(p.venture) === v) || (l && low(p.label) === l));
    mine.sort((a, b) => (NEED[a.state] ?? 3) - (NEED[b.state] ?? 3));
    const p = mine[0];
    if (p) return { ...r, pane: p.id, state: p.state };
    const z = sleeping.find((q) => l && low(q.label) === l);
    if (z) return { ...r, pane: '', state: ASLEEP, asleep: z.since };
    return { ...r, pane: '', state: NO_PANE };
  });
}
