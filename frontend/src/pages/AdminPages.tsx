import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Activity, Check, Copy, Cpu, Database, GitBranch, KeyRound, Loader2, Plus, RefreshCw,
  ScrollText, Server, Settings as SettingsIcon, Shield, Trash2, Users,
} from 'lucide-react'
import { api, errorMessage } from '@/services/api'
import type { DomainEvent, Organization, SystemStatus, Workspace } from '@/types'
import { Badge } from '@/components/Badge'
import { Card, CardHeader } from '@/components/Card'
import { Empty, ErrorState, Loading } from '@/components/States'
import { Modal } from '@/pages/AgentsPage'
import { cn, formatDate, relativeTime } from '@/lib/utils'
import { useCan } from '@/hooks/useAuth'

export function WorkspacesPage() {
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['workspaces'],
    queryFn: () => api.get<{ workspaces: Workspace[] }>('/api/v1/workspaces'),
  })
  const { data: orgs } = useQuery({
    queryKey: ['organizations'],
    queryFn: () => api.get<{ organizations: Organization[] }>('/api/v1/organizations'),
  })

  if (isLoading) return <Loading label="Loading workspaces" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Workspaces</h1>
        <p className="mt-0.5 text-sm text-muted">Tenants inside {orgs?.organizations.length ?? 0} organization(s).</p>
      </div>
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {(data?.workspaces ?? []).map((w) => (
          <Card key={w.id} className="p-5">
            <div className="flex items-start justify-between">
              <div className="min-w-0">
                <p className="truncate text-sm font-semibold">{w.name}</p>
                <p className="truncate text-[11px] text-muted">{w.organization_name} · {w.slug}</p>
              </div>
              <GitBranch className="h-4 w-4 text-muted" />
            </div>
            <dl className="mt-4 grid grid-cols-2 gap-2 text-xs">
              <Stat label="Agents" value={`${w.online_agents}/${w.agents}`} />
              <Stat label="Open tasks" value={String(w.open_tasks)} />
              <Stat label="Active locks" value={String(w.active_locks)} />
              <Stat label="Conflicts" value={String(w.open_conflicts)} />
            </dl>
          </Card>
        ))}
      </div>
      <Card>
        <CardHeader title="Organizations" subtitle="Created during installation or by administrators" />
        <ul className="divide-y">
          {(orgs?.organizations ?? []).map((o) => (
            <li key={o.id} className="flex items-center gap-3 px-5 py-3">
              <div className="min-w-0 flex-1">
                <p className="text-sm font-medium">{o.name}</p>
                <p className="truncate text-[11px] text-muted">{o.description || o.slug}</p>
              </div>
              <span className="text-[11px] text-muted">{o.timezone}</span>
            </li>
          ))}
        </ul>
      </Card>
    </div>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg bg-canvas px-2.5 py-2">
      <dt className="text-[10px] uppercase tracking-wide text-muted">{label}</dt>
      <dd className="mt-0.5 text-sm font-semibold tabular-nums">{value}</dd>
    </div>
  )
}

