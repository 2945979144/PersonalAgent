import type {
  AgentClient,
  AppConfig,
  AppConfigHistoryEntry,
  AppConfigPublishInput,
  AppConfigSnapshot,
  Message,
  RemoteModel,
  Run,
  RunStep,
  Session,
  StreamEvent,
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

  async listSessions(): Promise<Session[]> {
    const res = await reqJSON<{ sessions: Session[] }>('/api/sessions')
    return res.sessions || []
  }

  async createSession(title = '新会话'): Promise<Session> {
    const res = await reqJSON<{ session: Session }>('/api/sessions', {
      method: 'POST',
      body: JSON.stringify({ title }),
    })
    return res.session
  }

  async deleteSession(id: string): Promise<void> {
    await reqJSON(`/api/sessions/${encodeURIComponent(id)}`, { method: 'DELETE' })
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

  getRun(runId: string): Promise<{ run: Run }> {
    return reqJSON<{ run: Run }>(`/api/runs/${encodeURIComponent(runId)}`)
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
}
