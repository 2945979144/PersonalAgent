import React, { useState } from 'react'
import { ChevronDown, ChevronRight, FileText, Folder, FolderOpen } from 'lucide-react'
import type { FileNode, TxOpType } from '../api/types'

interface FileTreeProps {
  nodes: FileNode[]
  selectedPath: string | null
  stagedBadges: Record<string, TxOpType>
  onSelectFile: (relPath: string) => void
}

const badgeConfig: Record<TxOpType, { label: string; cls: string }> = {
  patch: { label: 'M', cls: 'bg-amber-500/20 text-amber-300 border-amber-500/30' },
  create: { label: 'A', cls: 'bg-emerald-500/20 text-emerald-300 border-emerald-500/30' },
  move: { label: 'R', cls: 'bg-sky-500/20 text-sky-300 border-sky-500/30' },
  delete: { label: 'D', cls: 'bg-rose-500/20 text-rose-300 border-rose-500/30' },
}

const TreeNodeItem: React.FC<{
  node: FileNode
  depth: number
  selectedPath: string | null
  stagedBadges: Record<string, TxOpType>
  onSelectFile: (p: string) => void
}> = ({ node, depth, selectedPath, stagedBadges, onSelectFile }) => {
  const [open, setOpen] = useState(true)

  if (node.is_dir) {
    return (
      <div>
        <button
          onClick={() => setOpen(!open)}
          style={{ paddingLeft: `${depth * 14 + 8}px` }}
          className="flex w-full items-center gap-1.5 rounded-md py-1.5 pr-2 text-left text-xs text-zinc-300 hover:bg-zinc-800/70"
        >
          {open ? <ChevronDown className="h-3.5 w-3.5 text-zinc-500" /> : <ChevronRight className="h-3.5 w-3.5 text-zinc-500" />}
          {open ? <FolderOpen className="h-3.5 w-3.5 text-indigo-400" /> : <Folder className="h-3.5 w-3.5 text-indigo-400" />}
          <span className="truncate font-medium">{node.name}</span>
        </button>
        {open && node.children && (
          <div>
            {node.children.map((child) => (
              <TreeNodeItem
                key={child.path}
                node={child}
                depth={depth + 1}
                selectedPath={selectedPath}
                stagedBadges={stagedBadges}
                onSelectFile={onSelectFile}
              />
            ))}
          </div>
        )}
      </div>
    )
  }

  const badge = stagedBadges[node.path]
  const active = selectedPath === node.path

  return (
    <button
      onClick={() => onSelectFile(node.path)}
      style={{ paddingLeft: `${depth * 14 + 22}px` }}
      className={`flex w-full items-center justify-between gap-2 rounded-md py-1.5 pr-2 text-left text-xs transition ${
        active ? 'bg-indigo-500/15 text-indigo-200' : 'text-zinc-400 hover:bg-zinc-800/60 hover:text-zinc-200'
      }`}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        <FileText className="h-3.5 w-3.5 shrink-0 text-zinc-500" />
        <span className="truncate">{node.name}</span>
      </span>
      {badge && (
        <span className={`shrink-0 rounded border px-1 text-[10px] font-bold ${badgeConfig[badge].cls}`}>
          {badgeConfig[badge].label}
        </span>
      )}
    </button>
  )
}

export const FileTree: React.FC<FileTreeProps> = ({ nodes, selectedPath, stagedBadges, onSelectFile }) => {
  if (!nodes.length) {
    return <div className="px-3 py-6 text-center text-xs text-zinc-500">当前工作空间暂无 Markdown 文件</div>
  }
  return (
    <div className="space-y-0.5 py-1">
      {nodes.map((n) => (
        <TreeNodeItem
          key={n.path}
          node={n}
          depth={0}
          selectedPath={selectedPath}
          stagedBadges={stagedBadges}
          onSelectFile={onSelectFile}
        />
      ))}
    </div>
  )
}
