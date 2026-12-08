<template>
  <header class="mb-8">
    <h1 class="title-xl">我的用量</h1>
  </header>

  <Transition name="fade">
  <div v-if="data">
    <section class="grid grid-cols-1 gap-4 sm:grid-cols-3">
      <div class="glass p-6">
        <p class="muted text-sm">今日用量</p>
        <p class="stat mt-2 font-semibold tracking-tight"><CountUp :value="todayStandard" :format="moneyFine" /></p>
      </div>
      <div class="glass p-6">
        <p class="muted text-sm">今日请求</p>
        <p class="stat mt-2 font-semibold tracking-tight"><CountUp :value="data.today_requests" :format="count" /></p>
      </div>
      <div class="glass p-6">
        <p class="muted text-sm">平均首字</p>
        <p class="stat mt-2 font-semibold tracking-tight"><CountUp :value="data.avg_ttft_ms" :format="ms" /></p>
        <p class="muted mt-4 text-sm"><CountUp :value="data.avg_tps" :format="tps" /></p>
      </div>
    </section>

    <section class="glass mt-4 p-6">
      <div class="flex items-baseline justify-between">
        <h2 class="title-md">每日用量</h2>
        <span class="muted text-sm">近 14 天共 <span class="font-medium" style="color: var(--text)">{{ moneyFine(total) }}</span></span>
      </div>
      <DailyChart class="mt-4" :items="data.daily.map((d) => ({ day: d.day, value: d.standard }))" label="过去 14 天每日用量柱状图,柱上标有当天金额(美元)" />
    </section>

    <h2 class="title-md mb-4 mt-8">请求明细</h2>
    <UsageView />
  </div>
  </Transition>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { moneyFine, request } from '../api/client'
import CountUp from '../components/CountUp.vue'
import DailyChart from '../components/DailyChart.vue'
import UsageView from './UsageView.vue'

interface Mine { today_requests: number; avg_ttft_ms: number; avg_tps: number; daily: { day: string; standard: number }[] }

const data = ref<Mine | null>(null)
const todayStandard = computed(() => data.value?.daily.at(-1)?.standard ?? 0)
const total = computed(() => data.value?.daily.reduce((n, d) => n + d.standard, 0) ?? 0)
const count = (n: number) => String(Math.round(n))
const ms = (n: number) => (n ? Math.round(n) + ' ms' : '—')
const tps = (n: number) => (n ? Math.round(n) + ' tok/s' : '—')

onMounted(async () => (data.value = await request<Mine>('/api/overview')))
</script>

<style scoped>
.stat { font-size: 32px; line-height: 1.2; white-space: nowrap; }
</style>
