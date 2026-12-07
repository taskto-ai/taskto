const KEYBOARD_MIN_PX = 120
const MAX_PLAIN_SCALE = 1.01

function scrollToTop(win: Window) {
  if (win.scrollY === 0 && win.scrollX === 0) return
  win.scrollTo(0, 0)
}

export function trackKeyboard(win: Window = window): () => void {
  const vv = win.visualViewport
  if (!vv) return () => {}
  const root = win.document.documentElement
  let wasOpen = false
  const update = () => {
    const hidden = win.innerHeight - vv.height - vv.offsetTop
    const plain = vv.scale <= MAX_PLAIN_SCALE
    const open = plain && win.innerHeight - vv.height > KEYBOARD_MIN_PX && hidden >= 0
    if (open) {
      root.dataset.keyboard = 'open'
      root.style.setProperty('--tt-viewport-h', `${vv.height}px`)
      root.style.setProperty('--tt-viewport-top', `${vv.offsetTop}px`)
    } else {
      delete root.dataset.keyboard
      root.style.removeProperty('--tt-viewport-h')
      root.style.removeProperty('--tt-viewport-top')
      if (wasOpen && plain) scrollToTop(win)
    }
    wasOpen = open
  }
  const turned = () => {
    if (vv.scale <= MAX_PLAIN_SCALE) scrollToTop(win)
  }
  vv.addEventListener('resize', update)
  vv.addEventListener('scroll', update)
  const orientation = win.screen?.orientation
  if (orientation) orientation.addEventListener('change', turned)
  else win.addEventListener('orientationchange', turned)
  update()
  return () => {
    vv.removeEventListener('resize', update)
    vv.removeEventListener('scroll', update)
    if (orientation) orientation.removeEventListener('change', turned)
    else win.removeEventListener('orientationchange', turned)
  }
}
