import { useEffect, useRef, useState } from 'react'
import type { DomainEvent } from '@/types'

export interface LiveEvent {
  type: string
  workspaceId?: string
  payload?: Record<string, unknown>
  at: string
}

/**
 * Subscribes to the server-sent event stream. Returns the newest events and a
 * connection flag. The stream is cookie-authenticated, so no token is passed in
 * the URL.
 */
export function useEventStream(onEvent?: (ev: LiveEvent) => void) {
  const [connected, setConnected] = useState(false)
  const [events, setEvents] = useState<LiveEvent[]>([])
  const handler = useRef(onEvent)
  handler.current = onEvent

  useEffect(() => {
    const source = new EventSource('/api/v1/events/stream', { withCredentials: true })
    source.onopen = () => setConnected(true)
    source.onerror = () => setConnected(false)
    source.addEventListener('hello', () => setConnected(true))

    const known = [
      'agent.registered', 'agent.status_changed', 'task.created', 'task.claimed', 'task.started',
      'task.completed', 'task.handed_over', 'resource.locked', 'resource.unlocked', 'resource.modified',
      'resource.lock_expired', 'context.updated', 'decision.proposed', 'decision.approved',
      'conflict.detected', 'conflict.resolved', 'message.created',
    ]
    const listeners: Array<[string, (e: MessageEvent) => void]> = []
    for (const type of known) {
      const fn = (e: MessageEvent) => {
        try {
          const ev = JSON.parse(e.data) as DomainEvent
          const live: LiveEvent = {
            type: ev.type ?? type,
            workspaceId: ev.workspace_id,
            payload: ev.payload,
            at: ev.created_at ?? new Date().toISOString(),
          }
          setEvents((prev) => [live, ...prev].slice(0, 100))
          handler.current?.(live)
        } catch {
          /* ignore malformed frames */
        }
      }
      source.addEventListener(type, fn)
      listeners.push([type, fn])
    }
    return () => {
      for (const [type, fn] of listeners) source.removeEventListener(type, fn)
      source.close()
    }
  }, [])

  return { connected, events }
}
