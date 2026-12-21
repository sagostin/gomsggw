<script setup lang="ts">
import { computed } from 'vue'
import type { CarrierStatus, HealthResponse } from '../../api/types'
import { duration, relativeTime } from '../../utils/format'
import StatusIcon, { type StatusLevel } from './StatusIcon.vue'

const props = defineProps<{ health: HealthResponse; now: number }>()

const carrierLevel: Record<CarrierStatus, StatusLevel> = { ok: 'ok', degraded: 'warn', idle: 'idle', down: 'critical' }
const carrierWord: Record<CarrierStatus, string> = { ok: 'OK', degraded: 'Failing', idle: 'No sends yet', down: 'Not loaded' }

interface Item {
  key: string
  label: string
  level: StatusLevel
  state: string
  detail?: string
  title?: string
}

const items = computed<Item[]>(() => {
  const h = props.health
  const out: Item[] = []
  const gwLevel: StatusLevel = h.status === 'ok' ? 'ok' : h.status === 'degraded' ? 'warn' : 'critical'
  out.push({
    key: 'gateway',
    label: 'Gateway',
    level: gwLevel,
    state: h.status === 'ok' ? 'Healthy' : h.status === 'degraded' ? 'Degraded' : 'Down',
    detail: `up ${duration(h.uptime_seconds)}`,
    title: h.server_id ? `Server ${h.server_id}` : undefined,
  })
  out.push({
    key: 'db',
    label: 'Database',
    level: h.database.status === 'ok' ? 'ok' : 'critical',
    state: h.database.status === 'ok' ? 'OK' : 'Unreachable',
    detail: h.database.status === 'ok' ? `${h.database.latency_ms ?? 0} ms` : undefined,
    title: h.database.error,
  })
  for (const c of h.carriers) {
    const last = c.health.last_success_at ?? c.health.last_failure_at
    out.push({
      key: `carrier-${c.name}`,
      label: c.name,
      level: carrierLevel[c.status],
      state: carrierWord[c.status],
      detail: last ? `last send ${relativeTime(last, props.now)}` : undefined,
      title: c.health.last_error ? `Last error: ${c.health.last_error}` : undefined,
    })
  }
  out.push({
    key: 'smtp',
    label: 'Email',
    level: h.smtp.status === 'misconfigured' ? 'warn' : h.smtp.enabled ? 'ok' : 'idle',
    state: h.smtp.status === 'misconfigured' ? 'Missing SMTP settings' : h.smtp.enabled ? 'OK' : 'Off',
  })
  out.push({ key: 'smpp', label: 'SMPP', level: h.smpp.sessions ? 'ok' : 'idle', state: `${h.smpp.sessions} bound` })
  out.push({ key: 'mm4', label: 'MM4', level: h.mm4.clients ? 'ok' : 'idle', state: `${h.mm4.clients} active` })
  return out
})
</script>

<template>
  <section aria-label="System health" class="rounded-lg border border-slate-800 bg-slate-900">
    <ul class="flex flex-wrap divide-slate-800 sm:divide-x">
      <li
        v-for="it in items"
        :key="it.key"
        class="flex min-w-0 items-center gap-2 px-4 py-2.5"
        :title="it.title"
      >
        <StatusIcon :level="it.level" />
        <span class="text-sm font-medium text-slate-200">{{ it.label }}</span>
        <span class="text-sm" :class="it.level === 'ok' || it.level === 'idle' ? 'text-slate-400' : 'text-slate-100'">
          {{ it.state }}
        </span>
        <span v-if="it.detail" class="text-xs text-slate-500">· {{ it.detail }}</span>
      </li>
    </ul>
  </section>
</template>
