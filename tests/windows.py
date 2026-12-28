"""Runs the finished program on a real Windows: python tests/windows.py GrimPCHealth.exe Old.exe"""
import hashlib, http.server, json, os, pathlib, shutil, subprocess, sys, threading, time, urllib.request, winreg

exe, old = (os.path.abspath(p) for p in sys.argv[1:3])
BASE = 'http://127.0.0.1:55190'
RUN = r'Software\Microsoft\Windows\CurrentVersion\Run'
shots = pathlib.Path('screenshots'); shots.mkdir(exist_ok=True)
failed = []


def api(method, path, body=None, wait=240):
    data = None if body is None else json.dumps(body).encode()
    r = urllib.request.Request(f'{BASE}/api/{path}', data=data, method=method, headers={'X-Grim': '1'})
    try:
        return json.load(urllib.request.urlopen(r, timeout=wait))
    except urllib.error.HTTPError as e:
        return {'error': e.read().decode()}


def check(name, ok, more=''):
    print('ok  ' if ok else 'FAIL', name, '' if ok else more, flush=True)
    if not ok:
        failed.append(name)


def alive(wait=30):
    for _ in range(wait * 5):
        try:
            return urllib.request.urlopen(BASE + '/__alive', timeout=2).read() == b'grim-pc-health'
        except OSError:
            time.sleep(.2)
    return False


def run(*cmd):
    return subprocess.run(cmd, capture_output=True, text=True, errors='replace').stdout


def start_type(service):
    with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, rf'SYSTEM\CurrentControlSet\Services\{service}') as k:
        return winreg.QueryValueEx(k, 'Start')[0]


