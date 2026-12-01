import { useMemo, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Bot, KeyRound, Loader2, Plus, RefreshCw, Search, ShieldOff, X } from 'lucide-react'
import { api, errorMessage } from '@/services/api'
import type { Agent, Workspace } from '@/types'
import { Badge } from '@/components/Badge'
import { Card } from '@/components/Card'
import { Empty, ErrorState, Loading } from '@/components/States'
import { cn, formatDate, relativeTime } from '@/lib/utils'
import { useCan } from '@/hooks/useAuth'

export function AgentsPage() {
  const canManage = useCan('agent.manage')
  const [status, setStatus] = useState('')
  const [search, setSearch] = useState('')
  const [creating, setCreating] = useState(false)
  const [selected, setSelected] = useState<Agent | null>(null)
  const [credential, setCredential] = useState<string | null>(null)

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['agents', status],
    queryFn: () => api.get<{ agents: Agent[]; total: number }>(`/api/v1/agents?limit=100${status ? `&status=${status}` : ''}`),
    refetchInterval: 20_000,
  })

  const filtered = useMemo(() => {
    const list = data?.agents ?? []
    if (!search.trim()) return list
    const q = search.toLowerCase()
    return list.filter((a) => a.name.toLowerCase().includes(q) || a.provider.toLowerCase().includes(q))
  }, [data, search])

  if (isLoading) return <Loading label="Loading agents" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Agents</h1>
          <p className="mt-0.5 text-sm text-muted">{data?.total ?? 0} registered across your workspaces.</p>
        </div>
        <div className="flex items-center gap-2">
          <div className="relative">
            <Search className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
            <input className="input h-8 w-56 pl-8 text-xs" placeholder="Search name or provider"
              value={search} onChange={(e) => setSearch(e.target.value)} />
          </div>
          <select className="input h-8 w-36 text-xs" value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">All statuses</option>
            {['ONLINE', 'IDLE', 'BUSY', 'OFFLINE', 'DISABLED'].map((s) => <option key={s} value={s}>{s}</option>)}
          </select>
          {canManage ? (
            <button className="btn-primary h-8 text-xs" onClick={() => setCreating(true)} type="button">
              <Plus className="h-3.5 w-3.5" /> Register agent
            </button>
          ) : null}
        </div>
      </div>

      {credential ? <CredentialNotice value={credential} onClose={() => setCredential(null)} /> : null}

      <Card>
        {filtered.length === 0 ? (
          <Empty title="No agents match" hint="Register an agent to coordinate it through MCP." icon={<Bot className="h-6 w-6" />} />
        ) : (
          <div className="overflow-x-auto scroll-thin">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b text-left text-[11px] uppercase tracking-wide text-muted">
                  <th className="px-5 py-2.5 font-medium">Agent</th>
                  <th className="px-4 py-2.5 font-medium">Provider</th>
                  <th className="px-4 py-2.5 font-medium">Runtime</th>
                  <th className="px-4 py-2.5 font-medium">Role</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 font-medium">Workload</th>
                  <th className="px-4 py-2.5 font-medium">Last activity</th>
                  <th className="px-4 py-2.5" />
                </tr>
              </thead>
              <tbody className="divide-y">
                {filtered.map((a) => (
                  <tr key={a.agent_id} className="transition-colors hover:bg-navy-50/40 dark:hover:bg-white/[0.03]">
                    <td className="px-5 py-3">
                      <p className="font-medium">{a.name}</p>
                      <p className="font-mono text-[10px] text-muted">{a.agent_id.slice(0, 18)}…</p>
                    </td>
                    <td className="px-4 py-3 text-xs">{a.provider}</td>
                    <td className="px-4 py-3 text-xs text-muted">{a.runtime || '—'}</td>
                    <td className="px-4 py-3 text-xs capitalize text-muted">{a.role}</td>
                    <td className="px-4 py-3"><Badge value={a.status} /></td>
                    <td className="px-4 py-3 text-xs tabular-nums text-muted">{a.active_tasks}t · {a.active_locks}l</td>
                    <td className="px-4 py-3 text-xs text-muted">{relativeTime(a.last_seen_at)}</td>
                    <td className="px-4 py-3 text-right">
                      <button className="text-xs font-medium text-navy-700 hover:underline dark:text-navy-200"
                        onClick={() => setSelected(a)} type="button">
                        Details
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>

      {creating ? (
        <RegisterAgentDialog
          onClose={() => setCreating(false)}
          onCreated={(key) => {
            setCreating(false)
            setCredential(key)
            refetch()
          }}
        />
      ) : null}

      {selected ? (
        <AgentDrawer agent={selected} onClose={() => setSelected(null)} canManage={canManage}
          onKeyRotated={(key) => setCredential(key)} />
      ) : null}
    </div>
  )
}

function CredentialNotice({ value, onClose }: { value: string; onClose: () => void }) {
  return (
    <div className="flex items-start gap-3 rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-3 dark:border-emerald-500/20 dark:bg-emerald-500/10">
      <KeyRound className="mt-0.5 h-4 w-4 shrink-0 text-emerald-700 dark:text-emerald-300" />
      <div className="min-w-0 flex-1">
        <p className="text-xs font-medium text-emerald-800 dark:text-emerald-200">
          Agent API key — copy it now, it will not be shown again.
        </p>
        <code className="mt-1 block select-all break-all rounded bg-white/70 px-2 py-1 font-mono text-[11px] dark:bg-black/30">
          {value}
        </code>
      </div>
      <button onClick={onClose} aria-label="Dismiss" className="text-emerald-700 dark:text-emerald-300">
        <X className="h-4 w-4" />
      </button>
    </div>
  )
}

function RegisterAgentDialog({ onClose, onCreated }: { onClose: () => void; onCreated: (key: string) => void }) {
  const [form, setForm] = useState({ workspaceId: '', name: '', description: '', provider: 'openai', model: '', runtime: '', role: 'developer', capabilities: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { data: ws } = useQuery({
    queryKey: ['workspaces'],
    queryFn: () => api.get<{ workspaces: Workspace[] }>('/api/v1/workspaces'),
  })

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const workspaceId = form.workspaceId || ws?.workspaces[0]?.id
      const res = await api.post<{ api_key: string }>('/api/v1/agents', {
        workspace_id: workspaceId,
        name: form.name,
        description: form.description,
        provider: form.provider,
        model: form.model,
        runtime: form.runtime,
        role: form.role,
        capabilities: form.capabilities.split(',').map((s) => s.trim()).filter(Boolean),
      })
      onCreated(res.api_key)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title="Register agent" onClose={onClose}>
      <form onSubmit={submit} className="space-y-3">
        <div>
          <label className="label" htmlFor="ws">Workspace</label>
          <select id="ws" className="input" value={form.workspaceId}
            onChange={(e) => setForm({ ...form, workspaceId: e.target.value })} required>
            <option value="">Select workspace</option>
            {(ws?.workspaces ?? []).map((w) => <option key={w.id} value={w.id}>{w.name}</option>)}
          </select>
        </div>
        <div>
          <label className="label" htmlFor="name">Name</label>
          <input id="name" className="input" required value={form.name}
            onChange={(e) => setForm({ ...form, name: e.target.value })} />
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="label" htmlFor="provider">Provider</label>
            <select id="provider" className="input" value={form.provider}
              onChange={(e) => setForm({ ...form, provider: e.target.value })}>
              {['openai', 'anthropic', 'google', 'cursor', 'copilot', 'langchain', 'langgraph', 'crewai', 'autogen', 'custom'].map((p) => (
                <option key={p} value={p}>{p}</option>
              ))}
            </select>
          </div>
          <div>
            <label className="label" htmlFor="role">Role</label>
            <select id="role" className="input" value={form.role}
              onChange={(e) => setForm({ ...form, role: e.target.value })}>
              <option value="developer">developer</option>
              <option value="reviewer">reviewer</option>
              <option value="coordinator">coordinator</option>
            </select>
          </div>
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="label" htmlFor="model">Model</label>
            <input id="model" className="input" value={form.model}
              onChange={(e) => setForm({ ...form, model: e.target.value })} />
          </div>
          <div>
            <label className="label" htmlFor="runtime">Runtime</label>
            <input id="runtime" className="input" value={form.runtime}
              onChange={(e) => setForm({ ...form, runtime: e.target.value })} />
          </div>
        </div>
        <div>
          <label className="label" htmlFor="caps">Capabilities (comma separated)</label>
          <input id="caps" className="input" value={form.capabilities}
            onChange={(e) => setForm({ ...form, capabilities: e.target.value })} />
        </div>
        {error ? <p className="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{error}</p> : null}
        <div className="flex justify-end gap-2 pt-1">
          <button type="button" className="btn-ghost" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn-primary" disabled={busy}>
            {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Register
          </button>
        </div>
      </form>
    </Modal>
  )
}

function AgentDrawer({ agent, onClose, canManage, onKeyRotated }: {
  agent: Agent; onClose: () => void; canManage: boolean; onKeyRotated: (key: string) => void
}) {
  const queryClient = useQueryClient()
  const [busy, setBusy] = useState(false)
  const { data } = useQuery({
    queryKey: ['agent', agent.agent_id],
    queryFn: () => api.get<{ agent: Agent; activity: unknown; tasks: unknown }>(`/api/v1/agents/${agent.agent_id}`),
  })
  const detail = data?.agent ?? agent

  async function setStatus(status: string) {
    setBusy(true)
    try {
      await api.put(`/api/v1/agents/${agent.agent_id}`, { status })
      await queryClient.invalidateQueries({ queryKey: ['agents'] })
      await queryClient.invalidateQueries({ queryKey: ['agent', agent.agent_id] })
    } finally {
      setBusy(false)
    }
  }

  async function rotate() {
    setBusy(true)
    try {
      const res = await api.post<{ api_key: string }>(`/api/v1/agents/${agent.agent_id}/rotate-key`)
      onKeyRotated(res.api_key)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title={detail.name} onClose={onClose} wide>
      <div className="grid gap-4 md:grid-cols-2">
        <div className="space-y-2 text-xs">
          <Row label="Agent ID" value={detail.agent_id} mono />
          <Row label="Provider" value={detail.provider} />
          <Row label="Model" value={detail.model || '—'} />
          <Row label="Runtime" value={detail.runtime || '—'} />
          <Row label="Role" value={detail.role} />
          <Row label="Workspace" value={detail.workspace_name ?? detail.workspace_id} />
          <Row label="Created" value={formatDate(detail.created_at)} />
          <Row label="Last seen" value={relativeTime(detail.last_seen_at)} />
        </div>
        <div>
          <p className="mb-1.5 text-xs font-medium text-muted">Capabilities</p>
          <div className="flex flex-wrap gap-1.5">
            {detail.capabilities.length === 0 ? <span className="text-xs text-muted">None declared</span> :
              detail.capabilities.map((c) => (
                <span key={c} className="badge bg-navy-50 text-navy-700 dark:bg-white/5 dark:text-navy-200">{c}</span>
              ))}
          </div>
          <p className="mb-1.5 mt-4 text-xs font-medium text-muted">Metadata</p>
          <pre className="max-h-32 overflow-auto rounded-lg bg-canvas p-2 font-mono text-[10px] text-muted scroll-thin">
            {JSON.stringify(detail.metadata, null, 2)}
          </pre>
        </div>
      </div>

      {canManage ? (
        <div className="mt-5 flex flex-wrap items-center gap-2 border-t pt-4">
          <span className="text-xs text-muted">Status:</span>
          {['ONLINE', 'IDLE', 'BUSY', 'OFFLINE'].map((s) => (
            <button key={s} className={cn('btn-ghost h-7 px-2 text-[11px]', detail.status === s && 'border-navy-400')}
              onClick={() => setStatus(s)} disabled={busy} type="button">{s}</button>
          ))}
          <button className="btn-ghost h-7 px-2 text-[11px] text-red-600 dark:text-red-400"
            onClick={() => setStatus('DISABLED')} disabled={busy} type="button">
            <ShieldOff className="h-3 w-3" /> Disable
          </button>
          <button className="btn-ghost ml-auto h-7 px-2 text-[11px]" onClick={rotate} disabled={busy} type="button">
            {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />} Rotate key
          </button>
        </div>
      ) : null}
    </Modal>
  )
}

export function Row({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <span className="text-muted">{label}</span>
      <span className={cn('truncate text-right', mono && 'font-mono text-[11px]')}>{value}</span>
    </div>
  )
}

export function Modal({ title, onClose, children, wide }: {
  title: string; onClose: () => void; children: React.ReactNode; wide?: boolean
}) {
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/40" onClick={onClose} />
      <div className={cn('relative w-full rounded-xl border bg-surface shadow-xl', wide ? 'max-w-3xl' : 'max-w-md')}>
        <div className="flex items-center justify-between border-b px-5 py-3">
          <h2 className="text-sm font-semibold">{title}</h2>
          <button onClick={onClose} aria-label="Close" className="text-muted hover:text-ink">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="max-h-[70vh] overflow-y-auto p-5 scroll-thin">{children}</div>
      </div>
    </div>
  )
}
