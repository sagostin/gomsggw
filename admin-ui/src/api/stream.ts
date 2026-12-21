import { useAuthStore } from '../stores/auth'
import { ApiError } from './http'
import type { OpsEvent } from './types'

/**
 * Reads /admin/events/stream (Server-Sent Events). EventSource can't send an
 * Authorization header, so this uses fetch and parses the stream itself.
 * Resolves when the server closes the stream; rejects on errors. Abort the
 * signal to stop.
 */
export async function streamEvents(
  params: Record<string, string | number | undefined>,
  onEvent: (e: OpsEvent) => void,
  onOpen: () => void,
  signal: AbortSignal,
): Promise<void> {
  const auth = useAuthStore()
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '') q.set(k, String(v))
  const res = await fetch(`${auth.baseUrl}/admin/events/stream?${q}`, {
    headers: { Authorization: auth.authHeader, Accept: 'text/event-stream' },
    signal,
  })
  if (!res.ok || !res.body) throw new ApiError(res.status, `Live feed unavailable (${res.status})`)
  onOpen()

  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
  let buf = ''
  for (;;) {
    const { value, done } = await reader.read()
    if (done) return
    buf += value
    let i: number
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const block = buf.slice(0, i)
      buf = buf.slice(i + 2)
      const data = block
        .split('\n')
        .filter((l) => l.startsWith('data:'))
        .map((l) => l.slice(5).trimStart())
        .join('\n')
      if (!data) continue // comment or keepalive
      try {
        onEvent(JSON.parse(data) as OpsEvent)
      } catch {
        /* ignore a malformed event */
      }
    }
  }
}
