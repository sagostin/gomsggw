<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { getClientSettings, updateClientSettings } from '../../api'
import type { Client, ClientSettings, ClientSettingsUpdate } from '../../api/types'
import { useToastStore } from '../../stores/toast'
import { errorMessage } from '../../utils/format'

const props = defineProps<{ client: Client }>()
const emit = defineEmits<{ changed: []; dirty: [dirty: boolean] }>()

const toasts = useToastStore()
const loading = ref(true)
const saving = ref(false)

const form = ref<ClientSettings>({
  auth_method: 'basic',
  api_format: 'generic',
  disable_message_splitting: false,
  webhook_retries: 3,
  webhook_timeout_secs: 10,
  include_raw_segments: false,
  default_webhook: '',
  sms_burst_limit: 0,
  sms_daily_limit: 0,
  sms_monthly_limit: 0,
  mms_burst_limit: 0,
  mms_daily_limit: 0,
  mms_monthly_limit: 0,
  limit_both: false,
})

// Unsaved-change tracking: compare against what was last loaded or saved.
const saved = ref('')
const snapshot = () => JSON.stringify(form.value)
const dirty = computed(() => !loading.value && snapshot() !== saved.value)
watch(dirty, (d) => emit('dirty', d))
function revert() {
  form.value = JSON.parse(saved.value)
}
onBeforeRouteLeave(() => !dirty.value || window.confirm('You have unsaved settings. Leave without saving?'))
const isLegacyClient = computed(() => !props.client.type || props.client.type === 'legacy')

onMounted(async () => {
  loading.value = true
  try {
    const s = await getClientSettings(props.client.id)
    if (s) form.value = { ...form.value, ...s }
  } catch (e) {
    // Settings may not exist yet — fall back to whatever came with the client object.
    if (props.client.settings) form.value = { ...form.value, ...props.client.settings }
    if (!(e instanceof Error && e.message.includes('404'))) {
      // non-fatal; defaults are shown
    }
  } finally {
    saved.value = snapshot()
    loading.value = false
  }
})

async function save() {
  saving.value = true
  try {
    const payload: ClientSettingsUpdate = { ...form.value }
    await updateClientSettings(props.client.id, payload)
    saved.value = snapshot()
    toasts.success('Settings saved.')
    emit('changed')
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div v-if="loading" class="text-sm text-slate-500">Loading…</div>
  <form v-else class="max-w-2xl space-y-6 pb-4" @submit.prevent="save">
    <p v-if="isLegacyClient" class="rounded-md border border-slate-800 bg-slate-900/60 px-4 py-2.5 text-xs text-slate-400">
      This is a PBX client: it sends over SMPP and MM4. The API and webhook settings only matter if it also uses the
      REST API. Usage limits always apply.
    </p>
    <section class="rounded-lg border border-slate-800 bg-slate-900 p-4">
      <h3 class="mb-3 text-sm font-semibold text-slate-100">API &amp; auth</h3>
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-api-format">API format</label>
          <select
            id="cs-api-format" v-model="form.api_format"
            class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none"
          >
            <option value="generic">generic</option>
            <option value="bicom">bicom (PBXware)</option>
            <option value="telnyx">telnyx</option>
          </select>
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-auth-method">Auth method</label>
          <select
            id="cs-auth-method" v-model="form.auth_method"
            class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none"
          >
            <option value="basic">basic</option>
            <option value="bearer">bearer</option>
          </select>
        </div>
      </div>
    </section>

    <section class="rounded-lg border border-slate-800 bg-slate-900 p-4">
      <h3 class="mb-3 text-sm font-semibold text-slate-100">Webhooks</h3>
      <div class="space-y-3">
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-default-webhook">Default webhook URL</label>
          <input
            id="cs-default-webhook" v-model="form.default_webhook"
            placeholder="https://…"
            class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none"
          />
        </div>
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-webhook-retries">Retries</label>
            <input
              id="cs-webhook-retries" v-model.number="form.webhook_retries"
              type="number"
              min="0"
              class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none"
            />
          </div>
          <div>
            <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-webhook-timeout-secs">Timeout (seconds)</label>
            <input
              id="cs-webhook-timeout-secs" v-model.number="form.webhook_timeout_secs"
              type="number"
              min="0"
              class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none"
            />
          </div>
        </div>
        <label class="flex items-center gap-2 text-sm text-slate-300">
          <input v-model="form.include_raw_segments" type="checkbox" class="accent-indigo-500" />
          Include raw segments in webhook payload
        </label>
        <label class="flex items-center gap-2 text-sm text-slate-300">
          <input v-model="form.disable_message_splitting" type="checkbox" class="accent-indigo-500" />
          Disable message splitting (web→web only)
        </label>
      </div>
    </section>

    <section class="rounded-lg border border-slate-800 bg-slate-900 p-4">
      <h3 class="mb-3 text-sm font-semibold text-slate-100">Usage limits <span class="font-normal text-slate-500">(0 = unlimited)</span></h3>
      <div class="grid grid-cols-3 gap-3">
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-sms-burst-limit">SMS burst</label>
          <input id="cs-sms-burst-limit" v-model.number="form.sms_burst_limit" type="number" min="0" class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-sms-daily-limit">SMS daily</label>
          <input id="cs-sms-daily-limit" v-model.number="form.sms_daily_limit" type="number" min="0" class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-sms-monthly-limit">SMS monthly</label>
          <input id="cs-sms-monthly-limit" v-model.number="form.sms_monthly_limit" type="number" min="0" class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-mms-burst-limit">MMS burst</label>
          <input id="cs-mms-burst-limit" v-model.number="form.mms_burst_limit" type="number" min="0" class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-mms-daily-limit">MMS daily</label>
          <input id="cs-mms-daily-limit" v-model.number="form.mms_daily_limit" type="number" min="0" class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-slate-400" for="cs-mms-monthly-limit">MMS monthly</label>
          <input id="cs-mms-monthly-limit" v-model.number="form.mms_monthly_limit" type="number" min="0" class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none" />
        </div>
      </div>
      <label class="mt-3 flex items-center gap-2 text-sm text-slate-300">
        <input v-model="form.limit_both" type="checkbox" class="accent-indigo-500" />
        Apply limits to inbound too
      </label>
    </section>

    <div
      class="sticky bottom-0 -mx-1 flex items-center gap-3 border-t border-slate-800 bg-slate-950/95 px-1 py-3 backdrop-blur"
    >
      <button
        type="submit"
        :disabled="saving || !dirty"
        class="rounded-md bg-indigo-600 px-4 py-2 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
      >
        {{ saving ? 'Saving…' : 'Save settings' }}
      </button>
      <template v-if="dirty">
        <button
          type="button"
          class="rounded-md border border-slate-700 px-3 py-2 text-sm text-slate-300 hover:bg-slate-800"
          @click="revert"
        >
          Discard changes
        </button>
        <span class="text-xs text-amber-200">Unsaved changes</span>
      </template>
      <span v-else class="text-xs text-slate-500">All changes saved</span>
    </div>
  </form>
</template>
