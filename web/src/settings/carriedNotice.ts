export type CarriedNotice = { path: string; text: string }

let carried: CarriedNotice | null = null

export function carryNotice(notice: CarriedNotice) {
  carried = notice
}

export function adoptNotice(path: string): CarriedNotice | null {
  return carried?.path === path ? carried : null
}

export function releaseNotice() {
  carried = null
}
