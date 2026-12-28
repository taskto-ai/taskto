import { type SyntheticEvent, useState } from 'react'

export function useDisclosure(opensByItself: boolean) {
  const [chosen, setChosen] = useState<boolean | null>(null)
  const open = chosen ?? opensByItself
  return {
    open,
    onToggle: (event: SyntheticEvent<HTMLDetailsElement>) => {
      const now = event.currentTarget.open
      if (now !== open) setChosen(now)
    },
    keep: () => setChosen((was) => was ?? open),
  }
}
