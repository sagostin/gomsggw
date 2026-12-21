<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter, type LocationQueryRaw } from 'vue-router'
import { listAudit, listClients, type AuditQuery } from '../api'
import type { AuditEntry, Client } from '../api/types'
import StatusIcon from '../components/dashboard/StatusIcon.vue'
import { errorMessage, relativeTime } from '../utils/format'
import { auditChanges, auditDetails, auditKind, auditKinds, auditSummary } from '../utils/audit'

const route = useRoute()
const router = useRouter()

const str = (v: unknown) => (typeof v === 'string' ? v : '')
const q = computed(() => str(route.query.q))
const kind = computed(() => str(route.query.type))
const clientId = computed(() => str(route.query.client))
const actor = computed(() => str(route.query.actor))
const failedOnly = computed(() => route.query.outcome === 'failed')

function setQuery(patch: Record<string, string | null>) {
  const next: LocationQueryRaw = { ...route.query }
  for (const [k, v] of Object.entries(patch)) {
    if (!v) delete next[k]
    else next[k] = v
  }
  router.replace({ query: next })
}
const filtered = computed(() => ['q', 'type', 'client', 'actor', 'outcome'].some((k) => route.query[k] !== undefined))

const searchText = ref(q.value)
watch(q, (v) => (searchText.value = v))
let timer: ReturnType<typeof setTimeout> | undefined
watch(searchText, (v) => {
  clearTimeout(timer)
  timer = setTimeout(() => v.trim() !== q.value && setQuery({ q: v.trim() }), 350)
})
onBeforeUnmount(() => clearTimeout(timer))

const clients = ref<Client[]>([])
const clientMap = computed(() => new Map(clients.value.map((c) => [c.id, c])))
const sortedClients = computed(() =>
  [...clients.value].sort((a, b) => (a.name || a.username).localeCompare(b.name || b.username)),
)

const entries = ref<AuditEntry[]>([])
const nextBefore = ref<number | null>(null)
const loading = ref(true)
const loadingMore = ref(false)
const error = ref('')
const now = ref(Date.now())
const expanded = ref<Set<number>>(new Set())
let seq = 0

function query(): AuditQuery {
  const p: AuditQuery = { limit: 50 }
  if (q.value) p.q = q.value
  if (kind.value) p.action = kind.value
  if (clientId.value) p.client_id = Number(clientId.value)
  if (actor.value) p.actor = actor.value
  if (failedOnly.value) p.outcome = 'failed'
  return p
}
async function load() {
  const mine = ++seq
  loading.value = true
  error.value = ''
  try {
    const res = await listAudit(query())
    if (mine !== seq) return
    entries.value = res.entries ?? []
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
    const res = await listAudit({ ...query(), before_id: nextBefore.value })
    entries.value.push(...(res.entries ?? []))
    nextBefore.value = res.next_before_id
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loadingMore.value = false
  }
}
watch(() => [q.value, kind.value, clientId.value, actor.value, failedOnly.value], load)
onMounted(async () => {
  load()
  try {
    clients.value = (await listClients()) ?? []
  } catch {
    /* names fall back to the label recorded with each entry */
  }
})

