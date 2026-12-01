import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

export function formatDate(value?: string | null): string {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
}

export function relativeTime(value?: string | null): string {
  if (!value) return 'never'
  const d = new Date(value).getTime()
  if (Number.isNaN(d)) return 'never'
  const diff = Date.now() - d
  const abs = Math.abs(diff)
  const units: Array<[number, string]> = [
    [1000, 's'], [60_000, 'm'], [3_600_000, 'h'], [86_400_000, 'd'], [604_800_000, 'w'],
  ]
  if (abs < 60_000) return `${Math.round(abs / 1000)}s ago`
  if (abs < 3_600_000) return `${Math.round(abs / 60_000)}m ago`
  if (abs < 86_400_000) return `${Math.round(abs / 3_600_000)}h ago`
  if (abs < 604_800_000) return `${Math.round(abs / 86_400_000)}d ago`
  void units
  return `${Math.round(abs / 604_800_000)}w ago`
}

export function remaining(ms: number): string {
  if (ms <= 0) return 'expired'
  const s = Math.floor(ms / 1000)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${s % 60}s`
  return `${Math.floor(m / 60)}h ${m % 60}m`
}

export const statusTone: Record<string, string> = {
  ONLINE: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300',
  IDLE: 'bg-sky-50 text-sky-700 dark:bg-sky-500/10 dark:text-sky-300',
  BUSY: 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300',
  OFFLINE: 'bg-slate-100 text-slate-600 dark:bg-slate-500/10 dark:text-slate-300',
  DISABLED: 'bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300',
  BACKLOG: 'bg-slate-100 text-slate-600 dark:bg-slate-500/10 dark:text-slate-300',
  AVAILABLE: 'bg-sky-50 text-sky-700 dark:bg-sky-500/10 dark:text-sky-300',
  CLAIMED: 'bg-indigo-50 text-indigo-700 dark:bg-indigo-500/10 dark:text-indigo-300',
  IN_PROGRESS: 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300',
  BLOCKED: 'bg-orange-50 text-orange-700 dark:bg-orange-500/10 dark:text-orange-300',
  REVIEW: 'bg-violet-50 text-violet-700 dark:bg-violet-500/10 dark:text-violet-300',
  COMPLETED: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300',
  CANCELLED: 'bg-slate-100 text-slate-500 dark:bg-slate-500/10 dark:text-slate-400',
  OPEN: 'bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300',
  INVESTIGATING: 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300',
  ESCALATED: 'bg-orange-50 text-orange-700 dark:bg-orange-500/10 dark:text-orange-300',
  RESOLVED: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300',
  REJECTED: 'bg-slate-100 text-slate-600 dark:bg-slate-500/10 dark:text-slate-300',
  LOW: 'bg-slate-100 text-slate-600 dark:bg-slate-500/10 dark:text-slate-300',
  MEDIUM: 'bg-sky-50 text-sky-700 dark:bg-sky-500/10 dark:text-sky-300',
  HIGH: 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300',
  CRITICAL: 'bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300',
  PROPOSED: 'bg-sky-50 text-sky-700 dark:bg-sky-500/10 dark:text-sky-300',
  UNDER_REVIEW: 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300',
  APPROVED: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300',
  SUPERSEDED: 'bg-slate-100 text-slate-500 dark:bg-slate-500/10 dark:text-slate-400',
  ok: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300',
  warning: 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300',
  failed: 'bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300',
  connected: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300',
  unavailable: 'bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300',
}
