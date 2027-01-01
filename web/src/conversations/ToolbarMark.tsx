import type { Effort, ModelRef } from '../api'
import { cliOfProvider } from '../api'
import { Icon } from '../ui/Icon'
import type { ModelProvider } from './ModelPicker'
import { onComputer } from './modelReadiness'

const PATHS = {
  person: 'M12 4a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM4.5 20a7.5 7.5 0 0 1 15 0',
  model: 'M12 3.5l2.1 6.4 6.4 2.1-6.4 2.1L12 20.5l-2.1-6.4L3.5 12l6.4-2.1z',
  computer: 'M5 5h14v10H5zM2.5 19h19',
  asks: 'M12 3l8 3v6c0 4.5-3.4 8.2-8 9-4.6-.8-8-4.5-8-9V6z',
  acts: 'M12 3l8 3v6c0 4.5-3.4 8.2-8 9-4.6-.8-8-4.5-8-9V6zM12 8v4.5M12 16h.01',
} as const

export function ToolbarMark({ name }: { name: keyof typeof PATHS }) {
  return (
    <svg className="ui-chat-mark" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <path d={PATHS[name]} />
    </svg>
  )
}

export function ModelMark({ provider, model }: { provider?: ModelProvider; model?: ModelRef }) {
  if (cliOfProvider(model?.provider)) return <Icon name="terminal" size={16} />
  return <ToolbarMark name={provider && onComputer(provider) ? 'computer' : 'model'} />
}

const BARS = ['M5 20v-5', 'M12 20v-10', 'M19 20V4'] as const
const FILLED = { low: 1, medium: 2, high: 3 } as const

export function EffortMark({ effort }: { effort: Effort | null }) {
  const filled = effort ? FILLED[effort] : 0
  return (
    <svg className="ui-chat-mark ui-chat-mark-effort" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      {BARS.map((d, i) => (
        <path key={d} d={d} data-filled={i < filled || undefined} />
      ))}
    </svg>
  )
}
