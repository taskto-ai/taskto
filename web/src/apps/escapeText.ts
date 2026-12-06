const ENTITIES: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
  '\r': '&#13;',
}

const NUL = String.fromCharCode(0)

export function escapeText(text: string): string {
  return text.replace(/[&<>"'\r]/g, (c) => ENTITIES[c]).replaceAll(NUL, '&#xFFFD;')
}
