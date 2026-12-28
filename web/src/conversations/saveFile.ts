const MAX_FILE_NAME = 60
const NOT_IN_A_NAME = /[\\/:*?"<>|\p{C}]+/gu

export function fileName(name: string): string {
  const letters = Array.from(
    name
      .replace(NOT_IN_A_NAME, ' ')
      .replace(/\s+/g, ' ')
      .replace(/^[\s.]+/, ''),
  )
  return letters
    .slice(0, MAX_FILE_NAME)
    .join('')
    .replace(/[\s.…]+$/, '')
}

export function saveFile(content: BlobPart, name: string) {
  const url = URL.createObjectURL(new Blob([content], { type: 'application/octet-stream' }))
  const link = document.createElement('a')
  link.href = url
  link.download = name
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}
