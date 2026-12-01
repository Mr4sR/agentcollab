import { useMemo, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronRight, ListChecks, Loader2, Plus, Search } from 'lucide-react'
import { api, errorMessage } from '@/services/api'
import type { Agent, Task, TaskStatus, Workspace } from '@/types'
import { Badge } from '@/components/Badge'
import { Card } from '@/components/Card'
import { Empty, ErrorState, Loading } from '@/components/States'
import { Modal } from '@/pages/AgentsPage'
import { cn, formatDate } from '@/lib/utils'
import { useCan } from '@/hooks/useAuth'

const COLUMNS: TaskStatus[] = ['BACKLOG', 'AVAILABLE', 'CLAIMED', 'IN_PROGRESS', 'BLOCKED', 'REVIEW', 'COMPLETED']

export function TasksPage() {
  const canManage = useCan('task.manage')
  const [view, setView] = useState<'board' | 'list'>('board')
  const [status, setStatus] = useState('')
  const [search, setSearch] = useState('')
  const [creating, setCreating] = useState(false)
  const [selected, setSelected] = useState<Task | null>(null)

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['tasks', status],
    queryFn: () => api.get<{ tasks: Task[]; total: number }>(`/api/v1/tasks?limit=200${status ? `&status=${status}` : ''}`),
    refetchInterval: 15_000,
  })

  const filtered = useMemo(() => {
    const list = data?.tasks ?? []
    if (!search.trim()) return list
    const q = search.toLowerCase()
    return list.filter((t) => t.title.toLowerCase().includes(q) || t.description.toLowerCase().includes(q))
  }, [data, search])

  const byStatus = useMemo(() => {
    const map = new Map<string, Task[]>()
    for (const t of filtered) {
      const arr = map.get(t.status) ?? []
      arr.push(t)
      map.set(t.status, arr)
    }
    return map
  }, [filtered])

  if (isLoading) return <Loading label="Loading tasks" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Tasks</h1>
          <p className="mt-0.5 text-sm text-muted">
            {data?.total ?? 0} tasks. Claims are atomic — two agents can never own one task.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
            <input className="input h-8 w-52 pl-8 text-xs" placeholder="Search tasks"
              value={search} onChange={(e) => setSearch(e.target.value)} />
          </div>
          <select className="input h-8 w-36 text-xs" value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">All statuses</option>
            {COLUMNS.map((s) => <option key={s} value={s}>{s}</option>)}
          </select>
          <div className="flex overflow-hidden rounded-lg border text-xs">
            {(['board', 'list'] as const).map((v) => (
              <button key={v} onClick={() => setView(v)} type="button"
                className={cn('px-2.5 py-1.5 capitalize', view === v ? 'bg-navy-900 text-white dark:bg-white dark:text-navy-950' : 'text-muted')}>
                {v}
              </button>
            ))}
          </div>
          {canManage ? (
            <button className="btn-primary h-8 text-xs" onClick={() => setCreating(true)} type="button">
              <Plus className="h-3.5 w-3.5" /> New task
            </button>
          ) : null}
        </div>
      </div>

      {view === 'board' ? (
        <div className="flex gap-3 overflow-x-auto pb-2 scroll-thin">
          {COLUMNS.map((col) => {
            const items = byStatus.get(col) ?? []
            return (
              <div key={col} className="w-64 shrink-0">
                <div className="mb-2 flex items-center justify-between px-1">
                  <span className="text-[11px] font-semibold uppercase tracking-wide text-muted">{col.replace('_', ' ')}</span>
                  <span className="text-[11px] text-muted">{items.length}</span>
                </div>
                <div className="space-y-2">
                  {items.map((t) => (
                    <button key={t.task_id} onClick={() => setSelected(t)} type="button"
                      className="card w-full p-3 text-left transition-colors hover:border-navy-300">
                      <p className="line-clamp-2 text-xs font-medium">{t.title}</p>
                      <div className="mt-2 flex items-center gap-1.5">
                        <span className="text-[10px] text-muted">P{t.priority}</span>
                        {t.claimed_by_agent_name ? (
                          <span className="truncate text-[10px] text-muted">· {t.claimed_by_agent_name}</span>
                        ) : null}
                        {(t.blocked_by_open_dependencies?.length ?? 0) > 0 ? (
                          <span className="ml-auto text-[10px] text-orange-600">blocked</span>
                        ) : null}
                      </div>
                    </button>
                  ))}
                  {items.length === 0 ? (
                    <div className="rounded-lg border border-dashed px-3 py-6 text-center text-[11px] text-muted">Empty</div>
                  ) : null}
                </div>
              </div>
            )
          })}
        </div>
      ) : (
        <Card>
          {filtered.length === 0 ? (
            <Empty title="No tasks" hint="Create a task to coordinate work between agents." icon={<ListChecks className="h-6 w-6" />} />
          ) : (
            <div className="overflow-x-auto scroll-thin">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b text-left text-[11px] uppercase tracking-wide text-muted">
                    <th className="px-5 py-2.5 font-medium">Task</th>
                    <th className="px-4 py-2.5 font-medium">Priority</th>
                    <th className="px-4 py-2.5 font-medium">Status</th>
                    <th className="px-4 py-2.5 font-medium">Claimed by</th>
                    <th className="px-4 py-2.5 font-medium">Due</th>
                    <th className="px-4 py-2.5 font-medium">Updated</th>
                    <th className="px-4 py-2.5" />
                  </tr>
                </thead>
                <tbody className="divide-y">
                  {filtered.map((t) => (
                    <tr key={t.task_id} className="hover:bg-navy-50/40 dark:hover:bg-white/[0.03]">
                      <td className="max-w-xs px-5 py-2.5">
                        <p className="truncate font-medium">{t.title}</p>
                        <p className="truncate text-[11px] text-muted">{t.description || '—'}</p>
                      </td>
                      <td className="px-4 py-2.5 text-xs tabular-nums">P{t.priority}</td>
                      <td className="px-4 py-2.5"><Badge value={t.status} /></td>
                      <td className="px-4 py-2.5 text-xs text-muted">{t.claimed_by_agent_name || '—'}</td>
                      <td className="px-4 py-2.5 text-xs text-muted">{t.due_date ? formatDate(t.due_date) : '—'}</td>
                      <td className="px-4 py-2.5 text-xs text-muted">{formatDate(t.updated_at)}</td>
                      <td className="px-4 py-2.5 text-right">
                        <button className="text-xs text-navy-700 hover:underline dark:text-navy-200"
                          onClick={() => setSelected(t)} type="button">Open</button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      )}

      {creating ? <CreateTaskDialog onClose={() => setCreating(false)} onCreated={() => { setCreating(false); refetch() }} /> : null}
      {selected ? <TaskDrawer task={selected} onClose={() => setSelected(null)} canManage={canManage} /> : null}
    </div>
  )
}

function CreateTaskDialog({ onClose, onCreated }: { onClose: () => void; onCreated: () => void }) {
  const [form, setForm] = useState({ workspaceId: '', title: '', description: '', priority: 3, status: 'AVAILABLE', assignedTo: '', dueDate: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { data: ws } = useQuery({ queryKey: ['workspaces'], queryFn: () => api.get<{ workspaces: Workspace[] }>('/api/v1/workspaces') })
  const { data: agents } = useQuery({ queryKey: ['agents', ''], queryFn: () => api.get<{ agents: Agent[] }>('/api/v1/agents?limit=200') })

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await api.post('/api/v1/tasks', {
        workspace_id: form.workspaceId || ws?.workspaces[0]?.id,
        title: form.title,
        description: form.description,
        priority: Number(form.priority),
        status: form.status,
        assigned_agent_id: form.assignedTo || undefined,
        due_date: form.dueDate ? new Date(form.dueDate).toISOString() : undefined,
      })
      onCreated()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title="New task" onClose={onClose}>
      <form className="space-y-3" onSubmit={submit}>
        <div>
          <label className="label" htmlFor="tws">Workspace</label>
          <select id="tws" className="input" value={form.workspaceId}
            onChange={(e) => setForm({ ...form, workspaceId: e.target.value })} required>
            <option value="">Select workspace</option>
            {(ws?.workspaces ?? []).map((w) => <option key={w.id} value={w.id}>{w.name}</option>)}
          </select>
        </div>
        <div>
          <label className="label" htmlFor="tt">Title</label>
          <input id="tt" className="input" required value={form.title}
            onChange={(e) => setForm({ ...form, title: e.target.value })} />
        </div>
        <div>
          <label className="label" htmlFor="td">Description</label>
          <textarea id="td" className="input min-h-[80px]" value={form.description}
            onChange={(e) => setForm({ ...form, description: e.target.value })} />
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="label" htmlFor="tp">Priority</label>
            <select id="tp" className="input" value={form.priority}
              onChange={(e) => setForm({ ...form, priority: Number(e.target.value) })}>
              {[1, 2, 3, 4, 5].map((p) => <option key={p} value={p}>{p}</option>)}
            </select>
          </div>
          <div>
            <label className="label" htmlFor="ts">Status</label>
            <select id="ts" className="input" value={form.status}
              onChange={(e) => setForm({ ...form, status: e.target.value })}>
              <option value="AVAILABLE">AVAILABLE</option>
              <option value="BACKLOG">BACKLOG</option>
            </select>
          </div>
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="label" htmlFor="ta">Assign to</label>
            <select id="ta" className="input" value={form.assignedTo}
              onChange={(e) => setForm({ ...form, assignedTo: e.target.value })}>
              <option value="">Unassigned</option>
              {(agents?.agents ?? []).map((a) => <option key={a.agent_id} value={a.agent_id}>{a.name}</option>)}
            </select>
          </div>
          <div>
            <label className="label" htmlFor="tdue">Due date</label>
            <input id="tdue" type="datetime-local" className="input" value={form.dueDate}
              onChange={(e) => setForm({ ...form, dueDate: e.target.value })} />
          </div>
        </div>
        {error ? <p className="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{error}</p> : null}
        <div className="flex justify-end gap-2 pt-1">
          <button type="button" className="btn-ghost" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn-primary" disabled={busy}>
            {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Create
          </button>
        </div>
      </form>
    </Modal>
  )
}

function TaskDrawer({ task, onClose, canManage }: { task: Task; onClose: () => void; canManage: boolean }) {
  const queryClient = useQueryClient()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { data } = useQuery({
    queryKey: ['task', task.task_id],
    queryFn: () => api.get<{ task: Task; history: Array<Record<string, unknown>> }>(`/api/v1/tasks/${task.task_id}`),
  })
  const detail = data?.task ?? task

  async function updateStatus(status: string) {
    setBusy(true)
    setError(null)
    try {
      await api.put(`/api/v1/tasks/${task.task_id}`, { status })
      await queryClient.invalidateQueries({ queryKey: ['tasks'] })
      await queryClient.invalidateQueries({ queryKey: ['task', task.task_id] })
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const next: Record<string, string[]> = {
    BACKLOG: ['AVAILABLE', 'CANCELLED'],
    AVAILABLE: ['CLAIMED', 'CANCELLED'],
    CLAIMED: ['IN_PROGRESS', 'AVAILABLE', 'REVIEW', 'BLOCKED'],
    IN_PROGRESS: ['REVIEW', 'COMPLETED', 'BLOCKED'],
    BLOCKED: ['AVAILABLE', 'IN_PROGRESS'],
    REVIEW: ['COMPLETED', 'IN_PROGRESS'],
    COMPLETED: [],
    CANCELLED: [],
  }

  return (
    <Modal title={detail.title} onClose={onClose} wide>
      <div className="grid gap-4 md:grid-cols-2">
        <div className="space-y-2 text-xs">
          <Row label="Task ID" value={detail.task_id} mono />
          <Row label="Status" value={detail.status} />
          <Row label="Priority" value={`P${detail.priority}`} />
          <Row label="Claimed by" value={detail.claimed_by_agent_name || 'unclaimed'} />
          <Row label="Assigned" value={detail.assigned_agent_name || '—'} />
          <Row label="Version" value={String(detail.version)} />
          <Row label="Due" value={detail.due_date ? formatDate(detail.due_date) : '—'} />
          {detail.blocked_by_open_dependencies && detail.blocked_by_open_dependencies.length > 0 ? (
            <Row label="Blocked by" value={`${detail.blocked_by_open_dependencies.length} open dependencies`} />
          ) : null}
        </div>
        <div>
          <p className="text-xs font-medium text-muted">Description</p>
          <p className="mt-1 whitespace-pre-wrap text-xs leading-relaxed">{detail.description || 'No description.'}</p>
        </div>
      </div>

      {canManage && next[detail.status]?.length ? (
        <div className="mt-4 flex flex-wrap items-center gap-2 border-t pt-4">
          <span className="text-xs text-muted">Move to</span>
          {next[detail.status].map((s) => (
            <button key={s} className="btn-ghost h-7 px-2 text-[11px]" disabled={busy}
              onClick={() => updateStatus(s)} type="button">
              {s.replace('_', ' ')} <ChevronRight className="h-3 w-3" />
            </button>
          ))}
        </div>
      ) : null}
      {error ? <p className="mt-3 rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{error}</p> : null}

      {data?.history?.length ? (
        <div className="mt-4 border-t pt-3">
          <p className="mb-2 text-xs font-medium text-muted">History</p>
          <ul className="space-y-1.5">
            {data.history.slice(0, 12).map((h, i) => (
              <li key={i} className="flex items-center gap-2 text-[11px] text-muted">
                <span className="font-mono">{String(h.action)}</span>
                {h.from_status ? <span>· {String(h.from_status)} → {String(h.to_status)}</span> : null}
                <span className="ml-auto">{formatDate(String(h.at))}</span>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </Modal>
  )
}

function Row({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <span className="text-muted">{label}</span>
      <span className={cn('truncate text-right', mono && 'font-mono text-[11px]')}>{value}</span>
    </div>
  )
}
