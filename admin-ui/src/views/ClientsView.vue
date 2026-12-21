<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { getStats, listClients, listClientSummaries } from '../api'
import type { Client, ClientSummary, StatsResponse } from '../api/types'
import CreateClientModal from '../components/client/CreateClientModal.vue'
import {
  type ConnState,
  connDetail,
  connLabel,
  connTone,
  connectionOf,
  failureRate,
  isFailing,
  isNearLimit,
  limitText,
} from '../utils/clients'
import { compactNumber, errorMessage, percent, relativeTime } from '../utils/format'

const route = useRoute()
const router = useRouter()

const clients = ref<Client[]>([])
const summaries = ref(new Map<number, ClientSummary>())
const stats = ref<StatsResponse | null>(null)
const loading = ref(true)
const loadError = ref('')
const now = ref(Date.now())

async function load() {
  loadError.value = ''
  try {
    // Summaries and live sessions add detail; the list still works without them.
    const [c, s, st] = await Promise.all([
      listClients(),
      listClientSummaries('24h').catch(() => null),
      getStats().catch(() => null),
    ])
    clients.value = c ?? []
    summaries.value = new Map((s?.clients ?? []).map((x) => [x.client_id, x]))
    stats.value = st
    now.value = Date.now()
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)

// --- URL-backed view state ---
type Filter = 'all' | 'attention' | 'legacy' | 'web'
type SortKey = 'name' | 'state' | 'numbers' | 'messages' | 'failed' | 'limit' | 'last'
const filter = computed<Filter>(() => (['attention', 'legacy', 'web'].includes(String(route.query.show)) ? (route.query.show as Filter) : 'all'))
const search = computed(() => String(route.query.q ?? ''))
const sortKey = computed<SortKey>(() => (String(route.query.sort ?? 'name').replace(/^-/, '') as SortKey) || 'name')
const sortDesc = computed(() => String(route.query.sort ?? '').startsWith('-'))

function setQuery(patch: Record<string, string | undefined>) {
  router.replace({ query: { ...route.query, ...patch } })
}
function setSearch(v: string) {
  setQuery({ q: v || undefined })
}
function sortBy(k: SortKey) {
  // Numbers read best biggest-first; text and state read best A→Z / worst-first.
  const firstDesc = ['numbers', 'messages', 'failed', 'limit', 'last'].includes(k)
  const desc = sortKey.value === k ? !sortDesc.value : firstDesc
  setQuery({ sort: k === 'name' && !desc ? undefined : `${desc ? '-' : ''}${k}` })
}

interface Row {
  client: Client
  conn: ReturnType<typeof connectionOf>
  summary?: ClientSummary
  attention: string[]
}

const rows = computed<Row[]>(() =>
  clients.value.map((c) => {
    const conn = connectionOf(c, stats.value)
    const summary = summaries.value.get(c.id)
    const attention: string[] = []
    if (stats.value && (conn.state === 'offline' || conn.state === 'partial')) attention.push(connLabel[conn.state])
    if (isFailing(summary)) attention.push('Failing')
    if (isNearLimit(summary)) attention.push('Near limit')
    if (!c.numbers?.length) attention.push('No numbers')
    return { client: c, conn, summary, attention }
  }),
)

const counts = computed(() => ({
  all: rows.value.length,
  attention: rows.value.filter((r) => r.attention.length).length,
  legacy: rows.value.filter((r) => r.conn.state !== 'web').length,
  web: rows.value.filter((r) => r.conn.state === 'web').length,
}))

const stateOrder: Record<ConnState, number> = { offline: 0, partial: 1, connected: 2, web: 3 }
const visible = computed(() => {
  const q = search.value.trim().toLowerCase()
  const list = rows.value.filter((r) => {
    if (filter.value === 'attention' && !r.attention.length) return false
    if (filter.value === 'legacy' && r.conn.state === 'web') return false
    if (filter.value === 'web' && r.conn.state !== 'web') return false
    if (!q) return true
    const c = r.client
    return (
      c.username.toLowerCase().includes(q) ||
      (c.name || '').toLowerCase().includes(q) ||
      String(c.id) === q ||
      (c.address || '').toLowerCase().includes(q) ||
      // a pasted phone number finds its owner
      (q.replace(/\D/g, '').length >= 4 && c.numbers?.some((n) => n.number.includes(q.replace(/\D/g, ''))))
    )
  })
  const key = (r: Row): string | number => {
    switch (sortKey.value) {
      case 'state': return stateOrder[r.conn.state]
      case 'numbers': return r.client.numbers?.length ?? 0
      case 'messages': return r.summary?.messages ?? 0
      case 'failed': return r.summary?.failed ?? 0
      case 'limit': return r.summary?.limit_use?.ratio ?? -1
      case 'last': return r.summary?.last_message_at ? Date.parse(r.summary.last_message_at) : 0
      default: return (r.client.name || r.client.username).toLowerCase()
    }
  }
  const dir = sortDesc.value ? -1 : 1
  return [...list].sort((a, b) => {
    const ka = key(a), kb = key(b)
    if (ka < kb) return -dir
    if (ka > kb) return dir
    return a.client.username.localeCompare(b.client.username)
  })
})

const filters: { key: Filter; label: string }[] = [
  { key: 'all', label: 'All' },
  { key: 'attention', label: 'Needs attention' },
  { key: 'legacy', label: 'PBX' },
  { key: 'web', label: 'API' },
]

const columns: { key: SortKey; label: string; align?: 'right'; title?: string }[] = [
  { key: 'name', label: 'Client' },
  { key: 'state', label: 'Connection' },
  { key: 'numbers', label: 'Numbers', align: 'right' },
  { key: 'messages', label: 'Messages, 24h', align: 'right' },
  { key: 'failed', label: 'Failed, 24h', align: 'right', title: 'Failed or rejected by limits' },
  { key: 'limit', label: 'Closest limit', title: 'The daily or monthly client limit with the least room left' },
  { key: 'last', label: 'Last message' },
]

function ariaSort(k: SortKey) {
  return sortKey.value === k ? (sortDesc.value ? 'descending' : 'ascending') : 'none'
}

function limitBar(r: Row) {
  const ratio = Math.min(1, r.summary?.limit_use?.ratio ?? 0)
  return {
    width: `${Math.max(2, ratio * 100)}%`,
    // reserved status colors: warning at 80%, critical at 100%
    background: ratio >= 1 ? '#dc3c3d' : ratio >= 0.8 ? '#fbb315' : '#64748b',
  }
}

const showCreate = ref(false)
// ?new=1 (from global search) opens the create dialog once, then leaves the URL clean.
watch(
  () => route.query.new,
  (v) => {
    if (!v) return
    showCreate.value = true
    const { new: _drop, ...rest } = route.query
    router.replace({ query: rest })
  },
  { immediate: true },
)
function onCreated() {
  load()
}
function open(c: Client, e?: MouseEvent) {
  if (e && (e.metaKey || e.ctrlKey)) return // let the link open a new tab
  router.push({ name: 'client-detail', params: { id: c.id } })
}
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <h1 class="text-xl font-bold text-slate-100">
        Clients
        <span v-if="!loading" class="ml-1 text-base font-normal text-slate-500">{{ clients.length }}</span>
      </h1>
      <button
        class="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
        @click="showCreate = true"
      >
        New client
      </button>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <input
        :value="search"
        type="search"
        placeholder="Search clients or a phone number"
        aria-label="Search clients"
        class="w-full max-w-xs rounded-md border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm text-slate-100 placeholder-slate-500 focus:border-indigo-500 focus:outline-none"
        @input="setSearch(($event.target as HTMLInputElement).value)"
      />
      <div role="group" aria-label="Show" class="flex rounded-md border border-slate-700 p-0.5">
        <button
          v-for="f in filters"
          :key="f.key"
          type="button"
          class="rounded px-2.5 py-1 text-xs focus-visible:outline-2 focus-visible:outline-indigo-500"
          :class="filter === f.key ? 'bg-slate-700 text-slate-100' : 'text-slate-400 hover:text-slate-200'"
          :aria-pressed="filter === f.key"
          @click="setQuery({ show: f.key === 'all' ? undefined : f.key })"
        >
          {{ f.label }} <span class="tabular-nums text-slate-500">{{ counts[f.key] }}</span>
        </button>
      </div>
      <button
        type="button"
        class="ml-auto rounded-md border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800"
        @click="load"
      >
        Refresh
      </button>
    </div>

    <div class="overflow-hidden rounded-lg border border-slate-800 bg-slate-900">
      <div v-if="loading" class="space-y-2 p-4">
        <div v-for="i in 6" :key="i" class="h-9 animate-pulse rounded bg-slate-800/50" />
      </div>
      <div v-else-if="loadError" role="alert" class="px-4 py-6 text-sm text-red-200">
        Couldn’t load clients: {{ loadError }}
        <button class="ml-2 text-indigo-300 underline" @click="load">Try again</button>
      </div>
      <div v-else-if="!clients.length" class="px-6 py-10 text-center">
        <p class="text-sm text-slate-300">No clients yet.</p>
        <p class="mt-1 text-sm text-slate-500">A client is a PBX or app that sends and receives messages through this gateway.</p>
        <button
          class="mt-4 rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
          @click="showCreate = true"
        >
          Add the first client
        </button>
      </div>
      <div v-else class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead class="text-xs text-slate-500">
            <tr class="border-b border-slate-800">
              <th
                v-for="col in columns"
                :key="col.key"
                scope="col"
                class="whitespace-nowrap px-4 py-2 font-medium"
                :class="col.align === 'right' ? 'text-right' : 'text-left'"
                :aria-sort="ariaSort(col.key)"
                :title="col.title"
              >
                <button
                  type="button"
                  class="inline-flex items-center gap-1 hover:text-slate-300 focus-visible:outline-2 focus-visible:outline-indigo-500"
                  :class="sortKey === col.key ? 'text-slate-200' : ''"
                  @click="sortBy(col.key)"
                >
                  {{ col.label }}
                  <svg v-if="sortKey === col.key" width="8" height="8" viewBox="0 0 8 8" aria-hidden="true" class="fill-current">
                    <path :d="sortDesc ? 'M0 2h8L4 7z' : 'M0 6h8L4 1z'" />
                  </svg>
                </button>
              </th>
            </tr>
          </thead>
          <tbody class="divide-y divide-slate-800/60">
            <tr v-if="!visible.length">
              <td :colspan="columns.length" class="px-4 py-6 text-sm text-slate-500">
                No clients match.
                <button class="ml-1 text-indigo-300 underline" @click="setQuery({ q: undefined, show: undefined })">
                  Clear filters
                </button>
              </td>
            </tr>
            <tr
              v-for="r in visible"
              :key="r.client.id"
              class="cursor-pointer hover:bg-slate-800/40"
              @click="open(r.client, $event)"
            >
              <td class="max-w-72 px-4 py-2.5">
                <RouterLink
                  :to="{ name: 'client-detail', params: { id: r.client.id } }"
                  class="block truncate font-medium text-slate-100 hover:text-indigo-300"
                  @click.stop
                >
                  {{ r.client.name || r.client.username }}
                </RouterLink>
                <span class="block truncate font-mono text-xs text-slate-500">{{ r.client.username }}</span>
              </td>
              <td class="whitespace-nowrap px-4 py-2.5">
                <span :class="connTone[r.conn.state]">{{ stats || r.conn.state === 'web' ? connLabel[r.conn.state] : '—' }}</span>
                <span v-if="connDetail(r.conn)" class="block text-xs text-slate-500">{{ connDetail(r.conn) }}</span>
              </td>
              <td class="px-4 py-2.5 text-right tabular-nums" :class="r.client.numbers?.length ? 'text-slate-300' : 'text-amber-300'">
                {{ r.client.numbers?.length ?? 0 }}
              </td>
              <td class="px-4 py-2.5 text-right tabular-nums text-slate-300" :title="r.summary ? `${r.summary.outbound} sent · ${r.summary.inbound} received` : undefined">
                {{ r.summary ? compactNumber(r.summary.messages) : '—' }}
              </td>
              <td class="whitespace-nowrap px-4 py-2.5 text-right tabular-nums">
                <template v-if="r.summary?.failed">
                  <span :class="isFailing(r.summary) ? 'text-red-300' : 'text-slate-300'">{{ compactNumber(r.summary.failed) }}</span>
                  <span class="ml-1 text-xs text-slate-500">{{ percent(failureRate(r.summary) ?? 0) }}</span>
                </template>
                <span v-else class="text-slate-600">0</span>
              </td>
              <td class="min-w-40 px-4 py-2.5">
                <template v-if="r.summary?.limit_use">
                  <div class="text-xs text-slate-400" :title="limitText(r.summary)">
                    {{ percent(r.summary.limit_use.ratio, 0) }} of {{ r.summary.limit_use.type.toUpperCase() }} {{ r.summary.limit_use.period }}
                  </div>
                  <div class="mt-1 h-1 w-full max-w-32 rounded-full bg-slate-800">
                    <div class="h-1 rounded-full" :style="limitBar(r)" />
                  </div>
                </template>
                <span v-else class="text-xs text-slate-600">No limits</span>
              </td>
              <td class="whitespace-nowrap px-4 py-2.5 text-xs text-slate-400">
                <span v-if="r.summary?.last_message_at" :title="new Date(r.summary.last_message_at).toLocaleString()">
                  {{ relativeTime(r.summary.last_message_at, now) }}
                </span>
                <span v-else class="text-slate-600">None in 30 days</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <CreateClientModal v-if="showCreate" @close="showCreate = false" @created="onCreated" />
  </div>
</template>
