import { useEffect, useLayoutEffect, useState } from 'react'
import { modalClosed, modalOpened } from '../ui/layers'

const OPEN_MODAL = 'dialog.a2ui-modal-dialog[open]'

export function useOpenModal(section: HTMLElement | null): HTMLElement | null {
  const [dialog, setDialog] = useState<HTMLElement | null>(null)

  useEffect(() => {
    if (!section) return
    const look = () => setDialog([...section.querySelectorAll<HTMLElement>(OPEN_MODAL)].at(-1) ?? null)
    look()
    const watch = new MutationObserver(look)
    watch.observe(section, { subtree: true, childList: true, attributes: true, attributeFilter: ['open'] })
    return () => {
      watch.disconnect()
      setDialog(null)
    }
  }, [section])

  useLayoutEffect(() => {
    if (!dialog) return
    modalOpened(dialog)
    return () => modalClosed(dialog)
  }, [dialog])

  return dialog?.querySelector<HTMLElement>('.a2ui-modal-content') ?? null
}
