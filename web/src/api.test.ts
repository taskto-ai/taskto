// @vitest-environment jsdom

import { afterEach, expect, test, vi } from 'vitest'
import {
  ACCESS_LOST,
  ApiError,
  api,
  apiBytes,
  codeText,
  errorText,
  forAccount,
  NetworkError,
  SESSION_LOST,
  WORKSPACE_REFUSED,
} from './api'
import { setPreferences } from './i18n'
import { fakeFetch } from './test/fakes'

afterEach(async () => {
  vi.unstubAllGlobals()
  await setPreferences({ user: null })
})

test("an API error shows in the user's language by its code, with its params", async () => {
  const wrong = new ApiError(401, 'wrong email or password', {
    error: 'wrong email or password',
    code: 'wrong_credentials',
  })
  const name = new ApiError(400, 'a name of 1 to 100 characters is required', {
    error: 'a name of 1 to 100 characters is required',
    code: 'name_length',
    params: { max: 100 },
  })
  expect(errorText(wrong)).toBe('Wrong email or password.')
  expect(errorText(name)).toBe('A name needs 1 to 100 characters.')
  await setPreferences({ user: 'pt-BR' })
  expect(errorText(wrong)).toBe('E-mail ou senha incorretos.')
  expect(errorText(name)).toBe('Um nome precisa ter de 1 a 100 caracteres.')
})

test("an invalid desk layout says its reason in the user's language, and an unknown reason as it came", async () => {
  const refused = (reason: string) =>
    new ApiError(400, 'invalid desk layout', { error: 'invalid desk layout', code: 'desk_invalid', params: { reason } })
  expect(errorText(refused('too_many_tabs'))).toBe(
    'This desktop layout can’t be saved: it has more than 20 tabs in a group or 60 in all.',
  )
  expect(errorText(refused('invalid_path'))).toBe(
    'This desktop layout can’t be saved: a tab’s address isn’t a page of this workspace.',
  )
  expect(errorText(refused('from_a_newer_server'))).toBe('This desktop layout can’t be saved: from_a_newer_server.')
  await setPreferences({ user: 'pt-BR' })
  expect(errorText(refused('too_large'))).toBe('Não foi possível salvar este layout do desktop: é maior que 32 KiB.')
})

test('unknown codes and unexpected exceptions never expose raw messages', async () => {
  const newer = new ApiError(409, 'server words', { error: 'server words', code: 'from_a_newer_server' })
  expect(errorText(newer)).toContain('code: from_a_newer_server')
  expect(codeText('from_a_newer_server', undefined, 'server words')).toBe(errorText(newer))
  expect(errorText(new Error('private detail'))).not.toContain('private detail')
  await setPreferences({ user: 'pt-BR' })
  expect(errorText(newer)).toContain('código: from_a_newer_server')
  expect(errorText(newer)).not.toContain('server words')
})

test.each([408, 413, 429, 500, 502, 503, 504])(
  'HTTP %i gives translated guidance without raw response text',
  async (status) => {
    fakeFetch({ 'GET /api/x': { status, body: { error: 'raw server text' } } })
    const failed = await api('/api/x').catch((e: unknown) => e)
    expect(failed).toBeInstanceOf(ApiError)
    const english = errorText(failed)
    expect(english).not.toContain('raw server text')
    await setPreferences({ user: 'pt-BR' })
    expect(errorText(failed)).not.toBe(english)
    expect(errorText(failed)).not.toContain('raw server text')
  },
)

test.each([
  [408, 'took too long'],
  [413, 'too large'],
  [429, 'Too many requests'],
  [500, 'error 500'],
  [502, 'service is unavailable'],
  [503, 'service is unavailable'],
  [504, 'service is unavailable'],
])('HTTP %i gives the right explanation', (status, expected) => {
  expect(errorText(new ApiError(status, 'raw response'))).toContain(expected)
})

test('an oversized request reports the limit when the server supplies it', async () => {
  const generic = new ApiError(413, 'raw response')
  const withoutLimit = new ApiError(413, 'raw response', { code: 'request_too_large' })
  const withLimit = new ApiError(413, 'raw response', { code: 'request_too_large', params: { max: 1024 } })
  expect(errorText(generic)).toBe('That is too large to send. Try something smaller.')
  expect(errorText(withoutLimit)).toBe(errorText(generic))
  expect(errorText(withLimit)).toBe('The request is too large: at most 1,024 bytes.')

  await setPreferences({ user: 'pt-BR' })
  expect(errorText(generic)).toBe('O que você tentou enviar é grande demais. Tente algo menor.')
  expect(errorText(withoutLimit)).toBe(errorText(generic))
  expect(errorText(withLimit)).toBe('A solicitação é grande demais: o máximo é 1.024 bytes.')
})

test('a feature-specific refusal keeps its details even on a gateway status', () => {
  const e = new ApiError(503, 'raw', { code: 'dictation_local_downloading', params: { percent: 40 } })
  expect(errorText(e)).toContain('downloading (40%)')
})

