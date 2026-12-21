<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  getHealth,
  getOverview,
  getStats,
  listClients,
  listSessionEvents,
  reloadCarriers,
  reloadClients,
} from '../api'
import type {
  Client,
  HealthResponse,
  OverviewResponse,
  OverviewWindow,
  SessionEvent,
  StatsResponse,
} from '../api/types'
import LineChart from '../components/charts/LineChart.vue'
import ColumnChart from '../components/charts/ColumnChart.vue'
import AttentionList, { type AttentionItem } from '../components/dashboard/AttentionList.vue'
import ConnectionsTable from '../components/dashboard/ConnectionsTable.vue'
import HealthStrip from '../components/dashboard/HealthStrip.vue'
import KpiRow from '../components/dashboard/KpiRow.vue'
import StatusIcon from '../components/dashboard/StatusIcon.vue'
import { useToastStore } from '../stores/toast'
import { compactNumber, errorMessage, percent, relativeTime } from '../utils/format'

const REFRESH_MS = 30_000

// Series colors, validated for CVD separation and contrast on the slate-900 surface.
const OUTBOUND = '#338ced'
const INBOUND = '#e76624'
const FAILED = '#dc3c3d' // reserved status: critical

const toasts = useToastStore()
const route = useRoute()
const router = useRouter()

// --- window (kept in the URL so a view can be shared) ---
const windows: { key: OverviewWindow; label: string; long: string }[] = [
  { key: '1h', label: '1h', long: 'hour' },
  { key: '6h', label: '6h', long: '6 hours' },
  { key: '24h', label: '24h', long: '24 hours' },
  { key: '7d', label: '7d', long: '7 days' },
  { key: '30d', label: '30d', long: '30 days' },
]
const windowKey = computed<OverviewWindow>(() => {
  const q = route.query.window
  return windows.some((w) => w.key === q) ? (q as OverviewWindow) : '24h'
})
/** Link to the message explorer showing this window's failures. */
function failuresLink(extra: Record<string, string> = {}) {
  return { name: 'messages', query: { status: 'problems', range: windowKey.value === '24h' ? undefined : windowKey.value, ...extra } }
}
const windowLong = computed(() => windows.find((w) => w.key === windowKey.value)!.long)
function setWindow(w: OverviewWindow) {
  router.replace({ query: { ...route.query, window: w === '24h' ? undefined : w } })
}

// --- data ---
const overview = ref<OverviewResponse | null>(null)
const health = ref<HealthResponse | null>(null)
const stats = ref<StatsResponse | null>(null)
const clients = ref<Client[]>([])
const sessions = ref<SessionEvent[]>([])

const loading = ref(true)
const refreshing = ref(false)
const lastUpdated = ref<number | null>(null)
const refreshError = ref('')
const now = ref(Date.now())

async function load() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    const [o, h, s, c, sess] = await Promise.all([
      getOverview(windowKey.value),
      getHealth(),
      getStats(),
      listClients(),
      listSessionEvents({ limit: 300 }),
    ])
    overview.value = o
    health.value = h
    stats.value = s
    clients.value = c ?? []
    sessions.value = sess?.sessions ?? []
    lastUpdated.value = Date.now()
    refreshError.value = ''
  } catch (e) {
    // Keep showing the last good data; only toast the first failure in a row.
    if (!refreshError.value) toasts.error(errorMessage(e))
    refreshError.value = errorMessage(e)
  } finally {
    refreshing.value = false
    loading.value = false
  }
}

watch(windowKey, () => {
  overview.value = null
  load()
})

// --- auto-refresh: paused by the user, or while the tab is hidden ---
const paused = ref(false)
let refreshTimer: number | undefined
let clockTimer: number | undefined
function schedule() {
  window.clearInterval(refreshTimer)
  if (!paused.value && !document.hidden) refreshTimer = window.setInterval(load, REFRESH_MS)
}
function onVisibility() {
  if (!document.hidden && !paused.value && lastUpdated.value && Date.now() - lastUpdated.value > REFRESH_MS) load()
  schedule()
}
function togglePause() {
  paused.value = !paused.value
  if (!paused.value) load()
  schedule()
}
onMounted(() => {
  load()
  schedule()
  clockTimer = window.setInterval(() => (now.value = Date.now()), 5_000)
  document.addEventListener('visibilitychange', onVisibility)
})
onBeforeUnmount(() => {
  window.clearInterval(refreshTimer)
  window.clearInterval(clockTimer)
  document.removeEventListener('visibilitychange', onVisibility)
})

