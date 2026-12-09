import React, { useCallback, useEffect, useState } from 'react'
import { ArrowUp, Check, Folder, FolderPlus, HardDrive, Home, X } from 'lucide-react'
import type { AgentClient, LocalBrowseResult } from '../api/types'

interface FolderPickerModalProps {
  open: boolean
  client: AgentClient
  initialPath?: string
  onClose: () => void
  onSelect: (selectedPath: string) => void
}

export const FolderPickerModal: React.FC<FolderPickerModalProps> = ({
  open,
  client,
  initialPath,
  onClose,
  onSelect,
}) => {
  const [data, setData] = useState<LocalBrowseResult | null>(null)
  const [loading, setLoading] = useState(false)
  const [errMsg, setErrMsg] = useState('')
  const [showNewDir, setShowNewDir] = useState(false)
  const [newDirName, setNewDirName] = useState('')

  const loadDir = useCallback(
    async (targetPath: string) => {
      setLoading(true)
      setErrMsg('')
      try {
        const res = await client.browseLocalFS(targetPath)
        setData(res)
      } catch (err) {
        setErrMsg((err as Error).message)
      } finally {
        setLoading(false)
      }
    },
    [client]
  )

  useEffect(() => {
    if (!open) return
    setShowNewDir(false)
    setNewDirName('')
    void loadDir(initialPath || '')
  }, [open, initialPath, loadDir])

  if (!open) return null

  const handleCreateFolder = async () => {
    if (!data?.current_path || !newDirName.trim()) return
    try {
      const created = await client.createLocalDir(data.current_path, newDirName.trim())
      setNewDirName('')
      setShowNewDir(false)
      await loadDir(created.path)
    } catch (err) {
      setErrMsg((err as Error).message)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs">
      <div className="flex h-[540px] w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-zinc-800 bg-zinc-950 shadow-2xl">
        {/* Header */}
        <div className="flex items-center justify-between border-b border-zinc-800 bg-zinc-900/60 px-4 py-3">
          <div className="flex items-center gap-2">
            <HardDrive className="h-4 w-4 text-sky-400" />
            <span className="text-xs font-semibold text-zinc-100">浏览本地文件夹（选择 Agent 安全工作空间目录）</span>
          </div>
          <button onClick={onClose} className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100">
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Navigation Toolbar */}
        <div className="flex items-center gap-2 border-b border-zinc-800/90 bg-zinc-900/30 px-4 py-2 text-xs">
          <button
            onClick={() => void loadDir(data?.parent_path || '')}
            disabled={!data?.current_path || loading}
            className="flex items-center gap-1 rounded-md border border-zinc-800 bg-zinc-900 px-2 py-1 text-zinc-300 hover:bg-zinc-800 disabled:opacity-40"
            title="返回上一级"
          >
            <ArrowUp className="h-3.5 w-3.5" /> 上一级
          </button>
          <div className="flex-1 truncate rounded-md border border-zinc-800 bg-zinc-950 px-2.5 py-1 font-mono text-[11px] text-zinc-200">
            {data?.current_path || '此电脑（选择磁盘分区）'}
          </div>
          {data?.current_path && (
            <button
              onClick={() => setShowNewDir((v) => !v)}
              className="flex items-center gap-1 rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1 text-zinc-300 hover:bg-zinc-800"
            >
              <FolderPlus className="h-3.5 w-3.5 text-indigo-400" /> 新建文件夹
            </button>
          )}
        </div>

        {/* Optional New Folder Bar */}
        {showNewDir && data?.current_path && (
          <div className="flex items-center gap-2 border-b border-zinc-800 bg-indigo-950/20 px-4 py-2 text-xs">
            <input
              autoFocus
              value={newDirName}
              onChange={(e) => setNewDirName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') void handleCreateFolder()
              }}
              placeholder="输入新文件夹名称（如 TestNotes）..."
              className="flex-1 rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-1 text-xs text-zinc-100 focus:border-indigo-500 focus:outline-none"
            />
            <button
              onClick={() => void handleCreateFolder()}
              className="rounded-md bg-indigo-600 px-3 py-1 font-medium text-white hover:bg-indigo-500"
            >
              创建并进入
            </button>
          </div>
        )}

        {/* Body: Left Drives/Shortcuts + Right Subdirectory Grid */}
        <div className="flex min-h-0 flex-1 overflow-hidden">
          {/* Left Quick Nav */}
          <aside className="w-48 shrink-0 overflow-y-auto border-r border-zinc-800 bg-zinc-900/20 p-2.5 text-xs">
            <div className="mb-1.5 px-2 text-[10px] font-semibold uppercase tracking-wider text-zinc-500">磁盘分区</div>
            <div className="space-y-0.5">
              {(data?.drives || []).map((d) => (
                <button
                  key={d.path}
                  onClick={() => void loadDir(d.path)}
                  className={`flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left transition ${
                    data?.current_path?.toLowerCase().startsWith(d.path.toLowerCase())
                      ? 'bg-indigo-500/15 text-indigo-200'
                      : 'text-zinc-300 hover:bg-zinc-800/70'
                  }`}
                >
                  <HardDrive className="h-3.5 w-3.5 shrink-0 text-sky-400" />
                  <span className="font-mono font-medium">{d.name}</span>
                </button>
              ))}
            </div>

            {(data?.shortcuts || []).length > 0 && (
              <>
                <div className="mb-1.5 mt-4 px-2 text-[10px] font-semibold uppercase tracking-wider text-zinc-500">
                  常用目录
                </div>
                <div className="space-y-0.5">
                  {(data?.shortcuts || []).map((sc) => (
                    <button
                      key={sc.path}
                      onClick={() => void loadDir(sc.path)}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-zinc-300 hover:bg-zinc-800/70"
                    >
                      <Home className="h-3.5 w-3.5 shrink-0 text-zinc-500" />
                      <span className="truncate">{sc.label}</span>
                    </button>
                  ))}
                </div>
              </>
            )}
          </aside>

          {/* Right Folder List */}
          <div className="flex-1 overflow-y-auto p-3">
            {errMsg && (
              <div className="mb-3 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-200">
                {errMsg}
              </div>
            )}

            {loading ? (
              <div className="py-16 text-center text-xs text-zinc-500">正在读取目录...</div>
            ) : (data?.entries || []).length === 0 ? (
              <div className="py-16 text-center text-xs text-zinc-500">
                此目录下没有子文件夹{data?.md_count ? `（包含 ${data.md_count} 篇 .md 文档，可直接选中此目录）` : ''}
              </div>
            ) : (
              <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                {(data?.entries || []).map((entry) => (
                  <button
                    key={entry.path}
                    onClick={() => void loadDir(entry.path)}
                    className="flex items-center gap-2.5 rounded-lg border border-zinc-800/80 bg-zinc-900/40 px-3 py-2 text-left text-xs text-zinc-200 transition hover:border-indigo-500/40 hover:bg-zinc-900"
                  >
                    {entry.is_drive ? (
                      <HardDrive className="h-4 w-4 shrink-0 text-sky-400" />
                    ) : (
                      <Folder className="h-4 w-4 shrink-0 text-amber-400/90" />
                    )}
                    <span className="truncate font-medium">{entry.name}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Footer Confirm Bar */}
        <div className="flex items-center justify-between border-t border-zinc-800 bg-zinc-900/50 px-4 py-3 text-xs">
          <div className="text-[11px] text-zinc-400">
            {data?.current_path ? (
              <>
                当前目录含 <span className="font-mono font-semibold text-emerald-300">{data.md_count}</span> 篇直接 Markdown 文档
              </>
            ) : (
              '请先点进一个磁盘分区或文件夹'
            )}
          </div>
          <div className="flex items-center gap-2">
            <button
              onClick={onClose}
              className="rounded-lg border border-zinc-700 bg-zinc-900 px-3.5 py-1.5 text-zinc-300 hover:bg-zinc-800"
            >
              取消
            </button>
            <button
              disabled={!data?.current_path}
              onClick={() => {
                if (data?.current_path) {
                  onSelect(data.current_path)
                  onClose()
                }
              }}
              className="flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-40"
            >
              <Check className="h-3.5 w-3.5" /> 选择当前文件夹
            </button>
          </div>
        </div>
      </div>
    </div>
  )
}
