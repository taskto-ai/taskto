import { api } from '../api'
import { SessionEnded, sameLogin } from '../session'

export async function deskApi<T>(path: string, init?: Parameters<typeof api>[1]): Promise<T> {
  const mine = sameLogin()
  let reply: T
  try {
    reply = await api<T>(path, init)
  } catch (e) {
    throw mine() ? e : new SessionEnded()
  }
  if (!mine()) throw new SessionEnded()
  return reply
}

export function failure(e: unknown, live: boolean, text: (e: unknown) => string): string | null {
  return live && !(e instanceof SessionEnded) ? text(e) : null
}
