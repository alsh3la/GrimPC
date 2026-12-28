import { api, h, plural, toast } from './lib.js';
import { changesPage } from './changes.js';
import { soundPage } from './sound.js';
import { xrayPage } from './xray.js';
import { screenPage } from './screen.js';

const pages = { changes: changesPage, sound: soundPage, xray: xrayPage, screen: screenPage };
const page = document.getElementById('page');
const $ = (id) => document.getElementById(id);
let leave = null;
let turn = 0;

export const app = { state: null };

export async function refresh() {
  const s = app.state = await api('GET', 'state');
  const last = s.snapshots.at(-1);
  $('rail-changes').textContent = s.busy ? 'Looking now' : last ? `${plural(last.changes, 'change')} in the last check` : 'Nothing saved yet';
  $('rail-sound').textContent = s.sound.on ? 'On' : 'Off';
  $('rail-xray').textContent = s.looks.length ? plural(s.looks.length, 'program') : '';
  $('rail-screen').textContent = Object.values(s.screens).some((x) => x.on) ? 'Corrected' : 'Not corrected';
  $('background').checked = s.background;
  return s;
}

async function show() {
  const [name, ...rest] = location.hash.slice(1).split('/');
  const id = pages[name] ? name : 'changes';
  const mine = ++turn;
  leave?.();
  leave = null;
  for (const a of document.querySelectorAll('#rail > a')) {
    if (a.hash === `#${id}`) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
  try {
    await refresh();
    const made = await pages[id](rest.join('/'));
    if (mine !== turn) return void made.leave?.();
    page.replaceChildren(...[made.el].flat().filter(Boolean));
    leave = made.leave;
    page.scrollTop = 0;
  } catch (err) {
    if (mine === turn) page.replaceChildren(h('div.empty', err.message, ' ', h('button', { onclick: show }, 'Try again')));
  }
}

export const again = show;

$('background').addEventListener('change', async (e) => {
  try {
    await api('POST', 'background', { on: e.target.checked });
    toast(e.target.checked ? 'It starts with Windows and looks once a day.' : "It won't start with Windows.");
  } catch (err) {
    toast(err.message, true);
  }
  show();
});

/* Updates. */
let told = '';
async function lookForUpdate(now = false) {
  const u = await api('GET', `update${now ? '?now=1' : ''}`).catch(() => null);
  if (!u) return;
  $('version').textContent = u.version === 'dev' ? 'Test build' : `Version ${u.version}`;
  if (u.next && told !== u.next) {
    told = u.next;
    const go = h('button', 'Update');
    const box = h('div.toast.row', h('span', `Version ${u.next} is out.`), go);
    go.addEventListener('click', async () => {
      go.disabled = true;
      go.textContent = 'Updating...';
      try {
        await api('POST', 'update', {});
        for (;;) {
          await new Promise((r) => setTimeout(r, 500));
          const s = await api('GET', 'update');
          if (s.state === 'error') throw new Error(s.error);
          if (s.state === 'ready') break;
        }
        await api('POST', 'restart', {});
        for (;;) {
          await new Promise((r) => setTimeout(r, 700));
          const s = await api('GET', 'update').catch(() => null);
          if (s?.version === u.next) location.reload();
        }
      } catch (err) {
        box.remove();
        told = '';
        toast(err.message, true);
      }
    });
    $('toasts').append(box);
  } else if (now) {
    toast(u.offline ? "GitHub couldn't be reached." : 'This is the newest version.', u.offline);
  }
}
$('version').title = 'Check for updates';
$('version').addEventListener('click', () => lookForUpdate(true));
window.addEventListener('hashchange', show);
show();
lookForUpdate();
setInterval(lookForUpdate, 30 * 60e3);
