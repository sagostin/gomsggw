<script setup lang="ts">
// Status glyphs. Always paired with a text label by the caller: the color
// and shape support the label, they never carry state alone.
export type StatusLevel = 'ok' | 'warn' | 'critical' | 'idle'

defineProps<{ level: StatusLevel; size?: number }>()

// Reserved status colors (never reused for chart series).
const color: Record<StatusLevel, string> = {
  ok: '#0aac23',
  warn: '#fbb315',
  critical: '#dc3c3d',
  idle: '#64748b',
}
</script>

<template>
  <svg
    :width="size ?? 14"
    :height="size ?? 14"
    viewBox="0 0 16 16"
    fill="none"
    :stroke="color[level]"
    stroke-width="1.75"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    class="shrink-0"
  >
    <template v-if="level === 'ok'">
      <circle cx="8" cy="8" r="6.25" />
      <path d="M5.25 8.25l1.9 1.9 3.6-3.9" />
    </template>
    <template v-else-if="level === 'warn'">
      <path d="M8 2.25L14.25 13.25H1.75Z" />
      <path d="M8 6.5v3" />
      <path d="M8 11.4v.1" />
    </template>
    <template v-else-if="level === 'critical'">
      <circle cx="8" cy="8" r="6.25" />
      <path d="M5.9 5.9l4.2 4.2M10.1 5.9l-4.2 4.2" />
    </template>
    <template v-else>
      <circle cx="8" cy="8" r="6.25" stroke-dasharray="2 2.2" />
    </template>
  </svg>
</template>
