<script setup lang="ts">
// Everything needed to answer "is this client OK?" without opening another tab.
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  getClientUsage,
  getLegacyStatus,
  listApiKeys,
  listClientSummaries,
  listAudit,
  listMessages,
  listSessionEvents,
} from '../../api'
import type {
  AuditEntry,
  AdminMessage,
  Client,
  ClientSummary,
  ClientUsage,
  LegacyStatus,
  PeriodUsage,
  SessionEvent,
  TenantApiKey,
} from '../../api/types'
import StatusIcon, { type StatusLevel } from '../dashboard/StatusIcon.vue'
import { isLegacy } from '../../utils/clients'
import { auditSummary } from '../../utils/audit'
import { compactNumber, percent, relativeTime } from '../../utils/format'

const props = defineProps<{ client: Client }>()
const emit = defineEmits<{ goto: [tab: 'numbers' | 'settings' | 'apikeys' | 'failover'] }>()

const legacy = computed(() => isLegacy(props.client))
const now = ref(Date.now())

const summary = ref<ClientSummary | null>(null)
const usage = ref<ClientUsage | null>(null)
const failures = ref<AdminMessage[]>([])
const sessions = ref<SessionEvent[]>([])
const status = ref<LegacyStatus | null>(null)
const keys = ref<TenantApiKey[]>([])
const loading = ref(true)
const partialError = ref(false)
const changes = ref<AuditEntry[]>([])

async function load() {
  now.value = Date.now()
  partialError.value = false
  const id = props.client.id
  // Each panel degrades on its own; one failing call doesn't blank the page.
  const soft = <T,>(p: Promise<T>) =>
    p.catch(() => {
      partialError.value = true
      return null
    })
  const [s, u, f, sess, st, k, ch] = await Promise.all([
    soft(listClientSummaries('24h')),
    soft(getClientUsage(id)),
    soft(listMessages({ client_id: id, status: ['failed', 'rejected'], limit: 8 })),
    legacy.value ? soft(listSessionEvents({ client_id: id, limit: 12 })) : null,
    legacy.value ? soft(getLegacyStatus(id)) : null,
    soft(listApiKeys(id)),
    soft(listAudit({ client_id: id, limit: 6 })),
  ])
  summary.value = s?.clients.find((c) => c.client_id === id) ?? null
  usage.value = u?.client ?? null
  failures.value = f?.messages ?? []
  sessions.value = sess?.sessions ?? []
  status.value = st
  keys.value = k ?? []
  changes.value = ch?.entries ?? []
  loading.value = false
}
onMounted(load)
defineExpose({ load })

// --- setup checklist: only what's missing ---
interface Todo {
  key: string
  text: string
  detail: string
  action?: { label: string; tab: 'numbers' | 'settings' | 'apikeys' }
}
const todos = computed<Todo[]>(() => {
  const c = props.client
  const out: Todo[] = []
  if (!c.numbers?.length) {
    out.push({
      key: 'numbers',
      text: 'Assign phone numbers',
      detail: 'Messages from or to a number only route to this client once the number is assigned here.',
      action: { label: 'Add numbers', tab: 'numbers' },
    })
  }
  if (!legacy.value && !c.settings?.default_webhook && !c.numbers?.some((n) => n.webhook)) {
    out.push({
      key: 'webhook',
      text: 'Set a webhook URL',
      detail: 'Without one, inbound messages for this app have nowhere to go.',
      action: { label: 'Open settings', tab: 'settings' },
    })
  }
  if (legacy.value && !loading.value && !sessions.value.length && !status.value?.online && !status.value?.mm4?.online) {
    out.push({
      key: 'bind',
      text: 'Waiting for the PBX to connect',
      detail: `No SMPP bind has been seen yet. It must come from ${c.address || 'the client’s address'} with username “${c.username}”.`,
    })
  }
  return out
})

// --- API keys expiring soon ---
const expiring = computed(() =>
  keys.value
    .filter((k) => k.active && k.expires_at)
    .map((k) => ({ key: k, days: (Date.parse(k.expires_at!) - now.value) / 86_400_000 }))
    .filter((x) => x.days < 14)
    .sort((a, b) => a.days - b.days),
)

