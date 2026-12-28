import type { Doc } from '../api'
import { useT } from '../i18n'
import { docLabel, docName, useDocs } from '../knowledge/docs'
import { LinkPicker, matchesWords } from './LinkPicker'

export function matchDocs(docs: Doc[], linked: string[], query: string): string[] {
  return docs
    .map((d) => d.path)
    .filter((p) => !linked.includes(p) && matchesWords(p, query))
    .sort((a, b) => a.localeCompare(b))
}

const folderOf = (path: string) => path.slice(0, Math.max(0, path.lastIndexOf('/')))

export function DocumentPicker({
  base,
  linked,
  busy,
  open,
  onOpen,
  onPick,
}: {
  base: string
  linked: string[]
  busy: boolean
  open: boolean
  onOpen: (open: boolean) => void
  onPick: (path: string) => Promise<boolean>
}) {
  const t = useT()
  const docs = useDocs(open ? base : null)
  return (
    <LinkPicker
      words={{
        opener: t('boards.linkDocumentOpen'),
        legend: t('boards.linkDocument'),
        find: t('boards.findDocument'),
        placeholder: t('boards.findDocumentPlaceholder'),
        empty: t('boards.noDocumentsInSpace'),
        noMatch: t('boards.noDocumentMatches'),
        matches: (count) => t('boards.documentMatches', { count }),
      }}
      open={open}
      onOpen={onOpen}
      linked={linked.length > 0}
      busy={busy}
      loaded={docs.data !== undefined}
      isEmpty={docs.data?.length === 0}
      error={docs.error}
      onRetry={docs.reload}
      search={(query) =>
        matchDocs(docs.data ?? [], linked, query).map((path) => ({
          id: path,
          name: docName(path),
          hint: folderOf(path) || undefined,
          label: t('boards.linkNamed', { name: docLabel(path) }),
        }))
      }
      onPick={onPick}
    />
  )
}
