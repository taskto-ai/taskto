;(() => {
  let over = null

  const at = (x, y) => document.elementFromPoint(x, y) ?? document.body

  const transfer = (files, items) => {
    const data = new DataTransfer()
    for (const file of files) data.items.add(file)
    const fixed = { types: ['Files'], items, dropEffect: 'copy', effectAllowed: 'all' }
    for (const [name, value] of Object.entries(fixed)) Object.defineProperty(data, name, { value, writable: true })
    return data
  }

  const send = (type, target, { x, y }, data, relatedTarget = null) => {
    const place = { clientX: x, clientY: y, screenX: x, screenY: y }
    const event = new DragEvent(type, { bubbles: true, composed: true, cancelable: type !== 'dragleave', relatedTarget, ...place })
    Object.defineProperty(event, 'dataTransfer', { value: data })
    return !target.dispatchEvent(event)
  }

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

  const given = ({ nodes, files }) => {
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

  const steps = {
    leave: (told, to = null) => {
      if (over?.isConnected) send('dragleave', over, told, transfer([], []), to)
      over = null
      return false
    },
    over: (told) => {
      const here = at(told.x, told.y)
      if (over !== here) {
        send('dragenter', here, told, transfer([], []), over)
        steps.leave(told, here)
        over = here
      }
      const data = transfer([], [])
      return send('dragover', here, told, data) && data.dropEffect !== 'none'
    },
    drop: (told) => {
      const target = over?.isConnected ? over : at(told.x, told.y)
      over = null
      send('drop', target, told, given(told))
      return true
    },
    paste: (told) => {
      const event = new ClipboardEvent('paste', { bubbles: true, composed: true, cancelable: true })
      Object.defineProperty(event, 'clipboardData', { value: given(told) })
      return !(document.activeElement ?? document.body).dispatchEvent(event)
    },
  }

  window.addEventListener(
    'taskto-files',
    (event) => {
      event.stopImmediatePropagation()
      const { step, nodes } = JSON.parse(event.dataTransfer.getData('text/plain'))
      const told = { x: event.clientX, y: event.clientY, nodes, files: [...event.dataTransfer.files] }
      if (steps[step](told)) event.preventDefault()
    },
    true,
  )
})()
