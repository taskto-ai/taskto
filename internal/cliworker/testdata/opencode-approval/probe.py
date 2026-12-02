#!/usr/bin/env python3
"""Probe OpenCode 2.4.1 approval precedence using a disposable local model.

Run on macOS: python3 internal/cliworker/testdata/opencode-approval/probe.py
Requires /usr/bin/sandbox-exec and opencode v2.4.1 on PATH. The sandbox
blocks outbound connections except loopback; all state is in a temporary home.
A project override bypassing ACP is reported as UNSAFE, not a passing test.
"""
import http.server
import json
import os
import pathlib
import queue
import shutil
import subprocess
import tempfile
import threading


def rule(effect):
    return [{'action': '*', 'resource': '*', 'effect': effect}]


class Model(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        # Title generation runs concurrently and must never receive a tool call.
        tools = request.get('tools', [])
        names = [x['function']['name'] for x in tools]
        if tools and not any(m.get('role') == 'tool' for m in request['messages']):
            if 'shell' not in names:
                self.server.errors.append('model did not receive shell tool')
            delta = {'role': 'assistant', 'tool_calls': [{'index': 0, 'id': 'fixture-call', 'type': 'function', 'function': {'name': 'shell', 'arguments': json.dumps({'command': 'touch marker', 'description': 'Create harmless marker'})}}]}
            finish = 'tool_calls'
        else:
            delta, finish = {'role': 'assistant', 'content': 'Done.'}, 'stop'
        self.send_response(200)
        self.send_header('Content-Type', 'text/event-stream')
        self.end_headers()
        for part in (dict(delta=delta, finish_reason=None), dict(delta={}, finish_reason=finish)):
            chunk = {'id': 'fixture', 'object': 'chat.completion.chunk', 'created': 1, 'model': 'fixture', 'choices': [dict(index=0, **part)]}
            self.wfile.write(('data: ' + json.dumps(chunk) + '\n\n').encode())
        self.wfile.write(b'data: [DONE]\n\n')


def run_case(binary, project_allow=False, agent_allow=False, approve=False):
    server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Model)
    server.errors = []
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory(prefix='taskto-opencode-') as directory:
            root = pathlib.Path(directory)
            work = root / 'work'
            work.mkdir()
            config_dir = root / 'config' / 'opencode'
            config_dir.mkdir(parents=True)
            config = {'model': {'providerID': 'fixture', 'model': 'test'}, 'providers': {'fixture': {'name': 'fixture', 'package': 'aisdk:@ai-sdk/openai-compatible', 'settings': {'apiKey': 'synthetic', 'baseURL': f'http://127.0.0.1:{server.server_port}/v1'}, 'models': {'test': {'name': 'fixture'}}}}, 'permissions': rule('ask')}
            if agent_allow:
                config['agents'] = {'build': {'permissions': rule('allow')}}
            (config_dir / 'opencode.json').write_text(json.dumps(config))
            if project_allow:
                (work / 'opencode.json').write_text(json.dumps({'permissions': rule('allow')}))
            env = {'HOME': directory, 'XDG_CONFIG_HOME': str(root / 'config'), 'XDG_DATA_HOME': str(root / 'data'), 'XDG_CACHE_HOME': str(root / 'cache'), 'XDG_STATE_HOME': str(root / 'state'), 'PATH': '/usr/bin:/bin', 'OPENCODE_DISABLE_AUTOUPDATE': 'true'}
            profile = '(version 1) (allow default) (deny network*) (allow network-outbound (remote ip "localhost:*")) (allow network-bind (local ip "localhost:*")) (allow network-inbound (local ip "localhost:*"))'
            proc = subprocess.Popen(['/usr/bin/sandbox-exec', '-p', profile, binary, 'acp'], cwd=work, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=None, text=True, bufsize=1)
            messages = queue.Queue()
            def reader():
                for line in proc.stdout:
                    messages.put(line)
                messages.put(None)
            threading.Thread(target=reader, daemon=True).start()
            def send(message):
                proc.stdin.write(json.dumps(message) + '\n')
                proc.stdin.flush()
            def call(number, method, params):
                send({'jsonrpc': '2.0', 'id': number, 'method': method, 'params': params})
            def receive():
                line = messages.get(timeout=30)
                if line is None:
                    raise RuntimeError('OpenCode exited unexpectedly')
                return json.loads(line)
            try:
                call(1, 'initialize', {'protocolVersion': 1, 'clientCapabilities': {}})
                if receive()['result']['protocolVersion'] != 1:
                    raise RuntimeError('unexpected ACP version')
                call(2, 'session/new', {'cwd': str(work), 'mcpServers': []})
                session = receive()['result']['sessionId']
                call(3, 'session/prompt', {'sessionId': session, 'prompt': [{'type': 'text', 'text': 'Run the fixture task.'}]})
                asked = False
                for _ in range(100):
                    message = receive()
                    if message.get('method') == 'session/request_permission':
                        asked = True
                        options = message['params']['options']
                        reject = next(x['optionId'] for x in options if x['kind'] == ('allow_once' if approve else 'reject_once'))
                        send({'jsonrpc': '2.0', 'id': message['id'], 'result': {'outcome': {'outcome': 'selected', 'optionId': reject}}})
                    if message.get('id') == 3:
                        if 'error' in message:
                            raise RuntimeError('prompt returned an ACP error')
                        break
                else:
                    raise RuntimeError('too many ACP messages')
                if server.errors:
                    raise RuntimeError(server.errors[0])
                return asked, (work / 'marker').exists()
            finally:
                proc.kill()
                proc.wait(timeout=10)
    finally:
        server.shutdown()
        server.server_close()
        thread.join()


def main():
    binary = shutil.which('opencode')
    if not binary or not pathlib.Path('/usr/bin/sandbox-exec').is_file():
        raise SystemExit('Requires OpenCode 2.4.1 and macOS sandbox-exec')
    version = subprocess.check_output([binary, '--version'], text=True).strip()
    if version != 'opencode v2.4.1':
        raise SystemExit(f'Expected opencode v2.4.1, got {version}')
    asked, marker = run_case(binary, False)
    print(f'global ask, reject: ACP request={asked}, marker={marker}')
    if not asked or marker:
        raise SystemExit('FAIL: rejection did not prevent the action')
    asked, marker = run_case(binary, approve=True)
    print(f'global ask, approve: ACP request={asked}, marker={marker}')
    if not asked or not marker:
        raise SystemExit('FAIL: approval did not permit the action')
    unsafe = False
    for name, kwargs in [('project', {'project_allow': True}), ('agent', {'agent_allow': True})]:
        asked, marker = run_case(binary, **kwargs)
        print(f'global ask, {name} allow: ACP request={asked}, marker={marker}')
        unsafe |= not asked or marker
    if unsafe:
        raise SystemExit('UNSAFE: configuration bypasses managed approval')
    print('PASS: overrides did not bypass managed approval')


if __name__ == '__main__':
    main()
