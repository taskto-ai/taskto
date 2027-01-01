import { type FormEvent, useCallback, useEffect, useEffectEvent, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  ApiError,
  type DeskList,
  type DeskOrder,
  type Desk as DeskReply,
  type DeskSummary,
  errorText,
  type NewDesk,
} from '../api'
import { useT } from '../i18n'
import { beforeLeaving } from '../router'
import { SessionEnded, sameLogin, sameSession } from '../session'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { Input } from '../ui/Input'
import { modalOpen } from '../ui/layers'
import { Menu, MenuButton, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { toast } from '../ui/Toast'
import { Tooltip } from '../ui/Tooltip'
import { DeskColor, DeskItemsDialog } from './DeskItems'
import { DeskExplanation } from './DeskTip'
import { deskApi, failure } from './deskApi'
import type { Layout } from './layout'

export const MAX_NAME = 60

type Dialogs = 'items' | 'new' | 'saveAs' | 'rename' | 'delete' | 'reorder' | null

export type SwitcherArgs = {
  workspace: number
  desk: number
  name: string
  copy: () => Layout
  rename: (name: string) => Promise<DeskReply>
  choose: (id: number) => void
  leaving?: () => void
}

export type Switcher = ReturnType<typeof useDeskSwitcher>

export function useDeskSwitcher({ workspace, desk, name, copy, rename, choose, leaving }: SwitcherArgs) {
  const [same] = useState(sameSession)
  const alive = useRef(false)
  const loading = useRef(false)
  const queued = useRef<(() => boolean) | null>(null)
  const renames = useRef(0)
  const dialogs = useRef(0)
  const [list, setList] = useState<DeskSummary[] | null>(null)
  const current = useRef(name)
  current.current = name
  const [remote, setRemote] = useState<{ from: string; value: string } | null>(null)
  const [dialog, showDialog] = useState<Dialogs>(null)
  const setDialog = (next: Dialogs) => {
    dialogs.current += 1
    showDialog(next)
  }
  const base = `/api/workspaces/${workspace}/desks`

  const live = useCallback(() => alive.current && same(), [same])

  const reloadRef = useRef<() => void>(() => {})
  const reload = useCallback(() => {
    if (loading.current) {
      queued.current = sameLogin()
      return
    }
    queued.current = null
    loading.current = true
    const asked = renames.current
    deskApi<DeskList>(base)
      .then((reply) => {
        if (!live() || renames.current !== asked) return
        setList(reply.desks)
        const entry = desk === 0 ? undefined : reply.desks.find((d) => d.id === desk)?.name
        if (entry === undefined) return
        setRemote(entry === current.current ? null : { from: current.current, value: entry })
      })
      .catch(() => {})
      .finally(() => {
        loading.current = false
        if (queued.current?.() && alive.current) reloadRef.current()
      })
  }, [base, desk, live])
  reloadRef.current = reload

  useEffect(() => {
    alive.current = true
    reload()
    return () => {
      alive.current = false
    }
  }, [reload])

  const started = () => {
    const mine = sameLogin()
    return () => live() && mine()
  }
  const leave = (ok: () => boolean, go: () => void) => {
    leaving?.()
    beforeLeaving(() => ok() && go())
  }
  const open = (id: number) => leave(started(), () => choose(id))
  const switchByKey = useEffectEvent(open)
  useEffect(() => {
    if (!list || list.length < 2) return
    const cycle = (e: KeyboardEvent) => {
      if (
        e.defaultPrevented ||
        e.repeat ||
        e.isComposing ||
        !e.altKey ||
        !e.shiftKey ||
        e.ctrlKey ||
        e.metaKey ||
        modalOpen()
      )
        return
      if (e.key !== 'PageUp' && e.key !== 'PageDown') return
      if (e.target instanceof Element && e.target.closest('input,textarea,select,[contenteditable], [role="menu"]'))
        return
      const at = list.findIndex((d) => (d.name === '' ? desk === 0 : d.id === desk))
      if (at < 0) return
      const next = list[(at + (e.key === 'PageUp' ? -1 : 1) + list.length) % list.length]
      e.preventDefault()
      switchByKey(next.name === '' ? 0 : next.id)
    }
    document.addEventListener('keydown', cycle)
    return () => document.removeEventListener('keydown', cycle)
  }, [desk, list])
  const close = () => setDialog(null)

  const created = (body: NewDesk, begin: () => void): Promise<string | null> =>
    new Promise((resolve) => {
      const shown = dialogs.current
      const mine = started()
      const ok = () => mine() && dialogs.current === shown
      leave(ok, async () => {
        begin()
        try {
          const made = await deskApi<DeskReply>(base, { method: 'POST', body })
          if (live()) {
            setDialog(null)
            reload()
            choose(made.id)
          }
          resolve(null)
        } catch (e) {
          resolve(failure(e, live(), errorText))
        }
      })
    })

  const renamed = async (next: string, begin: () => void): Promise<string | null> => {
    begin()
    try {
      const saved = await rename(next)
      if (!live()) return null
      current.current = saved.name
      renames.current += 1
      setRemote(null)
      setDialog(null)
      reload()
      return null
    } catch (e) {
      return failure(e, live(), errorText)
    }
  }

  const remove = () => {
    setDialog(null)
    const ok = started()
    leave(ok, async () => {
      try {
        await deskApi(`${base}/${desk}`, { method: 'DELETE' })
      } catch (e) {
        if (!(e instanceof ApiError && e.status === 404)) {
          if (live() && !(e instanceof SessionEnded)) toast({ tone: 'danger', message: errorText(e) })
          return
        }
      }
      leave(ok, () => choose(0))
    })
  }

  const saveOrder = async (ids: number[]): Promise<string | null> => {
    try {
      await deskApi<DeskList>(`${base}/order`, { method: 'PUT', body: { ids } satisfies DeskOrder })
      if (!live()) return null
      setDialog(null)
      reload()
      return null
    } catch (e) {
      if (!live() || e instanceof SessionEnded) return null
      reload()
      return errorText(e)
    }
  }

  const shown = remote && remote.from === name ? remote.value : name

  return {
    workspace,
    leaving,
    desk,
    name: shown,
    copy,
    list,
    dialog,
    setDialog,
    reload,
    open,
    close,
    created,
    renamed,
    remove,
    saveOrder,
  }
}

export type TabActions = {
  browser: () => void
  newTab: () => void
  split: (axis: 'row' | 'column') => void
}

export function DeskMenu({
  switcher,
  tabs,
  browser = tabs?.browser,
  narrow = false,
}: {
  switcher: Switcher
  tabs?: TabActions
  browser?: () => void
  narrow?: boolean
}) {
  const t = useT()
  const { desk, name, list, setDialog, reload, open } = switcher
  const isMain = name === ''
  const label = isMain ? t('desk.main') : name
  const named = (list ?? []).filter((d) => d.name !== '')
  const entries: DeskSummary[] = list ?? [{ id: desk, name, updated_at: '' }]

  return (
    <span className="desk-menu" onPointerDownCapture={reload} onFocusCapture={reload}>
      <Menu align="start">
        <Tooltip
          side={tabs ? 'inline-end' : 'block'}
          content={
            <>
              {tabs && (
                <bdi className="desk-menu-tip-name" aria-hidden="true">
                  {label}
                </bdi>
              )}
              {t('desk.description')}
            </>
          }
        >
          <MenuButton
            label={t('desk.switch')}
            icon="chevron-updown"
            size="sm"
            mark={<Icon name="browser" size={18} className="desk-menu-mark" />}
          >
            <span dir="auto" title={label}>
              <DeskColor color={entries.find((d) => d.id === desk)?.color} />
              {label}
            </span>
          </MenuButton>
        </Tooltip>
        <MenuList label={t('desk.list')}>
          {entries.map((d) => {
            const main = d.name === ''
            return (
              <MenuItem
                key={d.id}
                checked={main ? isMain : d.id === desk}
                onSelect={() => !(main ? isMain : d.id === desk) && open(main ? 0 : d.id)}
              >
                <span dir="auto">
                  <DeskColor color={d.color} />
                  {main ? t('desk.main') : d.name}
                </span>
              </MenuItem>
            )
          })}
          <MenuSeparator />
          {!isMain && (
            <MenuItem icon="folder" onSelect={() => setDialog('items')}>
              {t('desk.organize')}
            </MenuItem>
          )}
          <MenuItem icon="plus" onSelect={() => setDialog('new')}>
            {t('desk.new')}
          </MenuItem>
          <MenuItem icon="copy" onSelect={() => setDialog('saveAs')}>
            {t('desk.saveAs')}
          </MenuItem>
          <MenuItem icon="edit" disabled={isMain} onSelect={() => setDialog('rename')}>
            {t('desk.rename')}
          </MenuItem>
          <MenuItem icon="chevron-updown" disabled={named.length < 2} onSelect={() => setDialog('reorder')}>
            {t('desk.reorder')}
          </MenuItem>
          {tabs && (
            <>
              <MenuSeparator />
              <MenuItem icon="plus" onSelect={tabs.newTab}>
                {t('desk.newTab')}
              </MenuItem>
              <MenuItem icon="split" onSelect={() => tabs.split('row')}>
                {t('desk.splitSide')}
              </MenuItem>
              <MenuItem icon="rows" onSelect={() => tabs.split('column')}>
                {t('desk.splitBelow')}
              </MenuItem>
            </>
          )}
          {browser && (
            <MenuItem icon="browser" onSelect={browser}>
              {t('desk.browserTab')}
            </MenuItem>
          )}
          <MenuSeparator />
          <MenuItem icon="trash" tone="danger" disabled={isMain} onSelect={() => setDialog('delete')}>
            {t('desk.delete')}
          </MenuItem>
          <MenuSeparator />
          <div role="presentation" className="desk-menu-help">
            <DeskExplanation narrow={narrow} />
            {!narrow && named.length > 0 && <> {t('desk.quickSwitch')}</>}
          </div>
        </MenuList>
      </Menu>
    </span>
  )
}

export function DeskMenuPlaceholder({ main }: { main: boolean }) {
  const t = useT()
  return (
    <span className="desk-menu">
      <Menu align="start">
        <MenuButton
          label={t('desk.switch')}
          icon="chevron-updown"
          size="sm"
          disabled
          mark={<Icon name="browser" size={18} className="desk-menu-mark" />}
        >
          {main ? <span>{t('desk.main')}</span> : <Skeleton width="8rem" />}
        </MenuButton>
      </Menu>
    </span>
  )
}

export function DeskDialogs({ switcher }: { switcher: Switcher }) {
  const t = useT()
  const { name, copy, list, dialog, close, created, renamed, remove, saveOrder } = switcher
  const named = (list ?? []).filter((d) => d.name !== '')
  return (
    <>
      {dialog === 'items' && <DeskItemsDialog {...switcher} />}
      {dialog === 'new' && (
        <NameDialog
          title={t('desk.newTitle')}
          initial=""
          submitLabel={t('desk.create')}
          onClose={close}
          onSubmit={(next, begin) => created({ name: next }, begin)}
        />
      )}
      {dialog === 'saveAs' && (
        <NameDialog
          title={t('desk.saveAsTitle')}
          initial=""
          submitLabel={t('desk.create')}
          onClose={close}
          onSubmit={(next, begin) => created({ name: next, layout: copy() }, begin)}
        />
      )}
      {dialog === 'rename' && (
        <NameDialog
          title={t('desk.renameNamed', { name })}
          initial={name}
          submitLabel={t('desk.saveName')}
          onClose={close}
          onSubmit={renamed}
        />
      )}
      <ConfirmDialog
        open={dialog === 'delete'}
        title={t('desk.deleteQuestion', { name })}
        confirmLabel={t('desk.delete')}
        tone="danger"
        onConfirm={remove}
        onCancel={close}
      >
        {t('desk.deleteBody')}
      </ConfirmDialog>
      {dialog === 'reorder' && <OrderDialog desks={named} onClose={close} onSave={saveOrder} />}
    </>
  )
}

export function DeskControls({
  target,
  tabs,
  ...args
}: SwitcherArgs & { target: HTMLElement | null; tabs?: TabActions }) {
  const switcher = useDeskSwitcher(args)
  return (
    <>
      {target && createPortal(<DeskMenu switcher={switcher} tabs={tabs} />, target)}
      <DeskDialogs switcher={switcher} />
    </>
  )
}

function NameDialog({
  title,
  initial,
  submitLabel,
  onClose,
  onSubmit,
}: {
  title: string
  initial: string
  submitLabel: string
  onClose: () => void
  onSubmit: (name: string, begin: () => void) => Promise<string | null>
}) {
  const t = useT()
  const formId = useId()
  const [value, setValue] = useState(initial)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy || !value.trim()) return
    setError(null)
    const failed = await onSubmit(value, () => setBusy(true))
    if (!mounted.current) return
    setBusy(false)
    setError(failed)
  }
  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      title={title}
      size="sm"
      actions={
        <>
          <Button disabled={busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button variant="primary" type="submit" form={formId} loading={busy} disabled={!value.trim()}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form id={formId} className="desk-name-form" onSubmit={submit}>
        <Field label={t('desk.name')}>
          <Input
            value={value}
            onChange={(e) => setValue(e.target.value)}
            maxLength={MAX_NAME}
            required
            dir="auto"
            data-autofocus
          />
        </Field>
        {error && <Notice tone="danger">{error}</Notice>}
      </form>
    </Dialog>
  )
}

