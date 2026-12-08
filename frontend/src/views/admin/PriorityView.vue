<template>
  <header class="mb-8 flex items-end justify-between gap-4">
    <div>
      <h1 class="title-xl">优先级</h1>
      <p v-if="activeName && !advanced" class="chip ok mt-3">当前生效:{{ activeName }}</p>
    </div>
    <button class="btn ghost" :aria-pressed="advanced" @click="toggleAdvanced">{{ advanced ? '收起高级' : '高级' }}</button>
  </header>

  <Transition name="fade">
  <section v-if="loaded && advanced" class="glass mb-4 p-5">
    <div class="tabs" role="tablist" aria-label="优先级方案">
      <button role="tab" :aria-selected="current === 0" :class="{ on: current === 0 }" @click="select(0)">默认</button>
      <button v-for="s in payload!.schedules" :key="s.id" role="tab" :aria-selected="current === s.id" :class="{ on: current === s.id, off: !s.enabled }" @click="select(s.id)">
        <span v-if="payload!.active_schedule_id === s.id" class="live" title="当前生效" />{{ s.name }}<span class="muted"> {{ s.start }}–{{ s.end }}</span>
      </button>
      <button class="add" :disabled="payload!.schedules.length >= 12" @click="adding = !adding">＋ 分时方案</button>
    </div>

    <form v-if="adding" class="meta mt-4" @submit.prevent="createSchedule">
      <input v-model="draft.name" class="input" placeholder="方案名称,如 夜间" aria-label="方案名称" required maxlength="30" />
      <input v-model="draft.start" class="input" type="time" aria-label="开始时间" required />
      <input v-model="draft.end" class="input" type="time" aria-label="结束时间" required />
      <button class="btn" type="submit">创建</button>
    </form>
    <p v-if="error" class="chip bad mt-3" role="alert">{{ error }}</p>

    <div v-if="schedule" class="meta mt-4">
      <input v-model="meta.name" class="input" aria-label="方案名称" maxlength="30" @change="saveMeta" />
      <input v-model="meta.start" class="input" type="time" aria-label="开始时间" @change="saveMeta" />
      <input v-model="meta.end" class="input" type="time" aria-label="结束时间" @change="saveMeta" />
      <label class="switch-row"><span class="muted text-sm">启用</span><input v-model="meta.enabled" type="checkbox" class="switch" aria-label="启用方案" @change="saveMeta" /></label>
      <button class="btn plain sm danger" @click="removeSchedule">删除</button>
    </div>
  </section>
  </Transition>

  <Transition name="fade">
  <div v-if="loaded" class="tiers" @dragover.prevent>
    <template v-for="(t, ti) in tiers" :key="t.id">
      <div class="gap" :class="{ show: dragging, over: over === `gap:${ti}` }"
           @dragenter.prevent="over = `gap:${ti}`" @drop.prevent="dropOnGap(ti)" />

      <section
        class="tier glass"
        :class="{ over: over === `tier:${t.id}` }"
        :draggable="armed === `t${t.id}`"
        @dragstart="onDragStart({ kind: 'tier', tier: t }, $event)"
        @dragenter.prevent="over = `tier:${t.id}`"
        @drop.prevent="dropOnTier(t)"
        @dragend="reset"
      >
        <button
          v-if="t.items.length > 1"
          class="rank handle"
          :aria-label="`拖动第 ${ti + 1} 档,或用上下方向键移动`"
          @mousedown="armed = `t${t.id}`" @mouseup="armed = ''"
          @keydown.up.prevent="moveTier(t, ti - 1)" @keydown.down.prevent="moveTier(t, ti + 1)"
        >{{ ti + 1 }}</button>
        <span v-else class="rank">{{ ti + 1 }}</span>

        <ul class="items">
          <li
            v-for="it in t.items"
            :key="it.upstream_id"
            class="item"
            :class="{ off: !it.enabled }"
            :draggable="armed === `i${it.upstream_id}`"
            @dragstart.stop="onDragStart({ kind: 'item', tier: t, item: it }, $event)"
            @dragend="reset"
          >
            <button
              class="handle grip"
              :aria-label="`拖动 ${it.name};上下方向键并入相邻档,Shift 加方向键另起一档`"
              @mousedown="armed = `i${it.upstream_id}`" @mouseup="armed = ''"
              @keydown.up.prevent="keyMove(t, it, ti, -1, $event.shiftKey)"
              @keydown.down.prevent="keyMove(t, it, ti, 1, $event.shiftKey)"
            >
              <svg width="14" height="18" viewBox="0 0 14 18" aria-hidden="true">
                <circle v-for="c in dots" :key="c.join()" :cx="c[0]" :cy="c[1]" r="1.6" fill="currentColor" />
              </svg>
            </button>

            <div class="min-w-0 flex-1">
              <p class="truncate font-medium">{{ it.name }}</p>
              <p class="muted text-sm">{{ it.models.length }} 个模型</p>
            </div>

            <span class="chip" :class="uptimeChip(it.uptime)">{{ it.uptime ? it.uptime.toFixed(1) + '%' : '—' }}</span>

            <label v-if="t.items.length > 1" class="weight">
              <span class="muted text-xs">权重</span>
              <input v-model.number="it.weight" class="input num" type="number" min="1" @change="save" :aria-label="`${it.name} 权重`" />
            </label>

            <input v-model="it.enabled" type="checkbox" class="switch" @change="save" :aria-label="`启用 ${it.name}`" />
          </li>
        </ul>
      </section>
    </template>

    <div class="gap" :class="{ show: dragging, over: over === `gap:${tiers.length}` }"
         @dragenter.prevent="over = `gap:${tiers.length}`" @drop.prevent="dropOnGap(tiers.length)" />
  </div>
  </Transition>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { confirmAction } from '../../composables/confirm'
