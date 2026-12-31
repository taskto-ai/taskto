import { useState } from 'react'
import { useBrand } from '../BrandLogo'
import { type Key, useT } from '../i18n'
import { FormActions, SettingsTab } from '../settings/parts'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { promptInstall, useInstall } from './install'

const STEPS: Record<'ios' | 'android' | 'desktop', Key[]> = {
  ios: ['pwa.install.ios.share', 'pwa.install.ios.add', 'pwa.install.ios.confirm'],
  android: ['pwa.install.android.menu', 'pwa.install.android.confirm'],
  desktop: ['pwa.install.desktop.menu'],
}

export function InstallPanel() {
  const t = useT()
  const { name: brand } = useBrand()
  const info = useInstall()
  const [declined, setDeclined] = useState(false)
  return (
    <SettingsTab title={t('pwa.install.title')}>
      {info.installed ? (
        <p className="settings-text">{t('pwa.install.installed', { brand })}</p>
      ) : !info.secure ? (
        <Notice tone="warning" live={false}>
          {t('pwa.install.insecure')}
        </Notice>
      ) : (
        <>
          <p className="settings-text">{t('pwa.install.intro', { brand })}</p>
          {info.canPrompt && (
            <FormActions>
              <Button variant="primary" onClick={async () => setDeclined((await promptInstall()) === 'dismissed')}>
                {t('pwa.install.button', { brand })}
              </Button>
            </FormActions>
          )}
          {(!info.canPrompt || declined) && (
            <ol className="settings-list">
              {STEPS[info.platform].map((key) => (
                <li key={key}>{t(key, { brand })}</li>
              ))}
            </ol>
          )}
          <p className="settings-muted">{t('pwa.install.offline')}</p>
        </>
      )}
    </SettingsTab>
  )
}
