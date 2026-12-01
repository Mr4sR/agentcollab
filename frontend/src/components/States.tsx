import { AlertTriangle, Loader2, RefreshCw } from 'lucide-react'
import type { ReactNode } from 'react'
import { errorMessage } from '@/services/api'

export function Loading({ label = 'Loading', className }: { label?: string; className?: string }) {
  return (
    <div className={`flex items-center gap-2 py-10 text-sm text-muted ${className ?? ''}`}>
      <Loader2 className="h-4 w-4 animate-spin" />
      {label}…
    </div>
  )
}

export function ErrorState({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  return (
    <div className="flex flex-col items-start gap-3 rounded-lg border border-red-200 bg-red-50/50 px-4 py-3 text-sm dark:border-red-500/20 dark:bg-red-500/5">
      <div className="flex items-center gap-2 text-red-700 dark:text-red-300">
        <AlertTriangle className="h-4 w-4" />
        <span className="font-medium">{errorMessage(error)}</span>
      </div>
      {onRetry ? (
        <button className="btn-ghost text-xs" onClick={onRetry} type="button">
          <RefreshCw className="h-3.5 w-3.5" /> Retry
        </button>
      ) : null}
    </div>
  )
}

export function Empty({ title, hint, icon }: { title: string; hint?: ReactNode; icon?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 px-6 py-14 text-center">
      {icon ? <div className="text-muted">{icon}</div> : null}
      <p className="text-sm font-medium">{title}</p>
      {hint ? <p className="max-w-sm text-xs text-muted">{hint}</p> : null}
    </div>
  )
}