app = subprocess.Popen([exe, '--serve'])
try:
    check('starts', alive())
    try:
        urllib.request.urlopen(BASE + '/api/state', timeout=5)
        check('refuses other pages', False)
    except urllib.error.HTTPError as e:
        check('refuses other pages', e.code == 403)

    # What changed
    before = start_type('Spooler')
    subprocess.run(['powercfg', '/change', 'standby-timeout-ac', '0'])
    t = time.time()
    a = api('POST', 'snapshot', {})
    print('snapshot took', round(time.time() - t), 's', a)
    check('reads every part', not a.get('failed') or set(a['failed']) <= {'sound'}, a)
    with winreg.CreateKeyEx(winreg.HKEY_CURRENT_USER, RUN, 0, winreg.KEY_SET_VALUE) as k:
        winreg.SetValueEx(k, 'Grim test', 0, winreg.REG_SZ, r'C:\Windows\notepad.exe')
    subprocess.run(['powercfg', '/change', 'standby-timeout-ac', '45'])
    run('sc', 'config', 'Spooler', 'start=', 'disabled')
    run('schtasks', '/create', '/tn', 'GrimTest', '/tr', 'notepad.exe', '/sc', 'onlogon', '/f')
    time.sleep(1.1)
    b = api('POST', 'snapshot', {})
    found = api('GET', f"changes?from={a['id']}&to={b['id']}")['changes']
    for c in found:
        print('   ', c['section'], c['name'], '|', c['before'], '->', c['after'][:80])
    ids = {c['id']: c for c in found}
    want = {'startup|me|run|Grim test': 'added', 'power|sleep': 'changed', 'services|Spooler': 'changed', r'tasks|\GrimTest': 'added'}
    for i, kind in want.items():
        check('notices ' + i, ids.get(i, {}).get('kind') == kind, ids.get(i))
        r = api('POST', 'undo', {'from': a['id'], 'to': b['id'], 'id': i})
        check('puts back ' + i, r is True, r)
    check('service is really back', start_type('Spooler') == before, start_type('Spooler'))
    check('task is really off', 'Disabled' in run('schtasks', '/query', '/tn', 'GrimTest', '/fo', 'list'))
    time.sleep(1.1)
    c = api('POST', 'snapshot', {})
    left = {x['id']: x for x in api('GET', f"changes?from={a['id']}&to={c['id']}")['changes']}
    check('sleep is really back', 'power|sleep' not in left, left)
    check('startup entry is off', left.get('startup|me|run|Grim test', {}).get('after', '').startswith('Off'), left)
    check('refuses to undo twice', 'error' in (api('POST', 'undo', {'from': a['id'], 'to': b['id'], 'id': 'power|sleep'}) or {}))

    # Sound
    s = api('GET', 'sound')
    outs = [d for d in s.get('devices') or [] if d['flow'] == 0 and d['ready']]
    print('sound:', s.get('error'), s.get('devices'), s.get('now'))
    if outs:
        d = {'id': outs[-1]['id'], 'name': outs[-1]['name']}
        none = {'id': '', 'name': ''}
        note = subprocess.Popen(['powershell', '-NoProfile', '-Command', '$p=New-Object Media.SoundPlayer "$env:SystemRoot\\Media\\Alarm01.wav"; $p.PlayLooping(); Start-Sleep 60'])
        time.sleep(5)
        r = api('POST', 'sound', {'on': True, 'tell': False, 'output': d, 'calls': d, 'input': none, 'inputCalls': none, 'rules': [{'app': 'powershell.exe', 'output': d, 'input': none}]})
        check('takes the rules', r is True, r)
        s = api('GET', 'sound')
        print([e['text'] for e in s['events']]); print('build', sys.getwindowsversion())
        check('main output is the chosen one', s['now']['output'] == d['id'])
        check('gives one app its device', any('Powershell.exe' in e['text'] and e['good'] for e in s['events']), s['events'])
        n = len(s['events'])
        api('POST', 'sound', s['config'])
        check('the app kept it', len(api('GET', 'sound')['events']) == n)
        note.kill()
    else:
        print('no sound device on this machine; not tested')

    # Program X-ray
    shutil.copy(r'C:\Program Files\Git\cmd\git.exe', 'git-copy.exe')
    data = open('git-copy.exe', 'rb').read()
    r = urllib.request.Request(BASE + '/api/xray/drop?name=git-copy.exe', data=data, method='POST', headers={'X-Grim': '1'})
    v = json.load(urllib.request.urlopen(r, timeout=120))
    print(json.dumps(v['look'])[:900])
    check('reads a signature', v['look']['signed'] == 'valid', v['look'])
    r = urllib.request.Request(BASE + '/api/xray/drop?name=mine.exe', data=open(exe, 'rb').read(), method='POST', headers={'X-Grim': '1'})
    check('sees a missing signature', json.load(urllib.request.urlopen(r, timeout=120))['look']['signed'] == 'none')
    print('sandbox:', api('GET', 'xray/sandbox'))
    out = pathlib.Path('inside').absolute(); shutil.rmtree(out, ignore_errors=True); out.mkdir()
    bat = pathlib.Path('try-me.bat').absolute()
    bat.write_text('@echo off\r\necho x> "%APPDATA%\\grim-made-this.exe"\r\nreg add HKCU\\Software\\GrimMade /v a /d hello /f\r\nreg add ' + 'HKCU\\' + RUN + ' /v GrimMade /d notepad.exe /f\r\ncurl -s -m 20 https://example.com -o nul\r\nping -n 4 127.0.0.1 >nul\r\n')
    t = time.time()
    p = subprocess.Popen([exe, '--inside', str(out), str(bat)])
    rep = {}
    while time.time() - t < 900 and p.poll() is None:
        time.sleep(2)
        if time.time() - t > 600:
            (out / 'stop.txt').write_text('stop')
    rep = json.loads((out / 'report.json').read_text(encoding='utf-8'))
    print('inside took', round(time.time() - t), 's', rep['state'], rep.get('error'), len(rep['files'] or []), 'files', len(rep['registry'] or []), 'values')
    for f in rep['findings'] or []:
        print('   ', f)
    print('   ', [f['path'] for f in rep['files'] or []][:25]); print('   ', [g['path'] for g in rep['registry'] or []][:25]); print('   ', rep['contacts'], rep['processes'])
    check('report: file', any('grim-made-this' in f['path'] for f in rep['files'] or []))
    check('report: registry', any('GrimMade' in g['path'] for g in rep['registry'] or []))
    check('report: starts with Windows', any(f['title'] == 'Starts with Windows' for f in rep['findings'] or []))
    check('report: went online', any(c['program'].lower() == 'curl.exe' for c in rep['contacts'] or []), rep['contacts'])

    # Screen
    s = api('GET', 'screen')
    print('screens', s.get('screens'))
    if s.get('screens'):
        pts = [[{'step': .5, 'light': .3}]] * 3
        print('ramp:', str(api('POST', 'screen/try', {'screen': s['screens'][0]['id'], 'on': True, 'points': pts, 'white': [1, 1, 1], 'target': '2.2', 'tint': 100, 'strength': 50}))[:200])
    check('saves "start with Windows"', api('POST', 'background', {'on': True}) is True and api('GET', 'state')['background'])
    check('and takes it off', api('POST', 'background', {'on': False}) is True and not api('GET', 'state')['background'])
