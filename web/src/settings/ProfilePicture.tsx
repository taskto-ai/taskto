import { useEffect, useEffectEvent, useId, useRef, useState } from 'react'
import {
  api,
  errorText,
  forAccount,
  forLogin,
  ME_CHANGED,
  type Me,
  nextPictureStamp,
  type PictureChange,
  picturePath,
  pictureURL,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useMounted } from '../mounted'
import { loginIsCurrent } from '../offline/pendingSignOut'
import { useBeforeLeave } from '../router'
import { sameSession } from '../session'
import { Avatar } from '../ui/Avatar'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Input } from '../ui/Input'
import { toast } from '../ui/Toast'
import { Alert, Section } from './parts'
import './ProfilePicture.css'

const types = ['image/jpeg', 'image/png', 'image/webp']
const maxBytes = 10_000_000
const side = 256

async function crop(file: Blob) {
  const image = await createImageBitmap(file)
  try {
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = side
    const context = canvas.getContext('2d')
    if (!context) throw new Error()
    const size = Math.min(image.width, image.height)
    context.imageSmoothingQuality = 'high'
    context.drawImage(image, (image.width - size) / 2, (image.height - size) / 2, size, size, 0, 0, side, side)
    return await new Promise<Blob>((resolve, reject) =>
      canvas.toBlob((blob) => (blob ? resolve(blob) : reject(new Error())), 'image/png'),
    )
  } finally {
    image.close()
  }
}

async function clipboardImage() {
  for (const item of await navigator.clipboard.read()) {
    const type = item.types.find((type) => types.includes(type))
    if (type) return item.getType(type)
  }
}

