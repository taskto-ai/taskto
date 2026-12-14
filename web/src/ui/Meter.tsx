import './Meter.css'

export type MeterTone = 'normal' | 'warning' | 'danger'

export interface MeterProps {
  value: number
  max: number
  label: string
  warnAt?: number
  dangerAt?: number
  tone?: MeterTone
  steady?: boolean
  className?: string
}

const ORDER: readonly MeterTone[] = ['normal', 'warning', 'danger']

export function meterTone({
  value,
  max,
  warnAt = 0.9,
  dangerAt = 1,
  tone = 'normal',
  steady = false,
}: Pick<MeterProps, 'value' | 'max' | 'warnAt' | 'dangerAt' | 'tone' | 'steady'>): MeterTone {
  if (steady) return tone
  const fraction = max > 0 ? value / max : 0
  const reached: MeterTone = fraction >= dangerAt ? 'danger' : fraction >= warnAt ? 'warning' : 'normal'
  return ORDER[Math.max(ORDER.indexOf(reached), ORDER.indexOf(tone))] ?? 'normal'
}

export function Meter({ value, max, label, className, ...rule }: MeterProps) {
  const tone = meterTone({ value, max, ...rule })
  const classes = className ? `ui-meter ${className}` : 'ui-meter'
  return <progress className={classes} data-tone={tone} value={value} max={max} aria-label={label} />
}
