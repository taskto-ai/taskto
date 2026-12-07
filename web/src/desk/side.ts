export const MIN_SIDE_WIDTH = 200
export const MAX_SIDE_WIDTH = 600
export const DEFAULT_SIDE_WIDTH = 304

export type SideList = { collapsed: boolean; width: number }

export const clampSideWidth = (width: number): number =>
  Math.min(MAX_SIDE_WIDTH, Math.max(MIN_SIDE_WIDTH, Math.round(Number.isFinite(width) ? width : DEFAULT_SIDE_WIDTH)))

export function isSideList(value: unknown): value is SideList {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false
  const { collapsed, width, ...rest } = value as Record<string, unknown>
  return (
    Object.keys(rest).length === 0 &&
    typeof collapsed === 'boolean' &&
    typeof width === 'number' &&
    Number.isInteger(width) &&
    width >= MIN_SIDE_WIDTH &&
    width <= MAX_SIDE_WIDTH
  )
}

export const sameSideList = (a: SideList | undefined, b: SideList): boolean =>
  a !== undefined && a.collapsed === b.collapsed && a.width === b.width
