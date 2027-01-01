import { api, ws } from '../api'
import type { KnowledgeRecentFile, RecentFileList } from '../api.gen'
import { useT } from '../i18n'
import { docIcon, docLabel, docName } from '../knowledge/docs'
import { readViewed } from '../knowledge/viewed'
import { type Loaded, useLoad } from '../load'
import { documentItem, routePath } from '../router'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { ShortDate } from './greeting'
import { HomeCard, HomeCardLink, RowsSkeleton } from './HomeCard'

export const HOME_FILES = 3

export function lastUsed(workspace: number, files: KnowledgeRecentFile[]): KnowledgeRecentFile[] {
  const viewed = new Map(
    [...new Set(files.map((file) => file.space_id))].flatMap((space) =>
      readViewed(workspace, space).map(({ path, time }) => [documentItem(space, path), time] as const),
    ),
  )
  return files
    .map((file) => {
      const seen = viewed.get(documentItem(file.space_id, file.path))
      return seen && Date.parse(seen) > Date.parse(file.time) ? { ...file, time: seen } : file
    })
    .sort((a, b) => Date.parse(b.time) - Date.parse(a.time))
    .slice(0, HOME_FILES)
}

export function useHomeFiles(workspace: number): Loaded<KnowledgeRecentFile[]> {
  return useLoad(
    () => api<RecentFileList>(`${ws(workspace)}/recent-files`).then(({ files }) => lastUsed(workspace, files)),
    [workspace],
  )
}

export function HomeFiles({ workspace, files }: { workspace: number; files: Loaded<KnowledgeRecentFile[]> }) {
  const t = useT()
  const shown = files.data
  return (
    <HomeCard
      title={t('home.recentFiles')}
      className="ui-home-recent"
      busy={files.loading}
      action={<HomeCardLink href={routePath({ workspace, section: 'knowledge' })}>{t('home.allFiles')}</HomeCardLink>}
    >
      {files.error && <Notice tone="danger">{files.error}</Notice>}
      {!shown && !files.error && <RowsSkeleton widths={['60%', '50%', '40%']} />}
      {shown?.length === 0 && <p className="ui-home-quiet">{t('home.noRecentFiles')}</p>}
      {Boolean(shown?.length) && (
        <Rows label={t('home.recentFiles')}>
          {shown?.map((file) => (
            <Row
              key={documentItem(file.space_id, file.path)}
              href={routePath({ workspace, section: 'knowledge', item: documentItem(file.space_id, file.path) })}
              leading={<Icon name={docIcon(file.path)} size={18} />}
              title={<bdi title={docLabel(file.path)}>{docName(file.path)}</bdi>}
              status={
                <span className="ui-home-file-status">
                  {file.space_kind === 'shared' && <bdi className="ui-home-file-space">{file.space_name}</bdi>}
                  <ShortDate at={file.time} />
                </span>
              }
            />
          ))}
        </Rows>
      )}
    </HomeCard>
  )
}
