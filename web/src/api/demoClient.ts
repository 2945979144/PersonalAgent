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
  TxItem,
  Workspace,
} from './types'

/**
 * Pure in-browser interactive Playground engine.
 * Enables zero-backend HTTPS hosting on GitHub Pages / Vercel while faithfully demonstrating
 * Agentic tool loops, Layer-3 validation self-correction, backlink warnings, selective Diff approval, and one-click Rollback.
 */
export class DemoAgentClient implements AgentClient {
  readonly mode = 'demo' as const

  private files = new Map<string, string>([
    [
      'index.md',
      `---
title: Personal Knowledge Index
tags: [home]
---

# Personal Knowledge Base

- [Go Channel Deep Dive](inbox/go-channel.md)
- [Context Cancellation](inbox/go-context.md)
- [SQLite WAL Internals](tech/db/sqlite-wal.md)
`,
    ],
    [
      'inbox/go-channel.md',
      `---
title: Go Channel Notes
tags: []
---

# Go Channel Notes

Channels synchronize goroutines via CSP communication.
Always close channels from the sender side to avoid panics.
`,
    ],
    [
      'inbox/go-context.md',
      `---
title: Go Context Patterns
tags: [draft]
---

# Go Context Patterns

Use \`context.WithCancel\` to propagate cancellation across HTTP handlers and worker goroutines.
`,
    ],
    [
      'tech/db/sqlite-wal.md',
      `---
title: SQLite WAL Mode
tags: [database, sqlite]
---

# SQLite WAL Mode

Write-Ahead Logging allows concurrent readers while serializing writes cleanly in embedded Go apps.
`,
    ],
  ])

  private snapshots = new Map<string, Map<string, string | null>>()
  private sessions: Session[] = [
    {
      id: 'sess_demo_1',
      workspace_id: 'ws_demo',
      title: 'Go 并发笔记归档演示',
      thinking_mode: 'disabled',
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    },
  ]
  private messages: Message[] = []
  private runs = new Map<string, Run>()
  private runSteps = new Map<string, RunStep[]>()
  private transactions: TxChangeSet[] = []
  private listeners = new Map<string, Array<(ev: StreamEvent) => void>>()
  private seqMap = new Map<string, number>()

  private appConfigHistory: AppConfigSnapshot[] = []
  private appConfig: AppConfigSnapshot = {
    version: 1,
    updated_at: new Date().toISOString(),
    change_note: 'Initial Playground AppConfig',
    config_file_path: '~/.pagent/config.yaml (Demo Virtual)',
    active_profile_id: 'deepseek-flash',
    active_llm: {
      provider: 'deepseek',
      base_url: 'https://api.deepseek.com/beta',
      model: 'deepseek-flash',
      strict_tools: true,
      timeout_sec: 90,
      max_retries: 3,
      has_api_key: true,
      masked_api_key: 'demo-playground',
    },
    profiles: [
      {
        id: 'deepseek-flash',
        label: 'DeepSeek Flash (极速默认)',
        provider: 'deepseek',
        base_url: 'https://api.deepseek.com/beta',
        model: 'deepseek-flash',
        has_api_key: true,
        masked_api_key: 'demo-playground',
        strict_tools: true,
        timeout_sec: 90,
        max_retries: 3,
      },
      {
        id: 'deepseek-v4-pro',
        label: 'DeepSeek V4 Pro (强推理旗舰)',
        provider: 'deepseek',
        base_url: 'https://api.deepseek.com/beta',
        model: 'deepseek-v4-pro',
        has_api_key: true,
        masked_api_key: 'demo-playground',
        strict_tools: true,
        timeout_sec: 120,
        max_retries: 3,
      },
      {
        id: 'deepseek-chat',
        label: 'DeepSeek Chat (通用兼容别名)',
        provider: 'deepseek',
        base_url: 'https://api.deepseek.com',
        model: 'deepseek-chat',
        has_api_key: true,
        masked_api_key: 'demo-playground',
        strict_tools: false,
        timeout_sec: 90,
        max_retries: 3,
      },
    ],
    system_prompt:
      'You are PersonalAgent, a warm, intelligent personal AI assistant that also manages the local Markdown workspace ("{{workspace_name}}"). Engage naturally on casual chat/roleplay, be honest about no live web search, and strictly use staged ChangeSets for workspace edits.',
    default_system_prompt:
      'You are PersonalAgent, a warm, intelligent personal AI assistant that also manages the local Markdown workspace ("{{workspace_name}}"). Engage naturally on casual chat/roleplay, be honest about no live web search, and strictly use staged ChangeSets for workspace edits.',
    skills: [
      {
        id: 'interview_ingest',
        name: '面经拆解与题库归档',
        description: 'Use when user shares raw interview notes to split, categorize, deduplicate and archive.',
        enabled: true,
        instructions: 'Split notes into bank/<category>/<slug>.md with standardized YAML frontmatter and stage for Diff approval.',
      },
      {
        id: 'interview_recall',
        name: '面试题秒查与薄弱项复盘',
        description: 'Use when user asks to recall archived interview Q&A or list weak topics.',
        enabled: true,
        instructions: 'Use md_query_meta and md_search to recall exact user notes and pitfalls.',
      },
      {
        id: 'interview_drill',
        name: '薄弱项要点抽查（轻量模拟追问）',
        description: 'Use when user wants targeted grilling on weak/review interview items.',
        enabled: true,
        instructions: 'Pick mastery=weak items via md_query_meta, ask one sharp question at a time, and update mastery via Diff.',
      },
    ],
    guardrails: {
      max_steps: 15,
      max_token_budget: 120000,
      max_validation_retries: 3,
      max_loop_repeats: 3,
    },
    feature_flags: {
      default_thinking_mode: 'disabled',
      auto_reindex_on_start: 'true',
    },
  }

