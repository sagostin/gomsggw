<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { changeClientPassword, deleteClient, getStats, listClients, updateClient } from '../api'
import type { Client, StatsResponse } from '../api/types'
import AppModal from '../components/AppModal.vue'
import ApiKeysTab from '../components/client/ApiKeysTab.vue'
import FailoversTab from '../components/client/FailoversTab.vue'
import NumbersTab from '../components/client/NumbersTab.vue'
import OverviewTab from '../components/client/OverviewTab.vue'
import SettingsTab from '../components/client/SettingsTab.vue'
import { useToastStore } from '../stores/toast'
import { connDetail, connLabel, connTone, connectionOf, isLegacy } from '../utils/clients'
import { errorMessage } from '../utils/format'
import { generatePassword } from '../utils/password'

const props = defineProps<{ id: string }>()
const clientId = computed(() => Number(props.id))

const route = useRoute()
const router = useRouter()
const toasts = useToastStore()

const client = ref<Client | null>(null)
const allClients = ref<Client[]>([])
const stats = ref<StatsResponse | null>(null)
const loading = ref(true)
const loadError = ref('')

const legacy = computed(() => !!client.value && isLegacy(client.value))
const conn = computed(() => (client.value ? connectionOf(client.value, stats.value) : null))

async function load(background = false) {
  if (!background) loading.value = true
  loadError.value = ''
  try {
    const [list, st] = await Promise.all([listClients(), getStats().catch(() => null)])
    allClients.value = list ?? []
    stats.value = st
    client.value = allClients.value.find((c) => c.id === clientId.value) ?? null
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)
watch(clientId, () => load())

// --- tabs, kept in the URL so a link opens the right one ---
type Tab = 'overview' | 'numbers' | 'settings' | 'apikeys' | 'failover'
const tabs = computed(() => [
  { key: 'overview' as Tab, label: 'Overview' },
  { key: 'numbers' as Tab, label: 'Numbers', count: client.value?.numbers?.length ?? 0 },
  { key: 'settings' as Tab, label: 'Settings' },
  { key: 'apikeys' as Tab, label: 'API keys' },
  // Failover moves traffic between PBXs; an API client has nothing to fail over.
  ...(legacy.value ? [{ key: 'failover' as Tab, label: 'Failover' }] : []),
])
const activeTab = computed<Tab>(() => {
  const t = String(route.query.tab ?? 'overview') as Tab
  return tabs.value.some((x) => x.key === t) ? t : 'overview'
})
const settingsDirty = ref(false)
function setTab(t: Tab) {
  if (t === activeTab.value) return
  if (settingsDirty.value && !window.confirm('You have unsaved settings. Leave without saving?')) return
  settingsDirty.value = false
  router.replace({ query: { ...route.query, tab: t === 'overview' ? undefined : t } })
}
function onTabKey(e: KeyboardEvent, i: number) {
  const n = tabs.value.length
  const next = e.key === 'ArrowRight' ? (i + 1) % n : e.key === 'ArrowLeft' ? (i - 1 + n) % n : -1
  if (next < 0) return
  e.preventDefault()
  setTab(tabs.value[next].key)
  ;(document.getElementById(`tab-${tabs.value[next].key}`) as HTMLElement | null)?.focus()
}

// --- edit details ---
const showEdit = ref(false)
const editForm = ref({ name: '', type: 'legacy', address: '' })
const savingEdit = ref(false)
const editError = ref('')
function openEdit() {
  if (!client.value) return
  editForm.value = { name: client.value.name || '', type: client.value.type || 'legacy', address: client.value.address || '' }
  editError.value = ''
  showEdit.value = true
}
const typeChanging = computed(() => !!client.value && editForm.value.type !== (client.value.type || 'legacy'))
async function submitEdit() {
  savingEdit.value = true
  editError.value = ''
  try {
    await updateClient(clientId.value, { ...editForm.value })
    toasts.success('Client details saved.')
    showEdit.value = false
    await load(true)
  } catch (e) {
    editError.value = errorMessage(e)
  } finally {
    savingEdit.value = false
  }
}

// --- reset password: always show the new one, once ---
const showPassword = ref(false)
const newPassword = ref('')
const passwordSet = ref(false)
const changingPassword = ref(false)
function openPassword() {
  newPassword.value = generatePassword()
  passwordSet.value = false
  showPassword.value = true
}
async function submitPassword() {
  changingPassword.value = true
  try {
    await changeClientPassword(clientId.value, newPassword.value)
    passwordSet.value = true
    toasts.success('Password changed.')
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    changingPassword.value = false
  }
}
async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    toasts.success('Copied.')
  } catch {
    toasts.error('Copy failed. Select the text and copy it by hand.')
  }
}

