import type { ContractField, IntegrationContract } from '../api'
import { byPlace } from '../byPlace'
import { type Format, has, type Key, useFormat, useT } from '../i18n'
import { Disclosure } from '../ui/Disclosure'
import { calculationText } from './calculationText'
import { ruleText, valueText } from './effectLines'
import './Integrations.css'

type Translate = ReturnType<typeof useT>

const quoted = (t: Translate, name: string) => t('apps.integrations.contract.field', { name })

function word(t: Translate, group: string, code: string): string {
  const key = `apps.integrations.contract.${group}.${code}`
  return has(key) ? t(key as Key) : code
}

function setLine(t: Translate, f: Format, set: IntegrationContract['handlers'][number]['sets'][number]): string {
  const field = quoted(t, set.field)
  return set.from
    ? t('apps.integrations.contract.setFrom', { field, source: word(t, 'source', set.from) })
    : t('apps.integrations.contract.setValue', { field, value: valueText(set.value, f) })
}

function fieldRules(t: Translate, f: Format, field: ContractField): string[] {
  const typeKey = `apps.fieldType.${field.type}`
  const rules = [has(typeKey) ? t(typeKey as Key) : field.type]
  if (field.calculation)
    rules.push(
      t('apps.integrations.contract.constraint.calculated', {
        rule: calculationText(field.calculation, t, (name) => quoted(t, name)),
      }),
    )
  else if (field.required) rules.push(t('apps.integrations.contract.constraint.required'))
  else if (field.required_when)
    rules.push(t('apps.integrations.contract.constraint.requiredWhen', { rule: ruleText(field.required_when, f) }))
  else rules.push(t('apps.integrations.contract.constraint.optional'))
  if (field.max_length) rules.push(t('apps.integrations.contract.constraint.maxLength', { count: field.max_length }))
  if (field.min !== undefined)
    rules.push(t('apps.integrations.contract.constraint.min', { value: f.number(field.min) }))
  if (field.max !== undefined)
    rules.push(t('apps.integrations.contract.constraint.max', { value: f.number(field.max) }))
  if (field.options && field.options.length > 0)
    rules.push(
      t('apps.integrations.contract.constraint.options', {
        options: f.list(field.options.map((o) => quoted(t, o))),
      }),
    )
  if (field.format) rules.push(t('apps.integrations.contract.constraint.format', { format: field.format }))
  if (field.editable) rules.push(t('apps.integrations.contract.constraint.editable'))
  if (field.max_files) rules.push(t('apps.integrations.contract.constraint.maxFiles', { count: field.max_files }))
  if (field.max_bytes)
    rules.push(t('apps.integrations.contract.constraint.maxBytes', { size: f.number(field.max_bytes) }))
  return rules
}

function messageSource(t: Translate, from: string): string {
  const key = `apps.integrations.contract.messages.source.${from}`
  return has(key) ? t(key as Key) : from
}

