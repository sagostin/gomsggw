import type { Client, ClientSummary, StatsResponse } from '../api/types'

export type ConnState = 'connected' | 'partial' | 'offline' | 'web'

export const isLegacy = (c: Pick<Client, 'type'>) => !c.type || c.type === 'legacy'

export interface Connection {
  state: ConnState
  smpp?: { ip: string; lastSeen: string }
  mm4?: { sessions: number; lastActivity: string }
}

/** Live connection state from /stats. Web clients have no sessions to hold. */
export function connectionOf(c: Client, stats: StatsResponse | null): Connection {
  if (!isLegacy(c)) return { state: 'web' }
  const s = stats?.smpp_clients?.find((x) => x.username === c.username)
  const m = stats?.mm4_clients?.find((x) => x.username === c.username)
  return {
    state: s && m ? 'connected' : s || m ? 'partial' : 'offline',
    smpp: s ? { ip: s.ip_address, lastSeen: s.last_seen } : undefined,
    mm4: m ? { sessions: m.active_sessions, lastActivity: m.last_activity_at } : undefined,
  }
}

export const connLabel: Record<ConnState, string> = {
  connected: 'Connected',
  partial: 'Partly connected',
  offline: 'Offline',
  web: 'REST API',
}

/** Text color for the state word; always paired with the label. */
export const connTone: Record<ConnState, string> = {
  connected: 'text-emerald-300',
  partial: 'text-amber-300',
  offline: 'text-slate-400',
  web: 'text-sky-300',
}

export const connDetail = (conn: Connection) =>
  conn.state === 'partial' ? (conn.smpp ? 'SMPP bound, no MM4' : 'MM4 only, SMPP not bound') : ''

/** Failure share worth flagging: enough volume to mean something. */
export function failureRate(s?: ClientSummary): number | null {
  if (!s || s.messages === 0) return null
  return s.failed / s.messages
}

export const isFailing = (s?: ClientSummary) => !!s && s.failed >= 3 && (failureRate(s) ?? 0) >= 0.05

export const isNearLimit = (s?: ClientSummary) => (s?.limit_use?.ratio ?? 0) >= 0.8

export function limitText(s?: ClientSummary): string {
  const u = s?.limit_use
  if (!u) return ''
  return `${u.type.toUpperCase()} ${u.period} ${u.used.toLocaleString()} / ${u.limit.toLocaleString()}`
}

/** Suggest a username from a display name: lowercase, dashes, no symbols,
 * cut at a word boundary to fit maxLen. */
export function suggestUsername(name: string, maxLen = 32): string {
  const slug = name
    .normalize('NFKD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  if (slug.length <= maxLen) return slug
  const cut = slug.slice(0, maxLen + 1)
  const dash = cut.lastIndexOf('-')
  return (dash > 2 ? cut.slice(0, dash) : slug.slice(0, maxLen)).replace(/-+$/, '')
}
