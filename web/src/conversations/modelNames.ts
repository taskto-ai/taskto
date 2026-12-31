import { CLI_PRODUCTS, cliOfProvider, type ModelRef } from '../api'
import type { T } from '../i18n'

type Named = { id: string; name: string }

export const isCliDefault = (provider: string | undefined, model: string | undefined) =>
  model === 'default' && cliOfProvider(provider) !== null

export const modelName = (t: T, p: { provider: string }, m: Named) =>
  isCliDefault(p.provider, m.id) ? t('conversations.model.default') : m.name

export const cliModelName = (t: T, p: { provider: string; name: string }, m: Named) =>
  isCliDefault(p.provider, m.id)
    ? t('conversations.model.cliDefault', { provider: p.name })
    : t('conversations.model.cliOption', { provider: p.name, model: m.name })

export const providerRefName = (provider: string) => {
  const cli = cliOfProvider(provider)
  return cli ? CLI_PRODUCTS[cli] : provider
}

export const modelRefName = (t: T, model: ModelRef) => modelName(t, model, { id: model.model_id, name: model.model_id })

export const cliDefaultName = (t: T, model: ModelRef) =>
  isCliDefault(model.provider, model.model_id)
    ? t('conversations.model.cliDefault', { provider: providerRefName(model.provider) })
    : undefined

export const unavailableModel = (t: T, model: ModelRef) =>
  t('conversations.model.unavailable', {
    model: modelRefName(t, model),
    provider: providerRefName(model.provider),
  })
