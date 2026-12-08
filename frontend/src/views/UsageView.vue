<template>
  <Transition name="fade">
  <div v-if="loaded" class="glass overflow-x-auto">
    <table class="table">
      <thead>
        <tr>
          <th>时间</th><th>模型 / 上游</th><th class="max-2xl:hidden">协议</th>
          <th>Token</th><th>标准消耗</th><th class="max-2xl:hidden">耗时</th><th>状态</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in rows" :key="r.id">
          <td class="muted">{{ time(r.created_at) }}</td>
          <td>
            <span class="mono">{{ r.model }}</span>
            <span class="muted block text-xs">{{ r.upstream || '—' }}</span>
          </td>
          <td class="max-2xl:hidden">{{ protocols[r.protocol] ?? r.protocol }}</td>
          <td>
            入 {{ r.input_tokens }} · 出 {{ r.output_tokens }}
            <span v-if="r.cache_read_tokens || r.cache_write_tokens" class="muted block text-xs">缓存 读 {{ r.cache_read_tokens }} / 写 {{ r.cache_write_tokens }}</span>
            <span v-if="r.ttft_ms !== null" class="muted block text-xs">首字 {{ r.ttft_ms }} ms<template v-if="r.tps !== null"> · {{ Math.round(r.tps) }} tok/s</template></span>
          </td>
          <td>
            ${{ r.standard_cost.toFixed(4) }}
            <span class="muted block text-xs">上游 {{ r.multiplier }}×</span>
          </td>
          <td class="muted max-2xl:hidden">{{ r.latency_ms }} ms</td>
          <td><span class="chip" :class="r.status === 499 ? 'gray' : r.status < 400 ? 'ok' : 'bad'" :title="r.status === 499 ? '客户端在响应完成前断开' : undefined">{{ r.status === 499 ? '已取消' : r.status }}</span></td>
        </tr>
        <tr v-if="!rows.length"><td colspan="7" class="muted">还没有用量记录</td></tr>
      </tbody>
    </table>
  </div>
  </Transition>

  <div v-if="loaded && pages > 1" class="mt-4 flex items-center justify-end gap-2">
    <button class="btn ghost sm" :disabled="page <= 1" @click="go(page - 1)">上一页</button>
    <span class="muted text-sm">{{ page }} / {{ pages }}</span>
    <button class="btn ghost sm" :disabled="page >= pages" @click="go(page + 1)">下一页</button>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { request } from '../api/client'
import type { UsageRow } from '../api/types'

const SIZE = 20
const rows = ref<UsageRow[]>([])
const loaded = ref(false)
const total = ref(0)
const page = ref(1)
const pages = computed(() => Math.max(1, Math.ceil(total.value / SIZE)))
const protocols: Record<string, string> = { 'openai-chat': 'Chat', responses: 'Responses', anthropic: 'Anthropic', gemini: 'Gemini' }
const time = (iso: string) => new Date(iso).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })

async function load() {
  const res = await request<{ items: UsageRow[]; total: number }>(`/api/usage?page=${page.value}&size=${SIZE}`)
  rows.value = res.items
  total.value = res.total
}
function go(p: number) {
  page.value = p
  load()
}

onMounted(async () => {
  await load()
  loaded.value = true
})
</script>
