import { api, doing, h, toast, when } from './lib.js';
import { again } from './app.js';

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const NS = 'http://www.w3.org/2000/svg';

/** The three color curves: what comes in against what goes out. */
function curve(ramp) {
  const svg = document.createElementNS(NS, 'svg');
  svg.setAttribute('viewBox', '0 0 256 256');
  svg.setAttribute('class', 'curve');
  svg.setAttribute('role', 'img');
  svg.setAttribute('aria-label', 'Correction curves');
  const path = (d, color, dash) => {
    const p = document.createElementNS(NS, 'path');
    p.setAttribute('d', d);
    p.setAttribute('fill', 'none');
    p.setAttribute('stroke', color);
    p.setAttribute('stroke-width', dash ? 1 : 1.8);
    if (dash) p.setAttribute('stroke-dasharray', '4 4');
    svg.append(p);
  };
  path('M0 256L256 0', '#5a6373', true);
  ['#e98674', '#74bd92', '#6ea8ff'].forEach((color, c) => ramp && path(ramp[c].filter((_, i) => i % 5 === 0).map((v, i) => `${i ? 'L' : 'M'}${i * 5} ${(256 - v / 256).toFixed(1)}`).join(''), color));
  return svg;
}

const verdict = (g) => (!g ? '' : g < 2.05 ? 'Lower than 2.2: dark parts look gray and washed out.' : g > 2.4 ? 'Higher than 2.2: dark parts sink into black.' : 'Right where it should be.');

export async function screenPage() {
  const s = await api('GET', 'screen');
  if (!s.screens.length) return { el: h('div.empty', 'No screen was found.') };
  let id = sessionStorage.screen;
  if (!s.screens.some((x) => x.id === id)) id = s.screens[0].id;
  const name = s.screens.find((x) => x.id === id).name;
  const setup = { target: '2.2', tint: 100, strength: 100, points: [[], [], []], white: [0, 0, 0], on: false, how: '', ...s.setups[id], screen: id, name };
  setup.points = setup.points.map((p) => p || []);
  const measured = setup.points[1].length > 0 || setup.white.some((w) => w > 0);

  const which = h('select', { 'aria-label': 'Screen' }, s.screens.map((x, i) => h('option', { value: x.id }, `${i + 1}: ${x.name}`)));
  which.value = id;
  which.addEventListener('change', () => { sessionStorage.screen = which.value; again(); });

  const camera = h('button.main', { type: 'button' }, 'Measure with the iPhone');
  camera.addEventListener('click', doing(camera, async () => { if (await withPhone(setup)) { sessionStorage.tryIt = 1; again(); } }));
  const eye = h('button', { type: 'button' }, 'Set by eye');
  eye.addEventListener('click', doing(eye, async () => {
    if (!(await byEye(setup))) return;
    await api('POST', 'screen/save', setup);
    sessionStorage.tryIt = 1;
    again();
  }));

  const plot = h('div', curve(s.curves[id]));
  const timer = h('span.quiet');
  let left = 0;
  const tick = setInterval(() => {
    if (left > 0) timer.textContent = --left ? `Back to the saved setting in ${left} s` : '';
  }, 1000);
  async function tryIt() {
    const r = await api('POST', 'screen/try', { ...setup, on: true });
    plot.replaceChildren(curve(r.curve));
    left = r.seconds;
    timer.textContent = `Back to the saved setting in ${left} s`;
    keep.disabled = false;
  }
  let slow = 0;
  const change = () => { clearTimeout(slow); slow = setTimeout(() => tryIt().catch((err) => toast(err.message, true)), 120); };
  const slider = (key, label) => {
    const value = h('output.quiet', `${setup[key]}%`);
    const el = h('input', { type: 'range', min: 0, max: 100, value: setup[key], 'aria-label': label });
    el.addEventListener('input', () => { setup[key] = Number(el.value); value.textContent = `${el.value}%`; change(); });
    return [h('div', label), h('div.row', h('div.grow', h('div', el)), value)];
  };
  const target = h('select', { 'aria-label': 'Brightness curve' }, h('option', { value: '2.2' }, '2.2 (Windows, games, phones)'), h('option', { value: 'srgb' }, 'sRGB (photos)'), h('option', { value: '2.4' }, '2.4 (films in a dark room)'));
  target.value = setup.target;
  target.addEventListener('change', () => { setup.target = target.value; change(); });
  const keep = h('button.main', { type: 'button', disabled: setup.on }, 'Keep it');
  keep.addEventListener('click', doing(keep, async () => {
    await api('POST', 'screen/save', { ...setup, on: true });
    toast('Saved. It is put back by itself after games and restarts, as long as Grim PC Health runs.');
    again();
  }));
  const see = h('button', { type: 'button' }, 'Show it without');
  see.addEventListener('click', doing(see, async () => {
    await api('POST', 'screen/try', { ...setup, on: false });
    await wait(1800);
    await tryIt();
  }));
  if (sessionStorage.tryIt) { // just measured: show what it does
    sessionStorage.removeItem('tryIt');
    if (!setup.on) change();
  }
  const on = h('input', { type: 'checkbox', checked: setup.on, disabled: !measured });
  on.addEventListener('change', async () => {
    await api('POST', 'screen/save', { ...setup, on: on.checked }).catch((err) => toast(err.message, true));
    again();
  });

  const range = h('div', { style: 'display:flex;height:64px;background:#000;border-radius:6px;overflow:hidden' }, [2, 4, 6, 8, 11, 14, 18, 24].map((v) => h('div', { style: `flex:1;margin:12px 8px;background:rgb(${v},${v},${v})` })));
  return {
    el: [
      h('header.top', h('div', h('h1', 'Screen'), h('p.lead', 'Measures how much light the screen really gives and corrects it. It can’t add contrast a panel doesn’t have, and recordings keep their own colors.')), h('label.switch', on, h('i'), h('span', 'Correction'))),
      h('div.row', s.screens.length > 1 ? which : h('b', name), camera, eye),
      measured ? h('section.split', plot, h('div', s.gamma[id] ? [h('div.quiet', 'Measured gamma'), h('div.big', s.gamma[id].toFixed(2)), h('p.quiet', { style: 'margin-bottom:18px' }, `${verdict(s.gamma[id])} ${setup.how === 'camera' ? 'With the iPhone' : 'By eye'}${setup.measured ? `, ${when(setup.measured).toLowerCase()}` : ''}.`)] : null,
        h('div.grid', { style: 'grid-template-columns:120px minmax(0,1fr)' }, h('div', 'Curve'), target, slider('tint', 'White correction'), slider('strength', 'Strength')),
        h('div.row', { style: 'margin-top:18px' }, keep, see, timer)))
        : h('div.empty', { style: 'margin-top:22px' }, 'Not measured yet. With the iPhone it takes about a minute and needs Grim on it. By eye needs nothing.'),
      h('section', h('h2', 'Is black really black?'), h('p.quiet', { style: 'margin-bottom:10px' }, 'You should see at least the last five squares, on a black background. If the black looks gray, open NVIDIA Control Panel, Change resolution, and set Output dynamic range to Full.'), range),
    ],
    leave: () => { clearInterval(tick); clearTimeout(slow); },
  };
}

