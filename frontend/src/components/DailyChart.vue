<template>
  <div role="group" :aria-label="label">
    <div class="readout" aria-live="polite">
      <p class="amount"><CountUp :value="current.value" :format="moneyFine" :duration="350" /></p>
      <p class="muted text-sm">{{ dateText(current.day) }}<template v-if="active === items.length - 1"> · 今天</template></p>
    </div>

    <div class="plot" @mouseleave="hover = null">
      <div class="grid" aria-hidden="true">
        <div v-for="g in gridLines" :key="g.top" class="line" :style="{ top: g.top }"><span>{{ g.text }}</span></div>
      </div>
      <div class="bars" :style="{ gridTemplateColumns: `repeat(${items.length}, minmax(0, 1fr))` }">
        <button
          v-for="(d, i) in items" :key="d.day" type="button" class="col" :class="{ on: i === active }" :style="{ '--i': i }"
          :aria-label="`${dateText(d.day)},${moneyFine(d.value)}`" :aria-pressed="i === active"
          @mouseenter="hover = i" @focus="hover = i" @blur="hover = null" @click="hover = i"
        >
          <span class="track"><span class="bar" :class="{ zero: d.value <= 0 }" :style="{ height: height(d.value) }" /></span>
          <span class="day">{{ dayText(d.day) }}</span>
        </button>
      </div>
    </div>

    <p class="muted mt-3 text-sm">
      日均 <span class="num">{{ moneyFine(average) }}</span>
      <template v-if="peak.value > 0"> · 最高 <span class="num">{{ moneyFine(peak.value) }}</span>({{ dayText(peak.day) }})</template>
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { moneyFine } from '../api/client'
import CountUp from './CountUp.vue'

const props = defineProps<{ items: { day: string; value: number }[]; label: string }>()

// 悬停或聚焦的那一天;没有时显示最后一天(今天)
const hover = ref<number | null>(null)
const active = computed(() => hover.value ?? props.items.length - 1)
const current = computed(() => props.items[active.value] ?? { day: '', value: 0 })

const max = computed(() => Math.max(0.0001, ...props.items.map((d) => d.value)))
const average = computed(() => (props.items.length ? props.items.reduce((n, d) => n + d.value, 0) / props.items.length : 0))
const peak = computed(() => props.items.reduce((best, d) => (d.value > best.value ? d : best), { day: '', value: 0 }))

const height = (v: number) => (v <= 0 ? '2px' : Math.max(3, (v / max.value) * 100) + '%')

// 纵轴只标顶部和中间两条线,0 线不标
const gridLines = computed(() => [
  { top: '0%', text: moneyFine(max.value) },
  { top: '50%', text: moneyFine(max.value / 2) },
  { top: '100%', text: '' },
])

// 后端给的是 2026-12-07T00:00:00Z,只取日期部分,避免时区把它挪到前一天
const parts = (iso: string) => iso.slice(0, 10).split('-').map(Number)
const dayText = (iso: string) => {
  const [, m, d] = parts(iso)
  return `${m}/${d}`
}
const dateText = (iso: string) => {
  const [y, m, d] = parts(iso)
  return iso ? `${y} 年 ${m} 月 ${d} 日` : ''
}
</script>

<style scoped>
.readout { min-height: 62px; }
.amount { font-size: 34px; line-height: 1.15; font-weight: 650; letter-spacing: -0.03em; font-variant-numeric: tabular-nums; white-space: nowrap; }
.num { color: var(--text); font-weight: 500; font-variant-numeric: tabular-nums; }

.plot { position: relative; margin-top: 18px; --h: 128px; }
.grid { position: absolute; left: 0; right: 0; top: 0; height: var(--h); pointer-events: none; }
.line { position: absolute; left: 0; right: 0; border-top: 1px dashed var(--line); }
.line span { position: absolute; right: 0; top: -8px; padding-left: 6px; font-size: 10px; line-height: 1; color: var(--muted); background: var(--surface); font-variant-numeric: tabular-nums; }
.line:last-child { border-top-style: solid; }

.bars { position: relative; display: grid; margin-right: 48px; }
.col {
  display: flex; flex-direction: column; align-items: center; gap: 10px; min-width: 0; padding: 0 0 8px; border: 0; border-radius: 10px;
  background: transparent; font: inherit; color: inherit; cursor: pointer; transition: background .2s ease;
}
.col:focus-visible { outline-offset: -2px; }
.col.on { background: color-mix(in srgb, var(--accent) 8%, transparent); }
.track { width: 100%; height: var(--h); display: flex; align-items: flex-end; justify-content: center; }
.bar {
  width: min(70%, 18px); border-radius: 6px 6px 3px 3px; transform-origin: bottom;
  background: color-mix(in srgb, var(--accent) 38%, transparent);
  animation: grow .7s cubic-bezier(.2, .8, .2, 1) both; animation-delay: calc(var(--i) * 35ms);
  transition: background .2s ease;
}
.bar.zero { background: var(--line); border-radius: 1px; }
.col.on .bar:not(.zero) { background: var(--accent); }
.day { font-size: 11px; line-height: 1; color: var(--muted); font-variant-numeric: tabular-nums; transition: color .2s ease; }
.col.on .day { color: var(--text); font-weight: 600; }
@keyframes grow { from { transform: scaleY(0); opacity: 0; } to { transform: scaleY(1); opacity: 1; } }

@media (max-width: 640px) {
  .bars { margin-right: 36px; }
  .col:not(.on):nth-child(even) .day { visibility: hidden; }
  .amount { font-size: 28px; }
}
</style>
