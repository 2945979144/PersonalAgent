import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Activity,
  AlertTriangle,
  Bot,
  Brain,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  FileCode2,
  FolderGit2,
  GitCompare,
  History,
  Layers,
  MessageSquarePlus,
  Play,
  RefreshCw,
  RotateCcw,
  Send,
  Settings,
  ShieldCheck,
  Sliders,
  Sparkles,
  Square,
  Terminal,
  User,
  Wrench,
  X,
  XCircle,
} from 'lucide-react'
import { DemoAgentClient } from './api/demoClient'
import { HttpAgentClient } from './api/httpClient'
import type {
  AgentClient,
  AppConfig,
  FileNode,
  FilePreview,
  Message,
  Run,
  RunStatus,
  RunStep,
  Session,
  StreamEvent,
  TxChangeSet,
  TxOpType,
  Workspace,
} from './api/types'
import { AppConfigPage } from './components/AppConfigPage'
import { DiffViewer } from './components/DiffViewer'
import { FileTree } from './components/FileTree'

interface LiveToolCard {
  stepIndex: number
  toolName: string
  args: string
  output?: string
  status: 'running' | 'ok' | 'retry'
  durationMs?: number
}

const DEMO_BUILD = import.meta.env.VITE_DEMO_MODE === 'true'

const statusBadgeMap: Record<RunStatus, { label: string; cls: string }> = {
  idle: { label: 'IDLE', cls: 'bg-zinc-800 text-zinc-400 border-zinc-700' },
  running: { label: 'RUNNING', cls: 'bg-indigo-500/20 text-indigo-300 border-indigo-500/40 animate-pulse' },
  awaiting_input: { label: 'AWAITING INPUT', cls: 'bg-sky-500/20 text-sky-300 border-sky-500/40' },
  awaiting_approval: { label: 'AWAITING APPROVAL', cls: 'bg-amber-500/20 text-amber-300 border-amber-500/40' },
  committing: { label: 'COMMITTING', cls: 'bg-indigo-500/20 text-indigo-300 border-indigo-500/40' },
  completed: { label: 'COMPLETED', cls: 'bg-emerald-500/20 text-emerald-300 border-emerald-500/40' },
  failed: { label: 'FAILED', cls: 'bg-rose-500/20 text-rose-300 border-rose-500/40' },
  cancelled: { label: 'CANCELLED', cls: 'bg-zinc-800 text-zinc-400 border-zinc-700' },
  rolled_back: { label: 'ROLLED BACK', cls: 'bg-purple-500/20 text-purple-300 border-purple-500/40' },
}

const opBadgeCls: Record<TxOpType, string> = {
  patch: 'bg-amber-500/15 text-amber-300 border-amber-500/30',
  create: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30',
  move: 'bg-sky-500/15 text-sky-300 border-sky-500/30',
  delete: 'bg-rose-500/15 text-rose-300 border-rose-500/30',
}

const QUICK_PROMPTS = [
  '查一下我知识库里所有 mastery 为 review 或 weak 的知识点，列出清单',
  '从我的题库里抽一道题对我做要点抽查追问',
  '帮我把下面这场面试复盘拆题归档到 bank/ 目录下（接下来贴面经内容）',
]

