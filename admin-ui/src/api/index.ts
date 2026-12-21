import { http } from './http'
import type {
  NumberCheck,
  AdminMessage,
  ApiKeyCreateRequest,
  ClientSummary,
  ClientUsageResponse,
  AuditEntry,
  MessageDetail,
  MsgStatus,
  ApiKeyCreateResponse,
  AutoReplyConfig,
  AutoReplyUpdate,
  Carrier,
  CarrierCreateRequest,
  CarrierUpdateRequest,
  Client,
  ClientCreateRequest,
  ClientNumber,
  ClientSettings,
  ClientSettingsUpdate,
  ClientUpdateRequest,
  EmailDeliveryConfig,
  EmailDeliveryUpdate,
  Failover,
  LegacyStatus,
  HealthResponse,
  NumberUpdateRequest,
  OpsEvent,
  OverviewResponse,
  OverviewWindow,
  SessionEvent,
  StatsResponse,
  TenantApiKey,
} from './types'

// --- Stats ---
export const getStats = () => http.get<StatsResponse>('/stats')

// --- Carriers ---
export const listCarriers = () => http.get<Carrier[]>('/carriers')
export const createCarrier = (payload: CarrierCreateRequest) => http.post<Carrier>('/carriers', payload)
export const reloadCarriers = () => http.post<{ status?: string }>('/carriers/reload')
export const updateCarrier = (id: number, payload: CarrierUpdateRequest) => http.put<{ status: string }>(`/carriers/${id}`, payload)
export const deleteCarrier = (id: number) => http.delete<{ status: string }>(`/carriers/${id}`)
export const reassignCarrier = (id: number, to: string) =>
  http.post<{ from: string; to: string; moved: number }>(`/carriers/${id}/reassign`, { to })

export const testCarrier = (id: number) =>
  http.post<{ ok: boolean; detail: string; latency_ms: number }>(`/carriers/${id}/test`, {})

export interface WebhookPing {
  url: string
  source: 'number' | 'client'
  reachable: boolean
  status_code?: number
  latency_ms?: number
  timeout_secs?: number
  redirect?: string
  body?: string
  error?: string
}
export const testWebhook = (clientId: number, number?: string) =>
  http.post<WebhookPing>('/admin/test/webhook', { client_id: clientId, number })

export const testSend = (from: string, to: string, text: string) =>
  http.post<{ log_id: string; from: string; to: string; client_id: number }>('/admin/test/send', { from, to, text })

// --- Clients ---
export const listClients = () => http.get<Client[]>('/clients')
export const createClient = (payload: ClientCreateRequest) => http.post<Client>('/clients', payload)
export const updateClient = (id: number, payload: ClientUpdateRequest) =>
  http.patch<{ message: string; client: Client }>(`/clients/${id}`, payload)
export const deleteClient = (id: number) => http.delete<{ status?: string }>(`/clients/${id}`)
export const reloadClients = () => http.post<{ status?: string }>('/clients/reload')
export const changeClientPassword = (id: number, newPassword: string) =>
  http.patch<{ status?: string }>(`/clients/${id}/password`, { new_password: newPassword })

export const getClientSettings = (id: number) => http.get<ClientSettings>(`/clients/${id}/settings`)
export const updateClientSettings = (id: number, payload: ClientSettingsUpdate) =>
  http.put<{ message: string; settings: ClientSettings }>(`/clients/${id}/settings`, payload)

// --- Numbers ---
export const addNumber = (clientId: number, number: string, carrier: string, tag?: string, group?: string) =>
  http.post(`/clients/${clientId}/numbers`, { number, carrier, tag, group })
export const updateNumber = (clientId: number, numberId: number, payload: NumberUpdateRequest) =>
  http.put(`/clients/${clientId}/numbers/${numberId}`, payload)
export const deleteNumber = (clientId: number, numberId: number) =>
  http.delete(`/clients/${clientId}/numbers/${numberId}`)

// --- Auto-reply ---
export const getAutoReply = (numberId: number) => http.get<AutoReplyConfig>(`/numbers/${numberId}/auto-reply`)
export const updateAutoReply = (numberId: number, payload: AutoReplyUpdate) =>
  http.put(`/numbers/${numberId}/auto-reply`, payload)

// --- Email delivery ---
export const getEmailDelivery = (numberId: number) =>
  http.get<EmailDeliveryConfig>(`/numbers/${numberId}/email-delivery`)