/* Measuring. */

async function stage(el) {
  document.body.append(el);
  await document.documentElement.requestFullscreen?.().catch(() => {});
  return () => {
    el.remove();
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
  };
}

async function withPhone(setup) {
  const { url, patches } = await api('POST', 'screen/session', { screen: setup.screen });
  const code = qrcode(0, 'M');
  code.addData(url);
  code.make();
  const qr = h('div.qr');
  qr.innerHTML = code.createSvgTag({ scalable: true, margin: 0 });
  const cancel = h('button', { type: 'button' }, 'Cancel');
  const note = h('p.warn');
  const card = h('div.card', h('h1', 'Point the iPhone here'), h('div.row', { style: 'gap:30px;flex-wrap:nowrap;align-items:flex-start' }, qr,
    h('ol', h('li', 'Dim the room, and let the screen warm up for 15 minutes.'), h('li', 'Turn off HDR, Night light and dynamic contrast on this screen.'), h('li', 'In Grim, open Screen meter and scan this code. Or scan it with the Camera app.'),
      h('li', 'Lean the phone on something, about a hand’s width from the middle of the screen, straight at it.'), h('li', 'If Windows Firewall asks, allow private networks.'))), note, h('div', cancel));
  const el = h('div.stage', { role: 'dialog', 'aria-label': 'Measure with the iPhone' }, card);
  const close = await stage(el);
  let over = false;
  cancel.addEventListener('click', () => { over = true; });
  const key = (e) => { if (e.key === 'Escape') over = true; };
  document.addEventListener('keydown', key);
  const full = () => { if (!document.fullscreenElement && el.classList.contains('patch')) over = true; };
  document.addEventListener('fullscreenchange', full);
  let shown = -1;
  try {
    while (!over) {
      const s = await api('GET', 'screen/session');
      if (s.done) {
        toast(`Measured with ${s.joined}.`);
        return true;
      }
      const measuring = s.joined && s.index >= 0 && !s.error;
      el.classList.toggle('patch', measuring);
      card.hidden = measuring;
      if (measuring) {
        if (s.index !== shown && s.index < patches.length) {
          const v = patches[s.index];
          el.style.background = `rgb(${v},${v},${v})`;
          await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
          shown = s.index;
          await api('POST', 'screen/shown', { index: shown });
        }
      } else {
        shown = -1;
        el.style.background = '#000';
        note.textContent = s.error || '';
      }
      await wait(measuring ? 60 : 500);
    }
    return false;
  } finally {
    document.removeEventListener('keydown', key);
    document.removeEventListener('fullscreenchange', full);
    close();
    await api('DELETE', 'screen/session').catch(() => {});
  }
}

