import { useState } from 'react'
import { cancelNodeWait, errorText, NODE_WAIT_HOURS, nodeWaits, waitForNode } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession } from '../session'
import { Button } from '../ui/Button'

export function NodeWaitOffer({
  workspace,
  conversation,
  entry,
  content,
}: {
  workspace: number
  conversation: number
  entry: number
  content: string
}) {
  const t = useT()
  const f = useFormat()
  const waits = useLoad(() => nodeWaits(workspace, conversation), [workspace, conversation, entry])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const offer = waits.data?.offer
  const open = waits.data?.waits.find((w) => w.entry === entry)

  const change = async (action: () => Promise<unknown>) => {
    const same = sameSession()
    setBusy(true)
    setError(null)
    try {
      await action()
      if (same()) waits.reload()
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      if (same()) setBusy(false)
    }
  }

  if (open) {
    return (
      <div className="ui-chat-continue">
        <span role="status">
          {t('conversations.nodeWait.waiting', { name: open.node_name, time: f.dateTime(open.expires_at) })}
        </span>
        <Button
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => change(() => cancelNodeWait(open.node, open.id))}
        >
          {t('conversations.nodeWait.cancel')}
        </Button>
        {error && <span role="alert">{error}</span>}
      </div>
    )
  }
  if (!offer || !content) return null
  return (
    <div className="ui-chat-continue">
      <Button
        size="sm"
        disabled={busy}
        onClick={() =>
          change(() => waitForNode(offer.node, { workspace, conversation, entry, content, hours: NODE_WAIT_HOURS }))
        }
      >
        {t('conversations.nodeWait.run', { name: offer.name })}
      </Button>
      <p className="ui-chat-continue-hint">
        {t('conversations.nodeWait.hint', { name: offer.name, hours: NODE_WAIT_HOURS })}
      </p>
      {error && <span role="alert">{error}</span>}
    </div>
  )
}
