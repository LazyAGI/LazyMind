-- +migrate Dialect postgres
ALTER TABLE external_chat_hosts DROP COLUMN IF EXISTS report_version;

-- +migrate Dialect sqlite
ALTER TABLE external_chat_hosts DROP COLUMN report_version;
