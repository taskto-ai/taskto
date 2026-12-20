export const SHOWN_MONTHS = 6
export const OLDEST_CHOICE = 12

export function currentMonth(now: Date = new Date()): string {
  return now.toISOString().slice(0, 7)
}

export function shiftMonth(month: string, by: number): string {
  const [year, number] = month.split('-').map(Number)
  const index = year * 12 + (number - 1) + by
  const y = Math.floor(index / 12)
  return `${String(y).padStart(4, '0')}-${String((index % 12) + 1).padStart(2, '0')}`
}

export function choosableMonths(now: Date = new Date()): string[] {
  const latest = currentMonth(now)
  return Array.from({ length: OLDEST_CHOICE + 1 }, (_, i) => shiftMonth(latest, -i))
}

export function windowEndingAt(to: string, now: Date = new Date()): { from: string; to: string } {
  const oldest = shiftMonth(currentMonth(now), -OLDEST_CHOICE)
  const from = shiftMonth(to, -(SHOWN_MONTHS - 1))
  return { from: from < oldest ? oldest : from, to }
}

export function isZero(amount: string): boolean {
  return /^-?0*(\.0*)?$/.test(amount)
}

export function magnitude(amount: string): string {
  return amount.startsWith('-') ? amount.slice(1) : amount
}