export function UsersPage() {
  const canManage = useCan('user.manage')
  const queryClient = useQueryClient()
  const [creating, setCreating] = useState(false)
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['users'],
    queryFn: () => api.get<{ users: Array<Record<string, unknown>> }>('/api/v1/users'),
    enabled: canManage,
    retry: false,
  })

  if (!canManage) {
    return <Empty title="Not permitted" hint="Your role does not include user.manage." icon={<Shield className="h-6 w-6" />} />
  }
  if (isLoading) return <Loading label="Loading users" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Users</h1>
          <p className="mt-0.5 text-sm text-muted">Organization and workspace members.</p>
        </div>
        <button className="btn-primary h-8 text-xs" onClick={() => setCreating(true)} type="button">
          <Plus className="h-3.5 w-3.5" /> Invite user
        </button>
      </div>
      <Card>
        <table className="w-full text-sm">
          <thead>
            <tr className="border-b text-left text-[11px] uppercase tracking-wide text-muted">
              <th className="px-5 py-2.5 font-medium">User</th>
              <th className="px-4 py-2.5 font-medium">Role</th>
              <th className="px-4 py-2.5 font-medium">Status</th>
              <th className="px-4 py-2.5 font-medium">Last login</th>
            </tr>
          </thead>
          <tbody className="divide-y">
            {(data?.users ?? []).map((u) => (
              <tr key={String(u.id)}>
                <td className="px-5 py-2.5">
                  <p className="font-medium">{String(u.full_name)}</p>
                  <p className="text-[11px] text-muted">{String(u.email)} · {String(u.username)}</p>
                </td>
                <td className="px-4 py-2.5 text-xs capitalize text-muted">{String(u.role).replace('_', ' ')}</td>
                <td className="px-4 py-2.5">
                  <Badge value={u.is_active ? 'ONLINE' : 'OFFLINE'}>{u.is_active ? 'active' : 'disabled'}</Badge>
                </td>
                <td className="px-4 py-2.5 text-[11px] text-muted">{relativeTime(u.last_login_at as string)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </Card>
      {creating ? <InviteUserDialog onClose={() => setCreating(false)}
        onDone={() => { setCreating(false); queryClient.invalidateQueries({ queryKey: ['users'] }) }} /> : null}
    </div>
  )
}

function InviteUserDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [form, setForm] = useState({ email: '', username: '', fullName: '', password: '', role: 'developer' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await api.post('/api/v1/users', {
        email: form.email, username: form.username, full_name: form.fullName,
        password: form.password, role: form.role,
      })
      onDone()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title="Invite user" onClose={onClose}>
      <form className="space-y-3" onSubmit={submit}>
        <div>
          <label className="label" htmlFor="ufn">Full name</label>
          <input id="ufn" className="input" required value={form.fullName} onChange={(e) => setForm({ ...form, fullName: e.target.value })} />
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="label" htmlFor="ue">Email</label>
            <input id="ue" type="email" className="input" required value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} />
          </div>
          <div>
            <label className="label" htmlFor="uu">Username</label>
            <input id="uu" className="input" required value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} />
          </div>
        </div>
        <div>
          <label className="label" htmlFor="up">Initial password</label>
          <input id="up" type="password" className="input" required minLength={12} value={form.password}
            onChange={(e) => setForm({ ...form, password: e.target.value })} />
          <p className="mt-1 text-[11px] text-muted">Minimum 12 characters. Share it over a secure channel; they can rotate it.</p>
        </div>
        <div>
          <label className="label" htmlFor="ur">Role</label>
          <select id="ur" className="input" value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value })}>
            {['developer', 'reviewer', 'viewer', 'workspace_admin', 'org_admin'].map((r) => <option key={r} value={r}>{r}</option>)}
          </select>
        </div>
        {error ? <p className="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{error}</p> : null}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn-ghost" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn-primary" disabled={busy}>
            {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Create user
          </button>
        </div>
      </form>
    </Modal>
  )
}

export function RolesPage() {
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['roles'],
    queryFn: () => api.get<{ roles: Array<{ key: string; permissions: string[] }>; agent_roles: Array<{ key: string; permissions: string[] }> }>('/api/v1/roles'),
  })
  if (isLoading) return <Loading label="Loading roles" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Roles & permissions</h1>
        <p className="mt-0.5 text-sm text-muted">Users and agents are authorised by these matrices on every transport.</p>
      </div>
      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="User roles" />
          <ul className="divide-y">
            {(data?.roles ?? []).map((r) => (
              <li key={r.key} className="px-5 py-3">
                <p className="text-sm font-medium capitalize">{r.key.replace(/_/g, ' ')}</p>
                <div className="mt-1.5 flex flex-wrap gap-1">
                  {r.permissions.map((p) => (
                    <span key={p} className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-muted">{p}</span>
                  ))}
                </div>
              </li>
            ))}
          </ul>
        </Card>
        <Card>
          <CardHeader title="Agent roles" subtitle="What a registered agent may do over MCP" />
          <ul className="divide-y">
            {(data?.agent_roles ?? []).map((r) => (
              <li key={r.key} className="px-5 py-3">
                <p className="text-sm font-medium capitalize">{r.key}</p>
                <div className="mt-1.5 flex flex-wrap gap-1">
                  {r.permissions.map((p) => (
                    <span key={p} className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-muted">{p}</span>
                  ))}
                </div>
              </li>
            ))}
          </ul>
        </Card>
      </div>
    </div>
  )
}