test('a timeout is distinct from a dropped connection', () => {
  expect(errorText(new DOMException('private', 'TimeoutError'))).toContain('took too long')
})

test('a refused request made for an account says whose session ended; one made for none, nobody’s', async () => {
  fakeFetch({ 'POST /api/x': { status: 401, body: { error: 'log in first', code: 'not_logged_in' } } })
  const heard: Array<{ user?: number } | undefined> = []
  const listen = (e: Event) => heard.push((e as CustomEvent<{ user?: number } | undefined>).detail)
  window.addEventListener(SESSION_LOST, listen)
  await expect(api('/api/x', { method: 'POST', body: {}, headers: forAccount(5) })).rejects.toBeInstanceOf(ApiError)
  await expect(api('/api/x', { method: 'POST', body: {} })).rejects.toBeInstanceOf(ApiError)
  window.removeEventListener(SESSION_LOST, listen)
  expect(heard).toEqual([{ user: 5 }, undefined])
})

test('only a 404 that says the space or the workspace is gone, or a 403 that says it is suspended, tells the open pages that access was lost', async () => {
  const heard: Event[] = []
  const listen = (e: Event) => heard.push(e)
  window.addEventListener(ACCESS_LOST, listen)
  try {
    const refuse = async (status: number, code: string) => {
      fakeFetch({ 'GET /api/x': { status, body: { error: 'no', code } } })
      await expect(api('/api/x')).rejects.toBeInstanceOf(ApiError)
    }
    await refuse(404, 'space_not_found')
    expect(heard).toHaveLength(1)
    await refuse(404, 'workspace_not_found')
    expect(heard).toHaveLength(2)
    await refuse(404, 'app_not_found')
    await refuse(403, 'space_not_found')
    await refuse(500, 'workspace_not_found')
    await refuse(404, 'workspace_suspended')
    expect(heard).toHaveLength(2)
    await refuse(403, 'workspace_suspended')
    expect(heard).toHaveLength(3)
  } finally {
    window.removeEventListener(ACCESS_LOST, listen)
  }
})

test('only a refused change to a workspace-level route tells the shell to read the caller again', async () => {
  const heard: Array<{ workspace: number }> = []
  const listen = (e: Event) => heard.push((e as CustomEvent<{ workspace: number }>).detail)
  window.addEventListener(WORKSPACE_REFUSED, listen)
  try {
    const refuse = async (method: string, path: string, status = 403) => {
      fakeFetch({ [`${method} ${path}`]: { status, body: { error: 'no', code: 'admin_only' } } })
      await expect(api(path, { method, body: {} })).rejects.toBeInstanceOf(ApiError)
    }
    await refuse('PUT', '/api/workspaces/7/search/settings')
    await refuse('POST', '/api/workspaces/7/skills')
    await refuse('PATCH', '/api/workspaces/8')
    await refuse('DELETE', '/api/workspaces/7/providers/3?force=1')
    expect(heard).toEqual([{ workspace: 7 }, { workspace: 7 }, { workspace: 8 }, { workspace: 7 }])
    heard.length = 0
    await refuse('GET', '/api/workspaces/7/audit')
    await refuse('PUT', '/api/workspaces/7/spaces/2/files/a.md')
    await refuse('POST', '/api/me/providers')
    await refuse('POST', '/api/workspaces', 403)
    await refuse('PUT', '/api/workspaces/7/search/settings', 400)
    await refuse('PUT', '/api/workspaces/7/search/settings', 404)
    expect(heard).toEqual([])
  } finally {
    window.removeEventListener(WORKSPACE_REFUSED, listen)
  }
})

test('a download of bytes returns them, and a refusal is an ApiError that ends the session like any other', async () => {
  fakeFetch({
    'GET /api/file': { body: { a: 1 } },
    'GET /api/gone': { status: 401, body: { error: 'log in first', code: 'not_logged_in' } },
  })
  expect(new TextDecoder().decode(await apiBytes('/api/file'))).toBe('{"a":1}')
  let ended = 0
  const listen = () => {
    ended++
  }
  window.addEventListener(SESSION_LOST, listen)
  await expect(apiBytes('/api/gone')).rejects.toMatchObject({ status: 401, code: 'not_logged_in' })
  window.removeEventListener(SESSION_LOST, listen)
  expect(ended).toBe(1)
})

test('a download that meets another account is reported like any other request', async () => {
  fakeFetch({ 'GET /api/file': { status: 409, body: { error: 'another account', code: 'session_account_changed' } } })
  let heard = 0
  const listen = () => {
    heard++
  }
  window.addEventListener('taskto:account-changed', listen)
  await expect(apiBytes('/api/file')).rejects.toMatchObject({ status: 409, code: 'session_account_changed' })
  window.removeEventListener('taskto:account-changed', listen)
  expect(heard).toBe(1)
})

