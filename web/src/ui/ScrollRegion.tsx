import { type ReactNode, useState } from 'react'
import { moreFrom, useOverflows } from './useOverflows'
import './ScrollCue.css'
import './ScrollRegion.css'

export function ScrollRegion({
  label,
  as: Box = 'div',
  dir,
  className,
  children,
}: {
  label: string
  as?: 'div' | 'pre'
  dir?: 'ltr'
  className?: string
  children: ReactNode
}) {
  const [box, setBox] = useState<HTMLElement | null>(null)
  const reach = useOverflows(box)
  return (
    <Box
      ref={setBox}
      dir={dir}
      className={['ui-scroll-region ui-scroll-cue', className].filter(Boolean).join(' ')}
      data-more={moreFrom(reach)}
      {...(reach.overflows ? { role: 'region', 'aria-label': label, tabIndex: 0 } : {})}
    >
      {children}
    </Box>
  )
}
