import hashlib, http.cookiejar, json, os, pathlib, platform, re, subprocess, sys, time, traceback, urllib.error, urllib.request, uuid

WIN, MAC = os.name == 'nt', sys.platform == 'darwin'
HERE = pathlib.Path(__file__).resolve().parent
SHOTS = pathlib.Path(os.environ['ACC_SHOTS'])
BASE, PW = 'http://127.0.0.1:18080', 'correct horse battery staple'
HOME = pathlib.Path.home()
if WIN:
    LOCAL = pathlib.Path(os.environ['LOCALAPPDATA'])
    APP, STATE = LOCAL / 'Programs/taskto-desktop/taskto-desktop.exe', LOCAL / 'taskto/node'
    NODE, FAKE = APP.with_name('taskto.exe'), HOME / '.local/bin/claude.exe'
    SLEEP = 'powershell -NoProfile -Command Start-Sleep 900'
else:
    APP = pathlib.Path('/Applications/taskto.app/Contents/MacOS/taskto-desktop')
    STATE, NODE, FAKE, SLEEP = HOME / 'Library/Application Support/taskto/node', APP.with_name('taskto'), HOME / '.local/bin/claude', 'sleep 900'
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
T0, results, count = time.time(), [], [0]

def say(*a): print(f'[{time.time()-T0:5.0f}s]', *a, flush=True)

