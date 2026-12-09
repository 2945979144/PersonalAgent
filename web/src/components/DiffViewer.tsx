import React from 'react'

interface DiffViewerProps {
  diff: string
}

export const DiffViewer: React.FC<DiffViewerProps> = ({ diff }) => {
  const lines = (diff || '').split('\n')

  return (
    <div className="overflow-x-auto rounded-lg border border-zinc-800 bg-zinc-950 font-mono text-xs leading-5">
      {lines.map((line, i) => {
        let cls = 'text-zinc-400 px-3 py-0.5 whitespace-pre'
        if (line.startsWith('+++') || line.startsWith('---')) {
          cls = 'text-zinc-500 bg-zinc-900/60 px-3 py-0.5 whitespace-pre font-semibold'
        } else if (line.startsWith('@@')) {
          cls = 'text-sky-400 bg-sky-950/30 px-3 py-0.5 whitespace-pre'
        } else if (line.startsWith('+')) {
          cls = 'text-emerald-300 bg-emerald-950/40 px-3 py-0.5 whitespace-pre'
        } else if (line.startsWith('-')) {
          cls = 'text-rose-300 bg-rose-950/40 px-3 py-0.5 whitespace-pre'
        }
        return (
          <div key={i} className={cls}>
            {line || ' '}
          </div>
        )
      })}
    </div>
  )
}