const reloading = ref(false)
async function reloadAll() {
  reloading.value = true
  try {
    await reloadClients()
    await reloadCarriers()
    toasts.success('Clients and carriers reloaded from the database.')
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    reloading.value = false
  }
}

// --- chart formatting ---
const longWindow = computed(() => windowKey.value === '7d' || windowKey.value === '30d')
function fmtX(t: string) {
  const d = new Date(t)
  return longWindow.value
    ? d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
    : d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
}
function fmtTooltipX(t: string) {
  return new Date(t).toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
}
const series = computed(() => (overview.value?.series ?? []) as unknown as Record<string, number | string>[])
const hasTraffic = computed(() => (overview.value?.totals.total ?? 0) > 0)
const hasFailures = computed(() => (overview.value?.series ?? []).some((b) => b.failed > 0))
const showTable = ref(false)

const reasons = computed(() => overview.value?.top_failure_reasons ?? [])
const maxReason = computed(() => Math.max(1, ...reasons.value.map((r) => r.count)))

const carrierRows = computed(() => {
  const vol = new Map((overview.value?.carriers ?? []).map((c) => [c.carrier, c]))
  return (health.value?.carriers ?? []).map((c) => ({ ...c, volume: vol.get(c.name) }))
})

// --- needs attention ---
const attention = computed<AttentionItem[]>(() => {
  const items: AttentionItem[] = []
  const h = health.value
  const o = overview.value

  if (h?.database.status === 'down') {
    items.push({ key: 'db', level: 'critical', title: 'Database unreachable', detail: h.database.error })
  }
  for (const c of h?.carriers ?? []) {
    if (c.status === 'down') {
      items.push({ key: `c-${c.name}`, level: 'critical', title: `${c.name} carrier isn't loaded`, to: { name: 'carriers' } })
    } else if (c.status === 'degraded') {
      items.push({
        key: `c-${c.name}`,
        level: 'warn',
        title: `${c.name}: last send failed ${relativeTime(c.health.last_failure_at, now.value)}`,
        detail: c.health.last_error,
        to: { name: 'carriers' },
      })
    }
  }
  if (h?.smtp.status === 'misconfigured') {
    items.push({
      key: 'smtp',
      level: 'warn',
      title: 'Email delivery is on, but SMTP isn’t configured',
      detail: 'Set SMTP_HOST and SMTP_FROM, then restart the gateway.',
    })
  }
  if (o && o.totals.total >= 20 && o.totals.failure_rate >= 0.02) {
    items.push({
      key: 'rate',
      level: o.totals.failure_rate >= 0.1 ? 'critical' : 'warn',
      title: `${percent(o.totals.failure_rate)} of messages failed in the last ${windowLong.value}`,
      detail: reasons.value[0] ? `Most common: ${reasons.value[0].reason}` : undefined,
      to: failuresLink(),
    })
  }

  // Legacy clients whose latest session change was a disconnect and that are not fully connected now.
  const byUsername = new Map(clients.value.map((c) => [c.username, c]))
  const smppUp = new Set((stats.value?.smpp_clients ?? []).map((s) => s.username))
  const mm4Up = new Set((stats.value?.mm4_clients ?? []).map((m) => m.username))
  const seen = new Set<string>()
  for (const e of sessions.value) {
    const k = `${e.username}/${e.protocol}`
    if (seen.has(k)) continue
    seen.add(k)
    const up = e.protocol === 'smpp' ? smppUp.has(e.username) : mm4Up.has(e.username)
    const ageH = (now.value - new Date(e.created_at).getTime()) / 3_600_000
    const c = byUsername.get(e.username)
    if (e.event === 'disconnect' && !up && ageH < 24 && c) {
      items.push({
        key: `drop-${k}`,
        level: 'warn',
        title: `${c.name || c.username}: ${e.protocol.toUpperCase()} dropped ${relativeTime(e.created_at, now.value)}`,
        detail: e.ip ? `Last connected from ${e.ip}` : undefined,
        to: { name: 'client-detail', params: { id: c.id } },
      })
    }
  }

  // Only clients with a meaningful number of failures; the rest show in the KPIs.
  for (const f of (o?.top_failing_clients ?? []).filter((f) => f.failures >= 5)) {
    items.push({
      key: `fail-${f.client_id}`,
      level: 'warn',
      title: `${f.name || f.username || `Client ${f.client_id}`}: ${compactNumber(f.failures)} failed message${f.failures === 1 ? '' : 's'}`,
      detail: `In the last ${windowLong.value}`,
      to: failuresLink({ client: String(f.client_id) }),
    })
  }
  if (o?.live.retrying) {
    items.push({
      key: 'retrying',
      level: 'warn',
      title: `${o.live.retrying} message${o.live.retrying === 1 ? ' is' : 's are'} waiting to retry`,
    })
  }
  // Critical first, keep insertion order otherwise.
  return items.sort((a, b) => (a.level === b.level ? 0 : a.level === 'critical' ? -1 : 1))
})

