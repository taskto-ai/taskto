import './Icon.css'

const PATHS = {
  terminal: 'M3 5h18v14H3zM6 9l3 3-3 3M12 15h5',
  menu: 'M4 6h16M4 12h16M4 18h16',
  home: 'M4 11l8-7 8 7M6 10v10h12V10M10 20v-6h4v6',
  pin: 'M9 4h6l-1 6 3 3H7l3-3-1-6zM12 13v7',
  agent: 'M21.6 6.2L2.4 6.6l6.9 5.1zM9.3 11.7L10.6 17.8 21.6 6.2',
  conversations: 'M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z',
  knowledge: 'M4 5a2 2 0 0 1 2-2h13v16H6a2 2 0 0 0-2 2V5zM4 21a2 2 0 0 1 2-2h13v2',
  boards: 'M4 4h4v16H4zM10 4h4v10h-4zM16 4h4v13h-4z',
  rows: 'M4 4h16v4H4zM4 10h16v4H4zM4 16h16v4H4z',
  apps: 'M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z',
  settings: 'M4 6h9M17 6h3M15 4v4M4 12h3M11 12h9M9 10v4M4 18h11M19 18h1M17 16v4',
  shield: 'M12 3l8 3v6c0 4.5-3.4 8.2-8 9-4.6-.8-8-4.5-8-9V6zM9 12l2 2 4-4',
  server: 'M4 4h16v6H4zM4 14h16v6H4zM8 7h.01M8 17h.01',
  mail: 'M3 5h18v14H3zM3 7l9 7 9-7',
  bell: 'M6 17h12l-1.5-2v-5a4.5 4.5 0 0 0-9 0v5L6 17zM10 20h4',
  browser: 'M3 5h18v14H3zM3 9h18M6 7h.01M9 7h.01',
  sidebar: 'M3 5h18v14H3zM9 5v14',
  split: 'M3 5h18v14H3zM12 5v14',
  sun: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4',
  moon: 'M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z',
  contrast: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 3v18',
  up: 'M6 15l6-6 6 6',
  down: 'M6 9l6 6 6-6',
  'chevron-up': 'M6 15l6-6 6 6',
  'chevron-down': 'M6 9l6 6 6-6',
  'arrow-up': 'M12 19V5M6 11l6-6 6 6',
  'arrow-down': 'M12 5v14M6 13l6 6 6-6',
  'chevron-start': 'M15 18l-6-6 6-6',
  'chevron-end': 'M9 6l6 6-6 6',
  'chevron-updown': 'M8 9l4-4 4 4M8 15l4 4 4-4',
  back: 'M15 18l-6-6 6-6',
  move: 'M4 12h14M13 6l6 6-6 6',
  upload: 'M12 16V4M7 9l5-5 5 5M4 20h16',
  plus: 'M12 5v14M5 12h14',
  close: 'M6 6l12 12M18 6L6 18',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  read: 'M2 12.5l4.5 4.5L16 7.5M12 17L21.5 7.5',
  unread: 'M20 11.5A8 8 0 1 1 12.5 4M18.5 3a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5z',
  edit: 'M4 20h4L19 9l-4-4L4 16v4zM13.5 6.5l4 4',
  archive: 'M3 4h18v4H3zM5 8v12h14V8M10 12h4',
  link: 'M10 14a4 4 0 0 0 5.7 0l3-3A4 4 0 0 0 13 5.3l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1',
  copy: 'M9 9h11v11H9zM5 15H4V4h11v1',
  share: 'M12 15V3M8 7l4-4 4 4M5 12v8h14v-8',
  at: 'M16 12a4 4 0 1 0-1.17 2.83M16 8v5a2.5 2.5 0 0 0 5 0v-1a9 9 0 1 0-3.6 7.2',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM20 20l-4-4',
  filter: 'M4 6h16M7 12h10M10 18h4',
  more: 'M6 12a1 1 0 1 1-2 0 1 1 0 0 1 2 0zM13 12a1 1 0 1 1-2 0 1 1 0 0 1 2 0zM20 12a1 1 0 1 1-2 0 1 1 0 0 1 2 0z',
  play: 'M8 5l11 7-11 7z',
  stop: 'M7 7h10v10H7z',
  mic: 'M12 3a3 3 0 0 0-3 3v6a3 3 0 0 0 6 0V6a3 3 0 0 0-3-3zM5 11a7 7 0 0 0 14 0M12 18v3',
  folder: 'M3 6h6l2 2h10v11H3z',
  file: 'M6 3h8l4 4v14H6zM14 3v4h4',
  lock: 'M5 11h14v9H5zM8 11V8a4 4 0 0 1 8 0v3M12 15v2',
  restart: 'M20 11a8 8 0 1 0-2.3 6.7M20 4v7h-7',
  image: 'M3 5h18v14H3zM3 16l5-5 4 4 3-3 6 6M15.5 9h.01',
  camera: 'M4 8h3l2-3h6l2 3h3v11H4zM12 10a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
  paperclip: 'M20 11.5l-8 8a5 5 0 0 1-7-7l8.5-8.5a3.2 3.2 0 0 1 4.6 4.6l-8.5 8.5a1.6 1.6 0 0 1-2.3-2.3l7.6-7.6',
  clock: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 7.5V12l3 2',
  info: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 11v6M12 7.5h.01',
  alert: 'M12 4l9 16H3zM12 10v4M12 17h.01',
  block: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM5.7 5.7l12.6 12.6',
  offline: 'M4 4l16 16M8.5 8.6A6 6 0 0 0 6 18h10M10.7 6.2A6 6 0 0 1 18 12a4 4 0 0 1 2 5.5',
  cursor: 'M5 3l6.5 16 2-6.2L19.5 11z',
  sticky: 'M5 4h14v11h-8l-6 5v-5H5z',
  whiteboard: 'M3 4h18v12H3zM12 16v2M8 21l4-3 4 3M7 12c1.5-5 3-5 4-2s2.5 2 6-2',
  square: 'M5 5h14v14H5z',
  circle: 'M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16z',
  download: 'M12 4v12M7 11l5 5 5-5M4 20h16',
  expand: 'M4 9V4h5M15 4h5v5M20 15v5h-5M9 20H4v-5',
  arrow: 'M5 19L19 5M19 5h-8.5M19 5v8.5',
  pen: 'M4 20l1-4L16.5 4.5l3 3L8 19zM14 7l3 3',
  text: 'M5 6V4h14v2M12 4v16M9 20h6',
  bold: 'M7 5h6a3.5 3.5 0 0 1 0 7H7zM7 12h7a3.5 3.5 0 0 1 0 7H7z',
  italic: 'M10 5h7M7 19h7M14 5l-4 14',
  heading: 'M6 5v14M18 5v14M6 12h12',
  list: 'M10 6h10M10 12h10M10 18h10M6 6a1 1 0 1 1-2 0 1 1 0 0 1 2 0zM6 12a1 1 0 1 1-2 0 1 1 0 0 1 2 0zM6 18a1 1 0 1 1-2 0 1 1 0 0 1 2 0z',
  checklist: 'M5 5h14v14H5zM8.5 12l2.5 2.5 4.5-5',
  quote: 'M10 7H5v6h5zM10 13c0 2.5-1.5 4-4 4.5M19 7h-5v6h5zM19 13c0 2.5-1.5 4-4 4.5',
  code: 'M8 7l-5 5 5 5M16 7l5 5-5 5M13.5 5l-3 14',
  table: 'M3 5h18v14H3zM3 10h18M3 14.5h18M9 5v14M15 5v14',
  trash: 'M6 7h12l-1 13H7zM9 7V4h6v3M4 7h16M10 11v5M14 11v5',
  'to-front': 'M12 4l8 4.5-8 4.5-8-4.5zM4 15.5L12 20l8-4.5',
  'to-back': 'M12 20l8-4.5-8-4.5-8 4.5zM4 8.5L12 4l8 4.5',
} as const

export type IconName = keyof typeof PATHS

export const ICON_NAMES = Object.keys(PATHS) as IconName[]

const DIRECTIONAL: ReadonlySet<IconName> = new Set(['chevron-start', 'chevron-end', 'back', 'move', 'list', 'sidebar'])

export const isDirectional = (name: IconName) => DIRECTIONAL.has(name)

export type IconSize = 12 | 14 | 16 | 18 | 20 | 24

const STROKE_PX = 1.5

export interface IconProps {
  name: IconName
  size?: IconSize
  label?: string
  className?: string
}

export function Icon({ name, size = 20, label, className }: IconProps) {
  const classes = ['ui-icon', isDirectional(name) ? 'ui-icon-directional' : '', className ?? '']
    .filter(Boolean)
    .join(' ')
  return (
    <svg
      className={classes}
      viewBox="0 0 24 24"
      width={size}
      height={size}
      fill="none"
      stroke="currentColor"
      strokeWidth={(STROKE_PX * 24) / size}
      strokeLinecap="round"
      strokeLinejoin="round"
      focusable="false"
      role={label ? 'img' : undefined}
      aria-label={label || undefined}
      aria-hidden={label ? undefined : true}
    >
      <path d={PATHS[name]} />
    </svg>
  )
}