export function ApiKeysPage() {
  const queryClient = useQueryClient()
  const [name, setName] = useState('')
  const [created, setCreated] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { data, isLoading, refetch } = useQuery({
    queryKey: ['api-keys'],
    queryFn: () => api.get<{ api_keys: Array<Record<string, unknown>> }>('/api/v1/api-keys'),
  })

  async function create(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const res = await api.post<{ api_key: string }>('/api/v1/api-keys', { name: name || 'API key' })
      setCreated(res.api_key)
      setName('')
      await queryClient.invalidateQueries({ queryKey: ['api-keys'] })
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  async function revoke(id: string) {
    if (!window.confirm('Revoke this key? Clients using it will be rejected immediately.')) return
    await api.del(`/api/v1/api-keys/${id}`)
    await refetch()
  }

  if (isLoading) return <Loading label="Loading keys" />

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">API keys</h1>
        <p className="mt-0.5 text-sm text-muted">Personal machine credentials. Only hashes are stored.</p>
      </div>
      <Card className="p-4">
        <form onSubmit={create} className="flex gap-2">
          <input className="input h-9 flex-1 text-xs" placeholder="Key name, e.g. ci-deploy"
            value={name} onChange={(e) => setName(e.target.value)} />
          <button className="btn-primary h-9 text-xs" type="submit" disabled={busy}>
            {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Plus className="h-3.5 w-3.5" />} Create key
          </button>
        </form>
        {created ? (
          <div className="mt-3 rounded-lg border border-emerald-200 bg-emerald-50 px-3 py-2 dark:border-emerald-500/20 dark:bg-emerald-500/10">
            <p className="text-[11px] font-medium text-emerald-800 dark:text-emerald-200">Copy this key now — it is shown once.</p>
            <code className="mt-1 block select-all break-all font-mono text-[11px]">{created}</code>
          </div>
        ) : null}
        {error ? <p className="mt-2 text-xs text-red-600 dark:text-red-400">{error}</p> : null}
      </Card>
      <Card>
        <ul className="divide-y">
          {(data?.api_keys ?? []).length === 0 ? (
            <Empty title="No API keys" hint="Create a key for scripts and CI." icon={<KeyRound className="h-6 w-6" />} />
          ) : (
            (data?.api_keys ?? []).map((k) => (
              <li key={String(k.id)} className="flex items-center gap-3 px-5 py-3">
                <KeyRound className="h-4 w-4 text-muted" />
                <div className="min-w-0 flex-1">
                  <p className="text-sm font-medium">{String(k.name)}</p>
                  <p className="font-mono text-[11px] text-muted">ac_user_{String(k.prefix)}_••••</p>
                </div>
                <span className="text-[11px] text-muted">used {relativeTime(k.last_used_at as string)}</span>
                {k.revoked_at ? <Badge value="REJECTED">revoked</Badge> : (
                  <button className="text-red-600 hover:text-red-700 dark:text-red-400" onClick={() => revoke(String(k.id))}
                    aria-label="Revoke key" type="button">
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                )}
              </li>
            ))
          )}
        </ul>
      </Card>
    </div>
  )
}