// --- delete: type the username to confirm ---
const showDelete = ref(false)
const deleteTyped = ref('')
const deleting = ref(false)
async function submitDelete() {
  if (!client.value || deleteTyped.value !== client.value.username) return
  deleting.value = true
  try {
    await deleteClient(client.value.id)
    toasts.success(`Deleted ${client.value.username}.`)
    showDelete.value = false
    router.push({ name: 'clients' })
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    deleting.value = false
  }
}
const failoverDependents = computed(() => {
  // Other clients can't be listed by who fails over to this one without extra calls, so just count numbers.
  return client.value?.numbers?.length ?? 0
})

const input =
  'w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 placeholder-slate-600 focus:border-indigo-500 focus:outline-none'
</script>

<template>
  <div>
    <RouterLink to="/clients" class="text-xs text-slate-400 hover:text-slate-200">← Clients</RouterLink>

    <div v-if="loading" class="mt-3 space-y-3">
      <div class="h-8 w-64 animate-pulse rounded bg-slate-900" />
      <div class="h-40 animate-pulse rounded-lg bg-slate-900" />
    </div>
    <div v-else-if="loadError" role="alert" class="mt-3 text-sm text-red-200">
      Couldn’t load this client: {{ loadError }}
      <button class="ml-2 text-indigo-300 underline" @click="load()">Try again</button>
    </div>
    <div v-else-if="!client" class="mt-3 text-sm text-slate-400">
      There’s no client with ID {{ id }}. It may have been deleted.
    </div>

    <template v-else>
      <!-- Header -->
      <div class="mt-2 mb-5 flex flex-wrap items-start justify-between gap-4">
        <div class="min-w-0">
          <h1 class="truncate text-xl font-bold text-slate-100">{{ client.name || client.username }}</h1>
          <p class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-slate-500">
            <span class="font-mono text-slate-400">{{ client.username }}</span>
            <span aria-hidden="true">·</span>
            <span>{{ legacy ? 'PBX (SMPP + MM4)' : 'App (REST API)' }}</span>
            <template v-if="conn && stats && legacy">
              <span aria-hidden="true">·</span>
              <span :class="connTone[conn.state]">{{ connLabel[conn.state] }}</span>
              <span v-if="connDetail(conn)" class="text-xs">({{ connDetail(conn) }})</span>
            </template>
            <template v-if="client.address">
              <span aria-hidden="true">·</span>
              <span>{{ client.address }}</span>
            </template>
            <span aria-hidden="true">·</span>
            <span>ID {{ client.id }}</span>
          </p>
        </div>
        <div class="flex gap-2">
          <button
            class="rounded-md border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
            @click="openEdit"
          >
            Edit details
          </button>
          <button
            class="rounded-md border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
            @click="openPassword"
          >
            Reset password
          </button>
        </div>
      </div>

      <!-- Tabs -->
      <div role="tablist" aria-label="Client sections" class="mb-4 flex gap-1 overflow-x-auto overflow-y-hidden border-b border-slate-800 [scrollbar-width:none]">
        <button
          v-for="(t, i) in tabs"
          :id="`tab-${t.key}`"
          :key="t.key"
          role="tab"
          :aria-selected="activeTab === t.key"
          :tabindex="activeTab === t.key ? 0 : -1"
          aria-controls="client-tabpanel"
          class="-mb-px whitespace-nowrap border-b-2 px-4 py-2 text-sm focus-visible:outline-2 focus-visible:outline-indigo-500"
          :class="activeTab === t.key ? 'border-indigo-500 text-slate-100' : 'border-transparent text-slate-500 hover:text-slate-300'"
          @click="setTab(t.key)"
          @keydown="onTabKey($event, i)"
        >
          {{ t.label }}
          <span v-if="'count' in t" class="ml-1 tabular-nums text-slate-500">{{ t.count }}</span>
        </button>
      </div>

      <div id="client-tabpanel" role="tabpanel" :aria-labelledby="`tab-${activeTab}`">
        <OverviewTab v-if="activeTab === 'overview'" :key="`o-${client.id}`" :client="client" @goto="setTab" />
        <NumbersTab v-else-if="activeTab === 'numbers'" :client="client" :all-clients="allClients" @changed="load(true)" />
        <template v-else-if="activeTab === 'settings'">
          <SettingsTab :client="client" @changed="load(true)" @dirty="settingsDirty = $event" />
          <section class="mt-8 max-w-2xl rounded-lg border border-red-900/50">
            <h2 class="border-b border-red-900/40 px-4 py-2.5 text-sm font-semibold text-red-200">Delete client</h2>
            <div class="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
              <p class="text-sm text-slate-400">
                Removes the client, its settings and its {{ failoverDependents }} number{{ failoverDependents === 1 ? '' : 's' }}.
                Message history stays. This can’t be undone.
              </p>
              <button
                class="rounded-md border border-red-800 px-3 py-1.5 text-sm text-red-300 hover:bg-red-950"
                @click="deleteTyped = ''; showDelete = true"
              >
                Delete client
              </button>
            </div>
          </section>
        </template>
        <ApiKeysTab v-else-if="activeTab === 'apikeys'" :client="client" />
        <FailoversTab v-else :client="client" :all-clients="allClients" @changed="load(true)" />
      </div>
    </template>

    <!-- Edit details -->
    <AppModal v-if="showEdit && client" :title="`Edit ${client.username}`" @close="showEdit = false">
      <form id="edit-client-form" class="space-y-4" @submit.prevent="submitEdit">
        <div>
          <label for="ec-name" class="mb-1 block text-xs font-medium text-slate-400">Name</label>
          <input id="ec-name" v-model="editForm.name" :class="input" placeholder="Company name" />
        </div>
        <div>
          <label for="ec-type" class="mb-1 block text-xs font-medium text-slate-400">Connects as</label>
          <select id="ec-type" v-model="editForm.type" :class="input">
            <option value="legacy">PBX (SMPP + MM4)</option>
            <option value="web">App (REST API)</option>
          </select>
          <p v-if="typeChanging" class="mt-1 text-xs text-amber-200">
            {{
              editForm.type === 'web'
                ? 'It will no longer be able to bind over SMPP or MM4, and failover rules stop applying.'
                : 'It will need a PBX address, and will connect over SMPP and MM4.'
            }}
          </p>
        </div>
        <div>
          <label for="ec-address" class="mb-1 block text-xs font-medium text-slate-400">
            PBX address <span v-if="editForm.type !== 'legacy'" class="text-slate-600">(optional)</span>
          </label>
          <input
            id="ec-address"
            v-model="editForm.address"
            :required="editForm.type === 'legacy'"
            :class="input"
            placeholder="203.0.113.10 or pbx.example.com"
          />
          <p class="mt-1 text-xs text-slate-500">SMPP binds are only accepted from here, and MMS is delivered here over MM4.</p>
        </div>
        <p v-if="editError" role="alert" class="rounded-md border border-red-900/60 bg-red-950/40 px-3 py-2 text-sm text-red-200">
          {{ editError }}
        </p>
      </form>
      <template #footer>
        <button class="rounded-md border border-slate-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800" @click="showEdit = false">
          Cancel
        </button>
        <button
          type="submit"
          form="edit-client-form"
          class="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          :disabled="savingEdit"
        >
          {{ savingEdit ? 'Saving…' : 'Save' }}
        </button>
      </template>
    </AppModal>

    <!-- Reset password -->
    <AppModal v-if="showPassword && client" title="Reset password" @close="showPassword = false">
      <div v-if="passwordSet" class="space-y-3">
        <p class="text-sm text-slate-300">
          The password is changed. Copy it now: it can’t be shown again.
          <template v-if="legacy"> The PBX must be updated, and it can’t bind again until it is.</template>
        </p>
        <div class="flex items-center gap-2 rounded-md border border-slate-800 bg-slate-950 px-3 py-2">
          <code class="min-w-0 flex-1 break-all font-mono text-sm text-slate-100">{{ newPassword }}</code>
          <button class="shrink-0 rounded border border-slate-700 px-2 py-0.5 text-xs text-slate-300 hover:bg-slate-800" @click="copy(newPassword)">
            Copy
          </button>
        </div>
      </div>
      <form v-else id="password-form" class="space-y-2" @submit.prevent="submitPassword">
        <label for="pw-new" class="block text-xs font-medium text-slate-400">New password for {{ client.username }}</label>
        <div class="flex gap-2">
          <input id="pw-new" v-model="newPassword" required :class="[input, 'font-mono']" autocomplete="new-password" spellcheck="false" />
          <button type="button" class="shrink-0 rounded-md border border-slate-700 px-3 text-xs text-slate-300 hover:bg-slate-800" @click="newPassword = generatePassword()">
            New
          </button>
        </div>
        <p class="text-xs text-slate-500">
          The old password stops working immediately.<template v-if="legacy"> An SMPP session that is already bound stays up until it reconnects.</template>
        </p>
      </form>
      <template #footer>
        <button class="rounded-md border border-slate-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800" @click="showPassword = false">
          {{ passwordSet ? 'Done' : 'Cancel' }}
        </button>
        <button
          v-if="!passwordSet"
          type="submit"
          form="password-form"
          class="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          :disabled="changingPassword || !newPassword"
        >
          {{ changingPassword ? 'Changing…' : 'Change password' }}
        </button>
      </template>
    </AppModal>

    <!-- Delete -->
    <AppModal v-if="showDelete && client" title="Delete client" @close="showDelete = false">
      <form id="delete-form" class="space-y-3" @submit.prevent="submitDelete">
        <p class="text-sm text-slate-300">
          This deletes <span class="font-medium text-slate-100">{{ client.name || client.username }}</span>, its settings and
          its {{ failoverDependents }} number{{ failoverDependents === 1 ? '' : 's' }}. Messages to those numbers will stop
          routing. Message history is kept.
        </p>
        <label for="del-confirm" class="block text-xs text-slate-400">
          Type <span class="font-mono text-slate-200">{{ client.username }}</span> to confirm
        </label>
        <input id="del-confirm" v-model="deleteTyped" :class="[input, 'font-mono']" autocomplete="off" spellcheck="false" />
      </form>
      <template #footer>
        <button class="rounded-md border border-slate-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800" @click="showDelete = false">
          Cancel
        </button>
        <button
          type="submit"
          form="delete-form"
          class="rounded-md bg-red-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-red-500 disabled:opacity-40"
          :disabled="deleting || deleteTyped !== client.username"
        >
          {{ deleting ? 'Deleting…' : 'Delete client' }}
        </button>
      </template>
    </AppModal>
  </div>
</template>
