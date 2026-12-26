-- Raised whenever every session of an account ends (password change,
-- suspension…): access tokens issued before that stop working at once
-- instead of living on for up to 15 minutes.
ALTER TABLE users ADD COLUMN session_epoch INT NOT NULL DEFAULT 0;

-- Sessions somebody opened as another account end with their own.
CREATE INDEX sessions_impersonator_idx ON sessions(impersonator_id) WHERE impersonator_id IS NOT NULL;
CREATE INDEX sessions_expires_idx ON sessions(expires_at);

-- Set when a refresh token was exchanged for a new one: only such a token
-- showing up again means it was copied. One ended by a password change or
-- a sign-out is merely stale.
ALTER TABLE sessions ADD COLUMN rotated BOOLEAN NOT NULL DEFAULT false;
