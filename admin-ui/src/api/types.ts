// TypeScript interfaces mirroring the Go gateway JSON models.

export interface Carrier {
  id: number
  name: string
  type: string
  uuid?: string
  profile_id?: string
  /** Inbound and status-callback URL; relative unless SERVER_ADDRESS is set. */
  inbound_url?: string
  number_count?: number
  status?: CarrierStatus
  health?: CarrierHealth
}

export interface CarrierCreateRequest {
  name: string
  type: string
  username?: string
  password: string
  profile_id?: string
}

export interface CarrierUpdateRequest {
  username?: string
  password?: string
  profile_id?: string
}

export interface NumberSettings {
  id?: number
  number_id?: number
  sms_burst_limit: number
  sms_daily_limit: number
  sms_monthly_limit: number
  mms_burst_limit: number
  mms_daily_limit: number
  mms_monthly_limit: number
  limit_both: boolean
  auto_reply_enabled: boolean
  auto_reply_message: string
  auto_reply_cooldown_secs: number
  email_delivery_enabled: boolean
  email_delivery_addresses: string
  email_delivery_mode: string
}

export interface ClientNumber {
  id: number
  client_id: number
  number: string
  carrier: string
  tag: string
  group: string
  ignore_stop_cmd_sending: boolean
  webhook: string
  settings?: NumberSettings | null
}

export interface ClientSettings {
  id?: number
  client_id?: number
  auth_method: string
  api_format: string
  disable_message_splitting: boolean
  webhook_retries: number
  webhook_timeout_secs: number
  include_raw_segments: boolean
  default_webhook: string
  sms_burst_limit: number
  sms_daily_limit: number
  sms_monthly_limit: number
  mms_burst_limit: number
  mms_daily_limit: number
  mms_monthly_limit: number
  limit_both: boolean
}

export interface Client {
  id: number
  username: string
  name: string
  address: string
  type: string
  timezone: string
  log_privacy: boolean
  settings?: ClientSettings | null
  numbers: ClientNumber[]
}

export interface ClientCreateRequest {
  username: string
  password: string
  name: string
  type: string
  address?: string
}

export interface ClientUpdateRequest {
  name?: string
  type?: string
  address?: string
}

export interface ClientSettingsUpdate {
  auth_method?: string
  api_format?: string
  disable_message_splitting?: boolean
  webhook_retries?: number
  webhook_timeout_secs?: number
  include_raw_segments?: boolean
  default_webhook?: string
  sms_burst_limit?: number
  sms_daily_limit?: number
  sms_monthly_limit?: number
  mms_burst_limit?: number
  mms_daily_limit?: number
  mms_monthly_limit?: number
  limit_both?: boolean
}

export interface NumberUpdateRequest {
  carrier?: string
  tag?: string
  group?: string
  webhook?: string
  ignore_stop_cmd_sending?: boolean
  auto_reply_enabled?: boolean
  auto_reply_message?: string
  auto_reply_cooldown_secs?: number
  email_delivery_enabled?: boolean
  email_delivery_addresses?: string
  email_delivery_mode?: string
}

export interface AutoReplyConfig {
  number: string
  number_id: number
  master_enabled: boolean
  enabled: boolean
  effective_enabled: boolean
  suppressed_by_stop: boolean
  message: string
  effective_message: string
  cooldown_secs: number
  env_default_fallback?: string
}

export interface AutoReplyUpdate {
  enabled?: boolean
  message?: string
  cooldown_secs?: number
}

export interface EmailDeliveryConfig {
  number: string
  number_id: number
  master_enabled: boolean
  smtp_configured: boolean
  enabled: boolean
  effective_enabled: boolean
  addresses: string
  effective_addresses: string[]
  mode: string
}

export interface EmailDeliveryUpdate {
  enabled?: boolean
  addresses?: string
  mode?: string
}

export interface ApiKeyNumber {
  id: number
  api_key_id: number
  client_number_id: number
  number?: string
}

export interface TenantApiKey {
  id: number
  client_id?: number
  name: string
  key_prefix: string
  scopes: string
  rate_limit: number
  active: boolean
  expires_at?: string | null
  last_used_at?: string | null
  created_at?: string
  allowed_numbers?: ApiKeyNumber[]
}

export interface ApiKeyCreateRequest {
  name: string
  scopes: string
  rate_limit: number
  expires_in_days: number
  allowed_number_ids: number[]
}

export interface ApiKeyCreateResponse extends TenantApiKey {
  key: string
}

export interface Failover {
  id: number
  primary_client_id?: number
  fallback_client_id: number
  fallback_client_name?: string
  fallback_client_username?: string
  priority: number
  enabled: boolean
  fallback_online?: boolean
}

export interface LegacyStatus {
  online: boolean
  ip?: string
  failovers?: { username: string; name: string; priority: number; online: boolean }[]
  mm4?: {
    online: boolean
    active_sessions: number
    first_connect_at: string
    last_activity_at: string
  }
}

export interface StatsResponse {
  smpp_connected_clients: number
  smpp_clients: { username: string; ip_address: string; last_seen: string }[]
  mm4_connected_clients: number
  mm4_clients: {
    client_id: string
    username: string
    active_sessions: number
    first_connect_at: string
    last_activity_at: string
  }[]
}

// --- Admin portal (see docs/api_reference.md, "Admin Portal") ---

export type OverviewWindow = '1h' | '6h' | '24h' | '7d' | '30d'
export type MsgStatus = 'sent' | 'delivered' | 'failed' | 'rejected'

