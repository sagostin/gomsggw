<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter, type LocationQueryRaw } from 'vue-router'
import { listCarriers, listClients, listMessages, type MessageQuery } from '../api'
import type { AdminMessage, Carrier, Client } from '../api/types'
import StatusIcon from '../components/dashboard/StatusIcon.vue'
import MessageDetailPanel from '../components/messages/MessageDetailPanel.vue'
import { errorMessage, relativeTime } from '../utils/format'
import { formatNumber } from '../utils/numbers'
import { looksLikeNumber, statusLabel, statusLevel } from '../utils/messages'

const route = useRoute()
const router = useRouter()

// ─── Filters live in the URL so a view can be shared or bookmarked ───────────
const ranges = [
  { key: '1h', label: '1 hour', ms: 3_600_000 },
  { key: '6h', label: '6 hours', ms: 6 * 3_600_000 },
  { key: '24h', label: '24 hours', ms: 86_400_000 },
  { key: '7d', label: '7 days', ms: 7 * 86_400_000 },
  { key: '30d', label: '30 days', ms: 30 * 86_400_000 },
  { key: 'all', label: 'All time', ms: 0 },
] as const
const statuses = [
  { key: '', label: 'All' },
  { key: 'problems', label: 'Failed or rejected' },
  { key: 'delivered', label: 'Delivered' },
  { key: 'sent', label: 'Sent' },
] as const

const str = (v: unknown) => (typeof v === 'string' ? v : '')
const q = computed(() => str(route.query.q))
const clientId = computed(() => str(route.query.client))
const range = computed(() => str(route.query.range) || '24h')
const status = computed(() => str(route.query.status))
const dir = computed(() => str(route.query.dir))
const carrier = computed(() => str(route.query.carrier))
const reason = computed(() => (typeof route.query.reason === 'string' ? route.query.reason : null))
const openLog = computed(() => str(route.query.log))

function setQuery(patch: Record<string, string | null>) {
  const next: LocationQueryRaw = { ...route.query }
  for (const [k, v] of Object.entries(patch)) {
    if (v === null || (v === '' && k !== 'reason')) delete next[k]
    else next[k] = v
  }
  router.replace({ query: next })
}
const filterKeys = ['q', 'client', 'status', 'dir', 'carrier', 'reason'] as const
const filtered = computed(() => filterKeys.some((k) => route.query[k] !== undefined) || range.value !== '24h')
function clearFilters() {
  router.replace({ query: openLog.value ? { log: openLog.value } : {} })
}

// Search box: typed locally, committed on Enter or after a pause.
const searchText = ref(q.value)
watch(q, (v) => (searchText.value = v))
let searchTimer: ReturnType<typeof setTimeout> | undefined
watch(searchText, (v) => {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    if (v.trim() !== q.value) setQuery({ q: v.trim() })
  }, 400)
})
function commitSearch() {
  clearTimeout(searchTimer)
  setQuery({ q: searchText.value.trim() })
}
const searchMode = computed(() => (!q.value ? '' : looksLikeNumber(q.value) ? 'number' : 'log'))

// ─── Reference data ──────────────────────────────────────────────────────────
const clients = ref<Client[]>([])
const carriers = ref<Carrier[]>([])
const clientMap = computed(() => new Map(clients.value.map((c) => [c.id, c])))
const sortedClients = computed(() =>
  [...clients.value].sort((a, b) => (a.name || a.username).localeCompare(b.name || b.username)),
)
const clientName = (id: number) => {
  const c = clientMap.value.get(id)
  return c ? c.name || c.username : `Client ${id}`
}

// ─── Loading ─────────────────────────────────────────────────────────────────
const messages = ref<AdminMessage[]>([])
const nextBefore = ref<number | null>(null)
const loading = ref(true)
const loadingMore = ref(false)
const error = ref('')
const now = ref(Date.now())
let seq = 0

function query(): MessageQuery {
  const r = ranges.find((x) => x.key === range.value) ?? ranges[1]
  const p: MessageQuery = { limit: 50 }
  // A log ID names one message, so the time range would only hide it.
  if (r.ms && searchMode.value !== 'log') p.since = new Date(Date.now() - r.ms).toISOString()
  if (clientId.value) p.client_id = Number(clientId.value)
  if (status.value === 'problems') p.status = ['failed', 'rejected']
  else if (status.value) p.status = status.value
  if (dir.value) p.direction = dir.value
  if (carrier.value) p.carrier = carrier.value
  if (reason.value !== null) p.reason = reason.value
  if (searchMode.value === 'number') p.number = q.value.replace(/\D/g, '')
  else if (searchMode.value === 'log') p.log_id = q.value
  return p
}

