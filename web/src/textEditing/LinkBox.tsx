import { type KeyboardEvent, type RefObject, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { focusables } from '../ui/layers'
import { type Box, place as placeBox } from '../ui/place'
import { useTopLayer } from '../ui/topLayer'
import './LinkBox.css'

export interface LinkBoxProps {
  address: string | null
  asksText: boolean
  accepts: (address: string) => boolean
  anchor: RefObject<HTMLElement | null>
  button: RefObject<HTMLElement | null>
  around: () => Box
  onSave: (address: string, text: string) => void
  onRemove: () => void
  onClose: (refocus: boolean) => void
}

export function LinkBox({
  address,
  asksText,
  accepts,
  anchor,
  button,
  around,
  onSave,
  onRemove,
  onClose,
}: LinkBoxProps) {
  const t = useT()
  const panel = useRef<HTMLDivElement>(null)
  const field = useRef<HTMLInputElement>(null)
  const [typed, setTyped] = useState(address ?? '')
  const [text, setText] = useState('')
  const [problem, setProblem] = useState<'linkMissing' | 'linkRefused' | null>(null)

  const place = useCallback(() => {
    const el = panel.current
    if (!el) return
    const view = window.visualViewport
    const x = view?.offsetLeft ?? 0
    const y = view?.offsetTop ?? 0
    const a = around()
    const scrolled = el.scrollTop
    el.style.maxBlockSize = ''
    const p = placeBox(
      { ...a, top: a.top - y, left: a.left - x },
      { width: el.offsetWidth, height: el.offsetHeight },
      { width: view?.width ?? document.documentElement.clientWidth, height: view?.height ?? window.innerHeight },
      { dir: getComputedStyle(el).direction === 'rtl' ? 'rtl' : 'ltr', align: 'start', gap: 8, margin: 8 },
    )
    el.style.top = `${p.top + y}px`
    el.style.left = `${p.left + x}px`
    el.style.maxBlockSize = `${p.maxHeight}px`
    el.scrollTop = scrolled
  }, [around])
  const dismiss = useCallback(() => onClose(true), [onClose])
  useTopLayer({ open: true, anchor, panel, place, close: dismiss })

  useLayoutEffect(() => {
    field.current?.focus({ preventScroll: true })
    field.current?.select()
  }, [])

  useEffect(() => {
    const view = window.visualViewport
    view?.addEventListener('resize', place)
    view?.addEventListener('scroll', place)
    return () => {
      view?.removeEventListener('resize', place)
      view?.removeEventListener('scroll', place)
    }
  }, [place])

  useEffect(() => {
    const outside = (e: PointerEvent) => {
      if (!(e.target instanceof Node)) return
      if (panel.current?.contains(e.target) || button.current?.contains(e.target)) return
      onClose(false)
    }
    document.addEventListener('pointerdown', outside, true)
    return () => document.removeEventListener('pointerdown', outside, true)
  }, [button, onClose])

  const save = () => {
    const next = typed.trim()
    const found = next === '' ? 'linkMissing' : accepts(next) ? null : 'linkRefused'
    setProblem(found)
    if (found) field.current?.focus()
    else onSave(next, text.trim())
  }

  const keyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing) return
    const inField = e.target instanceof HTMLInputElement
    const saveKeys = (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 's'
    if (saveKeys || (e.key === 'Enter' && inField)) {
      e.preventDefault()
      e.stopPropagation()
      if (!e.repeat) save()
      return
    }
    if (e.key !== 'Tab') return
    const stops = focusables(e.currentTarget)
    const at = stops.indexOf(document.activeElement as HTMLElement)
    const edge = e.shiftKey ? 0 : stops.length - 1
    if (at !== edge) return
    e.preventDefault()
    stops[stops.length - 1 - edge]?.focus()
  }

  return (
    <div
      ref={panel}
      className="ui-link-box"
      role="dialog"
      aria-label={t(address === null ? 'knowledge.editor.linkAdd' : 'knowledge.editor.linkEdit')}
      popover="manual"
      onKeyDown={keyDown}
    >
      <Field
        label={t('knowledge.editor.linkAddress')}
        hint={problem ? undefined : t('knowledge.editor.linkAddressHint')}
        error={problem ? t(`knowledge.editor.${problem}`) : undefined}
      >
        <Input
          ref={field}
          value={typed}
          inputMode="url"
          autoCapitalize="none"
          autoCorrect="off"
          autoComplete="off"
          spellCheck={false}
          enterKeyHint="done"
          placeholder="https://"
          dir="ltr"
          onChange={(e) => {
            setTyped(e.target.value)
            setProblem(null)
          }}
        />
      </Field>
      {asksText && (
        <Field label={t('knowledge.editor.linkText')} hint={t('knowledge.editor.linkTextHint')}>
          <Input value={text} autoComplete="off" enterKeyHint="done" onChange={(e) => setText(e.target.value)} />
        </Field>
      )}
      <div className="ui-link-box-foot">
        {address !== null && (
          <Button variant="ghost" edge="start" className="ui-link-box-remove" onClick={onRemove}>
            {t('knowledge.editor.linkRemove')}
          </Button>
        )}
        <Button onClick={() => onClose(true)}>{t('common.cancel')}</Button>
        <Button variant="primary" onClick={save}>
          {t('knowledge.editor.save')}
        </Button>
      </div>
    </div>
  )
}
