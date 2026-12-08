import { useState } from 'react'
import { api, errorText } from '../api'
import type { DocumentPinList } from '../api.gen'
import { useLoad } from '../load'

export function usePin(base: string, path: string, identity: string | undefined, enabled: boolean) {
  const pins = useLoad(
    () => (enabled ? api<DocumentPinList>(`${base}/document-pins`) : Promise.resolve({ docs: [] })),
    [base, enabled],
  )
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const pinned = pins.data?.docs.some((doc) => doc.path === path) ?? false
  async function toggle() {
    if (!identity) return
    setBusy(true)
    setError(null)
    try {
      const query = new URLSearchParams({ path, identity })
      await api(`${base}/document-pins?${query}`, { method: pinned ? 'DELETE' : 'PUT' })
      pins.reload()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return {
    pinned,
    toggle,
    disabled: !identity || !pins.data || busy || pins.loading,
    error: error || pins.error,
    retry: () => {
      setError(null)
      pins.reload()
    },
  }
}
