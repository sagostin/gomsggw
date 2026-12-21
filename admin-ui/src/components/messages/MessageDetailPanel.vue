<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getMessageDetail } from '../../api'
import type { AdminMessage, Client, MessageDetail } from '../../api/types'
import StatusIcon, { type StatusLevel } from '../dashboard/StatusIcon.vue'
import { errorMessage } from '../../utils/format'
import { formatNumber } from '../../utils/numbers'
import { bytes, methodLabel, sourceText, statusHelp, statusLabel, statusLevel } from '../../utils/messages'

const props = defineProps<{ logId: string; clients: Map<number, Client> }>()
const emit = defineEmits<{ close: []; filter: [query: Record<string, string>] }>()

const detail = ref<MessageDetail | null>(null)
const loading = ref(true)
const error = ref('')
const copied = ref(false)
const panel = ref<HTMLElement | null>(null)

async function load() {
  loading.value = true
  error.value = ''
  detail.value = null
  try {
    detail.value = await getMessageDetail(props.logId)
  } catch (e) {
    const msg = errorMessage(e)
    error.value = /404|not found|no records/i.test(msg)
      ? 'Nothing is stored for this log ID, and the gateway has no recent events for it.'
      : msg
  } finally {
    loading.value = false
  }
}
watch(() => props.logId, load)

let lastFocus: Element | null = null
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') emit('close')
}
onMounted(async () => {
  lastFocus = document.activeElement
  document.addEventListener('keydown', onKey)
  load()
  await nextTick()
  panel.value?.focus()
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKey)
  if (lastFocus instanceof HTMLElement) lastFocus.focus()
})

const record = computed<AdminMessage | null>(() => detail.value?.records[0] ?? null)
const clientName = (id?: number | null) => {
  if (id == null) return ''
  const c = props.clients.get(id)
  return c ? c.name || c.username : `Client ${id}`
}

interface Step {
  key: string
  time: string
  level: StatusLevel
  title: string
  detail?: string
}
const timeline = computed<Step[]>(() => {
  const d = detail.value
  if (!d) return []
  const steps: Step[] = []
  const r = record.value
  if (r) {
    steps.push({
      key: 'received',
      time: r.received_timestamp,
      level: 'idle',
      title: `Received ${sourceText(r)}`.trim(),
      detail: `${formatNumber(r.from_number)} → ${formatNumber(r.to_number)}`,
    })
  }
  for (const e of d.events) {
    steps.push({
      key: `e${e.id}`,
      time: e.time,
      level: e.level === 'error' ? 'critical' : e.level === 'warn' ? 'warn' : 'idle',
      title: e.message,
    })
  }
  if (r) {
    const where =
      r.failover_client_id != null
        ? `to failover client ${clientName(r.failover_client_id)}`
        : r.delivery_method
          ? `by ${methodLabel(r.delivery_method)}`
          : ''
    steps.push({
      key: 'outcome',
      time: r.updated_at || r.received_timestamp,
      level: statusLevel[r.status],
      title: `${statusLabel[r.status]}${r.status === 'rejected' || !where ? '' : r.status === 'failed' ? ` while delivering ${where}` : ` ${where}`}`,
      detail:
        [r.status_reason, r.retry_count ? `after ${r.retry_count} ${r.retry_count === 1 ? 'retry' : 'retries'}` : '']
          .filter(Boolean)
          .join(' · ') || undefined,
    })
  }
  return steps.sort((a, b) => new Date(a.time).getTime() - new Date(b.time).getTime())
})

const t0 = computed(() => (timeline.value[0] ? new Date(timeline.value[0].time).getTime() : 0))
function offset(time: string) {
  const ms = new Date(time).getTime() - t0.value
  if (ms <= 0) return ''
  if (ms < 1000) return `+${ms} ms`
  if (ms < 60_000) return `+${(ms / 1000).toFixed(1)} s`
  return `+${Math.round(ms / 60_000)} min`
}
const clock = (t: string) =>
  new Date(t).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' })

