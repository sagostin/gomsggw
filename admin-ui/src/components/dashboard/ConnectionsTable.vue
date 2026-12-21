<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Client, SessionEvent, StatsResponse } from '../../api/types'
import { relativeTime } from '../../utils/format'

const props = defineProps<{
  clients: Client[]
  stats: StatsResponse | null
  sessions: SessionEvent[]
  now: number
}>()

type Filter = 'all' | 'connected' | 'partial' | 'offline' | 'web'
type State = 'connected' | 'partial' | 'offline' | 'web'

interface Row {
  client: Client
  state: State
  smpp?: { ip: string; lastSeen: string }
  mm4?: { sessions: number; lastActivity: string }
  lastChange?: SessionEvent
}

const isLegacy = (c: Client) => !c.type || c.type === 'legacy'

const rows = computed<Row[]>(() => {
  const smpp = new Map((props.stats?.smpp_clients ?? []).map((s) => [s.username, s]))
  const mm4 = new Map((props.stats?.mm4_clients ?? []).map((m) => [m.username, m]))
  // sessions arrive newest first: the first one per username is the latest change
  const latest = new Map<string, SessionEvent>()
  for (const e of props.sessions) if (!latest.has(e.username)) latest.set(e.username, e)

  return props.clients.map((c) => {
    if (!isLegacy(c)) return { client: c, state: 'web' as State }
    const s = smpp.get(c.username)
    const m = mm4.get(c.username)
    const state: State = s && m ? 'connected' : s || m ? 'partial' : 'offline'
    return {
      client: c,
      state,
      smpp: s ? { ip: s.ip_address, lastSeen: s.last_seen } : undefined,
      mm4: m ? { sessions: m.active_sessions, lastActivity: m.last_activity_at } : undefined,
      lastChange: latest.get(c.username),
    }
  })
})

const counts = computed(() => {
  const c = { all: rows.value.length, connected: 0, partial: 0, offline: 0, web: 0 }
  for (const r of rows.value) c[r.state]++
  return c
})

const filter = ref<Filter>('all')
const search = ref('')
const filters: { key: Filter; label: string }[] = [
  { key: 'all', label: 'All' },
  { key: 'connected', label: 'Connected' },
  { key: 'partial', label: 'Partial' },
  { key: 'offline', label: 'Offline' },
  { key: 'web', label: 'Web' },
]

// Problems first: partial, then offline, then connected, then web.
const order: Record<State, number> = { partial: 0, offline: 1, connected: 2, web: 3 }
const visible = computed(() => {
  const q = search.value.trim().toLowerCase()
  return rows.value
    .filter((r) => filter.value === 'all' || r.state === filter.value)
    .filter((r) => !q || r.client.username.toLowerCase().includes(q) || (r.client.name || '').toLowerCase().includes(q))
    .sort((a, b) => order[a.state] - order[b.state] || a.client.username.localeCompare(b.client.username))
})

const stateLabel: Record<State, string> = {
  connected: 'Connected',
  partial: 'Partial',
  offline: 'Offline',
  web: 'Web (API)',
}
const stateClass: Record<State, string> = {
  connected: 'text-emerald-300',
  partial: 'text-amber-300',
  offline: 'text-slate-400',
  web: 'text-sky-300',
}

function changeText(e: SessionEvent): string {
  const proto = e.protocol.toUpperCase()
  return `${proto} ${e.event === 'connect' ? 'connected' : 'dropped'} ${relativeTime(e.created_at, props.now)}`
}
</script>

<template>
  <section aria-labelledby="connections-heading" class="rounded-lg border border-slate-800 bg-slate-900">
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-slate-800 px-4 py-3">
      <h2 id="connections-heading" class="text-sm font-semibold text-slate-100">Client connections</h2>
      <div class="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Filter by connection state" class="flex rounded-md border border-slate-700 p-0.5">
          <button
            v-for="f in filters"
            :key="f.key"
            type="button"
            class="rounded px-2.5 py-1 text-xs focus-visible:outline-2 focus-visible:outline-indigo-500"
            :class="filter === f.key ? 'bg-slate-700 text-slate-100' : 'text-slate-400 hover:text-slate-200'"
            :aria-pressed="filter === f.key"
            @click="filter = f.key"
          >
            {{ f.label }} <span class="tabular-nums text-slate-500">{{ counts[f.key] }}</span>
          </button>
        </div>
        <input
          v-model="search"
          type="search"
          placeholder="Find client"
          aria-label="Find client"
          class="w-40 rounded-md border border-slate-700 bg-slate-950 px-2.5 py-1 text-xs text-slate-100 placeholder-slate-500 focus:border-indigo-500 focus:outline-none"
        />
      </div>
    </div>

    <div class="overflow-x-auto">
      <table class="w-full text-left text-sm">
        <thead class="text-xs text-slate-500">
          <tr class="border-b border-slate-800">
            <th scope="col" class="px-4 py-2 font-medium">Client</th>
            <th scope="col" class="px-4 py-2 font-medium">State</th>
            <th scope="col" class="px-4 py-2 font-medium">SMPP</th>
            <th scope="col" class="px-4 py-2 font-medium">MM4</th>
            <th scope="col" class="px-4 py-2 font-medium">Last change</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-slate-800/60">
          <tr v-if="!visible.length">
            <td colspan="5" class="px-4 py-6 text-sm text-slate-500">
              {{ clients.length ? 'No clients match this filter.' : 'No clients yet. Create one under Clients.' }}
            </td>
          </tr>
          <tr v-for="r in visible" :key="r.client.id" class="hover:bg-slate-800/30">
            <td class="max-w-64 px-4 py-2">
              <RouterLink
                :to="{ name: 'client-detail', params: { id: r.client.id } }"
                class="block truncate font-medium text-slate-200 hover:text-indigo-300"
              >
                {{ r.client.name || r.client.username }}
              </RouterLink>
              <span v-if="r.client.name && r.client.name !== r.client.username" class="block truncate text-xs text-slate-500">
                {{ r.client.username }}
              </span>
            </td>
            <td class="px-4 py-2 text-sm" :class="stateClass[r.state]">{{ stateLabel[r.state] }}</td>
            <template v-if="r.state === 'web'">
              <td class="px-4 py-2 text-xs text-slate-600" colspan="2">REST API and webhooks</td>
            </template>
            <template v-else>
              <td class="px-4 py-2 text-xs">
                <template v-if="r.smpp">
                  <span class="text-slate-300">Bound</span>
                  <span class="block tabular-nums text-slate-500">{{ r.smpp.ip }}</span>
                </template>
                <span v-else class="text-slate-500">Not bound</span>
              </td>
              <td class="px-4 py-2 text-xs">
                <template v-if="r.mm4">
                  <span class="text-slate-300">{{ r.mm4.sessions }} session{{ r.mm4.sessions === 1 ? '' : 's' }}</span>
                  <span class="block text-slate-500">active {{ relativeTime(r.mm4.lastActivity, now) }}</span>
                </template>
                <span v-else class="text-slate-500">No sessions</span>
              </td>
            </template>
            <td class="px-4 py-2 text-xs text-slate-400">
              <span v-if="r.lastChange" :title="new Date(r.lastChange.created_at).toLocaleString()">
                {{ changeText(r.lastChange) }}
              </span>
              <span v-else class="text-slate-600">—</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>
