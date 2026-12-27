import type { Bridge, Overview } from '../desktopPanel/bridge'

export const overview = (change: Partial<Overview> = {}): Overview => ({
  server: 'https://taskto.example.com',
  paired: true,
  client: 'running',
  tunnel: 'connected',
  problem: '',
  log: ['connected'],
  pending: '',
  offer: 0,
  activity: { paused: false, running: [] },
  refuses: '',
  update: { version: 'v1.2.0', available: '', state: 'current', reason: '', auto: true, unread: false, command: '' },
  ...change,
})

export function fakeBridge(change: Partial<Bridge> = {}): Bridge {
  const done = async () => {}
  return {
    overview: async () => overview(),
    setServer: done,
    pairingOff: async () => false,
    openTaskto: done,
    openServer: done,
    start: done,
    stop: done,
    setPaused: done,
    pair: async () => 'amber river stone',
    acceptPairing: async () => 'amber river stone',
    dismissPairing: done,
    folders: async () => [],
    chooseFolder: async () => '',
    addFolder: done,
    removeFolder: done,
    terminal: async () => false,
    setTerminal: done,
    checks: async () => ({ ok: true, checks: [] }),
    settings: async () => [],
    setSetting: done,
    signIns: async () => [],
    service: async () => ({ state: 'none', active: false }),
    moveFromService: done,
    hasTray: async () => true,
    checkForUpdates: done,
    restartToUpdate: done,
    setAutoUpdates: done,
    openRelease: done,
    quit: done,
    ...change,
  }
}
