<script lang="ts">
import type { RateWindow } from '../api/types'

export interface GroupForm {
  name: string; api_key: string
  rate_mode: 'none' | 'manual' | 'auto'; rates: RateWindow[]; flat_multiplier: number
  disabled_models: string[]; active_probe: boolean; probe_model: string; models: string[]
  model_map: { alias: string; target: string }[]
}
</script>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { request } from '../api/client'
import type { Detect } from '../api/types'

const props = defineProps<{ kind: 'sub2api' | 'newapi' | 'custom'; baseUrl: string; groupId: number; idPrefix: string }>()
const form = defineModel<GroupForm>({ required: true })

// 用表单里填的地址和密钥请求模型列表;编辑已有分组时密钥留空则用已保存的
const fetching = ref(false)
const fetchResult = ref<{ ok: boolean; text: string } | null>(null)
const canFetch = computed(() => !!props.baseUrl.trim() && (props.groupId > 0 || !!form.value.api_key.trim()))

async function fetchModels() {
  fetching.value = true
  fetchResult.value = null
  try {
    const d = await request<Detect>('/api/admin/channels/detect', {
      method: 'POST',
      body: { group_id: props.groupId, base_url: props.baseUrl, api_key: form.value.api_key },
    })
    if (!d.ok) {
      fetchResult.value = { ok: false, text: d.error }
      return
    }
    form.value.models = d.models
    form.value.disabled_models = form.value.disabled_models.filter((m) => d.models.includes(m))
    fetchResult.value = { ok: true, text: `${d.models.length} 个模型 · ${d.latency_ms} ms` }
  } catch (e) {
    fetchResult.value = { ok: false, text: (e as Error).message }
  } finally {
    fetching.value = false
  }
}

const modes: { id: GroupForm['rate_mode']; label: string }[] = [
  { id: 'none', label: '不分时' },
  { id: 'manual', label: '手动' },
  { id: 'auto', label: '自动' },
]
const visibleModes = computed(() => modes.filter((m) => m.id !== 'auto' || props.kind !== 'custom'))

const id = (name: string) => `${props.idPrefix}-${name}`

function toggleModel(m: string, on: boolean) {
  const rest = form.value.disabled_models.filter((x) => x !== m)
  form.value.disabled_models = on ? rest : [...rest, m]
}

function addAlias() {
  form.value.model_map.push({ alias: '', target: '' })
}

function addRate() {
  form.value.rates.push({ label: '', start: '00:00', end: '24:00', multiplier: 1 })
}
</script>

<template>
  <div class="space-y-4">
    <div>
      <label class="label" :for="id('name')">分组名称</label>
      <input :id="id('name')" v-model="form.name" class="input" required maxlength="60" />
    </div>
    <div>
      <label class="label" :for="id('key')">密钥</label>
      <input :id="id('key')" v-model="form.api_key" class="input mono" type="password" autocomplete="off" :required="groupId === 0" :placeholder="groupId ? '留空则不修改' : ''" />
    </div>

    <div>
      <span class="label">费率</span>
      <div class="seg" role="group" aria-label="费率模式">
        <button v-for="m in visibleModes" :key="m.id" type="button" :class="{ on: form.rate_mode === m.id }" @click="form.rate_mode = m.id">{{ m.label }}</button>
      </div>
      <div v-if="form.rate_mode === 'none'" class="mt-3">
        <label class="label" :for="id('flat')">倍率</label>
        <input :id="id('flat')" v-model.number="form.flat_multiplier" class="input" type="number" step="0.01" min="0" />
      </div>
      <div v-else-if="form.rate_mode === 'manual'" class="mt-3 space-y-2">
        <div v-for="(r, i) in form.rates" :key="i" class="rate-row">
          <input v-model="r.label" class="input" placeholder="名称" :aria-label="`第 ${i + 1} 段名称`" />
          <input v-model="r.start" class="input mono" placeholder="00:00" :aria-label="`第 ${i + 1} 段开始`" />
          <input v-model="r.end" class="input mono" placeholder="24:00" :aria-label="`第 ${i + 1} 段结束`" />
          <input v-model.number="r.multiplier" class="input" type="number" step="0.01" min="0" :aria-label="`第 ${i + 1} 段倍率`" />
          <button type="button" class="btn ghost sm" @click="form.rates.splice(i, 1)">删除</button>
        </div>
        <button type="button" class="btn ghost sm" @click="addRate">添加时段</button>
      </div>
      <p v-else class="muted mt-3 text-sm">费率由站点自动读取。</p>
    </div>

    <div>
      <div class="flex flex-wrap items-center gap-3">
        <button type="button" class="btn ghost sm" :disabled="fetching || !canFetch" @click="fetchModels">{{ fetching ? '获取中…' : '获取模型列表' }}</button>
        <span v-if="fetchResult" class="chip" :class="fetchResult.ok ? 'ok' : 'bad'" :role="fetchResult.ok ? undefined : 'alert'">{{ fetchResult.text }}</span>
      </div>
    </div>

    <div v-if="form.models.length">
      <span class="label">模型</span>
      <div class="models">
        <label v-for="m in form.models" :key="m" class="model">
          <input type="checkbox" :checked="!form.disabled_models.includes(m)" @change="toggleModel(m, ($event.target as HTMLInputElement).checked)" />
          <span class="mono">{{ m }}</span>
        </label>
      </div>
    </div>

    <div>
      <span class="label">模型别名</span>
      <div class="space-y-2">
        <div v-for="(r, i) in form.model_map" :key="i" class="alias-row">
          <input v-model="r.alias" class="input mono" placeholder="客户端用的名称" :aria-label="`第 ${i + 1} 条别名`" />
          <input v-model="r.target" class="input mono" placeholder="上游的模型名" :list="id('targets')" :aria-label="`第 ${i + 1} 条上游模型名`" />
          <button type="button" class="btn ghost sm" @click="form.model_map.splice(i, 1)">删除</button>
        </div>
        <datalist :id="id('targets')"><option v-for="m in form.models" :key="m" :value="m" /></datalist>
        <button type="button" class="btn ghost sm" @click="addAlias">添加别名</button>
      </div>
    </div>

    <label class="switch-row"><span class="label m-0">主动探测</span><input v-model="form.active_probe" type="checkbox" class="switch" aria-label="主动探测" /></label>
    <div v-if="form.active_probe">
      <label class="label" :for="id('probe')">探测模型</label>
      <input :id="id('probe')" v-model="form.probe_model" class="input mono" placeholder="留空则自动选择" />
    </div>
  </div>
</template>

<style scoped>
.seg { display: inline-flex; padding: 3px; border-radius: 999px; background: var(--line); }
.seg button { border: 0; background: transparent; color: var(--muted); font: inherit; font-size: 13px; font-weight: 500; height: 30px; padding: 0 16px; border-radius: 999px; cursor: pointer; transition: background .15s ease, color .15s ease; }
.seg button.on { background: var(--surface-solid); color: var(--text); box-shadow: 0 1px 3px rgba(0, 0, 0, 0.15); }
.rate-row { display: grid; grid-template-columns: 1.2fr 1fr 1fr 0.8fr auto; gap: 8px; align-items: center; }
.alias-row { display: grid; grid-template-columns: 1fr 1fr auto; gap: 8px; align-items: center; }
.models { display: flex; flex-wrap: wrap; gap: 6px 14px; max-height: 140px; overflow: auto; }
.model { display: inline-flex; align-items: center; gap: 6px; font-size: 13px; }
.switch-row { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
</style>
