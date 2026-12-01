/** Shared API types mirroring the Go JSON payloads. */

export type Role =
  | 'super_admin' | 'org_admin' | 'workspace_admin' | 'developer' | 'reviewer' | 'viewer'

export interface User {
  kind: 'user'
  user_id: string
  email: string
  name: string
  role_key: Role
  permissions: string[]
  is_super_admin: boolean
  org_id?: string
}

export interface SetupStatus {
  installed: boolean
  completed_at?: string
  setup_in_progress: boolean
  setup_owned: boolean
  database_configured: boolean
  redis_configured: boolean
  version: string
  product_name: string
  degraded?: boolean
  reason?: string
}

export interface Check {
  name: string
  status: 'ok' | 'warning' | 'failed'
  message: string
  detail?: string
}

export interface SetupChecks {
  checks: Check[]
  all_ok: boolean
  database?: string
  redis?: string
  app_version?: string
  degraded?: boolean
}

export interface Organization {
  id: string
  name: string
  slug: string
  description: string
  timezone: string
  created_at: string
}

export interface Workspace {
  id: string
  organization_id: string
  organization_name?: string
  name: string
  slug: string
  description: string
  created_at: string
  agents: number
  online_agents: number
  open_tasks: number
  active_locks: number
  open_conflicts: number
}

export type AgentStatus = 'ONLINE' | 'IDLE' | 'BUSY' | 'OFFLINE' | 'DISABLED'

export interface Agent {
  agent_id: string
  name: string
  description: string
  provider: string
  model: string
  runtime: string
  role: string
  status: AgentStatus
  workspace_id: string
  workspace_name?: string
  capabilities: string[]
  metadata: Record<string, unknown>
  created_at: string
  last_seen_at?: string
  active_tasks: number
  active_locks: number
}

export type TaskStatus =
  | 'BACKLOG' | 'AVAILABLE' | 'CLAIMED' | 'IN_PROGRESS' | 'BLOCKED' | 'REVIEW' | 'COMPLETED' | 'CANCELLED'

export interface Task {
  task_id: string
  workspace_id: string
  title: string
  description: string
  priority: number
  status: TaskStatus
  assigned_agent_id?: string
  assigned_agent_name?: string
  claimed_by_agent_id?: string
  claimed_by_agent_name?: string
  due_date?: string
  dependencies: string[]
  blocked_by_open_dependencies?: string[]
  version: number
  created_at: string
  updated_at: string
}

export type LockType = 'EXCLUSIVE' | 'SHARED' | 'OPTIMISTIC'
export type LockStatus = 'ACTIVE' | 'RELEASED' | 'EXPIRED' | 'FORCE_RELEASED'

export interface Lock {
  lock_id: string
  resource_id: string
  resource_key: string
  resource_type: string
  workspace_id: string
  owner_agent_id: string
  owner_name: string
  lock_type: LockType
  status: LockStatus
  fencing_token: number
  acquired_at: string
  expires_at: string
  heartbeat_at: string
  remaining_ms: number
  resource_version: number
}

export interface Conflict {
  conflict_id: string
  workspace_id: string
  conflict_type: string
  severity: 'LOW' | 'MEDIUM' | 'HIGH' | 'CRITICAL'
  status: 'OPEN' | 'INVESTIGATING' | 'ESCALATED' | 'RESOLVED' | 'REJECTED'
  resource_id?: string
  resource_key?: string
  task_id?: string
  title: string
  description: string
  detected_by_kind: string
  detected_at: string
  resolution_summary?: string
  metadata: Record<string, unknown>
}

export interface SharedContext {
  context_id: string
  workspace_id: string
  key: string
  type: string
  value: string
  version: number
  created_by: string
  updated_by: string
  created_at: string
  updated_at: string
}

export interface Decision {
  decision_id: string
  workspace_id: string
  title: string
  description: string
  rationale: string
  status: 'PROPOSED' | 'UNDER_REVIEW' | 'APPROVED' | 'REJECTED' | 'SUPERSEDED'
  proposed_by_kind: string
  proposed_by_id: string
  affected_resources: string[]
  created_at: string
  updated_at: string
}

export interface Message {
  message_id: string
  workspace_id: string
  sender_agent_id?: string
  sender_name: string
  recipient_agent_id?: string
  recipient_name?: string
  task_id?: string
  message_type: string
  content: string
  metadata: Record<string, unknown>
  read_at?: string
  created_at: string
}

export interface SeriesPoint { label: string; value: number }

export interface Overview {
  stats: {
    total_agents: number
    online_agents: number
    active_tasks: number
    completed_tasks: number
    active_locks: number
    open_conflicts: number
    unread_messages: number
    workspaces: number
    agents_by_status: Record<string, number>
  }
  agent_activity: SeriesPoint[]
  task_completion: SeriesPoint[]
  conflict_trend: SeriesPoint[]
  active_agents: Agent[]
  recent_locks: Lock[]
  pending_conflicts: Conflict[]
  recent_events: DomainEvent[]
  health: { database: string; redis: string; mcp: string; uptime_seconds: number; checked_at: string }
}

export interface DomainEvent {
  id: number
  workspace_id: string
  type: string
  aggregate_type: string
  aggregate_id: string
  actor_kind: string
  payload: Record<string, unknown>
  created_at: string
}

export type Paged<T> = { total: number } & T

export interface SystemStatus {
  version: string
  public_url: string
  health: Record<string, unknown>
  outbox_pending: number
  installed?: boolean
}
