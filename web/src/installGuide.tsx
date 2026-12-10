import type { ReactNode } from 'react'
import { api } from './api'
import type { Health } from './api.gen'
import { useLoad } from './load'

export function useRunningVersion() {
  return useLoad(() => api<Health>('/healthz'), []).data?.version
}

export function installGuide(version: string | undefined, section: string) {
  const ref =
    version && (/^v[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$/.test(version) || /^[0-9a-f]{40}$/.test(version))
      ? version
      : 'main'
  return (text: ReactNode) => (
    <a
      key={section}
      href={`https://github.com/taskto-ai/taskto/blob/${ref}/docs/install.md#${section}`}
      target="_blank"
      rel="noreferrer noopener"
    >
      {text}
    </a>
  )
}