def call(method, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    r = urllib.request.Request(BASE + path, data=data, method=method, headers={'Content-Type': 'application/json', 'Origin': BASE})
    try:
        with opener.open(r, timeout=30) as f: t = f.read()
    except urllib.error.HTTPError as e: return {'status': e.code, 'body': e.read().decode()[:400]}
    return json.loads(t) if t.strip() else {}

def ui(*args, timeout=60):
    cmd = ['powershell', '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', str(HERE / 'ui.ps1')] if WIN else [str(HERE / 'ax')]
    try: p = subprocess.run(cmd + list(args), capture_output=True, text=True, timeout=timeout, encoding='utf-8', errors='replace')
    except subprocess.TimeoutExpired: return 'ui timed out: ' + ' '.join(args)
    return (p.stdout + p.stderr).strip()

def shot(name):
    count[0] += 1
    f = str(SHOTS / f'{count[0]:02d}-{name}.png')
    say('shot', name, ui('shot', f) if WIN else subprocess.run(['screencapture', '-x', f], capture_output=True, text=True).stderr)

def click(name, which='first'):
    if WIN and which == 'dialog': name = {'Quit': 'Yes', 'Cancel': 'No'}[name]
    out = ui('click', name, which); say('click', repr(name), out[-200:]); return out.startswith('clicked')

def dump(): return ui('dump')

def until(what, ask, seconds=30, every=1.5):
    end = time.time() + seconds
    while time.time() < end:
        got = ask()
        if got: return got
        time.sleep(every)
    raise AssertionError(f'{what}: not within {seconds} s')

def procs():
    if WIN:
        out = subprocess.run(['powershell', '-NoProfile', '-Command', "Get-CimInstance Win32_Process | ? { $_.Name -match '^(taskto|claude|powershell)' } | % { $_.Name + ' ' + $_.CommandLine }"], capture_output=True, text=True).stdout
        lines = out.splitlines()
        return {'app': sum('taskto-desktop.exe' in l.split(' ')[0] and '-window' not in l for l in lines), 'node': sum('node serve' in l for l in lines), 'cli': sum(l.startswith('claude') for l in lines), 'job': sum('Start-Sleep 900' in l and l.startswith('powershell') for l in lines)}
    lines = subprocess.run(['ps', '-axo', 'args='], capture_output=True, text=True).stdout.splitlines()
    return {'app': sum(l.startswith(str(APP)) and '-window' not in l for l in lines), 'node': sum('taskto node serve' in l and not l.startswith('grep') for l in lines), 'cli': sum(l.startswith(str(FAKE)) for l in lines), 'job': sum(l == SLEEP for l in lines)}

def activity(): return call('GET', '/api/me/nodes/1/activity')
def report(): return activity().get('report') or {}
def online(): return activity().get('state') == 'reported'
def kinds(): return sorted(i['kind'] for i in report().get('running', []))
def credential(): return hashlib.sha256((STATE / 'credential').read_bytes()).hexdigest()[:12]
def scenario(s): next(STATE.glob('cli/*/config/claude')).joinpath('scenario.json').write_text(json.dumps(s))

def send(text, allow=False):
    i = call('POST', '/api/workspaces/1/conversations', {'title': text, 'model': {'provider': 'cli-claude', 'model_id': 'default'}})['id']
    if allow: call('PATCH', f'/api/workspaces/1/conversations/{i}', {'cli_permissions': 'allow_all'})
    say('send', call('POST', f'/api/workspaces/1/conversations/{i}/messages', {'content': text, 'request_id': str(uuid.uuid4())})); return i
def entries(i): return json.dumps(call('GET', f'/api/workspaces/1/conversations/{i}/entries'))
def stop(i): call('POST', f'/api/workspaces/1/conversations/{i}/stop', {})

def launch(*args):
    if MAC: subprocess.run(['open', '-a', '/Applications/taskto.app', *args])
    else: subprocess.Popen([str(APP), *args], creationflags=0x8 | 0x200, stdin=subprocess.DEVNULL, stdout=open(SHOTS / 'app.log', 'a'), stderr=subprocess.STDOUT)
    until('the app runs', lambda: procs()['app'] == 1)

def painted(): return until('the panel has content', lambda: 'This computer' in (d := dump()) and len(d.splitlines()) > 6 and d, 40)

def step(f):
    say('==', f.__name__.replace('_', ' '))
    try: said = f(); results.append(('PASS', f.__name__, said or ''))
    except Exception as e:
        traceback.print_exc(); shot('failed-' + f.__name__); say(dump()[:3000]); say(procs()); results.append(('FAIL', f.__name__, str(e)[:300]))
    say(results[-1])
    return results[-1][0] == 'PASS'

def ended(job=0):
    until('app, node and CLI end', lambda: (p := procs())['app'] + p['node'] + p['cli'] == 0, 30)
    until('the server says offline', lambda: activity().get('state') == 'offline', 30)
    assert procs()['job'] == job, procs()

def quit_agreeing():
    assert click('Quit'); time.sleep(3)
    if procs()['app']: shot('quit-question'); say(dump()[-600:]); assert click('Quit', 'dialog')

def server_is_set_up():
    token = os.environ['ACC_TOKEN'].strip()
    r = call('POST', '/api/setup', {'email': 'owner@example.com', 'name': 'Owner', 'password': PW, 'workspace_name': 'Home', 'setup_token': token})
    assert r.get('user'), r
    FAKE.parent.mkdir(parents=True, exist_ok=True); FAKE.write_bytes(pathlib.Path(os.environ['ACC_FAKE']).read_bytes()); FAKE.chmod(0o755)

def a_real_link_opens_the_app():
    c = call('POST', '/api/me/nodes/pairing', {'password': PW}); say(sorted(c))
    link = c.get('link') or 'taskto://pair?' + urllib.parse.urlencode({'server': BASE, 'code': c['code']})
    os.startfile(link) if WIN else subprocess.run(['open', link], check=True)
    d = painted(); shot('link'); say(d[:1500]); until('Connect is there', lambda: 'Connect' in dump())

def pairing():
    assert click('Connect'); node = until('the server knows it', lambda: (call('GET', '/api/me/nodes').get('nodes') or [None])[0], 40); time.sleep(3)
    shot('phrase'); assert node['phrase'] in dump(), 'the panel does not show the phrase ' + node['phrase']
    call('POST', f"/api/me/nodes/{node['id']}/confirm", {'password': PW, 'workspaces': [1]})
    until('online', online, 60); assert report()['app'] is True; time.sleep(3); shot('paired'); return 'same phrase on both sides'

def a_turn():
    call('POST', '/api/me/cli-accounts/claude/login', {'node_id': 1})
    until('the sign-in waits', lambda: call('GET', '/api/me/cli-accounts/claude/login').get('state') == 'waiting')
    call('POST', '/api/me/cli-accounts/claude/login/code', {'code': os.environ['ACC_CODE']})
    until('signed in', lambda: next(a for a in call('GET', '/api/me/cli-accounts')['accounts'] if a['id'] == 'claude')['state'] == 'connected')
    scenario({}); i = send('hello acceptance'); until('the answer', lambda: 'hello acceptance' in (e := entries(i)) and 'echo:' in e, 40)

def pause_and_resume():
    assert click('Pause'); until('paused', lambda: report().get('paused') is True, 15); time.sleep(2); shot('paused')
    i = send('while paused'); until('refused', lambda: 'paused' in entries(i).split('while paused')[-1], 30)
    assert click('Resume'); until('resumed', lambda: report().get('paused') is False, 15)

def quit_with_a_turn():
    scenario({'sleep_ms': 600000}); i = send('a long turn'); until('a turn runs', lambda: kinds() == ['turn'], 30); time.sleep(3); shot('working')
    say('tray:', ui('tray')); assert click('Quit'); time.sleep(3); shot('quit-question'); d = dump(); say(d[-900:]); say('focused:', ui('focused'))
    assert click('Cancel', 'dialog'); time.sleep(2); p = procs(); assert p['app'] == 1 and p['node'] >= 1 and p['cli'] >= 1, p
    quit_agreeing(); ended(); return 'cancel kept all; agreeing ended app, node and CLI'

def start_again():
    before = credential(); launch(); painted(); until('online', online, 60); assert credential() == before
    try: until('the ended turn runs again', lambda: 'turn' in kinds(), 30); r = 'the ended turn runs again by itself'
    except AssertionError: r = 'no turn runs within 30 s'
    shot('started-again')
    for c in call('GET', '/api/workspaces/1/conversations').get('conversations', []): stop(c['id'])
    until('idle', lambda: kinds() == [], 30); return 'credential unchanged; ' + r

def a_job_outlives_quit():
    say(subprocess.run([str(NODE), 'node', 'settings', 'set', 'cli.allow_unprompted', 'true'], capture_output=True, text=True))
    scenario({'mcp': [{'tool': 'start_job', 'args': {'command': SLEEP, 'hours': 1}}]}); i = send('start a job', True)
    try: until('only the job runs', lambda: kinds() == ['job'], 40)
    except AssertionError: say(entries(i)[-1500:]); raise
    time.sleep(2); shot('job'); quit_agreeing(); ended(job=1); launch(); painted(); until('the job is seen again', lambda: kinds() == ['job'], 60)

def web_window_keeps_its_sign_in():
    assert click('Open taskto.ai'); until('the sign-in page', lambda: 'Password' in dump(), 40); time.sleep(2); shot('web'); say(ui('type', 'Email', 'owner@example.com')); say(ui('type', 'Password', PW)); assert click('Sign in', 'last')
    until('signed in', lambda: 'Workspace admin' in dump(), 40); time.sleep(3); shot('web-signed-in')
    quit_agreeing(); until('ended', lambda: procs()['app'] == 0); time.sleep(2); launch(); painted(); assert click('Open taskto.ai')
    until('still signed in', lambda: 'Workspace admin' in dump(), 40); time.sleep(2); shot('web-after-restart')

def closing_hides_and_a_second_start_shows():
    say(ui('close', 'This computer')); time.sleep(3); shot('closed'); assert procs()['app'] == 1
    subprocess.Popen([str(APP)], stdin=subprocess.DEVNULL) if WIN else subprocess.run(['open', '-a', '/Applications/taskto.app']); time.sleep(4); painted(); assert procs()['app'] == 1; shot('shown-again')

def tray():
    for name in ('Pause', 'Resume'):
        say(ui('traymenu', name)); shot('tray-' + name); until(name, lambda: report().get('paused') is (name == 'Pause'), 15); time.sleep(2); say(ui('tray')); shot('tray-after-' + name)

def quit_from_the_tray():
    scenario({'sleep_ms': 600000}); i = send('tray turn'); until('a turn runs', lambda: 'turn' in kinds(), 30); time.sleep(3); shot('tray-working'); say(ui('tray')); say(ui('traymenu', 'Quit')); time.sleep(3); shot('tray-quit'); say('focused:', ui('focused'))
    assert click('Cancel', 'dialog'); time.sleep(1); assert procs()['app'] == 1; stop(i)

def command_q():
    scenario({'sleep_ms': 600000}); i = send('cmd q turn'); until('a turn runs', lambda: 'turn' in kinds(), 30); launch(); time.sleep(2); say(ui('key', 'cmd+q')); time.sleep(3); shot('cmd-q'); say(dump()[-700:]); say('focused:', ui('focused'))
    assert click('Cancel', 'dialog'); time.sleep(1); assert procs()['app'] == 1

def dock_menu():
    say(ui('dock', 'Quit')); time.sleep(3); shot('dock-quit'); say(dump()[-700:]); assert procs()['app'] == 1; assert click('Cancel', 'dialog'); time.sleep(1); assert procs()['app'] == 1

def quit_event_as_a_logout_sends():
    say(subprocess.run(['osascript', '-e', 'with timeout of 10 seconds', '-e', 'tell application id "ai.taskto.desktop" to quit', '-e', 'end timeout'], capture_output=True, text=True)); time.sleep(4); shot('quit-event'); say(dump()[-700:]); p = procs(); say(p)
    say('focused:', ui('focused')); asked = p['app'] and click('Cancel', 'dialog'); time.sleep(1); assert asked and procs()['app'] == 1; return 'asks first'

def logout_event():
    say(subprocess.run(['osascript', '-e', 'with timeout of 10 seconds', '-e', 'tell application id "ai.taskto.desktop" to «event aevtquit» given «class why?»:«class logo»', '-e', 'end timeout'], capture_output=True, text=True)); time.sleep(5); shot('logout-event'); p = procs(); say(dump()[-500:])
    assert p['app'] == 0, p; return f'quits without a question, as a logout must: {p}'

def where_cookies_are():
    for d in ('Library/HTTPStorages', 'Library/WebKit', 'Library/Cookies', 'Library/Application Support/taskto-desktop'):
        for f in sorted((HOME / d).rglob('*')):
            if 'taskto' in str(f) and f.is_file(): say(f.relative_to(HOME), f.stat().st_size, 'has the session cookie name' if b'taskto_' in f.read_bytes() else '')

steps = [server_is_set_up, a_real_link_opens_the_app, pairing, a_turn, pause_and_resume, quit_with_a_turn, start_again, a_job_outlives_quit, closing_hides_and_a_second_start_shows, web_window_keeps_its_sign_in]
steps += [tray, quit_from_the_tray, command_q, quit_event_as_a_logout_sends, dock_menu, logout_event] if MAC else [tray, quit_from_the_tray]
import urllib.parse
for n, s in enumerate(steps):
    if not step(s) and n < 3: break
    if n > 2 and not procs()['app']:
        try: launch(); painted()
        except Exception as e: say('could not start again', e)
print('\n'.join(' | '.join(map(str, r)) for r in results))
(SHOTS / 'results.txt').write_text('\n'.join(' | '.join(map(str, r)) for r in results), encoding='utf-8')
