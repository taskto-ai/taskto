import { useState } from 'react'
import { useT } from '../i18n'
import { Field } from './Field'
import { FileDrop } from './FileDrop'
import { Specimen, SpecimenGrid } from './GalleryParts'

export const title = 'FileDrop'

const sample = [new File([new Uint8Array(48_000)], 'plan.pdf'), new File([new Uint8Array(2_400)], 'notes.md')]

export default function FileDropGallery() {
  const t = useT()
  const [one, setOne] = useState<File[]>([])
  const [many, setMany] = useState<File[]>(sample)
  return (
    <SpecimenGrid>
      <Specimen caption={t('gallery.state.default')}>
        <Field label={t('gallery.fileDrop.label')}>
          <FileDrop files={one} onFiles={setOne} />
        </Field>
      </Specimen>
      <Specimen caption={t('gallery.fileDrop.chosen')}>
        <Field label={t('gallery.fileDrop.label')}>
          <FileDrop multiple files={many} onFiles={setMany} />
        </Field>
      </Specimen>
      <Specimen caption={t('gallery.state.loading')}>
        <FileDrop loading onFiles={() => {}} />
      </Specimen>
      <Specimen caption={t('gallery.state.disabled')}>
        <FileDrop disabled onFiles={() => {}} />
      </Specimen>
    </SpecimenGrid>
  )
}