import { request } from '../../api/client'
import type { PriorityData, PrioritySchedule, TierItem } from '../../api/types'

type Item = TierItem
interface Tier { id: number; items: Item[] }
type Drag = { kind: 'item'; tier: Tier; item: Item } | { kind: 'tier'; tier: Tier }

// 档的顺序即优先级;同一档内的上游并列,按权重分流。每次改动立即保存。
const tiers = reactive<Tier[]>([])
const loaded = ref(false)
let seq = 0

// 分时方案:current 为 0 时编辑默认排序,否则编辑对应方案。展开"高级"才显示方案列表。
const payload = ref<PriorityData | null>(null)
const current = ref(0)
const advanced = ref(false)
const adding = ref(false)
const error = ref('')
const draft = reactive({ name: '', start: '23:00', end: '08:00' })
const meta = reactive({ name: '', start: '', end: '', enabled: true })

const schedule = computed(() => payload.value?.schedules.find((s) => s.id === current.value) ?? null)
const activeName = computed(() => payload.value?.schedules.find((s) => s.id === payload.value?.active_schedule_id)?.name ?? '')

function show() {
  const src = schedule.value ? schedule.value.tiers : payload.value!.tiers
  tiers.splice(0, tiers.length, ...src.map((items) => ({ id: ++seq, items: items.map((i) => ({ ...i })) })))
  if (schedule.value) Object.assign(meta, { name: schedule.value.name, start: schedule.value.start, end: schedule.value.end, enabled: schedule.value.enabled })
}

async function load() {
  payload.value = await request<PriorityData>('/api/admin/priority')
  if (current.value && !schedule.value) current.value = 0
  show()
}

function select(id: number) {
  current.value = id
  adding.value = false
  error.value = ''
  show()
}

function toggleAdvanced() {
  advanced.value = !advanced.value
  if (!advanced.value && current.value) select(0)
}

const tiersBody = () => tiers.map((t) => t.items.map((i) => ({ upstream_id: i.upstream_id, weight: i.weight, enabled: i.enabled })))

// 每次改动立即保存:默认排序或当前方案
async function save() {
  error.value = ''
  try {
    if (!schedule.value) {
      payload.value = await request<PriorityData>('/api/admin/priority', { method: 'PUT', body: { tiers: tiersBody() } })
    } else {
      payload.value = await request<PriorityData>(`/api/admin/priority/schedules/${current.value}`, {
        method: 'PUT',
        body: { name: meta.name, start: meta.start, end: meta.end, enabled: meta.enabled, tiers: tiersBody() },
      })
    }
  } catch (e) {
    error.value = (e as Error).message
    await load()
  }
}

const saveMeta = save

async function createSchedule() {
  error.value = ''
  try {
    const before = new Set(payload.value!.schedules.map((s) => s.id))
    payload.value = await request<PriorityData>('/api/admin/priority/schedules', { method: 'POST', body: { ...draft } })
    adding.value = false
    draft.name = ''
    const created = payload.value.schedules.find((s) => !before.has(s.id))
    select(created ? created.id : 0)
  } catch (e) {
    error.value = (e as Error).message
  }
}

async function removeSchedule() {
  if (!schedule.value) return
  const ok = await confirmAction({ title: `删除方案「${schedule.value.name}」?`, message: '到这个时间段时会回到默认排序。', confirmText: '删除', danger: true })
  if (!ok) return
  payload.value = await request<PriorityData>(`/api/admin/priority/schedules/${current.value}`, { method: 'DELETE' })
  select(0)
}

onMounted(async () => {
  await load()
  loaded.value = true
})

let nextId = 100
const uptimeChip = (v: number) => (!v ? 'gray' : v >= 99 ? 'ok' : v >= 90 ? 'warn' : 'bad')
const dots = [[4, 3], [10, 3], [4, 9], [10, 9], [4, 15], [10, 15]]

