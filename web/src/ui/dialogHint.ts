import { createContext, useContext } from 'react'

export const DialogHintContext = createContext<string | undefined>(undefined)

export function useDialogHint(variant: string | undefined, own: string | undefined): string | undefined {
  const hint = useContext(DialogHintContext)
  if (!hint || (variant !== 'primary' && variant !== 'danger')) return own
  return own ? `${own} ${hint}` : hint
}
