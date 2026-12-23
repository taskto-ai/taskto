import type { ComputerNode } from './api'

const PROGRAMS: Record<string, Record<string, string>> = {
  linux: {
    user: '~/.local/share/taskto/node/bin/taskto',
    protected: '/usr/local/libexec/taskto/taskto',
  },
  darwin: {
    user: '~/"Library/Application Support/taskto/node/bin/taskto"',
    protected: '"/Library/Application Support/taskto/node/libexec/taskto"',
  },
  windows: {
    user: '& "$env:LOCALAPPDATA\\taskto\\node\\bin\\taskto.exe"',
  },
}

export type Installed = Pick<ComputerNode, 'os' | 'install'>

export function nodeCommand({ os, install }: Installed, args: string): string | null {
  const program = Object.hasOwn(PROGRAMS, os) && Object.hasOwn(PROGRAMS[os], install) ? PROGRAMS[os][install] : null
  return program && `${program} node ${args}`
}