export function MCPPage() {
  const { data } = useQuery({
    queryKey: ['system-status'],
    queryFn: () => api.get<SystemStatus>('/api/v1/system/status'),
    refetchInterval: 20_000,
  })
  const [copied, setCopied] = useState(false)
  const httpConfig = JSON.stringify(
    {
      mcpServers: {
        agentcollab: {
          type: 'http',
          url: `${window.location.origin}/mcp`,
          headers: { Authorization: 'Bearer ac_agent_<prefix>_<secret>' },
        },
      },
    },
    null,
    2,
  )
  const stdioConfig = JSON.stringify(
    {
      mcpServers: {
        agentcollab: {
          command: 'agentcollab',
          args: ['mcp', 'stdio'],
          env: { AC_AGENT_API_KEY: 'ac_agent_<prefix>_<secret>' },
        },
      },
    },
    null,
    2,
  )

  function copy(text: string) {
    navigator.clipboard.writeText(text).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    })
  }

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">MCP connections</h1>
        <p className="mt-0.5 text-sm text-muted">The MCP server shares authorization with the REST API.</p>
      </div>
      <div className="grid gap-4 lg:grid-cols-3">
        <Card className="p-5">
          <div className="flex items-center gap-2 text-xs text-muted"><Server className="h-4 w-4" /> Server</div>
          <p className="mt-2 text-sm font-medium">{data ? 'Available' : 'Checking…'}</p>
          <p className="mt-1 font-mono text-[11px] text-muted">{window.location.origin}/mcp</p>
        </Card>
        <Card className="p-5">
          <div className="flex items-center gap-2 text-xs text-muted"><Cpu className="h-4 w-4" /> Transport</div>
          <p className="mt-2 text-sm font-medium">Streamable HTTP</p>
          <p className="mt-1 text-[11px] text-muted">Stateless; each request is authenticated with a Bearer agent key.</p>
        </Card>
        <Card className="p-5">
          <div className="flex items-center gap-2 text-xs text-muted"><Activity className="h-4 w-4" /> Version</div>
          <p className="mt-2 text-sm font-medium">{data?.version ?? '—'}</p>
          <p className="mt-1 text-[11px] text-muted">{data ? `${data.outbox_pending} events awaiting publish` : ''}</p>
        </Card>
      </div>

      {[['Streamable HTTP', httpConfig], ['stdio', stdioConfig]].map(([label, cfg]) => (
        <Card key={label as string}>
          <CardHeader title={`${label} client configuration`} action={
            <button className="btn-ghost h-7 text-[11px]" onClick={() => copy(cfg as string)} type="button">
              {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />} Copy
            </button>
          } />
          <pre className="overflow-x-auto px-5 py-4 font-mono text-[11px] leading-relaxed scroll-thin">{cfg as string}</pre>
        </Card>
      ))}

      <Card>
        <CardHeader title="Tools" subtitle="Discoverable via tools/list on any MCP client" />
        <div className="grid gap-1.5 px-5 py-4 text-[11px] sm:grid-cols-2 lg:grid-cols-4">
          {['register_agent', 'get_agent', 'list_agents', 'update_agent_status', 'create_task', 'claim_task',
            'release_task', 'update_task', 'get_task', 'list_tasks', 'handover_task', 'acquire_lock', 'release_lock',
            'check_lock', 'heartbeat_lock', 'write_resource', 'get_resource_history', 'send_message',
            'broadcast_message', 'request_assistance', 'get_messages', 'get_agent_activity', 'read_context',
            'write_context', 'search_context', 'publish_decision', 'get_decisions', 'approve_decision',
            'reject_decision', 'raise_conflict', 'get_conflict', 'list_conflicts', 'resolve_conflict',
            'escalate_conflict', 'get_workspace', 'get_workspace_status', 'get_workspace_agents'].map((t) => (
            <span key={t} className="rounded bg-canvas px-2 py-1 font-mono text-muted">{t}</span>
          ))}
        </div>
      </Card>
    </div>
  )
}

