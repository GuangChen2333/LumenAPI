<template>
  <header class="mb-8 flex items-end justify-between gap-4">
    <h1 class="title-xl">插件</h1>
    <div class="flex items-center gap-2">
      <button class="btn ghost" type="button" @click="importInput?.click()">导入 .lumen.ts</button>
      <button class="btn" @click="openForm()">添加插件</button>
    </div>
    <input ref="importInput" type="file" accept=".ts" class="sr-only" tabindex="-1" aria-label="导入 .lumen.ts 文件" @change="onImport" />
  </header>
  <p v-if="importError" class="chip bad mb-4" role="alert">{{ importError }}</p>

  <Transition name="fade">
  <div v-if="loaded" class="glass overflow-x-auto">
    <table class="table">
      <thead><tr><th class="w-10"></th><th>名称</th><th>钩子</th><th class="max-xl:hidden">范围</th><th class="max-xl:hidden">调用</th><th>状态</th><th></th></tr></thead>
      <tbody>
        <tr v-for="(p, i) in plugins" :key="p.id">
          <td>
            <button class="btn plain sm" :disabled="i === 0" aria-label="上移" @click="move(i, -1)">↑</button>
            <button class="btn plain sm" :disabled="i === plugins.length - 1" aria-label="下移" @click="move(i, 1)">↓</button>
          </td>
          <td>
            <p class="font-medium">{{ p.name || '未命名' }}</p>
            <p v-if="p.note" class="muted text-xs">{{ p.note }}</p>
          </td>
          <td><span v-for="h in p.hooks" :key="h" class="chip gray mr-1">{{ h }}</span></td>
          <td class="muted max-xl:hidden">{{ scopeText(p) }}</td>
          <td class="muted max-xl:hidden">{{ statsText(p) }}</td>
          <td>
            <span v-if="p.error" class="chip bad" :title="p.error">装载失败</span>
            <span v-else class="chip" :class="p.enabled ? 'ok' : 'gray'">{{ p.enabled ? '已启用' : '已停用' }}</span>
          </td>
          <td class="text-right">
            <button v-if="hasValueFields(p.config_form)" class="btn plain sm" :disabled="!!p.error" @click="openConfig(p)">配置</button>
            <button class="btn plain sm" @click="toggle(p)">{{ p.enabled ? '停用' : '启用' }}</button>
            <button class="btn plain sm" @click="openForm(p)">编辑</button>
            <button class="btn plain sm danger" @click="remove(p)">删除</button>
          </td>
        </tr>
        <tr v-if="!plugins.length"><td colspan="7" class="muted">还没有插件</td></tr>
      </tbody>
    </table>
  </div>
  </Transition>

  <dialog ref="dialog" class="glass modal wide" @click.self="dialog?.close()">
    <form v-if="form" @submit.prevent="save">
      <h2 class="title-lg">{{ form.id ? '编辑插件' : '添加插件' }}</h2>
      <div class="mt-6 space-y-4">
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="label" for="pl-name">名称</label>
            <input id="pl-name" v-model="form.name" class="input" required />
          </div>
          <div>
            <label class="label" for="pl-note">备注</label>
            <input id="pl-note" v-model="form.note" class="input" maxlength="500" />
          </div>
        </div>
        <div>
          <div class="flex items-center justify-between">
            <label class="label" for="pl-src" style="margin: 0">代码(TypeScript)</label>
            <span>
              <button type="button" class="btn plain sm" @click="uploadInput?.click()">上传 .lumen.ts</button>
              <button type="button" class="btn plain sm" @click="download">下载</button>
            </span>
          </div>
          <input ref="uploadInput" type="file" accept=".ts" class="sr-only" tabindex="-1" aria-label="上传 .lumen.ts 文件" @change="onUpload" />
          <textarea id="pl-src" v-model="form.source" class="input mono script mt-1.5" :class="{ dragging }" rows="16" spellcheck="false" required
                    @keydown.tab.prevent="indent" @dragover.prevent="dragging = true" @dragleave="dragging = false" @drop.prevent="onDrop" />
          <p v-if="fileError" class="chip bad mt-2" role="alert">{{ fileError }}</p>
          <p v-else class="muted mt-1.5 text-xs">可以把 .lumen.ts 文件拖进来,或点"上传"。</p>
        </div>

        <details class="scope">
          <summary class="label" style="cursor: pointer">作用范围<span class="muted font-normal">(不选表示不限)</span></summary>
          <div class="mt-2 space-y-3">
            <p class="muted text-xs">选了多项时,请求要同时满足每一项;同一项里选了多个,满足其中一个即可。什么都不选,对所有请求生效。</p>
            <div>
              <span class="label">密钥</span>
              <div class="chips">
                <label v-for="k in keys" :key="k.id" class="check-row"><input v-model="form.match.keys" type="checkbox" class="check" :value="k.id" /><span>{{ k.name }}</span></label>
                <span v-if="!keys.length" class="muted text-xs">还没有密钥</span>
              </div>
            </div>
            <div>
              <span class="label">分组</span>
              <p class="muted mb-2 text-xs">请求转发到所选分组之一时才运行。与密钥同时选时,表示用这把密钥、并且转发到这个分组。auth、request、route、models 钩子运行时还没选出分组,不能按分组限定。</p>
              <div class="space-y-1.5">
                <div v-for="c in channels" :key="c.id" class="flex flex-wrap items-baseline gap-x-4 gap-y-1">
                  <span class="muted text-xs">{{ c.name }}</span>
                  <label v-for="g in c.groups" :key="g.id" class="check-row"><input v-model="form.match.groups" type="checkbox" class="check" :value="g.id" /><span>{{ g.name }}</span></label>
                </div>
                <span v-if="!channels.length" class="muted text-xs">还没有渠道</span>
              </div>
            </div>
            <div>
              <label class="label" for="pl-models">模型(逗号分隔,支持 * 通配)</label>
              <input id="pl-models" v-model="modelsText" class="input mono" placeholder="claude-*, gpt-5*" />
            </div>
            <div>
              <span class="label">协议</span>
              <div class="chips">
                <label v-for="p in protocols" :key="p.id" class="check-row"><input v-model="form.match.protocols" type="checkbox" class="check" :value="p.id" /><span>{{ p.label }}</span></label>
              </div>
            </div>
          </div>
        </details>

        <details class="scope">
          <summary class="label" style="cursor: pointer">试运行<span class="muted font-normal">(不访问上游)</span></summary>
          <div class="mt-2 space-y-3">
            <div class="grid grid-cols-2 gap-3">
              <div>
                <label class="label" for="dr-proto">客户端协议</label>
                <select id="dr-proto" v-model="dry.protocol" class="input" @change="dry.body = sample(dry.protocol)">
                  <option v-for="p in protocols" :key="p.id" :value="p.id">{{ p.label }}</option>
                </select>
              </div>
              <label class="check-row self-end pb-3"><input v-model="dry.stream" type="checkbox" class="check" /><span>流式</span></label>
            </div>
            <div>
              <label class="label" for="dr-body">示例请求(JSON)</label>
              <textarea id="dr-body" v-model="dry.body" class="input mono script" rows="8" spellcheck="false" />
            </div>
            <div>
              <label class="label" for="dr-sample">回复样本(填写后试运行 completion 与 prefix)</label>
              <textarea id="dr-sample" v-model="dry.sample" class="input note-input" rows="3" />
            </div>
            <div v-if="dry.sample.trim()" class="w-40">
              <label class="label" for="dr-retries">已重新生成的次数</label>
              <select id="dr-retries" v-model.number="dry.retries" class="input">
                <option v-for="n in [0, 1, 2]" :key="n" :value="n">{{ n }}</option>
              </select>
            </div>
            <button type="button" class="btn ghost sm" :disabled="dry.busy" @click="runDry">{{ dry.busy ? '运行中…' : '运行这份代码' }}</button>
            <p v-if="dry.error" class="chip bad" role="alert">{{ dry.error }}</p>
            <div v-if="dry.result" class="space-y-2">
              <p v-if="dry.result.halt" class="chip" :class="dry.result.halt.kind === 'reject' ? 'bad' : 'warn'">
                {{ dry.result.halt.kind === 'reject' ? `拒绝 ${dry.result.halt.status}:${dry.result.halt.message}` : `直接作答:${dry.result.halt.text}` }}
              </p>
              <p v-if="Object.keys(dry.result.injected_tools).length" class="muted text-xs">注入的工具:{{ Object.keys(dry.result.injected_tools).join('、') }}</p>
              <div v-for="(s, i) in dry.result.steps" :key="i" class="step">
                <p class="text-sm"><span class="chip gray">{{ s.hook }}</span> <span class="muted">{{ s.took_ms.toFixed(1) }} ms</span> <span v-if="s.error" class="chip bad">{{ s.error }}</span></p>
                <pre v-if="s.logs?.length" class="logs mono">{{ s.logs.join('\n') }}</pre>
              </div>
              <p v-if="!dry.result.steps.length" class="muted text-sm">没有钩子被调用(检查作用范围,或代码里没有对应的钩子)。</p>
              <div v-if="dry.result.output" class="space-y-2">
                <p v-if="dry.result.output.retry" class="chip warn">重新生成:{{ dry.result.output.retry.reason }}</p>
                <p v-else class="chip ok">放行</p>
                <p v-if="dry.result.output.trigger" class="muted text-xs">prefix 看到 {{ [...dry.result.output.window ?? ''].length }} 个字,判定原因:{{ dry.result.output.trigger }}</p>
                <p v-if="dry.result.output.retry?.user_suffix" class="muted text-xs">追加到用户消息:{{ dry.result.output.retry.user_suffix }}</p>
                <p v-if="dry.result.output.retry?.system_tail" class="muted text-xs">追加到系统提示:{{ dry.result.output.retry.system_tail }}</p>
                <details v-if="dry.result.output.retry">
                  <summary class="muted cursor-pointer text-sm">重发的请求</summary>
                  <pre class="logs mono">{{ pretty(dry.result.output.resend_body) }}</pre>
                </details>
                <details v-else-if="dry.result.output.text !== dry.sample">
                  <summary class="muted cursor-pointer text-sm">改写后的回复</summary>
                  <pre class="logs mono">{{ dry.result.output.text }}</pre>
                </details>
              </div>
              <details open>
                <summary class="muted cursor-pointer text-sm">处理后的请求</summary>
                <pre class="logs mono">{{ pretty(dry.result.body) }}</pre>
              </details>
            </div>
          </div>
        </details>

        <details v-if="form.id" class="scope" @toggle="onLogsToggle">
          <summary class="label" style="cursor: pointer">日志与存储</summary>
          <div class="mt-2 space-y-3">
            <div>
              <div class="flex items-center justify-between">
                <span class="label" style="margin: 0">运行日志</span>
                <span><button type="button" class="btn plain sm" @click="loadLogs">刷新</button><button type="button" class="btn plain sm danger" @click="clearLogs">清空</button></span>
              </div>
              <pre class="logs mono">{{ logs.length ? logs.map((l) => `${time(l.created_at)} [${l.hook}] ${l.level === 'error' ? '错误: ' : ''}${l.message}`).join('\n') : '暂无日志' }}</pre>
            </div>
            <div v-if="current?.permissions.includes('kv')">
              <div class="flex items-center justify-between">
                <span class="label" style="margin: 0">键值存储</span>
                <button type="button" class="btn plain sm danger" @click="clearKV">清空</button>
              </div>
              <pre class="logs mono">{{ pretty(kv) }}</pre>
            </div>
            <div v-if="current && Object.keys(current.stats).length">
              <span class="label">调用统计(自进程启动)</span>
              <p v-for="(s, h) in current.stats" :key="h" class="muted text-xs mono">{{ h }}:{{ s.calls }} 次,平均 {{ s.avg_ms.toFixed(1) }} ms<template v-if="s.errors">,{{ s.errors }} 次出错</template></p>
            </div>
          </div>
        </details>

        <label class="check-row"><input v-model="form.enabled" type="checkbox" class="check" /><span>启用</span></label>
      </div>
      <p v-if="formError" class="chip bad mt-4" role="alert">{{ formError }}</p>
      <div class="mt-7 flex justify-end gap-2">
        <button type="button" class="btn ghost" @click="dialog?.close()">取消</button>
        <button class="btn" type="submit" :disabled="saving">{{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </form>
  </dialog>

  <dialog ref="cfgDialog" class="glass modal wide" @click.self="cfgDialog?.close()">
    <form v-if="cfg.plugin" @submit.prevent="saveConfig">
      <h2 class="title-lg">{{ cfg.plugin.name || '未命名' }}<span class="muted ml-2 text-base font-normal">配置</span></h2>
      <div class="mt-6">
        <PluginConfigForm :fields="cfg.plugin.config_form" :values="cfg.values" :keys="keys" :channels="channels" id-prefix="cfg" />
      </div>
      <p v-if="cfg.error" class="chip bad mt-4" role="alert">{{ cfg.error }}</p>
      <div class="mt-7 flex justify-end gap-2">
        <button type="button" class="btn ghost" @click="cfgDialog?.close()">取消</button>
        <button class="btn" type="submit" :disabled="cfg.busy">{{ cfg.busy ? '保存中…' : '保存' }}</button>
      </div>
    </form>
  </dialog>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { request } from '../../api/client'
import type { ApiKey, Channel, DryRun, Plugin, PluginLog, Protocol } from '../../api/types'
import PluginConfigForm from '../../components/PluginConfigForm.vue'
import { confirmAction } from '../../composables/confirm'
import { fillDefaults, hasValueFields, prune } from '../../composables/pluginConfig'
import type { Values } from '../../composables/pluginConfig'

interface Form {
  id?: number; name: string; note: string; source: string; enabled: boolean
  match: { keys: number[]; models: string[]; protocols: Protocol[]; groups: number[] }
}

const protocols: { id: Protocol; label: string }[] = [
  { id: 'openai-chat', label: 'Chat' }, { id: 'responses', label: 'Responses' }, { id: 'anthropic', label: 'Anthropic' }, { id: 'gemini', label: 'Gemini' },
]

const TEMPLATE = `// 钩子:auth request route prompt upstream_request upstream_error response prefix completion
//       stream_chunk delta tool usage finish models event tick
export const meta = {
  config: {
    rule: { type: 'string', label: '追加到系统提示的内容', multiline: true, default: '回答要简洁。' },
  },
}

export default {
  prompt(ctx) {
    return {
      system: { append: ctx.config.rule },
    }
  },
}
`

const plugins = ref<Plugin[]>([])
const keys = ref<ApiKey[]>([])
const channels = ref<Channel[]>([])
const loaded = ref(false)
const dialog = ref<HTMLDialogElement>()
const cfgDialog = ref<HTMLDialogElement>()
const cfg = reactive({ plugin: null as Plugin | null, values: {} as Values, error: '', busy: false })
const form = ref<Form | null>(null)
const modelsText = ref('')
const formError = ref('')
const saving = ref(false)
const logs = ref<PluginLog[]>([])
const kv = ref<Record<string, unknown>>({})

const current = computed(() => (form.value?.id ? plugins.value.find((p) => p.id === form.value!.id) : undefined))

const importInput = ref<HTMLInputElement>()
const uploadInput = ref<HTMLInputElement>()
const importError = ref('')
const fileError = ref('')
const dragging = ref(false)

const SUFFIX = '.lumen.ts'
const MAX_BYTES = 64 << 10

// 读取一个 .lumen.ts 文件,返回插件名(去掉后缀的文件名)和源码
async function readPluginFile(file: File): Promise<{ name: string; source: string }> {
  if (!file.name.toLowerCase().endsWith(SUFFIX)) throw new Error(`只支持 ${SUFFIX} 文件`)
  if (file.size > MAX_BYTES) throw new Error(`文件不能超过 ${MAX_BYTES >> 10} KB`)
  const source = await file.text()
  if (!source.trim()) throw new Error('文件是空的')
  return { name: file.name.slice(0, -SUFFIX.length), source }
}

// 导入:打开一个已填好代码的新插件表单,确认后再保存
async function onImport(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  importError.value = ''
  try {
    const { name, source } = await readPluginFile(file)
    openForm()
    form.value!.name = name
    form.value!.source = source
  } catch (err) {
    importError.value = (err as Error).message
  }
}

async function loadFile(file: File | undefined) {
  if (!file || !form.value) return
  fileError.value = ''
  try {
    const { name, source } = await readPluginFile(file)
    form.value.source = source
    if (!form.value.name.trim()) form.value.name = name
  } catch (err) {
    fileError.value = (err as Error).message
  }
}

async function onUpload(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  await loadFile(file)
}

async function onDrop(e: DragEvent) {
  dragging.value = false
  await loadFile(e.dataTransfer?.files?.[0])
}

function download() {
  if (!form.value) return
  const base = (form.value.name.trim() || 'plugin').replace(/[\\/:*?"<>|\s]+/g, '-')
  const url = URL.createObjectURL(new Blob([form.value.source], { type: 'text/plain;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = base + SUFFIX
  a.click()
  URL.revokeObjectURL(url)
}

const dry = reactive({ protocol: 'openai-chat' as Protocol, stream: false, body: '', sample: '', retries: 0, busy: false, error: '', result: null as DryRun | null })

function sample(p: Protocol): string {
  const bodies: Record<Protocol, unknown> = {
    'openai-chat': { model: 'gpt-5', messages: [{ role: 'system', content: '你是助手。' }, { role: 'user', content: '你好' }] },
    responses: { model: 'gpt-5', instructions: '你是助手。', input: '你好' },
    anthropic: { model: 'claude-sonnet-5-5', max_tokens: 1024, system: '你是助手。', messages: [{ role: 'user', content: '你好' }] },
    gemini: { model: 'gemini-2.5-pro', systemInstruction: { parts: [{ text: '你是助手。' }] }, contents: [{ role: 'user', parts: [{ text: '你好' }] }] },
  }
  return JSON.stringify(bodies[p], null, 2)
}

const pretty = (v: unknown) => JSON.stringify(v, null, 2)
const time = (iso: string) => new Date(iso).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })

function scopeText(p: Plugin): string {
  const parts: string[] = []
  if (p.match.keys.length) parts.push(`${p.match.keys.length} 个密钥`)
  if (p.match.groups.length) parts.push(`${p.match.groups.length} 个分组`)
  if (p.match.models.length) parts.push(p.match.models.join('、'))
  if (p.match.protocols.length) parts.push(p.match.protocols.length + ' 种协议')
  return parts.join(' · ') || '全部请求'
}

function statsText(p: Plugin): string {
  const all = Object.values(p.stats)
  const calls = all.reduce((n, s) => n + s.calls, 0)
  const errors = all.reduce((n, s) => n + s.errors, 0)
  return calls ? `${calls} 次${errors ? `,${errors} 次出错` : ''}` : '—'
}

const load = async () => {
  ;[plugins.value, keys.value, channels.value] = await Promise.all([
    request<Plugin[]>('/api/admin/plugins'), request<ApiKey[]>('/api/keys'), request<Channel[]>('/api/admin/channels'),
  ])
}

// 配置页:插件用 meta.config 声明字段,这里统一渲染;保存时服务端按声明校验
function openConfig(p: Plugin) {
  cfg.plugin = p
  cfg.values = fillDefaults(p.config_form, p.config)
  cfg.error = ''
  cfgDialog.value?.showModal()
}

async function saveConfig() {
  if (!cfg.plugin) return
  cfg.busy = true
  cfg.error = ''
  try {
    await request(`/api/admin/plugins/${cfg.plugin.id}/config`, { method: 'PUT', body: { config: prune(cfg.plugin.config_form, cfg.values) } })
    cfgDialog.value?.close()
    await load()
  } catch (e) {
    cfg.error = (e as Error).message
  } finally {
    cfg.busy = false
  }
}

function openForm(p?: Plugin) {
  formError.value = ''
  fileError.value = ''
  dry.error = ''
  dry.result = null
  dry.protocol = 'openai-chat'
  dry.stream = false
  dry.body = sample('openai-chat')
  dry.sample = ''
  dry.retries = 0
  logs.value = []
  kv.value = {}
  form.value = p
    ? { id: p.id, name: p.name, note: p.note, source: p.source, enabled: p.enabled, match: { keys: [...p.match.keys], models: [...p.match.models], protocols: [...p.match.protocols], groups: [...p.match.groups] } }
    : { name: '', note: '', source: TEMPLATE, enabled: true, match: { keys: [], models: [], protocols: [], groups: [] } }
  modelsText.value = form.value.match.models.join(', ')
  dialog.value?.showModal()
}

function indent(e: KeyboardEvent) {
  const el = e.target as HTMLTextAreaElement
  const { selectionStart: s, selectionEnd: end } = el
  el.setRangeText('  ', s, end, 'end')
  el.dispatchEvent(new Event('input'))
}

function payload() {
  const f = form.value!
  // 不带 config:配置在配置页里改,服务端保留已保存的
  return { name: f.name, note: f.note, source: f.source, enabled: f.enabled, match: { ...f.match, models: modelsText.value.split(/[,\s]+/).filter(Boolean) } }
}

async function save() {
  if (!form.value) return
  saving.value = true
  formError.value = ''
  try {
    const id = form.value.id
    const saved = await request<Plugin>(id ? `/api/admin/plugins/${id}` : '/api/admin/plugins', { method: id ? 'PUT' : 'POST', body: payload() })
    await load()
    dialog.value?.close()
    // 新建后马上打开配置页,让管理员接着填
    const fresh = plugins.value.find((p) => p.id === saved.id)
    if (!id && fresh && hasValueFields(fresh.config_form)) openConfig(fresh)
  } catch (e) {
    formError.value = (e as Error).message
  } finally {
    saving.value = false
  }
}

async function toggle(p: Plugin) {
  await request(`/api/admin/plugins/${p.id}`, { method: 'PUT', body: { name: p.name, note: p.note, source: p.source, enabled: !p.enabled, match: p.match } })
  await load()
}

async function move(i: number, d: number) {
  const ids = plugins.value.map((p) => p.id)
  ;[ids[i], ids[i + d]] = [ids[i + d], ids[i]]
  plugins.value = await request<Plugin[]>('/api/admin/plugins/order', { method: 'PUT', body: { ids } })
}

async function remove(p: Plugin) {
  const ok = await confirmAction({ title: `删除插件「${p.name}」?`, message: '它的日志和键值存储会一并删除。', confirmText: '删除', danger: true })
  if (!ok) return
  await request(`/api/admin/plugins/${p.id}`, { method: 'DELETE' })
  await load()
}

async function runDry() {
  dry.busy = true
  dry.error = ''
  try {
    const f = payload()
    const body: Record<string, unknown> = { source: f.source, config: current.value?.config ?? {}, match: f.match, protocol: dry.protocol, stream: dry.stream, body: JSON.parse(dry.body) }
    if (dry.sample.trim()) {
      // 填了回复样本就一并试运行输出类钩子;流式样本才有 prefix,completion 在流式下只观察
      body.hooks = dry.stream ? ['request', 'prompt', 'prefix', 'completion'] : ['request', 'prompt', 'completion']
      body.sample = { text: dry.sample, stream: dry.stream, retries: dry.retries }
    }
    dry.result = await request<DryRun>('/api/admin/plugins/test', { method: 'POST', body })
  } catch (e) {
    dry.result = null
    dry.error = e instanceof SyntaxError ? '示例请求不是有效的 JSON' : (e as Error).message
  } finally {
    dry.busy = false
  }
}

async function loadLogs() {
  if (!form.value?.id) return
  const id = form.value.id
  ;[logs.value, kv.value] = await Promise.all([request<PluginLog[]>(`/api/admin/plugins/${id}/logs`), request<Record<string, unknown>>(`/api/admin/plugins/${id}/kv`)])
  plugins.value = await request<Plugin[]>('/api/admin/plugins')
}
const onLogsToggle = (e: Event) => {
  if ((e.target as HTMLDetailsElement).open) loadLogs()
}
async function clearLogs() {
  await request(`/api/admin/plugins/${form.value!.id}/logs`, { method: 'DELETE' })
  await loadLogs()
}
async function clearKV() {
  const ok = await confirmAction({ title: '清空这个插件的键值存储?', confirmText: '清空', danger: true })
  if (!ok) return
  await request(`/api/admin/plugins/${form.value!.id}/kv`, { method: 'DELETE' })
  await loadLogs()
}

onMounted(async () => {
  await load()
  loaded.value = true
})
</script>

<style scoped>
.wide { width: min(760px, calc(100vw - 32px)); }
.script { height: auto; padding: 12px 14px; line-height: 1.5; resize: vertical; white-space: pre; overflow: auto; }
.note-input { height: auto; padding: 10px 14px; resize: vertical; }
.logs { margin: 8px 0 0; padding: 10px 12px; border-radius: 12px; background: var(--accent-soft); white-space: pre-wrap; max-height: 220px; overflow: auto; }
.chips { display: flex; flex-wrap: wrap; gap: 6px 16px; }
.check-row { display: flex; align-items: center; gap: 8px; font-size: 14px; cursor: pointer; }
.scope { border-top: 1px solid var(--line); padding-top: 14px; }
.step + .step { margin-top: 6px; }
.danger { color: var(--bad); }
.dragging { border-color: var(--accent); box-shadow: 0 0 0 4px var(--accent-soft); }
</style>
