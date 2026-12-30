import { expect, test, vi } from 'vitest'
import { type CliStep, cliSteps, describeCall } from './cliSteps'

const bare = (output: string) => cliSteps(output).map(({ line: _, ...step }) => step)
const kinds = (steps: { kind: CliStep['kind'] }[]) => steps.map((step) => step.kind)

test('narration, a tool and its question become steps, with the repeated command said once', () => {
  const find = 'find files -maxdepth 3 -type f | head -100'
  expect(
    bare(
      [
        'I will start by exploring the knowledge',
        ' base structure.',
        '▸ shell {"cwd":"/homes/work"}',
        `▸ ${find} ${find}`,
        `? OpenCode asks to use ${find}: ${find}`,
        '  ✓ allowed',
        `▸ ${find} ${find}`,
        'Before I create any cards:',
        '',
        '1. **Goal**: what is it about?',
        '',
      ].join('\n'),
    ),
  ).toEqual([
    { kind: 'narration', text: 'I will start by exploring the knowledge\n base structure.' },
    { kind: 'call', text: 'shell {"cwd":"/homes/work"}' },
    { kind: 'call', text: find, ask: { product: 'OpenCode', answer: { allowed: true } } },
    { kind: 'narration', text: 'Before I create any cards:\n\n1. **Goal**: what is it about?' },
  ])
})

test('the shorter lines the sidecar writes now read the same as the old doubled ones', () => {
  const old = '▸ ls -la ls -la\n? OpenCode asks to use ls -la: ls -la\n  ✓ allowed\n'
  const now = '▸ ls -la\n? OpenCode asks to use ls -la\n  ✓ allowed\n'
  expect(bare(now)).toEqual(bare(old))
})

test('a long command under its shortened title is said once', () => {
  const command = `grep -rn ${'needle '.repeat(40)}`.slice(0, 280)
  const title = `${command.slice(0, 190)}…`
  expect(bare(`▸ ${title} ${command}\n`)).toEqual([{ kind: 'call', text: command }])
})

test('the same command from another agent is a second run and stays', () => {
  const again = '▸ Bash {"command":"ls"}\n? Claude Code asks to use Bash: ls\n  ✓ allowed\n▸ Bash {"command":"ls"}\n'
  expect(kinds(cliSteps(again))).toEqual(['call', 'call'])
  expect(bare(again)[0]).toMatchObject({ ask: { answer: { allowed: true } } })
})

test('an answer joins only the one open question right above it', () => {
  const [ask, prose, answer] = bare('? Claude Code asks to use Bash: ls\nStill looking\n  ✓ allowed\n')
  expect(ask).toEqual({ kind: 'call', text: 'Bash ls', ask: { product: 'Claude Code' } })
  expect(prose).toEqual({ kind: 'narration', text: 'Still looking' })
  expect(answer).toEqual({ kind: 'answer', answer: { allowed: true } })

  const two = bare('? Codex asks to use shell: ls\n? Codex asks to use shell: pwd\n  ✗ not allowed (no)\n')
  expect(two).toEqual([
    { kind: 'call', text: 'shell ls', ask: { product: 'Codex' } },
    { kind: 'call', text: 'shell pwd', ask: { product: 'Codex' } },
    { kind: 'answer', answer: { allowed: false, reason: 'no' } },
  ])
  expect(bare('  ✓ allowed\n')).toEqual([{ kind: 'plain', text: '✓ allowed' }])
})

test('a refusal keeps the reason it gave', () => {
  expect(bare('? Codex asks to use shell: ls\n  ✗ not allowed (the owner said no)\n')).toEqual([
    {
      kind: 'call',
      text: 'shell ls',
      ask: { product: 'Codex', answer: { allowed: false, reason: 'the owner said no' } },
    },
  ])
})

test('every beginning of a streamed output keeps all its words', () => {
  const output =
    'Looking\n▸ Bash {"command":"npm test"}\n  ✗ Bash: Exit code 1\n? Claude Code asks to use Bash: npm ci\n  ✓ allowed\n· a notice\n```sh\n▸ x\n```\n'
  for (let end = 0; end <= output.length; end++) {
    const part = output.slice(0, end)
    const shown = JSON.stringify(cliSteps(part))
    for (const word of ['Looking', 'npm test', 'Exit code 1', 'npm ci', 'a notice'])
      if (part.includes(word)) expect(shown, `${end}`).toContain(word)
  }
  expect(bare('Looking\n▸')).toEqual([
    { kind: 'narration', text: 'Looking' },
    { kind: 'plain', text: '▸' },
  ])
  expect(kinds(cliSteps('? Claude Co'))).toEqual(['narration'])
})

