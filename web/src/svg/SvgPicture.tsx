import { type ReactNode, useMemo, useState } from 'react'
import { type DrawableSvg, drawableSvg, type SvgSource } from './drawableSvg'
import './SvgPicture.css'

export interface SvgPictureProps {
  source: SvgSource
  label: string
  maxBytes?: number
  loading?: ReactNode
  failed: ReactNode
}

export function SvgPicture({ source, maxBytes, failed, ...shown }: SvgPictureProps) {
  const picture = useMemo(() => drawableSvg(source, maxBytes), [source, maxBytes])
  return picture ? <Drawn key={picture.src} picture={picture} failed={failed} {...shown} /> : failed
}

type DrawnProps = Pick<SvgPictureProps, 'label' | 'loading' | 'failed'> & { picture: DrawableSvg }

function Drawn({ picture, label, loading = null, failed }: DrawnProps) {
  const [state, setState] = useState<'loading' | 'drawn' | 'failed'>('loading')
  if (state === 'failed') return failed
  return (
    <div className="svg-picture" aria-busy={state === 'loading'}>
      {state === 'loading' && loading}
      <img
        className="svg-picture-image"
        alt={label}
        width={Math.max(1, Math.round(picture.width))}
        height={Math.max(1, Math.round(picture.height))}
        hidden={state === 'loading'}
        onLoad={() => setState('drawn')}
        onError={() => setState('failed')}
        src={picture.src}
      />
    </div>
  )
}
