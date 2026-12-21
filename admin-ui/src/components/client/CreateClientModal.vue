<script setup lang="ts">
// Two stages: the form, then a hand-off screen with the credentials and the
// obvious next step (adding numbers), so a new client never lands half set up.
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { createClient } from '../../api'
import type { Client } from '../../api/types'
import AppModal from '../AppModal.vue'
import { useToastStore } from '../../stores/toast'
import { errorMessage } from '../../utils/format'
import { generatePassword } from '../../utils/password'
import { suggestUsername } from '../../utils/clients'

const emit = defineEmits<{ close: []; created: [client: Client] }>()
const router = useRouter()
const toasts = useToastStore()

const SMPP_MAX = 15 // SMPP system_id is at most 15 characters

const form = ref({ type: 'legacy' as 'legacy' | 'web', name: '', username: '', password: generatePassword(), address: '' })
const usernameTouched = ref(false)
const saving = ref(false)
const error = ref('')
const created = ref<{ client: Client; password: string } | null>(null)

watch(
  () => [form.value.name, form.value.type] as const,
  ([name, type]) => {
    if (!usernameTouched.value) {
      form.value.username = suggestUsername(name, type === 'legacy' ? SMPP_MAX : 32)
    }
  },
)

const usernameWarning = computed(() =>
  form.value.type === 'legacy' && form.value.username.length > SMPP_MAX
    ? `SMPP usernames can be at most ${SMPP_MAX} characters; most PBXs will fail to bind with a longer one.`
    : '',
)

const canSubmit = computed(
  () =>
    !!form.value.username.trim() &&
    !!form.value.password &&
    (form.value.type === 'web' || !!form.value.address.trim()),
)