function toggle(id: number) {
  const next = new Set(expanded.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expanded.value = next
}
const clientLabel = (e: AuditEntry) => {
  if (e.client_id == null) return ''
  const c = clientMap.value.get(e.client_id)
  return c ? c.name || c.username : ''
}

const selectCls =
  'rounded-md border border-slate-700 bg-slate-900 px-2 py-1.5 text-xs text-slate-200 focus:border-indigo-500 focus:outline-none'
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-end justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-slate-100">Activity</h1>
        <p class="mt-0.5 text-sm text-slate-400">Every change made through the admin API, newest first, including attempts that failed.</p>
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

    <div class="flex flex-wrap items-center gap-2">
      <input
        v-model="searchText"
        type="search"
        placeholder="Search what changed, a number or a name"
        aria-label="Search activity"
        class="w-full max-w-sm rounded-md border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm text-slate-100 placeholder-slate-500 focus:border-indigo-500 focus:outline-none"
      />
      <select :value="kind" aria-label="Kind of change" :class="selectCls" @change="setQuery({ type: ($event.target as HTMLSelectElement).value })">
        <option value="">All changes</option>
        <option v-for="k in auditKinds" :key="k.key" :value="k.key">{{ k.plural }}</option>
      </select>
      <select :value="clientId" aria-label="Client" :class="selectCls" @change="setQuery({ client: ($event.target as HTMLSelectElement).value })">
        <option value="">All clients</option>
        <option v-for="c in sortedClients" :key="c.id" :value="String(c.id)">{{ c.name || c.username }}</option>
      </select>
      <label class="flex items-center gap-1.5 text-xs text-slate-300">
        <input
          type="checkbox"
          class="accent-indigo-500"
          :checked="failedOnly"
          @change="setQuery({ outcome: ($event.target as HTMLInputElement).checked ? 'failed' : null })"
        />
        Failed attempts only
      </label>
      <span
        v-if="actor"
        class="inline-flex items-center gap-1.5 rounded-md border border-slate-700 bg-slate-800/60 py-0.5 pl-2.5 pr-1 text-xs text-slate-300"
      >
        By {{ actor }}
        <button type="button" class="rounded px-1 text-slate-400 hover:bg-slate-700 hover:text-slate-100" aria-label="Remove person filter" @click="setQuery({ actor: null })">×</button>
      </span>
      <button v-if="filtered" type="button" class="text-xs text-slate-400 underline hover:text-slate-200" @click="router.replace({ query: {} })">
        Reset filters
      </button>
    </div>

    <div class="overflow-hidden rounded-lg border border-slate-800 bg-slate-900">
      <p v-if="error" class="px-4 py-6 text-sm text-red-300">
        Couldn’t load activity: {{ error }}
        <button type="button" class="ml-1 text-indigo-300 underline" @click="load">Try again</button>
      </p>
      <div v-else-if="loading" class="space-y-2 p-4">
        <div v-for="i in 8" :key="i" class="h-8 animate-pulse rounded bg-slate-800/50" />
      </div>
      <div v-else-if="!entries.length" class="px-6 py-10 text-center">
        <p class="text-sm text-slate-300">{{ filtered ? 'No changes match.' : 'No changes recorded yet.' }}</p>
        <p class="mt-1 text-sm text-slate-500">
          {{ filtered ? 'Try fewer filters.' : 'Changes made from this portal or the admin API will appear here from now on.' }}
        </p>
      </div>
      <ul v-else class="divide-y divide-slate-800/60">
        <li v-for="e in entries" :key="e.id">
          <button
            type="button"
            class="grid w-full grid-cols-[6.5rem_minmax(0,1fr)_auto] items-baseline gap-x-4 px-4 py-2.5 text-left hover:bg-slate-800/30 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-indigo-500 sm:grid-cols-[7rem_minmax(0,1fr)_10rem_auto]"
            :aria-expanded="expanded.has(e.id)"
            @click="toggle(e.id)"
          >
            <span class="text-xs text-slate-400" :title="new Date(e.created_at).toLocaleString()">{{ relativeTime(e.created_at, now) }}</span>
            <span class="min-w-0">
              <span class="flex items-center gap-1.5 text-sm text-slate-100">
                <StatusIcon v-if="e.status >= 400" level="critical" :size="12" />
                <span class="truncate" :class="e.status >= 400 ? 'text-slate-300' : ''">{{ auditSummary(e) }}</span>
              </span>
              <span class="block truncate text-xs text-slate-500">
                {{ auditKind(e.action) }}<template v-if="clientLabel(e)"> · {{ clientLabel(e) }}</template>
                <template v-if="e.status >= 400"> · <span class="text-red-300">failed ({{ e.status }})</span></template>
              </span>
            </span>
            <span class="hidden truncate text-xs text-slate-300 sm:block">{{ e.actor }}</span>
            <svg
              width="12"
              height="12"
              viewBox="0 0 16 16"
              fill="none"
              stroke="currentColor"
              stroke-width="1.75"
              stroke-linecap="round"
              class="text-slate-500 transition-transform"
              :class="expanded.has(e.id) ? 'rotate-90' : ''"
              aria-hidden="true"
            >
              <path d="M6 3l5 5-5 5" />
            </svg>
          </button>
          <div v-if="expanded.has(e.id)" class="space-y-3 bg-slate-950/40 px-4 pb-4 pt-2 sm:pl-[8.5rem]">
            <dl class="grid grid-cols-[6rem_minmax(0,1fr)] gap-x-4 gap-y-1 text-xs">
              <dt class="text-slate-500">When</dt>
              <dd class="text-slate-300">{{ new Date(e.created_at).toLocaleString() }}</dd>
              <dt class="text-slate-500">Who</dt>
              <dd class="text-slate-300">
                <button type="button" class="text-indigo-300 hover:underline" @click="setQuery({ actor: e.actor })">{{ e.actor }}</button>
                <span class="text-slate-500"> from {{ e.ip }}</span>
              </dd>
              <dt class="text-slate-500">Request</dt>
              <dd class="break-all font-mono text-slate-300">{{ e.method }} {{ e.path }}</dd>
              <template v-if="e.client_id != null">
                <dt class="text-slate-500">Client</dt>
                <dd>
                  <RouterLink
                    v-if="clientMap.has(e.client_id)"
                    :to="{ name: 'client-detail', params: { id: e.client_id } }"
                    class="text-indigo-300 hover:underline"
                  >
                    {{ clientLabel(e) }}
                  </RouterLink>
                  <span v-else class="text-slate-400">{{ e.target_label || `Client ${e.client_id}` }} (deleted)</span>
                </dd>
              </template>
            </dl>
            <div v-if="auditChanges(e).length">
              <p class="mb-1 text-xs font-medium text-slate-500">Changed</p>
              <table class="w-full max-w-2xl rounded-md border border-slate-800 font-mono text-xs">
                <tbody class="divide-y divide-slate-800/60">
                  <tr v-for="c in auditChanges(e)" :key="c.field">
                    <th scope="row" class="w-40 truncate px-3 py-1 text-left font-normal text-slate-500">{{ c.field }}</th>
                    <td class="break-all px-3 py-1">
                      <template v-if="c.from !== undefined">
                        <span class="text-slate-400 line-through decoration-slate-600">{{ c.from }}</span>
                        <span class="px-1.5 text-slate-600" aria-label="changed to">→</span>
                      </template>
                      <span class="text-slate-100">{{ c.to }}</span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <details v-if="auditDetails(e).length && auditChanges(e).length" class="text-xs">
              <summary class="cursor-pointer text-slate-500 hover:text-slate-300">Everything that was sent</summary>
              <dl class="mt-1 grid grid-cols-[minmax(0,12rem)_minmax(0,1fr)] gap-x-4 gap-y-0.5 rounded-md border border-slate-800 px-3 py-2 font-mono">
                <template v-for="[k, v] in auditDetails(e)" :key="k">
                  <dt class="truncate text-slate-500">{{ k }}</dt>
                  <dd class="break-all" :class="v === '[redacted]' ? 'italic text-slate-500' : 'text-slate-200'">{{ v }}</dd>
                </template>
              </dl>
            </details>
            <div v-else-if="auditDetails(e).length">
              <p class="mb-1 text-xs font-medium text-slate-500">Sent</p>
              <dl class="grid grid-cols-[minmax(0,12rem)_minmax(0,1fr)] gap-x-4 gap-y-0.5 rounded-md border border-slate-800 px-3 py-2 font-mono text-xs">
                <template v-for="[k, v] in auditDetails(e)" :key="k">
                  <dt class="truncate text-slate-500">{{ k }}</dt>
                  <dd class="break-all" :class="v === '[redacted]' ? 'italic text-slate-500' : 'text-slate-200'">{{ v }}</dd>
                </template>
              </dl>
              <p class="mt-1 text-[11px] text-slate-600">Passwords, keys and tokens are never stored.</p>
            </div>
          </div>
        </li>
      </ul>
      <div v-if="entries.length" class="flex items-center justify-between border-t border-slate-800 px-4 py-2 text-xs text-slate-500">
        <span>{{ entries.length }} shown</span>
        <button
          v-if="nextBefore != null"
          type="button"
          class="rounded-md border border-slate-700 px-3 py-1 text-slate-300 hover:bg-slate-800 disabled:opacity-50"
          :disabled="loadingMore"
          @click="loadMore"
        >
          {{ loadingMore ? 'Loading…' : 'Load older' }}
        </button>
        <span v-else>That’s everything.</span>
      </div>
    </div>
  </div>
</template>
