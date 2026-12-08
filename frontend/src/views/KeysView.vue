<template>
  <header class="mb-8 flex items-end justify-between gap-4">
    <div>
      <h1 class="title-xl">API 密钥</h1>
    </div>
    <button class="btn" @click="openCreate">新建密钥</button>
  </header>

  <Transition name="fade">
  <div v-if="loaded" class="glass overflow-x-auto">
    <table class="table">
      <thead><tr><th>名称</th><th>密钥</th><th>上游</th><th>累计花费</th><th class="max-xl:hidden">最近使用</th><th>状态</th><th></th></tr></thead>
      <tbody>
        <tr v-for="k in rows" :key="k.id">
          <td class="font-medium">{{ k.name }}</td>
          <td class="mono">{{ mask(k.key) }}</td>
          <td class="route-cell">
            <template v-if="k.upstream_ids.length">
              <span v-for="(id, i) in k.upstream_ids" :key="id" class="hop"><template v-if="i > 0">→ </template>{{ byId(id)?.name ?? '—' }}</span>
            </template>
            <template v-else>全局优先级</template>
          </td>
          <td>{{ money(k.spend) }}</td>
          <td class="muted max-xl:hidden">{{ ago(k.last_used_at) }}</td>
          <td><span class="chip" :class="k.enabled ? 'ok' : 'gray'">{{ k.enabled ? '启用' : '已停用' }}</span></td>
          <td class="text-right">
            <button class="btn plain sm" @click="openRoutes(k)">上游</button>
            <button class="btn plain sm" @click="copy(k)">{{ copied === k.id ? '已复制' : '复制' }}</button>
            <button class="btn plain sm" @click="toggle(k)">{{ k.enabled ? '停用' : '启用' }}</button>
            <button class="btn plain sm danger" @click="remove(k)">删除</button>
          </td>
        </tr>
        <tr v-if="!rows.length"><td colspan="7" class="muted">还没有密钥,点右上角新建</td></tr>
      </tbody>
    </table>
  </div>
  </Transition>

  <dialog ref="dialog" class="glass modal" @click.self="dialog?.close()">
    <form @submit.prevent="save">
      <h2 class="title-lg">{{ editing ? '密钥上游' : '新建密钥' }}</h2>
      <div class="mt-6 space-y-4">
        <div v-if="!editing">
          <label class="label" for="k-name">名称</label>
          <input id="k-name" v-model="name" class="input" placeholder="新密钥" />
        </div>
        <div>
          <p class="label">已选上游</p>
          <ol class="pick">
            <li v-for="(id, i) in picked" :key="id">
              <span class="order">{{ i + 1 }}</span>
              <span class="grow">{{ byId(id)?.name ?? '已删除的上游' }}</span>
              <template v-if="byId(id)">
                <span class="muted text-xs">{{ byId(id)!.multiplier }}×</span>
                <span class="chip" :class="byId(id)!.status">{{ statusText[byId(id)!.status] }}</span>
              </template>
              <button type="button" class="btn plain sm" :disabled="i === 0" aria-label="上移" @click="move(i, -1)">↑</button>
              <button type="button" class="btn plain sm" :disabled="i === picked.length - 1" aria-label="下移" @click="move(i, 1)">↓</button>
              <button type="button" class="btn plain sm" aria-label="移除" @click="picked.splice(i, 1)">×</button>
            </li>
            <li v-if="!picked.length" class="muted">全局优先级</li>
          </ol>
        </div>
        <div v-if="rest.length">
          <p class="label">可选上游</p>
          <ul class="pick">
            <li v-for="u in rest" :key="u.id">
              <span class="grow">{{ u.name }}</span>
              <span class="muted text-xs">{{ u.multiplier }}×</span>
              <span class="muted text-xs">{{ u.ttft_ms ? Math.round(u.ttft_ms) + ' ms' : '—' }} · {{ u.tps ? Math.round(u.tps) + ' tok/s' : '—' }}</span>
              <span class="chip" :class="u.status">{{ statusText[u.status] }}</span>
              <button type="button" class="btn plain sm" @click="add(u.id)">添加</button>
            </li>
          </ul>
        </div>
      </div>
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" class="btn ghost" @click="dialog?.close()">取消</button>
        <button class="btn" type="submit" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </form>
  </dialog>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { money, request } from '../api/client'
import { ago } from '../api/format'
import { confirmAction } from '../composables/confirm'
import type { ApiKey, PublicUpstream } from '../api/types'

const statusText = { ok: '正常', warn: '余额低', bad: '异常' }

const rows = ref<ApiKey[]>([])
const upstreams = ref<PublicUpstream[]>([])
const loaded = ref(false)
const copied = ref(0)
const dialog = ref<HTMLDialogElement>()
const editing = ref<ApiKey | null>(null)
const name = ref('')
const picked = ref<number[]>([])
const saving = ref(false)

const mask = (k: string) => k.slice(0, 11) + '••••••••' + k.slice(-4)
const load = async () => {
  ;[rows.value, upstreams.value] = await Promise.all([request<ApiKey[]>('/api/keys'), request<PublicUpstream[]>('/api/upstreams')])
}
const byId = (id: number) => upstreams.value.find((u) => u.id === id)
const rest = computed(() => upstreams.value.filter((u) => !picked.value.includes(u.id)))

function add(id: number) {
  if (!picked.value.includes(id)) picked.value.push(id)
}
function move(i: number, d: number) {
  const list = picked.value
  ;[list[i], list[i + d]] = [list[i + d], list[i]]
}
function openCreate() {
  editing.value = null
  name.value = ''
  picked.value = []
  dialog.value?.showModal()
}
function openRoutes(k: ApiKey) {
  editing.value = k
  picked.value = k.upstream_ids.filter((id) => byId(id))
  dialog.value?.showModal()
}
async function save() {
  saving.value = true
  try {
    if (editing.value) await request(`/api/keys/${editing.value.id}`, { method: 'PATCH', body: { upstream_ids: picked.value } })
    else await request('/api/keys', { method: 'POST', body: { name: name.value.trim() || '新密钥', upstream_ids: picked.value } })
    dialog.value?.close()
    await load()
  } finally {
    saving.value = false
  }
}
async function toggle(k: ApiKey) {
  await request(`/api/keys/${k.id}`, { method: 'PATCH', body: { enabled: !k.enabled } })
  await load()
}
async function remove(k: ApiKey) {
  const ok = await confirmAction({ title: `删除密钥「${k.name}」?`, message: '使用它的请求会立即失败,且无法恢复。', confirmText: '删除', danger: true })
  if (!ok) return
  await request(`/api/keys/${k.id}`, { method: 'DELETE' })
  await load()
}
async function copy(k: ApiKey) {
  await navigator.clipboard?.writeText(k.key)
  copied.value = k.id
  setTimeout(() => (copied.value = 0), 1500)
}

onMounted(async () => {
  await load()
  loaded.value = true
})
</script>

<style scoped>
.danger { color: var(--bad); }
/* 每个上游单独一行,名字不拆开;列宽跟着最长的名字走 */
.route-cell { font-size: 13px; color: var(--muted); }
.hop { display: block; }
.pick { list-style: none; margin: 0; padding: 4px 12px; border: 1px solid var(--line); border-radius: 12px; max-height: 220px; overflow: auto; }
.pick li { display: flex; align-items: center; gap: 8px; padding: 7px 0; font-size: 13px; }
.pick li + li { border-top: 1px solid var(--line); }
.pick .grow { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.order { width: 20px; color: var(--muted); font-variant-numeric: tabular-nums; }
</style>
