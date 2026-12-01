import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Loader2, Lock, ShieldAlert } from 'lucide-react'
import { api, errorMessage } from '@/services/api'
import type { Conflict, Lock as ResLock } from '@/types'
import { Badge } from '@/components/Badge'
import { Card } from '@/components/Card'
import { Empty, ErrorState, Loading } from '@/components/States'
import { Modal } from '@/pages/AgentsPage'
import { formatDate, remaining } from '@/lib/utils'
import { useCan } from '@/hooks/useAuth'

export function LocksPage() {
  const canManage = useCan('lock.manage')
  const queryClient = useQueryClient()
  const [status, setStatus] = useState('ACTIVE')
  const [error, setError] = useState<string | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)

  const { data, isLoading, error: qError, refetch } = useQuery({
    queryKey: ['locks', status],
    queryFn: () => api.get<{ locks: ResLock[]; total: number }>(`/api/v1/locks?limit=100${status ? `&status=${status}` : ''}`),
    refetchInterval: 5_000,
  })

  async function forceRelease(lock: ResLock) {
    if (!window.confirm(`Force-release ${lock.lock_type} lock on "${lock.resource_key}" owned by ${lock.owner_name}? This is audited.`)) return
    setBusyId(lock.lock_id)
    setError(null)
    try {
      await api.del(`/api/v1/locks/${lock.lock_id}?reason=administrative+force+release`)
      await queryClient.invalidateQueries({ queryKey: ['locks'] })
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  if (isLoading) return <Loading label="Loading locks" />
  if (qError) return <ErrorState error={qError} onRetry={() => refetch()} />

  const locks = data?.locks ?? []

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Active locks</h1>
          <p className="mt-0.5 text-sm text-muted">
            {data?.total ?? 0} {status.toLowerCase() || 'total'} locks. Leases expire automatically and issue fencing tokens.
          </p>
        </div>
        <select className="input h-8 w-40 text-xs" value={status} onChange={(e) => setStatus(e.target.value)}>
          <option value="ACTIVE">Active</option>
          <option value="">All</option>
          <option value="EXPIRED">Expired</option>
          <option value="RELEASED">Released</option>
          <option value="FORCE_RELEASED">Force released</option>
        </select>
      </div>

      {error ? <ErrorState error={new Error(error)} /> : null}

      <Card>
        {locks.length === 0 ? (
          <Empty title="No locks" hint="Agents acquire locks before writing shared resources." icon={<Lock className="h-6 w-6" />} />
        ) : (
          <div className="overflow-x-auto scroll-thin">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b text-left text-[11px] uppercase tracking-wide text-muted">
                  <th className="px-5 py-2.5 font-medium">Resource</th>
                  <th className="px-4 py-2.5 font-medium">Type</th>
                  <th className="px-4 py-2.5 font-medium">Owner</th>
                  <th className="px-4 py-2.5 font-medium">Fencing</th>
                  <th className="px-4 py-2.5 font-medium">Acquired</th>
                  <th className="px-4 py-2.5 font-medium">Expires</th>
                  <th className="px-4 py-2.5 font-medium">Remaining</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  {canManage ? <th className="px-4 py-2.5" /> : null}
                </tr>
              </thead>
              <tbody className="divide-y">
                {locks.map((l) => (
                  <tr key={l.lock_id} className="hover:bg-navy-50/40 dark:hover:bg-white/[0.03]">
                    <td className="max-w-[220px] px-5 py-2.5">
                      <p className="truncate font-mono text-[11px]">{l.resource_key}</p>
                      <p className="text-[10px] text-muted">{l.resource_type} · v{l.resource_version}</p>
                    </td>
                    <td className="px-4 py-2.5"><Badge value={l.lock_type} /></td>
                    <td className="px-4 py-2.5 text-xs">{l.owner_name}</td>
                    <td className="px-4 py-2.5 font-mono text-[11px] text-muted">{l.fencing_token}</td>
                    <td className="px-4 py-2.5 text-[11px] text-muted">{formatDate(l.acquired_at)}</td>
                    <td className="px-4 py-2.5 text-[11px] text-muted">{formatDate(l.expires_at)}</td>
                    <td className="px-4 py-2.5 text-[11px] tabular-nums">{remaining(l.remaining_ms)}</td>
                    <td className="px-4 py-2.5"><Badge value={l.status} /></td>
                    {canManage ? (
                      <td className="px-4 py-2.5 text-right">
                        {l.status === 'ACTIVE' ? (
                          <button className="text-[11px] font-medium text-red-600 hover:underline dark:text-red-400"
                            onClick={() => forceRelease(l)} disabled={busyId === l.lock_id} type="button">
                            {busyId === l.lock_id ? <Loader2 className="h-3 w-3 animate-spin" /> : 'Force release'}
                          </button>
                        ) : null}
                      </td>
                    ) : null}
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

const STRATEGIES = ['RETRY', 'REBASE', 'MERGE', 'HANDOVER', 'HUMAN_APPROVAL', 'ACCEPT_OWNER', 'REJECT_CHANGE']

export function ConflictsPage() {
  const canResolve = useCan('conflict.resolve')
  const queryClient = useQueryClient()
  const [status, setStatus] = useState('')
  const [selected, setSelected] = useState<Conflict | null>(null)

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['conflicts', status],
    queryFn: () => api.get<{ conflicts: Conflict[]; total: number }>(`/api/v1/conflicts?limit=100${status ? `&status=${status}` : ''}`),
    refetchInterval: 10_000,
  })

  if (isLoading) return <Loading label="Loading conflicts" />
  if (error) return <ErrorState error={error} onRetry={() => refetch()} />

  const conflicts = data?.conflicts ?? []

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Conflicts</h1>
          <p className="mt-0.5 text-sm text-muted">
            Detected overlaps in resources, versions, tasks and decisions.
          </p>
        </div>
        <select className="input h-8 w-40 text-xs" value={status} onChange={(e) => setStatus(e.target.value)}>
          <option value="">All statuses</option>
          {['OPEN', 'INVESTIGATING', 'ESCALATED', 'RESOLVED', 'REJECTED'].map((s) => <option key={s} value={s}>{s}</option>)}
        </select>
      </div>

      <Card>
        {conflicts.length === 0 ? (
          <Empty title="No conflicts" hint="Locks and fencing tokens are preventing overlap." icon={<ShieldAlert className="h-6 w-6" />} />
        ) : (
          <div className="overflow-x-auto scroll-thin">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b text-left text-[11px] uppercase tracking-wide text-muted">
                  <th className="px-5 py-2.5 font-medium">Conflict</th>
                  <th className="px-4 py-2.5 font-medium">Type</th>
                  <th className="px-4 py-2.5 font-medium">Severity</th>
                  <th className="px-4 py-2.5 font-medium">Resource</th>
                  <th className="px-4 py-2.5 font-medium">Detected</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5" />
                </tr>
              </thead>
              <tbody className="divide-y">
                {conflicts.map((c) => (
                  <tr key={c.conflict_id} className="hover:bg-navy-50/40 dark:hover:bg-white/[0.03]">
                    <td className="max-w-[260px] px-5 py-2.5">
                      <p className="truncate font-medium">{c.title}</p>
                      <p className="truncate text-[11px] text-muted">{c.description || '—'}</p>
                    </td>
                    <td className="px-4 py-2.5 text-[11px] text-muted">{c.conflict_type}</td>
                    <td className="px-4 py-2.5"><Badge value={c.severity} /></td>
                    <td className="max-w-[160px] px-4 py-2.5"><p className="truncate font-mono text-[11px] text-muted">{c.resource_key || '—'}</p></td>
                    <td className="px-4 py-2.5 text-[11px] text-muted">{formatDate(c.detected_at)}</td>
                    <td className="px-4 py-2.5"><Badge value={c.status} /></td>
                    <td className="px-4 py-2.5 text-right">
                      <button className="text-xs text-navy-700 hover:underline dark:text-navy-200"
                        onClick={() => setSelected(c)} type="button">Review</button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>

      {selected ? (
        <ConflictDialog conflict={selected} canResolve={canResolve} onClose={() => setSelected(null)}
          onDone={async () => {
            setSelected(null)
            await queryClient.invalidateQueries({ queryKey: ['conflicts'] })
          }} />
      ) : null}
    </div>
  )
}

function ConflictDialog({ conflict, canResolve, onClose, onDone }: {
  conflict: Conflict; canResolve: boolean; onClose: () => void; onDone: () => void
}) {
  const [strategy, setStrategy] = useState('RETRY')
  const [notes, setNotes] = useState('')
  const [verifiedFiles, setVerifiedFiles] = useState('')
  const [human, setHuman] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const { data } = useQuery({
    queryKey: ['conflict', conflict.conflict_id],
    queryFn: () => api.get<{ conflict: Conflict; resolutions: Array<Record<string, unknown>>; related_events: Array<Record<string, unknown>> }>(
      `/api/v1/conflicts/${conflict.conflict_id}`),
  })

  async function submit(action: 'resolve' | 'escalate') {
    setBusy(true)
    setError(null)
    try {
      const body: Record<string, unknown> = { notes }
      if (action === 'resolve') {
        body.strategy = strategy
        body.requires_human_approval = human
        body.metadata = strategy === 'MERGE'
          ? { verified_files: verifiedFiles.split(',').map((s) => s.trim()).filter(Boolean) }
          : {}
      }
      await api.post(`/api/v1/conflicts/${conflict.conflict_id}/${action}`, body)
      onDone()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title={conflict.title} onClose={onClose} wide>
      <div className="grid gap-4 md:grid-cols-2">
        <div className="space-y-2 text-xs">
          <Row label="Conflict ID" value={conflict.conflict_id} mono />
          <Row label="Type" value={conflict.conflict_type} />
          <Row label="Severity" value={conflict.severity} />
          <Row label="Status" value={conflict.status} />
          <Row label="Resource" value={conflict.resource_key || '—'} mono />
          <Row label="Detected" value={formatDate(conflict.detected_at)} />
          <Row label="Detected by" value={conflict.detected_by_kind} />
        </div>
        <div>
          <p className="text-xs font-medium text-muted">Description</p>
          <p className="mt-1 whitespace-pre-wrap text-xs leading-relaxed">{conflict.description || 'No description.'}</p>
          <p className="mt-3 text-xs font-medium text-muted">Evidence</p>
          <pre className="mt-1 max-h-32 overflow-auto rounded-lg bg-canvas p-2 font-mono text-[10px] text-muted scroll-thin">
            {JSON.stringify(conflict.metadata, null, 2)}
          </pre>
        </div>
      </div>

      {data?.resolutions?.length ? (
        <div className="mt-4 border-t pt-3">
          <p className="mb-2 text-xs font-medium text-muted">Resolution history</p>
          <ul className="space-y-1.5">
            {data.resolutions.map((r, i) => (
              <li key={i} className="flex items-center gap-2 text-[11px] text-muted">
                <span className="font-mono">{String(r.action)}</span>
                <span>· {String(r.strategy || '—')}</span>
                <span className="truncate">{String(r.notes || '')}</span>
                <span className="ml-auto shrink-0">{formatDate(String(r.at))}</span>
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      {canResolve && conflict.status !== 'RESOLVED' && conflict.status !== 'REJECTED' ? (
        <div className="mt-4 space-y-3 border-t pt-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label className="label" htmlFor="strategy">Resolution strategy</label>
              <select id="strategy" className="input" value={strategy} onChange={(e) => setStrategy(e.target.value)}>
                {STRATEGIES.map((s) => <option key={s} value={s}>{s}</option>)}
              </select>
            </div>
            {strategy === 'MERGE' ? (
              <div>
                <label className="label" htmlFor="files">Validated files (comma separated)</label>
                <input id="files" className="input" placeholder="src/a.ts, src/b.ts" value={verifiedFiles}
                  onChange={(e) => setVerifiedFiles(e.target.value)} />
              </div>
            ) : null}
          </div>
          <div>
            <label className="label" htmlFor="notes">Notes</label>
            <textarea id="notes" className="input min-h-[64px]" value={notes} onChange={(e) => setNotes(e.target.value)} />
          </div>
          <label className="flex items-center gap-2 text-xs text-muted">
            <input type="checkbox" checked={human} onChange={(e) => setHuman(e.target.checked)} className="h-3.5 w-3.5" />
            Require human approval before closing
          </label>
          {strategy === 'MERGE' ? (
            <p className="flex items-start gap-1.5 text-[11px] text-amber-700 dark:text-amber-300">
              <AlertTriangle className="mt-0.5 h-3 w-3 shrink-0" />
              MERGE records your assertion only. AgentCollab does not verify or perform source merges.
            </p>
          ) : null}
          {error ? <p className="rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{error}</p> : null}
          <div className="flex justify-end gap-2">
            <button className="btn-ghost" onClick={() => submit('escalate')} disabled={busy} type="button">
              Escalate
            </button>
            <button className="btn-primary" onClick={() => submit('resolve')} disabled={busy} type="button">
              {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Resolve
            </button>
          </div>
        </div>
      ) : null}
    </Modal>
  )
}

function Row({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <span className="text-muted">{label}</span>
      <span className={`truncate text-right ${mono ? 'font-mono text-[11px]' : ''}`}>{value}</span>
    </div>
  )
}
