import { createContext, useContext } from 'react'

export type Clock = {
  now: () => number
  after: (ms: number, run: () => void) => () => void
}

export const systemClock: Clock = {
  now: () => Date.now(),
  after: (ms, run) => {
    const id = setTimeout(run, ms)
    return () => clearTimeout(id)
  },
}

export const ClockContext = createContext<Clock>(systemClock)

export const useClock = () => useContext(ClockContext)
