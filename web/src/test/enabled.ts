import { fireEvent, waitFor } from '@testing-library/react'
import { expect } from 'vitest'

export async function clickWhenEnabled(button: HTMLElement) {
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(button)
}