const armed = ref('')
const over = ref('')
const drag = ref<Drag | null>(null)
const dragging = computed(() => drag.value !== null)

function onDragStart(d: Drag, e: DragEvent) {
  drag.value = d
  e.dataTransfer?.setData('text/plain', d.kind)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
function reset() {
  drag.value = null
  over.value = ''
  armed.value = ''
}

function dropEmpty() {
  for (let i = tiers.length - 1; i >= 0; i--) if (!tiers[i].items.length) tiers.splice(i, 1)
}

// 拖到某一档里:并入该档
function dropOnTier(target: Tier) {
  const d = drag.value
  if (d?.kind === 'item' && d.tier !== target) {
    d.tier.items.splice(d.tier.items.indexOf(d.item), 1)
    target.items.push(d.item)
    dropEmpty()
    void save()
  }
  reset()
}

// 拖到两档之间:单个上游另起一档,整档则移动位置
function dropOnGap(g: number) {
  const d = drag.value
  if (d) {
    if (d.kind === 'item') {
      d.tier.items.splice(d.tier.items.indexOf(d.item), 1)
      const before = tiers.slice(g).find((t) => t.items.length > 0)
      dropEmpty()
      tiers.splice(before ? tiers.indexOf(before) : tiers.length, 0, { id: nextId++, items: [d.item] })
    } else {
      const next = tiers.slice(g).find((t) => t !== d.tier)
      tiers.splice(tiers.indexOf(d.tier), 1)
      tiers.splice(next ? tiers.indexOf(next) : tiers.length, 0, d.tier)
    }
    void save()
  }
  reset()
}

function moveTier(t: Tier, to: number) {
  if (to < 0 || to >= tiers.length) return
  tiers.splice(tiers.indexOf(t), 1)
  tiers.splice(to, 0, t)
  void save()
}

// 键盘:方向键并入相邻档,Shift+方向键在相邻位置另起一档
function keyMove(t: Tier, it: Item, ti: number, dir: -1 | 1, split: boolean) {
  const neighbour = tiers[ti + dir]
  t.items.splice(t.items.indexOf(it), 1)
  if (split || !neighbour) {
    if (!t.items.length && !split) return void t.items.push(it)
    const at = dir < 0 ? ti : ti + 1
    tiers.splice(at, 0, { id: nextId++, items: [it] })
  } else {
    neighbour.items.push(it)
  }
  dropEmpty()
  void save()
}
</script>

<style scoped>
.tabs { display: flex; flex-wrap: wrap; gap: 8px; }
.tabs button { border: 0; border-radius: 999px; height: 34px; padding: 0 16px; font: inherit; font-size: 14px; font-weight: 500; cursor: pointer; background: var(--line); color: var(--text); display: inline-flex; align-items: center; gap: 6px; }
.tabs button.on { background: var(--accent); color: #fff; }
.tabs button.on .muted { color: rgba(255, 255, 255, 0.75); }
.tabs button.off { opacity: .55; }
.tabs button.add { background: transparent; color: var(--accent); }
.live { width: 8px; height: 8px; border-radius: 50%; background: var(--ok); box-shadow: 0 0 0 3px color-mix(in srgb, var(--ok) 25%, transparent); }
.meta { display: grid; grid-template-columns: minmax(0, 1fr) 118px 118px auto auto; gap: 10px; align-items: center; }
.meta .input { height: 38px; padding: 0 12px; }
.switch-row { display: flex; align-items: center; gap: 8px; }
.danger { color: var(--bad); }
.tiers { display: flex; flex-direction: column; }
.tier { display: flex; align-items: center; gap: 14px; padding: 10px 16px 10px 14px; transition: box-shadow .15s ease; }
.tier.over { box-shadow: 0 0 0 2px var(--accent); }
.gap { height: 12px; border-radius: 8px; transition: height .15s ease, background .15s ease; }
.gap.show { height: 22px; }
.gap.over { background: var(--accent-soft); box-shadow: inset 0 0 0 2px var(--accent); }

.rank {
  display: grid; place-items: center; flex-shrink: 0; width: 30px; height: 30px; border-radius: 50%; border: 0;
  background: var(--accent-soft); color: var(--accent); font: inherit; font-weight: 600; font-size: 14px;
}
.handle { cursor: grab; }
.handle:active { cursor: grabbing; }
.grip { border: 0; background: transparent; color: var(--muted); padding: 4px 2px; border-radius: 8px; display: grid; place-items: center; }

.items { list-style: none; margin: 0; padding: 0; flex: 1; min-width: 0; }
.item { display: flex; align-items: center; gap: 14px; padding: 10px 0; }
.item + .item { border-top: 1px solid var(--line); }
.item.off .min-w-0 { opacity: .45; }

.weight { display: flex; align-items: center; gap: 8px; }
.num { width: 72px; height: 32px; padding: 0 8px; text-align: center; }

</style>
