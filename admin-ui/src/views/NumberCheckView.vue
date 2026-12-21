<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { checkNumber, getMessageDetail, testSend, testWebhook, type WebhookPing } from '../api'
import type { AdminMessage, CheckLevel, MsgStatus, NumberCheck, NumberCheckItem } from '../api/types'
import StatusIcon, { type StatusLevel } from '../components/dashboard/StatusIcon.vue'
import { errorMessage, formatDate, relativeTime } from '../utils/format'
import { statusLabel, statusLevel } from '../utils/messages'
import { formatNumber, normalizeNumber } from '../utils/numbers'

const route = useRoute()
const router = useRouter()

const input = ref(typeof route.query.number === 'string' ? route.query.number : '')
const result = ref<NumberCheck | null>(null)
const loading = ref(false)
const error = ref('')
const now = ref(Date.now())

function fullNumber(q: string) {
  const d = normalizeNumber(q)
  return d.length === 10 ? '1' + d : d
}

async function run(number: string) {
  if (!number) {
    result.value = null
    return
  }
  loading.value = true
  error.value = ''
  try {
    result.value = await checkNumber(number)
    now.value = Date.now()
  } catch (e) {
    result.value = null
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

function submit() {
  const n = fullNumber(input.value)
  if (n.length < 7) {
    error.value = 'Enter a full phone number, like +1 604 555 0104.'
    return
  }
  if (route.query.number === n) run(n)
  else router.replace({ query: { number: n } })
}

watch(
  () => route.query.number,
  (n) => {
    if (typeof n === 'string') {
      input.value = formatNumber(n)
      run(n)
    } else {
      result.value = null
    }
  },
)
onMounted(() => {
  if (typeof route.query.number === 'string') {
    input.value = formatNumber(route.query.number)
    run(route.query.number)
  }
})

const iconFor = (l: CheckLevel): StatusLevel => (l === 'info' ? 'idle' : l)

const verdicts = {
  inbound: { ok: 'Should arrive', warn: 'Arrives, with a catch', critical: 'Won’t arrive', info: 'Should arrive' },
  outbound: { ok: 'Should send', warn: 'Sends, with a catch', critical: 'Won’t send', info: 'Should send' },
} as const

function topIssue(dir: 'inbound' | 'outbound'): NumberCheckItem | undefined {
  const r = result.value
  if (!r) return
  return r.checks.find((c) => (c.direction === dir || c.direction === 'both') && (c.level === 'critical' || c.level === 'warn'))
}

const dirLabel = { inbound: 'Incoming', outbound: 'Outgoing', both: 'Both' }

const clientLink = computed(() =>
  result.value?.client
    ? { name: 'client-detail', params: { id: result.value.client.id }, query: { tab: 'numbers', find: result.value.stored_number } }
    : null,
)
const clientName = computed(() => result.value?.client?.name || result.value?.client?.username || '')

function other(m: NumberCheck['messages'][number]) {
  const n = result.value?.number ?? ''
  const strip = (x: string) => x.replace(/^\+/, '')
  return strip(m.from_number) === n || n.endsWith(strip(m.from_number))
    ? { dir: 'To', party: m.to_number }
    : { dir: 'From', party: m.from_number }
}

const periodLabel: Record<string, string> = { burst: 'per minute', daily: 'today', monthly: 'this month' }

// ─── Test tools ──────────────────────────────────────────────────────────────
const ping = ref<WebhookPing | null>(null)
const pinging = ref(false)
const pingError = ref('')
async function runPing() {
  const r = result.value
  if (!r?.client) return
  pinging.value = true
  pingError.value = ''
  ping.value = null
  try {
    ping.value = await testWebhook(r.client.id, r.number)
  } catch (e) {
    pingError.value = errorMessage(e)
  } finally {
    pinging.value = false
  }
}
const pingLevel = computed<StatusLevel>(() => {
  const p = ping.value
  if (!p) return 'idle'
  if (!p.reachable) return 'critical'
  return p.status_code && p.status_code >= 500 ? 'warn' : 'ok'
})

const sendTo = ref('')
const sendText = ref('Test message from the SMS gateway.')
const sending = ref(false)
const sendError = ref('')
const sent = ref<{ logId: string; to: string; record?: AdminMessage; done: boolean } | null>(null)
let pollTimer: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => clearTimeout(pollTimer))

async function runSend() {
  const r = result.value
  if (!r) return
  sending.value = true
  sendError.value = ''
  clearTimeout(pollTimer)
  try {
    const res = await testSend(r.number, sendTo.value, sendText.value)
    sent.value = { logId: res.log_id, to: res.to, done: false }
    poll(res.log_id, Date.now())
  } catch (e) {
    sendError.value = errorMessage(e)
  } finally {
    sending.value = false
  }
}
// Follow the message until it reaches a final state, or for 30 seconds.
async function poll(logId: string, started: number) {
  if (sent.value?.logId !== logId) return
  try {
    const d = await getMessageDetail(logId)
    const rec = d.records[d.records.length - 1]
    if (rec) sent.value.record = rec
  } catch {
    /* not recorded yet */
  }
  const st = sent.value.record?.status
  if (st === 'delivered' || st === 'failed' || st === 'rejected' || Date.now() - started > 30_000) {
    sent.value.done = true
    return
  }
  pollTimer = setTimeout(() => poll(logId, started), 1500)
}
watch(
  () => result.value?.number,
  () => {
    ping.value = null
    pingError.value = ''
    sent.value = null
    sendError.value = ''
    clearTimeout(pollTimer)
  },
)

const btn = 'rounded-md border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800'
</script>

<template>
  <div class="space-y-4">
    <div>
      <h1 class="text-xl font-semibold text-slate-100">Check a number</h1>
      <p class="mt-0.5 text-sm text-slate-400">
        Walks through everything the gateway does with a message to or from a number, and shows what would stop it.
      </p>
    </div>

    <form class="flex max-w-xl gap-2" role="search" @submit.prevent="submit">
      <label for="check-number" class="sr-only">Phone number</label>
      <input
        id="check-number"
        v-model="input"
        inputmode="tel"
        autocomplete="off"
        placeholder="+1 604 555 0104"
        class="min-w-0 flex-1 rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-sm tabular-nums text-slate-100 placeholder-slate-600 focus:border-indigo-500 focus:outline-none"
      />
      <button type="submit" class="rounded-md bg-indigo-600 px-4 py-2 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50" :disabled="loading">
        {{ loading ? 'Checking…' : 'Check' }}
      </button>
    </form>

    <p v-if="error" class="rounded-md border border-red-900/60 bg-red-950/30 px-3 py-2 text-sm text-red-200">{{ error }}</p>

    <div v-if="loading && !result" class="space-y-3">
      <div class="h-24 animate-pulse rounded-lg bg-slate-900" />
      <div class="h-48 animate-pulse rounded-lg bg-slate-900" />
    </div>

    <template v-if="result">
      <!-- Identity -->
      <div class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-lg font-semibold tabular-nums text-slate-100">{{ formatNumber(result.number) }}</h2>
          <p v-if="result.assigned" class="text-sm text-slate-400">
            <RouterLink v-if="clientLink" :to="clientLink" class="text-slate-200 hover:text-indigo-300 hover:underline">{{ clientName }}</RouterLink>
            <template v-if="result.carrier"> · {{ result.carrier }}</template>
            <template v-if="result.tag"> · {{ result.tag }}</template>
            <template v-if="result.group"> · {{ result.group }}</template>
            <template v-if="result.failed_24h">
              · <RouterLink :to="{ name: 'messages', query: { q: result.number, status: 'problems' } }" class="text-red-300 hover:underline">
                {{ result.failed_24h }} failed in 24h
              </RouterLink>
            </template>
          </p>
        </div>
        <div class="flex gap-1.5">
          <RouterLink :to="{ name: 'live', query: { number: result.number } }" :class="btn">Watch live</RouterLink>
          <RouterLink :to="{ name: 'messages', query: { q: result.number, range: 'all' } }" :class="btn">All messages</RouterLink>
          <button type="button" :class="btn" :disabled="loading" @click="run(result.number)">{{ loading ? 'Checking…' : 'Check again' }}</button>
        </div>
      </div>

      <!-- Verdicts -->
      <div class="grid gap-3 sm:grid-cols-2">
        <div
          v-for="dir in (['inbound', 'outbound'] as const)"
          :key="dir"
          class="rounded-lg border bg-slate-900 px-4 py-3"
          :class="result.summary[dir] === 'critical' ? 'border-red-900/60' : result.summary[dir] === 'warn' ? 'border-amber-900/50' : 'border-slate-800'"
        >
          <p class="text-xs text-slate-500">{{ dir === 'inbound' ? 'Messages to this number' : 'Messages from this number' }}</p>
          <p class="mt-1 flex items-center gap-2 text-base font-semibold text-slate-100">
            <StatusIcon :level="iconFor(result.summary[dir])" :size="16" />
            {{ verdicts[dir][result.summary[dir]] }}
          </p>
          <p v-if="topIssue(dir)" class="mt-0.5 text-sm text-slate-400">{{ topIssue(dir)!.title }}</p>
        </div>
      </div>

      <!-- Checks -->
      <section aria-labelledby="checks-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <h3 id="checks-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-200">What the gateway checks</h3>
        <ul class="divide-y divide-slate-800">
          <li v-for="c in result.checks" :key="c.key" class="flex gap-3 px-4 py-2.5">
            <span class="mt-0.5"><StatusIcon :level="iconFor(c.level)" /></span>
            <div class="min-w-0 flex-1">
              <p class="text-sm text-slate-100">{{ c.title }}</p>
              <p v-if="c.detail" class="mt-0.5 break-words text-xs text-slate-400">{{ c.detail }}</p>
            </div>
            <span class="shrink-0 text-[11px] text-slate-500">{{ dirLabel[c.direction] }}</span>
          </li>
        </ul>
        <p v-if="!result.assigned" class="border-t border-slate-800 px-4 py-2.5 text-xs text-slate-500">
          To assign it, open a client’s Numbers tab and add it there.
          <RouterLink :to="{ name: 'clients' }" class="text-indigo-300 hover:underline">Go to clients</RouterLink>
        </p>
      </section>

      <!-- Try it -->
      <section v-if="result.assigned && result.client" aria-labelledby="try-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <h3 id="try-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-200">Try it</h3>
        <div class="grid divide-y divide-slate-800 lg:grid-cols-2 lg:divide-x lg:divide-y-0">
          <!-- Send -->
          <form class="space-y-2.5 px-4 py-3" @submit.prevent="runSend">
            <p class="text-sm text-slate-200">Send a test text from {{ formatNumber(result.number) }}</p>
            <div class="grid gap-2 sm:grid-cols-[minmax(0,12rem)_minmax(0,1fr)]">
              <div>
                <label for="ts-to" class="mb-1 block text-xs text-slate-400">To</label>
                <input id="ts-to" v-model="sendTo" required inputmode="tel" autocomplete="off" placeholder="Your mobile"
                  class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm tabular-nums text-slate-100 placeholder-slate-600 focus:border-indigo-500 focus:outline-none" />
              </div>
              <div>
                <label for="ts-text" class="mb-1 block text-xs text-slate-400">Message</label>
                <input id="ts-text" v-model="sendText" required maxlength="640"
                  class="w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-slate-100 focus:border-indigo-500 focus:outline-none" />
              </div>
            </div>
            <div class="flex flex-wrap items-center gap-3">
              <button type="submit" class="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50" :disabled="sending || !sendTo.trim()">
                {{ sending ? 'Sending…' : 'Send test' }}
              </button>
              <p class="text-xs text-slate-500">A real SMS through {{ result.carrier || 'its carrier' }}, sent as {{ clientName }}. It counts toward their limits and is logged as yours.</p>
            </div>
            <p v-if="sendError" class="rounded-md border border-red-900/60 bg-red-950/30 px-3 py-2 text-sm text-red-200">{{ sendError }}</p>
            <div v-if="sent" role="status" class="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-slate-800 bg-slate-950 px-3 py-2 text-sm">
              <template v-if="sent.record">
                <StatusIcon :level="statusLevel[sent.record.status as MsgStatus] ?? 'idle'" :size="14" />
                <span class="text-slate-100">{{ statusLabel[sent.record.status as MsgStatus] ?? sent.record.status }}</span>
                <span v-if="sent.record.status_reason" class="text-xs text-slate-400">{{ sent.record.status_reason }}</span>
                <span v-if="!sent.done" class="text-xs text-slate-500">· waiting for a delivery report…</span>
                <span v-else-if="sent.record.status === 'sent'" class="text-xs text-slate-500">· the carrier took it; no delivery report yet</span>
              </template>
              <span v-else-if="!sent.done" class="text-slate-400">Queued, waiting for the gateway…</span>
              <span v-else class="text-slate-400">Still in progress after 30 seconds; it may be retrying. Open the trace to follow it.</span>
              <RouterLink :to="{ name: 'messages', query: { q: sent.logId, log: sent.logId } }" class="ml-auto text-xs text-indigo-300 hover:underline">Open trace</RouterLink>
            </div>
          </form>

          <!-- Webhook -->
          <div v-if="result.client.type === 'web'" class="space-y-2.5 px-4 py-3">
            <p class="text-sm text-slate-200">Check the webhook is reachable</p>
            <p class="text-xs text-slate-500">
              Sends an empty GET, so nothing lands in {{ clientName }}’s system. Most webhooks answer a GET with 404 or 405; any
              answer shows the server is up.
            </p>
            <button type="button" :class="btn" :disabled="pinging" @click="runPing">{{ pinging ? 'Pinging…' : 'Ping webhook' }}</button>
            <p v-if="pingError" class="rounded-md border border-red-900/60 bg-red-950/30 px-3 py-2 text-sm text-red-200">{{ pingError }}</p>
            <div v-if="ping" role="status" class="space-y-1 rounded-md border border-slate-800 bg-slate-950 px-3 py-2 text-sm">
              <p class="flex flex-wrap items-center gap-2">
                <StatusIcon :level="pingLevel" :size="14" />
                <span class="text-slate-100">
                  <template v-if="!ping.reachable">Not reachable: {{ ping.error }}</template>
                  <template v-else>Answered HTTP {{ ping.status_code }}<template v-if="ping.status_code! >= 500">, a server error</template></template>
                </span>
                <span v-if="ping.latency_ms != null" class="text-xs tabular-nums text-slate-500">
                  {{ ping.latency_ms }} ms<template v-if="ping.timeout_secs"> of {{ ping.timeout_secs }} s allowed</template>
                </span>
              </p>
              <p class="break-all font-mono text-xs text-slate-400">{{ ping.url }} <span class="font-sans text-slate-500">({{ ping.source === 'number' ? 'this number’s' : 'client default' }})</span></p>
              <p v-if="ping.redirect" class="text-xs text-amber-200">Redirects to {{ ping.redirect }}. Messages are posted to the original URL and won’t follow it; use the final URL instead.</p>
              <p v-if="ping.body" class="truncate text-xs text-slate-500" :title="ping.body">Replied: {{ ping.body }}</p>
            </div>
          </div>
        </div>
      </section>

      <div v-if="result.failovers?.length || result.limits?.length || result.opted_out?.length" class="grid gap-3 lg:grid-cols-3">
        <!-- Failovers -->
        <section v-if="result.failovers?.length" aria-labelledby="fo-h" class="rounded-lg border border-slate-800 bg-slate-900">
          <h3 id="fo-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-200">Failover order</h3>
          <ol class="space-y-1 px-4 py-2.5 text-sm">
            <li v-for="f in result.failovers" :key="f.client_id" class="flex items-center justify-between gap-3">
              <RouterLink :to="{ name: 'client-detail', params: { id: f.client_id } }" class="truncate text-slate-200 hover:text-indigo-300 hover:underline">
                {{ f.name || `#${f.client_id}` }}
              </RouterLink>
              <span class="flex shrink-0 items-center gap-1.5 text-xs text-slate-400">
                <StatusIcon :level="f.online ? 'ok' : 'critical'" :size="12" />{{ f.online ? 'Online' : 'Offline' }}
              </span>
            </li>
          </ol>
        </section>

        <!-- Limits -->
        <section v-if="result.limits?.length" aria-labelledby="lim-h" class="rounded-lg border border-slate-800 bg-slate-900">
          <h3 id="lim-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-200">Limits</h3>
          <ul class="space-y-2.5 px-4 py-2.5">
            <li v-for="l in result.limits" :key="l.type + l.period">
              <div class="flex justify-between gap-3 text-xs">
                <span class="text-slate-300">{{ l.type.toUpperCase() }} {{ periodLabel[l.period] ?? l.period }}<span class="text-slate-500"> · {{ l.scope }}</span></span>
                <span class="tabular-nums" :class="l.used >= l.limit ? 'text-red-300' : 'text-slate-400'">{{ l.used }} / {{ l.limit }}</span>
              </div>
              <div class="mt-1 h-1.5 overflow-hidden rounded-full bg-slate-800" role="presentation">
                <div
                  class="h-full rounded-full"
                  :class="l.used >= l.limit ? 'bg-red-500' : l.used >= 0.8 * l.limit ? 'bg-amber-400' : 'bg-indigo-500'"
                  :style="{ width: `${Math.min(100, (l.used / l.limit) * 100)}%` }"
                />
              </div>
              <p v-if="l.resets && l.used >= l.limit" class="mt-0.5 text-[11px] text-slate-500">Resets {{ formatDate(l.resets) }}</p>
            </li>
          </ul>
        </section>

        <!-- Opted out -->
        <section v-if="result.opted_out?.length" aria-labelledby="stop-h" class="rounded-lg border border-slate-800 bg-slate-900">
          <h3 id="stop-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-200">Replied STOP</h3>
          <ul class="space-y-1 px-4 py-2.5 text-sm">
            <li v-for="o in result.opted_out" :key="o.number" class="flex justify-between gap-3">
              <span class="tabular-nums text-slate-200">{{ formatNumber(o.number) }}</span>
              <span class="shrink-0 text-xs text-slate-500">blocked {{ relativeTime(o.last_blocked_at, now) }}</span>
            </li>
          </ul>
          <p class="border-t border-slate-800 px-4 py-2 text-[11px] text-slate-500">From the last 90 days of blocked sends.</p>
        </section>
      </div>

      <!-- Recent messages -->
      <section v-if="result.assigned || result.messages.length" aria-labelledby="recent-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <h3 id="recent-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-200">Last 10 messages</h3>
        <p v-if="!result.messages.length" class="px-4 py-4 text-sm text-slate-500">No messages to or from this number yet.</p>
        <ul v-else class="divide-y divide-slate-800">
          <li v-for="m in result.messages" :key="m.id">
            <RouterLink
              :to="{ name: 'messages', query: { q: m.log_id, log: m.log_id } }"
              class="flex flex-wrap items-center gap-x-3 gap-y-0.5 px-4 py-2 text-sm hover:bg-slate-800/60"
            >
              <span class="w-16 shrink-0 text-xs text-slate-500" :title="formatDate(m.received_timestamp)">{{ relativeTime(m.received_timestamp, now) }}</span>
              <span class="w-44 shrink-0 tabular-nums text-slate-200">
                <span class="text-slate-500">{{ other(m).dir }}</span> {{ formatNumber(other(m).party) }}
              </span>
              <span class="w-10 shrink-0 text-xs uppercase text-slate-500">{{ m.type }}</span>
              <span class="flex shrink-0 items-center gap-1.5 text-xs text-slate-300">
                <StatusIcon :level="statusLevel[m.status as MsgStatus] ?? 'idle'" :size="12" />{{ statusLabel[m.status as MsgStatus] ?? m.status }}
              </span>
              <span v-if="m.status_reason" class="min-w-0 flex-1 truncate text-xs text-slate-500" :title="m.status_reason">{{ m.status_reason }}</span>
            </RouterLink>
          </li>
        </ul>
      </section>

      <!-- Events -->
      <section v-if="result.events.length" aria-labelledby="ev-h" class="rounded-lg border border-slate-800 bg-slate-900">
        <h3 id="ev-h" class="border-b border-slate-800 px-4 py-2.5 text-sm font-semibold text-slate-200">Gateway events</h3>
        <ul class="divide-y divide-slate-800">
          <li v-for="e in result.events" :key="e.id" class="flex gap-3 px-4 py-2 text-sm">
            <span class="w-16 shrink-0 text-xs text-slate-500" :title="formatDate(e.time)">{{ relativeTime(e.time, now) }}</span>
            <span class="min-w-0 flex-1 break-words text-slate-300">{{ e.message }}</span>
          </li>
        </ul>
        <p class="border-t border-slate-800 px-4 py-2 text-[11px] text-slate-500">Kept in memory since the gateway last started. Drops for unassigned numbers only show up here.</p>
      </section>
    </template>

    <p v-else-if="!loading && !error" class="max-w-xl text-sm text-slate-500">
      It checks who owns the number, whether the PBX or webhook can receive, auto-reply and email-only settings, the
      carrier, limits, and recipients who replied STOP.
    </p>
  </div>
</template>
