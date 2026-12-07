import type { ActionPayload } from '../apps/transport'
import { runtimeState } from './runtime'
import type { Scope } from './store'
import { offlineTransport } from './transport'

const BASE = /^\/api\/workspaces\/(\d+)\/spaces\/(\d+)\/apps\/(\d+)$/

export function scopeOfBase(base: string): Scope | undefined {
  const m = BASE.exec(base)
  return m ? { workspace: Number(m[1]), space: Number(m[2]), app: Number(m[3]) } : undefined
}

export async function saveDropped(
  base: string,
  release: number | undefined,
  action: ActionPayload,
  operation: string,
): Promise<unknown[] | undefined> {
  const scope = scopeOfBase(base)
  const runtime = runtimeState().runtime
  if (!scope || !runtime || release === undefined) return undefined
  try {
    const download = await runtime.store.getDownload(scope)
    if (!download || download.release !== release) return undefined
    const kind = download.definition.actions[action.name]?.kind
    if (kind !== 'insert' && kind !== 'update' && kind !== 'delete') return undefined
    const transport = offlineTransport(runtime, download, { dropped: operation })
    try {
      return await transport.act(action)
    } finally {
      transport.photos.release()
    }
  } catch {
    return undefined
  }
}
