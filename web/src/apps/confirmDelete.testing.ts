import { fireEvent, screen } from '@testing-library/react'

export const DELETE_QUESTION = 'Delete this record?'

export async function confirmDelete() {
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, delete this record' }))
}

export async function cancelDelete() {
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
}
