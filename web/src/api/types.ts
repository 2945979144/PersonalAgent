export type RunStatus =
  | 'idle'
  | 'running'
  | 'awaiting_input'
  | 'awaiting_approval'
  | 'committing'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'rolled_back'

export type ChangeSetStatus = 'pending' | 'committed' | 'rejected' | 'rolled_back'
export type TxOpType = 'patch' | 'create' | 'move' | 'delete'

export interface Workspace {
  id: string
  name: string
  root_path: string
  file_count: number
  created_at: string
  updated_at: string
}

export interface FileNode {
  name: string
  path: string
  is_dir: boolean
  size?: number
  children?: FileNode[]
}

export interface FilePreview {
  path: string
  content: string
  title: string
  tags: string[]
  headings: string[]
}

export interface Session {
  id: string
  workspace_id: string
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
  step_type: 'llm_call' | 'tool_call' | 'validation_retry' | 'approval'
  tool_name?: string
  input_json?: string
  output_text?: string
  status: 'ok' | 'error'
  duration_ms: number
  created_at: string
}

export interface TxItem {
  id: string
  changeset_id: string
  op_type: TxOpType
  source_path: string
  target_path: string
  base_sha256: string
  staged_content?: string
  unified_diff: string
  backlink_warnings_json?: string
  snapshot_path?: string
  approved: boolean
  apply_status: 'pending' | 'applied' | 'skipped' | 'reverted'
}

export interface TxChangeSet {
  id: string
  workspace_id: string
  run_id: string
  status: ChangeSetStatus
  summary: string
  items?: TxItem[]
  created_at: string
  committed_at?: string
  rolled_back_at?: string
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
    | 'approval_required'
    | 'user_input_required'
    | 'run_usage'
    | 'run_done'
    | 'run_error'
  timestamp: string
  payload: Record<string, unknown>
}

export interface LocalBrowseEntry {
  name: string
  path: string
  is_drive?: boolean
}

export interface LocalBrowseResult {
  current_path: string
  parent_path: string
  md_count: number
  shortcuts: Array<{ label: string; path: string }>
  drives: LocalBrowseEntry[]
  entries: LocalBrowseEntry[]
}

export interface AgentClient {
  readonly mode: 'live' | 'demo'
  getConfig(): Promise<AppConfig>
  updateConfig(patch: { base_url?: string; api_key?: string; model?: string; strict_tools?: boolean }): Promise<AppConfig>
  getAppConfig(): Promise<AppConfigSnapshot>
  publishAppConfig(input: AppConfigPublishInput): Promise<AppConfigSnapshot>
  reloadAppConfig(): Promise<AppConfigSnapshot>
  listAppConfigHistory(): Promise<AppConfigHistoryEntry[]>
  rollbackAppConfig(version: number): Promise<AppConfigSnapshot>
  fetchUpstreamModels(baseUrl?: string, apiKey?: string): Promise<{ base_url: string; models: RemoteModel[] }>
  listWorkspaces(): Promise<Workspace[]>
  createWorkspace(name: string, rootPath: string): Promise<Workspace>
  deleteWorkspace(id: string): Promise<void>
  browseLocalFS(path?: string): Promise<LocalBrowseResult>
  createLocalDir(parentPath: string, name: string): Promise<{ path: string; name: string }>
  getWorkspaceFiles(workspaceId: string): Promise<FileNode[]>
  readWorkspaceFile(workspaceId: string, relPath: string): Promise<FilePreview>
  reindexWorkspace(workspaceId: string): Promise<{ total_files: number; indexed_files: number }>
  listSessions(workspaceId: string): Promise<Session[]>
  createSession(workspaceId: string, title?: string): Promise<Session>
  listMessages(sessionId: string): Promise<Message[]>
  sendMessage(sessionId: string, content: string, thinkingMode: 'disabled' | 'enabled'): Promise<Run>
  listRuns(sessionId: string): Promise<Run[]>
  getRun(runId: string): Promise<{ run: Run; changeset: TxChangeSet | null }>
  listRunSteps(runId: string): Promise<RunStep[]>
  cancelRun(runId: string): Promise<void>
  replyToRun(runId: string, answer: string): Promise<Run>
  subscribeRunEvents(runId: string, onEvent: (ev: StreamEvent) => void, onClose?: () => void): () => void
  listTransactions(workspaceId: string): Promise<TxChangeSet[]>
  approveTransaction(txId: string, itemIds: string[]): Promise<TxChangeSet>
  rejectTransaction(txId: string, feedback: string): Promise<{ transaction: TxChangeSet; replan_run?: Run | null }>
  rollbackTransaction(txId: string): Promise<TxChangeSet>
}
