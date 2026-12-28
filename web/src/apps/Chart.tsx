import { createComponentImplementation } from '@a2ui/react/v0_9'
import { CommonSchemas } from '@a2ui/web_core/v0_9'
import { z } from 'zod'
import { ChartView } from './ChartView'

export const ChartApi = {
  name: 'Chart',
  schema: z
    .object({
      data: CommonSchemas.DynamicValue,
      variant: z.enum(['line', 'bar', 'area']).optional(),
      label: CommonSchemas.DynamicString,
      stacked: z.boolean().optional(),
      unit: CommonSchemas.DynamicString.optional(),
      accessibility: CommonSchemas.AccessibilityAttributes.optional(),
      weight: z.number().optional(),
    })
    .strict(),
}

export const ChartComponent = createComponentImplementation(ChartApi, ({ props }) => (
  <ChartView data={props.data} variant={props.variant} stacked={props.stacked} unit={props.unit} label={props.label} />
))
