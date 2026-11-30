import { useEffect, useState } from 'react'
import { api, errorText, ws } from '../api'
import type { SearchPalette } from '../api.gen'

export function usePaletteSearch(
  workspace: number,
  query: string,
): {
  results: SearchPalette | null
  searching: boolean
  error: string | null
} {
  const text = query.trim()
  const [settled, setSettled] = useState<{
    workspace: number
    text: string
    results: SearchPalette | null
    error: string | null
  } | null>(null)

  useEffect(() => {
    setSettled(null)
    if (text.length < 2) return
    const ctrl = new AbortController()
    const timer = setTimeout(() => {
      const q = encodeURIComponent(text)
      api<SearchPalette>(`${ws(workspace)}/search/palette?q=${q}`, { signal: ctrl.signal }).then(
        (results) => {
          if (!ctrl.signal.aborted) setSettled({ workspace, text, results, error: null })
        },
        (error: unknown) => {
          if (!ctrl.signal.aborted) setSettled({ workspace, text, results: null, error: errorText(error) })
        },
      )
    }, 150)
    return () => {
      clearTimeout(timer)
      ctrl.abort()
    }
  }, [workspace, text])

  const current = settled?.workspace === workspace && settled.text === text ? settled : null
  return {
    results: current?.results ?? null,
    searching: text.length >= 2 && current === null,
    error: current?.error ?? null,
  }
}
