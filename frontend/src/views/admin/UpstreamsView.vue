<template>
  <header class="mb-8 flex items-end justify-between gap-4">
    <h1 class="title-xl">渠道</h1>
    <div class="flex items-center gap-3">
      <div class="seg" role="group" aria-label="视图">
        <button v-for="v in views" :key="v.id" type="button" :class="{ on: view === v.id }" :aria-pressed="view === v.id" @click="setView(v.id)">{{ v.label }}</button>
      </div>
      <button class="btn" @click="openChannel()">添加渠道</button>
    </div>
  </header>

  <Transition name="fade" mode="out-in">
  <div v-if="!loaded" key="loading" class="loading" aria-hidden="true" />
  <div v-else-if="view === 'list'" key="list" class="glass overflow-x-auto">
    <table class="table">
      <thead>
        <tr><th>名称</th><th>余额</th><th>可用率</th><th class="max-xl:hidden">费率</th><th>状态</th><th></th></tr>
      </thead>
      <tbody>
        <template v-for="c in channels" :key="c.id">
          <tr v-for="(g, i) in c.groups" :key="g.id">
            <td>
              <p class="font-medium">
                {{ i === 0 ? c.name : '' }}<span v-if="i > 0" class="muted pl-3">└</span>
                <span v-if="c.groups.length > 1" class="ml-1">{{ g.name }}</span>
                <span v-if="i === 0" class="chip gray ml-1" :title="`${activeCount(g)} 个模型`">{{ kindLabel[c.kind] }}</span>
              </p>
              <a v-if="i === 0 && c.website" :href="c.website" target="_blank" rel="noopener noreferrer" class="site">{{ siteLabel(c.website) }}</a>
              <p v-else-if="i === 0" class="muted mono text-xs">{{ c.base_url }}</p>
            </td>
            <td v-if="i === 0" class="font-medium">{{ balanceText(c) }}</td>
            <td v-else />
            <td>
              <span class="font-medium" :class="uptimeClass(g.probe.uptime)">{{ g.probe.history.length ? g.probe.uptime.toFixed(1) + '%' : '—' }}</span>
              <span class="muted block text-xs">{{ speedText(g) }}</span>
            </td>
            <td class="muted max-xl:hidden">{{ rateText(g) }}</td>
            <td><span class="chip" :class="g.enabled ? g.status : 'gray'">{{ g.enabled ? statusText[g.status] : '已停用' }}</span></td>
            <td class="text-right">
              <template v-if="i === 0">
                <button class="btn plain sm" @click="openGroup(c)">添加分组</button>
                <button class="btn plain sm" :disabled="busy === `c${c.id}`" @click="refreshChannel(c)">{{ busy === `c${c.id}` ? '刷新中…' : '刷新' }}</button>
                <button class="btn plain sm" @click="openChannel(c)">编辑渠道</button>
                <button class="btn plain sm danger" @click="removeChannel(c)">删除渠道</button>
              </template>
              <button class="btn plain sm" @click="openGroup(c, g)">编辑分组</button>
              <button v-if="c.groups.length > 1" class="btn plain sm danger" @click="removeGroup(c, g)">删除分组</button>
            </td>
          </tr>
        </template>
        <tr v-if="!channels.length"><td colspan="6" class="muted">还没有渠道,点右上角添加</td></tr>
      </tbody>
    </table>
  </div>

  <div v-else key="card" class="grid gap-4">
    <article v-for="c in channels" :key="c.id" class="glass p-6">
      <div class="flex items-start justify-between gap-4">
        <div class="min-w-0">
          <h2 class="title-md truncate">{{ c.name }} <span class="chip gray ml-1">{{ kindLabel[c.kind] }}</span></h2>
          <a v-if="c.website" :href="c.website" target="_blank" rel="noopener noreferrer" class="site truncate">{{ siteLabel(c.website) }}</a>
          <p v-else class="muted mono truncate">{{ c.base_url }}</p>
          <p v-if="c.note" class="note">{{ c.note }}</p>
        </div>
        <div class="shrink-0 text-right">
          <p class="muted text-sm">渠道余额</p>
          <p class="stat mt-1 font-semibold tracking-tight">{{ balanceText(c) }}</p>
          <p class="muted mt-1 text-xs">{{ ago(c.balance_at) }}更新<template v-if="c.groups.length > 1 && !(c.kind === 'newapi' && c.has_account_token)"> · 用「{{ balanceGroupName(c) }}」的密钥查询</template><template v-else-if="c.kind === 'newapi' && c.has_account_token"> · 账号余额</template></p>
        </div>
      </div>
      <p v-if="c.balance_error" class="chip warn mt-3">余额获取失败:{{ c.balance_error }}</p>

      <ul class="mt-6">
        <li v-for="g in c.groups" :key="g.id" class="member py-4">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <p class="min-w-0 font-medium">
              {{ g.name }}
              <span class="muted ml-2 text-sm font-normal">{{ rateText(g) }}</span>
            </p>
            <div class="flex items-center gap-1">
              <span class="chip mr-2" :class="g.enabled ? g.status : 'gray'">{{ g.enabled ? statusText[g.status] : '已停用' }}</span>
              <button class="btn plain sm" :disabled="busy === `g${g.id}`" @click="refreshGroup(g)">{{ busy === `g${g.id}` ? '刷新中…' : '刷新' }}</button>
              <button class="btn plain sm" @click="openGroup(c, g)">编辑</button>
              <button v-if="c.groups.length > 1" class="btn plain sm danger" @click="removeGroup(c, g)">删除</button>
            </div>
          </div>
          <div class="bars mt-3" role="img" :aria-label="`可用率 ${g.probe.uptime.toFixed(1)}%`">
            <span v-for="(ok, i) in slots(g)" :key="i" class="bar" :class="ok === null ? 'empty' : ok ? 'ok' : 'bad'" />
          </div>
          <p class="muted mt-2 flex flex-wrap items-center gap-x-3 text-xs">
            <span class="font-medium" :class="uptimeClass(g.probe.uptime)">{{ g.probe.history.length ? g.probe.uptime.toFixed(1) + '%' : '—' }}</span>
            <span>{{ ago(g.probe.last_at) }}{{ g.probe.mode === 'active' ? '探测' : '请求' }}</span>
            <span v-if="g.probe.ttft_ms !== null">首字 {{ Math.round(g.probe.ttft_ms) }} ms</span>
            <span v-if="g.probe.tps !== null">{{ Math.round(g.probe.tps) }} tok/s</span>
            <span>{{ activeCount(g) }} 个模型</span>
            <span class="chip gray">{{ g.probe.mode === 'active' ? '主动探测' : '被动探测' }}</span>
          </p>
          <template v-if="g.rate_mode !== 'none'">
            <p v-if="g.rate_error" class="chip warn mt-3">费率获取失败:{{ g.rate_error }}</p>
            <ul v-if="singleRate(g) === null && g.rates.length" class="mt-3">
              <li v-for="r in g.rates" :key="r.label + r.start" class="rate flex items-center justify-between py-2 text-sm">
                <span>{{ r.label }} <span class="muted ml-1">{{ r.start === r.end ? '全天' : `${r.start}–${r.end}` }}<span v-if="r.timezone" class="ml-1">{{ r.timezone }}</span></span></span>
                <span class="font-medium">{{ r.multiplier }}×</span>
              </li>
            </ul>
          </template>
        </li>
      </ul>
      <div class="mt-2 flex flex-wrap gap-2">
        <button class="btn ghost sm" @click="openGroup(c)">添加分组</button>
        <button class="btn ghost sm" :disabled="busy === `c${c.id}`" @click="refreshChannel(c)">{{ busy === `c${c.id}` ? '刷新中…' : '刷新' }}</button>
        <button class="btn plain sm" @click="openChannel(c)">编辑渠道</button>
        <button class="btn plain sm danger" @click="removeChannel(c)">删除渠道</button>
      </div>
    </article>
    <div v-if="!channels.length" class="glass p-6"><p class="muted">还没有渠道,点右上角添加</p></div>
  </div>
  </Transition>

  <dialog ref="channelDialog" class="glass modal" @click.self="channelDialog?.close()">
    <form v-if="cform" @submit.prevent="saveChannel">
      <h2 class="title-lg">{{ cform.id ? '编辑渠道' : '添加渠道' }}</h2>
      <div class="mt-6 space-y-4">
        <div>
          <label class="label" for="c-name">名称</label>
          <input id="c-name" v-model="cform.name" class="input" required />
        </div>
        <div>
          <label class="label" for="c-site">官网</label>
          <input id="c-site" v-model="cform.website" class="input" type="url" placeholder="https://" />
        </div>
        <div>
          <label class="label" for="c-kind">类型</label>
          <select id="c-kind" v-model="cform.kind" class="input">
            <option value="sub2api">sub2api</option>
            <option value="newapi">new-api</option>
            <option value="custom">自定义</option>
          </select>
        </div>
        <div>
          <label class="label" for="c-url">地址</label>
          <input id="c-url" v-model="cform.base_url" class="input mono" placeholder="https://" required />
        </div>
        <div v-if="cform.id && cform.groups.length > 1 && !(cform.kind === 'newapi' && (cform.account_token || (cform.has_account_token && !cform.clear_account_token)))">
          <label class="label" for="c-from">余额查询用的分组</label>
          <select id="c-from" v-model="cform.balance_group_id" class="input">
            <option v-for="g in cform.groups" :key="g.id" :value="g.id">{{ g.name }}</option>
          </select>
        </div>
        <div v-if="cform.kind === 'custom'">
          <label class="label" for="c-script">额度脚本(TypeScript)</label>
          <textarea id="c-script" v-model="cform.balance_script" class="input mono script" rows="13" spellcheck="false" @keydown.tab.prevent="indent" />
          <div class="mt-2 flex items-center gap-3">
            <button type="button" class="btn ghost sm" :disabled="testing" @click="testScript">{{ testing ? '运行中…' : '试运行' }}</button>
            <span v-if="test?.ok" class="chip ok">{{ test.unlimited ? '不限额' : '剩余 ' + money(test.remaining ?? 0) }} · {{ test.duration_ms }} ms</span>
          </div>
          <p v-if="test && !test.ok" class="chip bad mt-2" role="alert">{{ test.error }}</p>
          <pre v-if="test?.logs.length" class="logs mono">{{ test.logs.join('\n') }}</pre>
        </div>
        <div v-if="cform.kind === 'newapi'">
          <label class="label" for="c-quota">每美元额度</label>
          <input id="c-quota" v-model.number="cform.quota_per_unit" class="input" type="number" min="1" />
        </div>
        <template v-if="cform.kind === 'newapi'">
          <div>
            <label class="label" for="c-token">账号令牌</label>
            <div class="flex items-center gap-2">
              <input id="c-token" v-model="cform.account_token" class="input mono grow" type="password" autocomplete="off"
                :placeholder="cform.has_account_token && !cform.clear_account_token ? '留空则不修改' : ''" :disabled="cform.clear_account_token" />
              <button v-if="cform.has_account_token" type="button" class="btn ghost sm" @click="cform.clear_account_token = !cform.clear_account_token; cform.account_token = ''">
                {{ cform.clear_account_token ? '撤销清除' : '清除' }}
              </button>
            </div>
          </div>
          <div>
            <label class="label" for="c-uid">用户 ID</label>
            <input id="c-uid" v-model="cform.account_user_id" class="input mono" inputmode="numeric" pattern="[0-9]*" maxlength="12" />
          </div>
        </template>
        <div>
          <label class="label" for="c-note">备注</label>
          <textarea id="c-note" v-model="cform.note" class="input note-input" rows="2" maxlength="500" />
        </div>

        <template v-if="!cform.id">
          <h3 class="title-md pt-2">第一个分组</h3>
          <GroupFields v-model="cform.group" :kind="cform.kind" :base-url="cform.base_url" :group-id="0" id-prefix="cg" />
        </template>
      </div>
      <p v-if="formError" class="chip bad mt-4" role="alert">{{ formError }}</p>
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" class="btn ghost" @click="channelDialog?.close()">取消</button>
        <button class="btn" type="submit" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </form>
  </dialog>

  <dialog ref="groupDialog" class="glass modal" @click.self="groupDialog?.close()">
    <form v-if="gform" @submit.prevent="saveGroup">
      <h2 class="title-lg">{{ gform.id ? '编辑分组' : '添加分组' }}<span class="muted ml-2 text-base font-normal">{{ gform.channelName }}</span></h2>
      <div class="mt-6 space-y-4">
        <GroupFields v-model="gform.fields" :kind="gform.kind" :base-url="gform.baseUrl" :group-id="gform.id ?? 0" id-prefix="g" />
      </div>
      <p v-if="formError" class="chip bad mt-4" role="alert">{{ formError }}</p>
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" class="btn ghost" @click="groupDialog?.close()">取消</button>
        <button class="btn" type="submit" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </form>
  </dialog>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { money, request } from '../../api/client'