test('steps keep their keys while the output grows', () => {
  const before = cliSteps('One\n▸ Bash {"command":"ls"}\nTwo')
  const after = cliSteps('One\n▸ Bash {"command":"ls"}\nTwo\n▸ Bash {"command":"pwd"}\n')
  expect(after.slice(0, 3).map((step) => step.line)).toEqual(before.map((step) => step.line))
})

test('a transcript cut at 64 KiB shows its broken first line as plain text', () => {
  const tail = '\n▸ Bash {"command":"ls"}\nDone'
  const cut = `${'x'.repeat((64 << 10) - tail.length)}${tail}`
  expect(cut).toHaveLength(64 << 10)
  expect(kinds(cliSteps(cut))).toEqual(['plain', 'call', 'narration'])
})

test('a fence whose start was cut away does not swallow the steps after it', () => {
  const tail = '\n```\nThen\n▸ Bash {"command":"ls"}\n```sh\nls\n```\n'
  const cut = `${'x'.repeat((64 << 10) - tail.length)}${tail}`
  expect(kinds(cliSteps(cut))).toEqual(['plain', 'narration', 'call', 'narration'])
})

test('a restart and the sign-in notices are notices, and a question before a restart takes no later answer', () => {
  expect(
    bare(
      [
        '? Claude Code asks to use Bash: ls',
        '⟲ interrupted by a restart; resuming',
        '⚠ Claude Code needs you to sign in again: reconnect it (Settings → Coding agents).',
        '✓ Claude Code is signed in again: continuing.',
        '· waiting for another turn to finish',
        '? Claude Code asks to use Bash: ls',
        '  ✓ allowed',
      ].join('\n'),
    ),
  ).toEqual([
    { kind: 'call', text: 'Bash ls', ask: { product: 'Claude Code' } },
    { kind: 'notice', text: 'interrupted by a restart; resuming', said: { is: 'resumed' } },
    {
      kind: 'notice',
      text: 'Claude Code needs you to sign in again: reconnect it (Settings → Coding agents).',
    },
    {
      kind: 'notice',
      text: 'Claude Code is signed in again: continuing.',
      said: { is: 'signedIn', cli: 'Claude Code' },
    },
    { kind: 'notice', text: 'waiting for another turn to finish', said: { is: 'waiting' } },
    { kind: 'call', text: 'Bash ls', ask: { product: 'Claude Code', answer: { allowed: true } } },
  ])
})

test('a command of several lines stays one step while its quotes or heredoc are open', () => {
  const heredoc = "cat > notes.md <<'EOF'\n# Title\n\nIt's here\nEOF"
  const quoted = 'git commit -m "one\n\ntwo"'
  expect(bare(`▸ shell ${heredoc}\nWritten.\n? Claude Code asks to use Bash: ${quoted}\n  ✓ allowed\n`)).toEqual([
    { kind: 'call', text: `shell ${heredoc}` },
    { kind: 'narration', text: 'Written.' },
    { kind: 'call', text: `Bash ${quoted}`, ask: { product: 'Claude Code', answer: { allowed: true } } },
  ])
  expect(bare('▸ cd a\nls cd a\nls\nDone\n')).toEqual([
    { kind: 'call', text: 'cd a\nls' },
    { kind: 'narration', text: 'Done' },
  ])
})

test('a command cut at 300 characters keeps the lines up to the cut', () => {
  const input = `cd one\n${'echo two\n'.repeat(60)}`.slice(0, 300)
  expect(bare(`▸ shell ${input}\nDone\n`)).toEqual([
    { kind: 'call', text: `shell ${input}` },
    { kind: 'narration', text: 'Done' },
  ])
})

test('a quote that never closes takes no narration with it', () => {
  expect(bare("▸ Read what's new\nHere it is.\n")).toEqual([
    { kind: 'call', text: "Read what's new" },
    { kind: 'narration', text: 'Here it is.' },
  ])
})

test('an apostrophe in a title opens no quote, so the sentence after it stays narration', () => {
  expect(bare(`▸ Check the user's files {"path":"a"}\nI'll read them **now**.\nThen more\n`)).toEqual([
    { kind: 'call', text: `Check the user's files {"path":"a"}` },
    { kind: 'narration', text: "I'll read them **now**.\nThen more" },
  ])
})

const claudeAsks = (command: string) => {
  const input = JSON.stringify({ command }).slice(0, 300)
  return `▸ Bash ${input}\n? Claude Code asks to use Bash: ${command.slice(0, 300)}\n  ✓ allowed\n`
}
const allowed = { product: 'Claude Code', answer: { allowed: true } }

