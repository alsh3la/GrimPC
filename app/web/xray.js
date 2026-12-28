import { api, doing, h, plural, size, toast, when } from './lib.js';
import { app } from './app.js';

const go = (id) => { location.hash = `#xray/${id}`; };

export const xrayPage = (id) => (id ? report(id) : start());

function start() {
  const pick = h('button.main', { type: 'button' }, 'Choose a program');
  pick.addEventListener('click', doing(pick, async () => {
    const v = await api('POST', 'xray/pick', {});
    if (v) go(v.id);
  }));
  const drop = h('div.drop', h('p', 'Drop a program here'), pick);
  drop.addEventListener('dragover', (e) => { e.preventDefault(); drop.classList.add('over'); });
  drop.addEventListener('dragleave', () => drop.classList.remove('over'));
  drop.addEventListener('drop', async (e) => {
    e.preventDefault();
    drop.classList.remove('over');
    const f = e.dataTransfer.files[0];
    if (!f) return;
    drop.firstChild.textContent = `Reading ${f.name}...`;
    try {
      go((await api('POST', `xray/drop?name=${encodeURIComponent(f.name)}`, f)).id);
    } catch (err) {
      toast(err.message, true);
      drop.firstChild.textContent = 'Drop a program here';
    }
  });
  const list = app.state.looks;
  return {
    el: [
      h('header.top', h('div', h('h1', 'Program X-ray'), h('p.lead', 'See who made a program and what it can do, then let it run inside Windows Sandbox and see what it really did. Your own PC stays untouched.'))),
      drop,
      list.length ? h('section', h('h2', 'Looked at before'), h('div.list', list.map((v) => h('div.item', h('a.what', { href: `#xray/${v.id}` }, v.name),
        h('div.was', `${when(v.at)}. ${v.signed === 'valid' ? `Signed by ${v.signer}` : v.signed === 'none' ? 'Not signed' : v.signed === 'broken' ? 'Signature not trusted' : 'Signature unknown'}${v.state === 'done' ? '. Ran in the sandbox' : ''}`))))) : null,
    ],
  };
}

const finds = (list) => list.map((f) => h(`div.find.${f.level}`, h('div', f.title), f.text ? h('p', f.text) : null));