export default function App() {
  const [mode, setMode] = useState<'live' | 'demo'>(DEMO_BUILD ? 'demo' : 'live')
  const client: AgentClient = useMemo(
    () => (mode === 'demo' ? new DemoAgentClient() : new HttpAgentClient()),
    [mode]
  )

  const [config, setConfig] = useState<AppConfig | null>(null)
  const [workspaces, setWorkspaces] = useState<Workspace[]>([])
  const [activeWsId, setActiveWsId] = useState<string>('')
  const [fileTree, setFileTree] = useState<FileNode[]>([])
  const [previewFile, setPreviewFile] = useState<FilePreview | null>(null)

  const [sessions, setSessions] = useState<Session[]>([])
  const [activeSessionId, setActiveSessionId] = useState<string>('')
  const [messages, setMessages] = useState<Message[]>([])
  const [transactions, setTransactions] = useState<TxChangeSet[]>([])

  const [thinkingMode, setThinkingMode] = useState<'disabled' | 'enabled'>('disabled')
  const [input, setInput] = useState('')

  // Live run streaming states
  const [activeRun, setActiveRun] = useState<Run | null>(null)
  const [runSteps, setRunSteps] = useState<RunStep[]>([])
  const [streamThinking, setStreamThinking] = useState('')
  const [streamContent, setStreamContent] = useState('')
  const [liveTools, setLiveTools] = useState<LiveToolCard[]>([])
  const [pendingChangeSet, setPendingChangeSet] = useState<TxChangeSet | null>(null)
  const [selectedItemIds, setSelectedItemIds] = useState<Record<string, boolean>>({})
  const [rejectFeedback, setRejectFeedback] = useState('')
  const [showRejectBox, setShowRejectBox] = useState(false)
  const [pendingQuestion, setPendingQuestion] = useState<{ question: string; options?: string[] } | null>(null)
  const [questionReply, setQuestionReply] = useState('')

  // Layout tabs & views
  const [activePage, setActivePage] = useState<'workbench' | 'appconfig'>('workbench')
  const [leftTab, setLeftTab] = useState<'files' | 'sessions' | 'tx'>('files')
  const [rightTab, setRightTab] = useState<'diff' | 'trace'>('diff')
  const [toast, setToast] = useState<string | null>(null)
  const [thinkingExpanded, setThinkingExpanded] = useState(true)
  const [backendOffline, setBackendOffline] = useState(false)

  const unsubRef = useRef<(() => void) | null>(null)
  const chatEndRef = useRef<HTMLDivElement | null>(null)

  const showToast = useCallback((text: string) => {
    setToast(text)
    setTimeout(() => setToast((cur) => (cur === text ? null : cur)), 4000)
  }, [])

  const activeWs = useMemo(() => workspaces.find((w) => w.id === activeWsId) || null, [workspaces, activeWsId])

  const stagedBadges = useMemo(() => {
    const map: Record<string, TxOpType> = {}
    if (pendingChangeSet?.status === 'pending') {
      for (const it of pendingChangeSet.items || []) {
        const key = it.source_path || it.target_path
        if (key) map[key] = it.op_type
      }
    }
    return map
  }, [pendingChangeSet])

  const refreshWorkspaceData = useCallback(
    async (wsId: string) => {
      if (!wsId) return
      const [tree, sessList, txList] = await Promise.all([
        client.getWorkspaceFiles(wsId),
        client.listSessions(wsId),
        client.listTransactions(wsId),
      ])
      setFileTree(tree)
      setSessions(sessList)
      setTransactions(txList)

      const pendingTx = txList.find((t) => t.status === 'pending') || null
      if (pendingTx) {
        setPendingChangeSet(pendingTx)
        const initSel: Record<string, boolean> = {}
        for (const it of pendingTx.items || []) initSel[it.id] = it.approved
        setSelectedItemIds(initSel)
      }

      if (sessList.length > 0) {
        setActiveSessionId((prev) => (sessList.some((s) => s.id === prev) ? prev : sessList[0].id))
      } else {
        const created = await client.createSession(wsId, '新会话')
        setSessions([created])
        setActiveSessionId(created.id)
      }
    },
    [client]
  )

  // Initial load on mode change
  useEffect(() => {
    let cancelled = false
    setBackendOffline(false)
    setPendingChangeSet(null)
    setActiveRun(null)
    setRunSteps([])
    setMessages([])
    setPreviewFile(null)

    ;(async () => {
      try {
        const [cfg, wsList] = await Promise.all([client.getConfig(), client.listWorkspaces()])
        if (cancelled) return
        setConfig(cfg)
        setWorkspaces(wsList)
        if (wsList.length > 0) {
          setActiveWsId(wsList[0].id)
          await refreshWorkspaceData(wsList[0].id)
        } else {
          setActiveWsId('')
          setFileTree([])
          setSessions([])
          setTransactions([])
        }
      } catch {
        if (!cancelled && mode === 'live') {
          setBackendOffline(true)
        }
      }
    })()

    return () => {
      cancelled = true
      unsubRef.current?.()
    }
  }, [client, mode, refreshWorkspaceData])

  // Load messages & latest run when session switches
  useEffect(() => {
    if (!activeSessionId) return
    let cancelled = false
    ;(async () => {
      try {
        const [msgs, runs] = await Promise.all([
          client.listMessages(activeSessionId),
          client.listRuns(activeSessionId),
        ])
        if (cancelled) return
        setMessages(msgs)
        setStreamThinking('')
        setStreamContent('')
        setLiveTools([])
        if (runs.length > 0) {
          const latest = runs[0]
          setActiveRun(latest)
          const steps = await client.listRunSteps(latest.id)
          if (!cancelled) setRunSteps(steps)
          if (latest.pending_question) {
            try {
              setPendingQuestion(JSON.parse(latest.pending_question))
            } catch {
              setPendingQuestion(null)
            }
          } else {
            setPendingQuestion(null)
          }
        } else {
          setActiveRun(null)
          setRunSteps([])
          setPendingQuestion(null)
        }
      } catch {
        // ignore transient error
      }
    })()
    return () => {
      cancelled = true
    }
  }, [activeSessionId, client])

  useEffect(() => {
    chatEndRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [messages, streamContent, liveTools])

  const attachRunStream = useCallback(
    (run: Run, sessionId: string, wsId: string) => {
      unsubRef.current?.()
      setActiveRun(run)
      setStreamThinking('')
      setStreamContent('')
      setLiveTools([])
      setPendingQuestion(null)

      const unsub = client.subscribeRunEvents(
        run.id,
        (ev: StreamEvent) => {
          if (ev.type === 'thinking_delta') {
            setStreamThinking((prev) => prev + String(ev.payload.delta || ''))
          } else if (ev.type === 'content_delta') {
            setStreamContent((prev) => prev + String(ev.payload.delta || ''))
          } else if (ev.type === 'tool_start') {
            const tc = ev.payload.tool_call as { function?: { name?: string; arguments?: string } } | undefined
            const stepIndex = Number(ev.payload.step_index || 0)
            setLiveTools((prev) => [
              ...prev,
              {
                stepIndex,
                toolName: tc?.function?.name || 'tool',
                args: tc?.function?.arguments || '{}',
                status: 'running',
              },
            ])
          } else if (ev.type === 'tool_end') {
            const stepIndex = Number(ev.payload.step_index || 0)
            setLiveTools((prev) =>
              prev.map((t) =>
                t.stepIndex === stepIndex
                  ? {
                      ...t,
                      status: 'ok',
                      output: String(ev.payload.output || ''),
                      durationMs: Number(ev.payload.duration_ms || 0),
                    }
                  : t
              )
            )
            void client.listRunSteps(run.id).then(setRunSteps).catch(() => {})
          } else if (ev.type === 'validation_retry') {
            const stepIndex = Number(ev.payload.step_index || 0)
            setLiveTools((prev) => {
              const exists = prev.some((t) => t.stepIndex === stepIndex)
              if (exists) {
                return prev.map((t) =>
                  t.stepIndex === stepIndex ? { ...t, status: 'retry', output: String(ev.payload.error || '') } : t
                )
              }
              return [
                ...prev,
                {
                  stepIndex,
                  toolName: String(ev.payload.tool_name || 'tool'),
                  args: '',
                  output: String(ev.payload.error || ''),
                  status: 'retry',
                },
              ]
            })
            void client.listRunSteps(run.id).then(setRunSteps).catch(() => {})
          } else if (ev.type === 'run_usage') {
            setActiveRun((prev) =>
              prev
                ? {
                    ...prev,
                    prompt_tokens: Number(ev.payload.prompt_tokens || prev.prompt_tokens),
                    cached_tokens: Number(ev.payload.cached_tokens || prev.cached_tokens),
                    completion_tokens: Number(ev.payload.completion_tokens || prev.completion_tokens),
                    total_steps: Number(ev.payload.total_steps || prev.total_steps),
                  }
                : prev
            )
          } else if (ev.type === 'approval_required') {
            const cs = ev.payload.changeset as TxChangeSet
            setPendingChangeSet(cs)
            const sel: Record<string, boolean> = {}
            for (const it of cs.items || []) sel[it.id] = it.approved
            setSelectedItemIds(sel)
            setRightTab('diff')
            void client.listTransactions(wsId).then(setTransactions).catch(() => {})
          } else if (ev.type === 'user_input_required') {
            const q = ev.payload.question as { question: string; options?: string[] }
            setPendingQuestion(q)
          } else if (ev.type === 'run_status') {
            const st = ev.payload.status as RunStatus
            setActiveRun((prev) =>
              prev
                ? {
                    ...prev,
                    status: st,
                    error_message: String(ev.payload.error_message || prev.error_message || ''),
                    duration_ms: Number(ev.payload.duration_ms || prev.duration_ms),
                  }
                : prev
            )
            if (st !== 'running') {
              void Promise.all([
                client.listMessages(sessionId),
                client.listRunSteps(run.id),
                client.listTransactions(wsId),
              ]).then(([msgs, steps, txs]) => {
                setMessages(msgs)
                setRunSteps(steps)
                setTransactions(txs)
                setStreamContent('')
                setStreamThinking('')
              })
            }
          } else if (ev.type === 'run_error') {
            showToast('运行失败: ' + String(ev.payload.error || 'unknown error'))
          }
        },
        () => {
          void client.listRunSteps(run.id).then(setRunSteps).catch(() => {})
        }
      )
      unsubRef.current = unsub
    },
    [client, showToast]
  )

  const handleSend = async (customText?: string) => {
    const text = (customText ?? input).trim()
    if (!text || !activeSessionId || !activeWsId) return
    if (mode === 'live' && config && !config.has_api_key) {
      setActivePage('appconfig')
      showToast('请先在 AppConfig 配置中心填入 DeepSeek API Key 并发布')
      return
    }
    setInput('')
    try {
      const run = await client.sendMessage(activeSessionId, text, thinkingMode)
      const msgs = await client.listMessages(activeSessionId)
      setMessages(msgs)
      attachRunStream(run, activeSessionId, activeWsId)
    } catch (err) {
      showToast('发送失败: ' + (err as Error).message)
    }
  }

  const handleApprove = async () => {
    if (!pendingChangeSet) return
    const ids = (pendingChangeSet.items || []).filter((i) => selectedItemIds[i.id]).map((i) => i.id)
    if (ids.length === 0) {
      showToast('请至少勾选一项变更')
      return
    }
    try {
      const committed = await client.approveTransaction(pendingChangeSet.id, ids)
      setPendingChangeSet(committed)
      setActiveRun((prev) => (prev ? { ...prev, status: 'completed' } : prev))
      await refreshWorkspaceData(activeWsId)
      showToast(`事务 ${committed.id} 已快照备份并原子提交！可随时在左侧「事务」栏一键回滚。`)
    } catch (err) {
      showToast('提交失败: ' + (err as Error).message)
    }
  }

  const handleReject = async () => {
    if (!pendingChangeSet) return
    try {
      const { transaction, replan_run } = await client.rejectTransaction(pendingChangeSet.id, rejectFeedback)
      setPendingChangeSet(transaction)
      setRejectFeedback('')
      setShowRejectBox(false)
      await refreshWorkspaceData(activeWsId)
      if (replan_run) {
        attachRunStream(replan_run, activeSessionId, activeWsId)
        showToast('已拒绝变更并按你的反馈启动重新规划')
      } else {
        showToast('已拒绝并丢弃本次变更计划')
      }
    } catch (err) {
      showToast('操作失败: ' + (err as Error).message)
    }
  }

  const handleRollback = async (txId: string) => {
    try {
      await client.rollbackTransaction(txId)
      await refreshWorkspaceData(activeWsId)
      if (previewFile && activeWsId) {
        client.readWorkspaceFile(activeWsId, previewFile.path).then(setPreviewFile).catch(() => setPreviewFile(null))
      }
      showToast(`事务 ${txId} 已 100% 字节级回滚至提交前状态！`)
    } catch (err) {
      showToast('回滚失败: ' + (err as Error).message)
    }
  }

  const handleReplyQuestion = async (ans: string) => {
    if (!activeRun || !ans.trim()) return
    try {
      const nextRun = await client.replyToRun(activeRun.id, ans.trim())
      setPendingQuestion(null)
      setQuestionReply('')
      const msgs = await client.listMessages(activeSessionId)
      setMessages(msgs)
      attachRunStream(nextRun, activeSessionId, activeWsId)
    } catch (err) {
      showToast('回复失败: ' + (err as Error).message)
    }
  }

  const handleSelectFile = async (relPath: string) => {
    if (!activeWsId) return
    try {
      const doc = await client.readWorkspaceFile(activeWsId, relPath)
      setPreviewFile(doc)
    } catch (err) {
      showToast('读取文件失败: ' + (err as Error).message)
    }
  }

  const totalTokens = (activeRun?.prompt_tokens || 0) + (activeRun?.completion_tokens || 0)
  const estCostCNY = activeRun
    ? (((activeRun.prompt_tokens - activeRun.cached_tokens) * 0.15 +
        activeRun.cached_tokens * 0.003 +
        activeRun.completion_tokens * 0.6) /
        1_000_000) *
      7.2
    : 0

  const currentStatus: RunStatus = activeRun?.status || 'idle'
  const isRunning = currentStatus === 'running'

  const visibleMessages = useMemo(
    () => messages.filter((m) => m.role === 'user' || (m.role === 'assistant' && (m.content || m.reasoning_content))),
    [messages]
  )

  return (
    <div className="flex h-screen flex-col overflow-hidden bg-zinc-950 text-zinc-100">
      {/* Top Header Bar */}
      <header className="flex h-13 shrink-0 items-center justify-between border-b border-zinc-800/90 bg-zinc-950/95 px-4">
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2">
            <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-indigo-600/90 shadow-inner">
              <ShieldCheck className="h-4 w-4 text-white" />
            </div>
            <span className="text-sm font-semibold tracking-tight text-zinc-100">PersonalAgent</span>
          </div>

          {/* Primary Page Switcher: Workbench vs Local AppConfig */}
          <nav className="flex items-center rounded-lg border border-zinc-800 bg-zinc-900 p-0.5 text-xs">
            <button
              onClick={() => setActivePage('workbench')}
              className={`flex items-center gap-1.5 rounded-md px-2.5 py-1 font-medium transition ${
                activePage === 'workbench' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              <Sparkles className="h-3.5 w-3.5 text-indigo-400" /> 工作台
            </button>
            <button
              onClick={() => setActivePage('appconfig')}
              className={`flex items-center gap-1.5 rounded-md px-2.5 py-1 font-medium transition ${
                activePage === 'appconfig' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              <Sliders className="h-3.5 w-3.5 text-emerald-400" />
              AppConfig
              {config?.version && (
                <span className="rounded bg-zinc-700/70 px-1 font-mono text-[10px] text-zinc-300">v{config.version}</span>
              )}
            </button>
          </nav>

          {/* Mode Toggle Pill */}
          <div className="flex items-center rounded-lg border border-zinc-800 bg-zinc-900 p-0.5 text-[11px]">
            <button
              onClick={() => setMode('live')}
              className={`rounded-md px-2 py-0.5 font-medium transition ${
                mode === 'live' ? 'bg-zinc-800 text-emerald-300' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              Live Go
            </button>
            <button
              onClick={() => setMode('demo')}
              className={`rounded-md px-2 py-0.5 font-medium transition ${
                mode === 'demo' ? 'bg-indigo-600/30 text-indigo-300' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              Playground
            </button>
          </div>

          {/* Workspace Selector */}
          <div className="hidden items-center gap-2 md:flex">
            <FolderGit2 className="h-3.5 w-3.5 text-zinc-500" />
            <select
              value={activeWsId}
              onChange={(e) => {
                setActiveWsId(e.target.value)
                void refreshWorkspaceData(e.target.value)
              }}
              className="max-w-[200px] truncate rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 focus:border-indigo-500 focus:outline-none"
            >
              {workspaces.length === 0 && <option value="">未挂载工作空间</option>}
              {workspaces.map((ws) => (
                <option key={ws.id} value={ws.id}>
                  {ws.name} ({ws.file_count} .md)
                </option>
              ))}
            </select>
            {activeWs && (
              <button
                onClick={async () => {
                  const res = await client.reindexWorkspace(activeWs.id)
                  await refreshWorkspaceData(activeWs.id)
                  showToast(`FTS5 索引已同步：共 ${res.total_files} 篇 Markdown（更新 ${res.indexed_files} 篇）`)
                }}
                title="重建 Markdown FTS5 索引"
                className="rounded-md border border-zinc-800 p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-200"
              >
                <RefreshCw className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        </div>

        {/* Right Status Telemetry */}
        <div className="flex items-center gap-2.5">
          {/* Model + Thinking Toggle */}
          <button
            onClick={() => setThinkingMode((m) => (m === 'disabled' ? 'enabled' : 'disabled'))}
            title="切换 DeepSeek 深度思考模式（关闭时延迟最低）"
            className={`flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs transition ${
              thinkingMode === 'enabled'
                ? 'border-purple-500/40 bg-purple-500/15 text-purple-200'
                : 'border-zinc-800 bg-zinc-900 text-zinc-400 hover:text-zinc-200'
            }`}
          >
            <Brain className="h-3.5 w-3.5" />
            <span>{config?.model || 'deepseek-flash'}</span>
            <span className="text-[10px] opacity-75">{thinkingMode === 'enabled' ? '思考:开' : '极速'}</span>
          </button>

          {/* Token Telemetry */}
          <div className="hidden items-center gap-1.5 rounded-lg border border-zinc-800 bg-zinc-900/70 px-2.5 py-1 font-mono text-[11px] text-zinc-400 lg:flex">
            <span>{totalTokens.toLocaleString()} tok</span>
            <span className="text-zinc-600">·</span>
            <span>¥{estCostCNY.toFixed(4)}</span>
          </div>

          {/* FSM Status Badge */}
          <span className={`rounded-md border px-2 py-1 text-[10px] font-bold tracking-wider ${statusBadgeMap[currentStatus].cls}`}>
            {statusBadgeMap[currentStatus].label}
          </span>

          {isRunning && activeRun && (
            <button
              onClick={() => client.cancelRun(activeRun.id)}
              className="flex items-center gap-1 rounded-md bg-rose-600/20 px-2.5 py-1 text-xs font-medium text-rose-300 hover:bg-rose-600/30"
            >
              <Square className="h-3 w-3 fill-current" /> 停止
            </button>
          )}

          <button
            onClick={() => setActivePage((p) => (p === 'appconfig' ? 'workbench' : 'appconfig'))}
            className={`rounded-lg border p-1.5 transition ${
              activePage === 'appconfig'
                ? 'border-indigo-500/50 bg-indigo-500/15 text-indigo-300'
                : 'border-zinc-800 bg-zinc-900 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100'
            }`}
            title="打开 Local AppConfig 动态配置中心"
          >
            <Settings className="h-4 w-4" />
          </button>
        </div>
      </header>

      {/* Offline Banner when Live Backend isn't reachable */}
      {backendOffline && mode === 'live' && (
        <div className="flex items-center justify-between border-b border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs text-amber-200">
          <span>未检测到本地 Go 后端服务（127.0.0.1:8080）。你可以启动本地 <code>pagent.exe</code>，或切换到免后端 Playground 模式体验完整交互。</span>
          <button
            onClick={() => setMode('demo')}
            className="rounded-md bg-indigo-600 px-3 py-1 text-xs font-medium text-white hover:bg-indigo-500"
          >
            切换到 Playground 模式
          </button>
        </div>
      )}

      {/* Main Area: Either Local AppConfig Page or 3-Pane Workbench */}
      {activePage === 'appconfig' ? (
        <AppConfigPage
          client={client}
          workspaces={workspaces}
          onConfigPublished={(snap) => {
            setConfig({
              version: snap.version,
              active_profile_id: snap.active_profile_id,
              provider: snap.active_llm.provider,
              base_url: snap.active_llm.base_url,
              model: snap.active_llm.model,
              strict_tools: snap.active_llm.strict_tools,
              has_api_key: snap.active_llm.has_api_key,
              masked_api_key: snap.active_llm.masked_api_key,
            })
          }}
          onWorkspacesChanged={async () => {
            const list = await client.listWorkspaces()
            setWorkspaces(list)
            if (list.length > 0) {
              const targetId = list.some((w) => w.id === activeWsId) ? activeWsId : list[0].id
              setActiveWsId(targetId)
              await refreshWorkspaceData(targetId)
            } else {
              setActiveWsId('')
              setFileTree([])
            }
          }}
          showToast={showToast}
        />
      ) : (
      <div className="flex min-h-0 flex-1 overflow-hidden">
        {/* Left Sidebar */}
        <aside className="flex w-64 shrink-0 flex-col border-r border-zinc-800/90 bg-zinc-950">
          <div className="grid grid-cols-3 border-b border-zinc-800 p-1.5 text-xs">
            <button
              onClick={() => setLeftTab('files')}
              className={`flex items-center justify-center gap-1 rounded-md py-1.5 font-medium transition ${
                leftTab === 'files' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              <FileCode2 className="h-3.5 w-3.5" /> 文件
            </button>
            <button
              onClick={() => setLeftTab('sessions')}
              className={`flex items-center justify-center gap-1 rounded-md py-1.5 font-medium transition ${
                leftTab === 'sessions' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              <Layers className="h-3.5 w-3.5" /> 会话
            </button>
            <button
              onClick={() => setLeftTab('tx')}
              className={`flex items-center justify-center gap-1 rounded-md py-1.5 font-medium transition ${
                leftTab === 'tx' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              <History className="h-3.5 w-3.5" /> 事务
            </button>
          </div>

          <div className="flex-1 overflow-y-auto p-2">
            {leftTab === 'files' && (
              <>
                {!activeWs && (
                  <div className="p-3 text-center">
                    <p className="mb-2 text-xs text-zinc-500">先挂载一个本地 Markdown 目录</p>
                    <button
                      onClick={() => setActivePage('appconfig')}
                      className="rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
                    >
                      + 去 AppConfig 挂载工作空间
                    </button>
                  </div>
                )}
                {activeWs && (
                  <FileTree
                    nodes={fileTree}
                    selectedPath={previewFile?.path || null}
                    stagedBadges={stagedBadges}
                    onSelectFile={handleSelectFile}
                  />
                )}
              </>
            )}

            {leftTab === 'sessions' && (
              <div className="space-y-1.5">
                <button
                  disabled={!activeWsId}
                  onClick={async () => {
                    const s = await client.createSession(activeWsId, '新会话')
                    setSessions((prev) => [s, ...prev])
                    setActiveSessionId(s.id)
                  }}
                  className="flex w-full items-center justify-center gap-1.5 rounded-lg border border-dashed border-zinc-700 py-2 text-xs text-zinc-300 hover:border-indigo-500 hover:text-indigo-300 disabled:opacity-40"
                >
                  <MessageSquarePlus className="h-3.5 w-3.5" /> 新建会话
                </button>
                {sessions.map((s) => (
                  <button
                    key={s.id}
                    onClick={() => setActiveSessionId(s.id)}
                    className={`w-full rounded-lg px-3 py-2 text-left text-xs transition ${
                      s.id === activeSessionId
                        ? 'bg-indigo-500/15 text-indigo-200 ring-1 ring-indigo-500/30'
                        : 'text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200'
                    }`}
                  >
                    <div className="truncate font-medium">{s.title}</div>
                    <div className="mt-0.5 text-[10px] text-zinc-500">{new Date(s.updated_at).toLocaleString()}</div>
                  </button>
                ))}
              </div>
            )}

            {leftTab === 'tx' && (
              <div className="space-y-2">
                {transactions.length === 0 && (
                  <div className="px-2 py-8 text-center text-xs text-zinc-500">暂无事务记录</div>
                )}
                {transactions.map((tx) => (
                  <div key={tx.id} className="rounded-lg border border-zinc-800 bg-zinc-900/60 p-2.5 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="font-mono text-[11px] font-semibold text-zinc-200">{tx.id}</span>
                      <span
                        className={`rounded px-1.5 py-0.5 text-[10px] font-medium ${
                          tx.status === 'committed'
                            ? 'bg-emerald-500/15 text-emerald-300'
                            : tx.status === 'pending'
                            ? 'bg-amber-500/15 text-amber-300'
                            : tx.status === 'rolled_back'
                            ? 'bg-purple-500/15 text-purple-300'
                            : 'bg-zinc-800 text-zinc-400'
                        }`}
                      >
                        {tx.status}
                      </span>
                    </div>
                    <p className="mt-1 line-clamp-2 text-[11px] text-zinc-400">{tx.summary}</p>
                    <div className="mt-2 flex items-center justify-between">
                      <button
                        onClick={() => {
                          setPendingChangeSet(tx)
                          setRightTab('diff')
                        }}
                        className="text-[11px] text-indigo-400 hover:text-indigo-300"
                      >
                        查看 {(tx.items || []).length} 项 Diff
                      </button>
                      {tx.status === 'committed' && (
                        <button
                          onClick={() => handleRollback(tx.id)}
                          className="flex items-center gap-1 rounded bg-rose-500/15 px-2 py-0.5 text-[11px] font-medium text-rose-300 hover:bg-rose-500/25"
                        >
                          <RotateCcw className="h-3 w-3" /> 一键回滚
                        </button>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </aside>

        {/* Center Chat & Agent Stream Pane */}
        <main className="flex min-w-0 flex-1 flex-col bg-zinc-950">
          {/* Optional Inline File Preview Drawer */}
          {previewFile && (
            <div className="max-h-56 shrink-0 overflow-hidden border-b border-zinc-800 bg-zinc-900/50">
              <div className="flex items-center justify-between border-b border-zinc-800/80 px-4 py-2 text-xs">
                <span className="font-mono text-indigo-300">{previewFile.path}</span>
                <button
                  onClick={() => setPreviewFile(null)}
                  className="rounded p-0.5 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-200"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
              <pre className="max-h-44 overflow-auto px-4 py-2.5 font-mono text-xs leading-relaxed text-zinc-300">
                {previewFile.content}
              </pre>
            </div>
          )}

          {/* Chat Feed */}
          <div className="flex-1 space-y-4 overflow-y-auto px-5 py-5">
            {visibleMessages.length === 0 && !streamContent && liveTools.length === 0 && (
              <div className="mx-auto mt-10 max-w-xl text-center">
                <div className="mx-auto mb-3 flex h-11 w-11 items-center justify-center rounded-2xl border border-indigo-500/30 bg-indigo-500/10">
                  <Sparkles className="h-5 w-5 text-indigo-400" />
                </div>
                <h1 className="text-base font-semibold text-zinc-100">事务安全型 Markdown 工作空间 Agent</h1>
                <p className="mt-1.5 text-xs leading-relaxed text-zinc-400">
                  所有只读检索自动完成；所有写操作统一暂存至 ChangeSet，经你查看 Diff 批准后才快照落盘，随时支持字节级一键回滚。
                </p>
                <div className="mt-6 space-y-2 text-left">
                  {QUICK_PROMPTS.map((p, idx) => (
                    <button
                      key={idx}
                      onClick={() => void handleSend(p)}
                      className="flex w-full items-center justify-between gap-3 rounded-xl border border-zinc-800 bg-zinc-900/50 px-3.5 py-2.5 text-xs text-zinc-300 transition hover:border-indigo-500/50 hover:bg-zinc-900"
                    >
                      <span>{p}</span>
                      <Play className="h-3.5 w-3.5 shrink-0 text-indigo-400" />
                    </button>
                  ))}
                </div>
              </div>
            )}

            {visibleMessages.map((m) => (
              <div key={m.id} className={`flex gap-3 ${m.role === 'user' ? 'justify-end' : 'justify-start'}`}>
                {m.role !== 'user' && (
                  <div className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-zinc-800 bg-zinc-900">
                    <Bot className="h-4 w-4 text-indigo-400" />
                  </div>
                )}
                <div
                  className={`max-w-[82%] rounded-2xl px-4 py-2.5 text-xs leading-relaxed ${
                    m.role === 'user'
                      ? 'bg-indigo-600 text-white'
                      : 'border border-zinc-800/90 bg-zinc-900/70 text-zinc-200'
                  }`}
                >
                  {m.reasoning_content && (
                    <details className="mb-2 rounded-lg border border-purple-500/20 bg-purple-950/20 px-2.5 py-1.5 text-[11px] text-purple-200/80">
                      <summary className="cursor-pointer font-medium text-purple-300">深度思考过程</summary>
                      <div className="mt-1 whitespace-pre-wrap">{m.reasoning_content}</div>
                    </details>
                  )}
                  <div className="whitespace-pre-wrap">{m.content}</div>
                </div>
                {m.role === 'user' && (
                  <div className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-zinc-800">
                    <User className="h-4 w-4 text-zinc-300" />
                  </div>
                )}
              </div>
            ))}

            {/* Live Streaming Agent Activity */}
            {(isRunning || streamThinking || streamContent || liveTools.length > 0) && (
              <div className="flex gap-3">
                <div className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-indigo-500/40 bg-indigo-500/10">
                  <Bot className="h-4 w-4 text-indigo-400" />
                </div>
                <div className="min-w-0 flex-1 space-y-2">
                  {streamThinking && (
                    <div className="rounded-xl border border-purple-500/25 bg-purple-950/20 p-3 text-xs text-purple-200/90">
                      <button
                        onClick={() => setThinkingExpanded(!thinkingExpanded)}
                        className="flex items-center gap-1.5 text-[11px] font-semibold text-purple-300"
                      >
                        {thinkingExpanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                        <Brain className="h-3.5 w-3.5" /> DeepSeek Thinking 推理链
                      </button>
                      {thinkingExpanded && <div className="mt-1.5 whitespace-pre-wrap leading-relaxed">{streamThinking}</div>}
                    </div>
                  )}

                  {liveTools.length > 0 && (
                    <div className="space-y-1.5">
                      {liveTools.map((tc) => (
                        <button
                          key={`${tc.stepIndex}-${tc.toolName}`}
                          onClick={() => setRightTab('trace')}
                          className={`flex w-full items-center justify-between rounded-lg border px-3 py-1.5 text-left text-xs transition ${
                            tc.status === 'retry'
                              ? 'border-amber-500/40 bg-amber-500/10 text-amber-200'
                              : tc.status === 'ok'
                              ? 'border-zinc-800 bg-zinc-900/70 text-zinc-300 hover:border-zinc-700'
                              : 'border-indigo-500/40 bg-indigo-500/10 text-indigo-200'
                          }`}
                        >
                          <span className="flex items-center gap-2 font-mono">
                            {tc.status === 'retry' ? (
                              <AlertTriangle className="h-3.5 w-3.5 text-amber-400" />
                            ) : (
                              <Wrench className="h-3.5 w-3.5 text-indigo-400" />
                            )}
                            <span>{tc.toolName}</span>
                            {tc.status === 'retry' && (
                              <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px]">校验失败 → 自动自愈重试</span>
                            )}
                          </span>
                          <span className="font-mono text-[11px] text-zinc-500">
                            {tc.status === 'running' ? '执行中...' : `${tc.durationMs ?? 0}ms`}
                          </span>
                        </button>
                      ))}
                    </div>
                  )}

                  {streamContent && (
                    <div className="rounded-2xl border border-zinc-800 bg-zinc-900/80 px-4 py-2.5 text-xs leading-relaxed text-zinc-200 whitespace-pre-wrap">
                      {streamContent}
                    </div>
                  )}
                </div>
              </div>
            )}

            {/* Interactive ask_user Clarification Card */}
            {pendingQuestion && (
              <div className="mx-auto max-w-xl rounded-xl border border-sky-500/40 bg-sky-950/20 p-4 text-xs">
                <div className="font-semibold text-sky-300">Agent 请求澄清（AWAITING_INPUT）</div>
                <p className="mt-1.5 text-zinc-200">{pendingQuestion.question}</p>
                {pendingQuestion.options && pendingQuestion.options.length > 0 && (
                  <div className="mt-3 flex flex-wrap gap-2">
                    {pendingQuestion.options.map((opt) => (
                      <button
                        key={opt}
                        onClick={() => void handleReplyQuestion(opt)}
                        className="rounded-lg border border-sky-500/40 bg-sky-500/15 px-3 py-1.5 text-sky-200 hover:bg-sky-500/25"
                      >
                        {opt}
                      </button>
                    ))}
                  </div>
                )}
                <div className="mt-3 flex gap-2">
                  <input
                    value={questionReply}
                    onChange={(e) => setQuestionReply(e.target.value)}
                    placeholder="或输入你的自定义回答..."
                    className="flex-1 rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                  />
                  <button
                    onClick={() => void handleReplyQuestion(questionReply)}
                    className="rounded-lg bg-sky-600 px-3 py-1.5 font-medium text-white hover:bg-sky-500"
                  >
                    继续执行
                  </button>
                </div>
              </div>
            )}

            <div ref={chatEndRef} />
          </div>

          {/* Input Composer */}
          <div className="border-t border-zinc-800/90 p-4">
            <div className="flex items-end gap-2 rounded-xl border border-zinc-800 bg-zinc-900/80 p-2 focus-within:border-indigo-500/60">
              <textarea
                rows={2}
                value={input}
                onChange={(e) => setInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.shiftKey) {
                    e.preventDefault()
                    void handleSend()
                  }
                }}
                placeholder="输入 Markdown 整理、标签补全、归档或检索任务... (Enter 发送，Shift+Enter 换行)"
                disabled={isRunning || !activeWsId}
                className="flex-1 resize-none bg-transparent px-2 py-1 text-xs text-zinc-100 placeholder-zinc-500 focus:outline-none disabled:opacity-50"
              />
              <button
                onClick={() => void handleSend()}
                disabled={isRunning || !input.trim() || !activeWsId}
                className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-indigo-600 text-white transition hover:bg-indigo-500 disabled:opacity-40"
              >
                <Send className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </main>

        {/* Right Inspector Pane (Diff Approval & Execution Trace) */}
        <aside className="flex w-[420px] shrink-0 flex-col border-l border-zinc-800/90 bg-zinc-950 xl:w-[460px]">
          <div className="grid grid-cols-2 border-b border-zinc-800 p-1.5 text-xs">
            <button
              onClick={() => setRightTab('diff')}
              className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium transition ${
                rightTab === 'diff' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              <GitCompare className="h-3.5 w-3.5" />
              Diff 审批
              {pendingChangeSet?.status === 'pending' && (
                <span className="rounded-full bg-amber-500/25 px-1.5 text-[10px] font-bold text-amber-300">
                  {(pendingChangeSet.items || []).length}
                </span>
              )}
            </button>
            <button
              onClick={() => setRightTab('trace')}
              className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium transition ${
                rightTab === 'trace' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
              }`}
            >
              <Activity className="h-3.5 w-3.5" />
              执行 Trace ({runSteps.length})
            </button>
          </div>

          <div className="flex-1 overflow-y-auto p-3.5">
            {rightTab === 'diff' && (
              <>
                {!pendingChangeSet ? (
                  <div className="flex h-full flex-col items-center justify-center text-center text-xs text-zinc-500">
                    <ShieldCheck className="mb-2 h-8 w-8 text-zinc-700" />
                    <p>当前没有待审批的变更集</p>
                    <p className="mt-1 text-[11px] text-zinc-600">当 Agent 提议修改/归档文件时，将在此渲染红绿 Diff</p>
                  </div>
                ) : (
                  <div className="space-y-3">
                    <div className="rounded-xl border border-zinc-800 bg-zinc-900/70 p-3">
                      <div className="flex items-center justify-between">
                        <span className="font-mono text-xs font-semibold text-zinc-100">{pendingChangeSet.id}</span>
                        <span className="rounded bg-zinc-800 px-2 py-0.5 text-[10px] uppercase text-zinc-300">
                          {pendingChangeSet.status}
                        </span>
                      </div>
                      <p className="mt-1 text-[11px] text-zinc-400">{pendingChangeSet.summary}</p>

                      {pendingChangeSet.status === 'pending' && (
                        <div className="mt-3 space-y-2">
                          <div className="flex gap-2">
                            <button
                              onClick={() => void handleApprove()}
                              className="flex flex-1 items-center justify-center gap-1.5 rounded-lg bg-emerald-600 py-1.5 text-xs font-medium text-white hover:bg-emerald-500"
                            >
                              <Check className="h-3.5 w-3.5" /> 批准并快照提交
                            </button>
                            <button
                              onClick={() => setShowRejectBox((v) => !v)}
                              className="flex items-center justify-center gap-1 rounded-lg border border-zinc-700 bg-zinc-800 px-3 py-1.5 text-xs text-zinc-300 hover:bg-zinc-700"
                            >
                              <XCircle className="h-3.5 w-3.5" /> 拒绝
                            </button>
                          </div>

                          {showRejectBox && (
                            <div className="space-y-2 rounded-lg border border-zinc-800 bg-zinc-950 p-2.5">
                              <input
                                value={rejectFeedback}
                                onChange={(e) => setRejectFeedback(e.target.value)}
                                placeholder="可选：输入修改意见让 Agent 重新规划..."
                                className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 focus:border-indigo-500 focus:outline-none"
                              />
                              <button
                                onClick={() => void handleReject()}
                                className="w-full rounded bg-rose-600/80 py-1 text-xs font-medium text-white hover:bg-rose-500"
                              >
                                {rejectFeedback.trim() ? '拒绝并重规划' : '确认放弃本次变更'}
                              </button>
                            </div>
                          )}
                        </div>
                      )}

                      {pendingChangeSet.status === 'committed' && (
                        <button
                          onClick={() => void handleRollback(pendingChangeSet.id)}
                          className="mt-3 flex w-full items-center justify-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/15 py-1.5 text-xs font-medium text-rose-200 hover:bg-rose-500/25"
                        >
                          <RotateCcw className="h-3.5 w-3.5" /> 一键回滚本次事务
                        </button>
                      )}
                    </div>

                    {/* ChangeSet Items */}
                    {(pendingChangeSet.items || []).map((item) => {
                      let backlinks: string[] = []
                      try {
                        backlinks = JSON.parse(item.backlink_warnings_json || '[]')
                      } catch {
                        backlinks = []
                      }
                      const checked = selectedItemIds[item.id] ?? item.approved

                      return (
                        <div key={item.id} className="space-y-2 rounded-xl border border-zinc-800 bg-zinc-900/40 p-3">
                          <div className="flex items-start justify-between gap-2">
                            <label className="flex min-w-0 cursor-pointer items-center gap-2 text-xs">
                              {pendingChangeSet.status === 'pending' && (
                                <input
                                  type="checkbox"
                                  checked={checked}
                                  onChange={(e) =>
                                    setSelectedItemIds((prev) => ({ ...prev, [item.id]: e.target.checked }))
                                  }
                                  className="rounded border-zinc-700 bg-zinc-950 accent-emerald-500"
                                />
                              )}
                              <span className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-bold uppercase ${opBadgeCls[item.op_type]}`}>
                                {item.op_type}
                              </span>
                              <span className="truncate font-mono text-[11px] text-zinc-200">
                                {item.op_type === 'move'
                                  ? `${item.source_path} → ${item.target_path}`
                                  : item.target_path || item.source_path}
                              </span>
                            </label>
                            <span className="shrink-0 text-[10px] text-zinc-500">{item.apply_status}</span>
                          </div>

                          {backlinks.length > 0 && (
                            <div className="flex items-center gap-1.5 rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-200">
                              <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-400" />
                              <span>反向链接警告：被 {backlinks.join(', ')} 引用</span>
                            </div>
                          )}

                          <DiffViewer diff={item.unified_diff} />
                        </div>
                      )
                    })}
                  </div>
                )}
              </>
            )}

            {rightTab === 'trace' && (
              <div className="space-y-2.5">
                {runSteps.length === 0 && (
                  <div className="py-12 text-center text-xs text-zinc-500">发送任务后将在此实时展示完整执行链路</div>
                )}
                {runSteps.map((step) => (
                  <details
                    key={step.id}
                    className={`rounded-xl border p-3 text-xs ${
                      step.step_type === 'validation_retry'
                        ? 'border-amber-500/35 bg-amber-950/15'
                        : step.status === 'error'
                        ? 'border-rose-500/35 bg-rose-950/15'
                        : 'border-zinc-800 bg-zinc-900/50'
                    }`}
                  >
                    <summary className="flex cursor-pointer items-center justify-between gap-2">
                      <span className="flex items-center gap-2 font-medium">
                        {step.step_type === 'validation_retry' ? (
                          <AlertTriangle className="h-3.5 w-3.5 text-amber-400" />
                        ) : step.status === 'ok' ? (
                          <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" />
                        ) : (
                          <XCircle className="h-3.5 w-3.5 text-rose-400" />
                        )}
                        <span className="font-mono text-[11px] text-zinc-200">
                          #{step.step_index} {step.tool_name || step.step_type}
                        </span>
                      </span>
                      <span className="font-mono text-[10px] text-zinc-500">{step.duration_ms}ms</span>
                    </summary>
                    <div className="mt-2.5 space-y-2 border-t border-zinc-800/80 pt-2 font-mono text-[11px]">
                      {step.input_json && (
                        <div>
                          <div className="mb-0.5 flex items-center gap-1 text-[10px] text-zinc-500">
                            <Terminal className="h-3 w-3" /> INPUT
                          </div>
                          <pre className="max-h-32 overflow-auto rounded bg-zinc-950 p-2 text-zinc-300">{step.input_json}</pre>
                        </div>
                      )}
                      {step.output_text && (
                        <div>
                          <div className="mb-0.5 text-[10px] text-zinc-500">OUTPUT</div>
                          <pre className="max-h-40 overflow-auto rounded bg-zinc-950 p-2 text-zinc-400 whitespace-pre-wrap">
                            {step.output_text}
                          </pre>
                        </div>
                      )}
                    </div>
                  </details>
                ))}
              </div>
            )}
          </div>
        </aside>
      </div>
      )}

      {/* Toast Notification */}
      {toast && (
        <div className="fixed bottom-5 left-1/2 z-50 -translate-x-1/2 rounded-xl border border-zinc-700 bg-zinc-900 px-4 py-2.5 text-xs text-zinc-100 shadow-2xl">
          {toast}
        </div>
      )}
    </div>
  )
}
