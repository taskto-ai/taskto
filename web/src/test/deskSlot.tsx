import { fireEvent, screen } from '@testing-library/react'
import type { ComponentProps } from 'react'
import { useState } from 'react'
import { Desk } from '../desk/Desk'

export function DeskInSidebar(props: ComponentProps<typeof Desk>) {
  const [slot, setSlot] = useState<HTMLElement | null>(null)
  return (
    <>
      <div ref={setSlot} className="ui-shell-desk-slot" data-testid="desk-slot" />
      <Desk {...props} deskSlot={slot} />
    </>
  )
}

export function newTab() {
  const strip = screen.queryAllByRole('button', { name: 'New tab' })
  if (strip.length > 0) return fireEvent.click(strip[0])
  const slot = screen.getByTestId('desk-slot')
  fireEvent.click(slot.querySelector('button') as HTMLButtonElement)
  return fireEvent.click(screen.getByRole('menuitem', { name: 'New tab' }))
}
