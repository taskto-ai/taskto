import type { ApitypesReleaseNote } from '../api.gen'
import { Markdown } from '../markdown'
import '../knowledge/prose.css'
import { pickHighlights } from './highlights'

export function ReleaseText({ note, locale }: { note: ApitypesReleaseNote; locale: string }) {
  return (
    <div className="ui-release-text" dir="auto">
      <Markdown text={pickHighlights(note, locale)} look="document" headingShift={2} headingFloor={3} />
    </div>
  )
}