/** Lines of black and white give an exact share of the light, whatever the screen does; the square is matched to them. */
async function byEye(setup) {
  const { url } = await api('POST', 'screen/session', { screen: setup.screen });
  const canvas = h('canvas');
  const swatch = h('div.swatch');
  const say = h('div');
  const slide = h('input', { type: 'range', min: 0, max: 255, step: 1, 'aria-label': 'Brightness of the square' });
  const red = h('input', { type: 'range', min: 70, max: 100, value: 100, 'aria-label': 'Less red' });
  const blue = h('input', { type: 'range', min: 70, max: 100, value: 100, 'aria-label': 'Less blue' });
  const next = h('button.main', { type: 'button' }, 'Next');
  const cancel = h('button', { type: 'button' }, 'Cancel');
  const controls = h('div');
  const el = h('div.stage', { role: 'dialog', 'aria-label': 'Set by eye' }, canvas, swatch, h('div.desk', say, controls, h('div.row', h('div.grow'), cancel, next)));
  const close = await stage(el);
  const pattern = (white, of) => {
    canvas.width = Math.round(innerWidth * devicePixelRatio);
    canvas.height = Math.round(innerHeight * devicePixelRatio);
    const g = canvas.getContext('2d');
    g.fillStyle = '#000';
    g.fillRect(0, 0, canvas.width, canvas.height);
    g.fillStyle = '#fff';
    for (let y = 0; y < canvas.height; y += of) g.fillRect(0, y, canvas.width, white);
  };
  // The window can still be growing to full screen.
  let lines = [1, 2];
  const fit = () => lines && pattern(...lines);
  addEventListener('resize', fit);
  const beat = setInterval(() => api('GET', 'screen/session').catch(() => {}), 5000); // still here
  const step = () => new Promise((r) => { next.onclick = () => r(true); cancel.onclick = () => r(false); el.onkeydown = (e) => { if (e.key === 'Escape') r(false); if (e.key === 'Enter') r(true); }; });
  try {
    const points = [];
    for (const [i, [white, of]] of [[1, 2], [1, 4], [3, 4], [1, 8]].entries()) {
      lines = [white, of];
      fit();
      const show = () => { swatch.style.background = `rgb(${slide.value},${slide.value},${slide.value})`; };
      slide.value = Math.round(255 * (white / of) ** (1 / 1.9));
      slide.oninput = show;
      show();
      say.replaceChildren(h('b', `${i + 1} of 5. `), 'Step back or squint until the lines blur. Move the slider until the square disappears in them. Arrow keys move it one step.');
      controls.replaceChildren(slide);
      slide.focus();
      if (!(await step())) return false;
      points.push({ step: Number(slide.value) / 255, light: white / of });
    }
    lines = null;
    canvas.width = canvas.width;
    canvas.style.background = '#000';
    const show = () => { swatch.style.background = `rgb(${2.55 * red.value},255,${2.55 * blue.value})`; };
    const code = qrcode(0, 'M');
    code.addData(url);
    code.make();
    const qr = h('div', { style: 'background:#fff;padding:6px;width:110px;height:110px;flex:none' });
    qr.innerHTML = code.createSvgTag({ scalable: true, margin: 0 });
    red.oninput = blue.oninput = show;
    show();
    say.replaceChildren(h('b', '5 of 5. '), 'Scan the code with the iPhone camera and hold the white page next to the square. If the square looks bluer, take blue away; if it looks redder, take red away. Skip it by pressing Next.');
    controls.replaceChildren(h('div.row', qr, h('div.grow', h('label', 'Red', red), h('label', 'Blue', blue))));
    if (!(await step())) return false;
    setup.points = [points, points, points];
    // What had to be taken away is what the screen gives too much of.
    const light = [red.value / 100, 1, blue.value / 100].map((v) => 1 / v ** 2.2);
    const most = Math.max(...light);
    setup.white = light.map((v) => v / most);
    setup.how = 'eye';
    setup.measured = new Date().toISOString();
    return true;
  } finally {
    removeEventListener('resize', fit);
    clearInterval(beat);
    close();
    await api('DELETE', 'screen/session').catch(() => {});
  }
}
