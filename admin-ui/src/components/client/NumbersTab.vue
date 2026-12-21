<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  addNumber,
  deleteNumber,
  getAutoReply,
  getEmailDelivery,
  listCarriers,
  moveNumber,
  updateAutoReply,
  updateEmailDelivery,
  updateNumber,
} from '../../api'
import type { AutoReplyConfig, Carrier, Client, ClientNumber, EmailDeliveryConfig } from '../../api/types'
import AppModal from '../AppModal.vue'
import { useToastStore } from '../../stores/toast'
import { formatNumber, normalizeNumber, parseNumbersCsv } from '../../utils/numbers'
import { errorMessage } from '../../utils/format'

const props = defineProps<{ client: Client; allClients: Client[] }>()
const emit = defineEmits<{ changed: [] }>()

const router = useRouter()
const route = useRoute()
const toasts = useToastStore()

const carriers = ref<Carrier[]>([])
const numbers = computed(() => props.client.numbers ?? [])

onMounted(async () => {
  try {
    carriers.value = (await listCarriers()) ?? []
    if (carriers.value.length && !carriers.value.some((c) => c.name === addCarrier.value)) {
      addCarrier.value = carriers.value[0]!.name
    }
  } catch {
    /* carrier list only fills the dropdowns */
  }
})

const input =
  'w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 placeholder-slate-600 focus:border-indigo-500 focus:outline-none disabled:opacity-50'
const btn = 'rounded-md border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800 disabled:opacity-50'
const primary = 'rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50'
const secondary = 'rounded-md border border-slate-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800'

// ─── Search and filters ──────────────────────────────────────────────────────
type Feature = 'all' | 'auto_reply' | 'email' | 'webhook' | 'stop_ignored'
const search = ref('')
// ?find= (from global search) pre-fills the search, so the number is the only row shown.
watch(
  () => route.query.find,
  (v) => {
    if (typeof v === 'string' && v) search.value = v
  },
  { immediate: true },
)
const carrierFilter = ref('')
const feature = ref<Feature>('all')

const usedCarriers = computed(() => [...new Set(numbers.value.map((n) => n.carrier))].sort())
const featureOf: Record<Exclude<Feature, 'all'>, (n: ClientNumber) => boolean> = {
  auto_reply: (n) => !!n.settings?.auto_reply_enabled,
  email: (n) => !!n.settings?.email_delivery_enabled,
  webhook: (n) => !!n.webhook,
  stop_ignored: (n) => n.ignore_stop_cmd_sending,
}
const features: { key: Feature; label: string }[] = [
  { key: 'all', label: 'All' },
  { key: 'auto_reply', label: 'Auto-reply on' },
  { key: 'email', label: 'Email on' },
  { key: 'webhook', label: 'Own webhook' },
]

const visible = computed(() => {
  const q = search.value.trim().toLowerCase()
  const digits = normalizeNumber(q)
  return numbers.value
    .filter((n) => !carrierFilter.value || n.carrier === carrierFilter.value)
    .filter((n) => feature.value === 'all' || featureOf[feature.value](n))
    .filter((n) => {
      if (!q) return true
      if (digits.length >= 3 && n.number.includes(digits)) return true
      return [n.tag, n.group, n.webhook].some((v) => (v || '').toLowerCase().includes(q))
    })
    .sort((a, b) => a.number.localeCompare(b.number))
})
const filtered = computed(() => !!search.value.trim() || !!carrierFilter.value || feature.value !== 'all')
function clearFilters() {
  search.value = ''
  carrierFilter.value = ''
  feature.value = 'all'
}

// ─── Selection ───────────────────────────────────────────────────────────────
const selected = ref<Set<number>>(new Set())
const selectedNumbers = computed(() => numbers.value.filter((n) => selected.value.has(n.id)))
const visibleSelected = computed(() => visible.value.filter((n) => selected.value.has(n.id)).length)
const allVisibleSelected = computed(() => visible.value.length > 0 && visibleSelected.value === visible.value.length)
const someVisibleSelected = computed(() => visibleSelected.value > 0 && !allVisibleSelected.value)

