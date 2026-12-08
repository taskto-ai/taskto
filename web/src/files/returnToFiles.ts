// The return belongs to the place that opened the document, not the browser window.
const returns = new Map<string | null, { document: string; folder: string }>()

export function rememberFiles(place: string | null, document: string, folder: string) {
  returns.set(place, { document, folder })
}

export function filesReturn(place: string | null, document: string | undefined): string | null {
  const entry = returns.get(place)
  return entry && entry.document === document ? entry.folder : null
}

export function clearFilesReturn(place: string | null) {
  returns.delete(place)
}