  async getConfig(): Promise<AppConfig> {
    return {
      version: this.appConfig.version,
      active_profile_id: this.appConfig.active_profile_id,
      provider: this.appConfig.active_llm.provider,
      base_url: this.appConfig.active_llm.base_url,
      model: this.appConfig.active_llm.model,
      strict_tools: this.appConfig.active_llm.strict_tools,
      has_api_key: this.appConfig.active_llm.has_api_key,
      masked_api_key: this.appConfig.active_llm.masked_api_key,
    }
  }

  async updateConfig(): Promise<AppConfig> {
    return this.getConfig()
  }

  async getAppConfig(): Promise<AppConfigSnapshot> {
    if (this.appConfigHistory.length === 0) {
      this.appConfigHistory.push(structuredClone(this.appConfig))
    }
    return structuredClone(this.appConfig)
  }

  async publishAppConfig(input: AppConfigPublishInput): Promise<AppConfigSnapshot> {
    if (this.appConfigHistory.length === 0) {
      this.appConfigHistory.push(structuredClone(this.appConfig))
    }
    const nextProfiles = input.profiles.map((p) => ({
      id: p.id,
      label: p.label || p.model,
      provider: p.provider || 'openai-compatible',
      base_url: p.base_url,
      model: p.model,
      has_api_key: true,
      masked_api_key: 'demo-playground',
      strict_tools: p.strict_tools,
      timeout_sec: p.timeout_sec || 90,
      max_retries: p.max_retries || 3,
    }))
    const active = nextProfiles.find((p) => p.id === input.active_profile_id) || nextProfiles[0]
    this.appConfig = {
      ...this.appConfig,
      version: this.appConfig.version + 1,
      updated_at: new Date().toISOString(),
      change_note: input.change_note || `Published v${this.appConfig.version + 1}`,
      active_profile_id: active.id,
      active_llm: {
        provider: active.provider,
        base_url: active.base_url,
        model: active.model,
        strict_tools: active.strict_tools,
        timeout_sec: active.timeout_sec,
        max_retries: active.max_retries,
        has_api_key: true,
        masked_api_key: 'demo-playground',
      },
      profiles: nextProfiles,
      system_prompt: input.system_prompt || this.appConfig.system_prompt,
      skills: input.skills || this.appConfig.skills,
      guardrails: { ...input.guardrails },
      feature_flags: { ...input.feature_flags },
    }
    this.appConfigHistory.unshift(structuredClone(this.appConfig))
    return structuredClone(this.appConfig)
  }

