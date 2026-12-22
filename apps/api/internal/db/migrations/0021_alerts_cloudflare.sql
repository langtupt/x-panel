-- Telegram / Zalo Bot alert channels of each panel account. Tokens are sealed.
CREATE TABLE alert_channels (
    user_id        BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    telegram_on    BOOLEAN NOT NULL DEFAULT false,
    telegram_token TEXT NOT NULL DEFAULT '',
    telegram_chat  TEXT NOT NULL DEFAULT '',
    zalo_on        BOOLEAN NOT NULL DEFAULT false,
    zalo_token     TEXT NOT NULL DEFAULT '',
    zalo_chat      TEXT NOT NULL DEFAULT '',
    events         TEXT[] NOT NULL DEFAULT '{}',
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Ongoing problems, so each is reported once and its end is reported too.
CREATE TABLE alert_states (
    key        TEXT PRIMARY KEY,
    user_id    BIGINT REFERENCES users(id) ON DELETE CASCADE, -- NULL: the server itself
    fails      INT NOT NULL DEFAULT 1,
    alerted_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Each hosting account's own Cloudflare API token (sealed).
CREATE TABLE cloudflare_accounts (
    user_id    BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token      TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE sites ADD COLUMN ssl_wildcard BOOLEAN NOT NULL DEFAULT false;
