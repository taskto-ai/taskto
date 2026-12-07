const LIMIT_MS = 8000

function deferred(): HTMLLinkElement[] {
  return [...document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"][media="print"]')]
}

function loaded(link: HTMLLinkElement): Promise<void> {
  if (link.sheet || link.dataset.settled !== undefined) return Promise.resolve()
  return new Promise((resolve) => {
    link.addEventListener('load', () => resolve(), { once: true })
    link.addEventListener('error', () => resolve(), { once: true })
  })
}

export async function applyDeferredStyles(limitMs = LIMIT_MS): Promise<void> {
  const links = deferred()
  if (links.length === 0) return
  let timer: ReturnType<typeof setTimeout> | undefined
  await Promise.race([
    Promise.all(links.map(loaded)),
    new Promise((resolve) => {
      timer = setTimeout(resolve, limitMs)
    }),
  ])
  clearTimeout(timer)
  for (const link of links) link.media = 'all'
}
