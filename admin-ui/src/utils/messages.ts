import type { AdminMessage, MsgStatus } from '../api/types'
import type { StatusLevel } from '../components/dashboard/StatusIcon.vue'

export const statusLabel: Record<MsgStatus, string> = {
  delivered: 'Delivered',
  sent: 'Sent',
  failed: 'Failed',
  rejected: 'Rejected',
}

/** "Sent" means handed on with no delivery report (yet), so it stays neutral. */
export const statusLevel: Record<MsgStatus, StatusLevel> = {
  delivered: 'ok',
  sent: 'idle',
  failed: 'critical',
  rejected: 'warn',
}

export const statusHelp: Record<MsgStatus, string> = {
  delivered: 'Confirmed delivered.',
  sent: 'Handed to the carrier or client. No delivery report has come back, which is normal for many routes.',
  failed: 'The gateway tried and could not deliver it.',
  rejected: 'Refused before sending, for example by a limit or a missing number.',
}

const methodLabels: Record<string, string> = {
  smpp: 'SMPP',
  mm4: 'MM4',
  webhook: 'webhook',
  carrier_api: 'carrier API',
}
export const methodLabel = (m?: string) => (m ? methodLabels[m] ?? m : '')

/** Where the message came from, in words. */
export function sourceText(m: AdminMessage): string {
  if (m.direction === 'inbound') return m.carrier ? `from ${m.carrier}` : 'from the carrier'
  if (m.from_client_type === 'web') return m.source_ip ? `over the REST API from ${m.source_ip}` : 'over the REST API'
  if (m.from_client_type === 'legacy') return m.type === 'mms' ? 'from the PBX over MM4' : 'from the PBX over SMPP'
  return ''
}

/** A query that looks like a phone number rather than a log ID. */
export function looksLikeNumber(q: string): boolean {
  const digits = q.replace(/\D/g, '')
  return /^[\d\s()+.-]+$/.test(q) && digits.length >= 10 && digits.length <= 15
}

export function bytes(n?: number): string {
  if (!n) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}
