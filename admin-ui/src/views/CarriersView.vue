<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  createCarrier,
  deleteCarrier,
  getOverview,
  listCarriers,
  listClients,
  reassignCarrier,
  reloadCarriers,
  testCarrier,
  updateCarrier,
} from '../api'
import type { Carrier, CarrierStatus, Client, OverviewResponse } from '../api/types'
import AppModal from '../components/AppModal.vue'
import StatusIcon, { type StatusLevel } from '../components/dashboard/StatusIcon.vue'
import { useAuthStore } from '../stores/auth'
import { useToastStore } from '../stores/toast'
import { compactNumber, errorMessage, percent, relativeTime } from '../utils/format'

const toasts = useToastStore()
const auth = useAuthStore()

const carriers = ref<Carrier[]>([])
const traffic = ref<OverviewResponse['carriers']>([])
const clients = ref<Client[]>([])
const loading = ref(true)
const error = ref('')
const now = ref(Date.now())

async function load() {
  error.value = ''
  try {
    const [c, o, cl] = await Promise.allSettled([listCarriers(), getOverview('24h'), listClients()])
    if (c.status === 'rejected') throw c.reason
    carriers.value = c.value ?? []
    traffic.value = o.status === 'fulfilled' ? o.value.carriers ?? [] : []
    clients.value = cl.status === 'fulfilled' ? cl.value ?? [] : []
    now.value = Date.now()
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)

// ─── Per-type facts ──────────────────────────────────────────────────────────
interface TypeInfo {
  label: string
  username?: { label: string; help: string }
  password: { label: string; help: string }
  profile?: { label: string; help: string }
  webhookHelp: string
}
const types: Record<string, TypeInfo> = {
  telnyx: {
    label: 'Telnyx',
    password: { label: 'API key', help: 'From the Telnyx portal under Account settings → Keys & credentials.' },
    profile: {
      label: 'Messaging profile ID',
      help: 'Optional. Sends use this profile when set; otherwise Telnyx picks the number’s profile.',
    },
    webhookHelp: 'Paste it as the inbound webhook URL on the Telnyx messaging profile.',
  },
  twilio: {
    label: 'Twilio',
    username: { label: 'Account SID', help: 'Starts with AC. On the Twilio console home page.' },
    password: { label: 'Auth token', help: 'Next to the Account SID on the Twilio console.' },
    webhookHelp: 'Paste it as “A message comes in” on each number or messaging service. Delivery reports use it too.',
  },
  onevoiceplus: {
    label: 'OneVoicePlus',
    password: { label: 'Developer key', help: 'Your TELUS SDF developer key.' },
    webhookHelp: 'Give it to OneVoicePlus as the inbound message URL.',
  },
}
const typeLabel = (t: string) => types[t]?.label ?? t

const statusInfo: Record<CarrierStatus, { level: StatusLevel; label: string; help: string }> = {
  ok: { level: 'ok', label: 'Sending', help: 'The last send through this carrier worked.' },
  degraded: { level: 'critical', label: 'Last send failed', help: 'The most recent send failed. Check the error and the credentials.' },
  idle: { level: 'idle', label: 'No sends yet', help: 'Nothing has been sent through it since the gateway started.' },
  down: { level: 'critical', label: 'Not loaded', help: 'The gateway couldn’t start this carrier. Try Reload, then check the logs.' },
}

// ─── Derived per-carrier numbers ─────────────────────────────────────────────
const trafficOf = (name: string) => traffic.value.find((t) => t.carrier === name)
function usersOf(name: string) {
  return clients.value
    .map((c) => ({ c, n: (c.numbers ?? []).filter((n) => n.carrier === name).length }))
    .filter((x) => x.n > 0)
    .sort((a, b) => b.n - a.n)
}
function webhookUrl(c: Carrier) {
  const u = c.inbound_url || (c.uuid ? `/inbound/${c.uuid}` : '')
  if (!u || /^https?:\/\//.test(u)) return u
  return auth.displayUrl.replace(/\/+$/, '') + u
}
const webhookIsGuess = (c: Carrier) => !!c.inbound_url && !/^https?:\/\//.test(c.inbound_url)

const copied = ref<number | null>(null)
async function copy(c: Carrier) {
  try {
    await navigator.clipboard.writeText(webhookUrl(c))
    copied.value = c.id
    setTimeout(() => (copied.value = null), 1500)
  } catch {
    toasts.error('Couldn’t copy. Select the URL and copy it by hand.')
  }
}

const otherCarriers = (c: Carrier) => carriers.value.filter((x) => x.id !== c.id)

// ─── Test credentials ────────────────────────────────────────────────────────
const tests = ref<Record<number, { running: boolean; ok?: boolean; detail?: string; ms?: number; at?: number }>>({})
async function runTest(c: Carrier) {
  tests.value[c.id] = { running: true }
  try {
    const r = await testCarrier(c.id)
    tests.value[c.id] = { running: false, ok: r.ok, detail: r.detail, ms: r.latency_ms, at: Date.now() }
  } catch (e) {
    tests.value[c.id] = { running: false, ok: false, detail: errorMessage(e), at: Date.now() }
  }
}

// ─── Reload ──────────────────────────────────────────────────────────────────
const reloading = ref(false)
async function reload() {
  reloading.value = true
  try {
    await reloadCarriers()
    toasts.success('Carriers reloaded from the database.')
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    reloading.value = false
  }
}

// ─── Add ─────────────────────────────────────────────────────────────────────
const showCreate = ref(false)
const creating = ref(false)
const createError = ref('')
const created = ref<Carrier | null>(null)
const form = ref({ name: '', type: 'telnyx', username: '', password: '', profile_id: '' })
const formType = computed(() => types[form.value.type]!)
const nameTaken = computed(() => carriers.value.some((c) => c.name === form.value.name.trim()))
function openCreate() {
  form.value = { name: '', type: 'telnyx', username: '', password: '', profile_id: '' }
  createError.value = ''
  created.value = null
  showCreate.value = true
}
async function submitCreate() {
  createError.value = ''
  creating.value = true
  try {
    const f = form.value
    const res = await createCarrier({
      name: f.name.trim(),
      type: f.type,
      password: f.password.trim(),
      username: formType.value.username ? f.username.trim() : undefined,
      profile_id: formType.value.profile ? f.profile_id.trim() || undefined : undefined,
    })
    await load()
    created.value = carriers.value.find((c) => c.id === res.id) ?? res
  } catch (e) {
    createError.value = errorMessage(e)
  } finally {
    creating.value = false
  }
}

// ─── Edit credentials ────────────────────────────────────────────────────────
const editing = ref<Carrier | null>(null)
const editForm = ref({ username: '', password: '', profile_id: '' })
const saving = ref(false)
const editError = ref('')
function openEdit(c: Carrier) {
  editing.value = c
  editForm.value = { username: '', password: '', profile_id: c.profile_id ?? '' }
  editError.value = ''
}
const editType = computed(() => (editing.value ? types[editing.value.type] : undefined))
const editDirty = computed(() => {
  const e = editing.value
  if (!e) return false
  const f = editForm.value
  return !!f.password.trim() || !!f.username.trim() || (!!editType.value?.profile && f.profile_id.trim() !== (e.profile_id ?? ''))
})
async function submitEdit() {
  const c = editing.value
  if (!c) return
  saving.value = true
  editError.value = ''
  try {
    const f = editForm.value
    const payload: { username?: string; password?: string; profile_id?: string } = {}
    if (f.password.trim()) payload.password = f.password.trim()
    if (editType.value?.username && f.username.trim()) payload.username = f.username.trim()
    if (editType.value?.profile && f.profile_id.trim() !== (c.profile_id ?? '')) payload.profile_id = f.profile_id.trim()
    await updateCarrier(c.id, payload)
    toasts.success(`${c.name} saved. New sends use the new settings straight away.`)
    editing.value = null
    await load()
  } catch (e) {
    editError.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}

// ─── Move numbers ────────────────────────────────────────────────────────────
const moving = ref<Carrier | null>(null)
const moveTo = ref('')
const movingBusy = ref(false)
function openMove(c: Carrier) {
  moving.value = c
  moveTo.value = otherCarriers(c)[0]?.name ?? ''
}
async function submitMove() {
  const c = moving.value
  if (!c || !moveTo.value) return
  movingBusy.value = true
  try {
    const r = await reassignCarrier(c.id, moveTo.value)
    toasts.success(`${r.moved} number${r.moved === 1 ? '' : 's'} now send through ${r.to}.`)
    moving.value = null
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    movingBusy.value = false
  }
}

// ─── Delete ──────────────────────────────────────────────────────────────────
const deleting = ref<Carrier | null>(null)
const deleteConfirm = ref('')
const deletingBusy = ref(false)
function openDelete(c: Carrier) {
  deleting.value = c
  deleteConfirm.value = ''
}
async function submitDelete() {
  const c = deleting.value
  if (!c) return
  deletingBusy.value = true
  try {
    await deleteCarrier(c.id)
    toasts.success(`${c.name} deleted.`)
    deleting.value = null
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    deletingBusy.value = false
  }
}

const input =
  'w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 placeholder-slate-600 focus:border-indigo-500 focus:outline-none'
const primary = 'rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50'
const secondary = 'rounded-md border border-slate-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800 disabled:opacity-50'
const small = 'rounded-md border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800 disabled:opacity-50'
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-end justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-slate-100">Carriers</h1>
        <p class="mt-0.5 text-sm text-slate-400">The providers your numbers send through. Traffic figures cover the last 24 hours.</p>
      </div>
      <div class="flex gap-2">
        <button type="button" :class="secondary" :disabled="reloading" @click="reload">
          {{ reloading ? 'Reloading…' : 'Reload' }}
        </button>
        <button type="button" :class="primary" @click="openCreate">Add carrier</button>
      </div>
    </div>

    <p v-if="error" class="rounded-lg border border-slate-800 bg-slate-900 px-4 py-6 text-sm text-red-300">
      Couldn’t load carriers: {{ error }}
      <button type="button" class="ml-1 text-indigo-300 underline" @click="load">Try again</button>
    </p>
    <div v-else-if="loading" class="space-y-3">
      <div v-for="i in 2" :key="i" class="h-44 animate-pulse rounded-lg bg-slate-900" />
    </div>
    <div v-else-if="!carriers.length" class="rounded-lg border border-slate-800 bg-slate-900 px-6 py-10 text-center">
      <p class="text-sm text-slate-300">No carriers yet.</p>
      <p class="mx-auto mt-1 max-w-md text-sm text-slate-500">
        Numbers need a carrier to send and receive. Add one with the API credentials from your provider.
      </p>
      <button type="button" :class="[primary, 'mt-4']" @click="openCreate">Add carrier</button>
    </div>

    <section
      v-for="c in carriers"
      v-else
      :key="c.id"
      :aria-labelledby="`car-${c.id}`"
      class="rounded-lg border bg-slate-900"
      :class="c.status === 'degraded' || c.status === 'down' ? 'border-red-900/60' : 'border-slate-800'"
    >
      <!-- Header -->
      <div class="flex flex-wrap items-start justify-between gap-3 border-b border-slate-800 px-4 py-3">
        <div class="min-w-0">
          <h2 :id="`car-${c.id}`" class="flex items-center gap-2 text-base font-semibold text-slate-100">
            {{ c.name }}
            <span class="rounded border border-slate-700 px-1.5 py-px text-[11px] font-normal text-slate-400">{{ typeLabel(c.type) }}</span>
          </h2>
          <p v-if="c.status" class="mt-0.5 flex items-center gap-1.5 text-sm" :title="statusInfo[c.status].help">
            <StatusIcon :level="statusInfo[c.status].level" :size="12" />
            <span class="text-slate-200">{{ statusInfo[c.status].label }}</span>
            <span v-if="c.health?.last_success_at && c.status === 'ok'" class="text-xs text-slate-500">
              · last send {{ relativeTime(c.health.last_success_at, now) }}
            </span>
          </p>
        </div>
        <div class="flex flex-wrap gap-1.5">
          <RouterLink :to="{ name: 'messages', query: { carrier: c.name } }" :class="small">Messages</RouterLink>
          <button type="button" :class="small" :disabled="tests[c.id]?.running" @click="runTest(c)">
            {{ tests[c.id]?.running ? 'Testing…' : 'Test credentials' }}
          </button>
          <button type="button" :class="small" @click="openEdit(c)">Change credentials</button>
          <button
            v-if="c.number_count"
            type="button"
            :class="small"
            :disabled="!otherCarriers(c).length"
            :title="otherCarriers(c).length ? undefined : 'Add another carrier first'"
            @click="openMove(c)"
          >
            Move numbers
          </button>
          <button
            type="button"
            class="rounded-md border border-red-900 px-2.5 py-1 text-xs text-red-300 hover:bg-red-950 disabled:cursor-not-allowed disabled:opacity-40"
            :disabled="!!c.number_count"
            :title="c.number_count ? 'Move its numbers to another carrier first' : undefined"
            @click="openDelete(c)"
          >
            Delete
          </button>
        </div>
      </div>

      <!-- Credential test result -->
      <div
        v-if="tests[c.id] && !tests[c.id]!.running"
        role="status"
        class="flex items-start gap-2 border-b px-4 py-2 text-xs"
        :class="tests[c.id]!.ok ? 'border-slate-800 bg-emerald-950/20' : 'border-red-900/40 bg-red-950/20'"
      >
        <StatusIcon :level="tests[c.id]!.ok ? 'ok' : 'critical'" :size="12" class="mt-px" />
        <span class="min-w-0 flex-1 break-words text-slate-200">
          {{ tests[c.id]!.detail }}
          <span v-if="tests[c.id]!.ms != null" class="text-slate-500">({{ tests[c.id]!.ms }} ms)</span>
          <button v-if="!tests[c.id]!.ok" type="button" class="ml-1 text-indigo-300 underline" @click="openEdit(c)">Change credentials</button>
        </span>
        <button type="button" class="text-slate-500 hover:text-slate-300" aria-label="Dismiss" @click="delete tests[c.id]">✕</button>
      </div>

      <!-- Last error -->
      <div
        v-if="(c.status === 'degraded' || c.status === 'down') && c.health?.last_error"
        class="border-b border-red-900/40 bg-red-950/20 px-4 py-2 text-xs"
      >
        <span class="text-red-200">Last error {{ c.health.last_failure_at ? relativeTime(c.health.last_failure_at, now) : '' }}:</span>
        <span class="ml-1 break-words font-mono text-slate-300">{{ c.health.last_error }}</span>
      </div>

      <!-- Figures -->
      <dl class="grid grid-cols-2 gap-px bg-slate-800 sm:grid-cols-4">
        <div class="bg-slate-900 px-4 py-3">
          <dt class="text-xs text-slate-500">Numbers</dt>
          <dd class="mt-0.5 text-lg font-semibold tabular-nums text-slate-100">{{ c.number_count ?? 0 }}</dd>
        </div>
        <div class="bg-slate-900 px-4 py-3">
          <dt class="text-xs text-slate-500">Messages</dt>
          <dd class="mt-0.5 text-lg font-semibold tabular-nums text-slate-100">{{ compactNumber(trafficOf(c.name)?.total ?? 0) }}</dd>
        </div>
        <div class="bg-slate-900 px-4 py-3">
          <dt class="text-xs text-slate-500">Failed</dt>
          <dd class="mt-0.5 flex items-baseline gap-1.5">
            <span class="text-lg font-semibold tabular-nums text-slate-100">{{ compactNumber(trafficOf(c.name)?.failed ?? 0) }}</span>
            <span v-if="trafficOf(c.name)?.total" class="text-xs tabular-nums text-slate-500">
              {{ percent(trafficOf(c.name)!.failed / trafficOf(c.name)!.total) }}
            </span>
          </dd>
        </div>
        <div class="bg-slate-900 px-4 py-3">
          <dt class="text-xs text-slate-500">Delivery reports</dt>
          <dd class="mt-0.5 text-lg font-semibold tabular-nums text-slate-100">{{ compactNumber(trafficOf(c.name)?.delivered ?? 0) }}</dd>
        </div>
      </dl>

      <div class="grid gap-4 px-4 py-3 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <!-- Webhook -->
        <div class="min-w-0">
          <p class="text-xs font-medium text-slate-400">Inbound webhook URL</p>
          <div class="mt-1 flex items-center gap-2">
            <code class="min-w-0 flex-1 truncate rounded border border-slate-800 bg-slate-950 px-2 py-1 text-xs text-slate-200 select-all" :title="webhookUrl(c)">
              {{ webhookUrl(c) }}
            </code>
            <button type="button" :class="small" @click="copy(c)">{{ copied === c.id ? 'Copied' : 'Copy' }}</button>
          </div>
          <p class="mt-1 text-xs text-slate-500">
            {{ types[c.type]?.webhookHelp }}
            <template v-if="webhookIsGuess(c)">
              <span class="text-amber-200">SERVER_ADDRESS isn’t set,</span> so this assumes the gateway’s public address is
              the one this portal uses. Check it before pasting.
            </template>
          </p>
          <p class="mt-2 text-xs text-slate-500">
            <template v-if="c.health?.last_inbound_at">
              Last inbound message {{ relativeTime(c.health.last_inbound_at, now) }}.
            </template>
            <template v-else>No inbound messages since the gateway started.</template>{{ ' ' }}
            <template v-if="c.type === 'twilio'">
              {{ c.health?.last_status_callback_at ? `Last delivery report ${relativeTime(c.health.last_status_callback_at, now)}.` : 'No delivery reports yet.' }}
            </template>
          </p>
          <p v-if="c.profile_id" class="mt-1 text-xs text-slate-500">
            Messaging profile <span class="font-mono text-slate-400">{{ c.profile_id }}</span>
          </p>
        </div>

        <!-- Who uses it -->
        <div class="min-w-0">
          <p class="text-xs font-medium text-slate-400">Used by</p>
          <p v-if="!usersOf(c.name).length" class="mt-1 text-xs text-slate-500">No numbers send through this carrier.</p>
          <ul v-else class="mt-1 space-y-0.5 text-sm">
            <li v-for="u in usersOf(c.name).slice(0, 5)" :key="u.c.id" class="flex justify-between gap-3">
              <RouterLink :to="{ name: 'client-detail', params: { id: u.c.id }, query: { tab: 'numbers' } }" class="truncate text-slate-200 hover:text-indigo-300 hover:underline">
                {{ u.c.name || u.c.username }}
              </RouterLink>
              <span class="shrink-0 tabular-nums text-xs text-slate-500">{{ u.n }}</span>
            </li>
            <li v-if="usersOf(c.name).length > 5" class="text-xs text-slate-500">and {{ usersOf(c.name).length - 5 }} more clients</li>
          </ul>
        </div>
      </div>
    </section>

    <!-- Add -->
    <AppModal v-if="showCreate" :title="created ? `${created.name} is ready` : 'Add carrier'" @close="showCreate = false">
      <div v-if="created" class="space-y-3">
        <p class="text-sm text-slate-300">One more step at {{ typeLabel(created.type) }}: point inbound messages at the gateway.</p>
        <div>
          <p class="text-xs font-medium text-slate-400">Inbound webhook URL</p>
          <div class="mt-1 flex items-center gap-2">
            <code class="min-w-0 flex-1 break-all rounded border border-slate-800 bg-slate-950 px-2 py-1.5 text-xs text-slate-200 select-all">{{ webhookUrl(created) }}</code>
            <button type="button" :class="small" @click="copy(created)">{{ copied === created.id ? 'Copied' : 'Copy' }}</button>
          </div>
          <p class="mt-1 text-xs text-slate-500">{{ types[created.type]?.webhookHelp }}</p>
        </div>
        <p class="text-xs text-slate-500">To send through it, pick {{ created.name }} as the carrier when adding or editing numbers.</p>
      </div>
      <form v-else id="add-carrier" class="space-y-4" @submit.prevent="submitCreate">
        <fieldset>
          <legend class="mb-1 text-xs font-medium text-slate-400">Provider</legend>
          <div class="grid grid-cols-3 gap-2">
            <label
              v-for="(t, key) in types"
              :key="key"
              class="cursor-pointer rounded-md border px-3 py-2 text-center text-sm"
              :class="form.type === key ? 'border-indigo-500 bg-indigo-950/40 text-slate-100' : 'border-slate-700 text-slate-300 hover:border-slate-600'"
            >
              <input v-model="form.type" type="radio" :value="key" class="sr-only" />
              {{ t.label }}
            </label>
          </div>
        </fieldset>
        <div>
          <label for="car-name" class="mb-1 block text-xs font-medium text-slate-400">Name</label>
          <input id="car-name" v-model="form.name" required :placeholder="`e.g. ${form.type}-main`" :class="input" autocomplete="off" />
          <p class="mt-1 text-xs" :class="nameTaken ? 'text-red-300' : 'text-slate-500'">
            {{ nameTaken ? 'A carrier already has this name.' : 'Numbers refer to the carrier by this name, so it can’t be changed later.' }}
          </p>
        </div>
        <div v-if="formType.username">
          <label for="car-user" class="mb-1 block text-xs font-medium text-slate-400">{{ formType.username.label }}</label>
          <input id="car-user" v-model="form.username" required :class="input" autocomplete="off" spellcheck="false" />
          <p class="mt-1 text-xs text-slate-500">{{ formType.username.help }}</p>
        </div>
        <div>
          <label for="car-pass" class="mb-1 block text-xs font-medium text-slate-400">{{ formType.password.label }}</label>
          <input id="car-pass" v-model="form.password" required type="password" :class="input" autocomplete="new-password" spellcheck="false" />
          <p class="mt-1 text-xs text-slate-500">{{ formType.password.help }} Stored encrypted and never shown again.</p>
        </div>
        <div v-if="formType.profile">
          <label for="car-profile" class="mb-1 block text-xs font-medium text-slate-400">{{ formType.profile.label }} <span class="text-slate-600">(optional)</span></label>
          <input id="car-profile" v-model="form.profile_id" :class="input" autocomplete="off" spellcheck="false" />
          <p class="mt-1 text-xs text-slate-500">{{ formType.profile.help }}</p>
        </div>
        <p v-if="createError" class="rounded-md border border-red-900/60 bg-red-950/30 px-3 py-2 text-sm text-red-200">{{ createError }}</p>
      </form>
      <template #footer>
        <template v-if="created">
          <button type="button" :class="primary" @click="showCreate = false">Done</button>
        </template>
        <template v-else>
          <button type="button" :class="secondary" @click="showCreate = false">Cancel</button>
          <button type="submit" form="add-carrier" :class="primary" :disabled="creating || nameTaken">
            {{ creating ? 'Adding…' : 'Add carrier' }}
          </button>
        </template>
      </template>
    </AppModal>

    <!-- Change credentials -->
    <AppModal v-if="editing && editType" :title="`Change ${editing.name}`" @close="editing = null">
      <form id="edit-carrier" class="space-y-4" @submit.prevent="submitEdit">
        <p class="text-xs text-slate-500">Leave a field blank to keep what’s stored. Saved values take effect for the next send; nothing restarts.</p>
        <div v-if="editType.username">
          <label for="ec-user" class="mb-1 block text-xs font-medium text-slate-400">New {{ editType.username.label }}</label>
          <input id="ec-user" v-model="editForm.username" :class="input" autocomplete="off" spellcheck="false" />
        </div>
        <div>
          <label for="ec-pass" class="mb-1 block text-xs font-medium text-slate-400">New {{ editType.password.label }}</label>
          <input id="ec-pass" v-model="editForm.password" type="password" :class="input" autocomplete="new-password" spellcheck="false" />
          <p class="mt-1 text-xs text-slate-500">To rotate: create the new {{ editType.password.label }} at {{ editType.label }}, save it here, then revoke the old one there.</p>
        </div>
        <div v-if="editType.profile">
          <label for="ec-profile" class="mb-1 block text-xs font-medium text-slate-400">{{ editType.profile.label }}</label>
          <input id="ec-profile" v-model="editForm.profile_id" :class="input" autocomplete="off" spellcheck="false" placeholder="None" />
        </div>
        <p v-if="editError" class="rounded-md border border-red-900/60 bg-red-950/30 px-3 py-2 text-sm text-red-200">{{ editError }}</p>
      </form>
      <template #footer>
        <button type="button" :class="secondary" @click="editing = null">Cancel</button>
        <button type="submit" form="edit-carrier" :class="primary" :disabled="saving || !editDirty">
          {{ saving ? 'Saving…' : 'Save' }}
        </button>
      </template>
    </AppModal>

    <!-- Move numbers -->
    <AppModal v-if="moving" :title="`Move numbers off ${moving.name}`" @close="moving = null">
      <div class="space-y-3">
        <p class="text-sm text-slate-300">
          All {{ moving.number_count }} number{{ moving.number_count === 1 ? '' : 's' }} on {{ moving.name }} will send through
          the carrier you pick, starting with the next message.
        </p>
        <div>
          <label for="mv-to" class="mb-1 block text-xs font-medium text-slate-400">Send through</label>
          <select id="mv-to" v-model="moveTo" :class="input">
            <option v-for="o in otherCarriers(moving)" :key="o.id" :value="o.name">{{ o.name }} ({{ typeLabel(o.type) }})</option>
          </select>
        </div>
        <p class="text-xs text-amber-200">
          The numbers must also be set up at the new provider, with its inbound webhook pointed here, or replies won’t
          arrive.
        </p>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="moving = null">Cancel</button>
        <button type="button" :class="primary" :disabled="movingBusy || !moveTo" @click="submitMove">
          {{ movingBusy ? 'Moving…' : `Move to ${moveTo}` }}
        </button>
      </template>
    </AppModal>

    <!-- Delete -->
    <AppModal v-if="deleting" :title="`Delete ${deleting.name}`" @close="deleting = null">
      <div class="space-y-3">
        <p class="text-sm text-slate-300">
          The gateway stops accepting webhooks at this carrier’s URL. Its credentials are deleted; message history is kept.
        </p>
        <div>
          <label for="del-name" class="mb-1 block text-xs font-medium text-slate-400">Type <span class="font-mono text-slate-200">{{ deleting.name }}</span> to confirm</label>
          <input id="del-name" v-model="deleteConfirm" :class="input" autocomplete="off" spellcheck="false" />
        </div>
      </div>
      <template #footer>
        <button type="button" :class="secondary" @click="deleting = null">Cancel</button>
        <button
          type="button"
          class="rounded-md bg-red-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-red-500 disabled:opacity-50"
          :disabled="deletingBusy || deleteConfirm !== deleting.name"
          @click="submitDelete"
        >
          {{ deletingBusy ? 'Deleting…' : 'Delete carrier' }}
        </button>
      </template>
    </AppModal>
  </div>
</template>
