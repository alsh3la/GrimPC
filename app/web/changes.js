import { api, doing, h, plural, toast, when } from './lib.js';
import { again, app, refresh } from './app.js';

const NAMES = {
  drivers: 'Drivers', updates: 'Windows updates', sound: 'Sound devices', display: 'Screens', power: 'Power', startup: 'Starts with Windows',
  tasks: 'Scheduled tasks', services: 'Services', programs: 'Programs', network: 'Network', system: 'System',
};

export async function changesPage() {
  const s = app.state;
  const days = s.snapshots.slice(-40);
  const take = h('button.main', { type: 'button' }, 'Check now');
  take.addEventListener('click', async () => {
    take.disabled = true;
    take.textContent = 'Looking...';
    try {
      const { failed } = await api('POST', 'snapshot', {});
      if (failed && Object.keys(failed).length) toast(`Couldn't read: ${Object.keys(failed).map((x) => NAMES[x]).join(', ')}.`, true);
    } catch (err) {
      toast(err.message, true);
    }
    again();
  });
  const head = h('header.top', h('div', h('h1', 'What changed'),
    h('p.lead', 'Once a day it notes how this PC is set up. When something breaks, pick a day it still worked and see what is different.')), take);
  const ask = s.asked || s.background ? null : h('div.notice', h('p', 'It can only compare days it was running. Let it start with Windows? It stays by the clock.'),
    h('button.main', { onclick: () => answer(true) }, 'Start with Windows'), h('button', { onclick: () => answer(false) }, 'No'));
  async function answer(on) {
    try {
      await api('POST', 'background', { on });
    } catch (err) {
      toast(err.message, true);
    }
    again();
  }
  let timer = 0;
  if (days.length < 2) {
    if (s.busy) timer = setInterval(async () => { if (!(await refresh()).busy) again(); }, 2000);
    return {
      el: [head, ask, h('div.empty', s.busy ? 'Reading this PC for the first time. This takes up to a minute.'
        : days.length ? `The first check was saved ${when(days[0].at).toLowerCase()}. Changes show up from the next one on.` : 'Nothing is saved yet. Press Check now.')],
      leave: () => clearInterval(timer),
    };
  }

  const out = h('div');
  const most = Math.max(4, ...days.map((d) => d.changes));
  let from = days.length - 2;
  const bars = days.map((d, i) => h('button', {
    type: 'button', title: `${when(d.at)}: ${plural(d.changes, 'change')}`, 'aria-label': `Compare with ${when(d.at)}`, onclick: () => pick(i), disabled: i === days.length - 1,
  }, h('i', { style: `height:${Math.max(3, (d.changes / most) * 92)}px` })));
  const line = h('p.quiet');
  async function pick(i) {
    from = i;
    bars.forEach((b, k) => { b.className = k === from ? 'from' : k > from ? 'in' : ''; });
    line.replaceChildren('Different now from ', h('b', { style: 'color:var(--text)' }, when(days[i].at)));
    try {
      const { changes, missing } = await api('GET', `changes?from=${days[i].id}&to=${days.at(-1).id}`);
      if (i === from) out.replaceChildren(...list(changes, missing, days[i].id, days.at(-1).id));
    } catch (err) {
      out.replaceChildren(h('div.empty', err.message));
    }
  }
  pick(from);
  return {
    el: [head, ask, h('div.month', { role: 'group', 'aria-label': 'Checks' }, bars), h('div.ends', h('span', when(days[0].at)), h('span', `Last check: ${when(days.at(-1).at)}`)), line, out],
    leave: () => clearInterval(timer),
  };
}

function list(changes, missing, from, to) {
  const out = [];
  if (!changes.length) out.push(h('div.empty', { style: 'margin-top:16px' }, 'Nothing changed.'));
  for (const id of Object.keys(NAMES)) {
    const mine = changes.filter((c) => c.section === id);
    if (mine.length) out.push(h('section', h('h2', NAMES[id], ' ', h('span.quiet', { style: 'font-weight:400' }, mine.length)), h('div.list', mine.map((c) => row(c, from, to)))));
  }
  if (missing.length) out.push(h('p.quiet', { style: 'margin-top:20px' }, `Windows didn't answer about these on one of the two days: ${missing.map((x) => NAMES[x].toLowerCase()).join(', ')}.`));
  return out;
}

function row(c, from, to) {
  const was = h('div.was', c.kind === 'added' ? ['New: ', h('b', c.after)] : c.kind === 'removed' ? `Gone. It was ${c.before}` : [c.before, ' → ', h('b', c.after)]);
  if (c.detail) was.append(h('div', c.detail));
  let button = null;
  if (c.undo) {
    button = h('button', { type: 'button', title: c.admin ? 'Windows will ask for permission' : '' }, c.undo);
    button.addEventListener('click', doing(button, async () => {
      await api('POST', 'undo', { from, to, id: c.id });
      toast(`${c.name}: done.`);
      button.replaceWith(h('span.quiet', 'Done'));
    }));
  }
  return h('div.item', h('div.what', c.name), was, button);
}
