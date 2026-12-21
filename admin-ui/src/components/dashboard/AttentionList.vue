<script setup lang="ts">
import type { RouteLocationRaw } from 'vue-router'
import StatusIcon, { type StatusLevel } from './StatusIcon.vue'

export interface AttentionItem {
  key: string
  level: Exclude<StatusLevel, 'ok' | 'idle'>
  title: string
  detail?: string
  to?: RouteLocationRaw
}

defineProps<{ items: AttentionItem[] }>()
</script>

<template>
  <section aria-labelledby="attention-heading" class="flex flex-col rounded-lg border border-slate-800 bg-slate-900">
    <h2 id="attention-heading" class="border-b border-slate-800 px-4 py-3 text-sm font-semibold text-slate-100">
      Needs attention
      <span v-if="items.length" class="ml-1 font-normal text-slate-500">({{ items.length }})</span>
    </h2>
    <div v-if="!items.length" class="flex flex-1 items-center gap-2 px-4 py-6 text-sm text-slate-400">
      <StatusIcon level="ok" />
      Nothing needs attention right now.
    </div>
    <ul v-else class="divide-y divide-slate-800/60 overflow-y-auto">
      <li v-for="it in items" :key="it.key">
        <component
          :is="it.to ? 'RouterLink' : 'div'"
          :to="it.to"
          class="flex gap-2.5 px-4 py-2.5"
          :class="it.to ? 'hover:bg-slate-800/60 focus-visible:bg-slate-800/60 focus-visible:outline-none' : ''"
        >
          <StatusIcon :level="it.level" class="mt-0.5" />
          <span class="min-w-0">
            <span class="block text-sm text-slate-200">{{ it.title }}</span>
            <span v-if="it.detail" class="block truncate text-xs text-slate-500" :title="it.detail">{{ it.detail }}</span>
          </span>
        </component>
      </li>
    </ul>
  </section>
</template>
