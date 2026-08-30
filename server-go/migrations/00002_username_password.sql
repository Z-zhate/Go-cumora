-- ============== Username/password auth + per-user k3s pod config ==============
-- Re-introduces password login (removed when OAuth became the only path).
-- Existing OAuth users keep password_hash NULL and can set one via /me/password.
-- The password scheme is bcrypt, stored as "bcrypt:<hash>" (the legacy
-- "scrypt:<salt>:<derived>" scheme was never populated — all password_hash
-- rows are NULL on every live database).
-- +goose Up

-- Username: optional for legacy OAuth users (login accepts username OR email);
-- case-insensitive unique where present.
ALTER TABLE users ADD COLUMN IF NOT EXISTS username TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_username_lower
  ON users(LOWER(username)) WHERE username IS NOT NULL;

-- Password-reset tokens (table was dropped when password auth was removed).
-- Same shape as sessions: stored sha256 b64url hash of the raw token.
-- 30-minute TTL — a reset link is time-sensitive.
CREATE TABLE IF NOT EXISTS password_reset_tokens (
  token_hash TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  email      TEXT NOT NULL,
  created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
  expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
  used_at    TIMESTAMP WITH TIME ZONE
);
CREATE INDEX IF NOT EXISTS idx_password_reset_user ON password_reset_tokens(user_id);

-- Per-user k3s pod service configuration. Resolved when a managed agent pod
-- is spawned: the agent's company owner user's row decides the service
-- (codex / claude / openai) and the env injected into the pod manifest.
-- env holds literal env vars (base URLs, API keys, model names); keys stored
-- here follow the users.sub2api_api_key precedent (admin-only read/write).
CREATE TABLE IF NOT EXISTS user_pod_configs (
  user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  service    TEXT NOT NULL DEFAULT 'openai',  -- 'openai' | 'codex' | 'claude'
  model      TEXT,
  fast_model TEXT,
  image      TEXT,                            -- pod image override
  env        JSONB NOT NULL DEFAULT '{}'::jsonb,
  updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS user_pod_configs;
DROP TABLE IF EXISTS password_reset_tokens;
DROP INDEX IF EXISTS idx_users_username_lower;
ALTER TABLE users DROP COLUMN IF EXISTS username;