// --- connection ---
interface ConnRow {
  label: string
  level: StatusLevel
  state: string
  detail?: string
}
const connRows = computed<ConnRow[]>(() => {
  if (!legacy.value) {
    const hook = props.client.settings?.default_webhook
    return [
      { label: 'REST API', level: 'ok', state: 'Sends through the API', detail: ((n) => (n ? `${n} active API key${n === 1 ? '' : 's'}` : 'No API keys yet'))(keys.value.filter((k) => k.active).length) },
      {
        label: 'Webhook',
        level: hook ? 'ok' : props.client.numbers?.some((n) => n.webhook) ? 'ok' : 'warn',
        state: hook ? 'Default set' : props.client.numbers?.some((n) => n.webhook) ? 'Per-number only' : 'Not set',
        detail: hook || undefined,
      },
    ]
  }
  const s = status.value
  if (!s) return []
  return [
    {
      label: 'SMPP',
      level: s.online ? 'ok' : 'critical',
      state: s.online ? 'Bound' : 'Not bound',
      detail: s.online ? s.ip : lastChange('smpp'),
    },
    {
      label: 'MM4',
      level: s.mm4?.online ? 'ok' : 'idle',
      state: s.mm4?.online ? `${s.mm4.active_sessions} session${s.mm4.active_sessions === 1 ? '' : 's'}` : 'No open session',
      detail: s.mm4?.online
        ? `active ${relativeTime(s.mm4.last_activity_at, now.value)}`
        : 'MM4 sessions open per message, so this is often idle.',
    },
  ]
})
function lastChange(protocol: string) {
  const e = sessions.value.find((x) => x.protocol === protocol)
  if (!e) return 'Never seen'
  return `${e.event === 'connect' ? 'Connected' : 'Dropped'} ${relativeTime(e.created_at, now.value)}`
}

// --- usage meters ---
const meters = computed(() => {
  const u = usage.value
  if (!u) return []
  const out: { label: string; p: PeriodUsage }[] = []
  for (const t of ['sms', 'mms'] as const) {
    for (const period of ['daily', 'monthly'] as const) {
      const p = u[t][period]
      if (p.limit > 0) out.push({ label: `${t.toUpperCase()} ${period}`, p })
    }
  }
  return out
})
function meterColor(ratio: number) {
  return ratio >= 1 ? '#dc3c3d' : ratio >= 0.8 ? '#fbb315' : '#338ced'
}

const failRate = computed(() => (summary.value?.messages ? summary.value.failed / summary.value.messages : 0))

const router = useRouter()
const traceLink = (m: AdminMessage) => ({
  name: 'messages',
  query: { client: String(m.client_id), status: 'problems', range: 'all', log: m.log_id },
})
function arrow(m: AdminMessage) {
  return `${m.from_number} → ${m.to_number}`
}
</script>

