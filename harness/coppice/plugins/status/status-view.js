// The Status view on the page: what needs the owner, then one row per lead
// with the lead's live state. A tap on a row opens the lead's pane.
import { connect, boot, stateColor, stateWord } from '../_lib/view.js';
import { statusRows, NO_PANE, ASLEEP } from './status.js';

const WAITING = 'Open this view from the floor page. It shows what the floor page sends it.';

function make(tag, className, text) {
  const el = document.createElement(tag);
  if (className) el.className = className;
  if (text !== undefined) el.textContent = text;
  return el;
}

// asleepWord is "asleep since 09:05", or "asleep" with no time.
function asleepWord(since) {
  if (typeof since !== 'number' || since <= 0) return 'asleep';
  const d = new Date(since * 1000);
  const two = (n) => String(n).padStart(2, '0');
  return 'asleep since ' + two(d.getHours()) + ':' + two(d.getMinutes());
}

export function mountStatus(head, needs, list, view) {
  head.textContent = WAITING;
  const render = () => {
    const st = view.status();
    needs.textContent = '';
    list.textContent = '';
    if (!st || !st.configured) {
      head.textContent = 'No status page is set. Name one in coppice.toml: [floor] status_page.';
      return;
    }
    if (st.missing) {
      head.textContent = 'The status page is not there yet.';
      return;
    }
    head.textContent = st.roll ? 'Last roll: ' + st.roll : '';
    for (const n of st.needs || []) needs.append(make('li', '', n));
    if (!(st.needs || []).length) needs.append(make('li', 'muted', 'Nothing needs you.'));
    for (const r of statusRows(st.leads, view.panes(), st.asleep)) {
      const li = make('li', r.pane ? 'live' : '');
      const dot = make('span', 'dot');
      if (r.state !== NO_PANE && r.state !== ASLEEP) dot.style.background = stateColor(stateWord(r.state));
      const who = make('p', 'who', r.venture ? r.lead + ' (' + r.venture + ')' : r.lead);
      const now = make('p', 'muted', r.state === 'blocked' ? 'needs you' : r.state === ASLEEP ? asleepWord(r.asleep) : r.state);
      li.append(dot, who, now);
      if (r.doing) li.append(make('p', 'line', 'Doing: ' + r.doing));
      if (r.finished) li.append(make('p', 'line', 'Finished: ' + r.finished));
      if (r.waits) li.append(make('p', 'line', 'Waits on: ' + r.waits));
      if (r.pane) {
        li.tabIndex = 0;
        li.addEventListener('click', () => view.openPane(r.pane));
        li.addEventListener('keydown', (e) => { if (e.key === 'Enter') view.openPane(r.pane); });
      }
      list.append(li);
    }
  };
  view.onData(render);
  return { render };
}

boot(() => {
  mountStatus(
    document.getElementById('status-head'),
    document.getElementById('status-needs'),
    document.getElementById('status-leads'),
    connect(window),
  );
});
