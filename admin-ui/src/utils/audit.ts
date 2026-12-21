import type { AuditEntry } from '../api/types'
import { formatNumbersIn } from './numbers'

/** Summaries record numbers raw (16045550104); show them the way the rest of the portal does. */
export const auditSummary = (e: AuditEntry) => formatNumbersIn(e.summary)

export const auditKinds = [
  { key: 'client', label: 'Client', plural: 'Clients' },
  { key: 'number', label: 'Number', plural: 'Numbers' },
  { key: 'apikey', label: 'API key', plural: 'API keys' },
  { key: 'failover', label: 'Failover', plural: 'Failovers' },
  { key: 'carrier', label: 'Carrier', plural: 'Carriers' },
  { key: 'test', label: 'Test', plural: 'Tests' },
] as const

export function auditKind(action: string): string {
  const prefix = action.split('.')[0]
  return auditKinds.find((k) => k.key === prefix)?.label ?? 'Other'
}

const show = (v: unknown) => (v === undefined ? '' : v === null || v === '' ? '(empty)' : typeof v === 'string' ? v : JSON.stringify(v))

/** For edits: each field that actually changed, with its old value when known. */
export function auditChanges(e: AuditEntry): { field: string; from?: string; to: string }[] {
  if (!e.changes) return []
  try {
    const c = JSON.parse(e.changes) as Record<string, { from?: unknown; to?: unknown }>
    return Object.entries(c)
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([field, v]) => ({ field, from: 'from' in v ? show(v.from) : undefined, to: show(v.to) }))
  } catch {
    return []
  }
}

/** The recorded (already redacted) request body, flattened to rows. */
export function auditDetails(e: AuditEntry): [string, string][] {
  if (!e.details) return []
  try {
    const v = JSON.parse(e.details)
    if (v && typeof v === 'object' && !Array.isArray(v)) {
      return Object.entries(v as Record<string, unknown>)
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([k, val]) => [k, typeof val === 'string' ? val : JSON.stringify(val)])
    }
    return [['body', typeof v === 'string' ? v : JSON.stringify(v)]]
  } catch {
    return [['body', e.details]]
  }
}
