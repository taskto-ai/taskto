import type { Call } from './fakes'

export const isNonPresencePost = (call: Call) =>
  call.method === 'POST' && !/^\/api\/workspaces\/\d+\/conversations\/\d+\/foreground$/.test(call.path)

export const isNonPresenceWrite = (call: Call) =>
  call.method === 'POST' ? isNonPresencePost(call) : call.method !== 'GET'
