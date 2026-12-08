<template>
  <header class="mb-8 flex items-end justify-between gap-4">
    <h1 class="title-xl">定价</h1>
    <button class="btn" :disabled="syncing" @click="sync">{{ syncing ? '同步中…' : '从 models.dev 同步' }}</button>
  </header>

  <div v-if="report" class="glass mb-4 p-5">
    <p class="font-medium">
      上游共 {{ report.models }} 个模型:已同步 {{ report.synced }} 个<template v-if="report.skipped_manual.length">,跳过手动定价 {{ report.skipped_manual.length }} 个</template><template v-if="report.unmatched.length">,{{ report.unmatched.length }} 个没有官方价</template>
    </p>
    <details v-if="report.unmatched.length" class="mt-2">
      <summary class="muted cursor-pointer text-sm">没有官方价的模型</summary>
      <p class="mono muted mt-2 break-all">{{ report.unmatched.join('、') }}</p>
    </details>
    <details v-if="report.skipped_manual.length" class="mt-2">
      <summary class="muted cursor-pointer text-sm">已手动定价、未覆盖的模型</summary>
      <p class="mono muted mt-2 break-all">{{ report.skipped_manual.join('、') }}</p>
    </details>
  </div>

  <form class="glass mb-4 grid grid-cols-2 items-end gap-3 p-6 sm:grid-cols-4" @submit.prevent="save">
    <div class="col-span-2">
      <label class="label" for="p-model">模型(* 为兜底价)</label>
      <input id="p-model" v-model="model" class="input mono" placeholder="claude-sonnet-5-5" required />
    </div>
    <div>
      <label class="label" for="p-in">输入 $/百万 token</label>
      <input id="p-in" v-model.number="input" class="input" type="number" min="0" step="any" required />
    </div>
    <div>
      <label class="label" for="p-out">输出 $/百万 token</label>
      <input id="p-out" v-model.number="output" class="input" type="number" min="0" step="any" required />
    </div>
    <div>
      <label class="label" for="p-cr">缓存读取</label>
      <input id="p-cr" v-model.number="cacheRead" class="input" type="number" min="0" step="any" placeholder="同输入" />
    </div>
    <div>
      <label class="label" for="p-cw">缓存写入</label>
      <input id="p-cw" v-model.number="cacheWrite" class="input" type="number" min="0" step="any" placeholder="同输入" />
    </div>
    <button class="btn" type="submit" style="height: 44px">保存</button>
  </form>
  <p v-if="error" class="chip bad mb-4" role="alert">{{ error }}</p>

  <Transition name="fade">
  <div v-if="loaded" class="glass overflow-x-auto">
    <table class="table">
      <thead><tr><th>模型</th><th>输入</th><th>输出</th><th>缓存读取</th><th>缓存写入</th><th>来源</th><th></th></tr></thead>
      <tbody>
        <tr v-for="p in prices" :key="p.model">
          <td class="mono">{{ p.model }}</td>
          <td>{{ p.input_per_m }}</td>
          <td>{{ p.output_per_m }}</td>
          <td>{{ p.cache_read_per_m ?? '同输入' }}</td>
          <td>{{ p.cache_write_per_m ?? '同输入' }}</td>
          <td><span class="chip" :class="p.source === 'models.dev' ? '' : 'gray'">{{ p.source === 'models.dev' ? 'models.dev' : '手动' }}</span></td>
          <td class="text-right">
            <button class="btn plain sm" @click="edit(p)">编辑</button>
            <button class="btn plain sm danger" @click="remove(p)">删除</button>
          </td>
        </tr>
        <tr v-if="!prices.length"><td colspan="7" class="muted">还没有定价,未定价的模型不统计消耗</td></tr>
      </tbody>
    </table>
  </div>
  </Transition>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { request } from '../../api/client'
import type { Price, PriceSync } from '../../api/types'

const prices = ref<Price[]>([])
const loaded = ref(false)
const model = ref('')
const input = ref(0)
const output = ref(0)
const cacheRead = ref<number | null>(null)
const cacheWrite = ref<number | null>(null)
const error = ref('')
const syncing = ref(false)
const report = ref<PriceSync | null>(null)
const load = async () => (prices.value = await request<Price[]>('/api/admin/prices'))

function edit(p: Price) {
  model.value = p.model
  input.value = p.input_per_m
  output.value = p.output_per_m
  cacheRead.value = p.cache_read_per_m
  cacheWrite.value = p.cache_write_per_m
}

async function save() {
  error.value = ''
  try {
    await request('/api/admin/prices', { method: 'PUT', body: { model: model.value, input_per_m: input.value, output_per_m: output.value, cache_read_per_m: cacheRead.value || null, cache_write_per_m: cacheWrite.value || null } })
    model.value = ''
    cacheRead.value = cacheWrite.value = null
    await load()
  } catch (e) {
    error.value = (e as Error).message
  }
}

async function sync() {
  syncing.value = true
  error.value = ''
  try {
    report.value = await request<PriceSync>('/api/admin/prices/sync', { method: 'POST' })
    await load()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    syncing.value = false
  }
}

async function remove(p: Price) {
  await request(`/api/admin/prices?model=${encodeURIComponent(p.model)}`, { method: 'DELETE' })
  await load()
}

onMounted(async () => {
  await load()
  loaded.value = true
})
</script>

<style scoped>

.danger { color: var(--bad); }
</style>
