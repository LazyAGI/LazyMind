-- +migrate Dialect postgres
ALTER TABLE external_chat_hosts ADD COLUMN IF NOT EXISTS report_version INTEGER NOT NULL DEFAULT 0;

-- +migrate Dialect sqlite
ALTER TABLE external_chat_hosts ADD COLUMN report_version INTEGER NOT NULL DEFAULT 0;
