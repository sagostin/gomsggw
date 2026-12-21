<script setup lang="ts">
// Single-series column chart. Each column is its own hover/focus target; a
// zero value draws nothing.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { niceTicks, tickIndices, tickLabel } from './scale'

const props = withDefaults(
  defineProps<{
    points: Record<string, number | string>[]
    valueKey: string
    valueLabel: string
    color: string
    xKey?: string
    formatX: (v: string) => string
    formatTooltipX?: (v: string) => string
    height?: number
    label: string
  }>(),
  { xKey: 't', height: 120 },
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
const values = computed(() => props.points.map((p) => Number(p[props.valueKey]) || 0))
const yTicks = computed(() => niceTicks(Math.max(0, ...values.value), 2))
const yTop = computed(() => yTicks.value[yTicks.value.length - 1] || 1)

const slot = computed(() => plotW.value / Math.max(1, props.points.length))
const barW = computed(() => Math.max(2, Math.min(24, slot.value - 2)))
const cx = (i: number) => M.left + slot.value * i + slot.value / 2
const y = (v: number) => M.top + plotH.value - (v / yTop.value) * plotH.value
const baseline = computed(() => M.top + plotH.value)

/** Column path: 4px rounded data end, square at the baseline. */
function barPath(i: number, v: number): string {
  const h = baseline.value - y(v)
  const w = barW.value
  const x0 = cx(i) - w / 2
  const r = Math.min(4, w / 2, h)
  const top = baseline.value - h
  return `M${x0},${baseline.value}V${top + r}Q${x0},${top} ${x0 + r},${top}H${x0 + w - r}Q${x0 + w},${top} ${x0 + w},${top + r}V${baseline.value}Z`
}

const xTicks = computed(() => tickIndices(props.points.length, width.value < 480 ? 4 : 6))
const active = ref<number | null>(null)
const tooltip = computed(() => {
  if (active.value === null) return null
  const p = props.points[active.value]
  if (!p) return null
  const left = cx(active.value)
  return {
    left,
    flip: left > width.value - 160,
    title: (props.formatTooltipX ?? props.formatX)(String(p[props.xKey])),
    value: values.value[active.value],
  }
})
</script>

<template>
  <div ref="root" class="relative">
    <svg :width="width" :height="height" class="block select-none" role="img" :aria-label="label">
      <template v-for="t in yTicks" :key="t">
        <line :x1="M.left" :x2="width - M.right" :y1="y(t)" :y2="y(t)" class="stroke-slate-800" stroke-width="1" />
        <text :x="M.left - 8" :y="y(t)" dy="0.32em" text-anchor="end" class="fill-slate-500 text-[11px] tabular-nums">
          {{ tickLabel(t, yTop) }}
        </text>
      </template>
      <text
        v-for="i in xTicks"
        :key="i"
        :x="cx(i)"
        :y="height - 6"
        :text-anchor="i === 0 ? 'start' : 'middle'"
        class="fill-slate-500 text-[11px] tabular-nums"
      >
        {{ formatX(String(points[i]?.[xKey])) }}
      </text>
      <g v-for="(v, i) in values" :key="i">
        <path
          v-if="v > 0"
          :d="barPath(i, v)"
          :fill="color"
          :opacity="active === null || active === i ? 1 : 0.55"
          class="transition-opacity duration-150"
        />
        <!-- hit target: the whole slot, taller than the mark -->
        <rect
          :x="cx(i) - slot / 2"
          :y="M.top"
          :width="slot"
          :height="plotH"
          fill="transparent"
          :tabindex="v > 0 ? 0 : -1"
          class="outline-none"
          :aria-label="`${formatX(String(points[i][xKey]))}: ${v} ${valueLabel}`"
          @pointerenter="active = i"
          @pointerleave="active = null"
          @focus="active = i"
          @blur="active = null"
        />
      </g>
    </svg>
    <div
      v-if="tooltip"
      class="pointer-events-none absolute top-1 z-10 rounded-md border border-slate-700 bg-slate-950/95 px-3 py-2 text-xs shadow-lg shadow-black/40"
      :style="tooltip.flip ? { right: `${width - tooltip.left + 12}px` } : { left: `${tooltip.left + 12}px` }"
    >
      <div class="mb-1 text-slate-400">{{ tooltip.title }}</div>
      <div class="flex items-center gap-2">
        <span class="font-semibold tabular-nums text-slate-100">{{ tooltip.value.toLocaleString() }}</span>
        <span class="text-slate-400">{{ valueLabel }}</span>
      </div>
    </div>
  </div>
</template>
