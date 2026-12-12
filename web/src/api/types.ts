export type RunStatus =
  | 'idle'
  | 'running'
  | 'awaiting_input'
  | 'completed'
  | 'failed'
  | 'cancelled'

export interface Session {
  id: string
  title: string
  thinking_mode: 'disabled' | 'enabled'
  created_at: string
  updated_at: string
}

export interface ToolCallWire {
  id: string
  type: string
  function: {
    name: string
    arguments: string
  }
}

export interface Message {
  id: string
  session_id: string
  run_id?: string
  role: 'system' | 'user' | 'assistant' | 'tool'
  content: string
  reasoning_content?: string
  tool_calls_json?: string
  tool_call_id?: string
  created_at: string
}

export interface Run {
  id: string
  session_id: string
  status: RunStatus
  model: string
  thinking_mode: 'disabled' | 'enabled'
  total_steps: number
  prompt_tokens: number
  cached_tokens: number
  completion_tokens: number
  duration_ms: number
  error_message?: string
  pending_question?: string
  created_at: string
  finished_at?: string
}

export interface RunStep {
  id: string
  run_id: string
  step_index: number
  step_type: 'llm_call' | 'tool_call' | 'validation_retry'
  tool_name?: string
  input_json?: string
  output_text?: string
  status: 'ok' | 'error'
  duration_ms: number
  created_at: string
}

export interface GuardrailConfig {
  max_steps: number
  max_token_budget: number
  max_validation_retries: number
  max_loop_repeats: number
}

export interface ModelProfile {
  id: string
  label: string
  provider: string
  base_url: string
  model: string
  has_api_key: boolean
  masked_api_key: string
  strict_tools: boolean
  timeout_sec: number
  max_retries: number
}

export interface SkillBlock {
  id: string
  name: string
  description: string
  enabled: boolean
  instructions: string
}

export interface FeishuConfig {
  enabled: boolean
  app_id: string
  has_app_secret: boolean
  masked_app_secret: string
  default_webhook?: string
  default_doc_token?: string
  lark_cli_path?: string
}

export interface AppConfigSnapshot {
  version: number
  updated_at: string
  change_note?: string
  config_file_path: string
  active_profile_id: string
  active_llm: {
    provider: string
    base_url: string
    model: string
    strict_tools: boolean
    timeout_sec: number
    max_retries: number
    has_api_key: boolean
    masked_api_key: string
  }
  profiles: ModelProfile[]
  system_prompt: string
  default_system_prompt?: string
  skills: SkillBlock[]
  default_skills?: SkillBlock[]
  guardrails: GuardrailConfig
  feishu?: FeishuConfig
  feature_flags: Record<string, string>
}

export interface AppConfigPublishInput {
  change_note: string
  active_profile_id: string
  global_api_key?: string
  profiles: Array<{
    id: string
    label: string
    provider: string
    base_url: string
    model: string
    api_key?: string
    strict_tools: boolean
    timeout_sec: number
    max_retries: number
  }>
  system_prompt: string
  skills: SkillBlock[]
  guardrails: GuardrailConfig
  feishu?: {
    enabled: boolean
    app_id: string
    app_secret?: string
    default_webhook?: string
    default_doc_token?: string
    lark_cli_path?: string
  }
  feature_flags: Record<string, string>
}

export interface AppConfigHistoryEntry {
  version: number
  updated_at: string
  change_note: string
  active_profile_id: string
  active_model: string
  profile_count: number
}

export interface RemoteModel {
  id: string
  owned_by?: string
}

export interface AppConfig {
  version?: number
  active_profile_id?: string
  provider: string
  base_url: string
  model: string
  strict_tools: boolean
  has_api_key: boolean
  masked_api_key: string
}

export interface StreamEvent {
  seq: number
  run_id: string
  type:
    | 'run_status'
    | 'thinking_delta'
    | 'content_delta'
    | 'tool_start'
    | 'tool_end'
    | 'validation_retry'
    | 'user_input_required'
    | 'run_usage'
    | 'run_done'
    | 'run_error'
  timestamp: string
  payload: Record<string, unknown>
}

export interface AgentClient {
  readonly mode: 'live'
  getConfig(): Promise<AppConfig>
  updateConfig(patch: { base_url?: string; api_key?: string; model?: string; strict_tools?: boolean }): Promise<AppConfig>
  getAppConfig(): Promise<AppConfigSnapshot>
  publishAppConfig(input: AppConfigPublishInput): Promise<AppConfigSnapshot>
  reloadAppConfig(): Promise<AppConfigSnapshot>
  listAppConfigHistory(): Promise<AppConfigHistoryEntry[]>
  rollbackAppConfig(version: number): Promise<AppConfigSnapshot>
  fetchUpstreamModels(baseUrl?: string, apiKey?: string): Promise<{ base_url: string; models: RemoteModel[] }>
  listSessions(): Promise<Session[]>
  createSession(title?: string): Promise<Session>
  deleteSession(id: string): Promise<void>
  listMessages(sessionId: string): Promise<Message[]>
  sendMessage(sessionId: string, content: string, thinkingMode: 'disabled' | 'enabled'): Promise<Run>
  listRuns(sessionId: string): Promise<Run[]>
  getRun(runId: string): Promise<{ run: Run }>
  listRunSteps(runId: string): Promise<RunStep[]>
  cancelRun(runId: string): Promise<void>
  replyToRun(runId: string, answer: string): Promise<Run>
  subscribeRunEvents(runId: string, onEvent: (ev: StreamEvent) => void, onClose?: () => void): () => void
}
