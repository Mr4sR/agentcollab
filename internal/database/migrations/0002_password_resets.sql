-- 0002_password_resets.sql: administrator-issued one-time password reset tokens.
-- AgentCollab has no outbound email; a reset is minted by an administrator and
-- handed to the user out of band, so the token is stored only as a hash.

CREATE TABLE password_resets (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX password_resets_user_idx ON password_resets(user_id, created_at DESC);
CREATE INDEX password_resets_expiry_idx ON password_resets(expires_at) WHERE used_at IS NULL;

-- Track when a password was last rotated, for security review in the UI.
ALTER TABLE users ADD COLUMN password_changed_at timestamptz;
UPDATE users SET password_changed_at = created_at WHERE password_changed_at IS NULL;