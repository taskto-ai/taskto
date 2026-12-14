import { ws } from '../api'
import { FirstMessage } from '../conversations/FirstMessage'
import { useT } from '../i18n'

export function HomeComposer({ workspace }: { workspace: number }) {
  const t = useT()
  return (
    <FirstMessage
      workspace={workspace}
      base={`${ws(workspace)}/home`}
      className="ui-home-composer"
      heading={t('home.startChat')}
    />
  )
}
