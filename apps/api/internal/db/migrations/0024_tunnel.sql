-- Cloudflare Tunnel of this server. No row: the feature is off (the default).
CREATE TABLE tunnel (
    id           BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
    token        TEXT NOT NULL,              -- the administrator's API token, sealed
    account_id   TEXT NOT NULL,
    account_name TEXT NOT NULL DEFAULT '',
    tunnel_id    TEXT NOT NULL DEFAULT '',   -- '' until Cloudflare has created it
    tunnel_name  TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Names reached through the tunnel.
CREATE TABLE tunnel_hosts (
    hostname   TEXT PRIMARY KEY,
    panel      BOOLEAN NOT NULL DEFAULT false, -- the panel itself, not a website
    zone_id    TEXT NOT NULL,
    replaced   JSONB NOT NULL DEFAULT '[]',    -- DNS records it took the place of
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX tunnel_hosts_one_panel ON tunnel_hosts (panel) WHERE panel;
