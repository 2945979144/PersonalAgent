import type {
  AgentClient,
  AppConfig,
  AppConfigHistoryEntry,
  AppConfigPublishInput,
  AppConfigSnapshot,
  FileNode,
  FilePreview,
  LocalBrowseResult,
  Message,
  RemoteModel,
  Run,
  RunStep,
  Session,
  StreamEvent,
  TxChangeSet,
  Workspace,
} from './types'

async function reqJSON<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`)
  }
  return data as T
}

export class HttpAgentClient implements AgentClient {
  readonly mode = 'live' as const

  getConfig(): Promise<AppConfig> {
    return reqJSON<AppConfig>('/api/config')
  }

  updateConfig(patch: { base_url?: string; api_key?: string; model?: string; strict_tools?: boolean }): Promise<AppConfig> {
    return reqJSON<AppConfig>('/api/config', {
      method: 'PUT',
      body: JSON.stringify(patch),
    })
  }

  getAppConfig(): Promise<AppConfigSnapshot> {
    return reqJSON<AppConfigSnapshot>('/api/appconfig')
  }

  publishAppConfig(input: AppConfigPublishInput): Promise<AppConfigSnapshot> {
    return reqJSON<AppConfigSnapshot>('/api/appconfig', {
      method: 'PUT',
      body: JSON.stringify(input),
    })
  }

  reloadAppConfig(): Promise<AppConfigSnapshot> {
    return reqJSON<AppConfigSnapshot>('/api/appconfig/reload', { method: 'POST' })
  }

  async listAppConfigHistory(): Promise<AppConfigHistoryEntry[]> {
    const res = await reqJSON<{ history: AppConfigHistoryEntry[] }>('/api/appconfig/history')
    return res.history || []
  }

  rollbackAppConfig(version: number): Promise<AppConfigSnapshot> {
    return reqJSON<AppConfigSnapshot>('/api/appconfig/rollback', {
      method: 'POST',
      body: JSON.stringify({ version }),
    })
  }

  fetchUpstreamModels(baseUrl?: string, apiKey?: string): Promise<{ base_url: string; models: RemoteModel[] }> {
    return reqJSON<{ base_url: string; models: RemoteModel[] }>('/api/appconfig/models', {
      method: 'POST',
      body: JSON.stringify({ base_url: baseUrl || '', api_key: apiKey || '' }),
    })
  }

  async listWorkspaces(): Promise<Workspace[]> {
    const res = await reqJSON<{ workspaces: Workspace[] }>('/api/workspaces')
    return res.workspaces || []
  }

  async createWorkspace(name: string, rootPath: string): Promise<Workspace> {
    const res = await reqJSON<{ workspace: Workspace }>('/api/workspaces', {
      method: 'POST',
      body: JSON.stringify({ name, root_path: rootPath }),
    })
    return res.workspace
  }

  async deleteWorkspace(id: string): Promise<void> {
    await reqJSON(`/api/workspaces/${encodeURIComponent(id)}`, { method: 'DELETE' })
  }

  browseLocalFS(path = ''): Promise<LocalBrowseResult> {
    const q = path ? `?path=${encodeURIComponent(path)}` : ''
    return reqJSON<LocalBrowseResult>(`/api/fs/browse${q}`)
  }

  createLocalDir(parentPath: string, name: string): Promise<{ path: string; name: string }> {
    return reqJSON<{ path: string; name: string }>('/api/fs/mkdir', {
      method: 'POST',
      body: JSON.stringify({ parent_path: parentPath, name }),
    })
  }

  async getWorkspaceFiles(workspaceId: string): Promise<FileNode[]> {
    const res = await reqJSON<{ tree: FileNode[] }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/files`)
    return res.tree || []
  }

  readWorkspaceFile(workspaceId: string, relPath: string): Promise<FilePreview> {
    return reqJSON<FilePreview>(
      `/api/workspaces/${encodeURIComponent(workspaceId)}/file?path=${encodeURIComponent(relPath)}`
    )
  }

  async reindexWorkspace(workspaceId: string): Promise<{ total_files: number; indexed_files: number }> {
    const res = await reqJSON<{ sync: { total_files: number; indexed_files: number } }>(
      `/api/workspaces/${encodeURIComponent(workspaceId)}/reindex`,
      { method: 'POST' }
    )
    return res.sync
  }

  async listSessions(workspaceId: string): Promise<Session[]> {
    const res = await reqJSON<{ sessions: Session[] }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/sessions`)
    return res.sessions || []
  }

  async createSession(workspaceId: string, title = '新会话'): Promise<Session> {
    const res = await reqJSON<{ session: Session }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/sessions`, {
      method: 'POST',
      body: JSON.stringify({ title }),
    })
    return res.session
  }

  async listMessages(sessionId: string): Promise<Message[]> {
    const res = await reqJSON<{ messages: Message[] }>(`/api/sessions/${encodeURIComponent(sessionId)}/messages`)
    return res.messages || []
  }

  async sendMessage(sessionId: string, content: string, thinkingMode: 'disabled' | 'enabled'): Promise<Run> {
    const res = await reqJSON<{ run: Run }>(`/api/sessions/${encodeURIComponent(sessionId)}/messages`, {
      method: 'POST',
      body: JSON.stringify({ content, thinking_mode: thinkingMode }),
    })
    return res.run
  }

  async listRuns(sessionId: string): Promise<Run[]> {
    const res = await reqJSON<{ runs: Run[] }>(`/api/sessions/${encodeURIComponent(sessionId)}/runs`)
    return res.runs || []
  }

  getRun(runId: string): Promise<{ run: Run; changeset: TxChangeSet | null }> {
    return reqJSON<{ run: Run; changeset: TxChangeSet | null }>(`/api/runs/${encodeURIComponent(runId)}`)
  }

  async listRunSteps(runId: string): Promise<RunStep[]> {
    const res = await reqJSON<{ steps: RunStep[] }>(`/api/runs/${encodeURIComponent(runId)}/steps`)
    return res.steps || []
  }

  async cancelRun(runId: string): Promise<void> {
    await reqJSON(`/api/runs/${encodeURIComponent(runId)}/cancel`, { method: 'POST' })
  }

  async replyToRun(runId: string, answer: string): Promise<Run> {
    const res = await reqJSON<{ run: Run }>(`/api/runs/${encodeURIComponent(runId)}/reply`, {
      method: 'POST',
      body: JSON.stringify({ answer }),
    })
    return res.run
  }

  subscribeRunEvents(runId: string, onEvent: (ev: StreamEvent) => void, onClose?: () => void): () => void {
    const es = new EventSource(`/api/runs/${encodeURIComponent(runId)}/events`)
    const types: StreamEvent['type'][] = [
      'run_status',
      'thinking_delta',
      'content_delta',
      'tool_start',
      'tool_end',
      'validation_retry',
      'approval_required',
      'user_input_required',
      'run_usage',
      'run_done',
      'run_error',
    ]
    for (const t of types) {
      es.addEventListener(t, (e) => {
        try {
          const parsed = JSON.parse((e as MessageEvent).data) as StreamEvent
          onEvent(parsed)
        } catch {
          // ignore malformed chunk
        }
      })
    }
    es.onerror = () => {
      es.close()
      onClose?.()
    }
    return () => {
      es.close()
    }
  }

  async listTransactions(workspaceId: string): Promise<TxChangeSet[]> {
    const res = await reqJSON<{ transactions: TxChangeSet[] }>(
      `/api/workspaces/${encodeURIComponent(workspaceId)}/transactions`
    )
    return res.transactions || []
  }

  async approveTransaction(txId: string, itemIds: string[]): Promise<TxChangeSet> {
    const res = await reqJSON<{ transaction: TxChangeSet }>(
      `/api/transactions/${encodeURIComponent(txId)}/approve`,
      { method: 'POST', body: JSON.stringify({ item_ids: itemIds }) }
    )
    return res.transaction
  }

  rejectTransaction(txId: string, feedback: string): Promise<{ transaction: TxChangeSet; replan_run?: Run | null }> {
    return reqJSON<{ transaction: TxChangeSet; replan_run?: Run | null }>(
      `/api/transactions/${encodeURIComponent(txId)}/reject`,
      { method: 'POST', body: JSON.stringify({ feedback }) }
    )
  }

  async rollbackTransaction(txId: string): Promise<TxChangeSet> {
    const res = await reqJSON<{ transaction: TxChangeSet }>(
      `/api/transactions/${encodeURIComponent(txId)}/rollback`,
      { method: 'POST' }
    )
    return res.transaction
  }
}
