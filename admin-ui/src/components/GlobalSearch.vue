<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import { listClients } from '../api'
import type { Client } from '../api/types'
import { errorMessage } from '../utils/format'
import { formatNumber, normalizeNumber } from '../utils/numbers'
import { looksLikeNumber } from '../utils/messages'

const router = useRouter()
const open = ref(false)
const text = ref('')
const active = ref(0)
const input = ref<HTMLInputElement | null>(null)
const clients = ref<Client[]>([])
const loadError = ref('')
let lastFocus: Element | null = null
let loadedAt = 0

async function show() {
  if (open.value) return
  lastFocus = document.activeElement
  text.value = ''
  active.value = 0
  open.value = true
  await nextTick()
  input.value?.focus()
  // Clients change rarely; refresh at most once a minute.
  if (Date.now() - loadedAt > 60_000) {
    try {
      clients.value = (await listClients()) ?? []
      loadedAt = Date.now()
      loadError.value = ''
    } catch (e) {
      loadError.value = errorMessage(e)
    }
  }
}
function hide() {
  open.value = false
  if (lastFocus instanceof HTMLElement) lastFocus.focus()
}
defineExpose({ show })

function onGlobalKey(e: KeyboardEvent) {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    if (open.value) hide()
    else show()
    return
  }
  if (e.key === '/' && !open.value) {
    const t = e.target as HTMLElement | null
    const typing = t && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))
    if (!typing) {
      e.preventDefault()
      show()
    }
  }
}
onMounted(() => document.addEventListener('keydown', onGlobalKey))
onBeforeUnmount(() => document.removeEventListener('keydown', onGlobalKey))

// ─── Results ─────────────────────────────────────────────────────────────────
interface Result {
  id: string
  group: string
  title: string
  detail?: string
  to: RouteLocationRaw
}

const pages: Result[] = [
  { id: 'p-dash', group: 'Pages', title: 'Dashboard', to: { name: 'dashboard' } },
  { id: 'p-clients', group: 'Pages', title: 'Clients', to: { name: 'clients' } },
  { id: 'p-msgs', group: 'Pages', title: 'Messages', to: { name: 'messages' } },
  { id: 'p-live', group: 'Pages', title: 'Live', detail: 'Events as they happen', to: { name: 'live' } },
  { id: 'p-fail', group: 'Pages', title: 'Failed messages', detail: 'Last 24 hours', to: { name: 'messages', query: { status: 'problems' } } },
  { id: 'p-carriers', group: 'Pages', title: 'Carriers', to: { name: 'carriers' } },
  { id: 'p-check', group: 'Pages', title: 'Check a number', detail: 'Why messages aren’t arriving', to: { name: 'check' } },
  { id: 'p-new', group: 'Pages', title: 'New client', to: { name: 'clients', query: { new: '1' } } },
]

const looksLikeLogId = (q: string) => /^[A-Za-z0-9_-]{12,}$/.test(q) && /\d/.test(q) && /[A-Za-z]/.test(q)
const clientLabel = (c: Client) => c.name || c.username

const results = computed<Result[]>(() => {
  const q = text.value.trim()
  const lower = q.toLowerCase()
  if (!q) return pages
  const out: Result[] = []
  const digits = normalizeNumber(q)

  // Direct jumps first: they're what a pasted ID or number is for.
  if (looksLikeNumber(q)) {
    const full = digits.length === 10 ? '1' + digits : digits
    out.push({
      id: 'go-num',
      group: 'Go to',
      title: `Messages to or from ${formatNumber(full)}`,
      to: { name: 'messages', query: { q: full, range: 'all' } },
    })
    out.push({
      id: 'go-check',
      group: 'Go to',
      title: `Check ${formatNumber(full)}`,
      detail: 'Why messages aren’t arriving',
      to: { name: 'check', query: { number: full } },
    })
  } else if (looksLikeLogId(q)) {
    out.push({ id: 'go-log', group: 'Go to', title: `Message ${q}`, detail: 'Open by log ID', to: { name: 'messages', query: { q } } })
  }

  // Clients by name, username or ID.
  const cl = clients.value
    .filter(
      (c) =>
        c.username.toLowerCase().includes(lower) ||
        (c.name || '').toLowerCase().includes(lower) ||
        String(c.id) === q,
    )
    .sort((a, b) => {
      const ap = clientLabel(a).toLowerCase().startsWith(lower) || a.username.startsWith(lower) ? 0 : 1
      const bp = clientLabel(b).toLowerCase().startsWith(lower) || b.username.startsWith(lower) ? 0 : 1
      return ap - bp || clientLabel(a).localeCompare(clientLabel(b))
    })
    .slice(0, 6)
  for (const c of cl) {
    out.push({
      id: `c-${c.id}`,
      group: 'Clients',
      title: clientLabel(c),
      detail: `${c.username} · ${!c.type || c.type === 'legacy' ? 'PBX' : 'App'} · ${c.numbers?.length ?? 0} number${c.numbers?.length === 1 ? '' : 's'}`,
      to: { name: 'client-detail', params: { id: c.id } },
    })
  }

  // Numbers by digits (3+), tag or group.
  const nums: Result[] = []
  for (const c of clients.value) {
    for (const n of c.numbers ?? []) {
      const hit =
        (digits.length >= 3 && n.number.includes(digits)) ||
        (q.length >= 2 && !/^\d+$/.test(q) && [n.tag, n.group].some((v) => (v || '').toLowerCase().includes(lower)))
      if (!hit) continue
      nums.push({
        id: `n-${n.id}`,
        group: 'Numbers',
        title: formatNumber(n.number),
        detail: [clientLabel(c), n.tag, n.group].filter(Boolean).join(' · '),
        to: { name: 'client-detail', params: { id: c.id }, query: { tab: 'numbers', find: n.number } },
      })
    }
  }
  out.push(...nums.sort((a, b) => a.title.localeCompare(b.title)).slice(0, 8))

  out.push(...pages.filter((p) => p.title.toLowerCase().includes(lower)))
  return out
})

