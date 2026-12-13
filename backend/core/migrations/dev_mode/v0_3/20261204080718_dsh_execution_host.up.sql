-- +migrate Dialect postgres
ALTER TABLE external_agent_bindings ADD COLUMN IF NOT EXISTS execution_host_id VARCHAR(128) NOT NULL DEFAULT '';

-- +migrate Dialect sqlite
ALTER TABLE external_agent_bindings ADD COLUMN execution_host_id VARCHAR(128) NOT NULL DEFAULT '';
