-- System guard: incidents made of the agent's sensor events, and what was
-- done about them. Settings are in the settings table ("guard").
CREATE TABLE guard_incidents (
    id          BIGSERIAL PRIMARY KEY,
    subject     TEXT NOT NULL,             -- what ties the events together
    kind        TEXT NOT NULL,
    severity    TEXT NOT NULL CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'closed', 'false_positive')),
    title       TEXT NOT NULL,
    events      INT NOT NULL DEFAULT 0,
    report      JSONB,                     -- the AI's conclusion
    ai_state    TEXT NOT NULL DEFAULT '',  -- '' | running | done | error text
    ai_at       TIMESTAMPTZ,
    told_at     TIMESTAMPTZ,               -- last message to the administrators
    opened_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at   TIMESTAMPTZ
);
CREATE INDEX guard_incidents_subject_idx ON guard_incidents(subject, status);
CREATE INDEX guard_incidents_updated_idx ON guard_incidents(updated_at DESC);

CREATE TABLE guard_events (
    id          BIGSERIAL PRIMARY KEY,
    incident_id BIGINT NOT NULL REFERENCES guard_incidents(id) ON DELETE CASCADE,
    event       JSONB NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX guard_events_incident_idx ON guard_events(incident_id);

CREATE TABLE guard_actions (
    id          BIGSERIAL PRIMARY KEY,
    incident_id BIGINT REFERENCES guard_incidents(id) ON DELETE CASCADE,
    agent_id    TEXT NOT NULL DEFAULT '',  -- the agent's id, to undo it
    kind        TEXT NOT NULL,
    target      JSONB NOT NULL,
    decided_by  TEXT NOT NULL,             -- reflex | ai | <administrator>
    status      TEXT NOT NULL CHECK (status IN ('proposed', 'done', 'failed', 'rejected', 'undone', 'expired')),
    reason      TEXT NOT NULL DEFAULT '',
    result      TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    done_at     TIMESTAMPTZ,
    expires_at  TIMESTAMPTZ
);
CREATE INDEX guard_actions_incident_idx ON guard_actions(incident_id);
CREATE INDEX guard_actions_active_idx ON guard_actions(status) WHERE status = 'done';

CREATE TABLE guard_ai_usage (
    day           DATE PRIMARY KEY,
    calls         INT NOT NULL DEFAULT 0,
    input_tokens  BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0
);
