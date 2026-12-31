export type ControlEvents = { onTaken: () => void; onIdle: () => void }

export type LiveControl = {
  take: () => void
  release: () => void
  input: () => void
}

type Message = { type?: unknown; id?: unknown }

const INPUT_EVERY = 5000

function read(data: string): Message {
  try {
    const value: unknown = JSON.parse(data)
    return typeof value === 'object' && value !== null ? value : {}
  } catch {
    return {}
  }
}

export function liveControl(socket: WebSocket, { onTaken, onIdle }: ControlEvents): LiveControl {
  let turn = 0
  let asked = false
  let told = 0
  const send = (message: { type: string; id?: number }) => {
    if (socket.readyState === 1) socket.send(JSON.stringify(message))
  }
  socket.addEventListener('message', (event: MessageEvent) => {
    if (typeof event.data !== 'string') return
    event.stopImmediatePropagation()
    const message = read(event.data)
    if (message.type === 'ping') send({ type: 'pong' })
    if (!asked || message.id !== turn) return
    if (message.type === 'taken') onTaken()
    if (message.type === 'idle') onIdle()
  })
  return {
    take: () => {
      turn += 1
      asked = true
      told = Date.now()
      send({ type: 'take', id: turn })
    },
    release: () => {
      if (!asked) return
      asked = false
      send({ type: 'release' })
    },
    input: () => {
      if (!asked || Date.now() - told < INPUT_EVERY) return
      told = Date.now()
      send({ type: 'input' })
    },
  }
}
