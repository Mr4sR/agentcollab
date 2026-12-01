import { useCallback, useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertCircle, ArrowLeft, ArrowRight, Check, CheckCircle2, ChevronRight, Database, Loader2,
  Plug, Server, ShieldCheck, Sparkles, XCircle,
} from 'lucide-react'
import { api, ApiError, errorMessage } from '@/services/api'
import type { Check as CheckResult, SetupChecks, SetupStatus } from '@/types'
import { cn } from '@/lib/utils'

type Step = 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7

const STEPS = [
  'Welcome', 'Requirements', 'Database', 'Redis', 'Administrator', 'Organization', 'Application', 'Complete',
] as const

interface FormState {
  databaseUrl: string
  redisUrl: string
  adminFullName: string
  adminEmail: string
  adminUsername: string
  adminPassword: string
  adminConfirm: string
  orgName: string
  orgSlug: string
  orgDescription: string
  timezone: string
  workspaceName: string
  appName: string
  publicUrl: string
  language: string
  lockTtl: number
  sessionHours: number
  registration: string
}

const initialForm: FormState = {
  databaseUrl: '',
  redisUrl: '',
  adminFullName: '',
  adminEmail: '',
  adminUsername: '',
  adminPassword: '',
  adminConfirm: '',
  orgName: '',
  orgSlug: '',
  orgDescription: '',
  timezone: 'UTC',
  workspaceName: 'Default Workspace',
  appName: 'AgentCollab',
  publicUrl: typeof window !== 'undefined' ? window.location.origin : '',
  language: 'en',
  lockTtl: 300,
  sessionHours: 12,
  registration: 'invite_only',
}

