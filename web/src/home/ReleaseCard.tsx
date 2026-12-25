import { useContext, useEffect, useState } from 'react'
import { api, errorText, forAccount, ws } from '../api'
import type { ReleaseNotes } from '../api.gen'
import { useLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { markdownText } from '../markdownText'
import { routePath } from '../router'
import { sameLogin } from '../session'
import { UpdateAvailable } from '../shell/updateAvailable'
import { Button, ButtonLink } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { pickHighlights } from './highlights'

export function ReleaseCard({
  workspace,
  user,
  onDismiss,
}: {
  workspace: number
  user: number
  onDismiss: () => void
}) {
  const t = useT()
  const locale = useLocale()
  const { available } = useContext(UpdateAvailable)
  const path = `${ws(workspace)}/releases`
  const { data, reload } = useLoad(() => api<ReleaseNotes>(path, { headers: forAccount(user) }), [path, user])
  const note = data?.notes?.[0]
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  useEffect(() => {
    window.addEventListener('taskto:release-dismissed', reload)
    window.addEventListener('focus', reload)
    return () => {
      window.removeEventListener('taskto:release-dismissed', reload)
      window.removeEventListener('focus', reload)
    }
  }, [reload])
  async function dismiss() {
    if (!note) return
    const same = sameLogin()
    setBusy(true)
    setError(undefined)
    try {
      await api(`${path}/${encodeURIComponent(note.version)}/dismiss`, {
        method: 'POST',
        headers: forAccount(user),
        body: {},
      })
      if (same()) {
        window.dispatchEvent(new Event('taskto:release-dismissed'))
        onDismiss()
      }
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  const highlights = note ? pickHighlights(note, locale) : ''
  const summary = markdownText(highlights)
  const preview = Array.from(summary)
  const title = note && t('home.release.title', { version: note.version })
  return (
    <>
      {available && (
        <Notice
          tone="warning"
          action={
            <ButtonLink href={routePath({ workspace, section: 'server', item: 'status' })}>
              {t('settings.tabs.status')}
            </ButtonLink>
          }
        >
          {t('home.release.available')}
        </Notice>
      )}
      {note && (
        <>
          <Notice
            title={title}
            live={false}
            action={
              <div className="ui-checklist-actions">
                <Button variant="ghost" onClick={() => setOpen(true)}>
                  {t('home.release.read')}
                </Button>
                <Button loading={busy} onClick={() => void dismiss()}>
                  {t('home.startDismiss')}
                </Button>
              </div>
            }
          >
            {summary && <p dir="auto">{preview.length > 240 ? `${preview.slice(0, 240).join('')}…` : summary}</p>}
            {error && <Notice tone="danger">{error}</Notice>}
          </Notice>
          <Dialog title={title} open={open} onClose={() => setOpen(false)}>
            <div className="ui-release-text" dir="auto">
              {highlights}
            </div>
          </Dialog>
        </>
      )}
    </>
  )
}
