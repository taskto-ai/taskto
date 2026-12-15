import type { HTMLAttributes, ReactNode } from 'react'
import './Page.css'

export type PageLayout = 'form' | 'collection' | 'workspace'

export interface PageProps extends HTMLAttributes<HTMLDivElement> {
  layout?: PageLayout
  children: ReactNode
}

export function Page({ layout, className, children, ...rest }: PageProps) {
  return (
    <div {...rest} className={['ui-page', className].filter(Boolean).join(' ')} data-layout={layout}>
      <div className="ui-page-inner">{children}</div>
    </div>
  )
}
