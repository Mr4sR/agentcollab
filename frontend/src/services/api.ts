/** Typed fetch wrapper with cookie sessions, CSRF double-submit and typed errors. */

export class ApiError extends Error {
  status: number
  code: string
  retryAfter?: number
  details?: Record<string, unknown>

  constructor(status: number, code: string, message: string, retryAfter?: number, details?: Record<string, unknown>) {
    super(message)
    this.status = status
    this.code = code
    this.retryAfter = retryAfter
    this.details = details
  }
}

function csrfToken(): string | null {
  const match = document.cookie.match(/(?:^|;\s*)ac_csrf=([^;]+)/)
  return match ? decodeURIComponent(match[1]) : null
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers)
  if (init.body && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  const method = (init.method ?? 'GET').toUpperCase()
  if (method !== 'GET' && method !== 'HEAD') {
    const token = csrfToken()
    if (token) headers.set('X-CSRF-Token', token)
  }
  const res = await fetch(path, { ...init, headers, credentials: 'same-origin' })
  const text = await res.text()
  const data = text ? JSON.parse(text) : null
  if (!res.ok) {
    const err = data ?? {}
    throw new ApiError(
      res.status,
      err.error ?? 'HTTP_' + res.status,
      err.message ?? res.statusText,
      err.retry_after,
      err.details,
    )
  }
  return data as T
}

export const api = {
  get: <T>(path: string) => request<T>(path),
  post: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) }),
  put: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: 'PUT', body: body === undefined ? undefined : JSON.stringify(body) }),
  del: <T>(path: string) => request<T>(path, { method: 'DELETE' }),
}

export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.code === 'RESOURCE_LOCKED' && err.details?.owner_name) {
      return `Locked by ${String(err.details.owner_name)}${err.retryAfter ? `, retry in ${err.retryAfter}s` : ''}`
    }
    return err.message
  }
  if (err instanceof Error) return err.message
  return 'Unexpected error'
}