import { ago } from '../../api/format'
import { confirmAction } from '../../composables/confirm'
import GroupFields from '../../components/GroupFields.vue'
import type { GroupForm } from '../../components/GroupFields.vue'
import type { Channel, Group, ScriptTest } from '../../api/types'

interface ChannelForm {
  id?: number; name: string; kind: Channel['kind']; base_url: string; website: string; note: string
  quota_per_unit: number; balance_script: string; balance_group_id: number | null
  account_token: string; account_user_id: string; has_account_token: boolean; clear_account_token: boolean
  groups: Group[]; group: GroupForm
}
interface GroupDialog { id?: number; channelId: number; channelName: string; kind: Channel['kind']; baseUrl: string; fields: GroupForm }

const channels = ref<Channel[]>([])

// 视图偏好保存在本地,下次打开沿用
const views = [{ id: 'card', label: '卡片' }, { id: 'list', label: '列表' }] as const
type View = (typeof views)[number]['id']
const VIEW_KEY = 'lumen.upstreamView'
const view = ref<View>(localStorage.getItem(VIEW_KEY) === 'list' ? 'list' : 'card')
function setView(v: View) {
  view.value = v
  localStorage.setItem(VIEW_KEY, v)
}

const busy = ref('')
const channelDialog = ref<HTMLDialogElement>()
const groupDialog = ref<HTMLDialogElement>()
const cform = ref<ChannelForm | null>(null)
const gform = ref<GroupDialog | null>(null)
const formError = ref('')
const saving = ref(false)
const test = ref<ScriptTest | null>(null)
const testing = ref(false)

