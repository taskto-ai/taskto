import {
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
  type Ref,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
} from 'react'
import { createPortal } from 'react-dom'
import { useT } from '../i18n'
import { IconButton } from './IconButton'
import { focusables, modalClosed, modalOpened, refocus, topModal } from './layers'
import './Drawer.css'

export interface DrawerProps {
  open: boolean
  onClose: () => void
  title: ReactNode
  children: ReactNode
  headerActions?: ReactNode
  footer?: ReactNode
  className?: string
  modal?: boolean
  sectionRef?: Ref<HTMLElement>
}

const MODAL = { role: 'dialog', 'aria-modal': true } as const

const TEXT_INPUT = /^(text|search|email|url|tel|password|number|date|datetime-local|month|time|week)$/
function isField(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  if (target.isContentEditable || target instanceof HTMLTextAreaElement || target instanceof HTMLSelectElement)
    return true
  return target instanceof HTMLInputElement && TEXT_INPUT.test(target.type)
}

export function Drawer(props: DrawerProps) {
  if (!props.open) return null
  return createPortal(<OpenDrawer {...props} />, document.body)
}

function OpenDrawer({
  onClose,
  title,
  children,
  headerActions,
  footer,
  className,
  modal = false,
  sectionRef,
}: DrawerProps) {
  const t = useT()
  const ref = useRef<HTMLElement>(null)
  const attach = useCallback(
    (el: HTMLElement | null) => {
      ref.current = el
      if (typeof sectionRef === 'function') {
        const cleanup = sectionRef(el)
        return () => {
          ref.current = null
          if (typeof cleanup === 'function') cleanup()
          else sectionRef(null)
        }
      }
      if (sectionRef) sectionRef.current = el
      return () => {
        ref.current = null
        if (sectionRef) sectionRef.current = null
      }
    },
    [sectionRef],
  )
  const id = useId()
  const close = useRef(onClose)
  useLayoutEffect(() => {
    close.current = onClose
  })

  useLayoutEffect(() => {
    if (!modal) return
    const covered = [...document.body.children].filter((el) => el !== ref.current && !el.hasAttribute('inert'))
    for (const el of covered) el.setAttribute('inert', '')
    return () => {
      for (const el of covered) el.removeAttribute('inert')
    }
  }, [modal])

  useEffect(() => {
    if (!modal) return
    const press = (e: MouseEvent) => {
      if (topModal() !== ref.current) return
      if (e.target instanceof Node && ref.current?.contains(e.target)) return
      e.preventDefault()
    }
    document.addEventListener('mousedown', press, true)
    return () => document.removeEventListener('mousedown', press, true)
  }, [modal])

  useLayoutEffect(() => {
    const drawer = ref.current
    if (!modal || !drawer) return
    modalOpened(drawer)
    return () => modalClosed(drawer)
  }, [modal])

  useLayoutEffect(() => {
    const before = document.activeElement
    ref.current?.focus()
    const drawer = ref.current
    return () => {
      const now = document.activeElement
      if (!now || now === document.body || drawer?.contains(now)) refocus(before)
    }
  }, [])

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || isField(e.target)) return
      const top = topModal()
      if (modal ? top !== ref.current : top) return
      e.preventDefault()
      close.current()
    }
    document.addEventListener('keydown', key)
    return () => document.removeEventListener('keydown', key)
  }, [modal])

  const wrapTab = (e: ReactKeyboardEvent<HTMLElement>) => {
    if (!modal || e.key !== 'Tab' || e.defaultPrevented || !ref.current) return
    const items = focusables(ref.current)
    const first = items[0]
    const last = items.at(-1)
    if (!first || !last) return
    const active = document.activeElement
    const leaving = e.shiftKey ? active === first || active === ref.current : active === last
    if (!leaving) return
    e.preventDefault()
    ;(e.shiftKey ? last : first).focus()
  }

  return (
    <section
      ref={attach}
      className={['ui-drawer', className].filter(Boolean).join(' ')}
      {...(modal ? MODAL : undefined)}
      aria-labelledby={`${id}-title`}
      tabIndex={-1}
      onKeyDown={wrapTab}
    >
      <header className="ui-drawer-header">
        <h2 id={`${id}-title`} className="ui-drawer-title">
          {title}
        </h2>
        {headerActions}
        <IconButton icon="close" label={t('ui.close')} onClick={() => close.current()} />
      </header>
      <div className="ui-drawer-body">{children}</div>
      {footer && <footer className="ui-drawer-footer">{footer}</footer>}
    </section>
  )
}