async function load() {
  const mine = ++seq
  loading.value = true
  error.value = ''
  try {
    const res = await listMessages(query())
    if (mine !== seq) return
    messages.value = res.messages ?? []
    nextBefore.value = res.next_before_id
    now.value = Date.now()
  } catch (e) {
    if (mine === seq) error.value = errorMessage(e)
  } finally {
    if (mine === seq) loading.value = false
  }
}
async function loadMore() {
  if (nextBefore.value == null) return
  loadingMore.value = true
  try {
    const res = await listMessages({ ...query(), before_id: nextBefore.value })
    messages.value.push(...(res.messages ?? []))
    nextBefore.value = res.next_before_id
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loadingMore.value = false
  }
}

watch(
  () => [q.value, clientId.value, range.value, status.value, dir.value, carrier.value, reason.value],
  load,
)
const tick = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => {
  clearInterval(tick)
  clearTimeout(searchTimer)
})
onMounted(async () => {
  load()
  const [cl, ca] = await Promise.allSettled([listClients(), listCarriers()])
  if (cl.status === 'fulfilled') clients.value = cl.value ?? []
  if (ca.status === 'fulfilled') carriers.value = ca.value ?? []
})

// A log-ID search that finds exactly one message opens it.
watch(messages, (m) => {
  if (searchMode.value === 'log' && m.length === 1 && !openLog.value) setQuery({ log: m[0]!.log_id })
})

const open = (m: AdminMessage) => setQuery({ log: m.log_id })
function onPanelFilter(patch: Record<string, string>) {
  setQuery({ ...patch, log: null })
}

const selectCls =
  'rounded-md border border-slate-700 bg-slate-900 px-2 py-1.5 text-xs text-slate-200 focus:border-indigo-500 focus:outline-none'
