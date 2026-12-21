<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { listCarriers, listClients, listOpsEvents } from '../api'
import { streamEvents } from '../api/stream'
import type { Carrier, Client, OpsEvent } from '../api/types'
import StatusIcon, { type StatusLevel } from '../components/dashboard/StatusIcon.vue'
import { errorMessage, formatDate } from '../utils/format'
import { formatNumber, formatNumbersIn } from '../utils/numbers'

const route = useRoute()
const router = useRouter()
const MAX_ROWS = 500

// ─── Filters (kept in the URL so a filtered feed can be shared) ──────────────
const str = (v: unknown) => (typeof v === 'string' ? v : '')
const clientId = ref(str(route.query.client))
const carrier = ref(str(route.query.carrier))
const number = ref(str(route.query.number))
const text = ref(str(route.query.q))
const problemsOnly = ref(route.query.level === 'problems')
const showTraffic = ref(route.query.ok !== '0')
const kinds = [
  { key: 'message', label: 'Messages' },
  { key: 'session', label: 'Connections' },
  { key: 'carrier', label: 'Carrier reports' },
  { key: 'admin', label: 'Portal changes' },
] as const
const hidden = ref<Set<string>>(new Set(str(route.query.hide).split(',').filter(Boolean)))

const serverParams = computed(() => ({
  client_id: clientId.value ? Number(clientId.value) : undefined,
  carrier: carrier.value || undefined,
  number: number.value.replace(/\D/g, '') || undefined,
  q: text.value.trim() || undefined,
  min_level: problemsOnly.value ? 'warn' : undefined,
}))
const filtersKey = computed(() => JSON.stringify(serverParams.value))
const anyFilter = computed(() => Object.values(serverParams.value).some((v) => v !== undefined) || hidden.value.size > 0)

function syncUrl() {
  const q: Record<string, string> = {}
  if (clientId.value) q.client = clientId.value
  if (carrier.value) q.carrier = carrier.value
  if (number.value.trim()) q.number = number.value.trim()
  if (text.value.trim()) q.q = text.value.trim()
  if (problemsOnly.value) q.level = 'problems'
  if (!showTraffic.value) q.ok = '0'
  if (hidden.value.size) q.hide = [...hidden.value].join(',')
  router.replace({ query: q })
}
function toggleKind(k: string) {
  const s = new Set(hidden.value)
  if (s.has(k)) s.delete(k)
  else s.add(k)
  hidden.value = s
  syncUrl()
}
function clearFilters() {
  clientId.value = carrier.value = number.value = text.value = ''
  problemsOnly.value = false
  hidden.value = new Set()
  syncUrl()
}

// ─── Feed ────────────────────────────────────────────────────────────────────
const events = ref<OpsEvent[]>([])
const pending = ref<OpsEvent[]>([])
const paused = ref(false)
const state = ref<'connecting' | 'live' | 'retrying' | 'error'>('connecting')
const lastError = ref('')
let lastId = 0
let ctrl: AbortController | undefined
let retryTimer: ReturnType<typeof setTimeout> | undefined
let attempt = 0

function add(list: OpsEvent[]) {
  const fresh = list.filter((e) => e.id > lastId || e.traffic)
  if (!fresh.length) return
  for (const e of fresh) if (!e.traffic) lastId = Math.max(lastId, e.id)
  if (paused.value) {
    pending.value = [...fresh.reverse(), ...pending.value].slice(0, MAX_ROWS)
    return
  }
  const seen = new Set(events.value.map((e) => e.id))
  events.value = [...fresh.filter((e) => !seen.has(e.id)).reverse(), ...events.value].slice(0, MAX_ROWS)
}

async function backfill(sinceId = 0) {
  const r = await listOpsEvents({ ...serverParams.value, since_id: sinceId || undefined, limit: 100 })
  // The API returns newest first; add() expects oldest first.
  add([...r.events].reverse())
}

async function connect(fresh: boolean) {
  ctrl?.abort()
  clearTimeout(retryTimer)
  const my = new AbortController()
  ctrl = my
  state.value = attempt ? 'retrying' : 'connecting'
  try {
    if (fresh) {
      events.value = []
      pending.value = []
      lastId = 0
    }
    await backfill(fresh ? 0 : lastId)
    await streamEvents(
      { ...serverParams.value, traffic: showTraffic.value ? 1 : 0 },
      (e) => add([e]),
      () => {
        state.value = 'live'
        attempt = 0
        lastError.value = ''
      },
      my.signal,
    )
    if (my.signal.aborted) return
    throw new Error('The gateway closed the stream')
  } catch (e) {
    if (my.signal.aborted) return
    lastError.value = errorMessage(e)
    attempt++
    state.value = attempt > 6 ? 'error' : 'retrying'
    const wait = [1, 2, 5, 10, 15, 30][Math.min(attempt - 1, 5)]! * 1000
    retryTimer = setTimeout(() => connect(false), wait)
  }
}

function retryNow() {
  attempt = 1
  connect(false)
}

