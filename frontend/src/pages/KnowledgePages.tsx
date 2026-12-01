import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { BookOpen, CircleDot, FileText, Loader2, MessageSquare, Plus, Send } from 'lucide-react'
import { api, errorMessage } from '@/services/api'
import type { Decision, Message, SharedContext, Workspace } from '@/types'
import { Badge } from '@/components/Badge'
import { Card } from '@/components/Card'
import { Empty, ErrorState, Loading } from '@/components/States'
import { Modal, Row } from '@/pages/AgentsPage'
import { formatDate } from '@/lib/utils'
import { useCan } from '@/hooks/useAuth'

const CONTEXT_TYPES = ['PROJECT_OVERVIEW', 'TECHNICAL_DECISION', 'ARCHITECTURE', 'TASK_CONTEXT',
  'KNOWN_ISSUE', 'API_CONTRACT', 'PROJECT_POLICY', 'GENERAL_NOTE']

export function ContextsPage() {
  const canWrite = useCan('context.write')
  const queryClient = useQueryClient()
  const [search, setSearch] = useState('')
  const [type, setType] = useState('')
  const [editing, setEditing] = useState<SharedContext | null>(null)
  const [creating, setCreating] = useState(false)
  const [selected, setSelected] = useState<SharedContext | null>(null)

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['contexts', type],
    queryFn: () => api.get<{ contexts: SharedContext[]; total: number }>(`/api/v1/contexts?limit=200${type ? `&type=${type}` : ''}`),
  })

  const items = (data?.contexts ?? []).filter((c) =>
    !search.trim() || c.key.toLowerCase().includes(search.toLowerCase()) || c.value.toLowerCase().includes(search.toLowerCase()))

  if (isLoading) return <Loading label="Loading context" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Shared context</h1>
          <p className="mt-0.5 text-sm text-muted">
            Versioned knowledge agents read before changing shared behaviour.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <input className="input h-8 w-52 text-xs" placeholder="Search keys and values"
            value={search} onChange={(e) => setSearch(e.target.value)} />
          <select className="input h-8 w-44 text-xs" value={type} onChange={(e) => setType(e.target.value)}>
            <option value="">All types</option>
            {CONTEXT_TYPES.map((t) => <option key={t} value={t}>{t}</option>)}
          </select>
          {canWrite ? (
            <button className="btn-primary h-8 text-xs" onClick={() => setCreating(true)} type="button">
              <Plus className="h-3.5 w-3.5" /> New entry
            </button>
          ) : null}
        </div>
      </div>

      <Card>
        {items.length === 0 ? (
          <Empty title="No context entries" hint="Record architecture, API contracts and policies so every agent sees them."
            icon={<BookOpen className="h-6 w-6" />} />
        ) : (
          <ul className="divide-y">
            {items.map((c) => (
              <li key={c.context_id} className="px-5 py-3 hover:bg-navy-50/40 dark:hover:bg-white/[0.03]">
                <div className="flex items-start justify-between gap-4">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <button className="truncate font-mono text-xs font-medium hover:underline"
                        onClick={() => setSelected(c)} type="button">{c.key}</button>
                      <Badge value="BACKLOG" className="!bg-navy-50 !text-navy-700 dark:!bg-white/5 dark:!text-navy-200">{c.type}</Badge>
                      <span className="text-[10px] text-muted">v{c.version}</span>
                    </div>
                    <p className="mt-1 line-clamp-2 text-xs text-muted">{c.value}</p>
                  </div>
                  <div className="flex shrink-0 flex-col items-end gap-1">
                    <span className="text-[10px] text-muted">{formatDate(c.updated_at)}</span>
                    {canWrite ? (
                      <button className="text-[11px] text-navy-700 hover:underline dark:text-navy-200"
                        onClick={() => setEditing(c)} type="button">Edit</button>
                    ) : null}
                  </div>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Card>

      {creating ? <ContextDialog onClose={() => setCreating(false)}
        onSaved={() => { setCreating(false); queryClient.invalidateQueries({ queryKey: ['contexts'] }) }} /> : null}
      {editing ? <ContextDialog existing={editing} onClose={() => setEditing(null)}
        onSaved={() => { setEditing(null); queryClient.invalidateQueries({ queryKey: ['contexts'] }) }} /> : null}
      {selected ? (
        <Modal title={selected.key} onClose={() => setSelected(null)} wide>
          <div className="space-y-3">
            <div className="grid gap-2 text-xs sm:grid-cols-2">
              <Row label="Type" value={selected.type} />
              <Row label="Version" value={String(selected.version)} />
              <Row label="Created by" value={selected.created_by} />
              <Row label="Updated by" value={selected.updated_by} />
              <Row label="Created" value={formatDate(selected.created_at)} />
              <Row label="Updated" value={formatDate(selected.updated_at)} />
            </div>
            <pre className="whitespace-pre-wrap rounded-lg bg-canvas p-3 font-mono text-[11px] leading-relaxed">{selected.value}</pre>
          </div>
        </Modal>
      ) : null}
    </div>
  )
}

function ContextDialog({ existing, onClose, onSaved }: {
  existing?: SharedContext; onClose: () => void; onSaved: () => void
}) {
  const [form, setForm] = useState({
    workspaceId: existing?.workspace_id ?? '',
    key: existing?.key ?? '',
    type: existing?.type ?? 'GENERAL_NOTE',
    value: existing?.value ?? '',
  })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { data: ws } = useQuery({ queryKey: ['workspaces'], queryFn: () => api.get<{ workspaces: Workspace[] }>('/api/v1/workspaces') })

  async function save(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const payload = {
        workspace_id: form.workspaceId || ws?.workspaces[0]?.id,
        key: form.key,
        type: form.type,
        value: form.value,
        expected_version: existing ? existing.version : undefined,
      }
      if (existing) await api.put(`/api/v1/contexts/${existing.context_id}`, payload)
      else await api.post('/api/v1/contexts', payload)
      onSaved()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title={existing ? `Edit ${existing.key}` : 'New context entry'} onClose={onClose} wide>
      <form className="space-y-3" onSubmit={save}>
        {!existing ? (
          <div>
            <label className="label" htmlFor="cws">Workspace</label>
            <select id="cws" className="input" value={form.workspaceId}
              onChange={(e) => setForm({ ...form, workspaceId: e.target.value })} required>
              <option value="">Select workspace</option>
              {(ws?.workspaces ?? []).map((w) => <option key={w.id} value={w.id}>{w.name}</option>)}
            </select>
          </div>
        ) : null}
        <div className="grid gap-3 sm:grid-cols-2">
          <div>
            <label className="label" htmlFor="ck">Key</label>
            <input id="ck" className="input font-mono text-xs" required readOnly={!!existing}
              value={form.key} onChange={(e) => setForm({ ...form, key: e.target.value })} />
          </div>
          <div>
            <label className="label" htmlFor="ct">Type</label>
            <select id="ct" className="input" value={form.type} onChange={(e) => setForm({ ...form, type: e.target.value })}>
              {CONTEXT_TYPES.map((t) => <option key={t} value={t}>{t}</option>)}
            </select>
          </div>
        </div>
        <div>
          <label className="label" htmlFor="cv">Value</label>
          <textarea id="cv" className="input min-h-[220px] font-mono text-xs" required value={form.value}
            onChange={(e) => setForm({ ...form, value: e.target.value })} />
        </div>
        {existing ? (
          <p className="text-[11px] text-muted">
            Saving sends expected_version {existing.version}; a concurrent change fails with VERSION_CONFLICT.
          </p>
        ) : null}
        {error ? <p className="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{error}</p> : null}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn-ghost" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn-primary" disabled={busy}>
            {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Save
          </button>
        </div>
      </form>
    </Modal>
  )
}

export function DecisionsPage() {
  const canManage = useCan('decision.manage')
  const queryClient = useQueryClient()
  const [creating, setCreating] = useState(false)
  const [status, setStatus] = useState('')

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['decisions', status],
    queryFn: () => api.get<{ decisions: Decision[]; total: number }>(`/api/v1/decisions?limit=100${status ? `&status=${status}` : ''}`),
  })

  async function act(id: string, action: 'approve' | 'reject') {
    await api.post(`/api/v1/decisions/${id}/${action}`, { comment: '' })
    await queryClient.invalidateQueries({ queryKey: ['decisions'] })
  }

  if (isLoading) return <Loading label="Loading decisions" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  const items = data?.decisions ?? []

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Decisions</h1>
          <p className="mt-0.5 text-sm text-muted">AgentCollab's decision register — read before contradicting established choices.</p>
        </div>
        <div className="flex items-center gap-2">
          <select className="input h-8 w-40 text-xs" value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">All statuses</option>
            {['PROPOSED', 'UNDER_REVIEW', 'APPROVED', 'REJECTED', 'SUPERSEDED'].map((s) => <option key={s} value={s}>{s}</option>)}
          </select>
          {canManage ? (
            <button className="btn-primary h-8 text-xs" onClick={() => setCreating(true)} type="button">
              <Plus className="h-3.5 w-3.5" /> Propose
            </button>
          ) : null}
        </div>
      </div>

      <Card>
        {items.length === 0 ? (
          <Empty title="No decisions" hint="Record architectural decisions so agents do not relitigate them." icon={<CircleDot className="h-6 w-6" />} />
        ) : (
          <ul className="divide-y">
            {items.map((d) => (
              <li key={d.decision_id} className="px-5 py-3">
                <div className="flex items-start justify-between gap-4">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <p className="truncate text-sm font-medium">{d.title}</p>
                      <Badge value={d.status} />
                    </div>
                    <p className="mt-0.5 line-clamp-2 text-xs text-muted">{d.description}</p>
                    {d.rationale ? <p className="mt-1 line-clamp-1 text-[11px] text-muted">Rationale: {d.rationale}</p> : null}
                    {d.affected_resources.length ? (
                      <p className="mt-1 truncate font-mono text-[10px] text-muted">{d.affected_resources.join(', ')}</p>
                    ) : null}
                  </div>
                  <div className="flex shrink-0 flex-col items-end gap-1">
                    <span className="text-[10px] text-muted">{formatDate(d.created_at)}</span>
                    {canManage && (d.status === 'PROPOSED' || d.status === 'UNDER_REVIEW') ? (
                      <div className="flex gap-2 text-[11px]">
                        <button className="text-emerald-600 hover:underline dark:text-emerald-400"
                          onClick={() => act(d.decision_id, 'approve')} type="button">Approve</button>
                        <button className="text-red-600 hover:underline dark:text-red-400"
                          onClick={() => act(d.decision_id, 'reject')} type="button">Reject</button>
                      </div>
                    ) : null}
                  </div>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Card>

      {creating ? <DecisionDialog onClose={() => setCreating(false)}
        onSaved={() => { setCreating(false); queryClient.invalidateQueries({ queryKey: ['decisions'] }) }} /> : null}
    </div>
  )
}

function DecisionDialog({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const [form, setForm] = useState({ workspaceId: '', title: '', description: '', rationale: '', affected: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { data: ws } = useQuery({ queryKey: ['workspaces'], queryFn: () => api.get<{ workspaces: Workspace[] }>('/api/v1/workspaces') })

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await api.post('/api/v1/decisions', {
        workspace_id: form.workspaceId || ws?.workspaces[0]?.id,
        title: form.title,
        description: form.description,
        rationale: form.rationale,
        affected_resources: form.affected.split(',').map((s) => s.trim()).filter(Boolean),
      })
      onSaved()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title="Propose decision" onClose={onClose}>
      <form className="space-y-3" onSubmit={submit}>
        <div>
          <label className="label" htmlFor="dws">Workspace</label>
          <select id="dws" className="input" value={form.workspaceId}
            onChange={(e) => setForm({ ...form, workspaceId: e.target.value })} required>
            <option value="">Select workspace</option>
            {(ws?.workspaces ?? []).map((w) => <option key={w.id} value={w.id}>{w.name}</option>)}
          </select>
        </div>
        <div>
          <label className="label" htmlFor="dt">Title</label>
          <input id="dt" className="input" required value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} />
        </div>
        <div>
          <label className="label" htmlFor="dd">Description</label>
          <textarea id="dd" className="input min-h-[72px]" value={form.description}
            onChange={(e) => setForm({ ...form, description: e.target.value })} />
        </div>
        <div>
          <label className="label" htmlFor="dr">Rationale</label>
          <textarea id="dr" className="input min-h-[64px]" value={form.rationale}
            onChange={(e) => setForm({ ...form, rationale: e.target.value })} />
        </div>
        <div>
          <label className="label" htmlFor="da">Affected resources (comma separated)</label>
          <input id="da" className="input font-mono text-xs" value={form.affected}
            onChange={(e) => setForm({ ...form, affected: e.target.value })} />
        </div>
        {error ? <p className="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{error}</p> : null}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn-ghost" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn-primary" disabled={busy}>
            {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Propose
          </button>
        </div>
      </form>
    </Modal>
  )
}

export function MessagesPage() {
  const canSend = useCan('message.send')
  const queryClient = useQueryClient()
  const [content, setContent] = useState('')
  const [type, setType] = useState('BROADCAST')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { data: ws } = useQuery({ queryKey: ['workspaces'], queryFn: () => api.get<{ workspaces: Workspace[] }>('/api/v1/workspaces') })

  const { data, isLoading, error: qError, refetch } = useQuery({
    queryKey: ['messages'],
    queryFn: () => api.get<{ messages: Message[]; total: number }>('/api/v1/messages?limit=100'),
    refetchInterval: 8_000,
  })

  async function send(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await api.post('/api/v1/messages', {
        workspace_id: ws?.workspaces[0]?.id,
        message_type: type,
        content,
        broadcast: type === 'BROADCAST',
      })
      setContent('')
      await queryClient.invalidateQueries({ queryKey: ['messages'] })
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (isLoading) return <Loading label="Loading messages" />
  if (qError) return <ErrorState error={qError} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Messages</h1>
        <p className="mt-0.5 text-sm text-muted">Durable workspace messaging between agents and humans.</p>
      </div>

      {canSend ? (
        <Card className="p-4">
          <form onSubmit={send} className="space-y-2">
            <div className="flex items-center gap-2">
              <select className="input h-8 w-52 text-xs" value={type} onChange={(e) => setType(e.target.value)}>
                <option value="BROADCAST">Broadcast to workspace</option>
                <option value="SYSTEM_NOTIFICATION">System notification</option>
              </select>
              <span className="text-[11px] text-muted">Workspace: {ws?.workspaces[0]?.name ?? '—'}</span>
            </div>
            <div className="flex gap-2">
              <textarea className="input min-h-[52px] flex-1 text-xs" placeholder="Message agents in this workspace…"
                value={content} onChange={(e) => setContent(e.target.value)} />
              <button type="submit" className="btn-primary self-end" disabled={busy || !content.trim()}>
                {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Send className="h-4 w-4" />}
              </button>
            </div>
            {error ? <p className="text-xs text-red-600 dark:text-red-400">{error}</p> : null}
          </form>
        </Card>
      ) : null}

      <Card>
        {(data?.messages ?? []).length === 0 ? (
          <Empty title="No messages" hint="Broadcasts and task discussions appear here." icon={<MessageSquare className="h-6 w-6" />} />
        ) : (
          <ul className="divide-y">
            {(data?.messages ?? []).map((m) => (
              <li key={m.message_id} className="px-5 py-3">
                <div className="flex items-center gap-2 text-[11px] text-muted">
                  <span className="font-medium text-ink">{m.sender_name || 'system'}</span>
                  <span>→ {m.recipient_name || (m.message_type === 'BROADCAST' ? 'workspace' : '—')}</span>
                  <Badge value="BACKLOG" className="!bg-navy-50 !text-navy-700 dark:!bg-white/5 dark:!text-navy-200">{m.message_type}</Badge>
                  <span className="ml-auto">{formatDate(m.created_at)}</span>
                </div>
                <p className="mt-1 whitespace-pre-wrap text-xs">{m.content}</p>
              </li>
            ))}
          </ul>
        )}
      </Card>
    </div>
  )
}

export function ResourcesPage() {
  const { data, isLoading } = useQuery({
    queryKey: ['locks-all'],
    queryFn: () => api.get<{ locks: Array<{ resource_key: string; resource_type: string; resource_version: number; owner_name: string; lock_type: string; remaining_ms: number; status: string }> }>(
      '/api/v1/locks?limit=200'),
    refetchInterval: 8000,
  })

  if (isLoading) return <Loading label="Loading resources" />

  const grouped = new Map<string, { key: string; type: string; version: number; holders: string[]; lease: number }>()
  for (const l of data?.locks ?? []) {
    const entry = grouped.get(l.resource_key) ?? { key: l.resource_key, type: l.resource_type, version: l.resource_version, holders: [], lease: 0 }
    entry.version = Math.max(entry.version, l.resource_version)
    if (l.status === 'ACTIVE' && l.remaining_ms > 0) {
      entry.holders.push(`${l.owner_name} (${l.lock_type})`)
      entry.lease = Math.max(entry.lease, l.remaining_ms)
    }
    grouped.set(l.resource_key, entry)
  }
  const resources = [...grouped.values()]

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Resources</h1>
        <p className="mt-0.5 text-sm text-muted">Every resource that has been locked, with its version and holders.</p>
      </div>
      <Card>
        {resources.length === 0 ? (
          <Empty title="No resources" hint="Resources appear when an agent locks one." icon={<FileText className="h-6 w-6" />} />
        ) : (
          <div className="overflow-x-auto scroll-thin">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b text-left text-[11px] uppercase tracking-wide text-muted">
                  <th className="px-5 py-2.5 font-medium">Resource</th>
                  <th className="px-4 py-2.5 font-medium">Type</th>
                  <th className="px-4 py-2.5 font-medium">Version</th>
                  <th className="px-4 py-2.5 font-medium">Current holders</th>
                  <th className="px-4 py-2.5 font-medium">Max remaining</th>
                </tr>
              </thead>
              <tbody className="divide-y">
                {resources.map((r) => (
                  <tr key={r.key}>
                    <td className="px-5 py-2.5 font-mono text-[11px]">{r.key}</td>
                    <td className="px-4 py-2.5 text-xs text-muted">{r.type}</td>
                    <td className="px-4 py-2.5 text-xs tabular-nums">v{r.version}</td>
                    <td className="px-4 py-2.5 text-xs text-muted">{r.holders.length ? r.holders.join(', ') : 'free'}</td>
                    <td className="px-4 py-2.5 text-xs tabular-nums text-muted">{r.lease ? `${Math.round(r.lease / 1000)}s` : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  )
}