  async reloadAppConfig(): Promise<AppConfigSnapshot> {
    return this.getAppConfig()
  }

  async listAppConfigHistory(): Promise<AppConfigHistoryEntry[]> {
    if (this.appConfigHistory.length === 0) {
      this.appConfigHistory.push(structuredClone(this.appConfig))
    }
    return this.appConfigHistory.map((h) => ({
      version: h.version,
      updated_at: h.updated_at,
      change_note: h.change_note || '',
      active_profile_id: h.active_profile_id,
      active_model: h.active_llm.model,
      profile_count: h.profiles.length,
    }))
  }

  async rollbackAppConfig(version: number): Promise<AppConfigSnapshot> {
    const target = this.appConfigHistory.find((h) => h.version === version)
    if (!target) throw new Error(`version v${version} not found`)
    this.appConfig = {
      ...structuredClone(target),
      version: this.appConfig.version + 1,
      updated_at: new Date().toISOString(),
      change_note: `Rolled back to v${version}`,
    }
    this.appConfigHistory.unshift(structuredClone(this.appConfig))
    return structuredClone(this.appConfig)
  }

  async fetchUpstreamModels(): Promise<{ base_url: string; models: RemoteModel[] }> {
    return {
      base_url: 'https://api.deepseek.com',
      models: [
        { id: 'deepseek-flash', owned_by: 'deepseek' },
        { id: 'deepseek-v4-pro', owned_by: 'deepseek' },
        { id: 'deepseek-chat', owned_by: 'deepseek' },
        { id: 'deepseek-reasoner', owned_by: 'deepseek' },
      ],
    }
  }

  async listWorkspaces(): Promise<Workspace[]> {
    return [
      {
        id: 'ws_demo',
        name: 'MyNotes (Demo Sandbox)',
        root_path: '~/Notes (Browser Virtual FS)',
        file_count: this.files.size,
        created_at: new Date().toISOString(),
        updated_at: new Date().toISOString(),
      },
    ]
  }

  async createWorkspace(): Promise<Workspace> {
    return (await this.listWorkspaces())[0]
  }

  async deleteWorkspace(): Promise<void> {}

  async browseLocalFS(): Promise<LocalBrowseResult> {
    return {
      current_path: '~/Notes (Demo Virtual FS)',
      parent_path: '',
      md_count: this.files.size,
      shortcuts: [{ label: 'Demo 虚拟知识库', path: '~/Notes (Demo Virtual FS)' }],
      drives: [{ name: 'Demo:', path: '~/Notes (Demo Virtual FS)', is_drive: true }],
      entries: [],
    }
  }

  async createLocalDir(parentPath: string, name: string): Promise<{ path: string; name: string }> {
    return { path: `${parentPath}/${name}`, name }
  }

  async getWorkspaceFiles(): Promise<FileNode[]> {
    const root: FileNode[] = []
    const dirMap = new Map<string, FileNode>()

    const ensureDir = (dirPath: string): FileNode => {
      if (dirMap.has(dirPath)) return dirMap.get(dirPath)!
      const parts = dirPath.split('/')
      const name = parts[parts.length - 1]
      const node: FileNode = { name, path: dirPath, is_dir: true, children: [] }
      dirMap.set(dirPath, node)
      if (parts.length === 1) {
        root.push(node)
      } else {
        const parent = ensureDir(parts.slice(0, -1).join('/'))
        parent.children!.push(node)
      }
      return node
    }

    const sortedPaths = Array.from(this.files.keys()).sort()
    for (const p of sortedPaths) {
      const content = this.files.get(p) || ''
      const parts = p.split('/')
      const node: FileNode = { name: parts[parts.length - 1], path: p, is_dir: false, size: content.length }
      if (parts.length === 1) {
        root.push(node)
      } else {
        const parent = ensureDir(parts.slice(0, -1).join('/'))
        parent.children!.push(node)
      }
    }
    return root
  }