export function SettingsPage() {
  const canManage = useCan('system.manage')
  const queryClient = useQueryClient()
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)
  const { data, isLoading } = useQuery({
    queryKey: ['settings'],
    queryFn: () => api.get<{ settings: Record<string, unknown>; editable: boolean }>('/api/v1/settings'),
  })
  const [draft, setDraft] = useState<Record<string, unknown> | null>(null)
  const values = draft ?? data?.settings ?? {}

  function set(key: string, value: unknown) {
    setDraft({ ...values, [key]: value })
  }

  async function save() {
    setError(null)
    setSaved(false)
    try {
      await api.put('/api/v1/settings', values)
      setSaved(true)
      await queryClient.invalidateQueries({ queryKey: ['settings'] })
      setDraft(null)
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  if (isLoading) return <Loading label="Loading settings" />

  const fields: Array<[string, string, 'text' | 'number' | 'select', string[]?]> = [
    ['app_name', 'Application name', 'text'],
    ['public_url', 'Public URL', 'text'],
    ['timezone', 'Timezone', 'text'],
    ['language', 'Default language', 'select', ['en', 'id']],
    ['default_lock_ttl_seconds', 'Default agent lock duration (s)', 'number'],
    ['session_expiration_hours', 'Session expiration (h)', 'number'],
    ['registration_policy', 'Registration policy', 'select', ['invite_only', 'closed']],
  ]

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Settings</h1>
          <p className="mt-0.5 text-sm text-muted">Application-level configuration stored in PostgreSQL.</p>
        </div>
        {canManage ? (
          <button className="btn-primary h-8 text-xs" onClick={save} type="button">
            <SettingsIcon className="h-3.5 w-3.5" /> Save changes
          </button>
        ) : null}
      </div>

      {!canManage ? (
        <p className="rounded-lg border bg-surface px-4 py-3 text-xs text-muted">
          You can view these settings; changing them requires system.manage.
        </p>
      ) : null}
      {saved ? <p className="text-xs text-emerald-600 dark:text-emerald-400">Settings saved.</p> : null}
      {error ? <p className="text-xs text-red-600 dark:text-red-400">{error}</p> : null}

      <Card>
        <CardHeader title="General" subtitle="Identity and defaults" />
        <div className="grid gap-4 px-5 py-4 sm:grid-cols-2">
          {fields.map(([key, label, kind, options]) => (
            <div key={key}>
              <label className="label" htmlFor={key}>{label}</label>
              {kind === 'select' ? (
                <select id={key} className="input" disabled={!canManage}
                  value={String(values[key] ?? '')} onChange={(e) => set(key, e.target.value)}>
                  {(options ?? []).map((o) => <option key={o} value={o}>{o}</option>)}
                </select>
              ) : (
                <input id={key} className="input" disabled={!canManage} type={kind}
                  value={String(values[key] ?? '')}
                  onChange={(e) => set(key, kind === 'number' ? Number(e.target.value) : e.target.value)} />
              )}
            </div>
          ))}
        </div>
      </Card>

      <Card>
        <CardHeader title="Infrastructure" subtitle="Connection details are read-only; change them via environment variables or the installer." />
        <div className="space-y-1.5 px-5 py-4 text-xs">
          <div className="flex items-center gap-2 text-muted"><Database className="h-3.5 w-3.5" /> PostgreSQL (system of record)</div>
          <div className="flex items-center gap-2 text-muted"><Server className="h-3.5 w-3.5" /> Redis (leases, fencing, events)</div>
          <div className="flex items-center gap-2 text-muted"><Cpu className="h-3.5 w-3.5" /> MCP at /mcp</div>
          <p className="pt-2 text-[11px] text-muted">Credentials are never returned by the API.</p>
        </div>
      </Card>
    </div>
  )
}

export function HealthPage() {
  const { data, isLoading, error, refetch, isFetching } = useQuery({
    queryKey: ['system-status'],
    queryFn: () => api.get<SystemStatus>('/api/v1/system/status'),
    refetchInterval: 10_000,
  })
  if (isLoading) return <Loading label="Loading health" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  const health = (data?.health ?? {}) as Record<string, Record<string, unknown>>
  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">System health</h1>
          <p className="mt-0.5 text-sm text-muted">Version {data?.version} · {data?.outbox_pending} unpublished events.</p>
        </div>
        <button className="btn-ghost h-8 text-xs" onClick={() => refetch()} disabled={isFetching} type="button">
          <RefreshCw className={cn('h-3.5 w-3.5', isFetching && 'animate-spin')} /> Refresh
        </button>
      </div>
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {Object.entries(health).map(([name, info]) => {
          const status = String(info.status ?? 'unknown')
          const ok = status === 'connected' || status === 'ok' || status === 'available'
          return (
            <Card key={name} className="p-5">
              <div className="flex items-center justify-between">
                <p className="text-sm font-medium capitalize">{name}</p>
                <span className={cn('inline-flex items-center gap-1.5 text-[11px] font-medium',
                  ok ? 'text-emerald-600 dark:text-emerald-400' : 'text-red-600 dark:text-red-400')}>
                  <span className={cn('h-1.5 w-1.5 rounded-full', ok ? 'bg-emerald-500' : 'bg-red-500')} /> {status}
                </span>
              </div>
              <pre className="mt-3 overflow-x-auto rounded-lg bg-canvas p-2 font-mono text-[10px] text-muted scroll-thin">
                {JSON.stringify(info, null, 2)}
              </pre>
            </Card>
          )
        })}
      </div>
      <Card className="p-5">
        <p className="text-xs text-muted">
          Prometheus metrics: <code className="font-mono">GET /api/v1/metrics</code> · readiness:
          {' '}<code className="font-mono">GET /api/v1/ready</code>
        </p>
      </Card>
    </div>
  )
}

