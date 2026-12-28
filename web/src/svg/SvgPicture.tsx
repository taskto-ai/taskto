import { type ReactNode, useMemo, useState } from 'react'
import { drawableSvg, type SvgSource } from './drawableSvg'
import './SvgPicture.css'

export interface SvgPictureProps {
  source: SvgSource
  label: string
  loading?: ReactNode
  failed: ReactNode
}

export function SvgPicture({ source, label, loading = null, failed }: SvgPictureProps) {
  const picture = useMemo(() => drawableSvg(source), [source])
  const [settled, setSettled] = useState<{ src: string; drawn: boolean } | null>(null)
  if (!picture) return failed
  const current = settled?.src === picture.src ? settled : null
  if (current && !current.drawn) return failed
  return (
    <div className="svg-picture" aria-busy={!current}>
      {!current && loading}
      <img
        key={picture.src}
        className="svg-picture-image"
        alt={label}
        width={Math.max(1, Math.round(picture.width))}
        height={Math.max(1, Math.round(picture.height))}
        hidden={!current}
        onLoad={() => setSettled({ src: picture.src, drawn: true })}
        onError={() => setSettled({ src: picture.src, drawn: false })}
        src={picture.src}
      />
    </div>
  )
}
