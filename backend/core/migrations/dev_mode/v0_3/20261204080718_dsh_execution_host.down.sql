-- +migrate Dialect postgres
UPDATE conversations SET chat_executor = 'lazymind'
WHERE chat_executor = 'deepseek-harness' AND id IN (
    SELECT conversation_id FROM external_agent_bindings
    WHERE provider = 'deepseek-harness' AND NOT managed_by_lazymind AND execution_host_id <> ''
);
ALTER TABLE external_agent_bindings DROP COLUMN IF EXISTS execution_host_id;

-- +migrate Dialect sqlite
UPDATE conversations SET chat_executor = 'lazymind'
WHERE chat_executor = 'deepseek-harness' AND id IN (
    SELECT conversation_id FROM external_agent_bindings
    WHERE provider = 'deepseek-harness' AND NOT managed_by_lazymind AND execution_host_id <> ''
);
ALTER TABLE external_agent_bindings DROP COLUMN execution_host_id;
