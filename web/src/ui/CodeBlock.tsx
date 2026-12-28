import {
  memo,
  type ReactNode,
  type Ref,
  type RefObject,
  startTransition,
  useEffect,
  useLayoutEffect,
  useReducer,
  useRef,
  useState,
} from 'react'
import { byPlace } from '../byPlace'
import { useT } from '../i18n'
import type { Part } from './highlight'
import { IconButton } from './IconButton'
import { ScrollRegion } from './ScrollRegion'
import { toast } from './Toast'
import './CodeBlock.css'

let highlighter: typeof import('./highlight') | null = null

async function prepare(lang: string, ready: () => void) {
  highlighter ??= await import('./highlight')
  ready()
  await highlighter.loadLanguage(lang)
  ready()
}

function useHighlighter(lang: string | undefined) {
  const [, redraw] = useReducer((n: number) => n + 1, 0)
  useEffect(() => {
    if (!lang) return
    let shown = true
    prepare(lang, () => {
      if (shown) startTransition(redraw)
    }).catch(() => {})
    return () => {
      shown = false
    }
  }, [lang])
  return highlighter
}

function selectsIn(el: Element | null): boolean {
  const selection = document.getSelection()
  if (!el || !selection || selection.isCollapsed) return false
  return Array.from({ length: selection.rangeCount }, (_, i) => selection.getRangeAt(i)).some((r) =>
    r.intersectsNode(el),
  )
}

function rewrite(node: Text, text: string) {
  const old = node.data
  let same = 0
  while (same < old.length && old[same] === text[same]) same++
  if (same < old.length || same < text.length) node.replaceData(same, old.length - same, text.slice(same))
}

function Plain({ code, ref }: { code: string; ref: RefObject<HTMLSpanElement | null> }) {
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    if (!el.firstChild) el.append(document.createTextNode(''))
    rewrite(el.firstChild as Text, code)
  }, [code, ref])
  return <span ref={ref} className="ui-code-lines" />
}

function Code({ code, parts }: { code: string; parts: Part[] | null | undefined }) {
  const plain = useRef<HTMLSpanElement>(null)
  const [, redraw] = useReducer((n: number) => n + 1, 0)
  const waits = Boolean(parts) && selectsIn(plain.current)
  useEffect(() => {
    if (!waits) return
    const check = () => {
      if (!selectsIn(plain.current)) redraw()
    }
    document.addEventListener('selectionchange', check)
    return () => document.removeEventListener('selectionchange', check)
  }, [waits])
  if (!parts || waits) return <Plain ref={plain} code={code} />
  return (
    <span className="ui-code-lines">
      {byPlace(parts).map(({ key, item: { text, look } }) =>
        look ? (
          <span key={key} className="ui-code-part" data-look={look}>
            {text}
          </span>
        ) : (
          text
        ),
      )}
    </span>
  )
}

export function useLanguageName(lang: string | undefined): string | undefined {
  const ready = useHighlighter(lang)
  return lang && (ready?.languageName(lang) ?? lang)
}

export function CodeFrame({
  label,
  head,
  className,
  children,
  ref,
}: {
  label: string
  head: ReactNode
  className?: string
  children: ReactNode
  ref?: Ref<HTMLElement>
}) {
  return (
    <figure ref={ref} className={['ui-code', className].filter(Boolean).join(' ')} aria-label={label}>
      <figcaption className="ui-code-head">{head}</figcaption>
      {children}
    </figure>
  )
}

export function CodeBody({
  code,
  lang,
  settled,
  label,
}: {
  code: string
  lang?: string
  settled: boolean
  label: string
}) {
  const ready = useHighlighter(lang)
  const parts = lang && settled ? ready?.highlight(code, lang) : null
  return (
    <ScrollRegion as="pre" dir="ltr" className="ui-code-body" label={label}>
      <code className="ui-code-text">
        <Code code={code} parts={parts} />
      </code>
    </ScrollRegion>
  )
}

export const CodeBlock = memo(function CodeBlock({
  code,
  lang,
  settled = true,
}: {
  code: string
  lang?: string
  settled?: boolean
}) {
  const t = useT()
  const language = useLanguageName(lang)
  const name = language ? t('ui.codeBlock.named', { language }) : t('ui.codeBlock.plain')
  return (
    <CodeFrame
      label={name}
      head={
        <>
          <bdi className="ui-code-language">{language || t('ui.codeBlock.plain')}</bdi>
          <CopyCode code={code} />
        </>
      }
    >
      <CodeBody code={code} lang={lang} settled={settled} label={name} />
    </CodeFrame>
  )
})

export function CopyCode({ code }: { code: string }) {
  const t = useT()
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(false), 2000)
    return () => clearTimeout(timer)
  }, [copied])
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(code)
      setCopied(true)
    } catch {
      toast({ tone: 'danger', message: t('ui.codeBlock.copyFailed') })
    }
  }
  return (
    <IconButton
      size="sm"
      icon={copied ? 'check' : 'copy'}
      label={copied ? t('common.copied') : t('ui.codeBlock.copy')}
      onClick={copy}
    />
  )
}