  async readWorkspaceFile(_wsId: string, relPath: string): Promise<FilePreview> {
    const content = this.files.get(relPath) ?? ''
    const headings = content
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => /^#{1,4}\s+/.test(l))
    return {
      path: relPath,
      content,
      title: headings[0]?.replace(/^#+\s+/, '') || relPath,
      tags: [],
      headings,
    }
  }

  async reindexWorkspace(): Promise<{ total_files: number; indexed_files: number }> {
    return { total_files: this.files.size, indexed_files: this.files.size }
  }

  async listSessions(): Promise<Session[]> {
    return [...this.sessions]
  }

  async createSession(_wsId: string, title = '新演示会话'): Promise<Session> {
    const s: Session = {
      id: 'sess_' + Math.random().toString(36).slice(2, 8),
      workspace_id: 'ws_demo',
      title,
      thinking_mode: 'disabled',
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    }
    this.sessions.unshift(s)
    return s
  }

  async listMessages(sessionId: string): Promise<Message[]> {
    return this.messages.filter((m) => m.session_id === sessionId)
  }

  async listRuns(sessionId: string): Promise<Run[]> {
    return Array.from(this.runs.values())
      .filter((r) => r.session_id === sessionId)
      .reverse()
  }

  async getRun(runId: string): Promise<{ run: Run; changeset: TxChangeSet | null }> {
    const run = this.runs.get(runId)!
    const cs = this.transactions.find((t) => t.run_id === runId) || null
    return { run, changeset: cs }
  }

  async listRunSteps(runId: string): Promise<RunStep[]> {
    return this.runSteps.get(runId) || []
  }

  async cancelRun(runId: string): Promise<void> {
    const run = this.runs.get(runId)
    if (run) {
      run.status = 'cancelled'
      this.emit(runId, 'run_status', { status: 'cancelled' })
    }
  }

  async replyToRun(runId: string, answer: string): Promise<Run> {
    const prev = this.runs.get(runId)
    return this.sendMessage(prev?.session_id || this.sessions[0].id, answer, prev?.thinking_mode || 'disabled')
  }

  subscribeRunEvents(runId: string, onEvent: (ev: StreamEvent) => void): () => void {
    const list = this.listeners.get(runId) || []
    list.push(onEvent)
    this.listeners.set(runId, list)
    return () => {
      const cur = this.listeners.get(runId) || []
      this.listeners.set(
        runId,
        cur.filter((fn) => fn !== onEvent)
      )
    }
  }

  private emit(runId: string, type: StreamEvent['type'], payload: Record<string, unknown>) {
    const seq = (this.seqMap.get(runId) || 0) + 1
    this.seqMap.set(runId, seq)
    const ev: StreamEvent = { seq, run_id: runId, type, timestamp: new Date().toISOString(), payload }
    for (const fn of this.listeners.get(runId) || []) {
      fn(ev)
    }
  }

  async sendMessage(sessionId: string, content: string, thinkingMode: 'disabled' | 'enabled'): Promise<Run> {
    const runId = 'run_' + Math.random().toString(36).slice(2, 8)
    const run: Run = {
      id: runId,
      session_id: sessionId,
      status: 'running',
      model: 'deepseek-flash',
      thinking_mode: thinkingMode,
      total_steps: 0,
      prompt_tokens: 0,
      cached_tokens: 0,
      completion_tokens: 0,
      duration_ms: 0,
      created_at: new Date().toISOString(),
    }
    this.runs.set(runId, run)
    this.runSteps.set(runId, [])
    this.messages.push({
      id: 'msg_' + Math.random().toString(36).slice(2, 8),
      session_id: sessionId,
      run_id: runId,
      role: 'user',
      content,
      created_at: new Date().toISOString(),
    })

    // Run scripted interactive showcase asynchronously
    void this.simulateRun(run, content)
    return run
  }

  private async simulateRun(run: Run, prompt: string) {
    const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
    const addStep = (step: Omit<RunStep, 'id' | 'run_id' | 'created_at'>) => {
      const s: RunStep = {
        ...step,
        id: 'step_' + Math.random().toString(36).slice(2, 7),
        run_id: run.id,
        created_at: new Date().toISOString(),
      }
      this.runSteps.get(run.id)!.push(s)
      run.total_steps = step.step_index
    }

    await sleep(180)
    this.emit(run.id, 'run_status', { status: 'running' })

    if (run.thinking_mode === 'enabled') {
      const thought = '先使用 md_search 检索工作空间里的 Go 并发相关笔记，再读取内容确认 Frontmatter，最后通过暂存写工具生成可审批的 ChangeSet。'
      for (const ch of thought.match(/.{1,8}/g) || []) {
        this.emit(run.id, 'thinking_delta', { delta: ch })
        await sleep(35)
      }
    }

    // Step 1: md_search
    this.emit(run.id, 'tool_start', {
      step_index: 1,
      tool_call: { id: 'tc_1', type: 'function', function: { name: 'md_search', arguments: '{"query":"Go","limit":10}' } },
    })
    await sleep(320)
    const searchOut = JSON.stringify({ query: 'Go', count: 2, hits: [{ rel_path: 'inbox/go-channel.md' }, { rel_path: 'inbox/go-context.md' }] })
    addStep({ step_index: 1, step_type: 'tool_call', tool_name: 'md_search', input_json: '{"query":"Go","limit":10}', output_text: searchOut, status: 'ok', duration_ms: 14 })
    this.emit(run.id, 'tool_end', { step_index: 1, tool_name: 'md_search', output: searchOut, duration_ms: 14 })
    run.prompt_tokens += 640
    run.cached_tokens += 320
    run.completion_tokens += 48
    this.emit(run.id, 'run_usage', { prompt_tokens: run.prompt_tokens, cached_tokens: run.cached_tokens, completion_tokens: run.completion_tokens, total_steps: 1 })

    // Step 2: md_read
    this.emit(run.id, 'tool_start', {
      step_index: 2,
      tool_call: { id: 'tc_2', type: 'function', function: { name: 'md_read', arguments: '{"path":"inbox/go-channel.md","mode":"full","start_line":0,"end_line":0}' } },
    })
    await sleep(280)
    const chanContent = this.files.get('inbox/go-channel.md') || ''
    addStep({ step_index: 2, step_type: 'tool_call', tool_name: 'md_read', input_json: '{"path":"inbox/go-channel.md","mode":"full"}', output_text: chanContent, status: 'ok', duration_ms: 6 })
    this.emit(run.id, 'tool_end', { step_index: 2, tool_name: 'md_read', output: chanContent, duration_ms: 6 })

    // Step 3: Showcase Layer-3 validation_retry self-correction!
    await sleep(240)
    const retryErr = 'INVALID_ARGS(md_stage_patch): target text not found in inbox/go-channel.md — call md_read first to inspect exact content.'
    addStep({ step_index: 3, step_type: 'validation_retry', tool_name: 'md_stage_patch', input_json: '{"path":"inbox/go-channel.md","old_text":"tags: [none]"}', output_text: retryErr, status: 'error', duration_ms: 4 })
    this.emit(run.id, 'validation_retry', { step_index: 3, tool_name: 'md_stage_patch', error: retryErr, attempt: 1 })
    await sleep(320)

    // Step 4: Valid staged mutations (only if files still in inbox, else create a fresh summary report)
    const txId = 'tx_' + Math.random().toString(36).slice(2, 8)
    const items: TxItem[] = []

    if (this.files.has('inbox/go-channel.md')) {
      const orig = this.files.get('inbox/go-channel.md')!
      const patched = orig.replace('tags: []', 'tags: [golang, concurrency]')
      items.push({
        id: 'item_' + Math.random().toString(36).slice(2, 7),
        changeset_id: txId,
        op_type: 'patch',
        source_path: 'inbox/go-channel.md',
        target_path: 'inbox/go-channel.md',
        base_sha256: 'demo-sha-1',
        staged_content: patched,
        unified_diff: `--- a/inbox/go-channel.md\n+++ b/inbox/go-channel.md\n@@ -1,4 +1,4 @@\n ---\n title: Go Channel Notes\n-tags: []\n+tags: [golang, concurrency]\n ---`,
        backlink_warnings_json: '[]',
        approved: true,
        apply_status: 'pending',
      })
      items.push({
        id: 'item_' + Math.random().toString(36).slice(2, 7),
        changeset_id: txId,
        op_type: 'move',
        source_path: 'inbox/go-channel.md',
        target_path: 'tech/go/go-channel.md',
        base_sha256: 'demo-sha-1',
        unified_diff: `--- a/inbox/go-channel.md\n+++ b/tech/go/go-channel.md\n@@ rename/move file (168 bytes) @@`,
        backlink_warnings_json: JSON.stringify(['index.md']),
        approved: true,
        apply_status: 'pending',
      })
    }

    const reportPath = `reports/summary-${txId.slice(3, 7)}.md`
    const reportBody = `---\ntitle: Workspace Organization Summary\ntags: [summary, agent]\n---\n\n# 整理报告\n\n- 任务指令: ${prompt}\n- 检索命中: 2 篇 Go 并发笔记\n- 建议操作: 补全标签并归档至 \`tech/go/\`\n`
    items.push({
      id: 'item_' + Math.random().toString(36).slice(2, 7),
      changeset_id: txId,
      op_type: 'create',
      source_path: '',
      target_path: reportPath,
      base_sha256: '',
      staged_content: reportBody,
      unified_diff: `--- a//dev/null\n+++ b/${reportPath}\n@@ -0,0 +1,8 @@\n+---\n+title: Workspace Organization Summary\n+tags: [summary, agent]\n+---\n+# 整理报告\n+- 任务指令: ${prompt}`,
      backlink_warnings_json: '[]',
      approved: true,
      apply_status: 'pending',
    })

    for (let i = 0; i < items.length; i++) {
      const it = items[i]
      const toolName = it.op_type === 'patch' ? 'md_stage_patch' : it.op_type === 'create' ? 'fs_stage_create' : 'fs_stage_move_or_delete'
      this.emit(run.id, 'tool_start', {
        step_index: 4 + i,
        tool_call: { id: `tc_${4 + i}`, type: 'function', function: { name: toolName, arguments: JSON.stringify({ path: it.target_path || it.source_path }) } },
      })
      await sleep(220)
      addStep({ step_index: 4 + i, step_type: 'tool_call', tool_name: toolName, input_json: JSON.stringify({ op: it.op_type, path: it.target_path || it.source_path }), output_text: `staged_for_approval (${it.id})`, status: 'ok', duration_ms: 9 })
      this.emit(run.id, 'tool_end', { step_index: 4 + i, tool_name: toolName, output: `staged_for_approval (${it.id})`, duration_ms: 9, changeset_id: txId })
    }

    const cs: TxChangeSet = {
      id: txId,
      workspace_id: 'ws_demo',
      run_id: run.id,
      status: 'pending',
      summary: `已暂存 ${items.length} 项 Markdown 变更，等待审批落盘`,
      items,
      created_at: new Date().toISOString(),
    }
    this.transactions.unshift(cs)

    const reply = `已完成工作空间检索与分析（期间对 1 次补丁参数偏差完成了自动校验自愈），共生成 **${items.length} 项待审批变更** 并已暂存至事务 \`${txId}\`：\n\n1. 所有改动均未写入磁盘，请在右侧 **Diff 审批面板** 查看红绿差异与反向链接提示。\n2. 支持逐条勾选后点击「批准并提交」，提交后仍可随时在左侧「事务」栏一键回滚。`
    for (const chunk of reply.match(/.{1,12}/g) || []) {
      this.emit(run.id, 'content_delta', { delta: chunk })
      await sleep(25)
    }

    this.messages.push({
      id: 'msg_' + Math.random().toString(36).slice(2, 8),
      session_id: run.session_id,
      run_id: run.id,
      role: 'assistant',
      content: reply,
      created_at: new Date().toISOString(),
    })

    run.prompt_tokens += 980
    run.cached_tokens += 640
    run.completion_tokens += 210
    run.duration_ms = 1480
    run.status = 'awaiting_approval'
    this.emit(run.id, 'run_usage', { prompt_tokens: run.prompt_tokens, cached_tokens: run.cached_tokens, completion_tokens: run.completion_tokens, total_steps: run.total_steps })
    this.emit(run.id, 'run_status', { status: 'awaiting_approval', duration_ms: run.duration_ms })
    this.emit(run.id, 'approval_required', { changeset: cs })
  }

  async listTransactions(): Promise<TxChangeSet[]> {
    return this.transactions.map((t) => ({ ...t, items: t.items?.map((i) => ({ ...i })) }))
  }

  async approveTransaction(txId: string, itemIds: string[]): Promise<TxChangeSet> {
    const cs = this.transactions.find((t) => t.id === txId)
    if (!cs) throw new Error('transaction not found')
    const snap = new Map<string, string | null>()
    const selected = new Set(itemIds.length > 0 ? itemIds : (cs.items || []).map((i) => i.id))

    for (const it of cs.items || []) {
      if (!selected.has(it.id)) {
        it.approved = false
        it.apply_status = 'skipped'
        continue
      }
      it.approved = true
      if (it.op_type === 'patch') {
        if (!snap.has(it.target_path)) snap.set(it.target_path, this.files.get(it.target_path) ?? null)
        this.files.set(it.target_path, it.staged_content || '')
      } else if (it.op_type === 'create') {
        if (!snap.has(it.target_path)) snap.set(it.target_path, null)
        this.files.set(it.target_path, it.staged_content || '')
      } else if (it.op_type === 'move') {
        const content = this.files.get(it.source_path) || ''
        if (!snap.has(it.source_path)) snap.set(it.source_path, content)
        if (!snap.has(it.target_path)) snap.set(it.target_path, null)
        this.files.delete(it.source_path)
        this.files.set(it.target_path, content)
      } else if (it.op_type === 'delete') {
        if (!snap.has(it.source_path)) snap.set(it.source_path, this.files.get(it.source_path) ?? null)
        this.files.delete(it.source_path)
      }
      it.apply_status = 'applied'
    }
    this.snapshots.set(txId, snap)
    cs.status = 'committed'
    cs.committed_at = new Date().toISOString()
    const run = this.runs.get(cs.run_id)
    if (run) run.status = 'completed'
    return { ...cs, items: cs.items?.map((i) => ({ ...i })) }
  }

  async rejectTransaction(txId: string, feedback: string): Promise<{ transaction: TxChangeSet; replan_run?: Run | null }> {
    const cs = this.transactions.find((t) => t.id === txId)
    if (!cs) throw new Error('transaction not found')
    cs.status = 'rejected'
    const run = this.runs.get(cs.run_id)
    if (run) run.status = 'cancelled'
    let replanRun: Run | null = null
    if (feedback.trim() && run) {
      replanRun = await this.sendMessage(run.session_id, `我拒绝了刚才的变更，请重新规划：${feedback}`, run.thinking_mode)
    }
    return { transaction: { ...cs }, replan_run: replanRun }
  }

  async rollbackTransaction(txId: string): Promise<TxChangeSet> {
    const cs = this.transactions.find((t) => t.id === txId)
    if (!cs) throw new Error('transaction not found')
    const snap = this.snapshots.get(txId)
    if (snap) {
      for (const [path, origContent] of snap.entries()) {
        if (origContent === null) {
          this.files.delete(path)
        } else {
          this.files.set(path, origContent)
        }
      }
    }
    for (const it of cs.items || []) {
      if (it.apply_status === 'applied') it.apply_status = 'reverted'
    }
    cs.status = 'rolled_back'
    cs.rolled_back_at = new Date().toISOString()
    const run = this.runs.get(cs.run_id)
    if (run) run.status = 'rolled_back'
    return { ...cs, items: cs.items?.map((i) => ({ ...i })) }
  }
}