const updatedText = computed(() => {
  if (!lastUpdated.value) return ''
  return `Updated ${relativeTime(new Date(lastUpdated.value).toISOString(), now.value)}`
})
</script>

<template>
  <div class="space-y-4">
    <!-- Header -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <h1 class="text-xl font-bold text-slate-100">Dashboard</h1>
      <div class="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Time window" class="flex rounded-md border border-slate-700 p-0.5">
          <button
            v-for="w in windows"
            :key="w.key"
            type="button"
            class="rounded px-2.5 py-1 text-xs tabular-nums focus-visible:outline-2 focus-visible:outline-indigo-500"
            :class="windowKey === w.key ? 'bg-slate-700 text-slate-100' : 'text-slate-400 hover:text-slate-200'"
            :aria-pressed="windowKey === w.key"
            @click="setWindow(w.key)"
          >
            {{ w.label }}
          </button>
        </div>
        <span class="flex items-center gap-1.5 text-xs" aria-live="polite">
          <template v-if="refreshError">
            <StatusIcon level="warn" :size="12" />
            <span class="text-amber-200" :title="refreshError">Couldn’t refresh</span>
          </template>
          <span v-else class="text-slate-500">{{ refreshing && !loading ? 'Refreshing…' : updatedText }}</span>
        </span>
        <button
          type="button"
          class="rounded-md border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800"
          :aria-pressed="paused"
          :title="paused ? 'Auto-refresh is paused' : `Refreshes every ${REFRESH_MS / 1000}s`"
          @click="togglePause"
        >
          {{ paused ? 'Resume auto-refresh' : 'Pause' }}
        </button>
        <button
          type="button"
          class="rounded-md border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800 disabled:opacity-50"
          :disabled="refreshing"
          @click="load"
        >
          Refresh
        </button>
        <button
          type="button"
          class="rounded-md border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800 disabled:opacity-50"
          :disabled="reloading"
          title="Re-read clients and carriers from the database. Only needed after editing the database directly."
          @click="reloadAll"
        >
          {{ reloading ? 'Reloading…' : 'Reload from database' }}
        </button>
      </div>
    </div>

    <!-- Initial load skeleton -->
    <template v-if="loading">
      <div class="h-11 animate-pulse rounded-lg bg-slate-900" />
      <div class="h-28 animate-pulse rounded-lg bg-slate-900" />
      <div class="grid gap-4 lg:grid-cols-3">
        <div class="h-96 animate-pulse rounded-lg bg-slate-900 lg:col-span-2" />
        <div class="h-96 animate-pulse rounded-lg bg-slate-900" />
      </div>
    </template>

    <div
      v-else-if="!overview && !health && refreshError"
      class="rounded-lg border border-red-900/60 bg-red-950/40 px-4 py-3 text-sm text-red-200"
    >
      Couldn’t load the dashboard: {{ refreshError }}. If this gateway was just upgraded, check that it’s running the
      version with the /admin endpoints.
    </div>

    <template v-else>
      <HealthStrip v-if="health" :health="health" :now="now" />
      <KpiRow v-if="overview" :overview="overview" :window-label="windowLong" />
      <div v-else class="h-28 animate-pulse rounded-lg bg-slate-900" />

      <div class="grid gap-4 lg:grid-cols-3">
        <!-- Traffic -->
        <section
          aria-labelledby="traffic-heading"
          class="min-w-0 rounded-lg border border-slate-800 bg-slate-900 lg:col-span-2"
        >
          <div class="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 px-4 py-3">
            <h2 id="traffic-heading" class="text-sm font-semibold text-slate-100">Traffic</h2>
            <div class="flex items-center gap-4 text-xs text-slate-400">
              <span class="flex items-center gap-1.5"><span class="h-0.5 w-3 rounded-full" :style="{ background: OUTBOUND }" />Outbound</span>
              <span class="flex items-center gap-1.5"><span class="h-0.5 w-3 rounded-full" :style="{ background: INBOUND }" />Inbound</span>
              <button
                type="button"
                class="text-slate-400 underline decoration-slate-600 underline-offset-2 hover:text-slate-200"
                :aria-expanded="showTable"
                @click="showTable = !showTable"
              >
                {{ showTable ? 'Show chart' : 'Show table' }}
              </button>
            </div>
          </div>

          <div v-if="!overview" class="m-4 h-72 animate-pulse rounded bg-slate-800/40" />
          <div v-else-if="showTable" class="max-h-96 overflow-y-auto">
            <table class="w-full text-right text-xs tabular-nums">
              <thead class="sticky top-0 bg-slate-900 text-slate-500">
                <tr class="border-b border-slate-800">
                  <th scope="col" class="px-4 py-2 text-left font-medium">Period starting</th>
                  <th scope="col" class="px-4 py-2 font-medium">Outbound</th>
                  <th scope="col" class="px-4 py-2 font-medium">Inbound</th>
                  <th scope="col" class="px-4 py-2 font-medium">Failed</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-slate-800/60 text-slate-300">
                <tr v-for="b in [...overview.series].reverse()" :key="b.t">
                  <td class="px-4 py-1.5 text-left text-slate-400">{{ fmtTooltipX(b.t) }}</td>
                  <td class="px-4 py-1.5">{{ b.outbound.toLocaleString() }}</td>
                  <td class="px-4 py-1.5">{{ b.inbound.toLocaleString() }}</td>
                  <td class="px-4 py-1.5" :class="b.failed ? 'text-red-300' : ''">{{ b.failed.toLocaleString() }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-else class="px-2 pb-2 pt-3">
            <p v-if="!hasTraffic" class="px-2 pb-2 text-xs text-slate-500">
              No messages in the last {{ windowLong }}.
            </p>
            <LineChart
              :points="series"
              :series="[
                { key: 'outbound', label: 'outbound', color: OUTBOUND },
                { key: 'inbound', label: 'inbound', color: INBOUND },
              ]"
              :format-x="fmtX"
              :format-tooltip-x="fmtTooltipX"
              :height="220"
              partial-last
              :label="`Outbound and inbound messages over the last ${windowLong}. Use Show table for values.`"
            />
            <div class="mt-3 flex items-baseline justify-between px-2">
              <h3 class="text-xs font-medium text-slate-300">Failed and rejected</h3>
              <span v-if="!hasFailures" class="flex items-center gap-1.5 text-xs text-slate-500">
                <StatusIcon level="ok" :size="12" /> None in this window
              </span>
            </div>
            <ColumnChart
              :points="series"
              value-key="failed"
              value-label="failed"
              :color="FAILED"
              :format-x="fmtX"
              :format-tooltip-x="fmtTooltipX"
              :height="110"
              :label="`Failed and rejected messages over the last ${windowLong}`"
            />
          </div>
        </section>

        <AttentionList :items="attention" class="max-h-[34rem] lg:max-h-none" />
      </div>

      <div class="grid gap-4 lg:grid-cols-2">
        <!-- Failure reasons -->
        <section aria-labelledby="reasons-heading" class="min-w-0 rounded-lg border border-slate-800 bg-slate-900">
          <h2 id="reasons-heading" class="border-b border-slate-800 px-4 py-3 text-sm font-semibold text-slate-100">
            Why messages failed
          </h2>
          <p v-if="!reasons.length" class="flex items-center gap-2 px-4 py-6 text-sm text-slate-400">
            <StatusIcon level="ok" /> No failures in the last {{ windowLong }}.
          </p>
          <ul v-else class="space-y-3 px-4 py-3">
            <li v-for="r in reasons" :key="r.reason">
              <RouterLink
                :to="failuresLink({ reason: r.reason })"
                class="group -mx-2 block rounded px-2 py-1 hover:bg-slate-800/50 focus-visible:outline-2 focus-visible:outline-indigo-500"
                :aria-label="`Show messages that failed with: ${r.reason || 'no reason recorded'}`"
              >
                <div class="flex items-baseline justify-between gap-3 text-sm">
                  <span class="min-w-0 truncate text-slate-300 group-hover:text-slate-100" :title="r.reason">{{ r.reason || 'No reason recorded' }}</span>
                  <span class="shrink-0 font-medium tabular-nums text-slate-100">{{ r.count.toLocaleString() }}</span>
                </div>
                <div class="mt-1 h-1 rounded-full bg-slate-800">
                  <div
                    class="h-1 rounded-full"
                    :style="{ width: `${Math.max(2, (r.count / maxReason) * 100)}%`, background: FAILED }"
                  />
                </div>
              </RouterLink>
            </li>
          </ul>
        </section>

        <!-- Carriers -->
        <section aria-labelledby="carriers-heading" class="min-w-0 rounded-lg border border-slate-800 bg-slate-900">
          <div class="flex items-center justify-between border-b border-slate-800 px-4 py-3">
            <h2 id="carriers-heading" class="text-sm font-semibold text-slate-100">Carriers</h2>
            <RouterLink :to="{ name: 'carriers' }" class="text-xs text-slate-400 hover:text-slate-200">Manage</RouterLink>
          </div>
          <p v-if="!carrierRows.length" class="px-4 py-6 text-sm text-slate-500">
            No carriers configured. Add one under Carriers.
          </p>
          <div v-else class="overflow-x-auto">
            <table class="w-full text-left text-sm">
              <thead class="text-xs text-slate-500">
                <tr class="border-b border-slate-800">
                  <th scope="col" class="px-4 py-2 font-medium">Carrier</th>
                  <th scope="col" class="px-4 py-2 text-right font-medium">Messages</th>
                  <th scope="col" class="px-4 py-2 text-right font-medium">Failed</th>
                  <th scope="col" class="px-4 py-2 text-right font-medium">Delivered</th>
                  <th scope="col" class="px-4 py-2 font-medium">Last webhook</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-slate-800/60">
                <tr v-for="c in carrierRows" :key="c.name">
                  <td class="px-4 py-2">
                    <span class="flex items-center gap-2" :title="c.health.last_error ? `Last error: ${c.health.last_error}` : undefined">
                      <StatusIcon
                        :level="c.status === 'ok' ? 'ok' : c.status === 'degraded' ? 'warn' : c.status === 'down' ? 'critical' : 'idle'"
                      />
                      <span class="text-slate-200">{{ c.name }}</span>
                    </span>
                  </td>
                  <td class="px-4 py-2 text-right tabular-nums text-slate-300">{{ compactNumber(c.volume?.total ?? 0) }}</td>
                  <td class="px-4 py-2 text-right tabular-nums" :class="c.volume?.failed ? 'text-red-300' : 'text-slate-500'">
                    {{ compactNumber(c.volume?.failed ?? 0) }}
                  </td>
                  <td class="px-4 py-2 text-right tabular-nums text-slate-300">{{ compactNumber(c.volume?.delivered ?? 0) }}</td>
                  <td class="px-4 py-2 text-xs text-slate-400">{{ relativeTime(c.health.last_inbound_at, now) }}</td>
                </tr>
              </tbody>
            </table>
            <p class="border-t border-slate-800 px-4 py-1.5 text-[11px] text-slate-500">
              Counts cover the last {{ windowLong }}. Last webhook is since the gateway started.
            </p>
          </div>
        </section>
      </div>

      <ConnectionsTable :clients="clients" :stats="stats" :sessions="sessions" :now="now" />
    </template>
  </div>
</template>