let debounce: ReturnType<typeof setTimeout> | undefined
watch(filtersKey, () => {
  clearTimeout(debounce)
  debounce = setTimeout(() => {
    syncUrl()
    connect(true)
  }, 350)
})
watch(showTraffic, () => {
  syncUrl()
  connect(false)
})

function togglePause() {
  if (paused.value) {
    const seen = new Set(events.value.map((e) => e.id))
    events.value = [...pending.value.filter((e) => !seen.has(e.id)), ...events.value].slice(0, MAX_ROWS)
    pending.value = []
  }
  paused.value = !paused.value
}
function clearFeed() {
  events.value = []
  pending.value = []
}

const visible = computed(() => events.value.filter((e) => !hidden.value.has(e.category) && (showTraffic.value || !e.traffic)))

// Keeps streaming in a background tab (an operator may switch away during a
// call); stops when the page is left.
onMounted(() => connect(true))
onBeforeUnmount(() => {
  ctrl?.abort()
  clearTimeout(retryTimer)
  clearTimeout(debounce)
})

// ─── Lookups for filters and labels ─────────────────────────────────────────
const clients = ref<Client[]>([])
const carriers = ref<Carrier[]>([])
onMounted(async () => {
  const [c, k] = await Promise.allSettled([listClients(), listCarriers()])
  if (c.status === 'fulfilled') clients.value = [...(c.value ?? [])].sort((a, b) => (a.name || a.username).localeCompare(b.name || b.username))
  if (k.status === 'fulfilled') carriers.value = k.value ?? []
})
const clientById = computed(() => new Map(clients.value.map((c) => [c.id, c])))
const clientLabel = (id?: number, fallback?: string) => {
  if (!id) return fallback ?? ''
  const c = clientById.value.get(id)
  return c ? c.name || c.username : fallback || `#${id}`
}

// ─── Row presentation ───────────────────────────────────────────────────────
function iconOf(e: OpsEvent): StatusLevel {
  if (e.level === 'error') return 'critical'
  if (e.level === 'warn') return 'warn'
  return e.traffic ? 'ok' : 'idle'
}
const kindLabel: Record<string, string> = { message: 'Message', session: 'Connection', carrier: 'Carrier', admin: 'Portal' }
const clock = (t: string) =>
  new Date(t).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
const numberLine = (e: OpsEvent) => {
  if (!e.number) return ''
  return e.peer ? `${formatNumber(e.number)} ↔ ${formatNumber(e.peer)}` : formatNumber(e.number)
}

const statusView = computed(() => {
  if (paused.value) return { level: 'idle' as StatusLevel, label: 'Paused' }
  switch (state.value) {
    case 'live':
      return { level: 'ok' as StatusLevel, label: 'Live' }
    case 'connecting':
      return { level: 'idle' as StatusLevel, label: 'Connecting…' }
    case 'retrying':
      return { level: 'warn' as StatusLevel, label: 'Reconnecting…' }
    default:
      return { level: 'critical' as StatusLevel, label: 'Disconnected' }
  }
})

const field =
  'rounded-md border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-sm text-slate-100 placeholder-slate-600 focus:border-indigo-500 focus:outline-none'
const btn = 'rounded-md border border-slate-700 px-2.5 py-1.5 text-sm text-slate-300 hover:bg-slate-800 disabled:opacity-50'
</script>