const facts = computed(() => {
  const r = record.value
  if (!r) return []
  const f: [string, string][] = [
    ['Client', clientName(r.client_id)],
    ['Direction', r.direction === 'outbound' ? 'Outbound (client to carrier)' : 'Inbound (carrier to client)'],
    ['From', formatNumber(r.from_number)],
    ['To', formatNumber(r.to_number)],
    ['Type', r.type.toUpperCase() + (r.internal ? ' · between two clients' : '')],
    ['Carrier', r.carrier || '—'],
    ['Delivered by', methodLabel(r.delivery_method) || '—'],
  ]
  if (r.type === 'sms') {
    f.push(['Segments', `${r.total_segments || 1}${r.encoding ? ` · ${r.encoding.toUpperCase()}` : ''}`])
  } else if (r.media_count) {
    f.push([
      'Media',
      `${r.media_count} file${r.media_count === 1 ? '' : 's'} · ${bytes(r.original_size_bytes)}` +
        (r.transcoding_performed ? ` → ${bytes(r.transcoded_size_bytes)} after resizing` : ''),
    ])
  }
  if (r.retry_count) f.push(['Retries', String(r.retry_count)])
  if (r.failover_client_id != null) f.push(['Failover to', clientName(r.failover_client_id)])
  if (r.carrier_msg_id) f.push(['Carrier message ID', r.carrier_msg_id])
  if (r.source_ip) f.push(['Source IP', r.source_ip])
  if (r.server_id) f.push(['Gateway instance', r.server_id])
  return f
})

async function copyLogId() {
  try {
    await navigator.clipboard.writeText(props.logId)
    copied.value = true
    setTimeout(() => (copied.value = false), 1500)
  } catch {
    /* clipboard can be blocked; the ID is selectable text anyway */
  }
}
</script>

