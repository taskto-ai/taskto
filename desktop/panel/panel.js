import { Call } from '/wails/runtime.js'

const $ = (id) => document.getElementById(id)
const call = (method, ...args) => Call.ByName(`main.Panel.${method}`, ...args)
const TUNNEL = {
  connected: 'Connected',
  connecting: 'Connecting',
  retrying: 'Offline, trying again',
  unpaired: 'Not paired',
  revoked: 'Removed on the server',
  no_workspaces: 'Waiting for you to confirm it in Settings → Computers',
  record_unusable: 'The pairing on this computer is damaged. Pair it again',
  account_disabled: 'Your account is disabled on the server',
  protocol: 'This app and the server do not match. Update both',
}

const KIND = {
  turn: 'Agent at work',
  job: 'Background job',
  sign_in: 'Sign-in',
  terminal: 'Terminal',
  browser: 'Agent browser',
}
const NAME = {
  claude: 'Claude Code',
  codex: 'Codex',
  grok: 'Grok Build',
  opencode: 'OpenCode',
  personal: 'personal',
  testing: 'testing',
  sign_in: 'signing in',
}

const SERVICE = {
  user: 'taskto already runs on this computer as a service, so the app starts no client of its own. Moving removes the service and keeps the pairing, the shared folders and the sign-ins.',
  stopped:
    'taskto is installed on this computer as a service, but the service does not seem to run, so nothing may run here now. This is also how a move that was cut off looks. Finish the move: it removes the service and keeps the pairing, the shared folders and the sign-ins.',
  protected:
    'This computer has the protected install, which only an administrator changes. The app starts no client of its own.',
}
const PROBLEM = {
  paired: 'This computer is paired. Unpair it before choosing another server',
  offer_changed: 'This offer has changed. Open the link again',
  phrase_missing:
    "This computer is paired, but its phrase can't be shown. Compare the computer's name in Settings → Computers",
  link_invalid: 'This is not a valid taskto link',
  server_invalid: 'The address must be https, or http on this computer',
  code_invalid: 'This is not a pairing code',
  reply_invalid: "The client's answer could not be read. Update taskto",
  client_failed: 'The client did not start or did not answer',
  not_saved: 'The server address could not be saved',
  window_failed: 'The taskto window did not open',
  service_user: 'taskto already runs here as a service. Move it to this app first.',
  service_stopped:
    'A service is installed here, but it does not seem to run, and the app started no client beside it. Finish the move to this app.',
  service_protected: 'This computer has the protected install. The app does not change it.',
  service_unknown: 'What the taskto program says of the service could not be read. Update the app.',
  work_running: 'Work is running on this computer. Wait for it, or stop it in taskto, then move again.',
}

let offer = 0
let paused = false
let shown = ''

const act = (work) => async (event) => {
  event?.preventDefault()
  $('error').hidden = true
  try {
    await work()
  } catch (e) {
    const text = e.message ?? String(e)
    $('error').textContent = PROBLEM[text] ?? text
    $('error').hidden = false
  }
  await refresh()
}

const what = (item) => {
  const name = NAME[item.name]
  const since = item.since
    ? `since ${new Date(item.since).toLocaleString([], { dateStyle: 'short', timeStyle: 'short' })}`
    : ''
  return [KIND[item.kind], name, since].filter(Boolean).join(' · ')
}

const activity = (doing) => {
  $('activity').hidden = !doing
  if (!doing) return
  paused = doing.paused
  $('pause').textContent = paused ? 'Resume' : 'Pause'
  $('paused').textContent = paused ? 'Paused: what runs goes on, and nothing new starts until you resume.' : ''
  const list = JSON.stringify(doing.running)
  if (list === shown) return
  shown = list
  $('running').replaceChildren(
    ...(doing.running.length ? doing.running.map(what) : ['Nothing']).map((text) => row(text)),
  )
}

const refresh = async () => {
  const view = await call('Overview')
  const running = view.client === 'running'
  $('summary').textContent = running
    ? (view.activity?.paused ? 'Paused · ' : '') + (TUNNEL[view.tunnel] ?? (view.tunnel || 'Starting'))
    : view.paired
      ? 'Client stopped'
      : 'Not paired'
  $('client').textContent =
    `${view.paired ? 'Paired' : 'Not paired'}. The client ${view.client === 'failed' ? 'stopped with an error' : `is ${view.client}`}.`
  $('problem').textContent = PROBLEM[view.problem] ?? view.problem
  $('problem').hidden = !view.problem
  $('start').disabled = running || !view.paired
  $('stop').disabled = !running
  $('pair-form').hidden = view.paired
  $('server').disabled = $('save').disabled = view.paired
  $('open').disabled = !view.server
  if (view.tunnel === 'connected') $('phrase').hidden = true
  if (document.activeElement !== $('server')) $('server').value = view.server
  offer = view.offer
  $('offer').hidden = !view.pending
  $('offer-server').textContent = view.pending
  activity(view.activity)
  $('log').textContent = view.log.join('\n')
}

const row = (text, button) => {
  const li = document.createElement('li')
  const span = document.createElement('span')
  span.textContent = text
  li.append(span)
  if (button) li.append(button)
  return li
}

const folders = async () => {
  const list = await call('Folders')
  $('folders').replaceChildren(
    ...list.map((folder) => {
      const remove = document.createElement('button')
      remove.textContent = 'Remove'
      remove.onclick = act(async () => {
        await call('RemoveFolder', folder.id)
        await folders()
      })
      return row(`${folder.label} · ${folder.mode} · ${folder.path}`, remove)
    }),
  )
}

const terminal = async () => {
  $('terminal').checked = (await call('Terminal')).on
}

const service = async () => {
  const { state, active } = await call('Service')
  $('service').hidden = state === 'none'
  $('service-text').textContent = SERVICE[state === 'user' && !active ? 'stopped' : state] ?? ''
  $('move').hidden = state !== 'user'
  $('move').textContent = active ? 'Move to this app' : 'Finish moving to this app'
}

const showPhrase = ({ phrase }) => {
  $('phrase').textContent = `Confirm this computer in Settings → Computers when it shows: ${phrase}`
  $('phrase').hidden = false
}

$('open').onclick = act(() => call('OpenTaskto'))
$('start').onclick = act(() => call('Start'))
$('stop').onclick = act(() => call('Stop'))
$('pause').onclick = act(() => call('SetPaused', !paused))
$('accept').onclick = act(async () => showPhrase(await call('AcceptPairing', offer)))
$('move').onclick = act(async () => {
  $('move').disabled = true
  try {
    await call('MoveFromService')
  } finally {
    $('move').disabled = false
    await service()
  }
})
$('dismiss').onclick = act(() => call('DismissPairing', offer))
$('server-form').onsubmit = act(async () => {
  await call('SetServer', $('server').value)
  $('server').blur()
})
$('pair-form').onsubmit = act(async () => {
  showPhrase(await call('Pair', $('server').value, $('code').value))
  $('code').value = ''
})
$('folder-form').onsubmit = act(async () => {
  await call('AddFolder', $('path').value, $('write').checked)
  $('path').value = ''
  await folders()
})
$('terminal').onchange = act(async () => {
  try {
    await call('SetTerminal', $('terminal').checked)
  } finally {
    await terminal()
  }
})
$('check').onclick = act(async () => {
  $('checks').replaceChildren(
    ...(await call('Checks')).checks.map((check) =>
      row([check.status, check.what, check.note, check.fix].filter(Boolean).join(' · ')),
    ),
  )
})

await act(async () => {
  await service()
  await folders()
  await terminal()
})()
setInterval(refresh, 1500)
