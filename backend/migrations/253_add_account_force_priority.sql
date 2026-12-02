-- Add per-account force_priority toggle.
-- When enabled, the account takes top scheduling precedence in its groups
-- and falls back to normal accounts when unavailable or at concurrency capacity.
ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS force_priority BOOLEAN NOT NULL DEFAULT FALSE;
