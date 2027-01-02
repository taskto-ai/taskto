export type LastBoard = { space: number; board?: number }

const keyOf = (user: number, workspace: number) => `taskto:last-board:${user}:${workspace}`

const isId = (v: unknown): v is number => typeof v === 'number' && Number.isSafeInteger(v) && v > 0

export function lastBoard(user: number | undefined, workspace: number): LastBoard | undefined {
  if (user === undefined) return undefined
  try {
    const kept = JSON.parse(localStorage.getItem(keyOf(user, workspace)) ?? 'null') as Partial<LastBoard> | null
    if (!isId(kept?.space)) return undefined
    return { space: kept.space, board: isId(kept.board) ? kept.board : undefined }
  } catch {
    return undefined
  }
}

export function rememberBoard(user: number | undefined, workspace: number, last: LastBoard): void {
  if (user === undefined) return
  try {
    localStorage.setItem(keyOf(user, workspace), JSON.stringify(last))
  } catch {}
}
