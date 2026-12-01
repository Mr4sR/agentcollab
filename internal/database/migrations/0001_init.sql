-- 0001_init.sql: core schema for AgentCollab.
-- All timestamps are timestamptz, stored in UTC; the dashboard converts for display.

CREATE TABLE installation_state (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    completed_at timestamptz,
    setup_started_at timestamptz,
    setup_owner text,
    org_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO installation_state (id) VALUES (true) ON CONFLICT DO NOTHING;

CREATE TABLE organizations (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    slug text NOT NULL UNIQUE,
    description text NOT NULL DEFAULT '',
    timezone text NOT NULL DEFAULT 'UTC',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);

CREATE TABLE roles (
    id uuid PRIMARY KEY,
    key text NOT NULL UNIQUE,
    name text NOT NULL,
    rank int NOT NULL,
    is_system boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE permissions (
    key text PRIMARY KEY,
    description text NOT NULL DEFAULT ''
);

CREATE TABLE role_permissions (
    role_id uuid NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    permission_key text NOT NULL REFERENCES permissions(key) ON DELETE CASCADE,
    PRIMARY KEY (role_id, permission_key)
);

CREATE TABLE users (
    id uuid PRIMARY KEY,
    email text NOT NULL,
    username text NOT NULL,
    full_name text NOT NULL,
    password_hash text NOT NULL,
    is_active boolean NOT NULL DEFAULT true,
    failed_attempts int NOT NULL DEFAULT 0,
    locked_until timestamptz,
    last_login_at timestamptz,
    is_super_admin boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX users_email_lower_uniq ON users (lower(email)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX users_username_lower_uniq ON users (lower(username)) WHERE deleted_at IS NULL;

CREATE TABLE organization_members (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_id uuid NOT NULL REFERENCES roles(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, user_id)
);
CREATE INDEX organization_members_user_idx ON organization_members(user_id);

CREATE TABLE workspaces (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name text NOT NULL,
    slug text NOT NULL,
    description text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    UNIQUE (organization_id, slug)
);

CREATE TABLE workspace_members (
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_id uuid NOT NULL REFERENCES roles(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX workspace_members_user_idx ON workspace_members(user_id);

CREATE TABLE user_sessions (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    csrf_token text NOT NULL,
    ip text NOT NULL DEFAULT '',
    user_agent text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE INDEX user_sessions_user_idx ON user_sessions(user_id);
CREATE INDEX user_sessions_expiry_idx ON user_sessions(expires_at) WHERE revoked_at IS NULL;

CREATE TABLE api_keys (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name text NOT NULL,
    key_prefix text NOT NULL,
    key_hash text NOT NULL UNIQUE,
    scopes text[] NOT NULL DEFAULT '{}',
    expires_at timestamptz,
    last_used_at timestamptz,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX api_keys_user_idx ON api_keys(user_id);

CREATE TABLE agents (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    provider text NOT NULL,
    model text NOT NULL DEFAULT '',
    runtime text NOT NULL DEFAULT '',
    role text NOT NULL DEFAULT 'developer',
    status text NOT NULL DEFAULT 'ONLINE' CHECK (status IN ('ONLINE','IDLE','BUSY','OFFLINE','DISABLED')),
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz,
    disabled_at timestamptz,
    deleted_at timestamptz,
    UNIQUE (workspace_id, name)
);
CREATE INDEX agents_workspace_idx ON agents(workspace_id);
CREATE INDEX agents_status_idx ON agents(workspace_id, status) WHERE deleted_at IS NULL;

CREATE TABLE agent_capabilities (
    agent_id uuid NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    capability text NOT NULL,
    PRIMARY KEY (agent_id, capability)
);

CREATE TABLE agent_api_keys (
    id uuid PRIMARY KEY,
    agent_id uuid NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    key_prefix text NOT NULL,
    key_hash text NOT NULL UNIQUE,
    expires_at timestamptz,
    last_used_at timestamptz,
    revoked_at timestamptz,
    rotated_from uuid,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_api_keys_agent_idx ON agent_api_keys(agent_id);

CREATE TABLE tasks (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    title text NOT NULL,
    description text NOT NULL DEFAULT '',
    priority int NOT NULL DEFAULT 3 CHECK (priority BETWEEN 1 AND 5),
    status text NOT NULL DEFAULT 'BACKLOG'
        CHECK (status IN ('BACKLOG','AVAILABLE','CLAIMED','IN_PROGRESS','BLOCKED','REVIEW','COMPLETED','CANCELLED')),
    assigned_agent_id uuid REFERENCES agents(id) ON DELETE SET NULL,
    claimed_by_agent_id uuid REFERENCES agents(id) ON DELETE SET NULL,
    created_by_kind text NOT NULL DEFAULT 'user',
    created_by_id uuid,
    due_date timestamptz,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE INDEX tasks_workspace_status_idx ON tasks(workspace_id, status) WHERE deleted_at IS NULL;
CREATE INDEX tasks_claimed_by_idx ON tasks(claimed_by_agent_id) WHERE deleted_at IS NULL;

CREATE TABLE task_dependencies (
    task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    depends_on_task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    PRIMARY KEY (task_id, depends_on_task_id),
    CHECK (task_id <> depends_on_task_id)
);

CREATE TABLE task_history (
    id bigserial PRIMARY KEY,
    task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    action text NOT NULL,
    actor_kind text NOT NULL,
    actor_id uuid,
    from_status text,
    to_status text,
    detail jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX task_history_task_idx ON task_history(task_id, created_at DESC);

CREATE TABLE task_assignments (
    id uuid PRIMARY KEY,
    task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    agent_id uuid REFERENCES agents(id) ON DELETE SET NULL,
    action text NOT NULL,
    note text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX task_assignments_task_idx ON task_assignments(task_id, created_at DESC);

CREATE TABLE resources (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    resource_key text NOT NULL,
    resource_type text NOT NULL,
    current_version bigint NOT NULL DEFAULT 0,
    next_fencing_token bigint NOT NULL DEFAULT 1,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, resource_key)
);

CREATE TABLE resource_locks (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
    owner_agent_id uuid NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    lock_type text NOT NULL CHECK (lock_type IN ('EXCLUSIVE','SHARED','OPTIMISTIC')),
    fencing_token bigint NOT NULL,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','RELEASED','EXPIRED','FORCE_RELEASED')),
    acquired_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    heartbeat_at timestamptz NOT NULL DEFAULT now(),
    released_at timestamptz,
    release_reason text NOT NULL DEFAULT ''
);
CREATE INDEX resource_locks_active_idx ON resource_locks(workspace_id, status) WHERE status = 'ACTIVE';
CREATE INDEX resource_locks_resource_idx ON resource_locks(resource_id, status);
CREATE INDEX resource_locks_expiry_idx ON resource_locks(expires_at) WHERE status = 'ACTIVE';

CREATE TABLE resource_versions (
    id uuid PRIMARY KEY,
    resource_id uuid NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
    version bigint NOT NULL,
    fencing_token bigint,
    checksum text NOT NULL DEFAULT '',
    note text NOT NULL DEFAULT '',
    actor_kind text NOT NULL,
    actor_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (resource_id, version)
);

CREATE TABLE contexts (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    key text NOT NULL,
    type text NOT NULL CHECK (type IN ('PROJECT_OVERVIEW','TECHNICAL_DECISION','ARCHITECTURE','TASK_CONTEXT','KNOWN_ISSUE','API_CONTRACT','PROJECT_POLICY','GENERAL_NOTE')),
    value text NOT NULL,
    version int NOT NULL DEFAULT 1,
    created_by_kind text NOT NULL,
    created_by_id uuid,
    updated_by_kind text NOT NULL,
    updated_by_id uuid,
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, key)
);

CREATE TABLE context_versions (
    id uuid PRIMARY KEY,
    context_id uuid NOT NULL REFERENCES contexts(id) ON DELETE CASCADE,
    version int NOT NULL,
    value text NOT NULL,
    actor_kind text NOT NULL,
    actor_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (context_id, version)
);

CREATE TABLE decisions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    title text NOT NULL,
    description text NOT NULL DEFAULT '',
    rationale text NOT NULL DEFAULT '',
    proposed_by_kind text NOT NULL,
    proposed_by_id uuid,
    status text NOT NULL DEFAULT 'PROPOSED' CHECK (status IN ('PROPOSED','UNDER_REVIEW','APPROVED','REJECTED','SUPERSEDED')),
    affected_resources text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX decisions_workspace_idx ON decisions(workspace_id, status);

CREATE TABLE decision_approvals (
    id uuid PRIMARY KEY,
    decision_id uuid NOT NULL REFERENCES decisions(id) ON DELETE CASCADE,
    actor_kind text NOT NULL,
    actor_id uuid,
    action text NOT NULL CHECK (action IN ('APPROVE','REJECT','SUPERSEDE')),
    comment text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX decision_approvals_decision_idx ON decision_approvals(decision_id);

CREATE TABLE messages (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    sender_agent_id uuid REFERENCES agents(id) ON DELETE SET NULL,
    sender_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
    recipient_agent_id uuid REFERENCES agents(id) ON DELETE SET NULL,
    task_id uuid REFERENCES tasks(id) ON DELETE SET NULL,
    message_type text NOT NULL CHECK (message_type IN ('DIRECT','BROADCAST','TASK_DISCUSSION','SYSTEM_NOTIFICATION','CONFLICT_NOTIFICATION','HANDOVER_NOTIFICATION')),
    content text NOT NULL,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    read_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX messages_workspace_idx ON messages(workspace_id, created_at DESC);
CREATE INDEX messages_recipient_idx ON messages(recipient_agent_id, read_at) WHERE recipient_agent_id IS NOT NULL;

CREATE TABLE conflicts (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    conflict_type text NOT NULL CHECK (conflict_type IN ('RESOURCE_CONFLICT','TASK_CONFLICT','DATA_CONFLICT','VERSION_CONFLICT','DECISION_CONFLICT','OWNERSHIP_CONFLICT','PERMISSION_CONFLICT')),
    severity text NOT NULL DEFAULT 'MEDIUM' CHECK (severity IN ('LOW','MEDIUM','HIGH','CRITICAL')),
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','INVESTIGATING','ESCALATED','RESOLVED','REJECTED')),
    resource_id uuid REFERENCES resources(id) ON DELETE SET NULL,
    task_id uuid REFERENCES tasks(id) ON DELETE SET NULL,
    title text NOT NULL,
    description text NOT NULL DEFAULT '',
    detected_by_kind text NOT NULL DEFAULT 'system',
    detected_by_id uuid,
    assigned_reviewer_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
    resolution_summary text NOT NULL DEFAULT '',
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    detected_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX conflicts_workspace_status_idx ON conflicts(workspace_id, status);
CREATE INDEX conflicts_detected_idx ON conflicts(workspace_id, detected_at DESC);

CREATE TABLE conflict_resolutions (
    id uuid PRIMARY KEY,
    conflict_id uuid NOT NULL REFERENCES conflicts(id) ON DELETE CASCADE,
    action text NOT NULL,
    strategy text NOT NULL DEFAULT '',
    notes text NOT NULL DEFAULT '',
    actor_kind text NOT NULL,
    actor_id uuid,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX conflict_resolutions_conflict_idx ON conflict_resolutions(conflict_id, created_at);

CREATE TABLE events (
    id bigserial PRIMARY KEY,
    workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE,
    event_type text NOT NULL,
    aggregate_type text NOT NULL DEFAULT '',
    aggregate_id uuid,
    actor_kind text NOT NULL DEFAULT 'system',
    actor_id uuid,
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    idempotency_key text UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    attempts int NOT NULL DEFAULT 0,
    last_error text NOT NULL DEFAULT ''
);
CREATE INDEX events_unpublished_idx ON events(id) WHERE published_at IS NULL;
CREATE INDEX events_workspace_idx ON events(workspace_id, created_at DESC);

CREATE TABLE audit_logs (
    id bigserial PRIMARY KEY,
    organization_id uuid,
    workspace_id uuid,
    actor_kind text NOT NULL,
    actor_id uuid,
    action text NOT NULL,
    target_type text NOT NULL DEFAULT '',
    target_id text NOT NULL DEFAULT '',
    ip text NOT NULL DEFAULT '',
    user_agent text NOT NULL DEFAULT '',
    detail jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_org_idx ON audit_logs(organization_id, created_at DESC);
CREATE INDEX audit_logs_workspace_idx ON audit_logs(workspace_id, created_at DESC);
CREATE INDEX audit_logs_action_idx ON audit_logs(action, created_at DESC);

CREATE TABLE system_settings (
    key text PRIMARY KEY,
    value jsonb NOT NULL,
    updated_by uuid,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Seed the six default roles and the permission catalogue.
INSERT INTO permissions (key, description) VALUES
    ('workspace.read','Read workspace resources'),
    ('workspace.write','Create and modify workspace resources'),
    ('workspace.manage','Manage workspace membership and settings'),
    ('agent.manage','Register, rotate and disable agents'),
    ('task.manage','Create, assign and transition tasks'),
    ('lock.manage','Acquire, release and force-release locks'),
    ('context.write','Write shared context'),
    ('decision.manage','Propose and approve decisions'),
    ('conflict.resolve','Resolve and escalate conflicts'),
    ('message.send','Send workspace messages'),
    ('org.manage','Manage organization settings'),
    ('user.manage','Manage users, roles and API keys'),
    ('system.manage','System settings, audit and health'),
    ('audit.read','Read audit logs')
ON CONFLICT DO NOTHING;

INSERT INTO roles (id, key, name, rank) VALUES
    ('11111111-1111-4111-8111-111111111101','super_admin','Super Administrator',100),
    ('11111111-1111-4111-8111-111111111102','org_admin','Organization Administrator',90),
    ('11111111-1111-4111-8111-111111111103','workspace_admin','Workspace Administrator',80),
    ('11111111-1111-4111-8111-111111111104','developer','Developer',60),
    ('11111111-1111-4111-8111-111111111105','reviewer','Reviewer',40),
    ('11111111-1111-4111-8111-111111111106','viewer','Viewer',20)
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_key)
SELECT '11111111-1111-4111-8111-111111111101'::uuid, key FROM permissions
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_key)
SELECT '11111111-1111-4111-8111-111111111102'::uuid, key FROM permissions
WHERE key <> 'system.manage'
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_key)
SELECT '11111111-1111-4111-8111-111111111103'::uuid, key FROM permissions
WHERE key IN ('workspace.read','workspace.write','workspace.manage','agent.manage','task.manage','lock.manage','context.write','decision.manage','conflict.resolve','message.send','user.manage','audit.read')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_key)
SELECT '11111111-1111-4111-8111-111111111104'::uuid, key FROM permissions
WHERE key IN ('workspace.read','workspace.write','task.manage','lock.manage','context.write','decision.manage','message.send')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_key)
SELECT '11111111-1111-4111-8111-111111111105'::uuid, key FROM permissions
WHERE key IN ('workspace.read','conflict.resolve','decision.manage','message.send','audit.read')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_key)
SELECT '11111111-1111-4111-8111-111111111106'::uuid, key FROM permissions
WHERE key IN ('workspace.read')
ON CONFLICT DO NOTHING;
