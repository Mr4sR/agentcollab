import { NavLink, Outlet, useNavigate } from 'react-router-dom'
import { useEffect, useMemo, useState } from 'react'
import {
  Activity, BookOpen, Bot, CircleDot, Cpu, FileText, GitBranch, KeyRound, LayoutDashboard,
  ListChecks, Lock, LogOut, Menu, Moon, MessageSquare, ScrollText, Server, Settings, ShieldAlert, Sun,
  Users, Wifi, X,
} from 'lucide-react'
import { useAuth } from '@/hooks/useAuth'
import { useEventStream } from '@/hooks/useEventStream'
import { cn, relativeTime } from '@/lib/utils'

interface NavItem {
  to: string
  label: string
  icon: typeof LayoutDashboard
  end?: boolean
}

interface NavGroup {
  label: string
  items: NavItem[]
}

const NAV: NavGroup[] = [
  {
    label: 'Overview',
    items: [{ to: '/', label: 'Dashboard', icon: LayoutDashboard, end: true }],
  },
  {
    label: 'Workspace',
    items: [
      { to: '/workspaces', label: 'Workspaces', icon: GitBranch },
      { to: '/agents', label: 'Agents', icon: Bot },
      { to: '/tasks', label: 'Tasks', icon: ListChecks },
      { to: '/resources', label: 'Resources', icon: FileText },
      { to: '/messages', label: 'Messages', icon: MessageSquare },
      { to: '/contexts', label: 'Shared Context', icon: BookOpen },
      { to: '/decisions', label: 'Decisions', icon: CircleDot },
    ],
  },
  {
    label: 'Collaboration',
    items: [
      { to: '/locks', label: 'Active Locks', icon: Lock },
      { to: '/conflicts', label: 'Conflicts', icon: ShieldAlert },
      { to: '/activity', label: 'Activity Logs', icon: Activity },
    ],
  },
  {
    label: 'Administration',
    items: [
      { to: '/users', label: 'Users', icon: Users },
      { to: '/roles', label: 'Roles & Permissions', icon: ShieldAlert },
      { to: '/api-keys', label: 'API Keys', icon: KeyRound },
      { to: '/mcp-connections', label: 'MCP Connections', icon: Cpu },
      { to: '/settings', label: 'Settings', icon: Settings },
    ],
  },
  {
    label: 'System',
    items: [
      { to: '/health', label: 'System Health', icon: Server },
      { to: '/audit', label: 'Audit Logs', icon: ScrollText },
    ],
  },
]

export function AppLayout() {
  const { user, logout } = useAuth()
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  const [dark, setDark] = useState(() => localStorage.getItem('ac-theme') === 'dark')
  const { connected, events } = useEventStream()

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark)
    localStorage.setItem('ac-theme', dark ? 'dark' : 'light')
  }, [dark])

  const latest = useMemo(() => events.slice(0, 3), [events])

  async function doLogout() {
    await logout()
    navigate('/login', { replace: true })
  }

  return (
    <div className="min-h-screen bg-canvas">
      <aside
        className={cn(
          'fixed inset-y-0 left-0 z-40 flex w-64 flex-col border-r bg-surface transition-transform lg:translate-x-0',
          open ? 'translate-x-0' : '-translate-x-full',
        )}
      >
        <div className="flex h-14 items-center justify-between border-b px-4">
          <div className="flex items-center gap-2.5">
            <div className="flex h-7 w-7 items-center justify-center rounded-md bg-navy-900 text-white dark:bg-white dark:text-navy-950">
              <Cpu className="h-4 w-4" />
            </div>
            <span className="text-sm font-semibold tracking-tight">AgentCollab</span>
          </div>
          <button className="lg:hidden" onClick={() => setOpen(false)} aria-label="Close navigation">
            <X className="h-4 w-4" />
          </button>
        </div>

        <nav className="flex-1 overflow-y-auto scroll-thin px-3 py-4">
          {NAV.map((group) => (
            <div key={group.label} className="mb-4">
              <p className="mb-1.5 px-2 text-[10px] font-semibold uppercase tracking-wider text-muted/70">
                {group.label}
              </p>
              <ul className="space-y-0.5">
                {group.items.map(({ to, label, icon: Icon, end }) => (
                  <li key={to}>
                    <NavLink
                      to={to}
                      end={end}
                      onClick={() => setOpen(false)}
                      className={({ isActive }) =>
                        cn(
                          'flex items-center gap-2.5 rounded-md px-2 py-1.5 text-[13px] transition-colors',
                          isActive
                            ? 'bg-navy-50 font-medium text-navy-900 dark:bg-white/10 dark:text-white'
                            : 'text-muted hover:bg-navy-50/60 hover:text-ink dark:hover:bg-white/5',
                        )
                      }
                    >
                      <Icon className="h-4 w-4 shrink-0" />
                      {label}
                    </NavLink>
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </nav>

        <div className="border-t px-3 py-3">
          <div className="flex items-center gap-2 rounded-md px-2 py-1.5">
            <div className="flex h-7 w-7 items-center justify-center rounded-full bg-navy-900 text-[11px] font-semibold text-white dark:bg-white dark:text-navy-950">
              {(user?.name ?? '?').slice(0, 1).toUpperCase()}
            </div>
            <div className="min-w-0 flex-1">
              <p className="truncate text-xs font-medium">{user?.name}</p>
              <p className="truncate text-[10px] text-muted">{user?.role_key?.replace('_', ' ')}</p>
            </div>
            <button onClick={doLogout} className="rounded p-1 text-muted hover:text-ink" aria-label="Sign out">
              <LogOut className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </aside>

      {open ? <div className="fixed inset-0 z-30 bg-black/30 lg:hidden" onClick={() => setOpen(false)} /> : null}

      <div className="lg:pl-64">
        <header className="sticky top-0 z-20 flex h-14 items-center gap-3 border-b bg-surface/90 px-4 backdrop-blur">
          <button className="lg:hidden" onClick={() => setOpen(true)} aria-label="Open navigation">
            <Menu className="h-5 w-5" />
          </button>
          <div className="flex items-center gap-1.5 text-[11px] text-muted">
            <Wifi className={cn('h-3.5 w-3.5', connected ? 'text-emerald-500' : 'text-slate-400')} />
            {connected ? 'Live' : 'Reconnecting'}
          </div>
          <div className="ml-auto flex items-center gap-2">
            {latest.length > 0 ? (
              <span className="hidden max-w-[320px] truncate text-[11px] text-muted md:block">
                {labelFor(latest[0].type)} · {relativeTime(latest[0].at)}
              </span>
            ) : null}
            <button
              className="rounded-md border p-1.5 text-muted hover:text-ink"
              onClick={() => setDark((v) => !v)}
              aria-label="Toggle theme"
            >
              {dark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </button>
          </div>
        </header>
        <main className="mx-auto max-w-[1400px] px-4 py-6 md:px-6">
          <Outlet />
        </main>
      </div>
    </div>
  )
}

function labelFor(type: string): string {
  return type
    .replace('.', ' ')
    .replace(/_/g, ' ')
    .replace(/\b\w/g, (c) => c.toUpperCase())
}