export function ProfilePicture({
  user,
  session,
  picture,
  name,
}: {
  user: number
  session?: string
  picture?: string
  name: string
}) {
  const t = useT()
  const f = useFormat()
  const hint = useId()
  const area = useRef<HTMLFieldSetElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const upload = useRef<HTMLButtonElement>(null)
  const saveButton = useRef<HTMLButtonElement>(null)
  const mounted = useMounted()
  const [draft, setDraft] = useState<{ blob: Blob; url: string } | null | undefined>(undefined)
  const [busy, setBusy] = useState<'reading' | 'saving' | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [dragging, setDragging] = useState(false)
  const limit = f.bytes(maxBytes)
  const pending = draft !== undefined
  const [leaveDialog, confirmLeave] = useConfirm()
  useBeforeLeave(
    draft
      ? (go) => {
          if (busy) return go()
          const same = sameSession()
          void confirmLeave({
            title: t('settings.profile.discardTitle'),
            confirmLabel: t('settings.profile.discard'),
            cancelLabel: t('settings.profile.keep'),
            tone: 'danger',
          }).then((discard) => {
            if (discard && same() && loginIsCurrent(user, session)) go()
          })
        }
      : null,
  )

  useEffect(
    () => () => {
      if (draft) URL.revokeObjectURL(draft.url)
    },
    [draft],
  )

  const wasPending = useRef(false)
  useEffect(() => {
    if (pending) saveButton.current?.focus()
    else if (wasPending.current) upload.current?.focus()
    wasPending.current = pending
  }, [pending])

  const current = () => loginIsCurrent(user, session)
  const choose = async (source: Blob | Promise<Blob | undefined>) => {
    if (busy || !current()) return
    const same = sameSession()
    if (draft === null) setDraft(undefined)
    setBusy('reading')
    setError(null)
    try {
      let file: Blob | undefined
      try {
        file = await source
      } catch {
        setError(t('settings.profile.pasteDenied'))
        return
      }
      if (!file || !types.includes(file.type)) {
        setError(t('settings.profile.invalidPicture'))
        return
      }
      if (file.size > maxBytes) {
        setError(t('settings.profile.pictureTooLarge', { limit }))
        return
      }
      const blob = await crop(file)
      if (mounted.current && same() && current()) setDraft({ blob, url: URL.createObjectURL(blob) })
    } catch {
      setError(t('settings.profile.invalidPicture'))
    } finally {
      setBusy(null)
    }
  }

  const paste = useEffectEvent((e: ClipboardEvent) => {
    const files = e.clipboardData?.files
    const root = area.current
    if (
      !root ||
      !files?.length ||
      e.defaultPrevented ||
      root.closest('[inert], [hidden], .desk-pane[data-focused="false"]')
    )
      return
    const target = e.target
    if (target instanceof Element && !target.contains(root) && !root.closest('.settings-page')?.contains(target)) return
    if (target instanceof Element && target.closest('input, textarea, [contenteditable]')) return
    e.preventDefault()
    void choose(files[0])
  })
  useEffect(() => {
    const listener = (e: ClipboardEvent) => paste(e)
    document.addEventListener('paste', listener)
    return () => document.removeEventListener('paste', listener)
  }, [])

  const reset = () => {
    setDraft(undefined)
    setError(null)
  }

  const save = async () => {
    if (!pending || busy || !current()) return
    const same = sameSession()
    const stamp = nextPictureStamp()
    setBusy('saving')
    setError(null)
    try {
      const me = await api<Me>(picturePath, {
        method: draft ? 'PUT' : 'DELETE',
        bytes: draft?.blob,
        headers: { ...forAccount(user), ...forLogin(session) },
      })
      if (!same() || !current() || me.user.id !== user || me.session !== session) return
      const change: PictureChange = { user, session, picture: me.user.picture, stamp }
      window.dispatchEvent(new CustomEvent(ME_CHANGED, { detail: change }))
      if (mounted.current) {
        reset()
        toast({
          message: t(draft ? 'settings.profile.pictureSaved' : 'settings.profile.pictureRemoved'),
          tone: 'success',
        })
      }
    } catch (e) {
      if (same() && current()) setError(errorText(e))
    } finally {
      setBusy(null)
    }
  }

  return (
    <Section title={t('settings.profile.picture')}>
      {leaveDialog}
      <div className="settings-form">
        <fieldset
          aria-label={t('settings.profile.picture')}
          ref={area}
          className="profile-picture"
          data-dragging={dragging || undefined}
          onDragOver={(e) => {
            if (!e.dataTransfer.types.includes('Files')) return
            e.preventDefault()
            e.dataTransfer.dropEffect = busy ? 'none' : 'copy'
            setDragging(!busy)
          }}
          onDragLeave={(e) => {
            if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget))) setDragging(false)
          }}
          onDrop={(e) => {
            e.preventDefault()
            setDragging(false)
            const file = e.dataTransfer.files[0]
            if (file) void choose(file)
          }}
        >
          <Avatar className="profile-picture-face" name={name} src={pending ? draft?.url : pictureURL(picture)} />
          <div className="profile-picture-controls">
            <div className="settings-section-actions">
              <Input
                hidden
                ref={input}
                aria-label={t('settings.profile.upload')}
                type="file"
                accept={types.join(',')}
                onChange={(e) => {
                  const file = e.target.files?.[0]
                  e.target.value = ''
                  if (file) void choose(file)
                }}
              />
              <Button
                ref={upload}
                icon="upload"
                aria-describedby={hint}
                loading={busy === 'reading'}
                disabled={busy === 'saving'}
                onClick={() => input.current?.click()}
              >
                {t('settings.profile.upload')}
              </Button>
              {typeof navigator.clipboard?.read === 'function' && (
                <Button disabled={!!busy} onClick={() => void choose(clipboardImage())}>
                  {t('settings.profile.paste')}
                </Button>
              )}
              {picture && !pending && (
                <Button
                  disabled={!!busy}
                  variant="ghost"
                  onClick={() => {
                    setError(null)
                    setDraft(null)
                  }}
                >
                  {t('settings.profile.remove')}
                </Button>
              )}
            </div>
            <p id={hint} className="settings-muted">
              {t('settings.profile.pictureHint', { limit })}
            </p>
          </div>
        </fieldset>
        <Alert error={error} />
        {pending && (
          <div className="settings-section-actions">
            <Button
              ref={saveButton}
              variant={draft ? 'primary' : 'danger'}
              loading={busy === 'saving'}
              disabled={busy === 'reading'}
              onClick={() => void save()}
            >
              {t(draft ? 'settings.profile.savePicture' : 'settings.profile.confirmRemove')}
            </Button>
            <Button disabled={!!busy} onClick={reset}>
              {t('common.cancel')}
            </Button>
          </div>
        )}
      </div>
    </Section>
  )
}
