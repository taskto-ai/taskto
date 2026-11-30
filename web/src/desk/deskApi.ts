import { api } from '../api'
import { SessionEnded, sameLogin } from '../session'

export async function deskApi<T>(path: string, init?: Parameters<typeof api>[1]): Promise<T> {
  const mine = sameLogin()
  const reply = await api<T>(path, init).catch((e: unknown) => {
    throw mine() ? e : new SessionEnded()
  })
  if (!mine()) throw new SessionEnded()
  return reply
}

export function deskLoad<T>(path: string, init: Parameters<typeof api>[1], again: () => boolean): Promise<T> {
  return deskApi<T>(path, init).catch((e: unknown) =>
    e instanceof SessionEnded && again() ? deskLoad<T>(path, init, again) : Promise.reject(e),
  )
}

export function failure(e: unknown, live: boolean, text: (e: unknown) => string): string | null {
  return live && !(e instanceof SessionEnded) ? text(e) : null
}