export function AuditPage() {
  const [action, setAction] = useState('')
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['audit', action],
    queryFn: () => api.get<{ audit_logs: Array<Record<string, unknown>>; total: number }>(
      `/api/v1/audit-logs?limit=100${action ? `&action=${encodeURIComponent(action)}` : ''}`),
  })
  if (isLoading) return <Loading label="Loading audit logs" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Audit logs</h1>
          <p className="mt-0.5 text-sm text-muted">Sensitive operations, immutable and scoped to accessible workspaces.</p>
        </div>
        <div className="relative">
          <ScrollText className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
          <input className="input h-8 w-56 pl-8 text-xs" placeholder="Filter action"
            value={action} onChange={(e) => setAction(e.target.value)} />
        </div>
      </div>
      <Card>
        <div className="overflow-x-auto scroll-thin">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b text-left text-[11px] uppercase tracking-wide text-muted">
                <th className="px-5 py-2.5 font-medium">Action</th>
                <th className="px-4 py-2.5 font-medium">Actor</th>
                <th className="px-4 py-2.5 font-medium">Target</th>
                <th className="px-4 py-2.5 font-medium">Detail</th>
                <th className="px-4 py-2.5 font-medium">When</th>
              </tr>
            </thead>
            <tbody className="divide-y">
              {(data?.audit_logs ?? []).map((l) => (
                <tr key={String(l.id)}>
                  <td className="px-5 py-2.5 font-mono text-[11px]">{String(l.action)}</td>
                  <td className="px-4 py-2.5 text-[11px] text-muted">{String(l.actor_kind)}</td>
                  <td className="px-4 py-2.5 text-[11px] text-muted">{String(l.target_type)} · {String(l.target_id).slice(0, 12)}</td>
                  <td className="max-w-[320px] px-4 py-2.5">
                    <p className="truncate font-mono text-[10px] text-muted">{JSON.stringify(l.detail)}</p>
                  </td>
                  <td className="px-4 py-2.5 text-[11px] text-muted">{formatDate(String(l.at))}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {(data?.audit_logs ?? []).length === 0 ? (
          <Empty title="No audit entries" hint="Sensitive operations will be recorded here." icon={<Users className="h-6 w-6" />} />
        ) : null}
      </Card>
    </div>
  )
}

export function ActivityPage() {
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['events'],
    queryFn: () => api.get<{ events: DomainEvent[] }>('/api/v1/events?limit=200'),
    refetchInterval: 8_000,
  })
  if (isLoading) return <Loading label="Loading activity" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Activity logs</h1>
        <p className="mt-0.5 text-sm text-muted">Domain events persisted in the transactional outbox.</p>
      </div>
      <Card>
        <ul className="divide-y">
          {(data?.events ?? []).map((e) => (
            <li key={e.id} className="flex items-center gap-3 px-5 py-2">
              <span className="w-40 shrink-0 truncate font-mono text-[11px]">{e.type}</span>
              <span className="truncate text-[11px] text-muted">{e.aggregate_type} {e.aggregate_id.slice(0, 8)}</span>
              <span className="ml-auto shrink-0 text-[10px] text-muted">{relativeTime(e.created_at)}</span>
            </li>
          ))}
        </ul>
        {(data?.events ?? []).length === 0 ? (
          <Empty title="No events" hint="Events appear as agents register, claim tasks and lock resources." icon={<Activity className="h-6 w-6" />} />
        ) : null}
      </Card>
    </div>
  )
}
