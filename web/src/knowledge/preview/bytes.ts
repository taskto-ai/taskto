import { apiBytesResponse, forAccount } from '../../api'
import { sessionUser } from '../../session'

export const MAX_PREVIEW_BYTES = 20 * 1000 * 1000

export async function readPreviewBytes(src: string, signal: AbortSignal, limit: number): Promise<ArrayBuffer | null> {
  const account = sessionUser()
  const response = await apiBytesResponse(src, {
    signal,
    ...(account === null ? {} : { headers: forAccount(account) }),
  })
  if (Number(response.headers.get('Content-Length')) > limit) {
    void response.body?.cancel().catch(() => {})
    return null
  }
  const reader = response.body?.getReader()
  if (!reader) return new ArrayBuffer(0)
  const chunks: Uint8Array[] = []
  let length = 0
  try {
    for (;;) {
      signal.throwIfAborted()
      const { done, value } = await reader.read()
      if (done) break
      length += value.byteLength
      if (length > limit) return null
      chunks.push(value)
    }
  } finally {
    void reader.cancel().catch(() => {})
    reader.releaseLock()
  }
  const bytes = new Uint8Array(length)
  let offset = 0
  for (const chunk of chunks) {
    bytes.set(chunk, offset)
    offset += chunk.byteLength
  }
  return bytes.buffer
}
