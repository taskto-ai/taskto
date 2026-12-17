import { useState } from 'react'
import { ApiError, api, type Doc, errorText } from '../api'
import { useT } from '../i18n'
import { type Change, docText, editableText, encodeTextBase64, isConflict } from './docs'

export function useDraft(
  url: string,
  doc: Doc,
  onSaved: () => void,
  options: { binary?: boolean; initialText?: string } = {},
) {
  const binary = options.binary === true
  const start = options.initialText ?? docText(doc) ?? ''
  const [text, setText] = useState(start)
  const [base, setBase] = useState<string | null>(doc.version)
  const [loaded, setLoaded] = useState(start)
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [conflict, setConflict] = useState<{ current: Doc | null } | null>(null)
  const t = useT()

  const save = async (version: string | null) => {
    setBusy(true)
    setError(null)
    try {
      await api<Change>(url, {
        method: 'PUT',
        body: {
          ...(binary ? { content_base64: encodeTextBase64(text) } : { content: text }),
          ...(version ? { base_version: version } : {}),
          ...(message.trim() ? { message: message.trim() } : {}),
        },
      })
      onSaved()
    } catch (err) {
      if (!isConflict(err)) {
        setError(errorText(err))
        return
      }
      try {
        const current = await api<Doc>(url)
        const currentText = binary ? editableText(current) : current.content
        if (binary && currentText === undefined) {
          setError(t('knowledge.editor.notText'))
          return
        }
        setConflict({ current: binary && currentText !== undefined ? { ...current, content: currentText } : current })
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) setConflict({ current: null })
        else setError(t('knowledge.editor.reloadFailed', { error: errorText(e) }))
      }
    } finally {
      setBusy(false)
    }
  }

  const takeTheirs = (current: Doc) => {
    const next = current.content ?? ''
    setText(next)
    setLoaded(next)
    setBase(current.version)
    setConflict(null)
  }
  const overwrite = (current: Doc | null) => {
    const version = current?.version ?? null
    setBase(version)
    setConflict(null)
    save(version)
  }

  const dirty = text !== loaded || message.trim() !== ''

  return {
    text,
    setText,
    message,
    setMessage,
    dirty,
    busy,
    error,
    conflict,
    save: () => save(base),
    takeTheirs,
    overwrite,
  }
}