<template>
  <div class="space-y-3">
    <div class="flex flex-wrap items-end justify-between gap-3">
      <div>
        <h1 class="flex items-center gap-3 text-xl font-semibold text-slate-100">
          Live
          <span class="flex items-center gap-1.5 text-sm font-normal text-slate-300" role="status">
            <StatusIcon :level="statusView.level" :size="12" />{{ statusView.label }}
          </span>
        </h1>
        <p class="mt-0.5 text-sm text-slate-400">Gateway events as they happen. Filter to one client or number while you’re on a call.</p>
      </div>
      <div class="flex gap-2">
        <button type="button" :class="btn" @click="togglePause">
          {{ paused ? (pending.length ? `Resume (${pending.length} new)` : 'Resume') : 'Pause' }}
        </button>
        <button type="button" :class="btn" :disabled="!events.length" @click="clearFeed">Clear</button>
      </div>
    </div>

    <!-- Filters -->
    <div class="space-y-2 rounded-lg border border-slate-800 bg-slate-900 px-3 py-2.5">
      <div class="flex flex-wrap items-center gap-2">
        <label class="sr-only" for="lv-client">Client</label>
        <select id="lv-client" v-model="clientId" :class="[field, 'max-w-[14rem]']">
          <option value="">All clients</option>
          <option v-for="c in clients" :key="c.id" :value="String(c.id)">{{ c.name || c.username }}</option>
        </select>
        <label class="sr-only" for="lv-carrier">Carrier</label>
        <select id="lv-carrier" v-model="carrier" :class="field">
          <option value="">All carriers</option>
          <option v-for="c in carriers" :key="c.id" :value="c.name">{{ c.name }}</option>
        </select>
        <label class="sr-only" for="lv-number">Phone number</label>
        <input id="lv-number" v-model="number" inputmode="tel" placeholder="Phone number" autocomplete="off" :class="[field, 'w-40 tabular-nums']" />
        <label class="sr-only" for="lv-q">Text</label>
        <input id="lv-q" v-model="text" type="search" placeholder="Text or log ID" autocomplete="off" :class="[field, 'min-w-0 flex-1 sm:max-w-xs']" />
        <div class="flex overflow-hidden rounded-md border border-slate-700 text-sm" role="group" aria-label="Severity">
          <button type="button" class="whitespace-nowrap px-2.5 py-1.5" :class="!problemsOnly ? 'bg-slate-700 text-slate-100' : 'text-slate-400 hover:bg-slate-800'" :aria-pressed="!problemsOnly" @click="problemsOnly = false">Everything</button>
          <button type="button" class="whitespace-nowrap px-2.5 py-1.5" :class="problemsOnly ? 'bg-slate-700 text-slate-100' : 'text-slate-400 hover:bg-slate-800'" :aria-pressed="problemsOnly" @click="problemsOnly = true">Problems only</button>
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-x-4 gap-y-1.5 text-sm">
        <label v-for="k in kinds" :key="k.key" class="flex cursor-pointer items-center gap-1.5 text-slate-300">
          <input type="checkbox" class="accent-indigo-500" :checked="!hidden.has(k.key)" @change="toggleKind(k.key)" />{{ k.label }}
        </label>
        <label class="flex cursor-pointer items-center gap-1.5 text-slate-300" :class="problemsOnly ? 'opacity-50' : ''">
          <input v-model="showTraffic" type="checkbox" class="accent-indigo-500" :disabled="problemsOnly" />Successful messages
        </label>
        <button v-if="anyFilter" type="button" class="ml-auto text-xs text-indigo-300 hover:underline" @click="clearFilters">Clear filters</button>
      </div>
    </div>

    <p v-if="state === 'error' || (state === 'retrying' && lastError)" class="flex flex-wrap items-center gap-2 rounded-md border border-amber-900/50 bg-amber-950/20 px-3 py-2 text-sm text-amber-100">
      Lost the connection: {{ lastError }}.
      <template v-if="state === 'retrying'">Trying again…</template>
      <button type="button" class="text-indigo-300 underline" @click="retryNow">Reconnect now</button>
    </p>

    <!-- Feed -->
    <section aria-label="Events" class="rounded-lg border border-slate-800 bg-slate-900">
      <p v-if="!visible.length" class="px-4 py-10 text-center text-sm text-slate-500">
        <template v-if="state === 'connecting'">Connecting…</template>
        <template v-else-if="anyFilter">Nothing matches these filters yet. New events will appear here.</template>
        <template v-else>Waiting for events. Send a message or connect a PBX to see it here.</template>
      </p>
      <ol v-else class="divide-y divide-slate-800/70" aria-live="polite" aria-relevant="additions">
        <li v-for="e in visible" :key="e.id" class="grid grid-cols-[4.5rem_1rem_minmax(0,1fr)] gap-x-2 px-3 py-1.5 text-sm sm:grid-cols-[4.5rem_1rem_6rem_minmax(0,1fr)]">
          <time class="pt-px font-mono text-xs tabular-nums text-slate-500" :datetime="e.time" :title="formatDate(e.time)">{{ clock(e.time) }}</time>
          <span class="pt-0.5"><StatusIcon :level="iconOf(e)" :size="12" /></span>
          <span class="hidden pt-px text-xs text-slate-500 sm:block">{{ kindLabel[e.category] ?? e.category }}</span>
          <div class="min-w-0">
            <p class="break-words" :class="e.level === 'error' ? 'text-red-200' : e.level === 'warn' ? 'text-amber-100' : 'text-slate-200'">{{ formatNumbersIn(e.message) }}</p>
            <p class="flex flex-wrap gap-x-3 text-xs text-slate-500">
              <RouterLink v-if="e.client_id" :to="{ name: 'client-detail', params: { id: e.client_id } }" class="hover:text-indigo-300 hover:underline">
                {{ clientLabel(e.client_id, e.client) }}<template v-if="e.to_client_id"> → {{ clientLabel(e.to_client_id) }}</template>
              </RouterLink>
              <span v-else-if="e.client">{{ e.client }}</span>
              <span v-if="e.number" class="tabular-nums">{{ numberLine(e) }}</span>
              <span v-if="e.carrier">{{ e.carrier }}</span>
              <RouterLink v-if="e.log_id" :to="{ name: 'messages', query: { q: e.log_id, log: e.log_id } }" class="text-indigo-300 hover:underline">Trace</RouterLink>
            </p>
          </div>
        </li>
      </ol>
      <p class="border-t border-slate-800 px-3 py-1.5 text-[11px] text-slate-500">
        Problems and connections since the gateway started are kept in memory and load when you open this page.
        Successful messages only show while it’s open. Last {{ MAX_ROWS }} rows.
      </p>
    </section>
  </div>
</template>
