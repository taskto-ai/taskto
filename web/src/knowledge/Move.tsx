import { type FormEvent, useId, useState } from 'react'
import { api, type Doc } from '../api'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { DocumentImpact, useDocumentImpact } from './DocumentImpact'
import { type Change, encodePath } from './docs'
import { Problem } from './Problem'

export function Move({
  base,
  doc,
  destinationRoot,
  onMoved,
  onReload,
  onCancel,
  documentImpact = false,
}: {
  base: string
  documentImpact?: boolean
  doc: Doc
  destinationRoot?: string
  onMoved: (to: string) => void
  onReload: () => void
  onCancel: () => void
}) {
  const prefix = destinationRoot ? `${destinationRoot}/` : ''
  const [to, setTo] = useState(prefix && doc.path.startsWith(prefix) ? doc.path.slice(prefix.length) : doc.path)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const name = to.trim().replace(/^\/+/, '')
  const target = prefix + name
  const t = useT()
  const form = useId()
  const impact = useDocumentImpact(documentImpact ? base : undefined, doc.path)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (impact.checking) return
    setBusy(true)
    setError(null)
    try {
      await api<Change>(`${base}/docs/${encodePath(doc.path)}`, {
        method: 'PATCH',
        body: { to: target, base_version: doc.version },
      })
      onMoved(target)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open
      title={t('knowledge.move.label')}
      onClose={onCancel}
      actions={
        <>
          <Button onClick={onCancel}>{t('common.cancel')}</Button>
          <Button
            type="submit"
            form={form}
            variant="primary"
            loading={busy}
            disabled={busy || !name || target === doc.path || impact.checking}
          >
            {t('knowledge.move.submit')}
          </Button>
        </>
      }
    >
      <form id={form} className="kb-form" aria-label={t('knowledge.move.label')} onSubmit={submit}>
        <Field label={t('knowledge.move.to')} hint={t('knowledge.move.hint')}>
          <Input data-autofocus value={to} onChange={(e) => setTo(e.target.value)} />
        </Field>
        {documentImpact && <DocumentImpact path={doc.path} impact={impact} />}
        {error !== null && (
          <Problem
            error={error}
            onReload={() => {
              setError(null)
              onReload()
            }}
          />
        )}
      </form>
    </Dialog>
  )
}
