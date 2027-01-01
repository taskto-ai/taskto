import { fireEvent } from '@testing-library/react'

export const disclosureOf = (inside: Element | null) => inside?.closest<HTMLElement>('.ui-disclosure') ?? null

export const disclosureButton = (around: ParentNode | null) => {
  const button = around?.querySelector<HTMLButtonElement>('.ui-disclosure-button')
  if (!button) throw new Error('a disclosure was expected')
  return button
}

export const isOpen = (around: ParentNode | null) => disclosureButton(around).getAttribute('aria-expanded') === 'true'

export const toggle = (around: ParentNode | null) => fireEvent.click(disclosureButton(around))
