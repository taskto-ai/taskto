import { createComponentImplementation, useSignalValue } from '@a2ui/react/v0_9'
import type { SurfaceModel } from '@a2ui/web_core/v0_9'
import { basicCatalog } from '@a2ui/web_core/v0_9'
import { z } from 'zod'
import { useFormat, useT } from '../i18n'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { type Calculated, type Calculation, calculate } from './calculations'
import './CalculatedField.css'

export const CALCULATED_FIELD = 'CalculatedField'

const FIELDS_KEY = '/_fields'
const BOUND = /^\/(?:draft|record)\/([^/]+)$/

type FieldsModel = Record<string, { calculation?: Calculation } | undefined>
type Model = SurfaceModel<never>['dataModel']

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

function calculatedIn(model: unknown): Calculated[] {
  if (!isObject(model)) return []
  return Object.entries(model as FieldsModel).flatMap(([name, field]) =>
    field?.calculation ? [{ name, calculation: field.calculation }] : [],
  )
}

export function keepCalculated(model: Model): () => void {
  const settle = (source: string) => {
    const fields = calculatedIn(model.get(FIELDS_KEY))
    const row = model.get(source)
    if (fields.length === 0 || !isObject(row)) return
    const { values } = calculate(fields, row)
    for (const { name } of fields) {
      if (row[name] !== values.get(name)) model.set(`${source}/${name}`, values.get(name))
    }
  }
  const watched = ['/draft', '/record'].map((source) => {
    settle(source)
    return model.subscribe(source, () => settle(source))
  })
  return () => {
    for (const w of watched) w.unsubscribe()
  }
}

function fieldsSent(messages: unknown[]): unknown {
  for (const m of messages) {
    const update = (m as { updateDataModel?: { path?: string; value?: unknown } } | null)?.updateDataModel
    if (update?.path === FIELDS_KEY) return update.value
    if (update?.path === '/' && isObject(update.value)) return update.value._fields
  }
  return undefined
}

export function markCalculated(messages: unknown[], current: unknown): unknown[] {
  if (!Array.isArray(messages)) return messages
  const names = new Set(calculatedIn(fieldsSent(messages) ?? current).map((f) => f.name))
  if (names.size === 0) return messages
  const mark = (component: unknown) => {
    if (!isObject(component) || component.component !== 'TextField') return component
    const path = isObject(component.value) ? component.value.path : undefined
    const name = typeof path === 'string' ? BOUND.exec(path)?.[1] : undefined
    return name !== undefined && names.has(name) ? { ...component, component: CALCULATED_FIELD } : component
  }
  return messages.map((m) => {
    const update = (m as { updateComponents?: { components?: unknown } } | null)?.updateComponents
    if (!Array.isArray(update?.components)) return m
    return { ...(m as object), updateComponents: { ...update, components: update.components.map(mark) } }
  })
}

const basicTextField = basicCatalog.components.get('TextField')
const CalculatedFieldApi = {
  name: CALCULATED_FIELD,
  schema: (basicTextField?.schema as z.AnyZodObject | undefined) ?? z.object({}).passthrough(),
}

export const CalculatedFieldComponent = createComponentImplementation(CalculatedFieldApi, ({ props, context }) => {
  const t = useT()
  const f = useFormat()
  const { label, value } = props as { label?: string; value?: unknown }
  const data = context.dataContext
  const bound = (context.componentModel.properties.value as { path?: string } | undefined)?.path ?? ''
  const name = BOUND.exec(data.resolvePath(bound))?.[1] ?? ''
  const field = useSignalValue(data.dataModel.getSignal<FieldsModel[string]>(`${FIELDS_KEY}/${name}`))
  const decimals = field?.calculation?.decimals ?? 0
  const n = value === '' || value === undefined || value === null ? Number.NaN : Number(value)
  return (
    <Field className="ui-app-calculated" label={label ?? ''} hint={t('apps.calculation.hint')}>
      <Input
        readOnly
        value={
          Number.isFinite(n) ? f.number(n, { minimumFractionDigits: decimals, maximumFractionDigits: decimals }) : ''
        }
      />
    </Field>
  )
})