const grouped = computed(() => {
  const g: { name: string; items: { r: Result; i: number }[] }[] = []
  results.value.forEach((r, i) => {
    const last = g[g.length - 1]
    if (last && last.name === r.group) last.items.push({ r, i })
    else g.push({ name: r.group, items: [{ r, i }] })
  })
  return g
})

watch(text, () => (active.value = 0))
watch(active, async (i) => {
  await nextTick()
  document.getElementById(`gs-opt-${i}`)?.scrollIntoView({ block: 'nearest' })
})

function onKey(e: KeyboardEvent) {
  const n = results.value.length
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (n) active.value = (active.value + 1) % n
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (n) active.value = (active.value - 1 + n) % n
  } else if (e.key === 'Enter') {
    e.preventDefault()
    const r = results.value[active.value]
    if (r) go(r)
  } else if (e.key === 'Escape') {
    e.preventDefault()
    hide()
  }
}
function go(r: Result) {
  open.value = false
  router.push(r.to)
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
const shortcut = isMac ? '⌘K' : 'Ctrl K'
</script>

<template>
  <button
    type="button"
    class="flex items-center gap-2 rounded-md border border-slate-700 bg-slate-950/50 px-2.5 py-1 text-xs text-slate-400 hover:border-slate-600 hover:text-slate-200"
    aria-haspopup="dialog"
    @click="show"
  >
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" aria-hidden="true">
      <circle cx="7" cy="7" r="4.5" />
      <path d="M10.5 10.5L14 14" />
    </svg>
    <span>Search</span>
    <kbd class="hidden rounded border border-slate-700 px-1 font-sans text-[10px] text-slate-500 sm:inline">{{ shortcut }}</kbd>
  </button>

  <Teleport to="body">
    <div v-if="open" class="fixed inset-0 z-50 flex items-start justify-center px-4 pt-[12vh]">
      <div class="absolute inset-0 bg-slate-950/70" aria-hidden="true" @click="hide" />
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Search"
        class="relative w-full max-w-xl overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl"
      >
        <div class="flex items-center gap-2 border-b border-slate-800 px-4">
          <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" class="shrink-0 text-slate-500" aria-hidden="true">
            <circle cx="7" cy="7" r="4.5" />
            <path d="M10.5 10.5L14 14" />
          </svg>
          <input
            ref="input"
            v-model="text"
            type="text"
            role="combobox"
            aria-expanded="true"
            aria-controls="gs-list"
            aria-autocomplete="list"
            :aria-activedescendant="results.length ? `gs-opt-${active}` : undefined"
            placeholder="Client, phone number, tag or log ID"
            autocomplete="off"
            spellcheck="false"
            class="w-full bg-transparent py-3 text-sm text-slate-100 placeholder-slate-500 focus:outline-none"
            @keydown="onKey"
          />
          <kbd class="shrink-0 rounded border border-slate-700 px-1.5 text-[10px] text-slate-500">Esc</kbd>
        </div>

        <ul id="gs-list" role="listbox" aria-label="Results" class="max-h-[55vh] overflow-y-auto py-1">
          <template v-for="g in grouped" :key="g.name">
            <li role="presentation" class="px-4 pb-1 pt-2 text-[11px] font-medium uppercase tracking-wide text-slate-500">{{ g.name }}</li>
            <li
              v-for="{ r, i } in g.items"
              :id="`gs-opt-${i}`"
              :key="r.id"
              role="option"
              :aria-selected="i === active"
              class="mx-1 flex cursor-pointer items-baseline justify-between gap-3 rounded-md px-3 py-2"
              :class="i === active ? 'bg-indigo-600/25 text-slate-100' : 'text-slate-300'"
              @mousemove="active = i"
              @click="go(r)"
            >
              <span class="min-w-0 truncate text-sm" :class="r.group === 'Numbers' || r.group === 'Go to' ? 'tabular-nums' : ''">{{ r.title }}</span>
              <span v-if="r.detail" class="min-w-0 shrink truncate text-xs text-slate-500">{{ r.detail }}</span>
            </li>
          </template>
          <li v-if="!results.length" class="px-4 py-6 text-center text-sm text-slate-500">
            Nothing matches “{{ text.trim() }}”.
            <span class="mt-1 block text-xs">Phone numbers match on 3 or more digits. A full number also searches messages.</span>
          </li>
        </ul>

        <p v-if="loadError" class="border-t border-slate-800 px-4 py-2 text-xs text-red-300">Couldn’t load clients: {{ loadError }}</p>
        <p class="flex gap-4 border-t border-slate-800 px-4 py-2 text-[11px] text-slate-500">
          <span><kbd class="text-slate-400">↑</kbd> <kbd class="text-slate-400">↓</kbd> to move</span>
          <span><kbd class="text-slate-400">Enter</kbd> to open</span>
          <span class="ml-auto">Press <kbd class="text-slate-400">/</kbd> anywhere to search</span>
        </p>
      </div>
    </div>
  </Teleport>
</template>
