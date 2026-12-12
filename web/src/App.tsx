import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Activity,
  Bot,
  Brain,
  MessageSquarePlus,
  Send,
  Sliders,
  Sparkles,
  Square,
  Trash2,
  User,
  Wrench,
} from 'lucide-react'
import { HttpAgentClient } from './api/httpClient'
import type {
  AppConfig,
  Message,
  Run,
  RunStatus,
  RunStep,
  Session,
  StreamEvent,
} from './api/types'
import { AppConfigPage } from './components/AppConfigPage'

interface LiveToolCard {
  stepIndex: number
  toolName: string
  args: string
  output?: string
  status: 'running' | 'ok' | 'retry'
  durationMs?: number
}

const statusBadgeMap: Record<RunStatus, { label: string; cls: string }> = {
  idle: { label: 'IDLE', cls: 'bg-zinc-800 text-zinc-400 border-zinc-700' },
  running: { label: 'RUNNING', cls: 'bg-indigo-500/20 text-indigo-300 border-indigo-500/40 animate-pulse' },
  awaiting_input: { label: 'AWAITING INPUT', cls: 'bg-sky-500/20 text-sky-300 border-sky-500/40' },
  completed: { label: 'COMPLETED', cls: 'bg-emerald-500/20 text-emerald-300 border-emerald-500/40' },
  failed: { label: 'FAILED', cls: 'bg-rose-500/20 text-rose-300 border-rose-500/40' },
  cancelled: { label: 'CANCELLED', cls: 'bg-zinc-800 text-zinc-400 border-zinc-700' },
}

