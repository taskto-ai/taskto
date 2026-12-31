import { type FocusEvent, useId, useRef } from 'react'
import { useBrand } from '../BrandLogo'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { PaperPlane } from '../ui/PaperPlane'
import { applyUpdate, dismissUpdate, useUpdatePrompt } from './update'
import './UpdateBanner.css'

export function UpdateBanner() {
  const t = useT()
  const { name: brand } = useBrand()
  const messageId = useId()
  const previousFocus = useRef<HTMLElement | null>(null)
  const prompt = useUpdatePrompt()
  if (!prompt) return null
  const applying = prompt === 'applying'
  const rememberFocus = (event: FocusEvent<HTMLButtonElement>) => {
    const from = event.relatedTarget
    if (!event.currentTarget.closest('.ui-update')?.contains(from)) {
      previousFocus.current = from instanceof HTMLElement ? from : null
    }
  }
  return (
    <div className="ui-update">
      <Notice
        live={false}
        icon={<PaperPlane landing compact />}
        action={
          <div className="ui-update-actions">
            <Button
              variant="ghost"
              disabled={applying}
              onFocus={rememberFocus}
              onClick={(event) => {
                const fallback = event.currentTarget
                  .closest('.ui-app-frame')
                  ?.querySelector<HTMLElement>('.ui-app-content')
                if (document.activeElement === event.currentTarget) {
                  if (previousFocus.current?.isConnected) previousFocus.current.focus({ preventScroll: true })
                  if (document.activeElement === event.currentTarget) fallback?.focus({ preventScroll: true })
                }
                dismissUpdate()
              }}
            >
              {t('pwa.update.later')}
            </Button>
            <Button
              variant="primary"
              loading={applying}
              onFocus={rememberFocus}
              aria-describedby={messageId}
              onClick={() => applyUpdate()}
            >
              {t('pwa.update.reload')}
            </Button>
          </div>
        }
      >
        <p id={messageId} role="status">
          {t('pwa.update.message', { brand })}
        </p>
      </Notice>
    </div>
  )
}
