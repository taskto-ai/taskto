import { useState } from 'react'
import { api, errorText } from '../api'
import type { DocumentPinList } from '../api.gen'
import { useLoad } from '../load'

export function usePin(base: string, path: string, enabled: boolean) {
  const pins = useLoad(
    () => (enabled ? api<DocumentPinList>(`${base}/document-pins`) : Promise.resolve({ docs: [] })),
    [base, enabled],
  )
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const pinned = pins.data?.docs.some((doc) => doc.path === path) ?? false
  async function toggle() {
    setBusy(true)
    setError(null)
    try {
      await api(`${base}/document-pins?path=${encodeURIComponent(path)}`, { method: pinned ? 'DELETE' : 'PUT' })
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
    disabled: !pins.data || busy || pins.loading,
    error: error || pins.error,
    retry: pins.reload,
  }
}
