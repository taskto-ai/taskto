import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { createPortal } from 'react-dom'
import { useT } from '../i18n'
import { DialogHintContext } from './dialogHint'
import { IconButton } from './IconButton'
import { focusables, modalClosed, modalOpened, modalReopened, refocus } from './layers'
import { useCutOff } from './useCutOff'
import './Dialog.css'

export interface DialogProps {
  open: boolean
  onClose: () => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  actions?: ReactNode
  hint?: ReactNode
  size?: 'sm' | 'md' | 'lg'
  role?: 'dialog' | 'alertdialog'
  dismissible?: boolean
  closeOnOutsidePress?: boolean
  focusFirstField?: boolean
  bare?: boolean
  describedByBody?: boolean
}

interface Foot {
  slot: HTMLElement | null
  join: () => () => void
}

const FootContext = createContext<Foot | null>(null)

function FootContent({ hint, children }: { hint?: ReactNode; children: ReactNode }) {
  const id = useId()
  return (
    <>
      {hint !== undefined && (
        <div id={id} className="ui-dialog-hint" role="status">
          {hint}
        </div>
      )}
      <div className="ui-dialog-buttons">
        <DialogHintContext.Provider value={hint ? id : undefined}>{children}</DialogHintContext.Provider>
      </div>
    </>
  )
}

export function DialogActions({ hint, children }: { hint?: ReactNode; children: ReactNode }) {
  const foot = useContext(FootContext)
  const join = foot?.join
  useLayoutEffect(() => join?.(), [join])
  return foot?.slot ? createPortal(<FootContent hint={hint}>{children}</FootContent>, foot.slot) : null
}

export function Dialog(props: DialogProps) {
  if (!props.open) return null
  return <OpenDialog {...props} />
}

function showModal(dialog: HTMLDialogElement, fields: boolean) {
  if (fields) return dialog.showModal()
  const parts = [...dialog.children]
  for (const part of parts) part.setAttribute('inert', '')
  try {
    dialog.showModal()
  } finally {
    for (const part of parts) part.removeAttribute('inert')
  }
}

function focusFirst(dialog: HTMLDialogElement, fields: boolean) {
  if (!fields) {
    dialog.focus()
    return
  }
  const within = (selector: string) => {
    const part = dialog.querySelector(selector)
    return part ? focusables(part) : []
  }
  const candidates = [
    ...[...dialog.querySelectorAll<HTMLElement>('[data-autofocus]')],
    ...within('.ui-dialog-body'),
    ...within('.ui-dialog-actions'),
    dialog,
  ]
  for (const el of candidates) {
    el.focus()
    if (document.activeElement === el) return
  }
}

function OpenDialog({
  onClose,
  title,
  description,
  children,
  actions,
  hint,
  size = 'md',
  role,
  dismissible = true,
  closeOnOutsidePress = false,
  focusFirstField = true,
  bare = false,
  describedByBody = false,
}: DialogProps) {
  const t = useT()
  const ref = useRef<HTMLDialogElement>(null)
  const body = useRef<HTMLDivElement>(null)
  const [slot, setSlot] = useState<HTMLElement | null>(null)
  const [joined, setJoined] = useState(0)
  const [join] = useState(() => () => {
    setJoined((n) => n + 1)
    return () => setJoined((n) => n - 1)
  })
  const foot = useMemo(() => ({ slot, join }), [slot, join])
  useCutOff(body, ref, !!children)
  const id = useId()
  const close = useRef(onClose)
  const canClose = useRef(dismissible)
  const closesOnOutsidePress = useRef(closeOnOutsidePress)
  const focusFields = useRef(focusFirstField)
  const leaving = useRef(false)
  useLayoutEffect(() => {
    close.current = onClose
    canClose.current = dismissible
    closesOnOutsidePress.current = closeOnOutsidePress
    focusFields.current = focusFirstField
  })

  useLayoutEffect(() => {
    const dialog = ref.current
    if (!dialog) return
    const before = document.activeElement
    leaving.current = false
    showModal(dialog, focusFields.current)
    modalOpened(dialog)
    focusFirst(dialog, focusFields.current)
    return () => {
      leaving.current = true
      if (dialog.open) dialog.close()
      modalClosed(dialog)
      refocus(before)
    }
  }, [])

  useEffect(() => {
    const dialog = ref.current
    if (!dialog) return
    let mounted = true
    let reopening: ReturnType<typeof setTimeout> | undefined
    const cancel = (e: Event) => {
      e.preventDefault()
      if (canClose.current) close.current()
    }
    const reopen = () => {
      if (!mounted || dialog.open || !dialog.isConnected) return
      showModal(dialog, focusFields.current)
      focusFirst(dialog, focusFields.current)
      modalReopened(dialog)
    }
    const closed = () => {
      if (dialog.open || leaving.current) return
      clearTimeout(reopening)
      if (!canClose.current) return reopen()
      close.current()
      reopening = setTimeout(reopen)
    }
    const outside = (e: MouseEvent) => {
      if (e.target !== dialog) return false
      const r = dialog.getBoundingClientRect()
      return !(e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom)
    }
    let pressStartedOutside = false
    const pressDown = (e: MouseEvent) => {
      pressStartedOutside = outside(e)
    }
    const pressOutside = (e: MouseEvent) => {
      const began = pressStartedOutside
      pressStartedOutside = false
      if (!closesOnOutsidePress.current || !canClose.current || !began) return
      if (outside(e)) close.current()
    }
    dialog.addEventListener('cancel', cancel)
    dialog.addEventListener('close', closed)
    dialog.addEventListener('mousedown', pressDown)
    dialog.addEventListener('click', pressOutside)
    return () => {
      mounted = false
      clearTimeout(reopening)
      dialog.removeEventListener('cancel', cancel)
      dialog.removeEventListener('close', closed)
      dialog.removeEventListener('mousedown', pressDown)
      dialog.removeEventListener('click', pressOutside)
    }
  }, [])

  return (
    <dialog
      ref={ref}
      className="ui-dialog"
      data-size={size}
      data-bare={bare ? '' : undefined}
      role={role === 'alertdialog' ? 'alertdialog' : undefined}
      aria-labelledby={`${id}-title`}
      aria-describedby={description ? `${id}-description` : describedByBody && children ? `${id}-body` : undefined}
      tabIndex={-1}
    >
      <div className="ui-dialog-header">
        <div className="ui-dialog-titles">
          <h2 id={`${id}-title`} className="ui-dialog-title">
            {title}
          </h2>
          {description && (
            <p id={`${id}-description`} className="ui-dialog-description">
              {description}
            </p>
          )}
        </div>
        {dismissible && <IconButton icon="close" label={t('ui.close')} onClick={() => close.current()} />}
      </div>
      {children && (
        <div ref={body} id={`${id}-body`} className="ui-dialog-body">
          <FootContext.Provider value={foot}>{children}</FootContext.Provider>
        </div>
      )}
      <footer ref={setSlot} className="ui-dialog-actions" hidden={!actions && joined === 0}>
        {actions && <FootContent hint={hint}>{actions}</FootContent>}
      </footer>
    </dialog>
  )
}
