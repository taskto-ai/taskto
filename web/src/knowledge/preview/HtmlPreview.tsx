import { useRef, useState } from 'react'
import type { LinkHandler } from '../../markdown'
import { PreviewFrame } from './PreviewFrame'

const allowed = new Set(
  'article section header footer main nav aside div span p h1 h2 h3 h4 h5 h6 strong b i em s u small code pre blockquote hr br ol ul li table thead tbody tfoot tr th td caption figure figcaption dl dt dd mark sup sub a'.split(
    ' ',
  ),
)

export function HtmlPreview({
  text,
  label,
  onLink,
  onFailed,
}: {
  text: string
  label: string
  onLink: LinkHandler
  onFailed: () => void
}) {
  const current = useRef(onLink)
  current.current = onLink
  const [ready, setReady] = useState(false)
  const render = async (body: HTMLElement) => {
    const doc = body.ownerDocument
    const input = doc.createElement('template')
    input.innerHTML = text
    let remaining = 20000
    const copy = (parent: Node, into: HTMLElement, depth: number) => {
      if (depth > 64) throw new RangeError()
      for (const child of parent.childNodes) {
        if (--remaining < 0) throw new RangeError()
        if (child.nodeType === Node.TEXT_NODE) {
          into.append(child.textContent ?? '')
          continue
        }
        if (child.nodeType !== Node.ELEMENT_NODE) continue
        const element = child as Element
        const tag = element.localName
        if (!allowed.has(tag) || element.namespaceURI !== body.namespaceURI) continue
        const clean = doc.createElement(tag)
        if (tag === 'a') {
          const href = element.getAttribute('href')
          if (href && current.current(href)) {
            clean.setAttribute('href', '#')
            clean.addEventListener('click', (event) => {
              event.preventDefault()
              current.current(href)?.()
            })
          }
        }
        copy(element, clean, depth + 1)
        into.append(clean)
      }
    }
    body.style.cssText = 'background:white;color:black;padding:1rem;overflow-wrap:anywhere'
    copy(input.content, body, 0)
  }
  return (
    <PreviewFrame title={label} render={render} onRendered={() => setReady(true)} hidden={!ready} onFailed={onFailed} />
  )
}
