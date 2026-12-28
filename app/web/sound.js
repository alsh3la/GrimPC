import { api, h, toast, when } from './lib.js';
import { refresh } from './app.js';

const MAIN = [['output', 'Main output', 0], ['calls', 'Output for calls', 0], ['input', 'Main microphone', 1], ['inputCalls', 'Microphone for calls', 1]];

export async function soundPage() {
  const s = await api('GET', 'sound');
  const c = s.config;
  c.rules ||= [];
  const devices = s.devices || [];
  const log = h('div');
  const nowLines = [];

  const save = async (say) => {
    try {
      await api('POST', 'sound', c);
      if (say) toast(say);
    } catch (err) {
      toast(err.message, true);
    }
    refresh();
    const fresh = await api('GET', 'sound').catch(() => null);
    for (const [key, line] of nowLines) {
      const d = fresh?.devices?.find((x) => x.id === fresh.now?.[key]);
      if (d) line.textContent = `Now: ${d.name}`;
    }
    events((await api('GET', 'state')).events);
  };
  const events = (list) => log.replaceChildren(list.length ? h('table', h('tbody', list.slice(-30).reverse().map((e) => h('tr', h('td.quiet', { style: 'width:170px' }, when(e.at)), h('td', { className: e.good ? '' : 'warn' }, e.text)))))
    : h('p.quiet', "Nothing had to be put back so far."));

  function choose(flow, wanted, label, set) {
    const el = h('select', { 'aria-label': label });
    const list = devices.filter((d) => d.flow === flow);
    el.append(h('option', { value: '' }, 'Leave it alone'));
    for (const d of list) el.append(h('option', { value: d.id }, d.ready ? d.name : `${d.name} (not connected)`));
    if (wanted?.id && !list.some((d) => d.id === wanted.id)) {
      const again = list.find((d) => d.name === wanted.name);
      if (again) wanted = { id: again.id, name: again.name };
      else el.append(h('option', { value: wanted.id }, `${wanted.name} (not connected)`));
    }
    el.value = wanted?.id || '';
    el.addEventListener('change', () => set(el.value ? { id: el.value, name: list.find((d) => d.id === el.value)?.name || wanted.name } : { id: '', name: '' }));
    return el;
  }

  const on = h('input', { type: 'checkbox', checked: c.on });
  on.addEventListener('change', () => { c.on = on.checked; save(c.on ? 'The guard is on.' : 'The guard is off.'); });
  const tell = h('input', { type: 'checkbox', checked: c.tell });
  tell.addEventListener('change', () => { c.tell = tell.checked; save(); });

  const rules = h('tbody');
  function draw() {
    rules.replaceChildren(...c.rules.map((r, i) => h('tr', h('td', r.app),
      h('td', choose(0, r.output, `Output for ${r.app}`, (v) => { r.output = v; save(); })), h('td', choose(1, r.input, `Microphone for ${r.app}`, (v) => { r.input = v; save(); })),
      h('td', { style: 'width:1%' }, h('button', { type: 'button', onclick: () => { c.rules.splice(i, 1); draw(); save(`${r.app} uses the default devices again.`); } }, 'Remove')))));
    table.hidden = !c.rules.length;
    const free = (s.apps || []).filter((a) => !c.rules.some((r) => r.app.toLowerCase() === a.name.toLowerCase()));
    const playing = free.filter((a) => a.playing);
    const rest = free.filter((a) => !a.playing);
    add.replaceChildren(h('option', { value: '' }, 'Add an app...'),
      playing.length ? h('optgroup', { label: 'Using sound now' }, playing.map((a) => h('option', a.name))) : '', h('optgroup', { label: 'Running' }, rest.map((a) => h('option', a.name))));
  }
  const add = h('select', { 'aria-label': 'Add an app' });
  add.addEventListener('change', () => {
    if (add.value) c.rules.push({ app: add.value, output: { id: '', name: '' }, input: { id: '', name: '' } });
    draw();
  });
  const table = h('table', h('thead', h('tr', h('th', 'App'), h('th', 'Output'), h('th', 'Microphone'), h('th'))), rules);
  draw();
  events(s.events || []);

  return {
    el: [
      h('header.top', h('div', h('h1', 'Sound guard'), h('p.lead', 'Choose your devices once. When Windows, a driver or an update switches them, the guard switches them back.')),
        h('label.switch', on, h('i'), h('span', 'Guard'))),
      s.error ? h('div.notice.warn', h('p', `Windows sound isn't answering: ${s.error}`)) : null,
      h('section', h('h2', 'For everything'), h('div.grid', MAIN.flatMap(([key, label, flow]) => {
        const now = devices.find((d) => d.id === s.now?.[key]);
        const line = h('div.quiet', { style: 'font-size:12px' }, now ? `Now: ${now.name}` : 'None now');
        nowLines.push([key, line]);
        return [h('div', label, line), choose(flow, c[key], label, (v) => { c[key] = v; save(); })];
      }))),
      h('section', h('h2', 'For one app'), h('p.quiet', { style: 'margin-bottom:10px' }, 'Some apps, such as Discord, also have their own device setting. Leave that on Default, or it wins. A rule starts working once the app has made a sound.'), table, h('div', { style: 'margin-top:10px' }, add)),
      h('section', h('div.row', h('h2.grow', 'What it put back'), h('label.switch', tell, h('i'), h('span', 'Tell me when it happens'))), log),
    ],
  };
}
