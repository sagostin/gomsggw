export function formatDate(value?: string | null): string {
  if (!value) return 'never'
  const d = new Date(value)
  if (isNaN(d.getTime())) return value
  return d.toLocaleString()
}

export function formatLimit(n?: number): string {
  if (!n || n <= 0) return 'unlimited'
  return n.toLocaleString()
}

export function errorMessage(e: unknown): string {
  if (e instanceof Error) return e.message
  return String(e)
}

/** 1,284 · 12.9K · 4.2M */
export function compactNumber(n: number): string {
  if (Math.abs(n) < 10_000) return n.toLocaleString()
  return new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 }).format(n)
}

export function percent(ratio: number, digits = 1): string {
  if (!isFinite(ratio)) return '—'
  const p = ratio * 100
  if (p > 0 && p < 0.1) return '<0.1%'
  return `${p.toFixed(p >= 10 ? 0 : digits)}%`
}

/** "just now", "4m ago", "3h ago", "2d ago" */
export function relativeTime(value?: string | null, now = Date.now()): string {
  if (!value) return 'never'
  const t = new Date(value).getTime()
  if (isNaN(t)) return value
  const diff = Math.round((now - t) / 1000)
  const future = diff < -10
  const s = Math.abs(diff)
  if (s < 10) return 'just now'
  let span: string
  if (s < 60) span = `${s}s`
  else if (s < 3600) span = `${Math.round(s / 60)}m`
  else if (s < 48 * 3600) span = `${Math.round(s / 3600)}h`
  else span = `${Math.round(s / 86400)}d`
  return future ? `in ${span}` : `${span} ago`
}

/** "3d 4h", "5h 12m", "8m" */
export function duration(seconds: number): string {
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  if (d) return `${d}d ${h}h`
  if (h) return `${h}h ${m}m`
  return `${m}m`
}
