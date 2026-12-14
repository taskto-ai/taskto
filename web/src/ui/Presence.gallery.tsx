import { useT } from '../i18n'
import { CursorLayer } from '../whiteboard/CursorLayer'
import { PresenceBar } from '../whiteboard/PresenceBar'
import type { Member } from '../whiteboard/presence'
import { Specimen } from './GalleryParts'

export const title = 'Presence'

const HUES = ['blue', 'amber', 'green', 'pink', 'teal', 'violet'] as const

export default function PresenceGallery() {
  const t = useT()
  const people = [
    t('gallery.sample.personA'),
    t('gallery.sample.personB'),
    t('gallery.sample.personC'),
    t('gallery.sample.personD'),
  ]
  const members: Member[] = Array.from({ length: 7 }, (_, i) => ({
    user: i + 1,
    name: people[i % people.length],
    color: HUES[i % HUES.length],
  }))
  return (
    <>
      <Specimen caption={t('gallery.state.presence')}>
        <PresenceBar members={members.slice(0, 3)} />
        <PresenceBar members={members} />
      </Specimen>
      <Specimen caption={t('gallery.state.cursors')}>
        <div className="wb-demo-stage">
          <CursorLayer
            members={members}
            now={0}
            cursors={[
              { user: 1, x: 24, y: 16, at: 0 },
              { user: 2, x: 120, y: 56, at: -5000 },
            ]}
          />
        </div>
      </Specimen>
    </>
  )
}
