export interface ApiKey { id: number; name: string; key: string; enabled: boolean; spend: number; upstream_ids: number[]; last_used_at: string | null; created_at: string }
export interface RateWindow { label: string; start: string; end: string; multiplier: number; timezone?: string }
export interface Group {
  id: number; channel_id: number; name: string; label: string; key_hint: string
  enabled: boolean; tier: number; weight: number; models: string[]; disabled_models: string[]
  active_probe: boolean; probe_model: string; flat_multiplier: number; model_map: Record<string, string>
  rate_mode: 'none' | 'manual' | 'auto'; rates: RateWindow[]; rate_at: string | null; rate_error: string
  status: 'ok' | 'warn' | 'bad'
  probe: { uptime: number; latency_ms: number; last_at: string | null; history: boolean[]; ttft_ms: number | null; tps: number | null; mode: 'active' | 'passive' }
}
export interface Channel {
  id: number; name: string; kind: 'sub2api' | 'newapi' | 'custom'; base_url: string; api_prefix: string; website: string; note: string
  quota_per_unit: number; balance_script: string; balance_group_id: number | null
  account_user_id: string; has_account_token: boolean
  balance: number | null; balance_unlimited: boolean; balance_at: string | null; balance_error: string
  groups: Group[]
}
export interface TierItem { upstream_id: number; name: string; weight: number; enabled: boolean; status: 'ok' | 'warn' | 'bad'; uptime: number; models: string[] }
export interface PrioritySchedule { id: number; name: string; start: string; end: string; enabled: boolean; tiers: TierItem[][] }
export interface PriorityData { tiers: TierItem[][]; schedules: PrioritySchedule[]; active_schedule_id: number }
export interface Price {
  model: string; input_per_m: number; output_per_m: number; cache_read_per_m: number | null; cache_write_per_m: number | null
  source: 'manual' | 'models.dev'
}
export interface PriceSync { models: number; synced: number; skipped_manual: string[]; unmatched: string[] }
export interface UsageRow {
  id: number; created_at: string; upstream?: string; model: string; protocol: string
  input_tokens: number; output_tokens: number; cache_read_tokens: number; cache_write_tokens: number
  multiplier: number; standard_cost: number; status: number; latency_ms: number
  ttft_ms: number | null; tps: number | null
}
export interface Detect { ok: boolean; error: string; endpoint: string; base_url: string; prefix: string; models: string[]; latency_ms: number }
export interface ScriptTest { ok: boolean; remaining?: number; unlimited?: boolean; error?: string; logs: string[]; duration_ms: number }

export interface PublicUpstream { id: number; name: string; multiplier: number; status: 'ok' | 'warn' | 'bad'; uptime: number; ttft_ms: number | null; tps: number | null; models: string[] }

export type Protocol = 'openai-chat' | 'responses' | 'anthropic' | 'gemini'
export interface ConfigOption { value: string | number; label: string }
export interface ShowIf { field: string; equals?: unknown; in?: unknown[] | null; not?: boolean }
export type ConfigFieldType = 'string' | 'number' | 'boolean' | 'select' | 'multiselect' | 'keys' | 'groups' | 'list' | 'map' | 'section' | 'notice'
export interface ConfigField {
  name: string; type: ConfigFieldType; label: string; description: string
  multiline: boolean; required: boolean; default: unknown
  min: number | null; max: number | null
  options: ConfigOption[] | null; fields: ConfigField[] | null
  valueType: string; keyLabel: string; valueLabel: string; addLabel: string
  showIf: ShowIf | null
}
export interface HookStats { calls: number; errors: number; avg_ms: number; last_error: string }
export interface Plugin {
  id: number; name: string; note: string; source: string; enabled: boolean; position: number
  config: Record<string, unknown>; match: { keys: number[]; models: string[]; protocols: Protocol[]; groups: number[] }
  hooks: string[]; permissions: string[]; config_form: ConfigField[]; tick: string; fail_closed: string[]
  error: string; stats: Record<string, HookStats>; updated_at: string
}
export interface PluginLog { id: number; hook: string; level: 'log' | 'error'; message: string; created_at: string }
export interface TraceStep { plugin_id: number; plugin: string; hook: string; took_ms: number; error?: string; logs: string[]; output: Record<string, unknown> | null; body?: unknown }
export interface DryRunOutput {
  window?: string; trigger?: 'length' | 'tool_call' | 'finish' | 'end'; text: string
  retry: { reason: string; user_suffix?: string; system_tail?: string } | null
  resend_body?: unknown
}
export interface DryRun {
  steps: TraceStep[]; model: string; body: unknown
  halt: { kind: 'reject' | 'respond'; status?: number; message?: string; text?: string } | null
  injected_tools: Record<string, number>
  output: DryRunOutput | null
}
