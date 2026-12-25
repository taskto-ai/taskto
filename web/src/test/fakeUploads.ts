import { vi } from 'vitest'

export type FakeUpload = {
  method: string
  path: string
  headers: Record<string, string>
  body: Blob
  aborted: boolean
  progress: (loaded: number) => void
  answer: (status: number, body?: unknown) => void
  drop: () => void
}

export function fakeUploads(): FakeUpload[] {
  const uploads: FakeUpload[] = []
  class FakeRequest {
    upload: { onprogress?: (event: { loaded: number }) => void } = {}
    status = 0
    response: ArrayBuffer | null = null
    responseType = ''
    onload?: () => void
    onerror?: () => void
    onabort?: () => void
    private method = ''
    private path = ''
    private readonly headers: Record<string, string> = {}
    private sent?: FakeUpload

    open(method: string, path: string) {
      this.method = method
      this.path = path
    }

    setRequestHeader(name: string, value: string) {
      this.headers[name.toLowerCase()] = value
    }

    getAllResponseHeaders() {
      return 'content-type: application/json\r\n'
    }

    abort() {
      if (this.sent) this.sent.aborted = true
      this.onabort?.()
    }

    send(body: Blob) {
      this.sent = {
        method: this.method,
        path: this.path,
        headers: this.headers,
        body,
        aborted: false,
        progress: (loaded) => this.upload.onprogress?.({ loaded }),
        answer: (status, reply = {}) => {
          this.status = status
          this.response = new TextEncoder().encode(JSON.stringify(reply)).buffer as ArrayBuffer
          this.onload?.()
        },
        drop: () => this.onerror?.(),
      }
      uploads.push(this.sent)
    }
  }
  vi.stubGlobal('XMLHttpRequest', FakeRequest)
  return uploads
}
