import { type FormEvent, type ReactNode, useEffect, useRef, useState } from 'react'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import type { Bridge } from './bridge'
import { usePanelT } from './i18n'
import { ActionError, useAct } from './parts'

export function fullAddress(typed: string) {
  const address = typed.trim()
  return address === '' || address.includes('://') ? address : `https://${address}`
}

export function FirstPage({
  bridge,
  onEntering,
  refresh,
  children,
}: {
  bridge: Bridge
  onEntering: (entering: boolean) => void
  refresh: () => Promise<void>
  children: ReactNode
}) {
  const t = usePanelT()
  const act = useAct()
  const [typed, setTyped] = useState('')
  const field = useRef<HTMLInputElement>(null)
  useEffect(() => field.current?.focus(), [])
  const enter = async (e: FormEvent) => {
    e.preventDefault()
    onEntering(true)
    if (!(await act.run(() => bridge.openServer(fullAddress(typed))))) return
    await refresh()
    onEntering(false)
  }
  return (
    <Page layout="form">
      <PageHeader title={t('panel.first.title')} />
      <form className="desktop-panel-form" onSubmit={enter} noValidate>
        <Field label={t('panel.connection.server')} hint={t('panel.connection.serverHint')} required>
          <Input
            ref={field}
            type="url"
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            autoComplete="off"
            spellCheck={false}
          />
        </Field>
        <ActionError error={act.error} />
        <Button type="submit" variant="primary" loading={act.busy} disabled={typed.trim() === ''}>
          {t('panel.open')}
        </Button>
      </form>
      {children}
    </Page>
  )
}
