const files = JSON.parse(document.getElementById('files').textContent)
const byName = new Map(files.map((file) => [file.name, file]))
const bytes = (file) => Uint8Array.from(atob(file.data), (c) => c.charCodeAt(0))
const text = (file) => new TextDecoder().decode(bytes(file))
const local = (from, ref) => {
  try {
    const url = new URL(ref, new URL(from, 'https://site.invalid/'))
    if (url.origin === 'https://site.invalid') {
      return byName.get(decodeURIComponent(url.pathname.slice(1)) + (url.pathname.endsWith('/') ? 'index.html' : ''))
    }
  } catch {
    return undefined
  }
}
const asset = (from, ref) => {
  const file = local(from, ref)
  if (!file || file.type === 'text/html') return ''
  if (!file.url) {
    file.url = '#'
    const data = file.type === 'text/css' ? css(file.name, text(file)) : bytes(file)
    file.url = URL.createObjectURL(new Blob([data], { type: file.type }))
  }
  return file.url
}
const css = (from, source) =>
  source
    .replace(/@import\s+(["'])([^"'\s]+)\1/gi, (_, __, ref) => `@import "${asset(from, ref)}"`)
    .replace(/url\(\s*["']?([^"')\s]+)["']?\s*\)/gi, (_, ref) => `url("${asset(from, ref)}")`)
const waitFor = (script) =>
  new Promise((resolve) => {
    script.addEventListener('load', resolve, { once: true })
    script.addEventListener('error', resolve, { once: true })
  })
const run = async (originals) => {
  for (const original of originals) {
    if (!original.isConnected) return
    const script = document.createElement('script')
    script.async = false
    if (original.type) script.type = original.type
    const external = original.hasAttribute('src')
    if (external) script.src = original.src
    else script.textContent = original.textContent
    const loaded = external && original.type !== 'module' ? waitFor(script) : undefined
    original.replaceWith(script)
    await loaded
  }
}

const show = (page) => {
  const doc = new DOMParser().parseFromString(text(page), 'text/html')
  for (const node of doc.querySelectorAll('base,meta,iframe,object,embed')) node.remove()
  for (const node of doc.querySelectorAll('*')) {
    node.removeAttribute('srcset')
    if (node.hasAttribute('src')) node.setAttribute('src', asset(page.name, node.getAttribute('src')))
    if (node.hasAttribute('style')) node.setAttribute('style', css(page.name, node.getAttribute('style')))
    if (node.localName === 'style') node.textContent = css(page.name, node.textContent)
    if (node.localName === 'link') node.href = asset(page.name, node.getAttribute('href'))
    if (node.localName === 'a') {
      const ref = node.getAttribute('href')
      if (!ref || ref.startsWith('#')) continue
      node.removeAttribute('href')
      const next = local(page.name, ref)
      if (next?.type === 'text/html') {
        node.setAttribute('href', '#')
        node.addEventListener('click', (event) => {
          event.preventDefault()
          show(next)
        })
      }
    }
  }
  document.documentElement.replaceChildren(doc.head, doc.body)
  run([...document.querySelectorAll('script')])
}
show(files[0])