test('a question about the command above it joins that call, whatever its lines', () => {
  const command = 'cd web\n# build it\n▸ not a tool\npnpm test'
  expect(bare(claudeAsks(command))).toEqual([
    { kind: 'call', text: `Bash ${JSON.stringify({ command })}`, ask: allowed },
  ])
  const running = claudeAsks(command).split('# build it')[0]
  expect(kinds(cliSteps(`${running}`))).toEqual(['call'])
})

test('a question about a command cut short shows the longer of the two once', () => {
  for (const command of [`echo ${'word '.repeat(80)}`, `cd web\n${'pnpm test\n'.repeat(40)}`]) {
    expect(bare(claudeAsks(command))).toEqual([{ kind: 'call', text: `Bash ${command.slice(0, 300)}`, ask: allowed }])
  }
})

test('a question about another command stays a step of its own', () => {
  const steps = bare('▸ Bash {"command":"ls"}\n? Claude Code asks to use Bash: ls -la\n  ✓ allowed\n')
  expect(steps).toEqual([
    { kind: 'call', text: 'Bash {"command":"ls"}' },
    { kind: 'call', text: 'Bash ls -la', ask: allowed },
  ])
})

test('a long run of spaces or empty lines is read at once', () => {
  const started = performance.now()
  for (const gap of [' ', '\n']) cliSteps(`a${gap.repeat(65_000)}b`)
  expect(performance.now() - started).toBeLessThan(500)
})

test('marks inside a fenced block are part of the block, and an open fence hides no later step', () => {
  const fenced = 'Try:\n```sh\n▸ not a tool\n? Codex asks to use shell\n```'
  expect(bare(`${fenced}\n▸ Bash {"command":"ls"}\n`)).toEqual([
    { kind: 'narration', text: fenced },
    { kind: 'call', text: 'Bash {"command":"ls"}' },
  ])
  expect(kinds(cliSteps('```sh\nls\n▸ Bash {"command":"ls"}\n'))).toEqual(['narration', 'call'])
})

test('thousands of fences that never close are looked through once each kind', () => {
  const exec = vi.spyOn(RegExp.prototype, 'exec')
  const lines = 4000
  cliSteps('```sh\n'.repeat(lines))
  const calls = exec.mock.calls.length
  exec.mockRestore()
  expect(calls).toBeLessThan(lines * 20)
})

test('narration that starts with a mark is never a question, an answer or a sign-in', () => {
  for (const line of [
    '? What is the goal',
    '✓ Tests pass',
    '⚠ Careful here',
    '✗ It broke',
    '⚠ The user needs you to sign in again.',
    '✓ GitHub is signed in again: continuing.',
  ])
    expect(bare(line)).toEqual([{ kind: 'narration', text: line }])
  expect(bare('  ✓ Tests pass')).toEqual([{ kind: 'plain', text: '✓ Tests pass' }])
  expect(bare('▸ Next I will read the plan')).toEqual([{ kind: 'call', text: 'Next I will read the plan' }])
})

test('a problem’s other lines are plain text, not Markdown', () => {
  expect(bare('  ✗ Bash: Exit code 1\n# example/importer\nno such file\n\nLet me **try** again\n')).toEqual([
    { kind: 'problem', text: 'Bash: Exit code 1' },
    { kind: 'plain', text: '# example/importer\nno such file' },
    { kind: 'narration', text: 'Let me **try** again' },
  ])
})

test('a call is described by what it works on', () => {
  expect(describeCall('Bash {"command":"npm test","description":"Run"}')).toEqual({
    name: 'Bash',
    detail: 'npm test',
    partial: true,
  })
  expect(describeCall('Read {"file_path":"/a/b.ts"}')).toEqual({ name: 'Read', detail: '/a/b.ts', partial: false })
  expect(describeCall('Write {"file_path":"/a/b.ts","content":"cut he')).toEqual({
    name: 'Write',
    detail: '/a/b.ts',
    partial: true,
  })
  expect(describeCall('Edit {"old":"cut he')).toEqual({ name: 'Edit', detail: '{"old":"cut he', partial: false })
  expect(describeCall('mcp__taskto__search_docs {"query":"plan"}')).toEqual({
    name: 'mcp__taskto__search_docs',
    tasktoTool: 'search_docs',
    detail: 'plan',
    partial: false,
  })
  expect(describeCall('find files | head')).toEqual({ name: '', detail: 'find files | head', partial: false })
})
