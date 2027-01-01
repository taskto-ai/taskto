import { fireEvent } from '@testing-library/react'

export function pick(option: HTMLElement) {
  const { value } = option as HTMLOptionElement
  fireEvent.change(option.closest('select') as HTMLSelectElement, { target: { value } })
}

export const isPicked = (option: HTMLElement) => (option as HTMLOptionElement).selected