const SCRIPT_TEMPLATE = `// 返回当前密钥的剩余额度,单位美元;不限额时返回 { unlimited: true }
// 可用 fetch(同步完成,支持 await)和 console.log
export default async function ({ baseUrl, apiKey }: { baseUrl: string; apiKey: string }) {
  const res = await fetch(\`\${baseUrl}/api/usage\`, {
    headers: { Authorization: \`Bearer \${apiKey}\` },
  })
  const data = await res.json()
  return { remaining: Number(data.balance) }
}
`

// sub2api 和 new-api 能自动读取分组倍率,新建分组默认用它;自定义上游没有倍率来源
const emptyGroup = (kind: Channel['kind'] = 'sub2api'): GroupForm => ({
  name: '默认', api_key: '', rate_mode: kind === 'custom' ? 'none' : 'auto', rates: [], flat_multiplier: 1, disabled_models: [], active_probe: true, probe_model: '', models: [], model_map: [],
})

// 切换类型后,不支持的费率模式回退为不分时;换到支持自动读取的类型时,默认的不分时改回自动
watch(() => cform.value?.kind, (kind) => {
  if (!cform.value) return
  const g = cform.value.group
  if (kind === 'custom' && g.rate_mode === 'auto') g.rate_mode = 'none'
  else if (kind !== 'custom' && g.rate_mode === 'none' && g.flat_multiplier === 1 && !cform.value.id) g.rate_mode = 'auto'
  if (kind === 'custom' && !cform.value.balance_script.trim()) cform.value.balance_script = SCRIPT_TEMPLATE
})

