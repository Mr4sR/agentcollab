import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'

export function Badge({ value, className, children }: { value?: string; className?: string; children?: ReactNode }) {
  const tone = value ? toneFor(value) : ''
  return (
    <span className={cn('badge', tone, className)}>
      {children ?? value}
    </span>
  )
}

function toneFor(value: string): string {
  const map: Record<string, string> = {
    ONLINE: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
    IDLE: 'bg-sky-500/10 text-sky-600 dark:text-sky-400',
    BUSY: 'bg-amber-500/10 text-amber-600 dark:text-amber-400',
    OFFLINE: 'bg-slate-500/10 text-slate-500 dark:text-slate-400',
    DISABLED: 'bg-red-500/10 text-red-600 dark:text-red-400',
    AVAILABLE: 'bg-sky-500/10 text-sky-600 dark:text-sky-400',
    CLAIMED: 'bg-indigo-500/10 text-indigo-600 dark:text-indigo-400',
    IN_PROGRESS: 'bg-amber-500/10 text-amber-600 dark:text-amber-400',
    BLOCKED: 'bg-orange-500/10 text-orange-600 dark:text-orange-400',
    REVIEW: 'bg-violet-500/10 text-violet-600 dark:text-violet-400',
    COMPLETED: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
    BACKLOG: 'bg-slate-500/10 text-slate-500 dark:text-slate-400',
    CANCELLED: 'bg-slate-500/10 text-slate-400',
    OPEN: 'bg-red-500/10 text-red-600 dark:text-red-400',
    INVESTIGATING: 'bg-amber-500/10 text-amber-600 dark:text-amber-400',
    ESCALATED: 'bg-orange-500/10 text-orange-600 dark:text-orange-400',
    RESOLVED: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
    REJECTED: 'bg-slate-500/10 text-slate-500 dark:text-slate-400',
    LOW: 'bg-slate-500/10 text-slate-500 dark:text-slate-400',
    MEDIUM: 'bg-sky-500/10 text-sky-600 dark:text-sky-400',
    HIGH: 'bg-amber-500/10 text-amber-600 dark:text-amber-400',
    CRITICAL: 'bg-red-500/10 text-red-600 dark:text-red-400',
    PROPOSED: 'bg-sky-500/10 text-sky-600 dark:text-sky-400',
    UNDER_REVIEW: 'bg-amber-500/10 text-amber-600 dark:text-amber-400',
    APPROVED: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
    SUPERSEDED: 'bg-slate-500/10 text-slate-400',
    ACTIVE: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
    RELEASED: 'bg-slate-500/10 text-slate-500 dark:text-slate-400',
    EXPIRED: 'bg-orange-500/10 text-orange-600 dark:text-orange-400',
    FORCE_RELEASED: 'bg-red-500/10 text-red-600 dark:text-red-400',
    EXCLUSIVE: 'bg-red-500/10 text-red-600 dark:text-red-400',
    SHARED: 'bg-sky-500/10 text-sky-600 dark:text-sky-400',
    OPTIMISTIC: 'bg-violet-500/10 text-violet-600 dark:text-violet-400',
  }
  return map[value] ?? 'bg-slate-500/10 text-slate-500'
}