// Drop IDs that no longer exist after a reload (deleted or moved away).
watch(
  () => props.client.numbers,
  (nums) => {
    const ids = new Set((nums ?? []).map((n) => n.id))
    selected.value = new Set([...selected.value].filter((id) => ids.has(id)))
  },
)
function toggleSelect(id: number) {
  const next = new Set(selected.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selected.value = next
}
function toggleSelectVisible() {
  const next = new Set(selected.value)
  for (const n of visible.value) {
    if (allVisibleSelected.value) next.delete(n.id)
    else next.add(n.id)
  }
  selected.value = next
}

// ─── Bulk runner: one request per number, results listed per number ──────────
interface BulkResult {
  num: string
  ok: boolean
  detail?: string
}
const bulkResults = ref<BulkResult[]>([])
const bulkRunning = ref(false)
async function runBulk(
  targets: ClientNumber[],
  fn: (n: ClientNumber) => Promise<string | void>,
  verb: string,
): Promise<number> {
  bulkRunning.value = true
  bulkResults.value = []
  for (const n of targets) {
    try {
      const detail = await fn(n)
      bulkResults.value.push({ num: n.number, ok: true, detail: detail || undefined })
    } catch (e) {
      bulkResults.value.push({ num: n.number, ok: false, detail: errorMessage(e) })
    }
  }
  bulkRunning.value = false
  const failed = bulkResults.value.filter((r) => !r.ok).length
  const ok = bulkResults.value.length - failed
  if (failed) toasts.error(`${ok} ${verb}, ${failed} failed. See the list for why.`)
  else toasts.success(`${ok} number${ok === 1 ? '' : 's'} ${verb}.`)
  emit('changed')
  return failed
}

// ─── Bulk edit: carrier / tag / group ────────────────────────────────────────
const showBulkEdit = ref(false)
const bulkEdit = ref({
  carrier: { on: false, value: '' },
  tag: { on: false, value: '' },
  group: { on: false, value: '' },
})
function openBulkEdit() {
  bulkResults.value = []
  bulkEdit.value = {
    carrier: { on: false, value: carriers.value[0]?.name ?? '' },
    tag: { on: false, value: '' },
    group: { on: false, value: '' },
  }
  showBulkEdit.value = true
}
const bulkEditAny = computed(() => Object.values(bulkEdit.value).some((f) => f.on))
async function submitBulkEdit() {
  const patch: Record<string, string> = {}
  for (const [k, f] of Object.entries(bulkEdit.value)) if (f.on) patch[k] = f.value.trim()
  const failed = await runBulk(selectedNumbers.value, (n) => updateNumber(props.client.id, n.id, patch).then(() => {}), 'updated')
  if (!failed) showBulkEdit.value = false
}

// ─── Bulk auto-reply ─────────────────────────────────────────────────────────
const showBulkAr = ref(false)
const bulkArForm = ref({ enabled: true, message: '', cooldown_secs: 60 })
function openBulkAr() {
  bulkArForm.value = { enabled: true, message: '', cooldown_secs: 60 }
  bulkResults.value = []
  showBulkAr.value = true
}
async function submitBulkAr() {
  const failed = await runBulk(
    selectedNumbers.value,
    (n) => updateAutoReply(n.id, { ...bulkArForm.value }).then(() => {}),
    'updated',
  )
  if (!failed) showBulkAr.value = false
}

// ─── Move to another client ──────────────────────────────────────────────────
const showMove = ref(false)
const moveTargets = ref<ClientNumber[]>([])
const moveTo = ref<number | null>(null)
const moveSearch = ref('')
const otherClients = computed(() =>
  props.allClients
    .filter((c) => c.id !== props.client.id)
    .sort((a, b) => (a.name || a.username).localeCompare(b.name || b.username)),
)
const moveChoices = computed(() => {
  const q = moveSearch.value.trim().toLowerCase()
  return otherClients.value.filter(
    (c) => !q || c.username.toLowerCase().includes(q) || (c.name || '').toLowerCase().includes(q),
  )
})
const moveTarget = computed(() => otherClients.value.find((c) => c.id === moveTo.value) ?? null)
const typeOf = (c: Client) => (!c.type || c.type === 'legacy' ? 'PBX' : 'App')
const scopedKeys = ref<string[]>([])
function openMove(targets: ClientNumber[]) {
  moveTargets.value = targets
  moveTo.value = null
  moveSearch.value = ''
  scopedKeys.value = []
  bulkResults.value = []
  editing.value = null
  showMove.value = true
}
async function submitMove() {
  const to = moveTarget.value
  if (!to) return
  const keys = new Set<string>()
  const failed = await runBulk(
    moveTargets.value,
    async (n) => {
      const r = await moveNumber(props.client.id, n.id, to.id)
      r.scoped_api_keys.forEach((k) => keys.add(k.name))
    },
    `moved to ${to.name || to.username}`,
  )
  scopedKeys.value = [...keys]
  // Stay open to show what happened when something needs reading.
  if (!failed && !keys.size) showMove.value = false
}
function goToClient(id: number) {
  showMove.value = false
  router.push({ name: 'client-detail', params: { id }, query: { tab: 'numbers' } })
}

// ─── Delete ──────────────────────────────────────────────────────────────────
const showDelete = ref(false)
const deleteTargets = ref<ClientNumber[]>([])
function openDelete(targets: ClientNumber[]) {
  deleteTargets.value = targets
  bulkResults.value = []
  editing.value = null
  showDelete.value = true
}
async function submitDelete() {
  const failed = await runBulk(deleteTargets.value, (n) => deleteNumber(props.client.id, n.id).then(() => {}), 'deleted')
  if (!failed) showDelete.value = false
}

// ─── CSV export ──────────────────────────────────────────────────────────────
function csvCell(v: unknown): string {
  const s = String(v ?? '')
  // Quote anything with separators, and defuse spreadsheet formulas.
  const safe = /^[=+\-@\t\r]/.test(s) && !/^\+?\d+$/.test(s) ? `'${s}` : s
  return /[",\n\r]/.test(safe) ? `"${safe.replace(/"/g, '""')}"` : safe
}
function exportCsv(rows: ClientNumber[]) {
  const header = ['number', 'carrier', 'tag', 'group', 'webhook', 'auto_reply', 'auto_reply_message', 'email_delivery', 'email_addresses', 'email_mode', 'ignore_stop']
  const lines = rows.map((n) =>
    [
      n.number,
      n.carrier,
      n.tag,
      n.group,
      n.webhook,
      n.settings?.auto_reply_enabled ? 'on' : 'off',
      n.settings?.auto_reply_message ?? '',
      n.settings?.email_delivery_enabled ? 'on' : 'off',
      n.settings?.email_delivery_addresses ?? '',
      n.settings?.email_delivery_enabled ? n.settings?.email_delivery_mode ?? '' : '',
      n.ignore_stop_cmd_sending ? 'yes' : 'no',
    ]
      .map(csvCell)
      .join(','),
  )
  const blob = new Blob([[header.join(','), ...lines].join('\r\n') + '\r\n'], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${props.client.username}-numbers-${new Date().toISOString().slice(0, 10)}.csv`
  a.click()
  URL.revokeObjectURL(url)
}

// ─── Add numbers ─────────────────────────────────────────────────────────────
const showAdd = ref(false)
const addCarrier = ref('telnyx')
const addRaw = ref('')
const addTag = ref('')
const addGroup = ref('')
const adding = ref(false)
const addResults = ref<{ num: string; status: 'pending' | 'added' | 'skipped' | 'failed'; detail?: string }[]>([])
const parsed = computed(() => parseNumbersCsv(addRaw.value))

function openAdd() {
  addRaw.value = ''
  addTag.value = ''
  addGroup.value = ''
  addResults.value = []
  showAdd.value = true
}
async function submitAdd() {
  const { valid } = parsed.value
  if (!valid.length) return
  adding.value = true
  const existing = new Set(numbers.value.map((n) => n.number))
  addResults.value = valid.map((num) => ({
    num,
    status: existing.has(num) ? 'skipped' : 'pending',
    detail: existing.has(num) ? 'already on this client' : undefined,
  }))
  for (const r of addResults.value) {
    if (r.status !== 'pending') continue
    try {
      await addNumber(props.client.id, r.num, addCarrier.value, addTag.value || undefined, addGroup.value || undefined)
      r.status = 'added'
      existing.add(r.num)
    } catch (e) {
      const msg = errorMessage(e)
      if (msg.toLowerCase().includes('already exists')) {
        r.status = 'skipped'
        r.detail = 'belongs to another client: move it from there'
      } else {
        r.status = 'failed'
        r.detail = msg
      }
    }
  }
  adding.value = false
  const added = addResults.value.filter((r) => r.status === 'added').length
  const failed = addResults.value.filter((r) => r.status === 'failed').length
  if (failed) toasts.error(`${added} added, ${failed} failed.`)
  else toasts.success(`${added} number${added === 1 ? '' : 's'} added.`)
  emit('changed')
}

// Who already owns a number the user is about to add, so they can move it instead.
const ownerOf = (num: string) => props.allClients.find((c) => c.numbers?.some((n) => n.number === num))

// ─── Edit one number ─────────────────────────────────────────────────────────
const editing = ref<ClientNumber | null>(null)
const editForm = ref({ carrier: '', tag: '', group: '', webhook: '', ignore_stop_cmd_sending: false })
const savingEdit = ref(false)
function openEdit(n: ClientNumber) {
  editing.value = n
  editForm.value = {
    carrier: n.carrier,
    tag: n.tag || '',
    group: n.group || '',
    webhook: n.webhook || '',
    ignore_stop_cmd_sending: n.ignore_stop_cmd_sending,
  }
}
async function submitEdit() {
  if (!editing.value) return
  savingEdit.value = true
  try {
    await updateNumber(props.client.id, editing.value.id, { ...editForm.value })
    toasts.success(`${formatNumber(editing.value.number)} saved.`)
    editing.value = null
    emit('changed')
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    savingEdit.value = false
  }
}

// ─── Auto-reply (one number) ─────────────────────────────────────────────────
const arNumber = ref<ClientNumber | null>(null)
const arConfig = ref<AutoReplyConfig | null>(null)
const arForm = ref({ enabled: false, message: '', cooldown_secs: 60 })
const arLoading = ref(false)
const arSaving = ref(false)
async function openAutoReply(n: ClientNumber) {
  arNumber.value = n
  arConfig.value = null
  arLoading.value = true
  try {
    const cfg = await getAutoReply(n.id)
    arConfig.value = cfg
    arForm.value = { enabled: cfg.enabled, message: cfg.message || '', cooldown_secs: cfg.cooldown_secs ?? 60 }
  } catch (e) {
    toasts.error(errorMessage(e))
    arNumber.value = null
  } finally {
    arLoading.value = false
  }
}
async function submitAutoReply() {
  if (!arNumber.value) return
  arSaving.value = true
  try {
    await updateAutoReply(arNumber.value.id, { ...arForm.value })
    toasts.success('Auto-reply saved.')
    arConfig.value = await getAutoReply(arNumber.value.id)
    emit('changed')
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    arSaving.value = false
  }
}

// ─── Email delivery (one number) ─────────────────────────────────────────────
const edNumber = ref<ClientNumber | null>(null)
const edConfig = ref<EmailDeliveryConfig | null>(null)
const edForm = ref({ enabled: false, addresses: '', mode: 'both' })
const edLoading = ref(false)
const edSaving = ref(false)
const emailValid = computed(() => {
  const raw = edForm.value.addresses.trim()
  if (!raw) return false
  return raw
    .split(',')
    .map((a) => a.trim())
    .every((a) => /^[^\s@,]+@[^\s@,]+\.[^\s@,]+$/.test(a))
})
async function openEmailDelivery(n: ClientNumber) {
  edNumber.value = n
  edConfig.value = null
  edLoading.value = true
  try {
    const cfg = await getEmailDelivery(n.id)
    edConfig.value = cfg
    edForm.value = { enabled: cfg.enabled, addresses: cfg.addresses || '', mode: cfg.mode || 'both' }
  } catch (e) {
    toasts.error(errorMessage(e))
    edNumber.value = null
  } finally {
    edLoading.value = false
  }
}
async function submitEmailDelivery() {
  if (!edNumber.value) return
  if (edForm.value.enabled && !emailValid.value) {
    toasts.error('Enter at least one valid email address (comma-separated).')
    return
  }
  edSaving.value = true
  try {
    await updateEmailDelivery(edNumber.value.id, { ...edForm.value })
    toasts.success('Email delivery saved.')
    edConfig.value = await getEmailDelivery(edNumber.value.id)
    emit('changed')
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    edSaving.value = false
  }
}

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`
</script>

<template>
  <div class="space-y-3">
    <!-- Toolbar -->
    <div class="flex flex-wrap items-center gap-2">
      <input
        v-model="search"
        type="search"
        placeholder="Search number, tag, group or webhook"
        aria-label="Search numbers"
        class="w-full max-w-xs rounded-md border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm text-slate-100 placeholder-slate-500 focus:border-indigo-500 focus:outline-none"
      />
      <select
        v-if="usedCarriers.length > 1"
        v-model="carrierFilter"
        aria-label="Filter by carrier"
        class="rounded-md border border-slate-700 bg-slate-900 px-2 py-1.5 text-xs text-slate-200 focus:border-indigo-500 focus:outline-none"
      >
        <option value="">All carriers</option>
        <option v-for="c in usedCarriers" :key="c" :value="c">{{ c }}</option>
      </select>
      <div role="group" aria-label="Show" class="flex rounded-md border border-slate-700 p-0.5">
        <button
          v-for="f in features"
          :key="f.key"
          type="button"
          class="rounded px-2.5 py-1 text-xs focus-visible:outline-2 focus-visible:outline-indigo-500"
          :class="feature === f.key ? 'bg-slate-700 text-slate-100' : 'text-slate-400 hover:text-slate-200'"
          :aria-pressed="feature === f.key"
          @click="feature = f.key"
        >
          {{ f.label }}
        </button>
      </div>
      <div class="ml-auto flex gap-2">
        <button v-if="numbers.length" type="button" :class="btn" @click="exportCsv(visible)">
          Export {{ filtered ? `${visible.length} shown` : 'all' }} as CSV
        </button>
        <button type="button" :class="primary" @click="openAdd">Add numbers</button>
      </div>
    </div>

    <!-- Selection bar -->
    <div
      v-if="selected.size"
      class="flex flex-wrap items-center gap-2 rounded-lg border border-indigo-900/60 bg-indigo-950/30 px-3 py-2"
      role="region"
      aria-label="Bulk actions"
    >
      <span class="text-sm text-slate-200">{{ plural(selected.size, 'number') }} selected</span>
      <span v-if="selected.size > visibleSelected" class="text-xs text-slate-400">
        ({{ selected.size - visibleSelected }} hidden by filters)
      </span>
      <div class="ml-auto flex flex-wrap gap-2">
        <button type="button" :class="btn" @click="openBulkEdit">Change carrier, tag or group</button>
        <button type="button" :class="btn" @click="openBulkAr">Auto-reply</button>
        <button type="button" :class="btn" @click="openMove(selectedNumbers)">Move to client</button>
        <button type="button" :class="btn" @click="exportCsv(selectedNumbers)">Export</button>
        <button type="button" class="rounded-md border border-red-900 px-2.5 py-1 text-xs text-red-300 hover:bg-red-950" @click="openDelete(selectedNumbers)">
          Delete
        </button>
        <button type="button" class="px-1.5 text-xs text-slate-400 hover:text-slate-200" @click="selected = new Set()">
          Clear
        </button>
      </div>
    </div>

    <!-- Table -->
    <div class="overflow-hidden rounded-lg border border-slate-800 bg-slate-900">
      <div v-if="!numbers.length" class="px-6 py-10 text-center">
        <p class="text-sm text-slate-300">No numbers yet.</p>
        <p class="mx-auto mt-1 max-w-md text-sm text-slate-500">
          Messages to or from a number only reach this client once the number is assigned here. Paste a list to add many
          at once.
        </p>
        <button type="button" :class="[primary, 'mt-4']" @click="openAdd">Add numbers</button>
      </div>
      <div v-else class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead class="text-xs text-slate-500">
            <tr class="border-b border-slate-800 text-left">
              <th scope="col" class="w-10 px-4 py-2">
                <input
                  type="checkbox"
                  class="accent-indigo-500"
                  :checked="allVisibleSelected"
                  :indeterminate="someVisibleSelected"
                  :aria-label="allVisibleSelected ? 'Deselect all shown' : 'Select all shown'"
                  @change="toggleSelectVisible"
                />
              </th>
              <th scope="col" class="px-4 py-2 font-medium">Number</th>
              <th scope="col" class="px-4 py-2 font-medium">Carrier</th>
              <th scope="col" class="px-4 py-2 font-medium">Tag / group</th>
              <th scope="col" class="px-4 py-2 font-medium">Extras</th>
              <th scope="col" class="px-4 py-2"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody class="divide-y divide-slate-800/60">
            <tr v-if="!visible.length">
              <td colspan="6" class="px-4 py-6 text-sm text-slate-500">
                No numbers match.
                <button type="button" class="ml-1 text-indigo-300 underline" @click="clearFilters">Clear filters</button>
              </td>
            </tr>
            <tr
              v-for="n in visible"
              :key="n.id"
              :class="selected.has(n.id) ? 'bg-indigo-950/20' : 'hover:bg-slate-800/30'"
            >
              <td class="px-4 py-2">
                <input
                  type="checkbox"
                  class="accent-indigo-500"
                  :checked="selected.has(n.id)"
                  :aria-label="`Select ${formatNumber(n.number)}`"
                  @change="toggleSelect(n.id)"
                />
              </td>
              <td class="whitespace-nowrap px-4 py-2 font-medium tabular-nums text-slate-100">{{ formatNumber(n.number) }}</td>
              <td class="px-4 py-2 text-slate-400">{{ n.carrier }}</td>
              <td class="px-4 py-2 text-xs">
                <span v-if="n.tag" class="text-slate-300">{{ n.tag }}</span>
                <span v-if="n.tag && n.group" class="text-slate-600"> / </span>
                <span v-if="n.group" class="text-slate-400">{{ n.group }}</span>
                <span v-if="!n.tag && !n.group" class="text-slate-600">—</span>
              </td>
              <td class="px-4 py-2 text-xs">
                <ul class="flex flex-wrap gap-x-3 gap-y-0.5 text-slate-300">
                  <li v-if="n.settings?.auto_reply_enabled">Auto-reply</li>
                  <li v-if="n.settings?.email_delivery_enabled">
                    {{ n.settings.email_delivery_mode === 'email_only' ? 'Email only' : 'Email copy' }}
                  </li>
                  <li v-if="n.webhook" :title="n.webhook">Own webhook</li>
                  <li v-if="n.ignore_stop_cmd_sending" title="The PBX’s “Reply STOP to end messages.” notice is dropped, and auto-replies are off">
                    Drops STOP notice
                  </li>
                  <li
                    v-if="!n.settings?.auto_reply_enabled && !n.settings?.email_delivery_enabled && !n.webhook && !n.ignore_stop_cmd_sending"
                    class="text-slate-600"
                  >
                    —
                  </li>
                </ul>
              </td>
              <td class="whitespace-nowrap px-4 py-2 text-right">
                <div class="flex justify-end gap-1.5">
                  <RouterLink :to="{ name: 'check', query: { number: n.number } }" :class="btn" title="Check why messages to or from this number aren’t arriving">Check</RouterLink>
                  <button type="button" :class="btn" @click="openEdit(n)">Edit</button>
                  <button type="button" :class="btn" @click="openAutoReply(n)">Auto-reply</button>
                  <button type="button" :class="btn" @click="openEmailDelivery(n)">Email</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="numbers.length" class="border-t border-slate-800 px-4 py-1.5 text-[11px] text-slate-500">
        {{ filtered ? `${visible.length} of ${numbers.length} shown` : plural(numbers.length, 'number') }}
      </p>
    </div>

    <!-- Add numbers -->
    <AppModal v-if="showAdd" title="Add numbers" wide @close="showAdd = false">
      <div class="space-y-4">
        <div>
          <label for="add-raw" class="mb-1 block text-xs font-medium text-slate-400">Numbers</label>
          <textarea
            id="add-raw"
            v-model="addRaw"
            rows="6"
            :disabled="adding"
            placeholder="One per line or comma-separated, e.g. +1 250 555 1234"
            :class="[input, 'font-mono']"
          />
          <p v-if="addRaw.trim()" class="mt-1 text-xs text-slate-400">
            {{ parsed.valid.length }} valid<template v-if="parsed.invalid.length">, {{ parsed.invalid.length }} not a phone number</template>
          </p>
          <p v-if="parsed.invalid.length" class="mt-1 text-xs text-red-300">Skipped: {{ parsed.invalid.join(', ') }}</p>
          <details v-if="parsed.rewritten.length" class="mt-1 text-xs text-slate-500">
            <summary class="cursor-pointer">{{ parsed.rewritten.length }} reformatted</summary>
            <div class="mt-1 max-h-24 overflow-y-auto">
              <div v-for="r in parsed.rewritten" :key="r.from">{{ r.from }} → {{ r.to }}</div>
            </div>
          </details>
        </div>
        <div class="grid gap-3 sm:grid-cols-3">
          <div>
            <label for="add-carrier" class="mb-1 block text-xs font-medium text-slate-400">Carrier</label>
            <select id="add-carrier" v-model="addCarrier" :disabled="adding" :class="input">
              <option v-for="c in carriers" :key="c.id" :value="c.name">{{ c.name }}</option>
              <option v-if="!carriers.length" value="telnyx">telnyx</option>
            </select>
          </div>
          <div>
            <label for="add-tag" class="mb-1 block text-xs font-medium text-slate-400">Tag <span class="text-slate-600">(optional)</span></label>
            <input id="add-tag" v-model="addTag" :disabled="adding" :class="input" />
          </div>
          <div>
            <label for="add-group" class="mb-1 block text-xs font-medium text-slate-400">Group <span class="text-slate-600">(optional)</span></label>
            <input id="add-group" v-model="addGroup" :disabled="adding" :class="input" />
          </div>
        </div>

        <div v-if="addResults.length" class="max-h-56 overflow-y-auto rounded-md border border-slate-800">
          <div
            v-for="r in addResults"
            :key="r.num"
            class="flex items-center justify-between gap-3 border-b border-slate-800/50 px-3 py-1.5 text-xs last:border-0"
          >
            <span class="font-mono text-slate-300">{{ formatNumber(r.num) }}</span>
            <span class="text-right">
              <span
                :class="{
                  'text-slate-500': r.status === 'pending',
                  'text-emerald-300': r.status === 'added',
                  'text-amber-200': r.status === 'skipped',
                  'text-red-300': r.status === 'failed',
                }"
              >
                {{ { pending: 'Waiting', added: 'Added', skipped: 'Skipped', failed: 'Failed' }[r.status] }}
              </span>
              <span v-if="r.detail" class="text-slate-500">
                ·
                <template v-if="r.status === 'skipped' && ownerOf(r.num) && ownerOf(r.num)!.id !== client.id">
                  on
                  <RouterLink
                    :to="{ name: 'client-detail', params: { id: ownerOf(r.num)!.id }, query: { tab: 'numbers' } }"
                    class="text-indigo-300 hover:underline"
                    @click="showAdd = false"
                  >
                    {{ ownerOf(r.num)!.name || ownerOf(r.num)!.username }}
                  </RouterLink>
                </template>
                <template v-else>{{ r.detail }}</template>
              </span>
            </span>
          </div>
        </div>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="showAdd = false">{{ addResults.length ? 'Done' : 'Cancel' }}</button>
        <button type="button" :class="primary" :disabled="adding || !parsed.valid.length" @click="submitAdd">
          {{ adding ? 'Adding…' : `Add ${plural(parsed.valid.length, 'number')}` }}
        </button>
      </template>
    </AppModal>

    <!-- Edit one number -->
    <AppModal v-if="editing" :title="`Edit ${formatNumber(editing.number)}`" @close="editing = null">
      <form id="edit-number-form" class="space-y-4" @submit.prevent="submitEdit">
        <div>
          <label for="en-carrier" class="mb-1 block text-xs font-medium text-slate-400">Carrier</label>
          <select id="en-carrier" v-model="editForm.carrier" :class="input">
            <option v-for="c in carriers" :key="c.id" :value="c.name">{{ c.name }}</option>
            <option v-if="!carriers.some((c) => c.name === editForm.carrier)" :value="editForm.carrier">
              {{ editForm.carrier }}
            </option>
          </select>
          <p class="mt-1 text-xs text-slate-500">Outbound messages from this number are sent through this carrier.</p>
        </div>
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label for="en-tag" class="mb-1 block text-xs font-medium text-slate-400">Tag</label>
            <input id="en-tag" v-model="editForm.tag" :class="input" />
          </div>
          <div>
            <label for="en-group" class="mb-1 block text-xs font-medium text-slate-400">Group</label>
            <input id="en-group" v-model="editForm.group" :class="input" />
          </div>
        </div>
        <div>
          <label for="en-webhook" class="mb-1 block text-xs font-medium text-slate-400">Webhook for this number</label>
          <input id="en-webhook" v-model="editForm.webhook" placeholder="Leave blank to use the client’s default" :class="input" />
        </div>
        <label class="flex items-start gap-2 text-sm text-slate-300">
          <input v-model="editForm.ignore_stop_cmd_sending" type="checkbox" class="mt-0.5 accent-indigo-500" />
          <span>
            Drop the PBX’s STOP notice
            <span class="block text-xs text-slate-500">
              Some PBXs send “Reply STOP to end messages.” as a separate text. Tick this to drop it instead of sending it.
              Auto-replies are also turned off for this number.
            </span>
          </span>
        </label>
      </form>
      <template #footer>
        <div class="mr-auto flex gap-2">
          <button type="button" :class="btn" @click="openMove([editing])">Move to client…</button>
          <button type="button" class="rounded-md border border-red-900 px-2.5 py-1 text-xs text-red-300 hover:bg-red-950" @click="openDelete([editing])">
            Delete
          </button>
        </div>
        <button type="button" :class="secondary" @click="editing = null">Cancel</button>
        <button type="submit" form="edit-number-form" :class="primary" :disabled="savingEdit">
          {{ savingEdit ? 'Saving…' : 'Save' }}
        </button>
      </template>
    </AppModal>

    <!-- Bulk edit -->
    <AppModal v-if="showBulkEdit" :title="`Change ${plural(selectedNumbers.length, 'number')}`" @close="showBulkEdit = false">
      <div class="space-y-3">
        <p class="text-xs text-slate-500">Tick what to change. Unticked fields keep each number’s current value.</p>
        <div v-for="f in (['carrier', 'tag', 'group'] as const)" :key="f" class="flex items-center gap-3">
          <label class="flex w-24 shrink-0 items-center gap-2 text-sm capitalize text-slate-300">
            <input v-model="bulkEdit[f].on" type="checkbox" class="accent-indigo-500" :disabled="bulkRunning" />
            {{ f }}
          </label>
          <select
            v-if="f === 'carrier'"
            v-model="bulkEdit.carrier.value"
            :aria-label="'New carrier'"
            :disabled="!bulkEdit.carrier.on || bulkRunning"
            :class="input"
          >
            <option v-for="c in carriers" :key="c.id" :value="c.name">{{ c.name }}</option>
          </select>
          <input
            v-else
            v-model="bulkEdit[f].value"
            :aria-label="`New ${f}`"
            :placeholder="bulkEdit[f].on ? 'Blank clears it' : ''"
            :disabled="!bulkEdit[f].on || bulkRunning"
            :class="input"
          />
        </div>
        <ul v-if="bulkResults.length" class="max-h-40 overflow-y-auto rounded-md border border-slate-800 text-xs">
          <li v-for="r in bulkResults" :key="r.num" class="flex justify-between gap-3 border-b border-slate-800/50 px-3 py-1.5 last:border-0">
            <span class="font-mono text-slate-300">{{ formatNumber(r.num) }}</span>
            <span :class="r.ok ? 'text-emerald-300' : 'text-red-300'">{{ r.ok ? 'Done' : r.detail }}</span>
          </li>
        </ul>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="showBulkEdit = false">Close</button>
        <button type="button" :class="primary" :disabled="bulkRunning || !bulkEditAny" @click="submitBulkEdit">
          {{ bulkRunning ? 'Saving…' : `Change ${plural(selectedNumbers.length, 'number')}` }}
        </button>
      </template>
    </AppModal>

    <!-- Bulk auto-reply -->
    <AppModal v-if="showBulkAr" :title="`Auto-reply for ${plural(selectedNumbers.length, 'number')}`" @close="showBulkAr = false">
      <div class="space-y-4">
        <label class="flex items-center gap-2 text-sm text-slate-300">
          <input v-model="bulkArForm.enabled" type="checkbox" class="accent-indigo-500" :disabled="bulkRunning" />
          Turn auto-reply on
        </label>
        <div v-if="bulkArForm.enabled" class="space-y-3">
          <div>
            <label for="bar-msg" class="mb-1 block text-xs font-medium text-slate-400">
              Reply <span class="text-slate-600">(blank uses the gateway’s default message)</span>
            </label>
            <textarea id="bar-msg" v-model="bulkArForm.message" rows="2" :disabled="bulkRunning" :class="input" />
          </div>
          <div>
            <label for="bar-cd" class="mb-1 block text-xs font-medium text-slate-400">Wait before replying to the same sender again (seconds)</label>
            <input id="bar-cd" v-model.number="bulkArForm.cooldown_secs" type="number" min="0" :disabled="bulkRunning" :class="input" />
          </div>
        </div>
        <p v-else class="text-xs text-slate-500">Auto-reply will be turned off on every selected number.</p>
        <ul v-if="bulkResults.length" class="max-h-40 overflow-y-auto rounded-md border border-slate-800 text-xs">
          <li v-for="r in bulkResults" :key="r.num" class="flex justify-between gap-3 border-b border-slate-800/50 px-3 py-1.5 last:border-0">
            <span class="font-mono text-slate-300">{{ formatNumber(r.num) }}</span>
            <span :class="r.ok ? 'text-emerald-300' : 'text-red-300'">{{ r.ok ? 'Done' : r.detail }}</span>
          </li>
        </ul>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="showBulkAr = false">Close</button>
        <button type="button" :class="primary" :disabled="bulkRunning" @click="submitBulkAr">
          {{ bulkRunning ? 'Applying…' : `Apply to ${plural(selectedNumbers.length, 'number')}` }}
        </button>
      </template>
    </AppModal>

    <!-- Move -->
    <AppModal
      v-if="showMove"
      :title="moveTargets.length === 1 ? `Move ${formatNumber(moveTargets[0]!.number)}` : `Move ${plural(moveTargets.length, 'number')}`"
      @close="showMove = false"
    >
      <div v-if="bulkResults.length && !bulkRunning" class="space-y-3">
        <ul class="max-h-40 overflow-y-auto rounded-md border border-slate-800 text-xs">
          <li v-for="r in bulkResults" :key="r.num" class="flex justify-between gap-3 border-b border-slate-800/50 px-3 py-1.5 last:border-0">
            <span class="font-mono text-slate-300">{{ formatNumber(r.num) }}</span>
            <span :class="r.ok ? 'text-emerald-300' : 'text-red-300'">{{ r.ok ? 'Moved' : r.detail }}</span>
          </li>
        </ul>
        <p v-if="scopedKeys.length" class="rounded-md border border-amber-900/50 bg-amber-950/30 px-3 py-2 text-xs text-amber-100">
          {{ scopedKeys.length === 1 ? 'API key' : 'API keys' }} {{ scopedKeys.map((k) => `“${k}”`).join(', ') }} on
          {{ client.name || client.username }} {{ scopedKeys.length === 1 ? 'was' : 'were' }} limited to
          {{ moveTargets.length === 1 ? 'this number' : 'some of these numbers' }}, and can no longer send from
          {{ moveTargets.length === 1 ? 'it' : 'them' }}. Check them under API keys.
        </p>
      </div>
      <div v-else class="space-y-3">
        <p class="text-sm text-slate-300">
          Messages to and from {{ moveTargets.length === 1 ? 'this number' : 'these numbers' }} go to the new client as soon
          as you move. Auto-reply, email delivery and per-number limits go with
          {{ moveTargets.length === 1 ? 'it' : 'them' }}. Past messages stay with {{ client.name || client.username }}.
        </p>
        <div>
          <label for="move-search" class="mb-1 block text-xs font-medium text-slate-400">Move to</label>
          <input id="move-search" v-model="moveSearch" type="search" placeholder="Find a client" :class="input" :disabled="bulkRunning" />
          <ul class="mt-2 max-h-56 overflow-y-auto rounded-md border border-slate-800" role="listbox" aria-label="Clients">
            <li v-if="!moveChoices.length" class="px-3 py-2 text-xs text-slate-500">No other clients match.</li>
            <li
              v-for="c in moveChoices"
              :key="c.id"
              role="option"
              :aria-selected="moveTo === c.id"
              tabindex="0"
              class="flex cursor-pointer items-center justify-between gap-3 border-b border-slate-800/50 px-3 py-2 text-sm last:border-0 focus-visible:outline-2 focus-visible:outline-indigo-500"
              :class="moveTo === c.id ? 'bg-indigo-950/50' : 'hover:bg-slate-800/50'"
              @click="moveTo = c.id"
              @keydown.enter.prevent="moveTo = c.id"
              @keydown.space.prevent="moveTo = c.id"
            >
              <span class="min-w-0">
                <span class="block truncate text-slate-100">{{ c.name || c.username }}</span>
                <span class="block truncate font-mono text-xs text-slate-500">{{ c.username }}</span>
              </span>
              <span class="shrink-0 text-xs text-slate-500">{{ typeOf(c) }} · {{ plural(c.numbers?.length ?? 0, 'number') }}</span>
            </li>
          </ul>
        </div>
        <p v-if="moveTarget && typeOf(moveTarget) !== typeOf(client)" class="text-xs text-amber-200">
          {{ moveTarget.name || moveTarget.username }} is {{ typeOf(moveTarget) === 'PBX' ? 'a PBX' : 'an app' }}, not
          {{ typeOf(client) === 'PBX' ? 'a PBX' : 'an app' }}: inbound messages will be delivered
          {{ typeOf(moveTarget) === 'PBX' ? 'over SMPP and MM4' : 'by webhook' }} instead.
        </p>
      </div>
      <template #footer>
        <template v-if="bulkResults.length && !bulkRunning">
          <button v-if="moveTarget" type="button" :class="secondary" @click="goToClient(moveTarget.id)">
            Open {{ moveTarget.name || moveTarget.username }}
          </button>
          <button type="button" :class="primary" @click="showMove = false">Done</button>
        </template>
        <template v-else>
          <button type="button" :class="secondary" @click="showMove = false">Cancel</button>
          <button type="button" :class="primary" :disabled="!moveTarget || bulkRunning" @click="submitMove">
            {{ bulkRunning ? 'Moving…' : moveTarget ? `Move to ${moveTarget.name || moveTarget.username}` : 'Choose a client' }}
          </button>
        </template>
      </template>
    </AppModal>

    <!-- Delete -->
    <AppModal
      v-if="showDelete"
      :title="deleteTargets.length === 1 ? `Delete ${formatNumber(deleteTargets[0]!.number)}` : `Delete ${plural(deleteTargets.length, 'number')}`"
      @close="showDelete = false"
    >
      <div class="space-y-3">
        <p class="text-sm text-slate-300">
          {{ deleteTargets.length === 1 ? 'This number' : 'These numbers' }} will stop routing to
          {{ client.name || client.username }} straight away, and {{ deleteTargets.length === 1 ? 'its' : 'their' }}
          auto-reply and email settings are deleted. To give {{ deleteTargets.length === 1 ? 'it' : 'them' }} to another
          client instead, use Move.
        </p>
        <ul v-if="deleteTargets.length > 1 && !bulkResults.length" class="max-h-32 overflow-y-auto font-mono text-xs text-slate-400">
          <li v-for="n in deleteTargets" :key="n.id">{{ formatNumber(n.number) }}</li>
        </ul>
        <ul v-if="bulkResults.length" class="max-h-40 overflow-y-auto rounded-md border border-slate-800 text-xs">
          <li v-for="r in bulkResults" :key="r.num" class="flex justify-between gap-3 border-b border-slate-800/50 px-3 py-1.5 last:border-0">
            <span class="font-mono text-slate-300">{{ formatNumber(r.num) }}</span>
            <span :class="r.ok ? 'text-emerald-300' : 'text-red-300'">{{ r.ok ? 'Deleted' : r.detail }}</span>
          </li>
        </ul>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="showDelete = false">Cancel</button>
        <button
          type="button"
          class="rounded-md bg-red-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-red-500 disabled:opacity-50"
          :disabled="bulkRunning"
          @click="submitDelete"
        >
          {{ bulkRunning ? 'Deleting…' : `Delete ${plural(deleteTargets.length, 'number')}` }}
        </button>
      </template>
    </AppModal>

    <!-- Auto-reply (one number) -->
    <AppModal v-if="arNumber" :title="`Auto-reply for ${formatNumber(arNumber.number)}`" @close="arNumber = null">
      <div v-if="arLoading" class="h-24 animate-pulse rounded bg-slate-800/50" />
      <div v-else-if="arConfig" class="space-y-4">
        <p
          v-if="!arConfig.master_enabled"
          class="rounded-md border border-amber-900/50 bg-amber-950/30 px-3 py-2 text-xs text-amber-100"
        >
          Auto-reply is turned off for the whole gateway (AUTO_REPLY_ENABLED), so nothing will be sent even if you turn it on
          here.
        </p>
        <p v-else-if="arConfig.suppressed_by_stop" class="rounded-md border border-amber-900/50 bg-amber-950/30 px-3 py-2 text-xs text-amber-100">
          This number is set to drop the PBX’s STOP notice, which also turns auto-replies off. Change that under Edit.
        </p>
        <p class="text-xs text-slate-400">
          Right now: <span :class="arConfig.effective_enabled ? 'text-emerald-300' : 'text-slate-300'">
            {{ arConfig.effective_enabled ? 'replying' : 'not replying' }}
          </span>
        </p>
        <label class="flex items-center gap-2 text-sm text-slate-300">
          <input v-model="arForm.enabled" type="checkbox" class="accent-indigo-500" />
          Reply automatically to messages sent to this number
        </label>
        <div v-if="arForm.enabled" class="space-y-3">
          <div>
            <label for="ar-msg" class="mb-1 block text-xs font-medium text-slate-400">Reply</label>
            <textarea id="ar-msg" v-model="arForm.message" rows="2" :class="input" :placeholder="arConfig.env_default_fallback || ''" />
            <p v-if="arConfig.env_default_fallback" class="mt-1 text-xs text-slate-500">Blank uses the gateway default shown.</p>
          </div>
          <div>
            <label for="ar-cd" class="mb-1 block text-xs font-medium text-slate-400">Wait before replying to the same sender again (seconds)</label>
            <input id="ar-cd" v-model.number="arForm.cooldown_secs" type="number" min="0" :class="input" />
          </div>
        </div>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="arNumber = null">Close</button>
        <button v-if="arConfig" type="button" :class="primary" :disabled="arSaving" @click="submitAutoReply">
          {{ arSaving ? 'Saving…' : 'Save' }}
        </button>
      </template>
    </AppModal>

    <!-- Email delivery (one number) -->
    <AppModal v-if="edNumber" :title="`Email delivery for ${formatNumber(edNumber.number)}`" @close="edNumber = null">
      <div v-if="edLoading" class="h-24 animate-pulse rounded bg-slate-800/50" />
      <div v-else-if="edConfig" class="space-y-4">
        <p
          v-if="!edConfig.master_enabled || !edConfig.smtp_configured"
          class="rounded-md border border-amber-900/50 bg-amber-950/30 px-3 py-2 text-xs text-amber-100"
        >
          {{
            !edConfig.master_enabled
              ? 'Email delivery is turned off for the whole gateway (EMAIL_DELIVERY_ENABLED).'
              : 'SMTP isn’t configured on the gateway, so no email can be sent.'
          }}
          Settings saved here take effect once that’s fixed.
        </p>
        <label class="flex items-center gap-2 text-sm text-slate-300">
          <input v-model="edForm.enabled" type="checkbox" class="accent-indigo-500" />
          Email messages sent to this number
        </label>
        <div v-if="edForm.enabled" class="space-y-3">
          <div>
            <label for="ed-to" class="mb-1 block text-xs font-medium text-slate-400">Send to</label>
            <input id="ed-to" v-model="edForm.addresses" placeholder="ops@example.com, alerts@example.com" :class="input" />
            <p v-if="edForm.addresses.trim() && !emailValid" class="mt-1 text-xs text-red-300">One or more addresses look wrong.</p>
          </div>
          <fieldset>
            <legend class="mb-1 text-xs font-medium text-slate-400">Also deliver normally?</legend>
            <div class="space-y-1.5 text-sm text-slate-300">
              <label class="flex items-center gap-2">
                <input v-model="edForm.mode" type="radio" value="both" class="accent-indigo-500" />
                Yes, email a copy
              </label>
              <label class="flex items-center gap-2">
                <input v-model="edForm.mode" type="radio" value="email_only" class="accent-indigo-500" />
                No, email only
              </label>
            </div>
            <p v-if="edForm.mode === 'email_only'" class="mt-1.5 text-xs text-amber-200">
              The client won’t receive these messages over webhook, SMPP or MM4.
            </p>
          </fieldset>
        </div>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="edNumber = null">Close</button>
        <button
          v-if="edConfig"
          type="button"
          :class="primary"
          :disabled="edSaving || (edForm.enabled && !emailValid)"
          @click="submitEmailDelivery"
        >
          {{ edSaving ? 'Saving…' : 'Save' }}
        </button>
      </template>
    </AppModal>
  </div>
</template>