function OrderDialog({
  desks,
  onClose,
  onSave,
}: {
  desks: DeskSummary[]
  onClose: () => void
  onSave: (ids: number[]) => Promise<string | null>
}) {
  const t = useT()
  const [items, setItems] = useState(desks)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  const move = (at: number, by: number) =>
    setItems((all) => {
      const next = [...all]
      const [picked] = next.splice(at, 1)
      next.splice(at + by, 0, picked)
      return next
    })
  const save = async () => {
    if (busy) return
    setBusy(true)
    setError(null)
    const failed = await onSave(items.map((d) => d.id))
    if (!mounted.current) return
    setBusy(false)
    setError(failed)
  }
  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      title={t('desk.reorderNamed')}
      size="sm"
      actions={
        <>
          <Button disabled={busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button variant="primary" loading={busy} onClick={save}>
            {t('desk.saveName')}
          </Button>
        </>
      }
    >
      <ol className="desk-order">
        {items.map((d, i) => (
          <li key={d.id} className="desk-order-item">
            <span className="desk-order-name" dir="auto">
              {d.name}
            </span>
            <IconButton
              icon="up"
              size="sm"
              label={t('desk.moveUp', { name: d.name })}
              disabled={busy || i === 0}
              onClick={() => move(i, -1)}
            />
            <IconButton
              icon="down"
              size="sm"
              label={t('desk.moveDown', { name: d.name })}
              disabled={busy || i === items.length - 1}
              onClick={() => move(i, 1)}
            />
          </li>
        ))}
      </ol>
      {error && <Notice tone="danger">{error}</Notice>}
    </Dialog>
  )
}