export default function App() {
  const client = useMemo(() => new HttpAgentClient(), [])

  const [config, setConfig] = useState<AppConfig | null>(null)
  const [sessions, setSessions] = useState<Session[]>([])
  const [activeSessionId, setActiveSessionId] = useState<string>('')
  const [messages, setMessages] = useState<Message[]>([])
  const [thinkingMode, setThinkingMode] = useState<'disabled' | 'enabled'>('disabled')
  const [input, setInput] = useState('')

  const [activeRun, setActiveRun] = useState<Run | null>(null)
  const [runSteps, setRunSteps] = useState<RunStep[]>([])
  const [streamThinking, setStreamThinking] = useState('')
  const [streamContent, setStreamContent] = useState('')
  const [liveTools, setLiveTools] = useState<LiveToolCard[]>([])
  const [pendingQuestion, setPendingQuestion] = useState<{ question: string; options?: string[] } | null>(null)
  const [questionReply, setQuestionReply] = useState('')

  const [activePage, setActivePage] = useState<'workbench' | 'appconfig'>('workbench')
  const [toast, setToast] = useState<string | null>(null)
  const unsubRef = useRef<(() => void) | null>(null)
  const chatEndRef = useRef<HTMLDivElement | null>(null)

  const showToast = useCallback((text: string) => {
    setToast(text)
    setTimeout(() => setToast((cur) => (cur === text ? null : cur)), 4000)
  }, [])

  const loadSessions = useCallback(async () => {
    const list = await client.listSessions()
    setSessions(list)
    if (list.length > 0 && !activeSessionId) {
      setActiveSessionId(list[0].id)
    }
  }, [client, activeSessionId])

  useEffect(() => {
    client.getConfig().then(setConfig).catch(() => {})
    loadSessions().catch(() => {})
  }, [client, loadSessions])

  useEffect(() => {
    if (!activeSessionId) {
      setMessages([])
      return
    }
    client.listMessages(activeSessionId).then(setMessages).catch(() => {})
    client
      .listRuns(activeSessionId)
      .then((runs) => {
        if (runs.length > 0) {
          setActiveRun(runs[0])
          client.listRunSteps(runs[0].id).then(setRunSteps).catch(() => {})
        } else {
          setActiveRun(null)
          setRunSteps([])
        }
      })
      .catch(() => {})
  }, [client, activeSessionId])

  useEffect(() => {
    chatEndRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [messages, streamContent, streamThinking, liveTools])

  const attachRunStream = useCallback(
    (run: Run, sessId: string) => {
      unsubRef.current?.()
      setActiveRun(run)
      setStreamThinking('')
      setStreamContent('')
      setLiveTools([])
      setPendingQuestion(null)

      unsubRef.current = client.subscribeRunEvents(run.id, (ev: StreamEvent) => {
        const p = ev.payload || {}
        if (ev.type === 'thinking_delta') {
          setStreamThinking((prev) => prev + String(p.delta || ''))
        } else if (ev.type === 'content_delta') {
          setStreamContent((prev) => prev + String(p.delta || ''))
        } else if (ev.type === 'tool_start') {
          const tc = p.tool_call as { function?: { name?: string; arguments?: string } } | undefined
          setLiveTools((prev) => [
            ...prev,
            {
              stepIndex: Number(p.step_index || prev.length + 1),
              toolName: tc?.function?.name || 'tool',
              args: tc?.function?.arguments || '{}',
              status: 'running',
            },
          ])
        } else if (ev.type === 'tool_end') {
          const idx = Number(p.step_index)
          setLiveTools((prev) =>
            prev.map((c) =>
              c.stepIndex === idx
                ? { ...c, status: 'ok', output: String(p.output || ''), durationMs: Number(p.duration_ms || 0) }
                : c
            )
          )
        } else if (ev.type === 'validation_retry') {
          const idx = Number(p.step_index)
          setLiveTools((prev) =>
            prev.map((c) =>
              c.stepIndex === idx ? { ...c, status: 'retry', output: String(p.error || '') } : c
            )
          )
        } else if (ev.type === 'run_usage') {
          setActiveRun((cur) =>
            cur
              ? {
                  ...cur,
                  prompt_tokens: Number(p.prompt_tokens || cur.prompt_tokens),
                  cached_tokens: Number(p.cached_tokens || cur.cached_tokens),
                  completion_tokens: Number(p.completion_tokens || cur.completion_tokens),
                  total_steps: Number(p.total_steps || cur.total_steps),
                }
              : cur
          )
        } else if (ev.type === 'run_status') {
          setActiveRun((cur) => (cur ? { ...cur, status: p.status as RunStatus } : cur))
        } else if (ev.type === 'user_input_required') {
          const q = p.question as { question: string; options?: string[] } | undefined
          if (q) setPendingQuestion(q)
          client.listMessages(sessId).then(setMessages).catch(() => {})
          client.listRunSteps(run.id).then(setRunSteps).catch(() => {})
        } else if (ev.type === 'run_done' || ev.type === 'run_error') {
          if (ev.type === 'run_error') {
            showToast(String(p.error || 'Run failed'))
          }
          setStreamThinking('')
          setStreamContent('')
          setLiveTools([])
          client.listMessages(sessId).then(setMessages).catch(() => {})
          client.listRunSteps(run.id).then(setRunSteps).catch(() => {})
          client.listSessions().then(setSessions).catch(() => {})
        }
      })
    },
    [client, showToast]
  )

  const handleNewSession = async () => {
    const sess = await client.createSession('新会话')
    setSessions((prev) => [sess, ...prev])
    setActiveSessionId(sess.id)
    setMessages([])
    setActiveRun(null)
    setRunSteps([])
  }

  const handleDeleteSession = async (id: string) => {
    await client.deleteSession(id)
    const remaining = sessions.filter((s) => s.id !== id)
    setSessions(remaining)
    if (activeSessionId === id) {
      setActiveSessionId(remaining[0]?.id || '')
    }
  }

  const handleSend = async (textOverride?: string) => {
    const text = (textOverride ?? input).trim()
    if (!text) return
    let sessId = activeSessionId
    if (!sessId) {
      const sess = await client.createSession(text.slice(0, 20))
      setSessions((prev) => [sess, ...prev])
      setActiveSessionId(sess.id)
      sessId = sess.id
    }
    setInput('')
    try {
      const run = await client.sendMessage(sessId, text, thinkingMode)
      const msgs = await client.listMessages(sessId)
      setMessages(msgs)
      attachRunStream(run, sessId)
    } catch (e) {
      showToast((e as Error).message)
    }
  }

  const handleReplyQuestion = async (answer: string) => {
    if (!activeRun || !answer.trim()) return
    try {
      const nextRun = await client.replyToRun(activeRun.id, answer.trim())
      setPendingQuestion(null)
      setQuestionReply('')
      attachRunStream(nextRun, activeRun.session_id)
    } catch (e) {
      showToast((e as Error).message)
    }
  }

  const runStatus: RunStatus = activeRun?.status || 'idle'
  const badge = statusBadgeMap[runStatus] || statusBadgeMap.idle

  return (
    <div className="h-screen w-screen flex flex-col bg-zinc-950 text-zinc-100 overflow-hidden">
      {/* Top Bar */}
      <header className="h-12 shrink-0 px-4 border-b border-zinc-800 flex items-center justify-between bg-zinc-900/70">
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2 font-semibold text-sm">
            <Sparkles className="w-4 h-4 text-indigo-400" />
            <span>常工 · 私域运营 Agent</span>
          </div>
          <nav className="flex items-center gap-1 ml-2 text-xs">
            <button
              onClick={() => setActivePage('workbench')}
              className={`px-2.5 py-1 rounded ${
                activePage === 'workbench' ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:bg-zinc-800'
              }`}
            >
              调试对话台
            </button>
            <button
              onClick={() => setActivePage('appconfig')}
              className={`px-2.5 py-1 rounded flex items-center gap-1 ${
                activePage === 'appconfig' ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:bg-zinc-800'
              }`}
            >
              <Sliders className="w-3.5 h-3.5" />
              AppConfig 配置中心
            </button>
          </nav>
        </div>

        <div className="flex items-center gap-3 text-xs">
          {config && (
            <span className="text-zinc-400 font-mono">
              {config.model} · v{config.version || 1}
            </span>
          )}
          <span className={`px-2 py-0.5 rounded border font-mono text-[11px] ${badge.cls}`}>{badge.label}</span>
          {activeRun && runStatus === 'running' && (
            <button
              onClick={() => client.cancelRun(activeRun.id)}
              className="px-2 py-1 rounded bg-rose-500/20 text-rose-300 hover:bg-rose-500/30 flex items-center gap-1"
            >
              <Square className="w-3 h-3" /> 停止
            </button>
          )}
        </div>
      </header>

      {toast && (
        <div className="fixed bottom-4 right-4 z-50 px-3 py-2 rounded bg-zinc-800 border border-zinc-700 text-xs text-zinc-100 shadow-lg">
          {toast}
        </div>
      )}

      {activePage === 'appconfig' ? (
        <div className="flex-1 overflow-y-auto">
          <AppConfigPage
            client={client}
            onConfigPublished={() => {
              client.getConfig().then(setConfig).catch(() => {})
            }}
            showToast={showToast}
          />
        </div>
      ) : (
        <div className="flex-1 flex min-h-0">
          {/* Left: Sessions */}
          <aside className="w-60 shrink-0 border-r border-zinc-800 flex flex-col bg-zinc-900/40">
            <div className="p-3 border-b border-zinc-800">
              <button
                onClick={handleNewSession}
                className="w-full py-1.5 px-3 rounded bg-indigo-600 hover:bg-indigo-500 text-xs font-medium flex items-center justify-center gap-1.5"
              >
                <MessageSquarePlus className="w-3.5 h-3.5" />
                新建调试会话
              </button>
            </div>
            <div className="flex-1 overflow-y-auto p-2 space-y-1">
              {sessions.map((s) => (
                <div
                  key={s.id}
                  onClick={() => setActiveSessionId(s.id)}
                  className={`group flex items-center justify-between px-2.5 py-2 rounded text-xs cursor-pointer ${
                    activeSessionId === s.id
                      ? 'bg-zinc-800 text-zinc-100'
                      : 'text-zinc-400 hover:bg-zinc-800/50 hover:text-zinc-200'
                  }`}
                >
                  <span className="truncate">{s.title}</span>
                  <button
                    onClick={(e) => {
                      e.stopPropagation()
                      handleDeleteSession(s.id)
                    }}
                    className="opacity-0 group-hover:opacity-100 text-zinc-500 hover:text-rose-400"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                </div>
              ))}
            </div>
          </aside>

          {/* Center: Chat */}
          <main className="flex-1 flex flex-col min-w-0">
            <div className="flex-1 overflow-y-auto p-4 space-y-4">
              {messages
                .filter((m) => m.role === 'user' || m.role === 'assistant')
                .map((m) => (
                  <div key={m.id} className={`flex gap-3 ${m.role === 'user' ? 'justify-end' : ''}`}>
                    {m.role === 'assistant' && (
                      <div className="w-7 h-7 rounded-full bg-indigo-500/20 border border-indigo-500/40 flex items-center justify-center shrink-0">
                        <Bot className="w-4 h-4 text-indigo-300" />
                      </div>
                    )}
                    <div
                      className={`max-w-3xl rounded-lg px-3.5 py-2.5 text-sm whitespace-pre-wrap leading-relaxed ${
                        m.role === 'user'
                          ? 'bg-indigo-600 text-white'
                          : 'bg-zinc-900 border border-zinc-800 text-zinc-100'
                      }`}
                    >
                      {m.reasoning_content && (
                        <details className="mb-2 text-xs text-zinc-400 border-l-2 border-zinc-700 pl-2">
                          <summary className="cursor-pointer">思考过程</summary>
                          <div className="mt-1 whitespace-pre-wrap">{m.reasoning_content}</div>
                        </details>
                      )}
                      {m.content}
                    </div>
                    {m.role === 'user' && (
                      <div className="w-7 h-7 rounded-full bg-zinc-800 flex items-center justify-center shrink-0">
                        <User className="w-4 h-4 text-zinc-300" />
                      </div>
                    )}
                  </div>
                ))}

              {(streamThinking || streamContent || liveTools.length > 0) && (
                <div className="flex gap-3">
                  <div className="w-7 h-7 rounded-full bg-indigo-500/20 border border-indigo-500/40 flex items-center justify-center shrink-0">
                    <Bot className="w-4 h-4 text-indigo-300" />
                  </div>
                  <div className="max-w-3xl rounded-lg px-3.5 py-2.5 bg-zinc-900 border border-zinc-800 text-sm space-y-2">
                    {streamThinking && (
                      <div className="text-xs text-zinc-400 border-l-2 border-indigo-500/40 pl-2 whitespace-pre-wrap">
                        {streamThinking}
                      </div>
                    )}
                    {liveTools.map((t) => (
                      <div key={t.stepIndex} className="text-xs px-2 py-1.5 rounded bg-zinc-950 border border-zinc-800 flex items-center gap-2">
                        <Wrench className="w-3.5 h-3.5 text-amber-400" />
                        <span className="font-mono text-zinc-200">{t.toolName}</span>
                        <span className="text-zinc-500">{t.status}</span>
                      </div>
                    ))}
                    {streamContent && <div className="whitespace-pre-wrap">{streamContent}</div>}
                  </div>
                </div>
              )}

              {pendingQuestion && (
                <div className="max-w-xl rounded-lg p-3 bg-sky-500/10 border border-sky-500/30 text-sm space-y-2">
                  <div className="font-medium text-sky-300">{pendingQuestion.question}</div>
                  {pendingQuestion.options && pendingQuestion.options.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                      {pendingQuestion.options.map((opt) => (
                        <button
                          key={opt}
                          onClick={() => handleReplyQuestion(opt)}
                          className="px-2.5 py-1 rounded bg-sky-600/30 hover:bg-sky-600/50 text-xs"
                        >
                          {opt}
                        </button>
                      ))}
                    </div>
                  )}
                  <div className="flex gap-2">
                    <input
                      value={questionReply}
                      onChange={(e) => setQuestionReply(e.target.value)}
                      placeholder="输入回复..."
                      className="flex-1 px-2.5 py-1 rounded bg-zinc-900 border border-zinc-700 text-xs"
                    />
                    <button
                      onClick={() => handleReplyQuestion(questionReply)}
                      className="px-3 py-1 rounded bg-sky-600 text-xs"
                    >
                      发送
                    </button>
                  </div>
                </div>
              )}
              <div ref={chatEndRef} />
            </div>

            {/* Composer */}
            <div className="p-3 border-t border-zinc-800 bg-zinc-900/50">
              <div className="flex items-end gap-2">
                <button
                  onClick={() => setThinkingMode((m) => (m === 'disabled' ? 'enabled' : 'disabled'))}
                  title="切换深度思考模式"
                  className={`px-2.5 py-2 rounded border text-xs flex items-center gap-1 ${
                    thinkingMode === 'enabled'
                      ? 'bg-indigo-500/20 border-indigo-500/50 text-indigo-300'
                      : 'bg-zinc-900 border-zinc-800 text-zinc-400'
                  }`}
                >
                  <Brain className="w-3.5 h-3.5" />
                  思考
                </button>
                <textarea
                  rows={2}
                  value={input}
                  onChange={(e) => setInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !e.shiftKey) {
                      e.preventDefault()
                      handleSend()
                    }
                  }}
                  placeholder="输入指令测试 Agent（Shift+Enter 换行）..."
                  className="flex-1 px-3 py-2 rounded-lg bg-zinc-900 border border-zinc-800 text-sm focus:outline-none focus:border-indigo-500 resize-none"
                />
                <button
                  onClick={() => handleSend()}
                  disabled={runStatus === 'running'}
                  className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 text-sm flex items-center gap-1.5"
                >
                  <Send className="w-4 h-4" /> 发送
                </button>
              </div>
            </div>
          </main>

          {/* Right: Trace */}
          <aside className="w-72 shrink-0 border-l border-zinc-800 flex flex-col bg-zinc-900/40">
            <div className="px-3 py-2.5 border-b border-zinc-800 text-xs font-medium flex items-center justify-between">
              <span className="flex items-center gap-1.5">
                <Activity className="w-3.5 h-3.5 text-indigo-400" />
                实时 Trace
              </span>
              {activeRun && (
                <span className="text-[11px] font-mono text-zinc-400">
                  {activeRun.prompt_tokens + activeRun.completion_tokens} tok
                </span>
              )}
            </div>
            <div className="flex-1 overflow-y-auto p-2.5 space-y-2 text-xs">
              {runSteps.length === 0 ? (
                <div className="text-zinc-500 text-center py-8">暂无执行步骤</div>
              ) : (
                runSteps.map((st) => (
                  <div key={st.id} className="p-2 rounded bg-zinc-900 border border-zinc-800 space-y-1">
                    <div className="flex items-center justify-between font-mono">
                      <span className="text-zinc-200">
                        #{st.step_index} {st.tool_name || st.step_type}
                      </span>
                      <span className={st.status === 'ok' ? 'text-emerald-400' : 'text-rose-400'}>
                        {st.duration_ms}ms
                      </span>
                    </div>
                    {st.output_text && (
                      <div className="text-zinc-400 line-clamp-3 break-all">{st.output_text}</div>
                    )}
                  </div>
                ))
              )}
            </div>
          </aside>
        </div>
      )}
    </div>
  )
}
