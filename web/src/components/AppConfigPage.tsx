import React, { useCallback, useEffect, useState } from 'react'
import {
  CheckCircle2,
  CloudDownload,
  Code2,
  Cpu,
  FileText,
  FolderOpen,
  FolderPlus,
  History,
  KeyRound,
  Layers,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  Shield,
  Sliders,
  Trash2,
} from 'lucide-react'
import type {
  AgentClient,
  AppConfigHistoryEntry,
  AppConfigSnapshot,
  GuardrailConfig,
  RemoteModel,
  SkillBlock,
  Workspace,
} from '../api/types'
import { FolderPickerModal } from './FolderPickerModal'

interface EditableProfile {
  id: string
  label: string
  provider: string
  base_url: string
  model: string
  api_key: string
  has_api_key: boolean
  masked_api_key: string
  strict_tools: boolean
  timeout_sec: number
  max_retries: number
}

interface AppConfigPageProps {
  client: AgentClient
  workspaces: Workspace[]
  onConfigPublished: (snap: AppConfigSnapshot) => void
  onWorkspacesChanged: () => Promise<void>
  showToast: (msg: string) => void
}

export const AppConfigPage: React.FC<AppConfigPageProps> = ({
  client,
  workspaces,
  onConfigPublished,
  onWorkspacesChanged,
  showToast,
}) => {
  const [snapshot, setSnapshot] = useState<AppConfigSnapshot | null>(null)
  const [history, setHistory] = useState<AppConfigHistoryEntry[]>([])
  const [rightTab, setRightTab] = useState<'history' | 'json'>('history')

  // Editable form state
  const [activeProfileId, setActiveProfileId] = useState('')
  const [globalApiKey, setGlobalApiKey] = useState('')
  const [changeNote, setChangeNote] = useState('')
  const [profiles, setProfiles] = useState<EditableProfile[]>([])
  const [systemPrompt, setSystemPrompt] = useState('')
  const [skills, setSkills] = useState<SkillBlock[]>([])
  const [guardrails, setGuardrails] = useState<GuardrailConfig>({
    max_steps: 15,
    max_token_budget: 120000,
    max_validation_retries: 3,
    max_loop_repeats: 3,
  })
  const [flags, setFlags] = useState<Array<{ key: string; value: string }>>([])

  // Upstream /models discovery
  const [fetchingModels, setFetchingModels] = useState(false)
  const [remoteModels, setRemoteModels] = useState<RemoteModel[]>([])
  const [probeError, setProbeError] = useState('')

  // Workspace creation form
  const [wsName, setWsName] = useState('')
  const [wsPath, setWsPath] = useState('')
  const [pickerOpen, setPickerOpen] = useState(false)
  const [busy, setBusy] = useState(false)

  const hydrateFromSnapshot = useCallback((snap: AppConfigSnapshot) => {
    setSnapshot(snap)
    setActiveProfileId(snap.active_profile_id)
    setProfiles(
      (snap.profiles || []).map((p) => ({
        ...p,
        api_key: '',
      }))
    )
    setSystemPrompt(snap.system_prompt || '')
    setSkills((snap.skills || []).map((s) => ({ ...s })))
    setGuardrails({ ...snap.guardrails })
    setFlags(Object.entries(snap.feature_flags || {}).map(([key, value]) => ({ key, value })))
  }, [])

  const loadAll = useCallback(async () => {
    try {
      const [snap, hist] = await Promise.all([client.getAppConfig(), client.listAppConfigHistory()])
      hydrateFromSnapshot(snap)
      setHistory(hist)
    } catch (err) {
      showToast('加载 AppConfig 失败: ' + (err as Error).message)
    }
  }, [client, hydrateFromSnapshot, showToast])

  useEffect(() => {
    void loadAll()
  }, [loadAll])

  const handlePublish = async () => {
    setBusy(true)
    try {
      const flagMap: Record<string, string> = {}
      for (const f of flags) {
        if (f.key.trim()) flagMap[f.key.trim()] = f.value.trim()
      }
      const updated = await client.publishAppConfig({
        change_note: changeNote.trim(),
        active_profile_id: activeProfileId,
        global_api_key: globalApiKey.trim() || undefined,
        profiles: profiles.map((p) => ({
          id: p.id.trim(),
          label: p.label.trim(),
          provider: p.provider.trim() || 'openai-compatible',
          base_url: p.base_url.trim(),
          model: p.model.trim(),
          api_key: p.api_key.trim() || undefined,
          strict_tools: p.strict_tools,
          timeout_sec: Number(p.timeout_sec) || 90,
          max_retries: Number(p.max_retries) || 3,
        })),
        system_prompt: systemPrompt,
        skills: skills.map((s) => ({
          id: s.id.trim(),
          name: s.name.trim(),
          description: s.description.trim(),
          enabled: s.enabled,
          instructions: s.instructions.trim(),
        })),
        guardrails: {
          max_steps: Number(guardrails.max_steps) || 15,
          max_token_budget: Number(guardrails.max_token_budget) || 120000,
          max_validation_retries: Number(guardrails.max_validation_retries) || 3,
          max_loop_repeats: Number(guardrails.max_loop_repeats) || 3,
        },
        feature_flags: flagMap,
      })
      hydrateFromSnapshot(updated)
      setGlobalApiKey('')
      setChangeNote('')
      const hist = await client.listAppConfigHistory()
      setHistory(hist)
      onConfigPublished(updated)
      showToast(`AppConfig v${updated.version} 已落盘并热生效（激活模型: ${updated.active_llm.model}）`)
    } catch (err) {
      showToast('发布失败: ' + (err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const handleReload = async () => {
    setBusy(true)
    try {
      const reloaded = await client.reloadAppConfig()
      hydrateFromSnapshot(reloaded)
      const hist = await client.listAppConfigHistory()
      setHistory(hist)
      onConfigPublished(reloaded)
      showToast(`已从磁盘重新加载 AppConfig v${reloaded.version}`)
    } catch (err) {
      showToast('重载失败: ' + (err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const handleRollback = async (ver: number) => {
    setBusy(true)
    try {
      const restored = await client.rollbackAppConfig(ver)
      hydrateFromSnapshot(restored)
      const hist = await client.listAppConfigHistory()
      setHistory(hist)
      onConfigPublished(restored)
      showToast(`已回滚至历史配置 v${ver}（发布为新版本 v${restored.version}）`)
    } catch (err) {
      showToast('回滚失败: ' + (err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const handleFetchModels = async () => {
    setFetchingModels(true)
    setProbeError('')
    try {
      const activeProf = profiles.find((p) => p.id === activeProfileId) || profiles[0]
      const res = await client.fetchUpstreamModels(activeProf?.base_url, globalApiKey.trim() || activeProf?.api_key)
      setRemoteModels(res.models || [])
      showToast(`成功拉取到 ${res.models.length} 个账号可用模型`)
    } catch (err) {
      setProbeError((err as Error).message)
    } finally {
      setFetchingModels(false)
    }
  }

  const addProfile = (modelId = '') => {
    const id = modelId ? modelId.replace(/[^a-zA-Z0-9_-]/g, '-') : `custom-${profiles.length + 1}`
    if (profiles.some((p) => p.id === id)) {
      setActiveProfileId(id)
      showToast(`Profile "${id}" 已存在，已切换为当前激活模型`)
      return
    }
    const activeProf = profiles.find((p) => p.id === activeProfileId)
    const next: EditableProfile = {
      id,
      label: modelId || `自定义模型 ${profiles.length + 1}`,
      provider: activeProf?.provider || 'deepseek',
      base_url: activeProf?.base_url || 'https://api.deepseek.com',
      model: modelId || 'deepseek-chat',
      api_key: '',
      has_api_key: snapshot?.active_llm.has_api_key || false,
      masked_api_key: snapshot?.active_llm.masked_api_key || '',
      strict_tools: false,
      timeout_sec: 90,
      max_retries: 3,
    }
    setProfiles((prev) => [...prev, next])
    setActiveProfileId(id)
  }

  const updateProfileField = <K extends keyof EditableProfile>(idx: number, key: K, val: EditableProfile[K]) => {
    setProfiles((prev) => prev.map((p, i) => (i === idx ? { ...p, [key]: val } : p)))
  }

  const removeProfile = (idx: number) => {
    if (profiles.length <= 1) {
      showToast('至少保留一个模型 Profile')
      return
    }
    const target = profiles[idx]
    const next = profiles.filter((_, i) => i !== idx)
    setProfiles(next)
    if (activeProfileId === target.id) {
      setActiveProfileId(next[0].id)
    }
  }

  const handleAddWorkspace = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!wsPath.trim()) return
    setBusy(true)
    try {
      await client.createWorkspace(wsName.trim(), wsPath.trim())
      setWsName('')
      setWsPath('')
      await onWorkspacesChanged()
      showToast('工作空间已安全挂载并完成 FTS5 初始索引')
    } catch (err) {
      showToast('挂载失败: ' + (err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex min-h-0 flex-1 overflow-hidden bg-zinc-950">
      {/* Main Config Editor Area */}
      <div className="flex-1 overflow-y-auto p-6">
        <div className="mx-auto max-w-4xl space-y-6">
          {/* AppConfig Top Publish Banner */}
          <div className="rounded-2xl border border-zinc-800 bg-zinc-900/60 p-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <div className="flex items-center gap-2">
                  <Sliders className="h-4 w-4 text-indigo-400" />
                  <h1 className="text-sm font-semibold text-zinc-100">Local AppConfig 动态配置中心</h1>
                  {snapshot && (
                    <span className="rounded-md border border-indigo-500/40 bg-indigo-500/15 px-2 py-0.5 font-mono text-[11px] font-bold text-indigo-300">
                      v{snapshot.version}
                    </span>
                  )}
                </div>
                <p className="mt-1 font-mono text-[11px] text-zinc-500">
                  启动自动读取: {snapshot?.config_file_path || '~/.pagent/config.yaml'} · 修改后零重启热生效
                </p>
              </div>

              <div className="flex items-center gap-2">
                <button
                  onClick={() => void handleReload()}
                  disabled={busy}
                  className="flex items-center gap-1.5 rounded-lg border border-zinc-700 bg-zinc-900 px-3 py-1.5 text-xs text-zinc-200 hover:bg-zinc-800 disabled:opacity-40"
                >
                  <RefreshCw className="h-3.5 w-3.5" /> 从磁盘重载
                </button>
                <button
                  onClick={() => void handlePublish()}
                  disabled={busy}
                  className="flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                >
                  <Save className="h-3.5 w-3.5" /> 发布并热生效 (v{(snapshot?.version || 1) + 1})
                </button>
              </div>
            </div>

            <div className="mt-3 flex flex-wrap items-center gap-2">
              <input
                value={changeNote}
                onChange={(e) => setChangeNote(e.target.value)}
                placeholder="本次配置变更说明（可选，如：切换至 deepseek-chat / 调整最大步数）"
                className="flex-1 rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-1.5 text-xs text-zinc-200 placeholder-zinc-600 focus:border-indigo-500 focus:outline-none"
              />
            </div>
          </div>

          {/* Card 1: Global API Key & Upstream /models Discovery */}
          <section className="rounded-2xl border border-zinc-800 bg-zinc-900/40 p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <KeyRound className="h-4 w-4 text-emerald-400" />
                <h2 className="text-xs font-semibold uppercase tracking-wider text-zinc-200">
                  全局 API Key 与账号模型实时探测 (GET /models)
                </h2>
              </div>
              {snapshot?.active_llm.has_api_key ? (
                <span className="flex items-center gap-1 rounded bg-emerald-500/15 px-2 py-0.5 text-[11px] text-emerald-300">
                  <CheckCircle2 className="h-3 w-3" /> 已配置 Key ({snapshot.active_llm.masked_api_key})
                </span>
              ) : (
                <span className="rounded bg-amber-500/15 px-2 py-0.5 text-[11px] text-amber-300">尚未配置 API Key</span>
              )}
            </div>

            <div className="flex flex-col gap-2.5 sm:flex-row">
              <input
                type="password"
                value={globalApiKey}
                onChange={(e) => setGlobalApiKey(e.target.value)}
                placeholder="输入全局 DeepSeek / OpenAI 兼容 API Key（sk-...，留空保持当前已存 Key）"
                className="flex-1 rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 placeholder-zinc-600 focus:border-indigo-500 focus:outline-none"
              />
              <button
                onClick={() => void handleFetchModels()}
                disabled={fetchingModels}
                className="flex shrink-0 items-center justify-center gap-1.5 rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-3.5 py-2 text-xs font-medium text-indigo-200 hover:bg-indigo-500/25 disabled:opacity-40"
              >
                <CloudDownload className="h-3.5 w-3.5" />
                {fetchingModels ? '拉取中...' : '拉取账号可用模型'}
              </button>
            </div>

            {probeError && (
              <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-200">
                探测失败：{probeError}
              </div>
            )}

            {remoteModels.length > 0 && (
              <div className="space-y-2 rounded-xl border border-zinc-800 bg-zinc-950 p-3">
                <div className="text-[11px] text-zinc-400">
                  点击任意真实可用模型 ID，立刻添加为 Profile 并设为激活（记得点击右上角「发布并热生效」保存）：
                </div>
                <div className="flex flex-wrap gap-2">
                  {remoteModels.map((m) => (
                    <button
                      key={m.id}
                      onClick={() => addProfile(m.id)}
                      className="flex items-center gap-1.5 rounded-lg border border-zinc-700 bg-zinc-900 px-2.5 py-1 font-mono text-xs text-emerald-300 hover:border-emerald-500/50 hover:bg-zinc-800"
                    >
                      <Plus className="h-3 w-3" /> {m.id}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </section>

          {/* Card 2: Model Profiles */}
          <section className="rounded-2xl border border-zinc-800 bg-zinc-900/40 p-5 space-y-4">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2">
                <Cpu className="h-4 w-4 text-indigo-400" />
                <h2 className="text-xs font-semibold uppercase tracking-wider text-zinc-200">
                  模型 Profiles（零代码切换/扩展任意模型）
                </h2>
              </div>
              <button
                onClick={() => addProfile('')}
                className="flex items-center gap-1 rounded-lg border border-zinc-700 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 hover:bg-zinc-800"
              >
                <Plus className="h-3.5 w-3.5" /> 新增模型 Profile
              </button>
            </div>

            <div className="space-y-3">
              {profiles.map((p, idx) => {
                const isActive = p.id === activeProfileId
                return (
                  <div
                    key={idx}
                    className={`rounded-xl border p-3.5 transition ${
                      isActive ? 'border-indigo-500/60 bg-indigo-950/15' : 'border-zinc-800 bg-zinc-950/70'
                    }`}
                  >
                    <div className="mb-3 flex items-center justify-between gap-2">
                      <label className="flex cursor-pointer items-center gap-2 text-xs font-semibold text-zinc-100">
                        <input
                          type="radio"
                          name="active_profile"
                          checked={isActive}
                          onChange={() => setActiveProfileId(p.id)}
                          className="accent-indigo-500"
                        />
                        <span>{p.label || p.model}</span>
                        {isActive && (
                          <span className="rounded bg-indigo-500/25 px-1.5 py-0.5 text-[10px] font-bold text-indigo-300">
                            ACTIVE
                          </span>
                        )}
                      </label>
                      <button
                        onClick={() => removeProfile(idx)}
                        className="rounded p-1 text-zinc-500 hover:bg-zinc-800 hover:text-rose-400"
                        title="删除此 Profile"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>

                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                      <div>
                        <label className="mb-1 block text-[10px] text-zinc-500">Profile ID</label>
                        <input
                          value={p.id}
                          onChange={(e) => {
                            const oldId = p.id
                            const newId = e.target.value
                            updateProfileField(idx, 'id', newId)
                            if (activeProfileId === oldId) setActiveProfileId(newId)
                          }}
                          className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-200 focus:border-indigo-500 focus:outline-none"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-[10px] text-zinc-500">Model ID（发给 API 的模型名）</label>
                        <input
                          value={p.model}
                          onChange={(e) => updateProfileField(idx, 'model', e.target.value)}
                          className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-emerald-300 focus:border-indigo-500 focus:outline-none"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-[10px] text-zinc-500">展示名称</label>
                        <input
                          value={p.label}
                          onChange={(e) => updateProfileField(idx, 'label', e.target.value)}
                          className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-200 focus:border-indigo-500 focus:outline-none"
                        />
                      </div>
                      <div className="sm:col-span-2">
                        <label className="mb-1 block text-[10px] text-zinc-500">Base URL</label>
                        <input
                          value={p.base_url}
                          onChange={(e) => updateProfileField(idx, 'base_url', e.target.value)}
                          className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-300 focus:border-indigo-500 focus:outline-none"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-[10px] text-zinc-500">独立 Key（留空继承全局 Key）</label>
                        <input
                          type="password"
                          value={p.api_key}
                          onChange={(e) => updateProfileField(idx, 'api_key', e.target.value)}
                          placeholder={p.masked_api_key || '继承全局 Key'}
                          className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-200 placeholder-zinc-600 focus:border-indigo-500 focus:outline-none"
                        />
                      </div>
                    </div>

                    <div className="mt-2.5 flex flex-wrap items-center gap-4 text-[11px] text-zinc-400">
                      <label className="flex items-center gap-1.5">
                        <input
                          type="checkbox"
                          checked={p.strict_tools}
                          onChange={(e) => updateProfileField(idx, 'strict_tools', e.target.checked)}
                          className="accent-indigo-500"
                        />
                        Strict Tool Schema（需 <code>/beta</code>）
                      </label>
                      <label className="flex items-center gap-1.5">
                        超时(秒):
                        <input
                          type="number"
                          value={p.timeout_sec}
                          onChange={(e) => updateProfileField(idx, 'timeout_sec', Number(e.target.value))}
                          className="w-16 rounded border border-zinc-800 bg-zinc-900 px-1.5 py-0.5 font-mono text-zinc-200"
                        />
                      </label>
                      <label className="flex items-center gap-1.5">
                        重试次数:
                        <input
                          type="number"
                          value={p.max_retries}
                          onChange={(e) => updateProfileField(idx, 'max_retries', Number(e.target.value))}
                          className="w-14 rounded border border-zinc-800 bg-zinc-900 px-1.5 py-0.5 font-mono text-zinc-200"
                        />
                      </label>
                    </div>
                  </div>
                )
              })}
            </div>
          </section>

          {/* Card 3: System Prompt Hot-Config */}
          <section className="rounded-2xl border border-zinc-800 bg-zinc-900/40 p-5 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <FileText className="h-4 w-4 text-purple-400" />
                <h2 className="text-xs font-semibold uppercase tracking-wider text-zinc-200">
                  System Prompt（人设与意图分级规则 · 热配置）
                </h2>
              </div>
              <div className="flex items-center gap-2">
                <span className="font-mono text-[10px] text-zinc-500">支持变量: {'{{workspace_name}}'}</span>
                {snapshot?.default_system_prompt && (
                  <button
                    type="button"
                    onClick={() => setSystemPrompt(snapshot.default_system_prompt || '')}
                    className="rounded-md border border-zinc-700 bg-zinc-900 px-2.5 py-1 text-[11px] text-zinc-300 hover:bg-zinc-800"
                  >
                    恢复默认 Prompt
                  </button>
                )}
              </div>
            </div>
            <textarea
              rows={11}
              value={systemPrompt}
              onChange={(e) => setSystemPrompt(e.target.value)}
              placeholder="输入完整的 System Prompt..."
              className="w-full rounded-xl border border-zinc-800 bg-zinc-950 p-3.5 font-mono text-xs leading-relaxed text-zinc-200 placeholder-zinc-600 focus:border-indigo-500 focus:outline-none"
            />
          </section>

          {/* Card 4: Progressive Disclosure Modular Skills */}
          <section className="rounded-2xl border border-zinc-800 bg-zinc-900/40 p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Layers className="h-4 w-4 text-sky-400" />
                <h2 className="text-xs font-semibold uppercase tracking-wider text-zinc-200">
                  Modular Skills 能力分块（Progressive Disclosure · 按需加载）
                </h2>
              </div>
              <div className="flex items-center gap-2">
                {snapshot?.default_skills && (
                  <button
                    type="button"
                    onClick={() => setSkills((snapshot.default_skills || []).map((s) => ({ ...s })))}
                    className="rounded-md border border-zinc-700 bg-zinc-900 px-2.5 py-1 text-[11px] text-zinc-300 hover:bg-zinc-800"
                  >
                    恢复默认 Skills
                  </button>
                )}
                <button
                  type="button"
                  onClick={() =>
                    setSkills((prev) => [
                      ...prev,
                      {
                        id: `skill_${prev.length + 1}`,
                        name: `自定义能力块 ${prev.length + 1}`,
                        description: '描述什么用户意图下应触发 load_skill 加载此能力块',
                        enabled: true,
                        instructions: 'SOP:\n1. ...',
                      },
                    ])
                  }
                  className="flex items-center gap-1 rounded-lg border border-zinc-700 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 hover:bg-zinc-800"
                >
                  <Plus className="h-3.5 w-3.5" /> 新增 Skill
                </button>
              </div>
            </div>
            <p className="text-[11px] text-zinc-500">
              常驻 System Prompt 仅注入上方启用 Skill 的精简目录（保护 DeepSeek Prompt Cache）；命中场景时由模型自动调用{' '}
              <code>load_skill(skill_id)</code> 按需加载完整 SOP。
            </p>

            <div className="space-y-3">
              {skills.map((sk, idx) => (
                <details
                  key={idx}
                  className={`rounded-xl border p-3.5 ${
                    sk.enabled ? 'border-zinc-800 bg-zinc-950/70' : 'border-zinc-800/50 bg-zinc-950/30 opacity-65'
                  }`}
                >
                  <summary className="flex cursor-pointer items-center justify-between gap-2 text-xs">
                    <div className="flex items-center gap-2.5">
                      <input
                        type="checkbox"
                        checked={sk.enabled}
                        onClick={(e) => e.stopPropagation()}
                        onChange={(e) =>
                          setSkills((prev) => prev.map((it, i) => (i === idx ? { ...it, enabled: e.target.checked } : it)))
                        }
                        className="accent-indigo-500"
                      />
                      <span className="font-mono text-sky-300">{sk.id}</span>
                      <span className="font-semibold text-zinc-200">{sk.name}</span>
                    </div>
                    <button
                      type="button"
                      onClick={(e) => {
                        e.preventDefault()
                        setSkills((prev) => prev.filter((_, i) => i !== idx))
                      }}
                      className="rounded p-1 text-zinc-500 hover:bg-zinc-800 hover:text-rose-400"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </summary>

                  <div className="mt-3 space-y-2.5 border-t border-zinc-800/80 pt-3">
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <div>
                        <label className="mb-1 block text-[10px] text-zinc-500">Skill ID</label>
                        <input
                          value={sk.id}
                          onChange={(e) =>
                            setSkills((prev) => prev.map((it, i) => (i === idx ? { ...it, id: e.target.value } : it)))
                          }
                          className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-sky-300"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-[10px] text-zinc-500">显示名称</label>
                        <input
                          value={sk.name}
                          onChange={(e) =>
                            setSkills((prev) => prev.map((it, i) => (i === idx ? { ...it, name: e.target.value } : it)))
                          }
                          className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-200"
                        />
                      </div>
                    </div>
                    <div>
                      <label className="mb-1 block text-[10px] text-zinc-500">触发摘要（注入常驻目录，一句话说明何时加载）</label>
                      <input
                        value={sk.description}
                        onChange={(e) =>
                          setSkills((prev) =>
                            prev.map((it, i) => (i === idx ? { ...it, description: e.target.value } : it))
                          )
                        }
                        className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-300"
                      />
                    </div>
                    <div>
                      <label className="mb-1 block text-[10px] text-zinc-500">完整 SOP 指令（调用 load_skill 时按需加载）</label>
                      <textarea
                        rows={6}
                        value={sk.instructions}
                        onChange={(e) =>
                          setSkills((prev) =>
                            prev.map((it, i) => (i === idx ? { ...it, instructions: e.target.value } : it))
                          )
                        }
                        className="w-full rounded-md border border-zinc-800 bg-zinc-900 p-2.5 font-mono text-xs leading-relaxed text-zinc-200"
                      />
                    </div>
                  </div>
                </details>
              ))}
            </div>
          </section>

          {/* Card 5: Guardrails & Custom Feature Flags */}
          <section className="rounded-2xl border border-zinc-800 bg-zinc-900/40 p-5 space-y-4">
            <div className="flex items-center gap-2">
              <Shield className="h-4 w-4 text-amber-400" />
              <h2 className="text-xs font-semibold uppercase tracking-wider text-zinc-200">
                Agent 运行时护栏与动态扩展字段（Feature Flags）
              </h2>
            </div>

            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <div>
                <label className="mb-1 block text-[11px] text-zinc-400">最大步数 (max_steps)</label>
                <input
                  type="number"
                  value={guardrails.max_steps}
                  onChange={(e) => setGuardrails({ ...guardrails, max_steps: Number(e.target.value) })}
                  className="w-full rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-1.5 font-mono text-xs text-zinc-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-[11px] text-zinc-400">Token 预算上限</label>
                <input
                  type="number"
                  value={guardrails.max_token_budget}
                  onChange={(e) => setGuardrails({ ...guardrails, max_token_budget: Number(e.target.value) })}
                  className="w-full rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-1.5 font-mono text-xs text-zinc-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-[11px] text-zinc-400">校验自愈上限</label>
                <input
                  type="number"
                  value={guardrails.max_validation_retries}
                  onChange={(e) => setGuardrails({ ...guardrails, max_validation_retries: Number(e.target.value) })}
                  className="w-full rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-1.5 font-mono text-xs text-zinc-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-[11px] text-zinc-400">死循环熔断次数</label>
                <input
                  type="number"
                  value={guardrails.max_loop_repeats}
                  onChange={(e) => setGuardrails({ ...guardrails, max_loop_repeats: Number(e.target.value) })}
                  className="w-full rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-1.5 font-mono text-xs text-zinc-100"
                />
              </div>
            </div>

            <div className="space-y-2 border-t border-zinc-800/80 pt-3">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-medium text-zinc-400">动态 Feature Flags / 自定义扩展字段</span>
                <button
                  onClick={() => setFlags((prev) => [...prev, { key: '', value: '' }])}
                  className="flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-0.5 text-[11px] text-zinc-300 hover:bg-zinc-800"
                >
                  <Plus className="h-3 w-3" /> 添加字段
                </button>
              </div>
              {flags.map((f, idx) => (
                <div key={idx} className="flex items-center gap-2">
                  <input
                    value={f.key}
                    onChange={(e) =>
                      setFlags((prev) => prev.map((it, i) => (i === idx ? { ...it, key: e.target.value } : it)))
                    }
                    placeholder="flag_key"
                    className="w-1/2 rounded-md border border-zinc-800 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-200"
                  />
                  <input
                    value={f.value}
                    onChange={(e) =>
                      setFlags((prev) => prev.map((it, i) => (i === idx ? { ...it, value: e.target.value } : it)))
                    }
                    placeholder="value"
                    className="flex-1 rounded-md border border-zinc-800 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-sky-300"
                  />
                  <button
                    onClick={() => setFlags((prev) => prev.filter((_, i) => i !== idx))}
                    className="rounded p-1 text-zinc-500 hover:bg-zinc-800 hover:text-rose-400"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
            </div>
          </section>

          {/* Card 4: Workspaces Management */}
          <section className="rounded-2xl border border-zinc-800 bg-zinc-900/40 p-5 space-y-4">
            <div className="flex items-center gap-2">
              <FolderPlus className="h-4 w-4 text-sky-400" />
              <h2 className="text-xs font-semibold uppercase tracking-wider text-zinc-200">
                本地工作空间管理（Path Jail 安全沙箱边界）
              </h2>
            </div>

            <form onSubmit={handleAddWorkspace} className="space-y-2.5">
              <div className="flex flex-col gap-2 sm:flex-row">
                <input
                  value={wsName}
                  onChange={(e) => setWsName(e.target.value)}
                  placeholder="工作空间别名 (可选，选完目录自动填)"
                  className="sm:w-52 rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 placeholder-zinc-600 focus:border-indigo-500 focus:outline-none"
                />
                <div className="flex flex-1 gap-2">
                  <input
                    value={wsPath}
                    onChange={(e) => setWsPath(e.target.value)}
                    placeholder="点击右侧「浏览文件夹」选择本地目录..."
                    className="flex-1 rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-600 focus:border-indigo-500 focus:outline-none"
                  />
                  <button
                    type="button"
                    disabled={client.mode === 'demo'}
                    onClick={() => setPickerOpen(true)}
                    className="flex shrink-0 items-center gap-1.5 rounded-lg border border-sky-500/40 bg-sky-500/15 px-3 py-2 text-xs font-medium text-sky-200 hover:bg-sky-500/25 disabled:opacity-40"
                  >
                    <FolderOpen className="h-3.5 w-3.5" /> 浏览文件夹
                  </button>
                </div>
                <button
                  type="submit"
                  disabled={busy || !wsPath.trim() || client.mode === 'demo'}
                  className="shrink-0 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-40"
                >
                  + 挂载并索引
                </button>
              </div>
            </form>

            <div className="space-y-2">
              {workspaces.map((ws) => (
                <div
                  key={ws.id}
                  className="flex items-center justify-between gap-3 rounded-xl border border-zinc-800 bg-zinc-950 px-3.5 py-2.5 text-xs"
                >
                  <div className="min-w-0">
                    <div className="font-semibold text-zinc-200">
                      {ws.name} <span className="ml-1 font-normal text-zinc-500">({ws.file_count} .md)</span>
                    </div>
                    <div className="truncate font-mono text-[11px] text-zinc-500">{ws.root_path}</div>
                  </div>
                  {client.mode === 'live' && (
                    <button
                      onClick={async () => {
                        await client.deleteWorkspace(ws.id)
                        await onWorkspacesChanged()
                        showToast(`已解绑工作空间 ${ws.name}（不会删除磁盘上的任何原文件）`)
                      }}
                      className="rounded p-1.5 text-zinc-500 hover:bg-zinc-800 hover:text-rose-400"
                      title="解绑工作空间"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              ))}
            </div>
          </section>
        </div>
      </div>

      {/* Right Sidebar: AppConfig History & Live JSON */}
      <aside className="hidden w-96 shrink-0 flex-col border-l border-zinc-800/90 bg-zinc-950 lg:flex">
        <div className="grid grid-cols-2 border-b border-zinc-800 p-1.5 text-xs">
          <button
            onClick={() => setRightTab('history')}
            className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium ${
              rightTab === 'history' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
            }`}
          >
            <History className="h-3.5 w-3.5" /> 发布历史 ({history.length})
          </button>
          <button
            onClick={() => setRightTab('json')}
            className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium ${
              rightTab === 'json' ? 'bg-zinc-800 text-zinc-100' : 'text-zinc-500 hover:text-zinc-300'
            }`}
          >
            <Code2 className="h-3.5 w-3.5" /> 生效 JSON
          </button>
        </div>

        <div className="flex-1 overflow-y-auto p-3.5">
          {rightTab === 'history' && (
            <div className="space-y-2.5">
              {history.map((h) => {
                const isCurrent = snapshot?.version === h.version
                return (
                  <div
                    key={h.version}
                    className={`rounded-xl border p-3 text-xs ${
                      isCurrent ? 'border-indigo-500/40 bg-indigo-950/15' : 'border-zinc-800 bg-zinc-900/50'
                    }`}
                  >
                    <div className="flex items-center justify-between">
                      <span className="font-mono font-bold text-zinc-100">v{h.version}</span>
                      {isCurrent ? (
                        <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-300">
                          DEPLOYED
                        </span>
                      ) : (
                        <button
                          onClick={() => void handleRollback(h.version)}
                          disabled={busy}
                          className="flex items-center gap-1 rounded bg-zinc-800 px-2 py-0.5 text-[11px] text-zinc-300 hover:bg-zinc-700"
                        >
                          <RotateCcw className="h-3 w-3" /> 回滚
                        </button>
                      )}
                    </div>
                    <div className="mt-1 font-mono text-[11px] text-indigo-300">{h.active_model}</div>
                    <p className="mt-1 text-[11px] text-zinc-400">{h.change_note || '配置更新'}</p>
                    <div className="mt-1.5 text-[10px] text-zinc-600">{new Date(h.updated_at).toLocaleString()}</div>
                  </div>
                )
              })}
            </div>
          )}

          {rightTab === 'json' && (
            <pre className="overflow-auto rounded-xl border border-zinc-800 bg-zinc-900/60 p-3 font-mono text-[11px] leading-relaxed text-zinc-300">
              {JSON.stringify(snapshot, null, 2)}
            </pre>
          )}
        </div>
      </aside>
      <FolderPickerModal
        open={pickerOpen}
        client={client}
        initialPath={wsPath}
        onClose={() => setPickerOpen(false)}
        onSelect={(selectedPath) => {
          setWsPath(selectedPath)
          if (!wsName.trim()) {
            const parts = selectedPath.replace(/[\\/]+$/, '').split(/[\\/]/)
            const folderName = parts[parts.length - 1]
            if (folderName) setWsName(folderName)
          }
        }}
      />
    </div>
  )
}
