import { useQuery } from '@tanstack/react-query'
import {
  Area, AreaChart, Bar, BarChart, CartesianGrid, Cell, Legend, Line, LineChart, Pie, PieChart,
  ResponsiveContainer, Tooltip, XAxis, YAxis,
} from 'recharts'
import {
  Activity, AlertTriangle, ArrowUpRight, Bot, CheckCircle2, CircleDot, Clock, Database,
  ListChecks, Lock, Server, ShieldAlert,
} from 'lucide-react'
import { api } from '@/services/api'
import type { Overview } from '@/types'
import { Card, CardHeader } from '@/components/Card'
import { Badge } from '@/components/Badge'
import { ErrorState, Loading, Empty } from '@/components/States'
import { cn, relativeTime, remaining } from '@/lib/utils'

const STATUS_COLORS: Record<string, string> = {
  ONLINE: '#10b981', BUSY: '#f59e0b', IDLE: '#0ea5e9', OFFLINE: '#94a3b8', DISABLED: '#ef4444',
}

export function DashboardPage() {
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['overview'],
    queryFn: () => api.get<Overview>('/api/v1/dashboard/overview'),
    refetchInterval: 15_000,
  })

  if (isLoading) return <Loading label="Loading dashboard" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />
  if (!data) return null

  const s = data.stats
  const cards = [
    { label: 'Total agents', value: s.total_agents, hint: `${s.online_agents} active`, icon: Bot },
    { label: 'Active tasks', value: s.active_tasks, hint: `${s.completed_tasks} completed`, icon: ListChecks },
    { label: 'Active locks', value: s.active_locks, hint: 'live leases', icon: Lock },
    { label: 'Open conflicts', value: s.open_conflicts, hint: s.open_conflicts > 0 ? 'needs review' : 'clean', icon: ShieldAlert },
  ]

  const pie = Object.entries(s.agents_by_status ?? {}).map(([name, value]) => ({ name, value }))

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Dashboard</h1>
          <p className="mt-0.5 text-sm text-muted">
            Live coordination state across {s.workspaces} workspace{s.workspaces === 1 ? '' : 's'}.
          </p>
        </div>
        <div className="flex items-center gap-2 text-[11px] text-muted">
          <span className={cn('inline-flex items-center gap-1', data.health.database === 'connected' ? 'text-emerald-600' : 'text-red-600')}>
            <Database className="h-3 w-3" /> DB {data.health.database}
          </span>
          <span className={cn('inline-flex items-center gap-1', data.health.redis === 'connected' ? 'text-emerald-600' : 'text-red-600')}>
            <Server className="h-3 w-3" /> Redis {data.health.redis}
          </span>
          <span className="inline-flex items-center gap-1">
            <Clock className="h-3 w-3" /> up {Math.floor(data.health.uptime_seconds / 3600)}h
          </span>
        </div>
      </div>

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {cards.map(({ label, value, hint, icon: Icon }) => (
          <Card key={label} className="p-5">
            <div className="flex items-start justify-between">
              <div>
                <p className="text-xs font-medium text-muted">{label}</p>
                <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums">{value}</p>
                <p className="mt-0.5 text-[11px] text-muted">{hint}</p>
              </div>
              <div className="rounded-lg bg-navy-50 p-2 text-navy-700 dark:bg-white/5 dark:text-navy-200">
                <Icon className="h-4 w-4" />
              </div>
            </div>
          </Card>
        ))}
      </div>

      <div className="grid gap-4 lg:grid-cols-3">
        <Card className="lg:col-span-2">
          <CardHeader title="Agent activity" subtitle="Domain events per day, last 14 days" />
          <div className="h-60 px-2 py-3">
            <ResponsiveContainer width="100%" height="100%">
              <AreaChart data={data.agent_activity} margin={{ top: 8, right: 16, left: -18, bottom: 0 }}>
                <defs>
                  <linearGradient id="fillActivity" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stopColor="#2f4376" stopOpacity={0.32} />
                    <stop offset="100%" stopColor="#2f4376" stopOpacity={0.02} />
                  </linearGradient>
                </defs>
                <CartesianGrid strokeDasharray="3 3" stroke="hsl(var(--border))" vertical={false} />
                <XAxis dataKey="label" tick={{ fontSize: 11 }} stroke="hsl(var(--muted))" />
                <YAxis tick={{ fontSize: 11 }} stroke="hsl(var(--muted))" allowDecimals={false} />
                <Tooltip contentStyle={tooltipStyle} />
                <Area type="monotone" dataKey="value" name="events" stroke="#2f4376" strokeWidth={2} fill="url(#fillActivity)" />
              </AreaChart>
            </ResponsiveContainer>
          </div>
        </Card>

        <Card>
          <CardHeader title="Agent status" subtitle="Distribution across workspaces" />
          <div className="h-60">
            {pie.length === 0 ? (
              <Empty title="No agents yet" hint="Register an agent to see distribution." icon={<Bot className="h-6 w-6" />} />
            ) : (
              <ResponsiveContainer width="100%" height="100%">
                <PieChart>
                  <Pie data={pie} dataKey="value" nameKey="name" innerRadius={45} outerRadius={72} paddingAngle={2}>
                    {pie.map((entry) => (
                      <Cell key={entry.name} fill={STATUS_COLORS[entry.name] ?? '#94a3b8'} />
                    ))}
                  </Pie>
                  <Legend iconType="circle" wrapperStyle={{ fontSize: 11 }} />
                  <Tooltip contentStyle={tooltipStyle} />
                </PieChart>
              </ResponsiveContainer>
            )}
          </div>
        </Card>

        <Card>
          <CardHeader title="Task completion" subtitle="Completed per day" />
          <div className="h-52 px-2 py-2">
            <ResponsiveContainer width="100%" height="100%">
              <BarChart data={data.task_completion} margin={{ top: 8, right: 12, left: -20, bottom: 0 }}>
                <CartesianGrid strokeDasharray="3 3" stroke="hsl(var(--border))" vertical={false} />
                <XAxis dataKey="label" tick={{ fontSize: 10 }} stroke="hsl(var(--muted))" />
                <YAxis tick={{ fontSize: 10 }} stroke="hsl(var(--muted))" allowDecimals={false} />
                <Tooltip contentStyle={tooltipStyle} />
                <Bar dataKey="value" name="completed" fill="#4a6cb0" radius={[3, 3, 0, 0]} maxBarSize={22} />
              </BarChart>
            </ResponsiveContainer>
          </div>
        </Card>

        <Card>
          <CardHeader title="Conflict trend" subtitle="Detected per day" />
          <div className="h-52 px-2 py-2">
            <ResponsiveContainer width="100%" height="100%">
              <LineChart data={data.conflict_trend} margin={{ top: 8, right: 12, left: -20, bottom: 0 }}>
                <CartesianGrid strokeDasharray="3 3" stroke="hsl(var(--border))" vertical={false} />
                <XAxis dataKey="label" tick={{ fontSize: 10 }} stroke="hsl(var(--muted))" />
                <YAxis tick={{ fontSize: 10 }} stroke="hsl(var(--muted))" allowDecimals={false} />
                <Tooltip contentStyle={tooltipStyle} />
                <Line type="monotone" dataKey="value" name="detected" stroke="#ef4444" strokeWidth={2} dot={false} />
              </LineChart>
            </ResponsiveContainer>
          </div>
        </Card>

        <Card>
          <CardHeader title="System health" subtitle="Dependency probes" />
          <div className="space-y-3 px-5 py-4 text-sm">
            <HealthRow label="PostgreSQL" value={data.health.database} />
            <HealthRow label="Redis" value={data.health.redis} />
            <HealthRow label="MCP server" value={data.health.mcp} />
            <div className="border-t pt-3 text-[11px] text-muted">
              Checked {relativeTime(data.health.checked_at)} · uptime {formatUptime(data.health.uptime_seconds)}
            </div>
          </div>
        </Card>
      </div>

      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="Currently active agents" subtitle="Most recently seen" action={<span className="text-[11px] text-muted">{data.active_agents.length}</span>} />
          {data.active_agents.length === 0 ? (
            <Empty title="No agents registered" hint="Agents appear here once they register and authenticate." icon={<Bot className="h-6 w-6" />} />
          ) : (
            <ul className="divide-y">
              {data.active_agents.map((a) => (
                <li key={a.agent_id} className="flex items-center gap-3 px-5 py-2.5">
                  <div className="flex h-7 w-7 items-center justify-center rounded-full bg-navy-50 text-[10px] font-semibold text-navy-700 dark:bg-white/5 dark:text-navy-200">
                    {a.name.slice(0, 2).toUpperCase()}
                  </div>
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-xs font-medium">{a.name}</p>
                    <p className="truncate text-[11px] text-muted">{a.provider} · {a.model || a.runtime || 'runtime unknown'}</p>
                  </div>
                  <span className="text-[11px] text-muted">{a.active_tasks} tasks · {a.active_locks} locks</span>
                  <Badge value={a.status} />
                </li>
              ))}
            </ul>
          )}
        </Card>

        <Card>
          <CardHeader title="Active resource locks" subtitle="Live leases and fencing tokens" action={<Lock className="h-4 w-4 text-muted" />} />
          {data.recent_locks.length === 0 ? (
            <Empty title="No active locks" hint="Resources are free." icon={<Lock className="h-6 w-6" />} />
          ) : (
            <ul className="divide-y">
              {data.recent_locks.map((l) => (
                <li key={l.lock_id} className="flex items-center gap-3 px-5 py-2.5">
                  <Lock className="h-3.5 w-3.5 text-muted" />
                  <div className="min-w-0 flex-1">
                    <p className="truncate font-mono text-[11px]">{l.resource_key}</p>
                    <p className="text-[11px] text-muted">{l.owner_name} · token {l.fencing_token}</p>
                  </div>
                  <span className="text-[11px] tabular-nums text-muted">{remaining(l.remaining_ms)}</span>
                  <Badge value={l.lock_type} />
                </li>
              ))}
            </ul>
          )}
        </Card>

        <Card>
          <CardHeader title="Pending conflicts" subtitle="Open, escalated and investigating" action={<AlertTriangle className="h-4 w-4 text-muted" />} />
          {data.pending_conflicts.length === 0 ? (
            <Empty title="No conflicts" hint="No overlapping work detected." icon={<CheckCircle2 className="h-6 w-6" />} />
          ) : (
            <ul className="divide-y">
              {data.pending_conflicts.map((c) => (
                <li key={c.conflict_id} className="flex items-start gap-3 px-5 py-2.5">
                  <ShieldAlert className="mt-0.5 h-3.5 w-3.5 text-muted" />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-xs font-medium">{c.title}</p>
                    <p className="truncate text-[11px] text-muted">{c.conflict_type} · {relativeTime(c.detected_at)}</p>
                  </div>
                  <Badge value={c.severity} />
                </li>
              ))}
            </ul>
          )}
        </Card>

        <Card>
          <CardHeader title="Recent activity" subtitle="Event stream" action={<Activity className="h-4 w-4 text-muted" />} />
          {data.recent_events.length === 0 ? (
            <Empty title="No events yet" hint="Domain events appear as agents work." icon={<Activity className="h-6 w-6" />} />
          ) : (
            <ul className="max-h-72 divide-y overflow-y-auto scroll-thin">
              {data.recent_events.map((e) => (
                <li key={e.id} className="flex items-center gap-3 px-5 py-2">
                  <CircleDot className="h-3 w-3 shrink-0 text-muted" />
                  <span className="truncate text-[11px] font-mono">{e.type}</span>
                  <span className="ml-auto shrink-0 text-[10px] text-muted">{relativeTime(e.created_at)}</span>
                </li>
              ))}
            </ul>
          )}
        </Card>
      </div>

      <a
        href="/mcp-connections"
        className="flex items-center justify-between rounded-xl border bg-surface px-5 py-4 transition-colors hover:border-navy-300"
      >
        <div>
          <p className="text-sm font-medium">Connect an MCP client</p>
          <p className="mt-0.5 text-xs text-muted">Streamable HTTP at <code className="font-mono">/mcp</code>, or stdio via <code className="font-mono">agentcollab mcp stdio</code>.</p>
        </div>
        <ArrowUpRight className="h-4 w-4 text-muted" />
      </a>
    </div>
  )
}

function HealthRow({ label, value }: { label: string; value: string }) {
  const ok = value === 'connected' || value === 'available'
  return (
    <div className="flex items-center justify-between">
      <span className="text-xs text-muted">{label}</span>
      <span className={cn('inline-flex items-center gap-1.5 text-xs font-medium', ok ? 'text-emerald-600 dark:text-emerald-400' : 'text-red-600 dark:text-red-400')}>
        <span className={cn('h-1.5 w-1.5 rounded-full', ok ? 'bg-emerald-500' : 'bg-red-500')} />
        {value}
      </span>
    </div>
  )
}

function formatUptime(sec: number): string {
  if (sec < 60) return `${sec}s`
  if (sec < 3600) return `${Math.floor(sec / 60)}m`
  if (sec < 86400) return `${Math.floor(sec / 3600)}h ${Math.floor((sec % 3600) / 60)}m`
  return `${Math.floor(sec / 86400)}d`
}

const tooltipStyle = {
  background: 'hsl(var(--surface))',
  border: '1px solid hsl(var(--border))',
  borderRadius: 8,
  fontSize: 12,
  color: 'hsl(var(--ink))',
}
