-- Domains whose other addresses are at another mail provider.
ALTER TABLE mail_domains
    ADD COLUMN shared      TEXT NOT NULL DEFAULT '' CHECK (shared IN ('', 'm365', 'google', 'other')),
    ADD COLUMN shared_host TEXT NOT NULL DEFAULT '',
    ADD COLUMN mx_here     BOOLEAN NOT NULL DEFAULT true;
