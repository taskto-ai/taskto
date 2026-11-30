import { ARCHIVE_LIMITS, type ArchiveLimits, openArchive } from './archive'

export async function renderDocx(
  bytes: ArrayBuffer,
  into: HTMLElement,
  limits: ArchiveLimits = ARCHIVE_LIMITS,
): Promise<void> {
  await openArchive(bytes, limits)
  const { renderAsync } = await import('docx-preview')
  await renderAsync(bytes, into, into, {
    inWrapper: true,
    ignoreLastRenderedPageBreak: true,
    experimental: false,
    useBase64URL: true,
    renderAltChunks: false,
  })
}
