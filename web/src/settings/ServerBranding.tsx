import { useState } from 'react'
import { api, serverSettingsPath } from '../api'
import type { Branding } from '../api.gen'
import { defaultBrand, useBrandSettings } from '../BrandLogo'
import { useT } from '../i18n'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { FileDrop } from '../ui/FileDrop'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Alert, FormActions, Section, useAction } from './parts'

function encodeIcon(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result).split(',')[1])
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(file)
  })
}

export function ServerBranding({ workspace, locked }: { workspace: number; locked: boolean }) {
  const t = useT()
  const settings = useBrandSettings()
  const action = useAction()
  const [name, setName] = useState<string>()
  const [icon, setIcon] = useState<File | null>()
  const [saved, setSaved] = useState(false)
  if (!settings) return null
  const { brand, setBrand, error, retry } = settings
  const current = brand.name === defaultBrand.name ? '' : brand.name
  const changed = (name ?? current) !== current || icon !== undefined
  const invalid = icon && (!icon.size || icon.size > 1024 * 1024)
  const disabled = locked || action.busy
  const save = (reset: boolean) => {
    const mine = sameLogin()
    setSaved(false)
    void action.run(async () => {
      const value = !reset && icon ? await encodeIcon(icon) : icon === null ? '' : undefined
      if (!mine()) return
      const answer = await api<Branding>(`${serverSettingsPath(workspace)}/branding`, {
        method: reset ? 'DELETE' : 'PATCH',
        body: reset ? {} : { name: name === current ? undefined : name, icon: value },
      })
      setBrand(answer)
      setName(undefined)
      setIcon(undefined)
      setSaved(true)
    })
  }

  return (
    <Section title={t('settings.server.branding.title')} help={t('settings.server.branding.help')}>
      {error ? (
        <>
          <Alert error={error} />
          <Button onClick={retry}>{t('app.tryAgain')}</Button>
        </>
      ) : (
        <Panel padded>
          <form
            className="settings-form"
            onSubmit={(event) => {
              event.preventDefault()
              if (changed && !disabled && !invalid) save(false)
            }}
          >
            <Field label={t('settings.server.branding.name')} hint={t('settings.server.branding.nameHint')}>
              <Input
                value={name ?? current}
                placeholder={defaultBrand.name}
                disabled={disabled}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field
              label={t('settings.server.branding.icon')}
              error={invalid ? t('errors.brand_icon_invalid') : undefined}
            >
              <FileDrop
                accept="image/png"
                hint={t('settings.server.branding.iconHint')}
                disabled={disabled}
                files={icon ? [icon] : []}
                onFiles={(files) => setIcon(files[0])}
              />
            </Field>
            {(brand.icon_url || icon) && (
              <FormActions>
                {brand.icon_url && icon !== null && (
                  <img src={brand.icon_url} width={32} height={32} alt={t('settings.server.branding.current')} />
                )}
                <Button size="sm" disabled={disabled} onClick={() => setIcon(icon === undefined ? null : undefined)}>
                  {t(icon === undefined ? 'settings.server.branding.remove' : 'settings.server.branding.undo')}
                </Button>
              </FormActions>
            )}
            <Alert error={action.error} />
            {saved && !changed && <Notice tone="success">{t('settings.server.saved')}</Notice>}
            <FormActions>
              <Button type="submit" variant="primary" disabled={disabled || !changed || !!invalid}>
                {t('settings.actions.save')}
              </Button>
              <Button disabled={disabled || (!current && !brand.icon_url)} onClick={() => save(true)}>
                {t('settings.server.branding.reset')}
              </Button>
            </FormActions>
          </form>
        </Panel>
      )}
    </Section>
  )
}
