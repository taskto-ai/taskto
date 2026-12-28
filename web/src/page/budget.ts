const UNITS = 6000
const STEPS_A_UNIT = 5000
const MOST_TIME = 300

export const COST = {
  element: 2,
  effect: 1,
  layer: 6,
  moving: 10,
  dash: 20,
  shortDash: 200,
  line: 0.0015,
  letter: 0.002,
  point: 0.25,
  spanned: 0.25,
  tablePlace: 0.003,
}

export class NoPage extends Error {}

export interface Budget {
  left: () => number
  spend: (units: number) => void
  steps: (count: number) => void
}

export function pageBudget(clock: () => number): Budget {
  const end = clock() + MOST_TIME
  let left = UNITS
  const spend = (units: number) => {
    left -= units
    if (left < 0 || clock() > end) throw new NoPage()
  }
  return { left: () => left, spend, steps: (count) => spend(count / STEPS_A_UNIT) }
}

export function freeBudget(tick: () => void = () => {}): Budget {
  return { left: () => Number.POSITIVE_INFINITY, spend: tick, steps: tick }
}