const segBtn = (on: boolean) =>
  [
    'whitespace-nowrap rounded px-2.5 py-1 text-xs focus-visible:outline-2 focus-visible:outline-indigo-500',
    on ? 'bg-slate-700 text-slate-100' : 'text-slate-400 hover:text-slate-200',
  ].join(' ')
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-end justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-slate-100">Messages</h1>
        <p class="mt-0.5 text-sm text-slate-400">Every message the gateway handled, newest first. Open one to see what happened to it.</p>
      </div>
      <button
        type="button"
        class="rounded-md border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800 disabled:opacity-50"
        :disabled="loading"
        @click="load"
      >
        Refresh
      </button>
    </div>

    <!-- Filters -->
    <div class="space-y-2">
      <div class="flex flex-wrap items-center gap-2">
        <form class="w-full max-w-sm" role="search" @submit.prevent="commitSearch">
          <input
            v-model="searchText"
            type="search"
            placeholder="Phone number or log ID"
            aria-label="Search by phone number or log ID"
            class="w-full rounded-md border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm text-slate-100 placeholder-slate-500 focus:border-indigo-500 focus:outline-none"
          />
        </form>
        <select :value="clientId" aria-label="Client" :class="selectCls" @change="setQuery({ client: ($event.target as HTMLSelectElement).value })">
          <option value="">All clients</option>
          <option v-for="c in sortedClients" :key="c.id" :value="String(c.id)">{{ c.name || c.username }}</option>
        </select>
        <select :value="dir" aria-label="Direction" :class="selectCls" @change="setQuery({ dir: ($event.target as HTMLSelectElement).value })">
          <option value="">Both directions</option>
          <option value="outbound">Sent by clients</option>
          <option value="inbound">Received from carriers</option>
        </select>
        <select
          v-if="carriers.length > 1"
          :value="carrier"
          aria-label="Carrier"
          :class="selectCls"
          @change="setQuery({ carrier: ($event.target as HTMLSelectElement).value })"
        >
          <option value="">All carriers</option>
          <option v-for="c in carriers" :key="c.id" :value="c.name">{{ c.name }}</option>
        </select>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Status" class="flex rounded-md border border-slate-700 p-0.5">
          <button
            v-for="s in statuses"
            :key="s.key"
            type="button"
            :class="segBtn(status === s.key)"
            :aria-pressed="status === s.key"
            @click="setQuery({ status: s.key })"
          >
            {{ s.label }}
          </button>
        </div>
        <div role="group" aria-label="Time range" class="flex max-w-full overflow-x-auto rounded-md border border-slate-700 p-0.5">
          <button
            v-for="r in ranges"
            :key="r.key"
            type="button"
            :class="segBtn(range === r.key)"
            :aria-pressed="range === r.key"
            @click="setQuery({ range: r.key === '24h' ? '' : r.key })"
          >
            {{ r.label }}
          </button>
        </div>
        <span
          v-if="reason !== null"
          class="inline-flex max-w-md items-center gap-1.5 rounded-md border border-slate-700 bg-slate-800/60 py-0.5 pl-2.5 pr-1 text-xs text-slate-300"
        >
          <span class="truncate" :title="reason">Reason: {{ reason || 'none recorded' }}</span>
          <button
            type="button"
            class="rounded px-1 text-slate-400 hover:bg-slate-700 hover:text-slate-100"
            aria-label="Remove reason filter"
            @click="setQuery({ reason: null })"
          >
            ×
          </button>
        </span>
        <button v-if="filtered" type="button" class="text-xs text-slate-400 underline hover:text-slate-200" @click="clearFilters">
          Reset filters
        </button>
      </div>
      <p v-if="searchMode" class="text-xs text-slate-500">
        <template v-if="searchMode === 'number'">Messages to or from {{ formatNumber(q.replace(/\D/g, '').replace(/^(\d{10})$/, '1$1')) }}.</template>
        <template v-else>Looking for log ID “{{ q }}” across all time. Phone numbers need all 10 or 11 digits.</template>
      </p>
    </div>

    <!-- Results -->
    <div class="overflow-hidden rounded-lg border border-slate-800 bg-slate-900">
      <p v-if="error" class="px-4 py-6 text-sm text-red-300">
        Couldn’t load messages: {{ error }}
        <button type="button" class="ml-1 text-indigo-300 underline" @click="load">Try again</button>
      </p>
      <div v-else-if="loading" class="space-y-2 p-4">
        <div v-for="i in 8" :key="i" class="h-8 animate-pulse rounded bg-slate-800/50" />
      </div>
      <div v-else-if="!messages.length" class="px-6 py-10 text-center">
        <p class="text-sm text-slate-300">No messages match.</p>
        <p class="mt-1 text-sm text-slate-500">
          <template v-if="range !== 'all'">Try a longer time range<template v-if="filtered"> or fewer filters</template>.</template>
          <template v-else-if="filtered">Try fewer filters.</template>
          <template v-else>Nothing has been sent or received yet.</template>
        </p>
      </div>
      <div v-else class="overflow-x-auto">
        <table class="w-full text-left text-sm">
          <thead class="text-xs text-slate-500">
            <tr class="border-b border-slate-800">
              <th scope="col" class="px-4 py-2 font-medium">When</th>
              <th scope="col" class="px-4 py-2 font-medium">Client</th>
              <th scope="col" class="px-4 py-2 font-medium">Message</th>
              <th scope="col" class="px-4 py-2 font-medium">Carrier</th>
              <th scope="col" class="px-4 py-2 font-medium">Status</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-slate-800/60">
            <tr
              v-for="m in messages"
              :key="m.id"
              class="cursor-pointer align-top"
              :class="openLog === m.log_id ? 'bg-indigo-950/30' : 'hover:bg-slate-800/40'"
              @click="open(m)"
            >
              <td class="whitespace-nowrap px-4 py-2 text-xs text-slate-400" :title="new Date(m.received_timestamp).toLocaleString()">
                {{ relativeTime(m.received_timestamp, now) }}
              </td>
              <td class="max-w-[12rem] truncate px-4 py-2 text-slate-300">{{ m.client_name || m.client_username || clientName(m.client_id) }}</td>
              <td class="whitespace-nowrap px-4 py-2">
                <button
                  type="button"
                  class="text-left focus-visible:outline-2 focus-visible:outline-indigo-500"
                  :aria-label="`Open ${m.direction === 'outbound' ? 'sent' : 'received'} ${m.type} from ${m.from_number} to ${m.to_number}`"
                  @click.stop="open(m)"
                >
                  <span class="text-xs text-slate-400">{{ m.direction === 'outbound' ? 'Sent' : 'Received' }} {{ m.type.toUpperCase() }}</span>
                  <span class="block font-mono text-xs text-slate-200">{{ formatNumber(m.from_number) }} → {{ formatNumber(m.to_number) }}</span>
                </button>
              </td>
              <td class="px-4 py-2 text-xs text-slate-400">{{ m.carrier || '—' }}</td>
              <td class="px-4 py-2 text-xs">
                <span class="flex items-center gap-1.5 text-slate-200">
                  <StatusIcon :level="statusLevel[m.status]" :size="12" />
                  {{ statusLabel[m.status] }}
                  <span v-if="m.retry_count" class="text-slate-500">· {{ m.retry_count }} {{ m.retry_count === 1 ? 'retry' : 'retries' }}</span>
                </span>
                <span v-if="m.status_reason" class="mt-0.5 block max-w-md truncate text-slate-400" :title="m.status_reason">
                  {{ m.status_reason }}
                </span>
              </td>
            </tr>
          </tbody>
        </table>
        <div class="flex items-center justify-between border-t border-slate-800 px-4 py-2 text-xs text-slate-500">
          <span>{{ messages.length }} shown</span>
          <button
            v-if="nextBefore != null"
            type="button"
            class="rounded-md border border-slate-700 px-3 py-1 text-slate-300 hover:bg-slate-800 disabled:opacity-50"
            :disabled="loadingMore"
            @click="loadMore"
          >
            {{ loadingMore ? 'Loading…' : 'Load older' }}
          </button>
          <span v-else>That’s everything in this range.</span>
        </div>
      </div>
    </div>

    <MessageDetailPanel
      v-if="openLog"
      :log-id="openLog"
      :clients="clientMap"
      @close="setQuery({ log: null })"
      @filter="onPanelFilter"
    />
  </div>
</template>
