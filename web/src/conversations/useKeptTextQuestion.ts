import { ApiError } from '../api'
import { useT } from '../i18n'
import { useConfirm } from '../ui/ConfirmDialog'

export function useKeptTextQuestion() {
  const t = useT()
  const [dialog, confirm] = useConfirm()
  const asking = async <T>(send: (accepted: { accept_computer?: true }) => Promise<T>): Promise<T | null> => {
    try {
      return await send({})
    } catch (e) {
      if (!(e instanceof ApiError && e.code === 'computer_model_kept_text')) throw e
    }
    const yes = await confirm({
      title: t('conversations.model.keptText.title'),
      body: t('conversations.model.keptText.body'),
      confirmLabel: t('conversations.model.keptText.confirm'),
    })
    return yes ? send({ accept_computer: true }) : null
  }
  return { dialog, asking }
}