const statusText = { ok: '正常', warn: '余额偏低', bad: '不可用' }
// 链接上只显示域名和路径,去掉协议与末尾斜杠
const siteLabel = (url: string) => url.replace(/^https?:\/\//, '').replace(/\/$/, '')
// 只有一个全天时段时,倍率直接显示在这里,和"不分时"一样;有多个时段才需要展开明细
const singleRate = (g: Group) => (g.rates.length === 1 && g.rates[0].start === g.rates[0].end ? g.rates[0].multiplier : null)
const rateText = (g: Group) => {
  if (g.rate_mode === 'none') return `不分时 · ${g.flat_multiplier}×`
  const mode = g.rate_mode === 'auto' ? '自动' : '手动'
  const single = singleRate(g)
  if (single !== null) return `${mode} · ${single}×`
  return g.rates.length ? `${mode} · ${g.rates.length} 段` : mode
}
const kindLabel = { sub2api: 'sub2api', newapi: 'new-api', custom: '自定义' }
const balanceText = (c: Channel) => (c.balance_unlimited ? '不限额' : c.balance === null ? '—' : money(c.balance))
const balanceGroupName = (c: Channel) => c.groups.find((g) => g.id === c.balance_group_id)?.name ?? '—'

const loaded = ref(false)
const load = async () => (channels.value = await request<Channel[]>('/api/admin/channels'))
const uptimeClass = (v: number) => (v >= 99 ? 'text-ok' : v >= 90 ? 'text-warn' : 'text-bad')
// 固定 48 格,记录不足时左侧留空,最新的探测在最右
const slots = (g: Group) => [...Array<null>(Math.max(0, 48 - g.probe.history.length)).fill(null), ...g.probe.history.slice(-48)]
// 活动模型数:探测到的模型去掉被取消勾选的
const activeCount = (g: Group) => g.models.filter((m) => !g.disabled_models.includes(m)).length
const speedText = (g: Group) =>
  [g.probe.ttft_ms !== null && `首字 ${Math.round(g.probe.ttft_ms)} ms`, g.probe.tps !== null && `${Math.round(g.probe.tps)} tok/s`].filter(Boolean).join(' · ') || (g.probe.latency_ms ? `${g.probe.latency_ms} ms` : '')

// 脚本编辑框里按 Tab 插入两个空格,而不是切换焦点
function indent(e: KeyboardEvent) {
  const el = e.target as HTMLTextAreaElement
  const { selectionStart: a, selectionEnd: b } = el
  el.setRangeText('  ', a, b, 'end')
  el.dispatchEvent(new Event('input'))
}

async function testScript() {
  if (!cform.value) return
  testing.value = true
  const c = cform.value
  const first = c.id ? c.groups.find((g) => g.id === c.balance_group_id) : undefined
  try {
    test.value = await request<ScriptTest>('/api/admin/channels/test-script', {
      method: 'POST',
      body: { group_id: first?.id ?? 0, base_url: c.base_url, api_key: c.id ? '' : c.group.api_key, balance_script: c.balance_script },
    })
  } catch (e) {
    test.value = { ok: false, error: (e as Error).message, logs: [], duration_ms: 0 }
  } finally {
    testing.value = false
  }
}

function openChannel(c?: Channel) {
  formError.value = ''
  test.value = null
  cform.value = c
    ? { id: c.id, name: c.name, kind: c.kind, base_url: c.base_url, website: c.website, note: c.note, quota_per_unit: c.quota_per_unit,
        balance_script: c.balance_script, balance_group_id: c.balance_group_id, groups: c.groups, group: emptyGroup(c.kind),
        account_token: '', account_user_id: c.account_user_id, has_account_token: c.has_account_token, clear_account_token: false }
    : { name: '', kind: 'sub2api', base_url: '', website: '', note: '', quota_per_unit: 500000, balance_script: '', balance_group_id: null, groups: [], group: emptyGroup(),
        account_token: '', account_user_id: '', has_account_token: false, clear_account_token: false }
  channelDialog.value?.showModal()
}

function openGroup(c: Channel, g?: Group) {
  formError.value = ''
  gform.value = {
    id: g?.id, channelId: c.id, channelName: c.name, kind: c.kind, baseUrl: c.base_url,
    fields: g
      ? { name: g.name, api_key: '', rate_mode: g.rate_mode, rates: g.rates.map((r) => ({ ...r })), flat_multiplier: g.flat_multiplier,
          disabled_models: [...g.disabled_models], active_probe: g.active_probe, probe_model: g.probe_model, models: [...g.models],
          model_map: Object.entries(g.model_map).map(([alias, target]) => ({ alias, target })) }
      : { ...emptyGroup(c.kind), name: `分组 ${c.groups.length + 1}` },
  }
  groupDialog.value?.showModal()
}

const groupBody = (f: GroupForm) => ({
  name: f.name, api_key: f.api_key, rate_mode: f.rate_mode, rates: f.rates, flat_multiplier: f.flat_multiplier,
  disabled_models: f.disabled_models, active_probe: f.active_probe, probe_model: f.probe_model,
  model_map: Object.fromEntries(f.model_map.filter((r) => r.alias.trim() && r.target.trim()).map((r) => [r.alias.trim(), r.target.trim()])),
})

async function saveChannel() {
  if (!cform.value) return
  saving.value = true
  formError.value = ''
  const { id, group, groups: _groups, has_account_token: _has, ...rest } = cform.value
  try {
    if (id) await request(`/api/admin/channels/${id}`, { method: 'PUT', body: rest })
    else await request('/api/admin/channels', { method: 'POST', body: { ...rest, group: groupBody(group) } })
    channelDialog.value?.close()
    await load()
  } catch (e) {
    formError.value = (e as Error).message
  } finally {
    saving.value = false
  }
}

async function saveGroup() {
  if (!gform.value) return
  saving.value = true
  formError.value = ''
  const { id, channelId, fields } = gform.value
  try {
    if (id) await request(`/api/admin/groups/${id}`, { method: 'PUT', body: groupBody(fields) })
    else await request(`/api/admin/channels/${channelId}/groups`, { method: 'POST', body: groupBody(fields) })
    groupDialog.value?.close()
    await load()
  } catch (e) {
    formError.value = (e as Error).message
  } finally {
    saving.value = false
  }
}

async function refreshChannel(c: Channel) {
  busy.value = `c${c.id}`
  try {
    await request(`/api/admin/channels/${c.id}/refresh`, { method: 'POST' })
    await load()
  } finally {
    busy.value = ''
  }
}

async function refreshGroup(g: Group) {
  busy.value = `g${g.id}`
  try {
    await request(`/api/admin/groups/${g.id}/refresh`, { method: 'POST' })
    await load()
  } finally {
    busy.value = ''
  }
}

async function removeChannel(c: Channel) {
  const ok = await confirmAction({
    title: `删除渠道「${c.name}」?`,
    message: `它下面的 ${c.groups.length} 个分组和探测记录会一并删除,历史用量日志保留。`,
    confirmText: '删除', danger: true,
  })
  if (!ok) return
  await request(`/api/admin/channels/${c.id}`, { method: 'DELETE' })
  await load()
}

async function removeGroup(c: Channel, g: Group) {
  const note = c.balance_group_id === g.id ? '它是余额查询用的分组,删除后改用渠道里编号最小的分组。' : ''
  const ok = await confirmAction({ title: `删除分组「${g.name}」?`, message: '它的探测记录会一并删除,历史用量日志保留。' + note, confirmText: '删除', danger: true })
  if (!ok) return
  await request(`/api/admin/groups/${g.id}`, { method: 'DELETE' })
  await load()
}

onMounted(async () => {
  await load()
  loaded.value = true
})
</script>

<style scoped>
.stat { font-size: 32px; line-height: 1.2; }
.seg { display: inline-flex; padding: 3px; border-radius: 999px; background: var(--line); }
.seg button { border: 0; background: transparent; color: var(--muted); font: inherit; font-size: 13px; font-weight: 500; height: 30px; padding: 0 16px; border-radius: 999px; cursor: pointer; transition: background .15s ease, color .15s ease; }
.seg button.on { background: var(--surface-solid); color: var(--text); box-shadow: 0 1px 3px rgba(0, 0, 0, 0.15); }
.loading { min-height: 240px; }
.site { display: block; color: var(--accent); text-decoration: none; }
.site:hover { text-decoration: underline; }
.note { margin: 6px 0 0; color: var(--muted); font-size: 13px; white-space: pre-wrap; display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.note-input { height: auto; padding: 10px 14px; resize: vertical; }
.rate + .rate, .member + .member { border-top: 1px solid var(--line); }
.bars { display: grid; grid-template-columns: repeat(48, 1fr); gap: 3px; height: 24px; }
.bar { border-radius: 3px; }
.bar.ok { background: var(--ok); opacity: .75; }
.bar.bad { background: var(--bad); }
.bar.empty { background: var(--line); }
.text-ok { color: var(--ok); }
.text-warn { color: var(--warn); }
.text-bad { color: var(--bad); }
.danger { color: var(--bad); }
.script { height: auto; padding: 12px 14px; line-height: 1.5; resize: vertical; white-space: pre; overflow: auto; }
.logs { margin: 8px 0 0; padding: 10px 12px; border-radius: 12px; background: var(--accent-soft); white-space: pre-wrap; max-height: 140px; overflow: auto; }
</style>