export function ContractSummary({ contract }: { contract: IntegrationContract }) {
  const t = useT()
  const f = useFormat()
  if (contract.kind === 'messages') {
    const sets = (contract.handlers ?? []).flatMap((h) => h.sets)
    const fills = sets.map((set) =>
      set.from
        ? t('apps.integrations.contract.messages.fill', {
            field: quoted(t, set.field),
            source: messageSource(t, set.from),
          })
        : t('apps.integrations.contract.messages.value', {
            field: quoted(t, set.field),
            value: valueText(set.value, f),
          }),
    )
    return (
      <div className="apps-contract">
        <p>{t('apps.integrations.contract.messages.overview')}</p>
        {(contract.messages ?? []).length > 0 && <p>{t('apps.integrations.contract.messages.overviewReply')}</p>}
        <p>{t('apps.integrations.contract.messages.readers')}</p>
        <p>{t('apps.integrations.contract.messages.sharedMailbox')}</p>
        <p>{t('apps.integrations.contract.messages.intro', { fields: f.list(fills) })}</p>
        {(contract.only_if ?? []).map((gate) => (
          <p key={gate.event}>
            {t('apps.integrations.contract.messages.receiveWhen', { event: gate.event, rule: ruleText(gate.rule, f) })}
          </p>
        ))}
        {(contract.truncates ?? []).map((cut) => (
          <p key={cut.field}>
            {t('apps.integrations.contract.messages.cut', {
              field: quoted(t, cut.field),
              count: cut.max_length,
            })}
          </p>
        ))}
        {(contract.messages ?? []).length > 0 && <p>{t('apps.integrations.contract.messages.replyIntro')}</p>}
        {(contract.messages ?? []).length > 0 && (
          <ul className="apps-contract-list">
            {byPlace(contract.messages ?? []).map(({ key, item: m }) => {
              const kindKey = `apps.integrations.contract.actionKind.${m.action_kind}`
              const reply = t('apps.integrations.contract.messages.reply', {
                action: quoted(t, m.action),
                kind: has(kindKey) ? t(kindKey as Key) : m.action_kind,
                text: quoted(t, m.text_field),
                max: m.max_length,
                to: quoted(t, m.to_field),
                channel: quoted(t, m.channel_field),
              })
              const sent = m.sent_at_field
                ? t('apps.integrations.contract.messages.replySent', { reply, sent: quoted(t, m.sent_at_field) })
                : reply
              return (
                <li key={`${m.action}-${m.text_field}-${key}`}>
                  {m.when ? t('apps.integrations.contract.linkWhen', { link: sent, rule: ruleText(m.when, f) }) : sent}
                </li>
              )
            })}
          </ul>
        )}
        <Disclosure look="text" summary={t('apps.integrations.contract.details')}>
          <div className="apps-contract">
            {byPlace(contract.messages ?? []).map(({ key, item: m }) => {
              const channel = (contract.fields ?? []).find((field) => field.name === m.channel_field)
              return (
                <p key={`channels-${m.action}-${m.text_field}-${key}`}>
                  {channel?.type === 'choice' && (channel.options ?? []).length > 0
                    ? t('apps.integrations.contract.messages.replyChannelsChoice', {
                        field: quoted(t, m.channel_field),
                        channels: f.list((channel.options ?? []).map((option) => quoted(t, option))),
                      })
                    : t('apps.integrations.contract.messages.replyChannelsText', { field: quoted(t, m.channel_field) })}
                </p>
              )
            })}
            {(contract.messages ?? []).length > 0 && <p>{t('apps.integrations.contract.messages.replyLimits')}</p>}
            {(contract.messages ?? []).length > 0 && <p>{t('apps.integrations.contract.messages.replyInstagram')}</p>}
            {(contract.messages ?? []).length > 0 && <p>{t('apps.integrations.contract.messages.replyEmail')}</p>}
            {(contract.fields ?? []).length > 0 && <p>{t('apps.integrations.contract.fieldsIntro')}</p>}
            <ul className="apps-contract-list">
              {(contract.fields ?? []).map((field) => (
                <li key={field.name}>
                  {t('apps.integrations.contract.fieldLine', {
                    field: quoted(t, field.name),
                    rules: f.list(fieldRules(t, f, field), 'unit'),
                  })}
                </li>
              ))}
            </ul>
            <p className="apps-contract-note">{t('apps.integrations.contract.limits')}</p>
          </div>
        </Disclosure>
      </div>
    )
  }
  const links = contract.links ?? []
  const handlers = contract.handlers ?? []
  const fields = contract.fields ?? []
  return (
    <div className="apps-contract">
      {links.length > 0 && <p>{t('apps.integrations.contract.paymentOverview')}</p>}
      {handlers.length > 0 && <p>{t('apps.integrations.contract.paymentUpdates')}</p>}
      {contract.sends.length > 0 && (
        <p>
          {t('apps.integrations.contract.sends', {
            service: word(t, 'service', contract.kind),
            fields: f.list(contract.sends.map((n) => quoted(t, n))),
          })}
        </p>
      )}
      {links.length > 0 && (
        <ul className="apps-contract-list">
          {byPlace(links).map(({ key, item: link }) => {
            const currency = link.currency
              ? link.currency
              : t('apps.integrations.contract.linkCurrencyField', {
                  field: quoted(t, link.currency_field ?? ''),
                  options: f.list(link.currency_options ?? []),
                })
            const kindKey = `apps.integrations.contract.actionKind.${link.action_kind}`
            const asks = t('apps.integrations.contract.link', {
              action: quoted(t, link.action),
              kind: has(kindKey) ? t(kindKey as Key) : link.action_kind,
              amount: quoted(t, link.amount_field),
              currency,
              url: quoted(t, link.url_field),
              id: quoted(t, link.id_field),
            })
            const named = [
              ...link.describes.map((n) => quoted(t, n)),
              ...(link.describes_id ? [t('apps.integrations.contract.recordNumber')] : []),
            ]
            const text = link.when
              ? t('apps.integrations.contract.linkWhen', { link: asks, rule: ruleText(link.when, f) })
              : asks
            return (
              <li key={`${link.action}-${link.amount_field}-${link.url_field}-${key}`}>
                {named.length > 0
                  ? `${text} ${t('apps.integrations.contract.describes', { what: f.list(named) })}`
                  : text}
              </li>
            )
          })}
        </ul>
      )}
      {handlers.length > 0 && <p>{t('apps.integrations.contract.handlersIntro')}</p>}
      {handlers.length > 0 && (
        <ul className="apps-contract-list">
          {handlers.map((h) => {
            const gate = (contract.only_if ?? []).find((r) => r.event === h.event)
            const event = word(t, 'events', h.event)
            return (
              <li key={h.event}>
                {gate
                  ? t('apps.integrations.contract.eventWhen', { event, rule: ruleText(gate.rule, f) })
                  : t('apps.integrations.contract.event', { event })}
                <ul className="apps-contract-list">
                  {h.sets.map((set) => (
                    <li key={set.field}>{setLine(t, f, set)}</li>
                  ))}
                </ul>
              </li>
            )
          })}
        </ul>
      )}
      <Disclosure look="text" summary={t('apps.integrations.contract.details')}>
        <div className="apps-contract">
          {fields.length > 0 && <p>{t('apps.integrations.contract.fieldsIntro')}</p>}
          {fields.length > 0 && (
            <ul className="apps-contract-list">
              {fields.map((field) => (
                <li key={field.name}>
                  {t('apps.integrations.contract.fieldLine', {
                    field: quoted(t, field.name),
                    rules: f.list(fieldRules(t, f, field), 'unit'),
                  })}
                </li>
              ))}
            </ul>
          )}
          <p className="apps-contract-note">{t('apps.integrations.contract.limits')}</p>
        </div>
      </Disclosure>
    </div>
  )
}
