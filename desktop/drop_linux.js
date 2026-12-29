const key = Symbol.for('taskto.drop')
document[key] ??= { over: null, takes: false }
const state = document[key]
const here = document.elementFromPoint(x, y) ?? document.body

const withoutGesture = (work) =>
  new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel()
    port1.onmessage = () => {
      port1.close()
      resolve(work())
    }
    port2.postMessage(0)
  })

const transfer = (files, items) => {
  const data = new DataTransfer()
  for (const file of files) data.items.add(file)
  const fixed = { types: ['Files'], items, dropEffect: 'copy', effectAllowed: 'all' }
  for (const [name, value] of Object.entries(fixed)) Object.defineProperty(data, name, { value, writable: true })
  return data
}

const send = (type, target, data, relatedTarget = null) => {
  const at = { clientX: x, clientY: y, screenX: x, screenY: y }
  const event = new DragEvent(type, { bubbles: true, composed: true, cancelable: type !== 'dragleave', relatedTarget, ...at })
  Object.defineProperty(event, 'dataTransfer', { value: data })
  return !target.dispatchEvent(event)
}

const leave = (to) => {
  if (state.over?.isConnected) send('dragleave', state.over, transfer([], []), to)
  state.over = null
  state.takes = false
}

const over = () => {
  if (state.over !== here) {
    const from = state.over
    send('dragenter', here, transfer([], []), from)
    leave(here)
    state.over = here
  }
  const data = transfer([], [])
  state.takes = send('dragover', here, data) && data.dropEffect !== 'none'
  return state.takes
}

const chosen = (count) =>
  new Promise((resolve) => {
    const input = document.createElement('input')
    input.type = 'file'
    input.multiple = true
    input.onchange = () => resolve([...input.files])
    input.oncancel = () => resolve([])
    setTimeout(() => resolve([]), 10000)
    if (count === 0) resolve([])
    else input.click()
  })

const entry = (node, files, parent) => {
  const known = { name: node.name, fullPath: `${parent}/${node.name}`, isDirectory: node.dir, isFile: !node.dir }
  if (!node.dir) {
    return {
      ...known,
      file: (found, failed) =>
        files[node.file] ? found(files[node.file]) : failed?.(new DOMException('unreadable', 'NotReadableError')),
    }
  }
  const createReader = () => {
    let left = (node.items ?? []).map((item) => entry(item, files, known.fullPath))
    return {
      readEntries: (found) => {
        const batch = left
        left = []
        queueMicrotask(() => found(batch))
      },
    }
  }
  return { ...known, createReader }
}

const names = (nodes) => nodes.flatMap((node) => (node.dir ? names(node.items ?? []) : node.file < 0 ? [] : [node.name]))

const given = async () => {
  const nodes = JSON.parse(tree)
  const expected = names(nodes)
  const files = await chosen(expected.length)
  if (files.length !== expected.length || files.some((file, i) => file.name !== expected[i])) return null
  const items = nodes.map((node) => ({
    kind: 'file',
    type: files[node.file]?.type ?? '',
    getAsFile: () => files[node.file] ?? null,
    webkitGetAsEntry: () => entry(node, files, ''),
    getAsString: () => {},
  }))
  return transfer(
    nodes.flatMap((node) => files[node.file] ?? []),
    items,
  )
}

const drop = async () => {
  const data = state.takes ? await given() : null
  return withoutGesture(() => {
    if (!data) {
      leave(null)
      return false
    }
    const target = state.over?.isConnected ? state.over : (document.elementFromPoint(x, y) ?? document.body)
    state.over = null
    state.takes = false
    send('drop', target, data)
    return true
  })
}

const paste = async () => {
  const target = document.activeElement ?? document.body
  const data = await given()
  if (!data) return false
  const event = new ClipboardEvent('paste', { bubbles: true, composed: true, cancelable: true })
  Object.defineProperty(event, 'clipboardData', { value: data })
  return !(target.isConnected ? target : document.body).dispatchEvent(event)
}

if (step === 'over') return withoutGesture(over)
if (step === 'leave') return withoutGesture(() => leave(null))
if (step === 'paste') return paste()
return drop()