test('a download whose answer is not JSON still fails with its status', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response('<html>', { status: 502, statusText: 'Bad Gateway' })),
  )
  await expect(apiBytes('/api/file')).rejects.toMatchObject({ status: 502, message: '502 Bad Gateway' })
})

test('a download that is aborted while its refusal is read ends with the abort, not an ApiError', async () => {
  const controller = new AbortController()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      const res = new Response('{}', { status: 500 })
      res.json = async () => {
        controller.abort()
        throw new DOMException('aborted', 'AbortError')
      }
      return res
    }),
  )
  await expect(apiBytes('/api/file', { signal: controller.signal })).rejects.toMatchObject({ name: 'AbortError' })
})

test('the browser’s time zone goes with the reads and actions that draw an app’s data, and with nothing else', async () => {
  vi.stubEnv('TZ', 'America/New_York')
  try {
    const base = '/api/workspaces/1/spaces/2/apps/3'
    const fake = fakeFetch({
      [`GET ${base}/surface`]: { body: [] },
      [`GET ${base}/surface?widget=reports`]: { body: [] },
      [`POST ${base}/actions`]: { body: [] },
      [`POST ${base}/actions/preview`]: { body: [] },
      [`POST ${base}/preview`]: { body: [] },
      [`GET ${base}/offline`]: { body: [] },
      [`GET ${base}/records`]: { body: [] },
      'GET /api/me': { body: [] },
      'GET /api/workspaces/1/spaces/2/docs/apps/3/surface/notes.md': { body: [] },
      'GET /api/workspaces/1/spaces/2/docs/apps/3/offline': { body: [] },
    })
    await api(`${base}/surface`)
    await api(`${base}/surface?widget=reports`)
    await api(`${base}/actions`, { method: 'POST', body: {} })
    await api(`${base}/actions/preview`, { method: 'POST', body: {} })
    await api(`${base}/preview`, { method: 'POST', body: {} })
    await api(`${base}/offline`)
    await api(`${base}/records`)
    await api('/api/me')
    await api('/api/workspaces/1/spaces/2/docs/apps/3/surface/notes.md')
    await api('/api/workspaces/1/spaces/2/docs/apps/3/offline')
    const sent = fake.map((c) => [c.path, c.headers['x-time-zone']])
    expect(sent).toEqual([
      [`${base}/surface`, 'America/New_York'],
      [`${base}/surface?widget=reports`, 'America/New_York'],
      [`${base}/actions`, 'America/New_York'],
      [`${base}/actions/preview`, 'America/New_York'],
      [`${base}/preview`, 'America/New_York'],
      [`${base}/offline`, 'America/New_York'],
      [`${base}/records`, undefined],
      ['/api/me', undefined],
      ['/api/workspaces/1/spaces/2/docs/apps/3/surface/notes.md', undefined],
      ['/api/workspaces/1/spaces/2/docs/apps/3/offline', undefined],
    ])
  } finally {
    vi.unstubAllEnvs()
  }
})

const NETWORK_EN =
  'Can’t reach the server. Check your connection. If you were saving something, check whether it went through before trying again.'

test.each(['Load failed', 'Failed to fetch', 'NetworkError when attempting to fetch resource.'])(
  'a dropped connection (%s) shows a translated message, never the browser’s words',
  async (raw) => {
    vi.stubGlobal('fetch', () => Promise.reject(new TypeError(raw)))
    const failed = await api('/api/x', { method: 'POST', body: {} }).catch((e: unknown) => e)
    expect(failed).toBeInstanceOf(NetworkError)
    expect(failed).toBeInstanceOf(TypeError)
    expect(errorText(failed)).toBe(NETWORK_EN)
    expect(errorText(failed)).not.toContain(raw)
    await setPreferences({ user: 'pt-BR' })
    expect(errorText(failed)).toBe(
      'Não foi possível falar com o servidor. Confira sua conexão. Se você estava salvando algo, confira se deu certo antes de tentar de novo.',
    )
  },
)

test('a dropped connection on a download shows the same translated message', async () => {
  vi.stubGlobal('fetch', () => Promise.reject(new TypeError('Failed to fetch')))
  const failed = await apiBytes('/api/x').catch((e: unknown) => e)
  expect(errorText(failed)).toBe(NETWORK_EN)
})

test('an aborted request stays an abort, not a network failure', async () => {
  const abort = new DOMException('aborted', 'AbortError')
  vi.stubGlobal('fetch', () => Promise.reject(abort))
  await expect(api('/api/x')).rejects.toBe(abort)
})

test('a cancelled request whose reason is a TypeError keeps its own rejection', async () => {
  const reason = new TypeError('cancelled by the caller')
  const controller = new AbortController()
  controller.abort(reason)
  vi.stubGlobal('fetch', () => Promise.reject(reason))
  const failed = await api('/api/x', { signal: controller.signal }).catch((e: unknown) => e)
  expect(failed).toBe(reason)
  expect(failed).not.toBeInstanceOf(NetworkError)
})