async function report(id) {
  const box = h('div');
  let timer = 0;
  let last = '';
  let sandbox = null;
  async function draw() {
    const v = await api('GET', `xray/${id}`);
    const live = v.report && !['done', 'failed'].includes(v.report.state);
    clearTimeout(timer);
    if (live) timer = setTimeout(() => draw().catch((err) => toast(err.message, true)), 1500);
    const now = JSON.stringify({ ...v, report: v.report && { ...v.report, seen: 0 } });
    if (now === last) return;
    last = now;
    sandbox ||= await api('GET', 'xray/sandbox');
    box.replaceChildren(...page(v, live));
  }
  function page(v, live) {
    const l = v.look;
    const remove = h('button', { type: 'button' }, 'Delete report');
    remove.addEventListener('click', doing(remove, async () => {
      await api('DELETE', `xray/${id}`);
      location.hash = '#xray';
    }));
    return [
      h('header.top', h('div', h('p', h('a', { href: '#xray' }, 'All programs')), h('h1', { style: 'overflow-wrap:anywhere' }, l.name), h('p.lead', [l.product, l.version && `version ${l.version}`, l.company && `by ${l.company}`].filter(Boolean).join(' ') || l.kind)), remove),
      run(v, live),
      h('section', h('h2', 'About the file'), finds(l.findings)),
      l.able.length ? h('section', h('h2', 'What it is able to do'), h('p.quiet', 'Read from the Windows functions it uses. Able to is not the same as does.'), finds(l.able)) : null,
      h('section', h('h2', 'Details'), h('dl.facts', h('dt', 'Kind'), h('dd', l.kind), h('dt', 'Size'), h('dd', size(l.size)), h('dt', 'File'), h('dd.path', l.path),
        l.from ? [h('dt', 'Downloaded from'), h('dd.path', l.from)] : null, h('dt', 'SHA-256'), h('dd', h('span.path', l.sha256)),
        h('dt'), h('dd', h('a', { href: `https://www.virustotal.com/gui/file/${l.sha256}`, target: '_blank', rel: 'noreferrer' }, 'Look this file up on VirusTotal'), h('span.quiet', ' (sends only the SHA-256)')))),
    ].filter(Boolean);
  }
  function run(v, live) {
    const r = v.report;
    const online = h('input', { type: 'checkbox', checked: true });
    const open = h('button.main', { type: 'button', disabled: !sandbox.ready }, r ? 'Run it again' : 'Run it in the sandbox');
    open.addEventListener('click', doing(open, async () => {
      await api('POST', `xray/${id}/run`, { online: online.checked });
      last = '';
      await draw();
    }));
    const starter = h('div.row', open, h('label.switch', online, h('i'), h('span', 'Let it go online')));
    if (!sandbox.ready) return h('section', h('h2', 'Run it safely'), turnOn());
    if (!r) return h('section', h('h2', 'Run it safely'), h('p.quiet', { style: 'margin-bottom:12px' }, 'A second, empty Windows opens in a window. Use the program in there, then come back for the report. It is thrown away afterwards.'), starter);
    if (live) {
      const stop = h('button.main', { type: 'button', disabled: r.state !== 'running' }, 'Done, make the report');
      stop.addEventListener('click', async () => {
        stop.disabled = true;
        await api('POST', `xray/${id}/stop`, {}).catch((err) => toast(err.message, true));
      });
      const words = { preparing: 'The sandbox is starting and noting how it looks before. This takes a minute or two.', running: 'It is open in the sandbox now. Install it, click around, then press Done. Keep the sandbox window open until the report is here.', reading: 'Comparing before and after. Keep the sandbox open a little longer.' };
      return h('section', h('h2', 'In the sandbox'), h('p', words[r.state]), h('div.bar', { style: 'margin:12px 0' }, h('i')), r.state === 'running' ? h('p.quiet', { style: 'margin-bottom:10px' }, `So far: ${plural(r.processes?.length || 0, 'program')} started, ${plural(r.contacts?.length || 0, 'connection')}.`) : null, stop);
    }
    if (r.state === 'failed') return h('section', h('h2', 'In the sandbox'), h('p.warn', { style: 'margin-bottom:12px' }, r.error), starter);
    const part = (name, list, columns, line) => (list?.length ? h('details', h('summary', name, h('span', list.length)), h('table', h('thead', h('tr', columns.map((c) => h('th', c)))), h('tbody', list.slice(0, 500).map((x) => h('tr', line(x).map((t) => h('td', t))))))) : null);
    return h('section', h('h2', 'What it did in the sandbox'), finds(r.findings),
      h('p.quiet', { style: 'margin:6px 0 12px' }, `Watched for ${plural(Math.max(1, Math.round(r.seconds / 60)), 'minute')}. Some malware notices a sandbox and behaves.`),
      part('Servers', r.contacts, ['Server', 'Address', 'Program'], (c) => [c.host || 'No name', `${c.address}:${c.port}`, c.program]),
      part('Programs it started', r.processes, ['Program', 'Where'], (p) => [p.name, h('span.path', p.path)]),
      part('Files', r.files, ['File', 'Size', ''], (f) => [h('span.path', f.path), size(f.size), f.kind]),
      part('Registry', r.registry, ['Where', 'Before', 'After'], (g) => [h('span.path', g.path), h('span.path', g.before || ''), h('span.path', g.after || '')]),
      h('div', { style: 'margin-top:14px' }, starter));
  }
  function turnOn() {
    if (!sandbox.can) return h('p.quiet', `This needs Windows Pro. This PC has ${sandbox.edition || 'another edition'}, so only the file itself can be looked at.`);
    const b = h('button', { type: 'button' }, 'Turn on Windows Sandbox');
    b.addEventListener('click', doing(b, async () => {
      toast('Windows is adding it. This can take a few minutes.');
      await api('POST', 'xray/sandbox', {});
      b.replaceWith(h('p', h('b', 'Restart the PC, then come back here.')));
    }));
    return [h('p', { style: 'margin-bottom:6px' }, 'Windows Sandbox is part of Windows Pro, but it is off on this PC.'),
      h('p.warn', { style: 'margin-bottom:12px' }, 'It turns on Hyper-V. Android emulators such as MuMu and other virtual machines can get slower or stop working while it is on, and it needs virtualization on in the BIOS.'), b];
  }
  await draw();
  return { el: box, leave: () => clearTimeout(timer) };
}
