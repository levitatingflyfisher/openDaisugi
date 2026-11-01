// wardencard.js: the cards that show a call the warden refused by a
// standing rule. The refusal is the pane's proposal. The owner
// reads the exact command, the pane that asked and the rule, and allows it
// once. Allow runs `daisugi warden approve` on the server, as the operator.
// A pane cannot. A card left alone expires in a day.

const make = (tag, cls, text) => {
  const el = document.createElement(tag);
  if (cls) el.className = cls;
  if (text !== undefined) el.textContent = text;
  return el;
};

// wardenCard draws one proposal. act has allow(p).
export function wardenCard(p, act) {
  const li = make('li', 'card envelope warden-proposal');
  li.dataset.proposal = p.id;
  li.append(make('strong', 'label', 'Refused for ' + (p.pane || 'a pane')));
  li.append(make('p', 'muted', p.rule || ''));
  li.append(make('pre', 'warden-command', p.detail || ''));
  const dl = make('dl', 'envelope-facts');
  for (const [k, v] of [['Tool', p.tool || '?'], ['In', p.cwd || '?'], ['Session', p.session || '?']]) {
    dl.append(make('dt', '', k), make('dd', '', v));
  }
  li.append(dl);
  const bar = make('p', 'envelope-actions');
  const allow = make('button', 'fix', 'Allow once');
  allow.type = 'button';
  allow.addEventListener('click', () => act.allow(p));
  bar.append(allow);
  li.append(bar);
  return li;
}

// mountWarden keeps the list el in step with warden.pending. read() asks
// the server; it runs when the page opens and on every refresh. A read that
// shows the same cards draws nothing.
export function mountWarden({ el, rpc, connected, onNote }) {
  let sig = '';
  const draw = (cards) => {
    const next = JSON.stringify(cards);
    el.hidden = cards.length === 0;
    if (next === sig) return;
    sig = next;
    el.replaceChildren(...cards.map((p) => wardenCard(p, { allow })));
  };
  const allow = async (p) => {
    try {
      await rpc('warden.approve', { proposal: p.id });
      if (onNote) onNote('Allowed once: ' + p.detail);
    } catch (e) {
      if (onNote) onNote((e && e.message) || 'The call was not allowed.');
    }
    await read();
  };
  const read = async () => {
    if (connected && !connected()) return;
    try {
      const r = await rpc('warden.pending', {});
      draw(Array.isArray(r && r.proposals) ? r.proposals : []);
    } catch {
      // A named sign-in or an older server has none to show.
      draw([]);
    }
  };
  return { read };
}
