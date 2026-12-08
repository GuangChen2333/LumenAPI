<template>
  <div class="space-y-2">
    <div v-for="(r, i) in rows" :key="r.id" class="map-row">
      <input v-model="r.k" class="input mono" :aria-label="`${keyLabel || '键'} ${i + 1}`" :placeholder="keyLabel" :class="{ dup: duplicate(r) }" @input="commit" />
      <input v-if="valueType === 'number'" v-model.number="r.v" class="input" type="number" step="any" :aria-label="`${valueLabel || '值'} ${i + 1}`" :placeholder="valueLabel" @input="commit" />
      <label v-else-if="valueType === 'boolean'" class="check-row"><input v-model="r.v" type="checkbox" class="check" @change="commit" /><span>{{ valueLabel || '启用' }}</span></label>
      <input v-else v-model="r.v" class="input" :aria-label="`${valueLabel || '值'} ${i + 1}`" :placeholder="valueLabel" @input="commit" />
      <button type="button" class="btn plain sm danger" :aria-label="`删除第 ${i + 1} 项`" @click="remove(i)">删除</button>
    </div>
    <button type="button" class="btn ghost sm" @click="add">添加</button>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'

interface Row { id: number; k: string; v: string | number | boolean }

const props = defineProps<{ modelValue: Record<string, unknown>; valueType: string; keyLabel: string; valueLabel: string }>()
const emit = defineEmits<{ 'update:modelValue': [Record<string, unknown>] }>()

let seq = 0
const blank = () => (props.valueType === 'number' ? 0 : props.valueType === 'boolean' ? false : '')
const fromObject = (o: Record<string, unknown>): Row[] => Object.entries(o ?? {}).map(([k, v]) => ({ id: ++seq, k, v: v as Row['v'] }))
const rows = ref<Row[]>(fromObject(props.modelValue))

// 键名重复时后面的覆盖前面的,界面上标红提醒;空键不写入
const duplicate = (r: Row) => !!r.k && rows.value.some((o) => o !== r && o.k === r.k)
function commit() {
  const out: Record<string, unknown> = {}
  for (const r of rows.value) if (r.k) out[r.k] = r.v === '' && props.valueType === 'number' ? 0 : r.v
  emit('update:modelValue', out)
}
function add() {
  rows.value.push({ id: ++seq, k: '', v: blank() })
}
function remove(i: number) {
  rows.value.splice(i, 1)
  commit()
}

// 父级整体替换了值(比如重新打开配置页)时重建行,自己 emit 的更新不会触发
watch(() => props.modelValue, (v) => {
  const mine = Object.fromEntries(rows.value.filter((r) => r.k).map((r) => [r.k, r.v]))
  if (JSON.stringify(mine) !== JSON.stringify(v ?? {})) rows.value = fromObject(v)
})
</script>

<style scoped>
.map-row { display: grid; grid-template-columns: 1fr 1fr auto; gap: 8px; align-items: center; }
.check-row { display: flex; align-items: center; gap: 8px; font-size: 14px; cursor: pointer; }
.dup { border-color: var(--bad); }
.danger { color: var(--bad); }
</style>