export const updateEmailDelivery = (numberId: number, payload: EmailDeliveryUpdate) =>
  http.put(`/numbers/${numberId}/email-delivery`, payload)

// --- API Keys ---
export const listApiKeys = (clientId: number) => http.get<TenantApiKey[]>(`/clients/${clientId}/api-keys`)
export const createApiKey = (clientId: number, payload: ApiKeyCreateRequest) =>
  http.post<ApiKeyCreateResponse>(`/clients/${clientId}/api-keys`, payload)
export const revokeApiKey = (clientId: number, keyId: number) =>
  http.delete(`/clients/${clientId}/api-keys/${keyId}`)

// --- Failover ---
export const listFailovers = (clientId: number) => http.get<Failover[]>(`/clients/${clientId}/failovers`)
export const addFailover = (clientId: number, fallbackClientId: number, priority: number) =>
  http.post(`/clients/${clientId}/failovers`, { fallback_client_id: fallbackClientId, priority })
export const updateFailover = (clientId: number, failoverId: number, payload: { priority?: number; enabled?: boolean }) =>
  http.put(`/clients/${clientId}/failovers/${failoverId}`, payload)
export const removeFailover = (clientId: number, failoverId: number) =>
  http.delete(`/clients/${clientId}/failovers/${failoverId}`)

// --- Legacy (SMPP + MM4) status ---
export const getLegacyStatus = (clientId: number) => http.get<LegacyStatus>(`/clients/${clientId}/legacy-status`)

// --- Admin portal ---
export const getOverview = (window: OverviewWindow) =>
  http.get<OverviewResponse>(`/admin/overview?window=${window}`)
export const getHealth = () => http.get<HealthResponse>('/admin/health')
export const listSessionEvents = (params: { client_id?: number; protocol?: string; limit?: number } = {}) => {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined) q.set(k, String(v))
  return http.get<{ sessions: SessionEvent[] }>(`/admin/sessions?${q}`)
}
export interface EventQuery {
  level?: string
  min_level?: string
  category?: string
  client_id?: number
  carrier?: string
  number?: string
  q?: string
  since_id?: number
  limit?: number
}
export const listOpsEvents = (params: EventQuery = {}) => {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined) q.set(k, String(v))
  return http.get<{ events: OpsEvent[] }>(`/admin/events?${q}`)
}

const qs = (params: Record<string, unknown>) => {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '') q.set(k, String(v))
  return q.toString()
}

export const getClient = (id: number) => http.get<Client>(`/clients/${id}`)
export const getClientUsage = (id: number) => http.get<ClientUsageResponse>(`/clients/${id}/usage`)
export const listClientSummaries = (window: OverviewWindow = '24h') =>
  http.get<{ window: OverviewWindow; clients: ClientSummary[] }>(`/admin/clients?window=${window}`)
export interface MessageQuery {
  client_id?: number
  number?: string
  log_id?: string
  carrier?: string
  direction?: string
  type?: string
  status?: MsgStatus[] | string
  reason?: string
  since?: string
  until?: string
  limit?: number
  before_id?: number
}

export interface AuditQuery {
  client_id?: number
  action?: string
  actor?: string
  q?: string
  outcome?: 'ok' | 'failed'
  since?: string
  limit?: number
  before_id?: number
}
export const listAudit = (params: AuditQuery = {}) =>
  http.get<{ entries: AuditEntry[]; next_before_id: number | null }>(`/admin/audit?${qs({ ...params })}`)

export const checkNumber = (number: string) =>
  http.get<NumberCheck>(`/admin/numbers/${encodeURIComponent(number)}/check`)

export const getMessageDetail = (logId: string) => http.get<MessageDetail>(`/admin/messages/${encodeURIComponent(logId)}`)

export const listMessages = (params: MessageQuery = {}) =>
  http.get<{ messages: AdminMessage[]; next_before_id: number | null }>(
    `/admin/messages?${qs({ ...params, status: Array.isArray(params.status) ? params.status.join(',') : params.status })}${
      // An empty reason is a real filter (rows with no reason), which qs() would drop.
      params.reason === '' ? '&reason=' : ''
    }`,
  )

export const moveNumber = (clientId: number, numberId: number, toClientId: number) =>
  http.post<{
    number: ClientNumber
    from_client_id: number
    to_client_id: number
    scoped_api_keys: { id: number; name: string }[]
  }>(`/clients/${clientId}/numbers/${numberId}/move`, { to_client_id: toClientId })