<template>
  <div class="fixed inset-0 z-40 flex justify-end">
    <div class="absolute inset-0 bg-slate-950/60" aria-hidden="true" @click="emit('close')" />
    <aside
      ref="panel"
      tabindex="-1"
      role="dialog"
      aria-modal="true"
      aria-labelledby="msg-detail-h"
      class="relative flex h-full w-full max-w-xl flex-col border-l border-slate-800 bg-slate-900 shadow-2xl focus:outline-none"
    >
      <header class="flex items-start justify-between gap-3 border-b border-slate-800 px-5 py-4">
        <div class="min-w-0">
          <h2 id="msg-detail-h" class="text-base font-semibold text-slate-100">
            <template v-if="record">
              {{ record.direction === 'outbound' ? 'Sent' : 'Received' }} {{ record.type.toUpperCase() }}
            </template>
            <template v-else>Message</template>
          </h2>
          <div class="mt-0.5 flex items-center gap-2 text-xs text-slate-500">
            <span class="truncate font-mono select-all">{{ logId }}</span>
            <button type="button" class="shrink-0 text-indigo-300 hover:underline" @click="copyLogId">
              {{ copied ? 'Copied' : 'Copy' }}
            </button>
          </div>
        </div>
        <button
          type="button"
          class="rounded-md p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100"
          aria-label="Close"
          @click="emit('close')"
        >
          <svg width="18" height="18" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" aria-hidden="true">
            <path d="M4 4l8 8M12 4l-8 8" />
          </svg>
        </button>
      </header>

      <div class="flex-1 space-y-5 overflow-y-auto px-5 py-4">
        <div v-if="loading" class="space-y-3">
          <div class="h-16 animate-pulse rounded bg-slate-800/50" />
          <div class="h-40 animate-pulse rounded bg-slate-800/50" />
        </div>
        <p v-else-if="error" class="rounded-md border border-slate-800 px-3 py-3 text-sm text-slate-400">{{ error }}</p>

        <template v-else-if="detail">
          <!-- Outcome -->
          <div
            v-if="record"
            class="rounded-md border px-3 py-3"
            :class="{
              'border-red-900/60 bg-red-950/30': record.status === 'failed',
              'border-amber-900/50 bg-amber-950/30': record.status === 'rejected',
              'border-slate-800': record.status === 'sent' || record.status === 'delivered',
            }"
          >
            <p class="flex items-center gap-2 text-sm font-medium text-slate-100">
              <StatusIcon :level="statusLevel[record.status]" />
              {{ statusLabel[record.status] }}
            </p>
            <p v-if="record.status_reason" class="mt-1 break-words font-mono text-xs text-slate-300">{{ record.status_reason }}</p>
            <p class="mt-1 text-xs text-slate-400">{{ statusHelp[record.status] }}</p>
          </div>
          <p v-else class="rounded-md border border-slate-800 px-3 py-2 text-xs text-slate-400">
            Nothing is stored for this message yet; only live events are shown. It may still be in progress.
          </p>
          <p v-if="detail.records.length > 1" class="text-xs text-amber-200">
            {{ detail.records.length }} records share this log ID; showing the first.
          </p>

          <!-- Timeline -->
          <section aria-labelledby="tl-h">
            <h3 id="tl-h" class="mb-2 text-xs font-medium uppercase tracking-wide text-slate-500">What happened</h3>
            <ol class="relative space-y-3 border-l border-slate-800 pl-4">
              <li v-for="s in timeline" :key="s.key" class="relative">
                <span class="absolute -left-[23px] top-0.5 rounded-full bg-slate-900 p-0.5">
                  <StatusIcon :level="s.level" :size="12" />
                </span>
                <p class="text-sm text-slate-200">{{ s.title }}</p>
                <p v-if="s.detail" class="break-words text-xs text-slate-400">{{ s.detail }}</p>
                <p class="text-[11px] tabular-nums text-slate-500" :title="new Date(s.time).toLocaleString()">
                  {{ clock(s.time) }}<span v-if="offset(s.time)" class="text-slate-600"> · {{ offset(s.time) }}</span>
                </p>
              </li>
            </ol>
            <p v-if="!detail.events.length" class="mt-3 text-xs text-slate-500">
              The gateway keeps its last 1,000 live events in memory, so older messages show only what was stored.
            </p>
          </section>

          <!-- Facts -->
          <section v-if="facts.length" aria-labelledby="facts-h">
            <h3 id="facts-h" class="mb-2 text-xs font-medium uppercase tracking-wide text-slate-500">Details</h3>
            <dl class="grid grid-cols-[minmax(0,9rem)_1fr] gap-x-4 gap-y-1.5 text-sm">
              <template v-for="[k, v] in facts" :key="k">
                <dt class="text-slate-500">{{ k }}</dt>
                <dd class="min-w-0 break-words text-slate-200">{{ v }}</dd>
              </template>
            </dl>
            <p class="mt-3 text-xs text-slate-500">Message text isn’t stored by the gateway.</p>
          </section>

          <!-- Next steps -->
          <section class="flex flex-wrap gap-2 border-t border-slate-800 pt-4">
            <a
              v-if="detail.log_link"
              :href="detail.log_link"
              target="_blank"
              rel="noopener noreferrer"
              class="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
            >
              Open in log search
            </a>
            <template v-if="record">
              <button
                type="button"
                class="rounded-md border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
                @click="emit('filter', { q: record.direction === 'outbound' ? record.from_number : record.to_number })"
              >
                Other messages on {{ formatNumber(record.direction === 'outbound' ? record.from_number : record.to_number) }}
              </button>
              <RouterLink
                :to="{ name: 'check', query: { number: record.direction === 'outbound' ? record.from_number : record.to_number } }"
                class="rounded-md border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
              >
                Check this number
              </RouterLink>
              <RouterLink
                :to="{ name: 'client-detail', params: { id: record.client_id } }"
                class="rounded-md border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
              >
                Open {{ clientName(record.client_id) }}
              </RouterLink>
            </template>
          </section>
          <p v-if="!detail.log_link" class="text-xs text-slate-500">
            Set <code class="text-slate-400">LOG_SEARCH_URL_TEMPLATE</code> on the gateway to link log IDs straight to your
            log search.
          </p>
        </template>
      </div>
    </aside>
  </div>
</template>
