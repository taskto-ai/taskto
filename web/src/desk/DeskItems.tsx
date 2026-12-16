import { useContext, useEffect, useRef, useState } from 'react'
import { ApiError, errorText, ws } from '../api'
import type { DeskEdit, DeskItems, DeskTarget } from '../api.gen'
import { appPath, parseItem } from '../apps/route'
import { chatUploads, filesFolderPath, isPersonalPath } from '../files/personalPaths'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { documentItem, PlaceContext, parseRoute, routePath, useNavigate } from '../router'
import { SessionEnded } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { IconButton } from '../ui/IconButton'
import { MenuItem } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { deskApi } from './deskApi'
import { groupsOf, type Layout } from './layout'

const endpoint = (workspace: number, desk: number) => `${ws(workspace)}/desks/${desk}/items`
async function edit(workspace: number, desk: number, body: DeskEdit) {
  await deskApi(endpoint(workspace, desk), { method: 'POST', body })
}

function report(e: unknown) {
  if (!(e instanceof SessionEnded)) toast({ tone: 'danger', message: errorText(e) })
}

export function useDeskItems(workspace: number, desk: number, layout: Layout, ready: boolean) {
  const previous = useRef(new Set<string>())
  const seeded = useRef(false)
  useEffect(() => {
    if (!desk || !ready) return
    const current = new Set<string>()
    for (const group of groupsOf(layout)) {
      const route = parseRoute(group.tabs.find((tab) => tab.id === group.active)?.path ?? '')
      if (!route?.item || route.workspace !== workspace) continue
      let target: DeskTarget
      if (route.section === 'conversations' && /^\d+$/.test(route.item)) target = { conversation: Number(route.item) }
      else if (route.section === 'apps') {
        const app = parseItem(route.item)
        if (!app) continue
        target = { space: app.space, app: app.app }
      } else continue
      const key = JSON.stringify(target)
      if (seeded.current && !previous.current.has(key) && !current.has(key))
        void edit(workspace, desk, { add: target }).catch((e) => {
          if (!(e instanceof ApiError && (e.status === 404 || e.code === 'desk_full'))) report(e)
        })
      current.add(key)
    }
    previous.current = current
    seeded.current = true
  }, [workspace, desk, layout, ready])
}

export function SaveDeskFolder({ workspace, space, folder }: { workspace: number; space: number; folder: string }) {
  const desk = useContext(PlaceContext)?.desk
  const t = useT()
  if (!desk) return null
  return (
    <MenuItem
      icon="folder"
      onSelect={() =>
        void edit(workspace, desk, { add: { space, folder } }).then(() => toast(t('desk.savedFolder')), report)
      }
    >
      {t('desk.saveFolder')}
    </MenuItem>
  )
}

const colors = ['blue', 'green', 'orange', 'red'] as const
export function DeskColor({ color }: { color?: string }) {
  const t = useT()
  const selected = colors.find((c) => c === color)
  return selected ? (
    <span className="desk-color" data-color={selected} role="img" aria-label={t(`desk.${selected}`)} />
  ) : null
}

function destination(workspace: number, v: DeskTarget, personal?: boolean) {
  if (v.conversation) return routePath({ workspace, section: 'conversations', item: String(v.conversation) })
  if (v.app && v.space) return appPath(workspace, v.space, v.app)
  if (v.folder && v.space) {
    if (personal && (isPersonalPath(v.folder) || v.folder === chatUploads)) return filesFolderPath(workspace, v.folder)
    return routePath({ workspace, section: 'knowledge', item: `folder:${documentItem(v.space, v.folder)}` })
  }
}

export function DeskItemsDialog({
  workspace,
  desk,
  close,
  leaving,
  reload,
}: {
  workspace: number
  desk: number
  close: () => void
  leaving?: () => void
  reload: () => void
}) {
  const t = useT()
  const go = useNavigate()
  const list = useLoad(() => deskApi<DeskItems>(endpoint(workspace, desk)), [workspace, desk])
  const [saving, setSaving] = useState(false)
  const save = async (body: DeskEdit) => {
    setSaving(true)
    try {
      await edit(workspace, desk, body)
      list.reload()
      reload()
    } catch (e) {
      report(e)
    } finally {
      setSaving(false)
    }
  }
  const busy = saving || list.loading
  return (
    <Dialog open onClose={close} title={t('desk.organize')}>
      {list.error && (
        <Notice tone="danger" action={<Button onClick={list.reload}>{t('app.tryAgain')}</Button>}>
          {list.error}
        </Notice>
      )}
      {list.data && !list.error && (
        <>
          <Field label={t('desk.color')}>
            <Select disabled={busy} value={list.data.color} onChange={(e) => void save({ color: e.target.value })}>
              <option value="">{t('desk.noColor')}</option>
              {colors.map((c) => (
                <option key={c} value={c}>
                  {t(`desk.${c}`)}
                </option>
              ))}
            </Select>
          </Field>
          <p>{t('desk.itemsHelp')}</p>
          <Rows label={t('desk.organize')}>
            {list.data.items.map(({ id, target, title, personal }) => {
              const path = target && destination(workspace, target, personal)
              const label =
                target?.folder || title || (target ? t('shell.sections.conversations') : t('desk.itemUnavailable'))
              const detail = target?.folder
                ? title
                : target?.app
                  ? t('shell.sections.apps')
                  : target
                    ? t('shell.sections.conversations')
                    : undefined
              return (
                <Row
                  key={id}
                  title={<bdi>{label}</bdi>}
                  detail={detail}
                  onOpen={
                    path
                      ? () => {
                          close()
                          leaving?.()
                          go(path)
                        }
                      : undefined
                  }
                  actions={
                    <IconButton
                      disabled={busy}
                      icon="close"
                      label={t('desk.removeItem', { name: label })}
                      onClick={() => void save({ remove: id })}
                    />
                  }
                />
              )
            })}
          </Rows>
        </>
      )}
    </Dialog>
  )
}