finally:
    app.kill()
    run('sc', 'config', 'Spooler', 'start=', 'auto')

# The real window, and an update from an older version.
time.sleep(1)
new = open(exe, 'rb').read()


class Server(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = new if self.path == '/file' else json.dumps({'tag_name': 'v9.9.9', 'assets': [
            {'name': 'GrimPCHealth.exe', 'browser_download_url': 'http://127.0.0.1:55191/file', 'digest': 'sha256:' + hashlib.sha256(new).hexdigest()}]}).encode()
        self.send_response(200); self.send_header('Content-Length', str(len(body))); self.end_headers(); self.wfile.write(body)

    def log_message(self, *a): pass


threading.Thread(target=http.server.ThreadingHTTPServer(('127.0.0.1', 55191), Server).serve_forever, daemon=True).start()
folder = pathlib.Path('installed').absolute(); shutil.rmtree(folder, ignore_errors=True); folder.mkdir()
mine = folder / 'GrimPCHealth.exe'; shutil.copy(old, mine)
subprocess.Popen([str(mine)])
check('opens', alive())
time.sleep(12)
run('powershell', '-Command', "Add-Type -AssemblyName System.Windows.Forms,System.Drawing;$b=[Windows.Forms.Screen]::PrimaryScreen.Bounds;$i=New-Object Drawing.Bitmap $b.Width,$b.Height;[Drawing.Graphics]::FromImage($i).CopyFromScreen(0,0,0,0,$i.Size);$i.Save('screenshots/window.png')")
check('the window is Edge', 'msedge.exe' in run('tasklist'))
u = api('GET', 'update?now=1')
check('sees the update', u.get('next') == '9.9.9', u)
api('POST', 'update', {})
for _ in range(100):
    if api('GET', 'update')['state'] in ('ready', 'error'):
        break
    time.sleep(.3)
check('downloads it', api('GET', 'update')['state'] == 'ready', api('GET', 'update'))
check('restarts', api('POST', 'restart', {}) is True)
time.sleep(3)
check('is the new version', alive() and api('GET', 'update')['version'] == '9.9.9')
time.sleep(3)
check('cleans up after itself', [p.name for p in folder.iterdir()] == ['GrimPCHealth.exe'], list(folder.iterdir()))
print(pathlib.Path(os.environ['LOCALAPPDATA'], 'GrimPC', 'log.txt').read_text(errors='replace')[-1500:])
run('taskkill', '/f', '/im', 'msedge.exe'); run('taskkill', '/f', '/im', 'GrimPCHealth.exe')
print('\nFailed:', failed or 'nothing')
sys.exit(bool(failed))
