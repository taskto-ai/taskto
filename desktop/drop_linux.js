const withoutGesture = (work) =>
  new Promise((resolve, reject) => {
    const { port1, port2 } = new MessageChannel()
    port1.onmessage = () => {
      port1.close()
      try {
        resolve(work())
      } catch (e) {
        reject(e)
      }
    }
    port2.postMessage(0)
  })

const tell = (said, nodes = [], files = []) => {
  const data = new DataTransfer()
  for (const file of files) data.items.add(file)
  data.setData('text/plain', JSON.stringify({ step: said, nodes }))
  const event = new DragEvent('taskto-files', { cancelable: true, clientX: x, clientY: y, dataTransfer: data })
  return !window.dispatchEvent(event)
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

const names = (nodes) => nodes.flatMap((node) => (node.dir ? names(node.items ?? []) : node.file < 0 ? [] : [node.name]))

const given = async (nodes) => {
  const expected = names(nodes)
  const files = await chosen(expected.length)
  return files.length === expected.length && files.every((file, i) => file.name === expected[i]) ? files : null
}

const ask = () => {
  globalThis.takes = tell(step)
  return globalThis.takes
}

const drop = async () => {
  const nodes = JSON.parse(tree)
  const files = globalThis.takes ? await given(nodes) : null
  globalThis.takes = false
  return withoutGesture(() => (files ? tell(step, nodes, files) : tell('leave')))
}

const paste = async () => {
  const nodes = JSON.parse(tree)
  const files = await given(nodes)
  return files !== null && tell(step, nodes, files)
}

if (step === 'drop') return drop()
if (step === 'paste') return paste()
return withoutGesture(ask)
