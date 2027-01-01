import { type FocusEvent, useId, useRef } from 'react'
import { useBrand } from '../BrandLogo'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { PinnedToast } from '../ui/Toast'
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
    if (!event.currentTarget.closest('.ui-pinned-toast')?.contains(from)) {
      previousFocus.current = from instanceof HTMLElement ? from : null
    }
  }
  return (
    <PinnedToast messageId={messageId} message={t('pwa.update.message', { brand })}>
      <Button
        variant="ghost"
        size="sm"
        loading={applying}
        onFocus={rememberFocus}
        aria-describedby={messageId}
        onClick={() => applyUpdate()}
      >
        {t('pwa.update.reload')}
      </Button>
      <IconButton
        icon="close"
        size="sm"
        label={t('pwa.update.later')}
        disabled={applying}
        onFocus={rememberFocus}
        onClick={(event) => {
          if (document.activeElement === event.currentTarget) {
            if (previousFocus.current?.isConnected) previousFocus.current.focus({ preventScroll: true })
            if (document.activeElement === event.currentTarget) {
              document.querySelector<HTMLElement>('.ui-app-content')?.focus({ preventScroll: true })
            }
          }
          dismissUpdate()
        }}
      />
    </PinnedToast>
  )
}
