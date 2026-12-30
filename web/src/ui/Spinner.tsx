import './Spinner.css'

export function Spinner({ size = 'md' }: { size?: 'sm' | 'md' }) {
  return (
    <svg
      className={size === 'sm' ? 'ui-spinner ui-spinner-sm' : 'ui-spinner'}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      focusable="false"
    >
      <path className="ui-spinner-trail" d="M4.6 9A8 8 0 1 0 19.9 11" />
      <path className="ui-spinner-wing" d="M21 4 4-2.5 8.5 4.5Z" />
      <path className="ui-spinner-fold" d="M21 4 8.5 4.5 7.5 10.5Z" />
    </svg>
  )
}
