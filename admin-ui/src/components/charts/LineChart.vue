<script setup lang="ts">
// Multi-series line chart with a snapping crosshair and one tooltip that
// lists every series at the hovered X. Arrow keys move the crosshair.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { niceTicks, tickIndices, tickLabel } from './scale'

export interface LineSeries {
  key: string
  label: string
  color: string
}

const props = withDefaults(
  defineProps<{
    points: Record<string, number | string>[]
    series: LineSeries[]
    xKey?: string
    formatX: (v: string) => string
    formatTooltipX?: (v: string) => string
    height?: number
    label: string
    /** The last point is a period still in progress: draw its segment dashed. */
    partialLast?: boolean
  }>(),
  { xKey: 't', height: 220 },
)

const root = ref<HTMLElement | null>(null)
const width = ref(600)
let ro: ResizeObserver | null = null
onMounted(() => {
  ro = new ResizeObserver((entries) => {
    width.value = Math.max(240, Math.floor(entries[0].contentRect.width))
  })
  if (root.value) ro.observe(root.value)
})
onBeforeUnmount(() => ro?.disconnect())

const M = { top: 8, right: 12, bottom: 24, left: 44 }
const plotW = computed(() => width.value - M.left - M.right)
const plotH = computed(() => props.height - M.top - M.bottom)

const maxY = computed(() => {
  let m = 0
  for (const p of props.points) for (const s of props.series) m = Math.max(m, Number(p[s.key]) || 0)
  return m
})
const yTicks = computed(() => niceTicks(maxY.value))
const yTop = computed(() => yTicks.value[yTicks.value.length - 1] || 1)

const x = (i: number) => M.left + (props.points.length <= 1 ? plotW.value / 2 : (i / (props.points.length - 1)) * plotW.value)
const y = (v: number) => M.top + plotH.value - (v / yTop.value) * plotH.value

const pt = (i: number, key: string) => `${x(i).toFixed(1)},${y(Number(props.points[i][key]) || 0).toFixed(1)}`
const paths = computed(() => {
  const n = props.points.length
  const solidEnd = props.partialLast && n > 2 ? n - 1 : n
  return props.series.map((s) => ({
    ...s,
    d: props.points.slice(0, solidEnd).map((_, i) => `${i ? 'L' : 'M'}${pt(i, s.key)}`).join(''),
    partial: solidEnd < n ? `M${pt(n - 2, s.key)}L${pt(n - 1, s.key)}` : '',
  }))
})
const xTicks = computed(() => tickIndices(props.points.length, width.value < 480 ? 4 : 6))

// --- hover / keyboard ---
const active = ref<number | null>(null)
function onMove(e: PointerEvent) {
  const rect = (e.currentTarget as SVGElement).getBoundingClientRect()
  const px = e.clientX - rect.left - M.left
  const n = props.points.length
  if (!n) return
  active.value = Math.min(n - 1, Math.max(0, Math.round((px / plotW.value) * (n - 1))))
}
function onKey(e: KeyboardEvent) {
  const n = props.points.length
  if (!n) return
  if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
    e.preventDefault()
    const cur = active.value ?? n - 1
    active.value = Math.min(n - 1, Math.max(0, cur + (e.key === 'ArrowRight' ? 1 : -1)))
  } else if (e.key === 'Escape') {
    active.value = null
  }
}
const tooltip = computed(() => {
  if (active.value === null) return null
  const p = props.points[active.value]
  if (!p) return null
  const left = x(active.value)
  const flip = left > width.value - 180
  return {
    left,
    flip,
    title:
      (props.formatTooltipX ?? props.formatX)(String(p[props.xKey])) +
      (props.partialLast && active.value === props.points.length - 1 ? ' (in progress)' : ''),
    rows: props.series.map((s) => ({ ...s, value: Number(p[s.key]) || 0 })),
  }
})
</script>

<template>
  <div ref="root" class="relative">
    <svg
      :width="width"
      :height="height"
      class="block touch-none select-none rounded outline-none focus-visible:ring-2 focus-visible:ring-indigo-500/70"
      role="img"
      :aria-label="label"
      tabindex="0"
      @pointermove="onMove"
      @pointerleave="active = null"
      @keydown="onKey"
      @blur="active = null"
    >
      <!-- gridlines + y ticks -->
      <g>
        <template v-for="t in yTicks" :key="t">
          <line :x1="M.left" :x2="width - M.right" :y1="y(t)" :y2="y(t)" class="stroke-slate-800" stroke-width="1" />
          <text :x="M.left - 8" :y="y(t)" dy="0.32em" text-anchor="end" class="fill-slate-500 text-[11px] tabular-nums">
            {{ tickLabel(t, yTop) }}
          </text>
        </template>
      </g>
      <!-- x ticks -->
      <g>
        <text
          v-for="i in xTicks"
          :key="i"
          :x="x(i)"
          :y="height - 6"
          :text-anchor="i === 0 ? 'start' : 'middle'"
          class="fill-slate-500 text-[11px] tabular-nums"
        >
          {{ formatX(String(points[i]?.[xKey])) }}
        </text>
      </g>
      <!-- series -->
      <path
        v-for="p in paths"
        :key="p.key"
        :d="p.d"
        fill="none"
        :stroke="p.color"
        stroke-width="2"
        stroke-linejoin="round"
        stroke-linecap="round"
      />
      <path
        v-for="p in paths.filter((q) => q.partial)"
        :key="`${p.key}-partial`"
        :d="p.partial"
        fill="none"
        :stroke="p.color"
        stroke-width="2"
        stroke-dasharray="3 4"
        stroke-linecap="round"
        opacity="0.7"
      />
      <!-- crosshair -->
      <g v-if="tooltip">
        <line :x1="tooltip.left" :x2="tooltip.left" :y1="M.top" :y2="M.top + plotH" class="stroke-slate-600" stroke-width="1" />
        <circle
          v-for="r in tooltip.rows"
          :key="r.key"
          :cx="tooltip.left"
          :cy="y(r.value)"
          r="4"
          :fill="r.color"
          class="stroke-slate-900"
          stroke-width="2"
        />
      </g>
    </svg>

    <div
      v-if="tooltip"
      class="pointer-events-none absolute top-2 z-10 min-w-36 rounded-md border border-slate-700 bg-slate-950/95 px-3 py-2 text-xs shadow-lg shadow-black/40"
      :style="tooltip.flip ? { right: `${width - tooltip.left + 12}px` } : { left: `${tooltip.left + 12}px` }"
    >
      <div class="mb-1 text-slate-400">{{ tooltip.title }}</div>
      <div v-for="r in tooltip.rows" :key="r.key" class="flex items-center gap-2">
        <span class="h-0.5 w-3 rounded-full" :style="{ background: r.color }" />
        <span class="font-semibold tabular-nums text-slate-100">{{ r.value.toLocaleString() }}</span>
        <span class="text-slate-400">{{ r.label }}</span>
      </div>
    </div>
  </div>
</template>
