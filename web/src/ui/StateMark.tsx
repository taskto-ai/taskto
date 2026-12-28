import { Icon, type IconName } from './Icon'
import { Tooltip } from './Tooltip'
import './StateMark.css'

export interface StateMarkProps {
  icon: IconName
  label: string
}

export function StateMark({ icon, label }: StateMarkProps) {
  return (
    <Tooltip content={label} describes={false}>
      <span className="ui-state-mark">
        <Icon name={icon} size={16} label={label} />
      </span>
    </Tooltip>
  )
}
