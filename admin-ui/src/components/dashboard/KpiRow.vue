<script setup lang="ts">
import { computed } from 'vue'
import type { OverviewResponse } from '../../api/types'
import { compactNumber, percent } from '../../utils/format'

const props = defineProps<{ overview: OverviewResponse; windowLabel: string }>()

// 'neutral': volume, where up or down isn't good or bad on its own.
type Direction = 'up-good' | 'up-bad' | 'neutral'

interface Kpi {
  key: string
  label: string
  value: string
  sub: string
  delta?: { text: string; tone: 'good' | 'bad' | 'neutral' }
}

function delta(cur: number, prev: number, dir: Direction): Kpi['delta'] {
  if (cur === prev) return { text: 'No change', tone: 'neutral' }
  const toneFor = (up: boolean) => (dir === 'neutral' ? 'neutral' : up === (dir === 'up-good') ? 'good' : 'bad')
  if (prev === 0) return { text: 'Up from 0', tone: toneFor(true) }
  const change = (cur - prev) / prev
  return { text: `${change > 0 ? '+' : '−'}${percent(Math.abs(change), 0)}`, tone: toneFor(change > 0) }
}

function pointDelta(cur: number, prev: number): Kpi['delta'] {
  const diff = (cur - prev) * 100
  if (Math.abs(diff) < 0.05) return { text: 'No change', tone: 'neutral' }
  return { text: `${diff > 0 ? '+' : '−'}${Math.abs(diff).toFixed(1)} pts`, tone: diff > 0 ? 'bad' : 'good' }
}

const kpis = computed<Kpi[]>(() => {
  const t = props.overview.totals
  const p = props.overview.previous
  const failed = t.failed + t.rejected
  return [
    {
      key: 'total',
      label: 'Messages',
      value: compactNumber(t.total),
      sub: `${compactNumber(t.outbound)} out · ${compactNumber(t.inbound)} in`,
      delta: delta(t.total, p.total, 'neutral'),
    },
    {
      key: 'failed',
      label: 'Failed',
      value: compactNumber(failed),
      sub: t.rejected ? `${compactNumber(t.rejected)} rejected by limits` : 'none rejected by limits',
      delta: delta(failed, p.failed + p.rejected, 'up-bad'),
    },
    {
      key: 'rate',
      label: 'Failure rate',
      value: t.total ? percent(t.failure_rate) : '—',
      sub: 'failed or rejected',
      delta: t.total || p.total ? pointDelta(t.failure_rate, p.failure_rate) : undefined,
    },
    {
      key: 'delivered',
      label: 'Delivered',
      value: compactNumber(t.delivered),
      sub: 'confirmed by carrier reports',
      delta: delta(t.delivered, p.delivered, 'neutral'),
    },
    {
      key: 'errors',
      label: 'Errors, last hour',
      value: compactNumber(props.overview.live.errors_last_hour),
      sub: props.overview.live.retrying
        ? `${props.overview.live.retrying} waiting to retry`
        : 'nothing waiting to retry',
    },
  ]
})

const toneClass = { good: 'text-emerald-400', bad: 'text-red-400', neutral: 'text-slate-400' }
</script>

<template>
  <section aria-label="Key figures" class="rounded-lg border border-slate-800 bg-slate-900">
    <dl class="grid grid-cols-2 divide-slate-800 md:grid-cols-5 md:divide-x">
      <div v-for="k in kpis" :key="k.key" class="min-w-0 px-4 py-3.5">
        <dt class="text-xs text-slate-400">{{ k.label }}</dt>
        <dd class="mt-1 flex items-baseline gap-2">
          <span class="text-2xl font-semibold text-slate-100">{{ k.value }}</span>
          <span v-if="k.delta" class="text-xs font-medium" :class="toneClass[k.delta.tone]">
            {{ k.delta.text }}
          </span>
        </dd>
        <dd class="mt-0.5 truncate text-xs text-slate-500" :title="k.sub">{{ k.sub }}</dd>
      </div>
    </dl>
    <p class="border-t border-slate-800 px-4 py-1.5 text-[11px] text-slate-500">
      Last {{ windowLabel }}, compared with the {{ windowLabel }} before. A message between two clients counts once for each
      side.
    </p>
  </section>
</template>