export function SetupWizard() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [step, setStep] = useState<Step>(0)
  const [form, setForm] = useState<FormState>(initialForm)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [owned, setOwned] = useState(false)
  const [checks, setChecks] = useState<SetupChecks | null>(null)
  const [checksBusy, setChecksBusy] = useState(false)
  const [dbResult, setDbResult] = useState<string | null>(null)
  const [redisResult, setRedisResult] = useState<string | null>(null)
  const [result, setResult] = useState<{ mcp_endpoint: string; admin_email: string; workspace_id: string } | null>(null)
  const [restartRequired, setRestartRequired] = useState(false)

  const { data: status } = useQuery({
    queryKey: ['setup-status'],
    queryFn: () => api.get<SetupStatus>('/api/v1/setup/status'),
    retry: 1,
  })

  useEffect(() => {
    if (status?.installed) navigate('/login', { replace: true })
  }, [status?.installed, navigate])

  const set = useCallback(<K extends keyof FormState>(key: K, value: FormState[K]) => {
    setForm((prev) => ({ ...prev, [key]: value }))
  }, [])

  const runChecks = useCallback(async () => {
    setChecksBusy(true)
    try {
      const data = await api.get<SetupChecks>('/api/v1/setup/checks')
      setChecks(data)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setChecksBusy(false)
    }
  }, [])

  useEffect(() => {
    if (step === 1 && !checks) runChecks()
  }, [step, checks, runChecks])

  const begin = useCallback(async () => {
    setBusy(true)
    setError(null)
    try {
      await api.post('/api/v1/setup/begin')
      setOwned(true)
      setStep(1)
    } catch (err) {
      if (err instanceof ApiError && err.code === 'SETUP_ALREADY_COMPLETED') {
        navigate('/login', { replace: true })
        return
      }
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }, [navigate])

  async function testDatabase() {
    setBusy(true)
    setError(null)
    setDbResult(null)
    try {
      const res = await api.post<{ connected: boolean; server: string }>('/api/v1/setup/test-database', {
        database_url: form.databaseUrl,
      })
      setDbResult(res.server)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  async function testRedis() {
    setBusy(true)
    setError(null)
    setRedisResult(null)
    try {
      const res = await api.post<{ connected: boolean; server: string }>('/api/v1/setup/test-redis', {
        redis_url: form.redisUrl,
      })
      setRedisResult(res.server)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  async function saveConnections() {
    setBusy(true)
    setError(null)
    try {
      const res = await api.post<{ saved: boolean; restart_required: boolean }>('/api/v1/setup/connections', {
        database_url: form.databaseUrl,
        redis_url: form.redisUrl,
      })
      setRestartRequired(res.restart_required)
      setStep((s) => (s + 1) as Step)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  async function complete() {
    setBusy(true)
    setError(null)
    try {
      const res = await api.post<{ installed: boolean; admin_email: string; workspace_id: string; mcp_endpoint: string }>(
        '/api/v1/setup/complete',
        {
          admin_full_name: form.adminFullName,
          admin_email: form.adminEmail,
          admin_username: form.adminUsername,
          admin_password: form.adminPassword,
          organization_name: form.orgName,
          organization_slug: form.orgSlug,
          organization_description: form.orgDescription,
          timezone: form.timezone,
          workspace_name: form.workspaceName,
          app_name: form.appName,
          public_url: form.publicUrl,
          language: form.language,
          default_lock_ttl_seconds: form.lockTtl,
          session_expiration_hours: form.sessionHours,
          registration_policy: form.registration,
        },
      )
      setResult(res)
      setStep(7)
      await queryClient.invalidateQueries({ queryKey: ['setup-status'] })
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const canAdvance = useMemo(() => {
    switch (step) {
      case 2:
        return true
      case 3:
        return true
      case 4:
        return (
          form.adminFullName.trim().length > 1 &&
          /.+@.+\..+/.test(form.adminEmail) &&
          form.adminUsername.trim().length >= 3 &&
          form.adminPassword.length >= 12 &&
          form.adminPassword === form.adminConfirm
        )
      case 5:
        return form.orgName.trim().length > 1 && /^[a-z0-9]+(-[a-z0-9]+)*$/.test(form.orgSlug)
      case 6:
        return form.appName.trim().length > 0
      default:
        return true
    }
  }, [step, form])

  return (
    <div className="min-h-screen bg-canvas">
      <header className="border-b bg-surface">
        <div className="mx-auto flex max-w-5xl items-center justify-between px-6 py-4">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-navy-900 text-white">
              <ShieldCheck className="h-4 w-4" />
            </div>
            <div>
              <p className="text-sm font-semibold leading-none">AgentCollab</p>
              <p className="mt-0.5 text-[11px] text-muted">Installation</p>
            </div>
          </div>
          <span className="text-xs text-muted">Step {step + 1} of {STEPS.length}</span>
        </div>
      </header>

      <div className="mx-auto max-w-5xl px-6 py-8">
        <ol className="mb-8 hidden items-center gap-1 text-xs md:flex">
          {STEPS.map((label, i) => (
            <li key={label} className="flex flex-1 items-center gap-1">
              <span
                className={cn(
                  'flex h-6 w-6 shrink-0 items-center justify-center rounded-full border text-[11px] font-semibold',
                  i < step && 'border-emerald-500 bg-emerald-500 text-white',
                  i === step && 'border-navy-900 bg-navy-900 text-white dark:border-white dark:bg-white dark:text-navy-950',
                  i > step && 'text-muted',
                )}
              >
                {i < step ? <Check className="h-3 w-3" /> : i + 1}
              </span>
              <span className={cn('truncate', i === step ? 'font-medium text-ink' : 'text-muted')}>{label}</span>
              {i < STEPS.length - 1 ? <span className="mx-1 h-px flex-1 bg-border" /> : null}
            </li>
          ))}
        </ol>

        <div className="card p-6 md:p-8">
          {status?.degraded ? (
            <div className="mb-6 flex items-start gap-2 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-500/20 dark:bg-amber-500/10 dark:text-amber-200">
              <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>
                The server started in installation mode because a dependency is unreachable.
                Configure the connection below, restart the server, then continue.
              </span>
            </div>
          ) : null}

          {step === 0 ? (
            <div className="max-w-2xl">
              <div className="mb-3 inline-flex items-center gap-1.5 rounded-full bg-navy-50 px-2.5 py-1 text-[11px] font-medium text-navy-700 dark:bg-white/5 dark:text-navy-200">
                <Sparkles className="h-3 w-3" /> First run
              </div>
              <h1 className="text-2xl font-semibold tracking-tight">Welcome to AgentCollab</h1>
              <p className="mt-2 text-sm leading-relaxed text-muted">
                Let's configure your AI agent collaboration infrastructure. You will connect
                PostgreSQL and Redis, create the first administrator, and set up the initial
                organization and workspace.
              </p>
              <div className="mt-6 grid gap-3 sm:grid-cols-3">
                {[
                  { icon: Database, title: 'PostgreSQL', body: 'System of record, migrations run automatically.' },
                  { icon: Server, title: 'Redis', body: 'Leases, fencing tokens, rate limits, live events.' },
                  { icon: Plug, title: 'MCP', body: 'Streamable HTTP at /mcp, stdio for local clients.' },
                ].map(({ icon: Icon, title, body }) => (
                  <div key={title} className="rounded-lg border p-3">
                    <Icon className="h-4 w-4 text-navy-700 dark:text-navy-200" />
                    <p className="mt-2 text-xs font-medium">{title}</p>
                    <p className="mt-1 text-[11px] leading-relaxed text-muted">{body}</p>
                  </div>
                ))}
              </div>
              <div className="mt-6 rounded-lg border p-4">
                <p className="text-xs font-medium">Requirements</p>
                <ul className="mt-2 space-y-1 text-[11px] text-muted">
                  <li>• PostgreSQL 13 or newer with CREATE privileges</li>
                  <li>• Redis 6 or newer</li>
                  <li>• A writable data directory for the configuration overlay</li>
                </ul>
              </div>
              {error ? <InlineError message={error} /> : null}
              <div className="mt-6 flex items-center justify-between">
                <p className="text-[11px] text-muted">
                  Installation endpoints lock permanently once setup completes.
                </p>
                <button className="btn-primary" onClick={begin} disabled={busy} type="button">
                  {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                  Get started <ArrowRight className="h-4 w-4" />
                </button>
              </div>
            </div>
          ) : null}

          {step === 1 ? (
            <div>
              <h2 className="text-lg font-semibold tracking-tight">System requirements</h2>
              <p className="mt-1 text-sm text-muted">Live checks against the running server.</p>
              <div className="mt-5 divide-y rounded-lg border">
                {(checks?.checks ?? []).map((c) => <CheckRow key={c.name} check={c} />)}
                {!checks ? <div className="px-4 py-6 text-sm text-muted">Running checks…</div> : null}
              </div>
              {error ? <InlineError message={error} /> : null}
              <div className="mt-6 flex items-center justify-between">
                <button className="btn-ghost" onClick={() => setStep(0)} type="button">
                  <ArrowLeft className="h-4 w-4" /> Back
                </button>
                <div className="flex gap-2">
                  <button className="btn-ghost" onClick={runChecks} disabled={checksBusy} type="button">
                    {checksBusy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Retry checks
                  </button>
                  <button className="btn-primary" onClick={() => setStep(2)} type="button">
                    Continue <ArrowRight className="h-4 w-4" />
                  </button>
                </div>
              </div>
            </div>
          ) : null}

          {step === 2 ? (
            <div className="max-w-2xl">
              <h2 className="text-lg font-semibold tracking-tight">Database configuration</h2>
              <p className="mt-1 text-sm text-muted">
                Connection strings are stored server-side. Credentials are never echoed back to the browser.
              </p>
              <div className="mt-5">
                <label className="label" htmlFor="dburl">PostgreSQL connection URL</label>
                <input id="dburl" className="input font-mono text-xs" placeholder="postgres://user:password@host:5432/agentcollab?sslmode=disable"
                  value={form.databaseUrl} onChange={(e) => set('databaseUrl', e.target.value)} autoComplete="off" />
                <p className="mt-1.5 text-[11px] text-muted">
                  Prefer the discrete fields in production tooling: host, port, database, username, password, SSL mode.
                </p>
              </div>
              <div className="mt-4 flex items-center gap-2">
                <button className="btn-ghost" onClick={testDatabase} disabled={busy || !form.databaseUrl} type="button">
                  {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Test connection
                </button>
                {dbResult ? (
                  <span className="inline-flex items-center gap-1 text-xs text-emerald-600 dark:text-emerald-400">
                    <CheckCircle2 className="h-3.5 w-3.5" /> {dbResult}
                  </span>
                ) : null}
              </div>
              {error ? <InlineError message={error} /> : null}
              <div className="mt-6 flex items-center justify-between">
                <button className="btn-ghost" onClick={() => setStep(1)} type="button">
                  <ArrowLeft className="h-4 w-4" /> Back
                </button>
                <button className="btn-primary" onClick={() => setStep(3)} type="button">
                  Continue <ArrowRight className="h-4 w-4" />
                </button>
              </div>
            </div>
          ) : null}

          {step === 3 ? (
            <div className="max-w-2xl">
              <h2 className="text-lg font-semibold tracking-tight">Redis configuration</h2>
              <p className="mt-1 text-sm text-muted">
                Redis holds lock leases, fencing counters and the event fan-out.
              </p>
              <div className="mt-5">
                <label className="label" htmlFor="redisurl">Redis URL</label>
                <input id="redisurl" className="input font-mono text-xs" placeholder="redis://:password@host:6379/0"
                  value={form.redisUrl} onChange={(e) => set('redisUrl', e.target.value)} autoComplete="off" />
              </div>
              <div className="mt-4 flex items-center gap-2">
                <button className="btn-ghost" onClick={testRedis} disabled={busy || !form.redisUrl} type="button">
                  {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null} Test connection
                </button>
                {redisResult ? (
                  <span className="inline-flex items-center gap-1 text-xs text-emerald-600 dark:text-emerald-400">
                    <CheckCircle2 className="h-3.5 w-3.5" /> {redisResult}
                  </span>
                ) : null}
              </div>
              {restartRequired ? (
                <p className="mt-4 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-500/20 dark:bg-amber-500/10 dark:text-amber-200">
                  Connection settings changed. Restart the server, then reload this page to continue.
                </p>
              ) : null}
              {error ? <InlineError message={error} /> : null}
              <div className="mt-6 flex items-center justify-between">
                <button className="btn-ghost" onClick={() => setStep(2)} type="button">
                  <ArrowLeft className="h-4 w-4" /> Back
                </button>
                <div className="flex gap-2">
                  <button className="btn-ghost" onClick={saveConnections} disabled={busy} type="button">
                    Save connections
                  </button>
                  <button className="btn-primary" onClick={() => setStep(4)} type="button">
                    Continue <ArrowRight className="h-4 w-4" />
                  </button>
                </div>
              </div>
            </div>
          ) : null}

          {step === 4 ? (
            <div className="max-w-2xl">
              <h2 className="text-lg font-semibold tracking-tight">Administrator account</h2>
              <p className="mt-1 text-sm text-muted">
                This account receives the Super Administrator role. Passwords are hashed with Argon2id.
              </p>
              <div className="mt-5 grid gap-4 sm:grid-cols-2">
                <div className="sm:col-span-2">
                  <label className="label" htmlFor="fullname">Full name</label>
                  <input id="fullname" className="input" value={form.adminFullName}
                    onChange={(e) => set('adminFullName', e.target.value)} autoComplete="name" />
                </div>
                <div>
                  <label className="label" htmlFor="email">Email</label>
                  <input id="email" type="email" className="input" value={form.adminEmail}
                    onChange={(e) => set('adminEmail', e.target.value)} autoComplete="email" />
                </div>
                <div>
                  <label className="label" htmlFor="username">Username</label>
                  <input id="username" className="input" value={form.adminUsername}
                    onChange={(e) => set('adminUsername', e.target.value.toLowerCase())} autoComplete="username" />
                </div>
                <div>
                  <label className="label" htmlFor="pw">Password</label>
                  <input id="pw" type="password" className="input" value={form.adminPassword}
                    onChange={(e) => set('adminPassword', e.target.value)} autoComplete="new-password" />
                </div>
                <div>
                  <label className="label" htmlFor="pw2">Confirm password</label>
                  <input id="pw2" type="password" className="input" value={form.adminConfirm}
                    onChange={(e) => set('adminConfirm', e.target.value)} autoComplete="new-password" />
                </div>
              </div>
              <ul className="mt-3 space-y-1 text-[11px] text-muted">
                <li className={form.adminPassword.length >= 12 ? 'text-emerald-600 dark:text-emerald-400' : ''}>
                  • At least 12 characters
                </li>
                <li className={form.adminPassword && form.adminPassword === form.adminConfirm ? 'text-emerald-600 dark:text-emerald-400' : ''}>
                  • Passwords match
                </li>
                <li className={/^[a-z0-9._-]{3,40}$/.test(form.adminUsername) ? 'text-emerald-600 dark:text-emerald-400' : ''}>
                  • Username is 3–40 lowercase characters
                </li>
              </ul>
              {error ? <InlineError message={error} /> : null}
              <div className="mt-6 flex items-center justify-between">
                <button className="btn-ghost" onClick={() => setStep(3)} type="button">
                  <ArrowLeft className="h-4 w-4" /> Back
                </button>
                <button className="btn-primary" disabled={!canAdvance} onClick={() => setStep(5)} type="button">
                  Continue <ArrowRight className="h-4 w-4" />
                </button>
              </div>
            </div>
          ) : null}

          {step === 5 ? (
            <div className="max-w-2xl">
              <h2 className="text-lg font-semibold tracking-tight">Organization setup</h2>
              <p className="mt-1 text-sm text-muted">The first workspace is created inside this organization.</p>
              <div className="mt-5 grid gap-4 sm:grid-cols-2">
                <div>
                  <label className="label" htmlFor="orgname">Organization name</label>
                  <input id="orgname" className="input" value={form.orgName}
                    onChange={(e) => {
                      set('orgName', e.target.value)
                      if (!form.orgSlug) set('orgSlug', slugify(e.target.value))
                    }} />
                </div>
                <div>
                  <label className="label" htmlFor="orgslug">Slug</label>
                  <input id="orgslug" className="input font-mono text-xs" value={form.orgSlug}
                    onChange={(e) => set('orgSlug', e.target.value.toLowerCase())} />
                </div>
                <div className="sm:col-span-2">
                  <label className="label" htmlFor="orgdesc">Description</label>
                  <textarea id="orgdesc" className="input min-h-[72px]" value={form.orgDescription}
                    onChange={(e) => set('orgDescription', e.target.value)} />
                </div>
                <div>
                  <label className="label" htmlFor="tz">Timezone</label>
                  <select id="tz" className="input" value={form.timezone} onChange={(e) => set('timezone', e.target.value)}>
                    {['UTC', 'America/New_York', 'America/Los_Angeles', 'Europe/London', 'Europe/Berlin',
                      'Asia/Jakarta', 'Asia/Singapore', 'Asia/Tokyo', 'Australia/Sydney'].map((tz) => (
                        <option key={tz} value={tz}>{tz}</option>
                      ))}
                  </select>
                </div>
                <div>
                  <label className="label" htmlFor="ws">Default workspace</label>
                  <input id="ws" className="input" value={form.workspaceName}
                    onChange={(e) => set('workspaceName', e.target.value)} />
                </div>
              </div>
              {error ? <InlineError message={error} /> : null}
              <div className="mt-6 flex items-center justify-between">
                <button className="btn-ghost" onClick={() => setStep(4)} type="button">
                  <ArrowLeft className="h-4 w-4" /> Back
                </button>
                <button className="btn-primary" disabled={!canAdvance} onClick={() => setStep(6)} type="button">
                  Continue <ArrowRight className="h-4 w-4" />
                </button>
              </div>
            </div>
          ) : null}

          {step === 6 ? (
            <div className="max-w-2xl">
              <h2 className="text-lg font-semibold tracking-tight">Application configuration</h2>
              <div className="mt-5 grid gap-4 sm:grid-cols-2">
                <div>
                  <label className="label" htmlFor="appname">Application name</label>
                  <input id="appname" className="input" value={form.appName} onChange={(e) => set('appName', e.target.value)} />
                </div>
                <div>
                  <label className="label" htmlFor="publicurl">Public URL</label>
                  <input id="publicurl" className="input" value={form.publicUrl}
                    onChange={(e) => set('publicUrl', e.target.value)} />
                </div>
                <div>
                  <label className="label" htmlFor="lang">Default language</label>
                  <select id="lang" className="input" value={form.language} onChange={(e) => set('language', e.target.value)}>
                    <option value="en">English</option>
                    <option value="id">Bahasa Indonesia</option>
                  </select>
                </div>
                <div>
                  <label className="label" htmlFor="reg">Registration policy</label>
                  <select id="reg" className="input" value={form.registration} onChange={(e) => set('registration', e.target.value)}>
                    <option value="invite_only">Invite only</option>
                    <option value="closed">Closed</option>
                  </select>
                </div>
                <div>
                  <label className="label" htmlFor="ttl">Default agent lock duration (seconds)</label>
                  <input id="ttl" type="number" min={5} max={86400} className="input" value={form.lockTtl}
                    onChange={(e) => set('lockTtl', Number(e.target.value))} />
                </div>
                <div>
                  <label className="label" htmlFor="sess">Session expiration (hours)</label>
                  <input id="sess" type="number" min={1} max={720} className="input" value={form.sessionHours}
                    onChange={(e) => set('sessionHours', Number(e.target.value))} />
                </div>
              </div>
              <p className="mt-3 text-[11px] text-muted">Timestamps are stored in UTC and rendered in your browser locale.</p>
              <div className="mt-5 rounded-lg border bg-canvas px-4 py-3">
                <p className="text-xs font-medium">Review</p>
                <dl className="mt-2 grid gap-1 text-[11px] text-muted sm:grid-cols-2">
                  <div>Administrator: <span className="text-ink">{form.adminEmail}</span></div>
                  <div>Organization: <span className="text-ink">{form.orgName}</span></div>
                  <div>Workspace: <span className="text-ink">{form.workspaceName}</span></div>
                  <div>Timezone: <span className="text-ink">{form.timezone}</span></div>
                </dl>
              </div>
              {error ? <InlineError message={error} /> : null}
              <div className="mt-6 flex items-center justify-between">
                <button className="btn-ghost" onClick={() => setStep(5)} type="button">
                  <ArrowLeft className="h-4 w-4" /> Back
                </button>
                <button className="btn-primary" onClick={complete} disabled={busy || !canAdvance} type="button">
                  {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                  Install AgentCollab
                </button>
              </div>
            </div>
          ) : null}

          {step === 7 && result ? (
            <div className="max-w-2xl">
              <div className="flex items-center gap-2 text-emerald-600 dark:text-emerald-400">
                <CheckCircle2 className="h-6 w-6" />
                <h2 className="text-lg font-semibold tracking-tight text-ink">
                  AgentCollab has been successfully installed
                </h2>
              </div>
              <div className="mt-5 space-y-2 rounded-lg border p-4 text-sm">
                <Row label="Administrator" value={result.admin_email} />
                <Row label="Workspace ID" value={result.workspace_id} mono />
                <Row label="MCP endpoint" value={result.mcp_endpoint} mono />
              </div>
              <p className="mt-4 text-xs text-muted">
                Installation endpoints are now locked. Configuration changes require administrator authentication.
              </p>
              <div className="mt-6 flex gap-2">
                <button className="btn-primary" onClick={() => navigate('/login', { replace: true })} type="button">
                  Go to sign in <ChevronRight className="h-4 w-4" />
                </button>
              </div>
            </div>
          ) : null}

          {step === 7 && !result ? (
            <div className="py-8 text-center text-sm text-muted">
              Installation is in progress…
            </div>
          ) : null}
        </div>

        <p className="mt-6 text-center text-[11px] text-muted">
          AgentCollab {status?.version ?? ''} · {owned ? 'Setup session locked to this browser' : 'Setup session not started'}
        </p>
      </div>
    </div>
  )
}

function CheckRow({ check }: { check: CheckResult }) {
  const tone =
    check.status === 'ok'
      ? 'text-emerald-600 dark:text-emerald-400'
      : check.status === 'warning'
        ? 'text-amber-600 dark:text-amber-400'
        : 'text-red-600 dark:text-red-400'
  const Icon = check.status === 'ok' ? CheckCircle2 : check.status === 'warning' ? AlertCircle : XCircle
  return (
    <div className="flex items-start gap-3 px-4 py-3">
      <Icon className={cn('mt-0.5 h-4 w-4 shrink-0', tone)} />
      <div className="min-w-0 flex-1">
        <div className="flex items-center justify-between gap-3">
          <p className="text-sm font-medium">{check.name}</p>
          <span className={cn('text-[11px] font-medium uppercase tracking-wide', tone)}>{check.status}</span>
        </div>
        <p className="mt-0.5 truncate text-xs text-muted">{check.message}</p>
        {check.detail ? <p className="mt-0.5 truncate font-mono text-[11px] text-muted/80">{check.detail}</p> : null}
      </div>
    </div>
  )
}

function InlineError({ message }: { message: string }) {
  return (
    <div role="alert" className="mt-4 flex items-start gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700 dark:border-red-500/20 dark:bg-red-500/10 dark:text-red-300">
      <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
      <span>{message}</span>
    </div>
  )
}

function Row({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <span className="text-xs text-muted">{label}</span>
      <span className={cn('truncate text-xs', mono && 'font-mono')}>{value}</span>
    </div>
  )
}

function slugify(input: string): string {
  return input
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 60)
}
