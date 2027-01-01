import { useT } from '../i18n'
import { ShimmerText } from '../ui/ShimmerText'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import type { StepText } from './stepText'

export function StepLabel({ text, moving = false }: { text: StepText; moving?: boolean }) {
  const t = useT()
  const { action, target, file } = text
  return (
    <span className="ui-chat-tool-label">
      <span className="ui-chat-tool-action">{moving ? <ShimmerText>{action}</ShimmerText> : action}</span>
      {target && (
        <>
          <VisuallyHidden>{t('common.detailsSeparator')}</VisuallyHidden>
          {file ? <FileTarget path={target} /> : <WholeTarget text={target} />}
        </>
      )}
    </span>
  )
}

function WholeTarget({ text }: { text: string }) {
  return (
    <bdi className="ui-chat-tool-target" title={text}>
      {text}
    </bdi>
  )
}

function FileTarget({ path }: { path: string }) {
  const at = path.replace(/\/+$/, '').lastIndexOf('/') + 1
  if (at === 0) return <WholeTarget text={path} />
  return (
    <span className="ui-chat-tool-target" title={path} dir="ltr">
      <VisuallyHidden>{path}</VisuallyHidden>
      <span className="ui-chat-tool-folder" aria-hidden="true">
        {path.slice(0, at)}
      </span>
      <span className="ui-chat-tool-file" aria-hidden="true">
        {path.slice(at)}
      </span>
    </span>
  )
}
