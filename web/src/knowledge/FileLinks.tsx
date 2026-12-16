import { useT } from '../i18n'
import { useOpenInTab } from '../router'
import { MenuItem } from '../ui/Menu'
import { toast } from '../ui/Toast'
export function FileLinks({ path, route }: { path: string; route: string }) {
  const t = useT()
  const inTab = useOpenInTab()
  const copy = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      toast(t('common.copied'))
    } catch {
      toast({ tone: 'danger', message: t('knowledge.tree.copyFailed') })
    }
  }
  return (
    <>
      <MenuItem icon="browser" onSelect={() => inTab(route)}>
        {t('knowledge.tree.openTab')}
      </MenuItem>
      <MenuItem icon="copy" onSelect={() => void copy(path)}>
        {t('knowledge.tree.copyPath')}
      </MenuItem>
      <MenuItem icon="copy" onSelect={() => void copy(new URL(route, window.location.origin).href)}>
        {t('knowledge.share.copy')}
      </MenuItem>
    </>
  )
}
