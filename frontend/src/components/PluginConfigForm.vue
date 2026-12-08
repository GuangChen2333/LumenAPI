<template>
  <div class="space-y-4">
    <template v-for="f in shown" :key="f.name">
      <div v-if="f.type === 'section'" class="section">
        <h3 class="title-md">{{ f.label || f.name }}</h3>
        <p v-if="f.description" class="hint">{{ f.description }}</p>
      </div>

      <p v-else-if="f.type === 'notice'" class="notice">{{ f.label ? f.label + (f.description ? ':' : '') : '' }}{{ f.description }}</p>

      <div v-else>
        <label v-if="f.type === 'boolean'" class="check-row">
          <input v-model="values[f.name] as boolean" type="checkbox" class="check" />
          <span>{{ f.label || f.name }}<span v-if="f.required" class="req" aria-hidden="true"> *</span></span>
        </label>
        <template v-else>
          <label class="label" :for="id(f)">{{ f.label || f.name }}<span v-if="f.required" class="req" aria-hidden="true"> *</span></label>

          <textarea v-if="f.type === 'string' && f.multiline" :id="id(f)" v-model="values[f.name] as string" class="input note-input" rows="3" :required="f.required" />
          <input v-else-if="f.type === 'string'" :id="id(f)" v-model="values[f.name] as string" class="input" :required="f.required" />
          <input v-else-if="f.type === 'number'" :id="id(f)" v-model.number="values[f.name] as number" class="input" type="number" step="any" :min="f.min ?? undefined" :max="f.max ?? undefined" :required="f.required" />

          <select v-else-if="f.type === 'select'" :id="id(f)" v-model="values[f.name]" class="input" :required="f.required">
            <option v-if="!f.required && (f.default === null || f.default === undefined)" value="">不选</option>
            <option v-for="o in f.options ?? []" :key="String(o.value)" :value="o.value">{{ o.label }}</option>
          </select>

          <div v-else-if="f.type === 'multiselect'" class="chips">
            <label v-for="o in f.options ?? []" :key="String(o.value)" class="check-row">
              <input type="checkbox" class="check" :checked="has(f.name, o.value)" @change="toggle(f.name, o.value)" /><span>{{ o.label }}</span>
            </label>
          </div>

          <div v-else-if="f.type === 'keys'" class="chips">
            <label v-for="k in keys" :key="k.id" class="check-row">
              <input type="checkbox" class="check" :checked="has(f.name, k.id)" @change="toggle(f.name, k.id)" /><span>{{ k.name }}</span>
            </label>
            <span v-if="!keys.length" class="muted text-xs">还没有密钥</span>
          </div>

          <div v-else-if="f.type === 'groups'" class="space-y-2">
            <div v-for="c in channels" :key="c.id">
              <p class="muted text-xs">{{ c.name }}</p>
              <div class="chips">
                <label v-for="g in c.groups" :key="g.id" class="check-row">
                  <input type="checkbox" class="check" :checked="has(f.name, g.id)" @change="toggle(f.name, g.id)" /><span>{{ g.name }}</span>
                </label>
              </div>
            </div>
            <span v-if="!channels.length" class="muted text-xs">还没有渠道</span>
          </div>

          <div v-else-if="f.type === 'list'" class="space-y-2">
            <div v-for="(row, i) in rows(f)" :key="i" class="row-card">
              <div class="flex items-center justify-between">
                <span class="muted text-xs">第 {{ i + 1 }} 项</span>
                <button type="button" class="btn plain sm danger" :aria-label="`删除第 ${i + 1} 项`" @click="rows(f).splice(i, 1)">删除</button>
              </div>
              <PluginConfigForm :fields="f.fields ?? []" :values="row" :keys="keys" :channels="channels" :id-prefix="`${idPrefix}-${f.name}-${i}`" />
            </div>
            <button type="button" class="btn ghost sm" @click="rows(f).push(newRow(f.fields ?? []))">{{ f.addLabel || '添加' }}</button>
          </div>

          <ConfigMapEditor v-else-if="f.type === 'map'" v-model="values[f.name] as Record<string, unknown>" :value-type="f.valueType || 'string'" :key-label="f.keyLabel" :value-label="f.valueLabel" />
        </template>
        <p v-if="f.description" class="hint">{{ f.description }}</p>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ApiKey, Channel, ConfigField } from '../api/types'
import { newRow, visible } from '../composables/pluginConfig'
import type { Values } from '../composables/pluginConfig'
import ConfigMapEditor from './ConfigMapEditor.vue'

const props = defineProps<{ fields: ConfigField[]; values: Values; keys: ApiKey[]; channels: Channel[]; idPrefix: string }>()

const shown = computed(() => props.fields.filter((f) => visible(props.fields, f, props.values)))
const id = (f: ConfigField) => `${props.idPrefix}-${f.name}`
const rows = (f: ConfigField) => props.values[f.name] as Values[]

const has = (name: string, v: unknown) => Array.isArray(props.values[name]) && (props.values[name] as unknown[]).includes(v)
function toggle(name: string, v: unknown) {
  const cur = Array.isArray(props.values[name]) ? [...(props.values[name] as unknown[])] : []
  const i = cur.indexOf(v)
  if (i >= 0) cur.splice(i, 1)
  else cur.push(v)
  props.values[name] = cur
}
</script>

<style scoped>
.section { border-top: 1px solid var(--line); padding-top: 14px; }
.section:first-child { border-top: 0; padding-top: 0; }
.hint { margin-top: 6px; color: var(--muted); font-size: 12px; }
.notice { padding: 10px 14px; border-radius: 12px; background: var(--accent-soft); font-size: 13px; }
.req { color: var(--bad); }
.chips { display: flex; flex-wrap: wrap; gap: 6px 16px; }
.check-row { display: flex; align-items: center; gap: 8px; font-size: 14px; cursor: pointer; }
.note-input { height: auto; padding: 10px 14px; resize: vertical; }
.row-card { border: 1px solid var(--line); border-radius: 14px; padding: 12px 14px; }
.row-card > :nth-child(2) { margin-top: 10px; }
.danger { color: var(--bad); }
</style>
