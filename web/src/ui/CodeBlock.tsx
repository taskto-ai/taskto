import { memo, startTransition, useEffect, useReducer, useState } from 'react'
import { byPlace } from '../byPlace'
import { useT } from '../i18n'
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
  const ready = useHighlighter(lang)
  const language = lang && (ready?.languageName(lang) ?? lang)
  const parts = lang && settled ? ready?.highlight(code, lang) : null
  const name = language ? t('ui.codeBlock.named', { language }) : t('ui.codeBlock.plain')
  return (
    <figure className="ui-code" aria-label={name}>
      <figcaption className="ui-code-head">
        <bdi className="ui-code-language">{language || t('ui.codeBlock.plain')}</bdi>
        <Copy code={code} />
      </figcaption>
      <ScrollRegion as="pre" dir="ltr" className="ui-code-body" label={name}>
        <code className="ui-code-text">
          {parts
            ? byPlace(parts).map(({ key, item: { text, look } }) =>
                look ? (
                  <span key={key} className="ui-code-part" data-look={look}>
                    {text}
                  </span>
                ) : (
                  text
                ),
              )
            : code}
        </code>
      </ScrollRegion>
    </figure>
  )
})

function Copy({ code }: { code: string }) {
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
