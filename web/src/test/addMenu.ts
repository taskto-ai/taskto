import { fireEvent, screen } from '@testing-library/react'

export async function chooseAdd(item: 'New document' | 'New whiteboard' | 'Upload') {
  fireEvent.click(await screen.findByRole('button', { name: /^Create or upload in/ }))
  fireEvent.click(screen.getByRole('menuitem', { name: item }))
}
