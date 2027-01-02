import { Children, type ReactNode } from 'react'
import { useT } from '../i18n'
import './Details.css'
import { VisuallyHidden } from './VisuallyHidden'

export interface DetailsProps {
  items?: ReactNode[]
  className?: string
  children?: ReactNode
}

export function Details({ items, className, children }: DetailsProps) {
  const t = useT()
  const shown = Children.toArray(items ?? children).filter((item) => item !== '')
  if (shown.length === 0) return null
  const last = shown.length - 1
  return (
    <span className={className ? `ui-details ${className}` : 'ui-details'}>
      {Children.map(shown, (item, i) => (
        <span className="ui-details-item">
          {item}
          {i < last && (
            <span className="ui-details-separator">
              <VisuallyHidden>{t('common.detailsSeparator')}</VisuallyHidden>
            </span>
          )}
        </span>
      ))}
    </span>
  )
}
