import { createContext, type HTMLAttributes, type ReactNode, useContext } from 'react'
import './Panel.css'

const Nested = createContext(false)

export interface PanelProps extends HTMLAttributes<HTMLElement> {
  as?: 'div' | 'section'
  plain?: boolean
  padded?: boolean
  children: ReactNode
}

export function Panel({ as: Tag = 'div', plain = false, padded = false, className, children, ...rest }: PanelProps) {
  const nested = useContext(Nested)
  const framed = !plain
  if (nested && framed && import.meta.env.DEV)
    console.error('A Panel is inside another Panel: it draws no edge of its own.')
  return (
    <Tag
      {...rest}
      className={['ui-panel', className].filter(Boolean).join(' ')}
      data-plain={plain || undefined}
      data-padded={padded || undefined}
      data-nested={(nested && framed) || undefined}
    >
      <Nested.Provider value={nested || framed}>{children}</Nested.Provider>
    </Tag>
  )
}
