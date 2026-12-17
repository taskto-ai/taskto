import { useEffect, useState } from 'react'
import { api, ws } from '../api'
import { boardItem, routePath } from '../router'
import type { CardResult } from '../search/Search'
import { sameLogin } from '../session'
import { likelyCredential } from './credentialDetector'
import { type ActiveMention, linkToken, type MentionItem } from './mentionSearch'

const DELAY = 150
const LIMIT = 8

export function activeCard(text: string, caret: number | null): ActiveMention | null {
  if (caret === null || (caret < text.length && !/\s/.test(text[caret]))) return null
  const match = /(?:^|\s)#([^\s#[\]()\\]{0,60})$/u.exec(text.slice(0, caret))
  return match ? { start: caret - match[1].length - 1, end: caret, query: match[1] } : null
}

export function cardToken(workspace: number, card: Pick<CardResult, 'space_id' | 'board_id' | 'card_id' | 'title'>) {
  const href = routePath({
    workspace,
    section: 'boards',
    item: boardItem(card.space_id, card.board_id, card.card_id),
  })
  return linkToken(card.title.trim() || `#${card.card_id}`, href)
}

type Found = { key: string; same: () => boolean; cards: CardResult[]; failed: boolean }

export function useCardPicker(workspace: number, text: string, caret: number | null) {
  const active = activeCard(text, caret)
  const query = active?.query ?? ''
  const secret = active !== null && (likelyCredential(query) || likelyCredential(text))
  const wanted = active !== null && query.trim() !== '' && !secret
  const key = `${workspace}\n${query}`
  const [found, setFound] = useState<Found | null>(null)
  useEffect(() => {
    if (!wanted) return
    const same = sameLogin()
    const controller = new AbortController()
    const timer = setTimeout(() => {
      api<{ results?: CardResult[] }>(`${ws(workspace)}/search/cards?q=${encodeURIComponent(query)}&limit=${LIMIT}`, {
        signal: controller.signal,
      }).then(
        (page) => setFound({ key, same, cards: page?.results ?? [], failed: false }),
        () => {
          if (!controller.signal.aborted) setFound({ key, same, cards: [], failed: true })
        },
      )
    }, DELAY)
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [wanted, workspace, query, key])
  const latest = wanted && found?.key === key && found.same() ? found : null
  const items: MentionItem[] = (latest?.cards ?? []).map((card) => ({
    kind: 'card',
    key: `card:${card.card_id}`,
    label: card.title.trim() || `#${card.card_id}`,
    detail: `${card.space_name} / ${card.board_name}`,
    token: cardToken(workspace, card),
  }))
  const state =
    !active || secret
      ? null
      : !wanted
        ? 'prompt'
        : !latest
          ? 'loading'
          : latest.failed
            ? 'failed'
            : items.length
              ? 'found'
              : 'none'
  return { active, items, state }
}