async function submit() {
  if (!canSubmit.value || saving.value) return
  saving.value = true
  error.value = ''
  try {
    const client = await createClient({
      type: form.value.type,
      name: form.value.name.trim(),
      username: form.value.username.trim(),
      password: form.value.password,
      ...(form.value.address.trim() ? { address: form.value.address.trim() } : {}),
    })
    created.value = { client, password: form.value.password }
    emit('created', client)
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}

async function copy(text: string, what: string) {
  try {
    await navigator.clipboard.writeText(text)
    toasts.success(`${what} copied.`)
  } catch {
    toasts.error('Copy failed. Select the text and copy it by hand.')
  }
}

function go(tab: 'numbers' | 'overview') {
  if (!created.value) return
  router.push({ name: 'client-detail', params: { id: created.value.client.id }, query: { tab } })
  emit('close')
}

const input =
  'w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100 placeholder-slate-600 focus:border-indigo-500 focus:outline-none'
</script>

<template>
  <AppModal :title="created ? 'Client created' : 'New client'" @close="emit('close')">
    <!-- Stage 2: hand-off -->
    <div v-if="created" class="space-y-4">
      <p class="text-sm text-slate-300">
        <span class="font-medium text-slate-100">{{ created.client.name || created.client.username }}</span> is ready.
        Send these credentials to whoever configures their
        {{ created.client.type === 'web' ? 'application' : 'PBX' }}. The password can't be shown again, only reset.
      </p>
      <dl class="divide-y divide-slate-800 rounded-md border border-slate-800 bg-slate-950 text-sm">
        <div v-for="row in [
          { k: 'Username', v: created.client.username },
          { k: 'Password', v: created.password },
        ]" :key="row.k" class="flex items-center gap-3 px-3 py-2">
          <dt class="w-20 shrink-0 text-xs text-slate-500">{{ row.k }}</dt>
          <dd class="min-w-0 flex-1 break-all font-mono text-slate-100">{{ row.v }}</dd>
          <button
            type="button"
            class="shrink-0 rounded border border-slate-700 px-2 py-0.5 text-xs text-slate-300 hover:bg-slate-800"
            @click="copy(row.v, row.k)"
          >
            Copy
          </button>
        </div>
      </dl>
      <p class="text-xs text-slate-500">
        Next: assign the phone numbers this client sends from.
        <template v-if="created.client.type === 'web'"> Then create an API key and set a webhook URL.</template>
      </p>
    </div>

    <!-- Stage 1: form -->
    <form v-else id="create-client-form" class="space-y-5" @submit.prevent="submit">
      <fieldset>
        <legend class="mb-2 text-xs font-medium text-slate-400">How does this client connect?</legend>
        <div class="grid gap-2 sm:grid-cols-2">
          <label
            v-for="opt in [
              { v: 'legacy', t: 'PBX (SMPP + MM4)', d: 'A phone system binds over SMPP for SMS and MM4 for MMS.' },
              { v: 'web', t: 'App (REST API)', d: 'Software sends through the API and receives webhooks.' },
            ]"
            :key="opt.v"
            class="cursor-pointer rounded-md border px-3 py-2.5 has-focus-visible:ring-2 has-focus-visible:ring-indigo-500"
            :class="form.type === opt.v ? 'border-indigo-500 bg-indigo-950/30' : 'border-slate-700 hover:border-slate-600'"
          >
            <input v-model="form.type" type="radio" name="type" :value="opt.v" class="sr-only" />
            <span class="block text-sm font-medium text-slate-100">{{ opt.t }}</span>
            <span class="mt-0.5 block text-xs text-slate-400">{{ opt.d }}</span>
          </label>
        </div>
      </fieldset>

      <div>
        <label for="cc-name" class="mb-1 block text-xs font-medium text-slate-400">Name</label>
        <input id="cc-name" v-model="form.name" :class="input" placeholder="Northside Dental" autocomplete="off" />
      </div>

      <div>
        <label for="cc-username" class="mb-1 block text-xs font-medium text-slate-400">Username</label>
        <input
          id="cc-username"
          v-model="form.username"
          required
          :class="[input, 'font-mono']"
          autocomplete="off"
          spellcheck="false"
          aria-describedby="cc-username-help"
          @input="usernameTouched = true"
        />
        <p id="cc-username-help" class="mt-1 text-xs" :class="usernameWarning ? 'text-amber-300' : 'text-slate-500'">
          {{
            usernameWarning ||
            (form.type === 'legacy' ? 'The SMPP system ID and MM4 login. Can’t be changed later.' : 'Used for API sign-in. Can’t be changed later.')
          }}
        </p>
      </div>

      <div>
        <label for="cc-password" class="mb-1 block text-xs font-medium text-slate-400">Password</label>
        <div class="flex gap-2">
          <input
            id="cc-password"
            v-model="form.password"
            required
            :class="[input, 'font-mono']"
            autocomplete="new-password"
            spellcheck="false"
          />
          <button
            type="button"
            class="shrink-0 rounded-md border border-slate-700 px-3 text-xs text-slate-300 hover:bg-slate-800"
            @click="form.password = generatePassword()"
          >
            New
          </button>
        </div>
        <p class="mt-1 text-xs text-slate-500">You’ll see it once more after creating, to copy.</p>
      </div>

      <div v-if="form.type === 'legacy'">
        <label for="cc-address" class="mb-1 block text-xs font-medium text-slate-400">PBX address</label>
        <input
          id="cc-address"
          v-model="form.address"
          required
          :class="input"
          placeholder="203.0.113.10 or pbx.example.com"
          autocomplete="off"
          spellcheck="false"
        />
        <p class="mt-1 text-xs text-slate-500">
          SMPP binds are only accepted from here, and MMS is delivered here over MM4.
        </p>
      </div>

      <p v-if="error" role="alert" class="rounded-md border border-red-900/60 bg-red-950/40 px-3 py-2 text-sm text-red-200">
        {{ error }}
      </p>
    </form>

    <template #footer>
      <template v-if="created">
        <button
          class="rounded-md border border-slate-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
          @click="go('overview')"
        >
          Open client
        </button>
        <button
          class="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
          @click="go('numbers')"
        >
          Add numbers
        </button>
      </template>
      <template v-else>
        <button
          class="rounded-md border border-slate-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
          @click="emit('close')"
        >
          Cancel
        </button>
        <button
          type="submit"
          form="create-client-form"
          class="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          :disabled="!canSubmit || saving"
        >
          {{ saving ? 'Creating…' : 'Create client' }}
        </button>
      </template>
    </template>
  </AppModal>
</template>