<template>
  <div class="space-y-4">
    <p v-if="partialError" class="text-xs text-amber-200">Some panels couldn’t load. Their data may be missing.</p>

    <!-- Setup checklist -->
    <section v-if="todos.length" aria-labelledby="todo-h" class="rounded-lg border border-amber-900/50 bg-amber-950/20">
      <h2 id="todo-h" class="border-b border-amber-900/40 px-4 py-2.5 text-sm font-semibold text-amber-100">
        Finish setting up
      </h2>
      <ul class="divide-y divide-amber-900/30">
        <li v-for="t in todos" :key="t.key" class="flex flex-wrap items-center gap-3 px-4 py-2.5">
          <StatusIcon level="warn" class="mt-0.5 self-start" />
          <div class="min-w-0 flex-1">
            <p class="text-sm text-slate-100">{{ t.text }}</p>
            <p class="text-xs text-slate-400">{{ t.detail }}</p>
          </div>
          <button
            v-if="t.action"
            type="button"
            class="rounded-md border border-slate-600 px-2.5 py-1 text-xs text-slate-200 hover:bg-slate-800"
            @click="emit('goto', t.action.tab)"
          >
            {{ t.action.label }}
          </button>
        </li>
      </ul>
    </section>

    <div class="grid gap-4 lg:grid-cols-3">
      <!-- Connection -->
      <section aria-labelledby="conn-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <div class="flex items-center justify-between border-b border-slate-800 px-4 py-2.5">
          <h2 id="conn-h" class="text-sm font-semibold text-slate-100">Connection</h2>
          <button type="button" class="text-xs text-slate-400 hover:text-slate-200" @click="load">Refresh</button>
        </div>
        <div v-if="loading" class="m-4 h-16 animate-pulse rounded bg-slate-800/50" />
        <ul v-else class="divide-y divide-slate-800/60">
          <li v-for="r in connRows" :key="r.label" class="flex gap-2.5 px-4 py-2.5">
            <StatusIcon :level="r.level" class="mt-0.5" />
            <div class="min-w-0">
              <p class="text-sm">
                <span class="font-medium text-slate-200">{{ r.label }}</span>
                <span class="ml-1.5 text-slate-400">{{ r.state }}</span>
              </p>
              <p v-if="r.detail" class="truncate text-xs text-slate-500" :title="r.detail">{{ r.detail }}</p>
            </div>
          </li>
          <li v-if="legacy && status?.failovers?.length" class="px-4 py-2.5">
            <p class="text-xs text-slate-500">If this client is offline, messages go to:</p>
            <ol class="mt-1 space-y-1">
              <li v-for="f in status.failovers" :key="f.username" class="flex items-center gap-2 text-sm">
                <StatusIcon :level="f.online ? 'ok' : 'idle'" :size="12" />
                <span class="text-slate-300">{{ f.name || f.username }}</span>
                <span class="text-xs text-slate-500">{{ f.online ? 'online' : 'offline' }}</span>
              </li>
            </ol>
          </li>
          <li v-else-if="legacy" class="px-4 py-2.5 text-xs text-slate-500">
            No failover set. Messages wait and retry while this client is offline.
            <button type="button" class="ml-1 text-indigo-300 hover:underline" @click="emit('goto', 'failover')">Add one</button>
          </li>
        </ul>
      </section>

      <!-- Traffic -->
      <section aria-labelledby="traffic-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <h2 id="traffic-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-100">
          Last 24 hours
        </h2>
        <div v-if="loading" class="m-4 h-16 animate-pulse rounded bg-slate-800/50" />
        <dl v-else class="grid grid-cols-2 gap-x-4 gap-y-3 px-4 py-3">
          <div>
            <dt class="text-xs text-slate-500">Sent</dt>
            <dd class="text-lg font-semibold tabular-nums text-slate-100">{{ compactNumber(summary?.outbound ?? 0) }}</dd>
          </div>
          <div>
            <dt class="text-xs text-slate-500">Received</dt>
            <dd class="text-lg font-semibold tabular-nums text-slate-100">{{ compactNumber(summary?.inbound ?? 0) }}</dd>
          </div>
          <div>
            <dt class="text-xs text-slate-500">Failed or rejected</dt>
            <dd class="text-lg font-semibold tabular-nums" :class="summary?.failed ? 'text-red-300' : 'text-slate-100'">
              {{ compactNumber(summary?.failed ?? 0) }}
              <span v-if="summary?.failed" class="text-xs font-normal text-slate-500">{{ percent(failRate) }}</span>
            </dd>
          </div>
          <div>
            <dt class="text-xs text-slate-500">Last message</dt>
            <dd class="pt-1 text-sm text-slate-300">
              {{ summary?.last_message_at ? relativeTime(summary.last_message_at, now) : 'None in 30 days' }}
            </dd>
          </div>
        </dl>
      </section>

      <!-- Limits -->
      <section aria-labelledby="limits-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <div class="flex items-center justify-between border-b border-slate-800 px-4 py-2.5">
          <h2 id="limits-h" class="text-sm font-semibold text-slate-100">Usage limits</h2>
          <button type="button" class="text-xs text-slate-400 hover:text-slate-200" @click="emit('goto', 'settings')">Edit</button>
        </div>
        <div v-if="loading" class="m-4 h-16 animate-pulse rounded bg-slate-800/50" />
        <p v-else-if="!meters.length" class="px-4 py-3 text-sm text-slate-500">
          No client-wide daily or monthly limits. Per-number limits still apply.
        </p>
        <ul v-else class="space-y-3 px-4 py-3">
          <li v-for="m in meters" :key="m.label">
            <div class="flex items-baseline justify-between text-xs">
              <span class="text-slate-400">{{ m.label }}</span>
              <span class="tabular-nums text-slate-300">
                {{ m.p.current_usage.toLocaleString() }} / {{ m.p.limit.toLocaleString() }}
              </span>
            </div>
            <div
              class="mt-1 h-1.5 rounded-full bg-slate-800"
              role="meter"
              :aria-label="m.label"
              :aria-valuenow="m.p.current_usage"
              aria-valuemin="0"
              :aria-valuemax="m.p.limit"
            >
              <div
                class="h-1.5 rounded-full"
                :style="{
                  width: `${Math.min(100, Math.max(2, (m.p.current_usage / m.p.limit) * 100))}%`,
                  background: meterColor(m.p.current_usage / m.p.limit),
                }"
              />
            </div>
          </li>
        </ul>
      </section>
    </div>

    <!-- Expiring keys -->
    <section v-if="expiring.length" class="rounded-lg border border-slate-800 bg-slate-900 px-4 py-2.5">
      <ul class="space-y-1">
        <li v-for="x in expiring" :key="x.key.id" class="flex items-center gap-2 text-sm">
          <StatusIcon :level="x.days < 0 ? 'critical' : 'warn'" />
          <span class="text-slate-200">API key “{{ x.key.name }}”</span>
          <span class="text-slate-400">
            {{ x.days < 0 ? 'expired' : 'expires' }} {{ relativeTime(x.key.expires_at!, now) }}
          </span>
          <button type="button" class="ml-auto text-xs text-indigo-300 hover:underline" @click="emit('goto', 'apikeys')">
            Manage keys
          </button>
        </li>
      </ul>
    </section>

    <div class="grid gap-4" :class="legacy ? 'lg:grid-cols-3' : ''">
      <!-- Recent failures -->
      <section aria-labelledby="fail-h" class="min-w-0 rounded-lg border border-slate-800 bg-slate-900" :class="legacy ? 'lg:col-span-2' : ''">
        <div class="flex items-center justify-between border-b border-slate-800 px-4 py-2.5">
          <h2 id="fail-h" class="text-sm font-semibold text-slate-100">Recent failures</h2>
          <span class="flex gap-3">
            <RouterLink :to="{ name: 'live', query: { client: String(client.id) } }" class="text-xs text-indigo-300 hover:underline">Watch live</RouterLink>
            <RouterLink
              :to="{ name: 'messages', query: { client: String(client.id), status: 'problems', range: 'all' } }"
              class="text-xs text-indigo-300 hover:underline"
            >
              All messages for this client
            </RouterLink>
          </span>
        </div>
        <div v-if="loading" class="m-4 h-24 animate-pulse rounded bg-slate-800/50" />
        <p v-else-if="!failures.length" class="flex items-center gap-2 px-4 py-4 text-sm text-slate-400">
          <StatusIcon level="ok" /> No failed or rejected messages on record.
        </p>
        <div v-else class="overflow-x-auto">
          <table class="w-full text-left text-sm">
            <thead class="text-xs text-slate-500">
              <tr class="border-b border-slate-800">
                <th scope="col" class="px-4 py-2 font-medium">When</th>
                <th scope="col" class="px-4 py-2 font-medium">Message</th>
                <th scope="col" class="px-4 py-2 font-medium">Why</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-slate-800/60">
              <tr
                v-for="m in failures"
                :key="m.id"
                class="cursor-pointer align-top hover:bg-slate-800/40"
                @click="router.push(traceLink(m))"
              >
                <td class="whitespace-nowrap px-4 py-2 text-xs text-slate-400" :title="new Date(m.received_timestamp).toLocaleString()">
                  {{ relativeTime(m.received_timestamp, now) }}
                </td>
                <td class="whitespace-nowrap px-4 py-2 text-xs">
                  <span class="text-slate-300">{{ m.direction === 'outbound' ? 'Sent' : 'Received' }} {{ m.type.toUpperCase() }}</span>
                  <span class="block font-mono text-slate-500">{{ arrow(m) }}</span>
                </td>
                <td class="px-4 py-2 text-xs">
                  <span :class="m.status === 'rejected' ? 'text-amber-200' : 'text-red-200'">
                    {{ m.status === 'rejected' ? 'Rejected' : 'Failed' }}
                  </span>
                  <span class="block text-slate-400">{{ m.status_reason || 'No reason recorded' }}</span>
                  <RouterLink
                    :to="traceLink(m)"
                    class="block font-mono text-[11px] text-slate-500 hover:text-indigo-300 hover:underline"
                    :aria-label="`See what happened to message ${m.log_id}`"
                    @click.stop
                  >
                    {{ m.log_id }}
                  </RouterLink>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <!-- Connection history -->
      <section v-if="legacy" aria-labelledby="hist-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <h2 id="hist-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-100">
          Connection history
        </h2>
        <div v-if="loading" class="m-4 h-24 animate-pulse rounded bg-slate-800/50" />
        <p v-else-if="!sessions.length" class="px-4 py-4 text-sm text-slate-500">No connects or drops recorded yet.</p>
        <ol v-else class="space-y-2 px-4 py-3">
          <li v-for="e in sessions" :key="e.id" class="flex gap-2.5 text-sm">
            <StatusIcon :level="e.event === 'connect' ? 'ok' : 'warn'" :size="12" class="mt-1" />
            <div class="min-w-0">
              <p class="text-slate-300">
                {{ e.protocol.toUpperCase() }} {{ e.event === 'connect' ? 'connected' : 'dropped' }}
              </p>
              <p class="text-xs text-slate-500" :title="new Date(e.created_at).toLocaleString()">
                {{ relativeTime(e.created_at, now) }}<template v-if="e.ip"> · {{ e.ip }}</template>
              </p>
            </div>
          </li>
        </ol>
      </section>
    </div>

    <!-- Recent changes -->
    <section aria-labelledby="chg-h" class="rounded-lg border border-slate-800 bg-slate-900">
      <div class="flex items-center justify-between border-b border-slate-800 px-4 py-2.5">
        <h2 id="chg-h" class="text-sm font-semibold text-slate-100">Recent changes</h2>
        <RouterLink :to="{ name: 'activity', query: { client: String(client.id) } }" class="text-xs text-indigo-300 hover:underline">
          All changes to this client
        </RouterLink>
      </div>
      <div v-if="loading" class="m-4 h-16 animate-pulse rounded bg-slate-800/50" />
      <p v-else-if="!changes.length" class="px-4 py-4 text-sm text-slate-500">No changes recorded yet.</p>
      <ul v-else class="divide-y divide-slate-800/60">
        <li v-for="e in changes" :key="e.id" class="flex items-baseline gap-3 px-4 py-2 text-sm">
          <StatusIcon v-if="e.status >= 400" level="critical" :size="12" class="self-center" />
          <span class="min-w-0 flex-1 truncate" :class="e.status >= 400 ? 'text-slate-400' : 'text-slate-200'">
            {{ auditSummary(e) }}<span v-if="e.status >= 400" class="text-red-300"> (failed)</span>
          </span>
          <span class="shrink-0 text-xs text-slate-500" :title="new Date(e.created_at).toLocaleString()">
            {{ e.actor }} · {{ relativeTime(e.created_at, now) }}
          </span>
        </li>
      </ul>
    </section>
  </div>
</template>