export interface OverviewTotals {
  total: number
  outbound: number
  inbound: number
  sms: number
  mms: number
  sent: number
  delivered: number
  failed: number
  rejected: number
  failure_rate: number
}

export interface OverviewBucket {
  t: string
  outbound: number
  inbound: number
  failed: number
}

export interface OverviewResponse {
  window: OverviewWindow
  since: string
  until: string
  bucket_seconds: number
  totals: OverviewTotals
  previous: OverviewTotals
  series: OverviewBucket[]
  top_failing_clients: { client_id: number; username?: string; name?: string; failures: number }[]
  top_failure_reasons: { reason: string; count: number }[]
  carriers: { carrier: string; total: number; failed: number; delivered: number }[]
  live: { smpp_sessions: number; mm4_clients: number; retrying: number; errors_last_hour: number }
}

export interface CarrierHealth {
  name: string
  successes: number
  failures: number
  last_success_at?: string
  last_failure_at?: string
  last_error?: string
  last_inbound_at?: string
  inbound_count: number
  last_status_callback_at?: string
}

export type CarrierStatus = 'ok' | 'degraded' | 'idle' | 'down'

export interface HealthResponse {
  status: 'ok' | 'degraded' | 'down'
  server_id: string
  started_at: string
  uptime_seconds: number
  database: { status: 'ok' | 'down'; latency_ms?: number; error?: string; open_connections?: number; in_use?: number }
  carriers: { name: string; type: string; status: CarrierStatus; health: CarrierHealth }[]
  smtp: { enabled: boolean; configured: boolean; status: 'ok' | 'misconfigured' }
  loki: { enabled: boolean }
  smpp: { sessions: number }
  mm4: { clients: number }
  retrying: number
}

export interface SessionEvent {
  id: number
  client_id: number
  username: string
  protocol: 'smpp' | 'mm4'
  event: 'connect' | 'disconnect'
  ip?: string
  server_id: string
  created_at: string
}

export interface OpsEvent {
  id: number
  time: string
  level: 'info' | 'warn' | 'error'
  category: 'message' | 'session' | 'carrier' | 'admin'
  message: string
  log_id?: string
  client_id?: number
  client?: string
  carrier?: string
  number?: string
  /** Other party of a message event. */
  peer?: string
  /** Receiving client of a client-to-client message. */
  to_client_id?: number
  /** A successful message: sent live only, never kept in history. */
  traffic?: boolean
}

export interface LimitUse {
  type: 'sms' | 'mms'
  period: 'daily' | 'monthly'
  used: number
  limit: number
  ratio: number
}

export interface ClientSummary {
  client_id: number
  messages: number
  outbound: number
  inbound: number
  /** failed + rejected */
  failed: number
  last_message_at?: string
  limit_use?: LimitUse
}

export interface PeriodUsage {
  current_usage: number
  limit: number
  remaining: number | null
}

/** GET /clients/{id}/usage: client-wide usage plus per-number daily usage. */
export interface ClientUsageResponse {
  client: ClientUsage
  numbers: { number: string; direction: string; limit_both: boolean; sms: PeriodUsage; mms: PeriodUsage }[]
}

export interface ClientUsage {
  username: string
  type: string
  sms: { burst: PeriodUsage; daily: PeriodUsage; monthly: PeriodUsage }
  mms: { burst: PeriodUsage; daily: PeriodUsage; monthly: PeriodUsage }
}

export interface AdminMessage {
  id: number
  client_id: number
  client_username?: string
  client_name?: string
  to_number: string
  from_number: string
  received_timestamp: string
  type: 'sms' | 'mms'
  carrier?: string
  log_id: string
  direction: 'inbound' | 'outbound'
  delivery_method: string
  total_segments: number
  status: MsgStatus
  status_reason?: string
  retry_count: number
  internal?: boolean
  server_id?: string
  from_client_type?: string
  to_client_type?: string
  source_ip?: string
  encoding?: string
  original_bytes_length?: number
  original_size_bytes?: number
  transcoded_size_bytes?: number
  media_count?: number
  transcoding_performed?: boolean
  failover_client_id?: number | null
  carrier_msg_id?: string
  updated_at?: string
}

export interface AuditEntry {
  id: number
  created_at: string
  actor: string
  ip: string
  method: string
  path: string
  route: string
  action: string
  client_id?: number | null
  target_label?: string
  summary: string
  details?: string
  changes?: string
  status: number
}

export interface MessageDetail {
  log_id: string
  records: AdminMessage[]
  events: OpsEvent[]
  log_link: string
}

export type CheckLevel = 'ok' | 'info' | 'warn' | 'critical'

export interface NumberCheckItem {
  key: string
  direction: 'inbound' | 'outbound' | 'both'
  level: CheckLevel
  title: string
  detail?: string
}

export interface NumberCheck {
  number: string
  assigned: boolean
  summary: { inbound: CheckLevel; outbound: CheckLevel }
  checks: NumberCheckItem[]
  messages: AdminMessage[]
  events: OpsEvent[]
  client?: { id: number; name: string; username: string; type: string }
  number_id?: number
  stored_number?: string
  carrier?: string
  tag?: string
  group?: string
  failovers?: { client_id: number; name: string; priority: number; online: boolean }[]
  limits?: { type: string; period: string; scope: string; used: number; limit: number; resets?: string }[]
  opted_out?: { number: string; last_blocked_at: string }[]
  failed_24h?: number
}
