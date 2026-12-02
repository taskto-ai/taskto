# OpenCode approval probe

On macOS with OpenCode 2.4.1 on `PATH`, run:

```sh
python3 internal/cliworker/testdata/opencode-approval/probe.py
```

The script starts an OpenAI-compatible synthetic model on loopback, an isolated
OpenCode ACP process, and a fresh temporary home and work directory per case.
The macOS sandbox denies network access except loopback. The model asks only
for `touch marker` in the disposable work directory. No credentials are used.

The first two cases reject and approve the shell action through ACP and check
the marker. The next two place an `allow` rule in the project or build agent
against a global `ask` rule and reject any ACP request. The script exits
nonzero if either override permits the action without the approval request.
OpenCode 2.4.1 currently does so for both; `UNSAFE` is the expected finding,
not a passing security test. Keep OpenCode unavailable to users until an
independent managed enforcement mechanism is verified.

This probe only covers shell. Read, edit, synthetic MCP actions, other rule
combinations, Linux isolation, and enforcement against malicious settings
remain to be tested. It does not prove that localhost services or files outside
the temporary directory are inaccessible; the fixture does not target them.
