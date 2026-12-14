ALTER TABLE plugin_drafts ADD COLUMN authoring_request_hash VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE plugin_drafts ADD COLUMN authoring_context_json TEXT NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS external_agent_workflow_tasks (
    id VARCHAR(36) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    idempotency_key VARCHAR(255) NOT NULL DEFAULT '',
    agent_type VARCHAR(32) NOT NULL,
    external_conversation_id VARCHAR(255) NOT NULL DEFAULT '',
    external_thread_id VARCHAR(255) NOT NULL DEFAULT '',
    skill_id VARCHAR(255) NOT NULL,
    skill_revision_id VARCHAR(255) NOT NULL DEFAULT '',
    task_description TEXT NOT NULL DEFAULT '',
    draft_id VARCHAR(36) NOT NULL DEFAULT '',
    workflow_ref VARCHAR(512) NOT NULL DEFAULT '',
    workflow_id VARCHAR(255) NOT NULL DEFAULT '',
    workflow_revision_id VARCHAR(36) NOT NULL DEFAULT '',
    session_id VARCHAR(36) NOT NULL DEFAULT '',
    conversation_id VARCHAR(36) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'queued',
    stage VARCHAR(32) NOT NULL DEFAULT 'preflight',
    error_code VARCHAR(64) NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    suggestion TEXT NOT NULL DEFAULT '',
    request_json JSONB NOT NULL DEFAULT '{}',
    result_summary_json JSONB NOT NULL DEFAULT '{}',
    result_artifacts_json JSONB NOT NULL DEFAULT '[]',
    lazymind_url VARCHAR(1024) NOT NULL DEFAULT '',
    completed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_external_agent_workflow_task_owner_key UNIQUE (owner_user_id, idempotency_key)
);

CREATE INDEX IF NOT EXISTS idx_external_agent_workflow_tasks_owner_status
    ON external_agent_workflow_tasks(owner_user_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_external_agent_workflow_tasks_agent
    ON external_agent_workflow_tasks(agent_type);
CREATE INDEX IF NOT EXISTS idx_external_agent_workflow_tasks_skill
    ON external_agent_workflow_tasks(skill_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_workflow_tasks_external_conversation
    ON external_agent_workflow_tasks(external_conversation_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_workflow_tasks_draft
    ON external_agent_workflow_tasks(draft_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_workflow_tasks_session
    ON external_agent_workflow_tasks(session_id);

CREATE TABLE IF NOT EXISTS external_agent_skill_sources (
    id VARCHAR(36) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    source_type VARCHAR(32) NOT NULL,
    source_key VARCHAR(128) NOT NULL,
    source_name VARCHAR(255) NOT NULL DEFAULT '',
    source_url TEXT NOT NULL DEFAULT '',
    resolved_skill_id VARCHAR(36) NOT NULL DEFAULT '',
    install_status VARCHAR(32) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_external_agent_skill_source UNIQUE (owner_user_id, source_type, source_key)
);

CREATE INDEX IF NOT EXISTS idx_external_agent_skill_sources_owner
    ON external_agent_skill_sources(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_skill_sources_skill
    ON external_agent_skill_sources(resolved_skill_id);

-- +migrate Dialect postgres
ALTER TABLE plugin_human_artifacts
    ADD COLUMN IF NOT EXISTS draft_version BIGINT NOT NULL DEFAULT 1;

-- +migrate Dialect sqlite
ALTER TABLE plugin_human_artifacts
    ADD COLUMN draft_version INTEGER NOT NULL DEFAULT 1;

-- +migrate Dialect postgres
ALTER TABLE plugin_sessions ADD COLUMN last_stopped_at TIMESTAMP WITH TIME ZONE NULL;

CREATE TABLE IF NOT EXISTS plugin_step_intents (
    id VARCHAR(36) PRIMARY KEY,
    session_id VARCHAR(36) NOT NULL,
    step_id VARCHAR(64) NOT NULL,
    intent_context TEXT NOT NULL DEFAULT '{}',
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_step_intent
    ON plugin_step_intents (session_id, step_id);

ALTER TABLE chat_histories ADD COLUMN IF NOT EXISTS run_id VARCHAR(64);
ALTER TABLE chat_histories ADD COLUMN IF NOT EXISTS run_status VARCHAR(32);
ALTER TABLE chat_histories ADD COLUMN IF NOT EXISTS run_terminal JSONB;
CREATE INDEX IF NOT EXISTS idx_chat_histories_run_id ON chat_histories(run_id);
ALTER TABLE multi_answers_chat_histories ADD COLUMN IF NOT EXISTS run_id VARCHAR(64);
ALTER TABLE multi_answers_chat_histories ADD COLUMN IF NOT EXISTS run_status VARCHAR(32);
ALTER TABLE multi_answers_chat_histories ADD COLUMN IF NOT EXISTS run_terminal JSONB;
CREATE INDEX IF NOT EXISTS idx_multi_answers_chat_histories_run_id ON multi_answers_chat_histories(run_id);

-- +migrate Dialect sqlite
ALTER TABLE plugin_sessions ADD COLUMN last_stopped_at DATETIME NULL;

ALTER TABLE chat_histories ADD COLUMN run_id TEXT;
ALTER TABLE chat_histories ADD COLUMN run_status TEXT;
ALTER TABLE chat_histories ADD COLUMN run_terminal TEXT;
CREATE INDEX IF NOT EXISTS idx_chat_histories_run_id ON chat_histories(run_id);
ALTER TABLE multi_answers_chat_histories ADD COLUMN run_id TEXT;
ALTER TABLE multi_answers_chat_histories ADD COLUMN run_status TEXT;
ALTER TABLE multi_answers_chat_histories ADD COLUMN run_terminal TEXT;
CREATE INDEX IF NOT EXISTS idx_multi_answers_chat_histories_run_id ON multi_answers_chat_histories(run_id);

-- +migrate Dialect postgres
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS task_center_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS schedules_enabled BOOLEAN NOT NULL DEFAULT TRUE;
UPDATE user_ui_preferences SET schedules_enabled = task_center_enabled;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS skills_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS mcp_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS workflows_enabled BOOLEAN NOT NULL DEFAULT TRUE;
UPDATE user_ui_preferences SET workflows_enabled = skills_enabled;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS document_parsing_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS document_directories_enabled BOOLEAN NOT NULL DEFAULT FALSE;
-- Preserve the enabled preference assigned to existing users by the dev upgrade.
UPDATE user_ui_preferences SET document_directories_enabled = TRUE;
ALTER TABLE user_ui_preferences ADD COLUMN IF NOT EXISTS document_directories_generation BIGINT NOT NULL DEFAULT 0;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS sensitive_word_filter_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE user_ui_preferences
    ADD COLUMN IF NOT EXISTS performance_stats_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE user_ui_preferences ADD COLUMN IF NOT EXISTS workflow_trust_notice_dismissed BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sub_agent_tasks
    ADD COLUMN IF NOT EXISTS sources JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE sub_agent_tasks
    ADD COLUMN IF NOT EXISTS writing_subtasks JSONB NOT NULL DEFAULT '[]'::jsonb;

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS plugin_step_intents (
    id VARCHAR(36) PRIMARY KEY,
    session_id VARCHAR(36) NOT NULL,
    step_id VARCHAR(64) NOT NULL,
    intent_context TEXT NOT NULL DEFAULT '{}',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_step_intent
    ON plugin_step_intents (session_id, step_id);

ALTER TABLE user_ui_preferences ADD COLUMN task_center_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences ADD COLUMN schedules_enabled BOOLEAN NOT NULL DEFAULT TRUE;
UPDATE user_ui_preferences SET schedules_enabled = task_center_enabled;
ALTER TABLE user_ui_preferences ADD COLUMN skills_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences ADD COLUMN mcp_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences ADD COLUMN workflows_enabled BOOLEAN NOT NULL DEFAULT TRUE;
UPDATE user_ui_preferences SET workflows_enabled = skills_enabled;
ALTER TABLE user_ui_preferences ADD COLUMN document_parsing_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE user_ui_preferences ADD COLUMN document_directories_enabled BOOLEAN NOT NULL DEFAULT FALSE;
-- Preserve the enabled preference assigned to existing users by the dev upgrade.
UPDATE user_ui_preferences SET document_directories_enabled = TRUE;
ALTER TABLE user_ui_preferences ADD COLUMN document_directories_generation BIGINT NOT NULL DEFAULT 0;
ALTER TABLE user_ui_preferences ADD COLUMN sensitive_word_filter_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE user_ui_preferences ADD COLUMN performance_stats_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE user_ui_preferences ADD COLUMN workflow_trust_notice_dismissed BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sub_agent_tasks ADD COLUMN sources JSON NOT NULL DEFAULT '[]';
ALTER TABLE sub_agent_tasks ADD COLUMN writing_subtasks JSON NOT NULL DEFAULT '[]';

-- +migrate Dialect postgres
ALTER TABLE user_plugin_settings
    ADD COLUMN IF NOT EXISTS call_mode VARCHAR(16) NOT NULL DEFAULT 'disabled';
UPDATE user_plugin_settings
SET call_mode = CASE WHEN enabled THEN 'auto' ELSE 'disabled' END
WHERE call_mode = 'disabled';

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'user_chat_settings'
          AND column_name = 'enable_plugin'
    ) AND NOT EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'user_chat_settings'
          AND column_name = 'enable_workflow'
    ) THEN
        ALTER TABLE public.user_chat_settings RENAME COLUMN enable_plugin TO enable_workflow;
    ELSIF NOT EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'user_chat_settings'
          AND column_name = 'enable_workflow'
    ) THEN
        ALTER TABLE public.user_chat_settings ADD COLUMN enable_workflow BOOLEAN NOT NULL DEFAULT TRUE;
    END IF;
END $$;

ALTER TABLE public.user_chat_settings
    ADD COLUMN IF NOT EXISTS quick_question_defaults JSONB NOT NULL
    DEFAULT '{"thinking_depth":"medium","conversation_settings":{"chat_executor":"lazymind","enable_workflow":false,"workflow_mode":"dynamic","enable_subagent":true}}'::jsonb;
ALTER TABLE public.user_chat_settings
    ADD COLUMN IF NOT EXISTS new_task_defaults JSONB NOT NULL
    DEFAULT '{"thinking_depth":"high","conversation_settings":{"chat_executor":"lazymind","enable_workflow":true,"workflow_mode":"dynamic","enable_subagent":true}}'::jsonb;
UPDATE public.user_chat_settings
SET quick_question_defaults = jsonb_build_object(
        'thinking_depth', 'medium',
        'conversation_settings', jsonb_build_object(
            'chat_executor', 'lazymind',
            'enable_workflow', false,
            'workflow_mode', CASE WHEN plugin_mode IN ('auto', 'dynamic') THEN plugin_mode ELSE 'dynamic' END,
            'enable_subagent', enable_subagent
        )
    ),
    new_task_defaults = jsonb_build_object(
        'thinking_depth', 'high',
        'conversation_settings', jsonb_build_object(
            'chat_executor', 'lazymind',
            'enable_workflow', enable_workflow,
            'workflow_mode', CASE WHEN plugin_mode IN ('auto', 'dynamic') THEN plugin_mode ELSE 'dynamic' END,
            'enable_subagent', enable_subagent
        )
    );

CREATE TABLE IF NOT EXISTS public.conversation_policy_snapshot_backups (
    conversation_id VARCHAR(36) PRIMARY KEY,
    enable_plugin_was_null BOOLEAN NOT NULL,
    plugin_mode_was_null BOOLEAN NOT NULL,
    enable_subagent_was_null BOOLEAN NOT NULL
);
INSERT INTO public.conversation_policy_snapshot_backups (
    conversation_id,
    enable_plugin_was_null,
    plugin_mode_was_null,
    enable_subagent_was_null
)
SELECT id, enable_plugin IS NULL, plugin_mode IS NULL, enable_subagent IS NULL
FROM public.conversations
WHERE enable_plugin IS NULL OR plugin_mode IS NULL OR enable_subagent IS NULL
ON CONFLICT (conversation_id) DO NOTHING;

UPDATE public.conversations AS conversation
SET enable_plugin = COALESCE(
        conversation.enable_plugin,
        (SELECT settings.enable_workflow
         FROM public.user_chat_settings AS settings
         WHERE settings.user_id = conversation.create_user_id),
        TRUE
    ),
    plugin_mode = COALESCE(
        conversation.plugin_mode,
        (SELECT CASE
             WHEN settings.plugin_mode IN ('auto', 'dynamic') THEN settings.plugin_mode
             ELSE 'dynamic'
         END
         FROM public.user_chat_settings AS settings
         WHERE settings.user_id = conversation.create_user_id),
        'dynamic'
    ),
    enable_subagent = COALESCE(
        conversation.enable_subagent,
        (SELECT settings.enable_subagent
         FROM public.user_chat_settings AS settings
         WHERE settings.user_id = conversation.create_user_id),
        TRUE
    )
WHERE EXISTS (
    SELECT 1 FROM public.conversation_policy_snapshot_backups AS backup
    WHERE backup.conversation_id = conversation.id
)
  AND (conversation.enable_plugin IS NULL
       OR conversation.plugin_mode IS NULL
       OR conversation.enable_subagent IS NULL);

ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS chat_executor VARCHAR(32) NOT NULL DEFAULT 'lazymind';
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS thinking_depth VARCHAR(16) NOT NULL DEFAULT 'medium';

ALTER TABLE plugin_sessions ADD COLUMN IF NOT EXISTS origin_host VARCHAR(32) NOT NULL DEFAULT 'lazymind';
ALTER TABLE plugin_sessions ADD COLUMN IF NOT EXISTS origin_ref VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN IF NOT EXISTS controller_host VARCHAR(32) NOT NULL DEFAULT 'lazymind';
ALTER TABLE plugin_sessions ADD COLUMN IF NOT EXISTS approval_preferences TEXT NOT NULL DEFAULT '{}';
ALTER TABLE plugin_sessions ADD COLUMN IF NOT EXISTS approval_mode VARCHAR(16) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN IF NOT EXISTS workflow_mode VARCHAR(16) NOT NULL DEFAULT 'dynamic';
CREATE INDEX IF NOT EXISTS idx_plugin_sessions_origin ON plugin_sessions(origin_host, origin_ref);

ALTER TABLE plugins
    ADD COLUMN IF NOT EXISTS source_skill_id VARCHAR(36) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS source_skill_name VARCHAR(255) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS source_skill_revision_id VARCHAR(36) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS source_skill_revision_no BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS source_skill_tree_hash VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS source_draft_id VARCHAR(36) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_plugins_source_skill
    ON plugins(source_skill_id);

-- +migrate Dialect sqlite
ALTER TABLE user_plugin_settings ADD COLUMN call_mode varchar(16) NOT NULL DEFAULT 'disabled';
UPDATE user_plugin_settings
SET call_mode = CASE WHEN enabled THEN 'auto' ELSE 'disabled' END
WHERE call_mode = 'disabled';

CREATE TABLE IF NOT EXISTS user_chat_settings_next (
    user_id varchar(255),
    enable_workflow numeric NOT NULL DEFAULT true,
    plugin_mode varchar(16) NOT NULL DEFAULT "dynamic",
    enable_subagent numeric NOT NULL DEFAULT true,
    updated_at datetime NOT NULL,
    PRIMARY KEY (user_id)
);
DELETE FROM user_chat_settings_next;
INSERT INTO user_chat_settings_next SELECT * FROM user_chat_settings;
DROP TABLE user_chat_settings;
ALTER TABLE user_chat_settings_next RENAME TO user_chat_settings;

ALTER TABLE user_chat_settings
    ADD COLUMN quick_question_defaults JSON NOT NULL
    DEFAULT '{"thinking_depth":"medium","conversation_settings":{"chat_executor":"lazymind","enable_workflow":false,"workflow_mode":"dynamic","enable_subagent":true}}';
ALTER TABLE user_chat_settings
    ADD COLUMN new_task_defaults JSON NOT NULL
    DEFAULT '{"thinking_depth":"high","conversation_settings":{"chat_executor":"lazymind","enable_workflow":true,"workflow_mode":"dynamic","enable_subagent":true}}';
UPDATE user_chat_settings
SET quick_question_defaults =
        '{"thinking_depth":"medium","conversation_settings":{"chat_executor":"lazymind","enable_workflow":false,"workflow_mode":"' ||
        CASE WHEN plugin_mode IN ('auto', 'dynamic') THEN plugin_mode ELSE 'dynamic' END ||
        '","enable_subagent":' || CASE WHEN enable_subagent THEN 'true' ELSE 'false' END || '}}',
    new_task_defaults =
        '{"thinking_depth":"high","conversation_settings":{"chat_executor":"lazymind","enable_workflow":' ||
        CASE WHEN enable_workflow THEN 'true' ELSE 'false' END ||
        ',"workflow_mode":"' || CASE WHEN plugin_mode IN ('auto', 'dynamic') THEN plugin_mode ELSE 'dynamic' END ||
        '","enable_subagent":' || CASE WHEN enable_subagent THEN 'true' ELSE 'false' END || '}}';

CREATE TABLE IF NOT EXISTS conversation_policy_snapshot_backups (
    conversation_id VARCHAR(36) PRIMARY KEY,
    enable_plugin_was_null BOOLEAN NOT NULL,
    plugin_mode_was_null BOOLEAN NOT NULL,
    enable_subagent_was_null BOOLEAN NOT NULL
);
INSERT OR IGNORE INTO conversation_policy_snapshot_backups (
    conversation_id,
    enable_plugin_was_null,
    plugin_mode_was_null,
    enable_subagent_was_null
)
SELECT id, enable_plugin IS NULL, plugin_mode IS NULL, enable_subagent IS NULL
FROM conversations
WHERE enable_plugin IS NULL OR plugin_mode IS NULL OR enable_subagent IS NULL;

UPDATE conversations
SET enable_plugin = COALESCE(
        enable_plugin,
        (SELECT settings.enable_workflow
         FROM user_chat_settings AS settings
         WHERE settings.user_id = conversations.create_user_id),
        true
    ),
    plugin_mode = COALESCE(
        plugin_mode,
        (SELECT CASE
             WHEN settings.plugin_mode IN ('auto', 'dynamic') THEN settings.plugin_mode
             ELSE 'dynamic'
         END
         FROM user_chat_settings AS settings
         WHERE settings.user_id = conversations.create_user_id),
        'dynamic'
    ),
    enable_subagent = COALESCE(
        enable_subagent,
        (SELECT settings.enable_subagent
         FROM user_chat_settings AS settings
         WHERE settings.user_id = conversations.create_user_id),
        true
    )
WHERE id IN (SELECT conversation_id FROM conversation_policy_snapshot_backups)
  AND (enable_plugin IS NULL
       OR plugin_mode IS NULL
       OR enable_subagent IS NULL);

ALTER TABLE conversations
    ADD COLUMN chat_executor VARCHAR(32) NOT NULL DEFAULT 'lazymind';
ALTER TABLE conversations
    ADD COLUMN thinking_depth VARCHAR(16) NOT NULL DEFAULT 'medium';

ALTER TABLE plugin_sessions ADD COLUMN origin_host varchar(32) NOT NULL DEFAULT 'lazymind';
ALTER TABLE plugin_sessions ADD COLUMN origin_ref varchar(255) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN controller_host varchar(32) NOT NULL DEFAULT 'lazymind';
ALTER TABLE plugin_sessions ADD COLUMN approval_preferences TEXT NOT NULL DEFAULT '{}';
ALTER TABLE plugin_sessions ADD COLUMN approval_mode VARCHAR(16) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN workflow_mode varchar(16) NOT NULL DEFAULT 'dynamic';
CREATE INDEX IF NOT EXISTS idx_plugin_sessions_origin ON plugin_sessions(origin_host, origin_ref);

ALTER TABLE plugins ADD COLUMN source_skill_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE plugins ADD COLUMN source_skill_name VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE plugins ADD COLUMN source_skill_revision_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE plugins ADD COLUMN source_skill_revision_no BIGINT NOT NULL DEFAULT 0;
ALTER TABLE plugins ADD COLUMN source_skill_tree_hash VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE plugins ADD COLUMN source_draft_id VARCHAR(36) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_plugins_source_skill
    ON plugins(source_skill_id);

-- +migrate Dialect postgres
-- Expand-only Workflow v1 facade persistence. Legacy plugin_* Runtime tables
-- remain authoritative and unchanged during the shadow/compatibility window.
CREATE TABLE IF NOT EXISTS workflow_preparations (
    id VARCHAR(36) PRIMARY KEY,
    idempotency_key VARCHAR(255) NOT NULL,
    owner_user_id VARCHAR(255) NOT NULL,
    workflow_id VARCHAR(255) NOT NULL,
    contract_version VARCHAR(32) NOT NULL,
    request_json JSONB NOT NULL,
    response_json JSONB NOT NULL,
    consumed_at TIMESTAMP NULL,
    session_id VARCHAR(36) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_workflow_preparation_owner_key UNIQUE (owner_user_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS idx_workflow_preparations_owner ON workflow_preparations(owner_user_id);

CREATE TABLE IF NOT EXISTS workflow_commands (
    command_id VARCHAR(255) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    session_id VARCHAR(36) NOT NULL,
    contract_version VARCHAR(32) NOT NULL,
    request_hash VARCHAR(64) NOT NULL,
    http_status INTEGER NOT NULL,
    response_json JSONB NOT NULL,
    created_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_commands_owner ON workflow_commands(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_workflow_commands_session ON workflow_commands(session_id);

CREATE TABLE IF NOT EXISTS workflow_events (
    id BIGSERIAL PRIMARY KEY,
    session_id VARCHAR(36) NOT NULL,
    owner_user_id VARCHAR(255) NOT NULL,
    contract_version VARCHAR(32) NOT NULL,
    event_type VARCHAR(64) NOT NULL,
    entity_id VARCHAR(255) NOT NULL DEFAULT '',
    state_version BIGINT NOT NULL DEFAULT 0,
    command_id VARCHAR(255) NOT NULL DEFAULT '',
    payload_json JSONB NOT NULL,
    created_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_events_session_cursor ON workflow_events(session_id, id);
CREATE INDEX IF NOT EXISTS idx_workflow_events_owner ON workflow_events(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_workflow_events_command ON workflow_events(command_id);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS workflow_preparations (
    id TEXT PRIMARY KEY, idempotency_key TEXT NOT NULL, owner_user_id TEXT NOT NULL,
    workflow_id TEXT NOT NULL, contract_version TEXT NOT NULL, request_json TEXT NOT NULL,
    response_json TEXT NOT NULL, consumed_at DATETIME NULL, session_id TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL,
    UNIQUE(owner_user_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS idx_workflow_preparations_owner ON workflow_preparations(owner_user_id);
CREATE TABLE IF NOT EXISTS workflow_commands (
    command_id TEXT PRIMARY KEY, owner_user_id TEXT NOT NULL, session_id TEXT NOT NULL,
    contract_version TEXT NOT NULL, request_hash TEXT NOT NULL, http_status INTEGER NOT NULL,
    response_json TEXT NOT NULL, created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_commands_owner ON workflow_commands(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_workflow_commands_session ON workflow_commands(session_id);
CREATE TABLE IF NOT EXISTS workflow_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, owner_user_id TEXT NOT NULL,
    contract_version TEXT NOT NULL, event_type TEXT NOT NULL, entity_id TEXT NOT NULL DEFAULT '',
    state_version INTEGER NOT NULL DEFAULT 0, command_id TEXT NOT NULL DEFAULT '',
    payload_json TEXT NOT NULL, created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_events_session_cursor ON workflow_events(session_id, id);
CREATE INDEX IF NOT EXISTS idx_workflow_events_owner ON workflow_events(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_workflow_events_command ON workflow_events(command_id);

-- +migrate Dialect postgres
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS lease_owner VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS lease_token VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS fencing_generation BIGINT NOT NULL DEFAULT 0;
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMP NULL;
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS heartbeat_at TIMESTAMP NULL;
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS progress_json JSONB NOT NULL DEFAULT '{}';
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS terminal_code VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE plugin_session_steps ADD COLUMN IF NOT EXISTS result_json JSONB NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS idx_plugin_session_steps_claim ON plugin_session_steps(status, lease_expires_at, id);
CREATE TABLE IF NOT EXISTS workflow_outbox (
    id VARCHAR(36) PRIMARY KEY,
    attempt_id VARCHAR(36) NOT NULL UNIQUE,
    session_id VARCHAR(36) NOT NULL,
    payload_json JSONB NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_outbox_status ON workflow_outbox(status, created_at);
CREATE INDEX IF NOT EXISTS idx_workflow_outbox_session ON workflow_outbox(session_id);

-- +migrate Dialect sqlite
ALTER TABLE plugin_session_steps ADD COLUMN lease_owner TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_session_steps ADD COLUMN lease_token TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_session_steps ADD COLUMN fencing_generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plugin_session_steps ADD COLUMN lease_expires_at DATETIME NULL;
ALTER TABLE plugin_session_steps ADD COLUMN heartbeat_at DATETIME NULL;
ALTER TABLE plugin_session_steps ADD COLUMN progress_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE plugin_session_steps ADD COLUMN terminal_code TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_session_steps ADD COLUMN result_json TEXT NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS idx_plugin_session_steps_claim ON plugin_session_steps(status, lease_expires_at, id);
CREATE TABLE IF NOT EXISTS workflow_outbox (
    id TEXT PRIMARY KEY, attempt_id TEXT NOT NULL UNIQUE, session_id TEXT NOT NULL,
    payload_json TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending',
    created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_outbox_status ON workflow_outbox(status, created_at);
CREATE INDEX IF NOT EXISTS idx_workflow_outbox_session ON workflow_outbox(session_id);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS workflow_input_resources (
    id varchar(36) PRIMARY KEY,
    owner_user_id varchar(255) NOT NULL,
    name varchar(255) NOT NULL,
    mime_type varchar(255) NOT NULL,
    size bigint NOT NULL,
    content_hash varchar(80) NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    content bytea NOT NULL,
    created_at timestamp NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_input_resources_owner_hash
    ON workflow_input_resources(owner_user_id, content_hash);

CREATE TABLE IF NOT EXISTS workflow_input_bindings (
    id varchar(36) PRIMARY KEY,
    workflow_session_id varchar(36) NOT NULL,
    material_id varchar(64) NOT NULL,
    resource_type varchar(32) NOT NULL,
    resource_id varchar(36) NOT NULL,
    resource_revision bigint NOT NULL,
    content_hash varchar(80) NOT NULL,
    validity varchar(16) NOT NULL DEFAULT 'effective',
    created_by_command_id varchar(64) NOT NULL,
    created_at timestamp NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_input_bindings_session
    ON workflow_input_bindings(workflow_session_id);
CREATE INDEX IF NOT EXISTS idx_workflow_input_bindings_resource
    ON workflow_input_bindings(resource_id);

ALTER TABLE plugin_attempt_input_bindings ADD COLUMN source_type varchar(32) NOT NULL DEFAULT 'artifact';
ALTER TABLE plugin_attempt_input_bindings ADD COLUMN source_id varchar(128) NOT NULL DEFAULT '';
ALTER TABLE plugin_attempt_input_bindings ADD COLUMN source_revision varchar(64) NOT NULL DEFAULT '';
ALTER TABLE plugin_attempt_input_bindings ADD COLUMN content_hash varchar(80) NOT NULL DEFAULT '';

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS workflow_input_resources (
    id TEXT PRIMARY KEY,
    owner_user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    mime_type TEXT NOT NULL,
    size INTEGER NOT NULL,
    content_hash TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    content BLOB NOT NULL,
    created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_input_resources_owner_hash
    ON workflow_input_resources(owner_user_id, content_hash);

CREATE TABLE IF NOT EXISTS workflow_input_bindings (
    id TEXT PRIMARY KEY,
    workflow_session_id TEXT NOT NULL,
    material_id TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    resource_revision INTEGER NOT NULL,
    content_hash TEXT NOT NULL,
    validity TEXT NOT NULL DEFAULT 'effective',
    created_by_command_id TEXT NOT NULL,
    created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflow_input_bindings_session
    ON workflow_input_bindings(workflow_session_id);
CREATE INDEX IF NOT EXISTS idx_workflow_input_bindings_resource
    ON workflow_input_bindings(resource_id);

ALTER TABLE plugin_attempt_input_bindings ADD COLUMN source_type TEXT NOT NULL DEFAULT 'artifact';
ALTER TABLE plugin_attempt_input_bindings ADD COLUMN source_id TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_attempt_input_bindings ADD COLUMN source_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_attempt_input_bindings ADD COLUMN content_hash TEXT NOT NULL DEFAULT '';

-- +migrate Dialect postgres
ALTER TABLE plugin_drafts ADD COLUMN IF NOT EXISTS driver_content TEXT NOT NULL DEFAULT '';

-- +migrate Dialect sqlite
ALTER TABLE plugin_drafts ADD COLUMN driver_content TEXT NOT NULL DEFAULT '';

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS user_selected_cloud_models (
    id BIGSERIAL PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    user_name VARCHAR(255) NOT NULL DEFAULT '',
    model_type VARCHAR(64) NOT NULL,
    public_model_key VARCHAR(96) NOT NULL,
    display_name_snapshot VARCHAR(128) NOT NULL,
    catalog_revision_snapshot VARCHAR(128),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL,
    CONSTRAINT uk_user_selected_cloud_models_user_type UNIQUE (user_id, model_type)
);
CREATE INDEX IF NOT EXISTS idx_user_selected_cloud_models_public_key
    ON user_selected_cloud_models (public_model_key);
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS archived_at TIMESTAMP NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS archive_folder_id VARCHAR(36) NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS trash_expires_at TIMESTAMP NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS is_ephemeral BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS ephemeral_expires_at TIMESTAMP NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_type VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_dataset_id VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_document_id VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_display_name VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS pinned_at TIMESTAMP NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS history_order BIGINT NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS unpinned_history_order BIGINT NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS chat_model_mode VARCHAR(16) NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS chat_model_id VARCHAR(128) NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS chat_model_source VARCHAR(16) NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS chat_model_snapshot JSON NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS chat_model_version BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS parent_conversation_id VARCHAR(36) NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS relation_type VARCHAR(16) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_history_id VARCHAR(36) NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_seq INTEGER NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_selected_text TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS source_context JSON NULL;
ALTER TABLE conversations DROP CONSTRAINT IF EXISTS chk_conversations_relation_type;
ALTER TABLE conversations ADD CONSTRAINT chk_conversations_relation_type
    CHECK (relation_type IN ('', 'sidechat', 'fork'));
CREATE TABLE IF NOT EXISTS conversation_archive_folders (
    id VARCHAR(36) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    name VARCHAR(255) NOT NULL,
    normalized_name VARCHAR(255) NOT NULL,
    is_task_conv BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_conversation_archive_folders_user_kind_name
        UNIQUE (user_id, is_task_conv, normalized_name)
);
CREATE INDEX IF NOT EXISTS idx_conversations_user_lifecycle
    ON conversations(create_user_id, deleted_at, archived_at, is_task_conv, updated_at);
CREATE INDEX IF NOT EXISTS idx_conversations_user_archive_folder
    ON conversations(create_user_id, archive_folder_id, archived_at);
CREATE INDEX IF NOT EXISTS idx_conversations_user_ephemeral_history
    ON conversations(create_user_id, is_ephemeral, deleted_at, archived_at, is_task_conv, updated_at);
CREATE INDEX IF NOT EXISTS idx_conversations_user_pinned_history
    ON conversations(create_user_id, pinned_at DESC, updated_at DESC)
    WHERE deleted_at IS NULL AND archived_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_user_source
    ON conversations(create_user_id, source_type, source_document_id, is_ephemeral, updated_at);
CREATE INDEX IF NOT EXISTS idx_conversations_ephemeral_expiry
    ON conversations(is_ephemeral, ephemeral_expires_at)
    WHERE is_ephemeral = TRUE;
CREATE INDEX IF NOT EXISTS idx_conversations_parent_relation
    ON conversations(create_user_id, parent_conversation_id, relation_type, updated_at);
ALTER TABLE plugin_drafts ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMP NULL;
ALTER TABLE plugin_drafts ADD COLUMN IF NOT EXISTS trash_expires_at TIMESTAMP NULL;
ALTER TABLE plugin_drafts ADD COLUMN IF NOT EXISTS published_status_before_trash VARCHAR(16) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_plugin_drafts_user_trash
    ON plugin_drafts(created_by, deleted_at, trash_expires_at);
ALTER TABLE skills ADD COLUMN IF NOT EXISTS trash_expires_at TIMESTAMP NULL;
ALTER TABLE task_center_tasks ADD COLUMN IF NOT EXISTS archived_reason VARCHAR(32) NOT NULL DEFAULT '';
UPDATE conversations SET trash_expires_at = CURRENT_TIMESTAMP + INTERVAL '30 days'
    WHERE deleted_at IS NOT NULL AND trash_expires_at IS NULL;
UPDATE skills SET trash_expires_at = CURRENT_TIMESTAMP + INTERVAL '30 days'
    WHERE deleted_at IS NOT NULL AND trash_expires_at IS NULL;
DROP INDEX IF EXISTS idx_plugin_drafts_user_plugin_id;
CREATE UNIQUE INDEX IF NOT EXISTS idx_plugin_drafts_user_plugin_id
    ON plugin_drafts(created_by, plugin_id)
    WHERE plugin_id != '' AND deleted_at IS NULL;

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS user_selected_cloud_models (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id VARCHAR(255) NOT NULL,
    user_name VARCHAR(255) NOT NULL DEFAULT '',
    model_type VARCHAR(64) NOT NULL,
    public_model_key VARCHAR(96) NOT NULL,
    display_name_snapshot VARCHAR(128) NOT NULL,
    catalog_revision_snapshot VARCHAR(128),
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE (user_id, model_type)
);
CREATE INDEX IF NOT EXISTS idx_user_selected_cloud_models_public_key
    ON user_selected_cloud_models (public_model_key);
ALTER TABLE conversations ADD COLUMN archived_at DATETIME NULL;
ALTER TABLE conversations ADD COLUMN archive_folder_id VARCHAR(36) NULL;
ALTER TABLE conversations ADD COLUMN trash_expires_at DATETIME NULL;
ALTER TABLE conversations ADD COLUMN is_ephemeral NUMERIC NOT NULL DEFAULT FALSE;
ALTER TABLE conversations ADD COLUMN ephemeral_expires_at DATETIME NULL;
ALTER TABLE conversations ADD COLUMN source_type VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN source_dataset_id VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN source_document_id VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN source_display_name VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN pinned_at DATETIME NULL;
ALTER TABLE conversations ADD COLUMN history_order INTEGER NULL;
ALTER TABLE conversations ADD COLUMN unpinned_history_order BIGINT NULL;
ALTER TABLE conversations ADD COLUMN chat_model_mode VARCHAR(16) NULL;
ALTER TABLE conversations ADD COLUMN chat_model_id VARCHAR(64) NULL;
ALTER TABLE conversations ADD COLUMN chat_model_source VARCHAR(16) NULL;
ALTER TABLE conversations ADD COLUMN chat_model_snapshot JSON NULL;
ALTER TABLE conversations ADD COLUMN chat_model_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN parent_conversation_id VARCHAR(36) NULL;
ALTER TABLE conversations ADD COLUMN relation_type VARCHAR(16) NOT NULL DEFAULT ''
    CHECK (relation_type IN ('', 'sidechat', 'fork'));
ALTER TABLE conversations ADD COLUMN source_history_id VARCHAR(36) NULL;
ALTER TABLE conversations ADD COLUMN source_seq INTEGER NULL;
ALTER TABLE conversations ADD COLUMN source_selected_text TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN source_context JSON NULL;
CREATE TABLE IF NOT EXISTS conversation_archive_folders (
    id VARCHAR(36) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    name VARCHAR(255) NOT NULL,
    normalized_name VARCHAR(255) NOT NULL,
    is_task_conv BOOLEAN NOT NULL DEFAULT FALSE,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    CONSTRAINT uk_conversation_archive_folders_user_kind_name
        UNIQUE (user_id, is_task_conv, normalized_name)
);
CREATE INDEX IF NOT EXISTS idx_conversations_user_lifecycle
    ON conversations(create_user_id, deleted_at, archived_at, is_task_conv, updated_at);
CREATE INDEX IF NOT EXISTS idx_conversations_user_archive_folder
    ON conversations(create_user_id, archive_folder_id, archived_at);
CREATE INDEX IF NOT EXISTS idx_conversations_user_ephemeral_history
    ON conversations(create_user_id, is_ephemeral, deleted_at, archived_at, is_task_conv, updated_at);
CREATE INDEX IF NOT EXISTS idx_conversations_user_pinned_history
    ON conversations(create_user_id, pinned_at DESC, updated_at DESC)
    WHERE deleted_at IS NULL AND archived_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_user_source
    ON conversations(create_user_id, source_type, source_document_id, is_ephemeral, updated_at);
CREATE INDEX IF NOT EXISTS idx_conversations_ephemeral_expiry
    ON conversations(is_ephemeral, ephemeral_expires_at)
    WHERE is_ephemeral = TRUE;
CREATE INDEX IF NOT EXISTS idx_conversations_parent_relation
    ON conversations(create_user_id, parent_conversation_id, relation_type, updated_at);
ALTER TABLE plugin_drafts ADD COLUMN deleted_at DATETIME NULL;
ALTER TABLE plugin_drafts ADD COLUMN trash_expires_at DATETIME NULL;
ALTER TABLE plugin_drafts ADD COLUMN published_status_before_trash VARCHAR(16) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_plugin_drafts_user_trash
    ON plugin_drafts(created_by, deleted_at, trash_expires_at);
ALTER TABLE skills ADD COLUMN trash_expires_at DATETIME NULL;
ALTER TABLE task_center_tasks ADD COLUMN archived_reason VARCHAR(32) NOT NULL DEFAULT '';
UPDATE conversations SET trash_expires_at = datetime('now', '+30 days')
    WHERE deleted_at IS NOT NULL AND trash_expires_at IS NULL;
UPDATE skills SET trash_expires_at = datetime('now', '+30 days')
    WHERE deleted_at IS NOT NULL AND trash_expires_at IS NULL;
DROP INDEX IF EXISTS idx_plugin_drafts_user_plugin_id;
CREATE UNIQUE INDEX IF NOT EXISTS idx_plugin_drafts_user_plugin_id
    ON plugin_drafts(created_by, plugin_id)
    WHERE plugin_id != '' AND deleted_at IS NULL;

-- +migrate Dialect postgres
ALTER TABLE public.chat_histories
    ADD COLUMN IF NOT EXISTS algorithm_id VARCHAR(64);
CREATE INDEX IF NOT EXISTS idx_chat_histories_algorithm_create_time
    ON public.chat_histories (algorithm_id, create_time);

-- +migrate Dialect sqlite
ALTER TABLE chat_histories ADD COLUMN algorithm_id varchar(64);
CREATE INDEX IF NOT EXISTS idx_chat_histories_algorithm_create_time
    ON chat_histories (algorithm_id, create_time);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS public.memory_current_entries (
    user_id VARCHAR(255) NOT NULL,
    path VARCHAR(1024) NOT NULL,
    entry_type VARCHAR(16) NOT NULL,
    content BYTEA,
    size BIGINT NOT NULL DEFAULT 0,
    mime VARCHAR(128) NOT NULL DEFAULT '',
    file_type VARCHAR(32) NOT NULL DEFAULT 'unknown',
    "binary" BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    PRIMARY KEY (user_id, path),
    CONSTRAINT chk_memory_current_entry_type CHECK (entry_type IN ('file', 'dir')),
    CONSTRAINT chk_memory_current_entry_content CHECK (
        (entry_type = 'file' AND content IS NOT NULL)
        OR (entry_type = 'dir' AND content IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_memory_current_entries_user_path
    ON public.memory_current_entries (user_id, path);

CREATE TABLE IF NOT EXISTS public.episode_memories (
    row_id BIGSERIAL PRIMARY KEY,
    id VARCHAR(36) NOT NULL,
    user_id VARCHAR(255) NOT NULL,
    conversation_id VARCHAR(255) NOT NULL,
    source_kind VARCHAR(32) NOT NULL,
    episode_type VARCHAR(16) NOT NULL,
    summary TEXT NOT NULL,
    normalized_summary TEXT NOT NULL,
    search_text TEXT NOT NULL,
    tokenizer_version VARCHAR(64) NOT NULL,
    occurred_at_ms BIGINT NOT NULL,
    recorded_at_ms BIGINT NOT NULL,
    hit_count BIGINT NOT NULL DEFAULT 0,
    search_vector TSVECTOR GENERATED ALWAYS AS (
        setweight(to_tsvector('simple', COALESCE(search_text, '')), 'A')
        || setweight(to_tsvector('simple', COALESCE(summary, '')), 'B')
    ) STORED,
    CONSTRAINT uk_episode_memories_user_id UNIQUE (user_id, id),
    CONSTRAINT uk_episode_memories_identity UNIQUE (user_id, conversation_id, normalized_summary),
    CONSTRAINT chk_episode_memories_source_kind CHECK (source_kind IN ('chat_explicit', 'memory_review')),
    CONSTRAINT chk_episode_memories_episode_type CHECK (episode_type IN ('decision', 'progress', 'result', 'blocker', 'event')),
    CONSTRAINT chk_episode_memories_summary CHECK (length(btrim(summary)) BETWEEN 1 AND 200),
    CONSTRAINT chk_episode_memories_search_text CHECK (length(btrim(search_text)) > 0),
    CONSTRAINT chk_episode_memories_tokenizer_version CHECK (length(btrim(tokenizer_version)) > 0),
    CONSTRAINT chk_episode_memories_timestamps CHECK (occurred_at_ms > 0 AND recorded_at_ms > 0),
    CONSTRAINT chk_episode_memories_hit_count CHECK (hit_count >= 0)
);

CREATE INDEX IF NOT EXISTS idx_episode_memories_user_recorded
    ON public.episode_memories (user_id, recorded_at_ms DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_episode_memories_user_conversation_recorded
    ON public.episode_memories (user_id, conversation_id, recorded_at_ms ASC, id ASC);
CREATE INDEX IF NOT EXISTS idx_episode_memories_search_vector
    ON public.episode_memories USING GIN (search_vector);

CREATE TABLE IF NOT EXISTS external_agent_bindings (
    id VARCHAR(36) PRIMARY KEY,
    conversation_id VARCHAR(36) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    host_id VARCHAR(128) NOT NULL DEFAULT 'host-legacy',
    provider_thread_id VARCHAR(128) NOT NULL,
    execution_host_id VARCHAR(128) NOT NULL DEFAULT '',
    managed_by_lazymind BOOLEAN NOT NULL DEFAULT FALSE,
    created_by_user_id VARCHAR(255) NOT NULL,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_external_agent_binding_conversation_provider
    ON external_agent_bindings(conversation_id, provider);
CREATE UNIQUE INDEX IF NOT EXISTS uk_external_agent_binding_thread
    ON external_agent_bindings(provider, host_id, provider_thread_id);

CREATE TABLE IF NOT EXISTS external_agent_sessions (
    id VARCHAR(36) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    host_id VARCHAR(128) NOT NULL DEFAULT 'host-legacy',
    provider_thread_id VARCHAR(128) NOT NULL,
    project_key VARCHAR(128) NOT NULL DEFAULT '',
    project_name VARCHAR(200) NOT NULL DEFAULT '',
    display_name VARCHAR(255) NOT NULL DEFAULT '',
    turn_count INTEGER NOT NULL DEFAULT 0,
    active BOOLEAN NOT NULL DEFAULT TRUE,
    native_updated_at TIMESTAMP,
    last_seen_at TIMESTAMP NOT NULL,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_external_agent_session
    ON external_agent_sessions(owner_user_id, provider, host_id, provider_thread_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_session_catalog
    ON external_agent_sessions(owner_user_id, provider, host_id, active, native_updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_external_agent_session_last_seen ON external_agent_sessions(last_seen_at);

CREATE TABLE IF NOT EXISTS external_agent_runs (
    id VARCHAR(36) PRIMARY KEY,
    request_id VARCHAR(255) NOT NULL,
    conversation_id VARCHAR(36) NOT NULL,
    history_id VARCHAR(36) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    provider_thread_id VARCHAR(128) NOT NULL,
    provider_turn_id VARCHAR(128),
    actor_user_id VARCHAR(255) NOT NULL,
    action VARCHAR(32) NOT NULL DEFAULT 'start',
    status VARCHAR(32) NOT NULL,
    error_message TEXT,
    control_release VARCHAR(32) NOT NULL DEFAULT '',
    control_error TEXT,
	    prompt TEXT NOT NULL DEFAULT '',
	    query TEXT NOT NULL DEFAULT '',
	    sequence INTEGER NOT NULL DEFAULT 0,
	    history_ext JSONB,
	    host_id VARCHAR(128) NOT NULL DEFAULT '',
	    lease_token VARCHAR(64) NOT NULL DEFAULT '',
	    lease_expires_at TIMESTAMP,
	    claimed_at TIMESTAMP,
	    last_heartbeat_at TIMESTAMP,
	    stop_requested BOOLEAN NOT NULL DEFAULT FALSE,
	    claim_count INTEGER NOT NULL DEFAULT 0,
	    next_event_sequence BIGINT NOT NULL DEFAULT 0,
	    completed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_external_agent_run_request UNIQUE (provider, request_id)
);

CREATE INDEX IF NOT EXISTS idx_external_agent_runs_conversation_id ON external_agent_runs (conversation_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_provider_thread_id ON external_agent_runs (provider_thread_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_status ON external_agent_runs (status);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_history_id ON external_agent_runs (history_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_actor_user_id ON external_agent_runs (actor_user_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_claim
    ON external_agent_runs (actor_user_id, provider, status, lease_expires_at, created_at);

CREATE TABLE IF NOT EXISTS external_chat_run_events (
    id VARCHAR(64) PRIMARY KEY,
    run_id VARCHAR(36) NOT NULL,
    sequence BIGINT NOT NULL,
    type VARCHAR(32) NOT NULL,
    text TEXT,
    provider_thread_id VARCHAR(128) NOT NULL DEFAULT '',
    error_message TEXT,
    created_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_external_chat_run_event_sequence UNIQUE (run_id, sequence)
);
CREATE INDEX IF NOT EXISTS idx_external_chat_run_events_run_id ON external_chat_run_events (run_id);

CREATE TABLE IF NOT EXISTS external_chat_hosts (
    actor_user_id VARCHAR(255) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    host_id VARCHAR(128) NOT NULL,
    installed BOOLEAN NOT NULL,
    ready BOOLEAN NOT NULL,
    unavailable_reason VARCHAR(512) NOT NULL DEFAULT '',
    report_version INTEGER NOT NULL DEFAULT 0,
    last_seen TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    PRIMARY KEY (actor_user_id, provider, host_id)
);
CREATE INDEX IF NOT EXISTS idx_external_chat_hosts_last_seen ON external_chat_hosts (last_seen);

CREATE TABLE IF NOT EXISTS external_agent_operations (
    id VARCHAR(36) PRIMARY KEY,
    actor_user_id VARCHAR(255) NOT NULL,
    operation_id VARCHAR(255) NOT NULL,
    kind VARCHAR(64) NOT NULL,
    request_hash VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL,
    result JSONB,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_external_agent_operation UNIQUE
        (actor_user_id, operation_id, kind)
);

ALTER TABLE plugin_transition_commands
    ADD COLUMN IF NOT EXISTS retry_origin VARCHAR(16) NOT NULL DEFAULT 'automatic';

DELETE FROM sub_agent_artifacts
WHERE task_id IN (
    SELECT task.id FROM sub_agent_tasks AS task
    JOIN plugin_session_steps AS attempt ON attempt.task_id = task.id
    JOIN plugin_sessions AS session ON session.id = attempt.session_id
    WHERE task.agent_type = 'workflow_step' AND session.controller_host = 'external-agent'
);
DELETE FROM sub_agent_steps
WHERE task_id IN (
    SELECT task.id FROM sub_agent_tasks AS task
    JOIN plugin_session_steps AS attempt ON attempt.task_id = task.id
    JOIN plugin_sessions AS session ON session.id = attempt.session_id
    WHERE task.agent_type = 'workflow_step' AND session.controller_host = 'external-agent'
);
DELETE FROM sub_agent_tasks
WHERE id IN (
    SELECT attempt.task_id FROM plugin_session_steps AS attempt
    JOIN plugin_sessions AS session ON session.id = attempt.session_id
    WHERE session.controller_host = 'external-agent'
);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS cloud_resource_bindings (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    resource_type VARCHAR(16) NOT NULL,
    cloud_resource_id VARCHAR(128) NOT NULL,
    client_resource_key VARCHAR(128) NOT NULL,
    local_resource_id VARCHAR(128) NOT NULL,
    local_resource_ref VARCHAR(512) NOT NULL DEFAULT '',
    cloud_content_hash VARCHAR(64) NOT NULL,
    installed_local_revision_id VARCHAR(64) NOT NULL,
    installed_local_content_hash VARCHAR(64) NOT NULL,
    cloud_resource_name VARCHAR(255) NOT NULL,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_cloud_binding_resource UNIQUE (cloud_issuer, cloud_account_id, resource_type, cloud_resource_id),
    CONSTRAINT uk_cloud_binding_local UNIQUE (cloud_issuer, cloud_account_id, resource_type, local_resource_id),
    CONSTRAINT chk_cloud_binding_resource_type CHECK (resource_type IN ('skill', 'workflow'))
);

ALTER TABLE user_model_provider_groups
    ADD COLUMN credential_revision BIGINT NOT NULL DEFAULT 0 CHECK (credential_revision >= 0);

CREATE TABLE IF NOT EXISTS cloud_credential_vault_accounts (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    vault_id VARCHAR(36) NOT NULL,
    vault_member_id VARCHAR(36) NOT NULL,
    client_member_key VARCHAR(128) NOT NULL,
    signing_key_version INTEGER NOT NULL CHECK (signing_key_version > 0),
    key_shard_id INTEGER NOT NULL CHECK (key_shard_id BETWEEN 0 AND 63),
    active_key_id VARCHAR(128) NOT NULL,
    backup_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    vault_etag VARCHAR(64) NOT NULL DEFAULT '',
    record_count BIGINT NOT NULL DEFAULT 0 CHECK (record_count >= 0),
    last_backup_at TIMESTAMP,
    last_succeeded_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_credential_vault_account UNIQUE (cloud_issuer, cloud_account_id)
);

CREATE TABLE IF NOT EXISTS cloud_credential_bindings (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    vault_id VARCHAR(36) NOT NULL,
    cloud_record_id VARCHAR(36) NOT NULL,
    local_provider_group_id VARCHAR(64) NOT NULL,
    last_cloud_revision BIGINT NOT NULL DEFAULT 0 CHECK (last_cloud_revision >= 0),
    last_local_credential_revision BIGINT NOT NULL DEFAULT 0 CHECK (last_local_credential_revision >= 0),
    last_etag VARCHAR(64) NOT NULL DEFAULT '',
    backup_state VARCHAR(16) NOT NULL CHECK (backup_state IN ('pending','running','failed','conflict','succeeded')),
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_credential_binding_record UNIQUE (cloud_issuer, cloud_account_id, vault_id, cloud_record_id),
    CONSTRAINT uk_credential_binding_local UNIQUE (cloud_issuer, cloud_account_id, local_provider_group_id)
);

CREATE TABLE IF NOT EXISTS credential_backup_outbox (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    local_provider_group_id VARCHAR(64) NOT NULL,
    local_credential_revision BIGINT NOT NULL CHECK (local_credential_revision > 0),
    operation VARCHAR(16) NOT NULL CHECK (operation IN ('upsert','delete')),
    backup_state VARCHAR(16) NOT NULL CHECK (backup_state IN ('pending','running','failed','conflict')),
    attempt_count INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_attempt_at TIMESTAMP NOT NULL,
    last_error_code INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_credential_outbox_local UNIQUE (cloud_issuer, cloud_account_id, local_provider_group_id)
);
CREATE INDEX IF NOT EXISTS idx_credential_backup_outbox_due
    ON credential_backup_outbox (backup_state, next_attempt_at, updated_at);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS cloud_resource_bindings (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    resource_type VARCHAR(16) NOT NULL CHECK (resource_type IN ('skill', 'workflow')),
    cloud_resource_id VARCHAR(128) NOT NULL,
    client_resource_key VARCHAR(128) NOT NULL,
    local_resource_id VARCHAR(128) NOT NULL,
    local_resource_ref VARCHAR(512) NOT NULL DEFAULT '',
    cloud_content_hash VARCHAR(64) NOT NULL,
    installed_local_revision_id VARCHAR(64) NOT NULL,
    installed_local_content_hash VARCHAR(64) NOT NULL,
    cloud_resource_name VARCHAR(255) NOT NULL,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE (cloud_issuer, cloud_account_id, resource_type, cloud_resource_id),
    UNIQUE (cloud_issuer, cloud_account_id, resource_type, local_resource_id)
);

ALTER TABLE user_model_provider_groups
    ADD COLUMN credential_revision INTEGER NOT NULL DEFAULT 0 CHECK (credential_revision >= 0);

CREATE TABLE IF NOT EXISTS cloud_credential_vault_accounts (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    vault_id VARCHAR(36) NOT NULL,
    vault_member_id VARCHAR(36) NOT NULL,
    client_member_key VARCHAR(128) NOT NULL,
    signing_key_version INTEGER NOT NULL CHECK (signing_key_version > 0),
    key_shard_id INTEGER NOT NULL CHECK (key_shard_id BETWEEN 0 AND 63),
    active_key_id VARCHAR(128) NOT NULL,
    backup_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    vault_etag VARCHAR(64) NOT NULL DEFAULT '',
    record_count INTEGER NOT NULL DEFAULT 0 CHECK (record_count >= 0),
    last_backup_at DATETIME,
    last_succeeded_at DATETIME,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE (cloud_issuer, cloud_account_id)
);

CREATE TABLE IF NOT EXISTS cloud_credential_bindings (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    vault_id VARCHAR(36) NOT NULL,
    cloud_record_id VARCHAR(36) NOT NULL,
    local_provider_group_id VARCHAR(64) NOT NULL,
    last_cloud_revision INTEGER NOT NULL DEFAULT 0 CHECK (last_cloud_revision >= 0),
    last_local_credential_revision INTEGER NOT NULL DEFAULT 0 CHECK (last_local_credential_revision >= 0),
    last_etag VARCHAR(64) NOT NULL DEFAULT '',
    backup_state VARCHAR(16) NOT NULL CHECK (backup_state IN ('pending','running','failed','conflict','succeeded')),
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE (cloud_issuer, cloud_account_id, vault_id, cloud_record_id),
    UNIQUE (cloud_issuer, cloud_account_id, local_provider_group_id)
);

CREATE TABLE IF NOT EXISTS credential_backup_outbox (
    id VARCHAR(36) PRIMARY KEY,
    cloud_issuer VARCHAR(512) NOT NULL,
    cloud_account_id VARCHAR(255) NOT NULL,
    local_provider_group_id VARCHAR(64) NOT NULL,
    local_credential_revision INTEGER NOT NULL CHECK (local_credential_revision > 0),
    operation VARCHAR(16) NOT NULL CHECK (operation IN ('upsert','delete')),
    backup_state VARCHAR(16) NOT NULL CHECK (backup_state IN ('pending','running','failed','conflict')),
    attempt_count INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_attempt_at DATETIME NOT NULL,
    last_error_code INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE (cloud_issuer, cloud_account_id, local_provider_group_id)
);
CREATE INDEX IF NOT EXISTS idx_credential_backup_outbox_due
    ON credential_backup_outbox (backup_state, next_attempt_at, updated_at);
-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS writer_download_conversions (
    id VARCHAR(36) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    source_hash VARCHAR(64) NOT NULL,
    target_format VARCHAR(16) NOT NULL,
    filename VARCHAR(255) NOT NULL,
    mime_type VARCHAR(128) NOT NULL,
    storage_path VARCHAR(1024) NOT NULL,
    size BIGINT NOT NULL,
    content_hash VARCHAR(64) NOT NULL,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_writer_download_conversion UNIQUE (user_id, source_hash, target_format)
);
CREATE INDEX IF NOT EXISTS idx_writer_download_conversions_user_updated
    ON writer_download_conversions(user_id, updated_at);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS writer_download_conversions (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    source_hash TEXT NOT NULL,
    target_format TEXT NOT NULL,
    filename TEXT NOT NULL,
    mime_type TEXT NOT NULL,
    storage_path TEXT NOT NULL,
    size INTEGER NOT NULL,
    content_hash TEXT NOT NULL,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE(user_id, source_hash, target_format)
);
CREATE INDEX IF NOT EXISTS idx_writer_download_conversions_user_updated
    ON writer_download_conversions(user_id, updated_at);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS agent_invocations (
    id VARCHAR(80) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    client_name VARCHAR(128) NOT NULL DEFAULT '',
    client_version VARCHAR(128) NOT NULL DEFAULT '',
    connector_name VARCHAR(128) NOT NULL DEFAULT '',
    connector_version VARCHAR(64) NOT NULL DEFAULT '',
    connector_instance_id VARCHAR(80) NOT NULL DEFAULT '',
    protocol_version VARCHAR(64) NOT NULL DEFAULT '',
    transport VARCHAR(32) NOT NULL DEFAULT 'stdio',
    tool_name VARCHAR(128) NOT NULL,
    read_only BOOLEAN NOT NULL DEFAULT FALSE,
    status VARCHAR(32) NOT NULL,
    request_hash VARCHAR(64) NOT NULL,
    request_summary JSONB NOT NULL DEFAULT '{}',
    result_summary JSONB NOT NULL DEFAULT '{}',
    error_code VARCHAR(128) NOT NULL DEFAULT '',
    retryable BOOLEAN NOT NULL DEFAULT FALSE,
    workflow_id VARCHAR(255) NOT NULL DEFAULT '',
    session_id VARCHAR(80) NOT NULL DEFAULT '',
    step_id VARCHAR(128) NOT NULL DEFAULT '',
    attempt_id VARCHAR(80) NOT NULL DEFAULT '',
    resource_id VARCHAR(128) NOT NULL DEFAULT '',
    artifact_id VARCHAR(80) NOT NULL DEFAULT '',
    command_id VARCHAR(128) NOT NULL DEFAULT '',
    external_ref VARCHAR(255) NOT NULL DEFAULT '',
    started_at TIMESTAMP NOT NULL,
    finished_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_owner_started ON agent_invocations(owner_user_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_client_name ON agent_invocations(client_name);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_connector_instance_id ON agent_invocations(connector_instance_id);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_tool_name ON agent_invocations(tool_name);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_status ON agent_invocations(status);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_workflow_id ON agent_invocations(workflow_id);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_session_id ON agent_invocations(session_id);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_attempt_id ON agent_invocations(attempt_id);
CREATE INDEX IF NOT EXISTS idx_chat_histories_conversation_seq
    ON chat_histories (conversation_id, seq DESC);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS agent_invocations (
    id VARCHAR(80) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    client_name VARCHAR(128) NOT NULL DEFAULT '',
    client_version VARCHAR(128) NOT NULL DEFAULT '',
    connector_name VARCHAR(128) NOT NULL DEFAULT '',
    connector_version VARCHAR(64) NOT NULL DEFAULT '',
    connector_instance_id VARCHAR(80) NOT NULL DEFAULT '',
    protocol_version VARCHAR(64) NOT NULL DEFAULT '',
    transport VARCHAR(32) NOT NULL DEFAULT 'stdio',
    tool_name VARCHAR(128) NOT NULL,
    read_only BOOLEAN NOT NULL DEFAULT FALSE,
    status VARCHAR(32) NOT NULL,
    request_hash VARCHAR(64) NOT NULL,
    request_summary TEXT NOT NULL DEFAULT '{}',
    result_summary TEXT NOT NULL DEFAULT '{}',
    error_code VARCHAR(128) NOT NULL DEFAULT '',
    retryable BOOLEAN NOT NULL DEFAULT FALSE,
    workflow_id VARCHAR(255) NOT NULL DEFAULT '',
    session_id VARCHAR(80) NOT NULL DEFAULT '',
    step_id VARCHAR(128) NOT NULL DEFAULT '',
    attempt_id VARCHAR(80) NOT NULL DEFAULT '',
    resource_id VARCHAR(128) NOT NULL DEFAULT '',
    artifact_id VARCHAR(80) NOT NULL DEFAULT '',
    command_id VARCHAR(128) NOT NULL DEFAULT '',
    external_ref VARCHAR(255) NOT NULL DEFAULT '',
    started_at DATETIME NOT NULL,
    finished_at DATETIME,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_owner_started ON agent_invocations(owner_user_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_client_name ON agent_invocations(client_name);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_connector_instance_id ON agent_invocations(connector_instance_id);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_tool_name ON agent_invocations(tool_name);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_status ON agent_invocations(status);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_workflow_id ON agent_invocations(workflow_id);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_session_id ON agent_invocations(session_id);
CREATE INDEX IF NOT EXISTS idx_agent_invocations_attempt_id ON agent_invocations(attempt_id);
CREATE INDEX IF NOT EXISTS idx_chat_histories_conversation_seq
    ON chat_histories (conversation_id, seq DESC);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS memory_current_entries (
    user_id varchar(255) NOT NULL,
    path varchar(1024) NOT NULL,
    entry_type varchar(16) NOT NULL,
    content BLOB,
    size integer NOT NULL DEFAULT 0,
    mime varchar(128) NOT NULL DEFAULT '',
    file_type varchar(32) NOT NULL DEFAULT 'unknown',
    "binary" boolean NOT NULL DEFAULT false,
    created_at datetime NOT NULL,
    updated_at datetime NOT NULL,
    PRIMARY KEY (user_id, path),
    CONSTRAINT chk_memory_current_entry_type CHECK (entry_type IN ('file', 'dir')),
    CONSTRAINT chk_memory_current_entry_content CHECK (
        (entry_type = 'file' AND content IS NOT NULL)
        OR (entry_type = 'dir' AND content IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_memory_current_entries_user_path
    ON memory_current_entries (user_id, path);

CREATE TABLE IF NOT EXISTS episode_memories (
    row_id INTEGER PRIMARY KEY AUTOINCREMENT,
    id varchar(36) NOT NULL,
    user_id varchar(255) NOT NULL,
    conversation_id varchar(255) NOT NULL,
    source_kind varchar(32) NOT NULL,
    episode_type varchar(16) NOT NULL,
    summary text NOT NULL,
    normalized_summary text NOT NULL,
    search_text text NOT NULL,
    tokenizer_version varchar(64) NOT NULL,
    occurred_at_ms integer NOT NULL,
    recorded_at_ms integer NOT NULL,
    hit_count integer NOT NULL DEFAULT 0,
    CONSTRAINT uk_episode_memories_user_id UNIQUE (user_id, id),
    CONSTRAINT uk_episode_memories_identity UNIQUE (user_id, conversation_id, normalized_summary),
    CONSTRAINT chk_episode_memories_source_kind CHECK (source_kind IN ('chat_explicit', 'memory_review')),
    CONSTRAINT chk_episode_memories_episode_type CHECK (episode_type IN ('decision', 'progress', 'result', 'blocker', 'event')),
    CONSTRAINT chk_episode_memories_summary CHECK (length(trim(summary)) BETWEEN 1 AND 200),
    CONSTRAINT chk_episode_memories_search_text CHECK (length(trim(search_text)) > 0),
    CONSTRAINT chk_episode_memories_tokenizer_version CHECK (length(trim(tokenizer_version)) > 0),
    CONSTRAINT chk_episode_memories_timestamps CHECK (occurred_at_ms > 0 AND recorded_at_ms > 0),
    CONSTRAINT chk_episode_memories_hit_count CHECK (hit_count >= 0)
);

CREATE INDEX IF NOT EXISTS idx_episode_memories_user_recorded
    ON episode_memories (user_id, recorded_at_ms DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_episode_memories_user_conversation_recorded
    ON episode_memories (user_id, conversation_id, recorded_at_ms ASC, id ASC);

CREATE TABLE IF NOT EXISTS external_agent_bindings (
    id VARCHAR(36) PRIMARY KEY,
    conversation_id VARCHAR(36) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    host_id VARCHAR(128) NOT NULL,
    provider_thread_id VARCHAR(128) NOT NULL,
    execution_host_id VARCHAR(128) NOT NULL DEFAULT '',
    managed_by_lazymind BOOLEAN NOT NULL DEFAULT FALSE,
    created_by_user_id VARCHAR(255) NOT NULL,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    CONSTRAINT uk_external_agent_binding_conversation_provider UNIQUE (conversation_id, provider),
    CONSTRAINT uk_external_agent_binding_thread UNIQUE (provider, host_id, provider_thread_id)
);

CREATE TABLE IF NOT EXISTS external_agent_sessions (
    id VARCHAR(36) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    host_id VARCHAR(128) NOT NULL,
    provider_thread_id VARCHAR(128) NOT NULL,
    project_key VARCHAR(128) NOT NULL DEFAULT '',
    project_name VARCHAR(200) NOT NULL DEFAULT '',
    display_name VARCHAR(255) NOT NULL DEFAULT '',
    turn_count INTEGER NOT NULL DEFAULT 0,
    active BOOLEAN NOT NULL DEFAULT TRUE,
    native_updated_at DATETIME,
    last_seen_at DATETIME NOT NULL,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    CONSTRAINT uk_external_agent_session UNIQUE (owner_user_id, provider, host_id, provider_thread_id)
);
CREATE INDEX IF NOT EXISTS idx_external_agent_session_catalog
    ON external_agent_sessions(owner_user_id, provider, host_id, active, native_updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_external_agent_session_last_seen ON external_agent_sessions(last_seen_at);

CREATE TABLE IF NOT EXISTS external_agent_runs (
    id VARCHAR(36) PRIMARY KEY,
    request_id VARCHAR(255) NOT NULL,
    conversation_id VARCHAR(36) NOT NULL,
    history_id VARCHAR(36) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    provider_thread_id VARCHAR(128) NOT NULL,
    provider_turn_id VARCHAR(128),
    actor_user_id VARCHAR(255) NOT NULL,
    action VARCHAR(32) NOT NULL DEFAULT 'start',
    status VARCHAR(32) NOT NULL,
    error_message TEXT,
    control_release VARCHAR(32) NOT NULL DEFAULT '',
    control_error TEXT,
	    prompt TEXT NOT NULL DEFAULT '',
	    query TEXT NOT NULL DEFAULT '',
	    sequence INTEGER NOT NULL DEFAULT 0,
	    history_ext TEXT,
	    host_id VARCHAR(128) NOT NULL DEFAULT '',
	    lease_token VARCHAR(64) NOT NULL DEFAULT '',
	    lease_expires_at DATETIME,
	    claimed_at DATETIME,
	    last_heartbeat_at DATETIME,
	    stop_requested BOOLEAN NOT NULL DEFAULT FALSE,
	    claim_count INTEGER NOT NULL DEFAULT 0,
	    next_event_sequence INTEGER NOT NULL DEFAULT 0,
	    completed_at DATETIME,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_external_agent_run_request UNIQUE (provider, request_id)
);

CREATE INDEX IF NOT EXISTS idx_external_agent_runs_conversation_id ON external_agent_runs (conversation_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_provider_thread_id ON external_agent_runs (provider_thread_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_status ON external_agent_runs (status);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_history_id ON external_agent_runs (history_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_actor_user_id ON external_agent_runs (actor_user_id);
CREATE INDEX IF NOT EXISTS idx_external_agent_runs_claim
    ON external_agent_runs (actor_user_id, provider, status, lease_expires_at, created_at);

CREATE TABLE IF NOT EXISTS external_chat_run_events (
    id VARCHAR(64) PRIMARY KEY,
    run_id VARCHAR(36) NOT NULL,
    sequence INTEGER NOT NULL,
    type VARCHAR(32) NOT NULL,
    text TEXT,
    provider_thread_id VARCHAR(128) NOT NULL DEFAULT '',
    error_message TEXT,
    created_at DATETIME NOT NULL,
    CONSTRAINT uk_external_chat_run_event_sequence UNIQUE (run_id, sequence)
);
CREATE INDEX IF NOT EXISTS idx_external_chat_run_events_run_id ON external_chat_run_events (run_id);

CREATE TABLE IF NOT EXISTS external_chat_hosts (
    actor_user_id VARCHAR(255) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    host_id VARCHAR(128) NOT NULL,
    installed BOOLEAN NOT NULL,
    ready BOOLEAN NOT NULL,
    unavailable_reason VARCHAR(512) NOT NULL DEFAULT '',
    report_version INTEGER NOT NULL DEFAULT 0,
    last_seen DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    PRIMARY KEY (actor_user_id, provider, host_id)
);
CREATE INDEX IF NOT EXISTS idx_external_chat_hosts_last_seen ON external_chat_hosts (last_seen);

CREATE TABLE IF NOT EXISTS external_agent_operations (
    id VARCHAR(36) PRIMARY KEY,
    actor_user_id VARCHAR(255) NOT NULL,
    operation_id VARCHAR(255) NOT NULL,
    kind VARCHAR(64) NOT NULL,
    request_hash VARCHAR(64) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL,
    result TEXT,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    CONSTRAINT uk_external_agent_operation UNIQUE
        (actor_user_id, operation_id, kind)
);

ALTER TABLE plugin_transition_commands
    ADD COLUMN retry_origin VARCHAR(16) NOT NULL DEFAULT 'automatic';

DELETE FROM sub_agent_artifacts
WHERE task_id IN (
    SELECT task.id FROM sub_agent_tasks AS task
    JOIN plugin_session_steps AS attempt ON attempt.task_id = task.id
    JOIN plugin_sessions AS session ON session.id = attempt.session_id
    WHERE task.agent_type = 'workflow_step' AND session.controller_host = 'external-agent'
);
DELETE FROM sub_agent_steps
WHERE task_id IN (
    SELECT task.id FROM sub_agent_tasks AS task
    JOIN plugin_session_steps AS attempt ON attempt.task_id = task.id
    JOIN plugin_sessions AS session ON session.id = attempt.session_id
    WHERE task.agent_type = 'workflow_step' AND session.controller_host = 'external-agent'
);
DELETE FROM sub_agent_tasks
WHERE id IN (
    SELECT attempt.task_id FROM plugin_session_steps AS attempt
    JOIN plugin_sessions AS session ON session.id = attempt.session_id
    WHERE session.controller_host = 'external-agent'
);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS public.knowledge_market_items (
    id VARCHAR(64) PRIMARY KEY,
    category VARCHAR(32) NOT NULL,
    name VARCHAR(255) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    icon TEXT NOT NULL DEFAULT '',
    domain VARCHAR(64) NOT NULL DEFAULT '',
    tags JSONB NOT NULL DEFAULT '[]'::jsonb,
    version VARCHAR(32) NOT NULL DEFAULT '',
    version_date VARCHAR(10) NOT NULL DEFAULT '',
    version_note TEXT NOT NULL DEFAULT '',
    package_url TEXT NOT NULL DEFAULT '',
    package_revision VARCHAR(64) NOT NULL DEFAULT '',
    online_access_url VARCHAR(1024) NOT NULL DEFAULT '',
    data_source TEXT NOT NULL DEFAULT '',
    source_adapter VARCHAR(64) NOT NULL DEFAULT '',
    source_options JSONB NOT NULL DEFAULT '{}'::jsonb,
    sample_questions JSONB NOT NULL DEFAULT '[]'::jsonb,
    status VARCHAR(32) NOT NULL DEFAULT 'published',
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITHOUT TIME ZONE NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_knowledge_market_items_category_status
    ON public.knowledge_market_items(status, category, sort_order);

CREATE TABLE IF NOT EXISTS public.knowledge_market_installs (
    market_item_id VARCHAR(64) NOT NULL,
    user_id VARCHAR(255) NOT NULL,
    installed_version VARCHAR(32) NOT NULL DEFAULT '',
    dataset_id VARCHAR(64) NOT NULL DEFAULT '',
    install_state VARCHAR(32) NOT NULL DEFAULT 'pending',
    installed_at TIMESTAMP WITHOUT TIME ZONE NULL,
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITHOUT TIME ZONE NOT NULL,
    PRIMARY KEY (market_item_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_knowledge_market_installs_user
    ON public.knowledge_market_installs(user_id, market_item_id);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS `knowledge_market_items` (
    `id` varchar(64),
    `category` varchar(32) NOT NULL,
    `name` varchar(255) NOT NULL,
    `description` text NOT NULL DEFAULT "",
    `icon` text NOT NULL DEFAULT "",
    `domain` varchar(64) NOT NULL DEFAULT "",
    `tags` json NOT NULL DEFAULT '[]',
    `version` varchar(32) NOT NULL DEFAULT "",
    `version_date` varchar(10) NOT NULL DEFAULT "",
    `version_note` text NOT NULL DEFAULT "",
    `package_url` text NOT NULL DEFAULT "",
    `package_revision` varchar(64) NOT NULL DEFAULT "",
    `online_access_url` varchar(1024) NOT NULL DEFAULT "",
    `data_source` text NOT NULL DEFAULT "",
    `source_adapter` varchar(64) NOT NULL DEFAULT "",
    `source_options` json NOT NULL DEFAULT '{}',
    `sample_questions` json NOT NULL DEFAULT '[]',
    `status` varchar(32) NOT NULL DEFAULT "published",
    `sort_order` integer NOT NULL DEFAULT 0,
    `created_at` datetime NOT NULL,
    `updated_at` datetime NOT NULL,
    PRIMARY KEY (`id`)
);

CREATE INDEX IF NOT EXISTS `idx_knowledge_market_items_category_status`
    ON `knowledge_market_items`(`status`, `category`, `sort_order`);

CREATE TABLE IF NOT EXISTS `knowledge_market_installs` (
    `market_item_id` varchar(64) NOT NULL,
    `user_id` varchar(255) NOT NULL,
    `installed_version` varchar(32) NOT NULL DEFAULT "",
    `dataset_id` varchar(64) NOT NULL DEFAULT "",
    `install_state` varchar(32) NOT NULL DEFAULT "pending",
    `installed_at` datetime NULL,
    `config` json NOT NULL DEFAULT '{}',
    `created_at` datetime NOT NULL,
    `updated_at` datetime NOT NULL,
    PRIMARY KEY (`market_item_id`, `user_id`)
);

CREATE INDEX IF NOT EXISTS `idx_knowledge_market_installs_user`
    ON `knowledge_market_installs`(`user_id`, `market_item_id`);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS public.skill_distribution_artifacts (archive_sha256 VARCHAR(64) PRIMARY KEY,builtin_skill_uid VARCHAR(64) NOT NULL,version VARCHAR(64) NOT NULL,tree_sha256 VARCHAR(64) NOT NULL,created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL);
CREATE INDEX IF NOT EXISTS idx_skill_distribution_artifacts_uid_version ON public.skill_distribution_artifacts(builtin_skill_uid, version);
CREATE TABLE IF NOT EXISTS public.skill_distribution_entries (archive_sha256 VARCHAR(64) NOT NULL,path VARCHAR(1024) NOT NULL,entry_type VARCHAR(16) NOT NULL,blob_hash VARCHAR(64),size BIGINT NOT NULL DEFAULT 0,mime VARCHAR(128) NOT NULL DEFAULT '',file_type VARCHAR(32) NOT NULL DEFAULT 'unknown',"binary" BOOLEAN NOT NULL DEFAULT FALSE,mode INTEGER NOT NULL DEFAULT 420,PRIMARY KEY (archive_sha256, path));
CREATE INDEX IF NOT EXISTS idx_skill_distribution_entries_blob ON public.skill_distribution_entries(blob_hash);
CREATE TABLE IF NOT EXISTS public.skill_distribution_bindings (skill_id VARCHAR(36) PRIMARY KEY,builtin_skill_uid VARCHAR(64) NOT NULL,current_archive_sha256 VARCHAR(64) NOT NULL,pending_archive_sha256 VARCHAR(64) NOT NULL DEFAULT '',conflicts JSONB NOT NULL DEFAULT '[]'::jsonb,created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL,updated_at TIMESTAMP WITHOUT TIME ZONE NOT NULL);
CREATE INDEX IF NOT EXISTS idx_skill_distribution_bindings_uid ON public.skill_distribution_bindings(builtin_skill_uid);
CREATE TABLE IF NOT EXISTS public.skill_revision_distributions (revision_id VARCHAR(36) PRIMARY KEY,archive_sha256 VARCHAR(64) NOT NULL,created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL);
CREATE INDEX IF NOT EXISTS idx_skill_revision_distributions_archive ON public.skill_revision_distributions(archive_sha256);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS `skill_distribution_artifacts` (`archive_sha256` varchar(64),`builtin_skill_uid` varchar(64) NOT NULL,`version` varchar(64) NOT NULL,`tree_sha256` varchar(64) NOT NULL,`created_at` datetime NOT NULL,PRIMARY KEY (`archive_sha256`));
CREATE INDEX IF NOT EXISTS `idx_skill_distribution_artifacts_uid_version` ON `skill_distribution_artifacts`(`builtin_skill_uid`,`version`);
CREATE TABLE IF NOT EXISTS `skill_distribution_entries` (`archive_sha256` varchar(64) NOT NULL,`path` varchar(1024) NOT NULL,`entry_type` varchar(16) NOT NULL,`blob_hash` varchar(64),`size` integer NOT NULL DEFAULT 0,`mime` varchar(128) NOT NULL DEFAULT "",`file_type` varchar(32) NOT NULL DEFAULT "unknown",`binary` numeric NOT NULL DEFAULT false,`mode` integer NOT NULL DEFAULT 420,PRIMARY KEY (`archive_sha256`,`path`));
CREATE INDEX IF NOT EXISTS `idx_skill_distribution_entries_blob` ON `skill_distribution_entries`(`blob_hash`);
CREATE TABLE IF NOT EXISTS `skill_distribution_bindings` (`skill_id` varchar(36),`builtin_skill_uid` varchar(64) NOT NULL,`current_archive_sha256` varchar(64) NOT NULL,`pending_archive_sha256` varchar(64) NOT NULL DEFAULT "",`conflicts` json NOT NULL DEFAULT '[]',`created_at` datetime NOT NULL,`updated_at` datetime NOT NULL,PRIMARY KEY (`skill_id`));
CREATE INDEX IF NOT EXISTS `idx_skill_distribution_bindings_uid` ON `skill_distribution_bindings`(`builtin_skill_uid`);
CREATE TABLE IF NOT EXISTS `skill_revision_distributions` (`revision_id` varchar(36),`archive_sha256` varchar(64) NOT NULL,`created_at` datetime NOT NULL,PRIMARY KEY (`revision_id`));
CREATE INDEX IF NOT EXISTS `idx_skill_revision_distributions_archive` ON `skill_revision_distributions`(`archive_sha256`);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS public.dataset_user_states (
    id VARCHAR(64) PRIMARY KEY,
    dataset_id VARCHAR(255) NOT NULL,
    usage_count BIGINT NOT NULL DEFAULT 0,
    last_used_at TIMESTAMP WITH TIME ZONE,
    create_user_id VARCHAR(255) NOT NULL,
    create_user_name VARCHAR(255) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL,
    deleted_at TIMESTAMP WITH TIME ZONE
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_dataset_user_states_user_dataset
    ON public.dataset_user_states (create_user_id, dataset_id);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS dataset_user_states (
    id varchar(64) PRIMARY KEY,
    dataset_id varchar(255) NOT NULL,
    usage_count bigint NOT NULL DEFAULT 0,
    last_used_at datetime,
    create_user_id varchar(255) NOT NULL,
    create_user_name varchar(255) NOT NULL DEFAULT '',
    created_at datetime NOT NULL,
    updated_at datetime NOT NULL,
    deleted_at datetime
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_dataset_user_states_user_dataset
    ON dataset_user_states (create_user_id, dataset_id);

-- +migrate Dialect postgres
ALTER TABLE public.task_center_tasks DROP CONSTRAINT IF EXISTS chk_tct_task_type;
UPDATE public.task_center_tasks SET task_type = 'workflow_run' WHERE task_type = 'plugin_run';
ALTER TABLE public.task_center_tasks
    ADD CONSTRAINT chk_tct_task_type
    CHECK (task_type IN ('workflow_run', 'background_chat', 'scheduled'));

INSERT INTO public.task_center_tasks (
    id, user_id, conversation_id, plugin_session_id, task_type, title,
    status, progress_json, created_at, updated_at, finished_at,
    archived_at, archived_reason
)
SELECT
    'tc_' || substr(replace(ps.id, '-', ''), 1, 32),
    COALESCE(NULLIF(ps.create_user_id, ''), c.create_user_id),
    ps.conversation_id,
    ps.id,
    'workflow_run',
    COALESCE(NULLIF(c.display_name, ''), NULLIF(ps.plugin_id, ''), 'Workflow task'),
    CASE ps.status
        WHEN 'active' THEN 'running'
        WHEN 'waiting' THEN 'waiting'
        WHEN 'completed' THEN 'succeeded'
        WHEN 'failed' THEN 'failed'
        WHEN 'stopped' THEN 'canceled'
        ELSE 'pending'
    END,
    '{}',
    ps.created_at,
    ps.updated_at,
    CASE WHEN ps.status IN ('completed', 'failed', 'stopped') THEN ps.updated_at ELSE NULL END,
    CASE
        WHEN c.id IS NULL THEN ps.updated_at
        ELSE COALESCE(c.deleted_at, c.archived_at)
    END,
    CASE
        WHEN c.id IS NULL THEN 'conversation_purged'
        WHEN c.deleted_at IS NOT NULL THEN 'conversation_trash'
        WHEN c.archived_at IS NOT NULL THEN 'conversation_archive'
        ELSE ''
    END
FROM public.plugin_sessions AS ps
LEFT JOIN public.conversations AS c ON c.id = ps.conversation_id
WHERE COALESCE(NULLIF(ps.create_user_id, ''), c.create_user_id) IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM public.task_center_tasks AS existing
      WHERE existing.plugin_session_id = ps.id
  )
ON CONFLICT (id) DO NOTHING;

-- +migrate Dialect sqlite
UPDATE task_center_tasks SET task_type = 'workflow_run' WHERE task_type = 'plugin_run';

INSERT INTO task_center_tasks (
    id, user_id, conversation_id, plugin_session_id, task_type, title,
    status, progress_json, created_at, updated_at, finished_at,
    archived_at, archived_reason
)
SELECT
    'tc_' || substr(replace(ps.id, '-', ''), 1, 32),
    COALESCE(NULLIF(ps.create_user_id, ''), c.create_user_id),
    ps.conversation_id,
    ps.id,
    'workflow_run',
    COALESCE(NULLIF(c.display_name, ''), NULLIF(ps.plugin_id, ''), 'Workflow task'),
    CASE ps.status
        WHEN 'active' THEN 'running'
        WHEN 'waiting' THEN 'waiting'
        WHEN 'completed' THEN 'succeeded'
        WHEN 'failed' THEN 'failed'
        WHEN 'stopped' THEN 'canceled'
        ELSE 'pending'
    END,
    '{}',
    ps.created_at,
    ps.updated_at,
    CASE WHEN ps.status IN ('completed', 'failed', 'stopped') THEN ps.updated_at ELSE NULL END,
    CASE
        WHEN c.id IS NULL THEN ps.updated_at
        ELSE COALESCE(c.deleted_at, c.archived_at)
    END,
    CASE
        WHEN c.id IS NULL THEN 'conversation_purged'
        WHEN c.deleted_at IS NOT NULL THEN 'conversation_trash'
        WHEN c.archived_at IS NOT NULL THEN 'conversation_archive'
        ELSE ''
    END
FROM plugin_sessions AS ps
LEFT JOIN conversations AS c ON c.id = ps.conversation_id
WHERE COALESCE(NULLIF(ps.create_user_id, ''), c.create_user_id) IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM task_center_tasks AS existing
      WHERE existing.plugin_session_id = ps.id
  )
ON CONFLICT (id) DO NOTHING;

-- +migrate Dialect postgres
ALTER TABLE public.default_models
    ADD COLUMN IF NOT EXISTS free_auto_select_priority INTEGER NOT NULL DEFAULT 0;
ALTER TABLE public.default_models
    ADD COLUMN IF NOT EXISTS free_auto_select_base_urls TEXT NOT NULL DEFAULT '';
ALTER TABLE public.user_model_provider_group_models
    ADD COLUMN IF NOT EXISTS free_auto_select_priority INTEGER NOT NULL DEFAULT 0;
ALTER TABLE public.user_model_provider_group_models
    ADD COLUMN IF NOT EXISTS free_auto_select_base_urls TEXT NOT NULL DEFAULT '';

-- +migrate Dialect sqlite
ALTER TABLE default_models
    ADD COLUMN free_auto_select_priority INTEGER NOT NULL DEFAULT 0;
ALTER TABLE default_models
    ADD COLUMN free_auto_select_base_urls TEXT NOT NULL DEFAULT '';
ALTER TABLE user_model_provider_group_models
    ADD COLUMN free_auto_select_priority INTEGER NOT NULL DEFAULT 0;
ALTER TABLE user_model_provider_group_models
    ADD COLUMN free_auto_select_base_urls TEXT NOT NULL DEFAULT '';

-- +migrate Dialect postgres
DROP INDEX IF EXISTS public.uk_skills_owner_identity;
CREATE UNIQUE INDEX uk_skills_owner_identity
    ON public.skills(owner_user_id, category, skill_name)
    WHERE deleted_at IS NULL;
DROP INDEX IF EXISTS public.uk_skills_owner_relative_root;
CREATE UNIQUE INDEX uk_skills_owner_relative_root
    ON public.skills(owner_user_id, relative_root)
    WHERE deleted_at IS NULL;

-- +migrate Dialect sqlite
DROP INDEX IF EXISTS uk_skills_owner_identity;
CREATE UNIQUE INDEX uk_skills_owner_identity
    ON skills(owner_user_id, category, skill_name)
    WHERE deleted_at IS NULL;
DROP INDEX IF EXISTS uk_skills_owner_relative_root;
CREATE UNIQUE INDEX uk_skills_owner_relative_root
    ON skills(owner_user_id, relative_root)
    WHERE deleted_at IS NULL;

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS public.local_workspaces (
    id VARCHAR(64) PRIMARY KEY,
    create_user_id VARCHAR(255) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    canonical_path TEXT NOT NULL,
    directory_identity VARCHAR(512) NOT NULL,
    status VARCHAR(32) NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    source VARCHAR(32) NOT NULL,
    authorized_at TIMESTAMP NOT NULL,
    last_used_at TIMESTAMP NOT NULL,
    revoked_at TIMESTAMP NULL,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT chk_local_workspaces_status CHECK (status IN ('active', 'revoked', 'path_unavailable')),
    CONSTRAINT chk_local_workspaces_source CHECK (source IN ('local', 'desktop'))
);
CREATE INDEX IF NOT EXISTS idx_local_workspaces_user_recent
    ON public.local_workspaces(create_user_id, status, last_used_at DESC);
CREATE TABLE IF NOT EXISTS public.conversation_workspace_bindings (
    conversation_id VARCHAR(36) PRIMARY KEY,
    workspace_id VARCHAR(64) NOT NULL,
    permission_mode VARCHAR(32) NOT NULL DEFAULT 'ask_as_needed',
    permission_version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_conversation_workspace_permission_mode
        CHECK (permission_mode IN ('always_ask', 'ask_as_needed', 'allow_all')),
    CONSTRAINT fk_conversation_workspace_bindings_conversation
        FOREIGN KEY (conversation_id) REFERENCES public.conversations(id) ON DELETE CASCADE,
    CONSTRAINT fk_conversation_workspace_bindings_workspace
        FOREIGN KEY (workspace_id) REFERENCES public.local_workspaces(id) ON DELETE RESTRICT
);
CREATE INDEX IF NOT EXISTS idx_conversation_workspace_bindings_workspace
    ON public.conversation_workspace_bindings(workspace_id);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS local_workspaces (
    id TEXT PRIMARY KEY,
    create_user_id TEXT NOT NULL,
    display_name TEXT NOT NULL,
    canonical_path TEXT NOT NULL,
    directory_identity TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('active', 'revoked', 'path_unavailable')),
    version INTEGER NOT NULL DEFAULT 1,
    source TEXT NOT NULL CHECK (source IN ('local', 'desktop')),
    authorized_at DATETIME NOT NULL,
    last_used_at DATETIME NOT NULL,
    revoked_at DATETIME NULL,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_local_workspaces_user_recent
    ON local_workspaces(create_user_id, status, last_used_at DESC);
CREATE TABLE IF NOT EXISTS conversation_workspace_bindings (
    conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
    workspace_id TEXT NOT NULL REFERENCES local_workspaces(id) ON DELETE RESTRICT,
    permission_mode TEXT NOT NULL DEFAULT 'ask_as_needed'
        CHECK (permission_mode IN ('always_ask', 'ask_as_needed', 'allow_all')),
    permission_version INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_conversation_workspace_bindings_workspace
    ON conversation_workspace_bindings(workspace_id);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS public.workflow_approval_preferences (
    user_id VARCHAR(255) NOT NULL,
    workflow_id VARCHAR(64) NOT NULL,
    step_id VARCHAR(64) NOT NULL,
    approval_required BOOLEAN NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL,
    PRIMARY KEY (user_id, workflow_id, step_id)
);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS workflow_approval_preferences (
    user_id VARCHAR(255) NOT NULL,
    workflow_id VARCHAR(64) NOT NULL,
    step_id VARCHAR(64) NOT NULL,
    approval_required BOOLEAN NOT NULL,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    PRIMARY KEY (user_id, workflow_id, step_id)
);

-- +migrate Dialect postgres
ALTER TABLE public.resource_update_tasks
    ADD COLUMN result_json json,
    ADD COLUMN run_id varchar(36) NOT NULL DEFAULT '',
    ADD COLUMN lane_key varchar(320) NOT NULL DEFAULT '',
    ADD COLUMN lane_priority integer NOT NULL DEFAULT 0,
    ADD COLUMN lane_order_at timestamp with time zone NOT NULL DEFAULT '1970-01-01 00:00:00+00';
UPDATE public.resource_update_tasks SET lane_order_at = created_at;
UPDATE public.resource_update_tasks AS task
SET lane_key = 'memory-maintenance:' || task.user_id,
    lane_priority = 10
WHERE task.task_type = 'generate_review'
  AND task.resource_type = 'memory'
  AND task.user_id <> ''
  AND (
      task.status = 'pending'
      OR (
          task.status = 'running'
          AND task.id = (
              SELECT MIN(running.id)
              FROM public.resource_update_tasks AS running
              WHERE running.user_id = task.user_id
                AND running.task_type = 'generate_review'
                AND running.resource_type = 'memory'
                AND running.status = 'running'
          )
      )
  );
ALTER TABLE public.resource_update_tasks DROP CONSTRAINT IF EXISTS chk_resource_update_tasks_task_type;
ALTER TABLE public.resource_update_tasks DROP CONSTRAINT IF EXISTS chk_resource_update_tasks_trigger_type;
ALTER TABLE public.resource_update_tasks ADD CONSTRAINT chk_resource_update_tasks_trigger_type
    CHECK ((trigger_type)::text IN ('scheduled', 'conversation_idle', 'manual', 'review_result', 'auto_evo_enabled', 'preference_changed'));
CREATE INDEX idx_resource_update_tasks_lane_pending
    ON public.resource_update_tasks(status, lane_key, lane_priority DESC, lane_order_at, created_at);
CREATE UNIQUE INDEX uniq_resource_update_running_lane
    ON public.resource_update_tasks(lane_key) WHERE lane_key <> '' AND status = 'running';
CREATE UNIQUE INDEX uniq_active_preference_organizer
    ON public.resource_update_tasks(user_id)
    WHERE task_type = 'organize_preference' AND status IN ('pending', 'running');

-- +migrate Dialect sqlite
ALTER TABLE resource_update_tasks ADD COLUMN result_json json;
ALTER TABLE resource_update_tasks ADD COLUMN run_id varchar(36) NOT NULL DEFAULT '';
ALTER TABLE resource_update_tasks ADD COLUMN lane_key varchar(320) NOT NULL DEFAULT '';
ALTER TABLE resource_update_tasks ADD COLUMN lane_priority integer NOT NULL DEFAULT 0;
ALTER TABLE resource_update_tasks ADD COLUMN lane_order_at datetime NOT NULL DEFAULT '1970-01-01T00:00:00Z';
UPDATE resource_update_tasks SET lane_order_at = created_at;
UPDATE resource_update_tasks AS task
SET lane_key = 'memory-maintenance:' || task.user_id,
    lane_priority = 10
WHERE task.task_type = 'generate_review'
  AND task.resource_type = 'memory'
  AND task.user_id <> ''
  AND (
      task.status = 'pending'
      OR (
          task.status = 'running'
          AND task.id = (
              SELECT MIN(running.id)
              FROM resource_update_tasks AS running
              WHERE running.user_id = task.user_id
                AND running.task_type = 'generate_review'
                AND running.resource_type = 'memory'
                AND running.status = 'running'
          )
      )
  );
CREATE INDEX idx_resource_update_tasks_lane_pending
    ON resource_update_tasks(status, lane_key, lane_priority DESC, lane_order_at, created_at);
CREATE UNIQUE INDEX uniq_resource_update_running_lane
    ON resource_update_tasks(lane_key) WHERE lane_key <> '' AND status = 'running';
CREATE UNIQUE INDEX uniq_active_preference_organizer
    ON resource_update_tasks(user_id)
    WHERE task_type = 'organize_preference' AND status IN ('pending', 'running');

-- Conversation opening metadata
-- +migrate Dialect postgres
ALTER TABLE conversations ADD COLUMN title_source VARCHAR(16) NOT NULL DEFAULT 'unknown';
ALTER TABLE conversations ADD COLUMN title_revision BIGINT NOT NULL DEFAULT 0;
CREATE TABLE conversation_opening_metadata (
 conversation_id VARCHAR(36) PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
 user_id VARCHAR(255) NOT NULL,
 summary TEXT NOT NULL DEFAULT '', intent_status VARCHAR(16) NOT NULL DEFAULT '', missing_context JSON,
 input_json JSON NOT NULL, source_history_ids JSON NOT NULL,
 source_hash VARCHAR(64) NOT NULL, evidence_hash VARCHAR(64) NOT NULL, opening_turns INTEGER NOT NULL,
 seed_revision BIGINT NOT NULL DEFAULT 1, metadata_revision BIGINT NOT NULL DEFAULT 0,
 title_revision BIGINT NOT NULL DEFAULT 0, generator_version VARCHAR(32) NOT NULL,
 generation_count INTEGER NOT NULL DEFAULT 0, call_count INTEGER NOT NULL DEFAULT 0,
 window_closed BOOLEAN NOT NULL DEFAULT FALSE, status VARCHAR(16) NOT NULL,
 error_code VARCHAR(64) NOT NULL DEFAULT '', model_id JSON, usage_json JSON,
 job_id VARCHAR(64) NOT NULL DEFAULT '', backfill_id VARCHAR(64) NOT NULL DEFAULT '',
 updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_opening_user_status ON conversation_opening_metadata(user_id, status);
CREATE INDEX idx_opening_backfill ON conversation_opening_metadata(backfill_id);
CREATE TABLE conversation_opening_backfills (
 id VARCHAR(64) PRIMARY KEY, user_id VARCHAR(255) NOT NULL UNIQUE,
 version VARCHAR(32) NOT NULL, status VARCHAR(16) NOT NULL,
 cursor_time TIMESTAMP, cursor_id VARCHAR(36) NOT NULL DEFAULT '',
 scanned BIGINT NOT NULL DEFAULT 0, skipped BIGINT NOT NULL DEFAULT 0,
 scan_complete BOOLEAN NOT NULL DEFAULT FALSE,
 created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);


-- +migrate Dialect postgres,sqlite
-- Active conversation groups and incremental organizer
CREATE TABLE conversation_groups (
 collapsed BOOLEAN NOT NULL DEFAULT FALSE,
 is_task_conv BOOLEAN NOT NULL DEFAULT FALSE,
 kind VARCHAR(16) NOT NULL DEFAULT 'group', workspace_id VARCHAR(64), project_path TEXT,
 pinned BOOLEAN NOT NULL DEFAULT FALSE, sort_order BIGINT NOT NULL DEFAULT 0,
 id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(255) NOT NULL, name VARCHAR(255) NOT NULL,
 normalized_name VARCHAR(255) NOT NULL, scope TEXT NOT NULL DEFAULT '', version BIGINT NOT NULL DEFAULT 1,
 created_by VARCHAR(16) NOT NULL DEFAULT 'user', created_run_id VARCHAR(64) NOT NULL DEFAULT '',
 created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL, deleted_at TIMESTAMP
);
CREATE UNIQUE INDEX uk_conversation_groups_user_name ON conversation_groups(user_id, is_task_conv, normalized_name) WHERE kind = 'group';
CREATE UNIQUE INDEX uk_conversation_projects_user_path ON conversation_groups(user_id, is_task_conv, project_path) WHERE kind = 'project' AND deleted_at IS NULL;
CREATE INDEX idx_conversation_groups_created_run ON conversation_groups(created_run_id);
CREATE TABLE conversation_group_members (
 conversation_id VARCHAR(36) PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
 group_id VARCHAR(36) NOT NULL REFERENCES conversation_groups(id) ON DELETE CASCADE,
 user_id VARCHAR(255) NOT NULL, revision BIGINT NOT NULL DEFAULT 1, source VARCHAR(16) NOT NULL DEFAULT 'user',
 source_run_id VARCHAR(64) NOT NULL DEFAULT '', created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL
);
CREATE INDEX idx_conversation_group_members_group ON conversation_group_members(group_id);
CREATE INDEX idx_conversation_group_members_user ON conversation_group_members(user_id);
CREATE INDEX idx_conversation_group_members_run ON conversation_group_members(source_run_id);
CREATE TABLE conversation_group_states (
 conversation_id VARCHAR(36) PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
 user_id VARCHAR(255) NOT NULL, group_id VARCHAR(36), revision BIGINT NOT NULL DEFAULT 1,
 source_run_id VARCHAR(64) NOT NULL DEFAULT '', updated_at TIMESTAMP NOT NULL
);
CREATE INDEX idx_conversation_group_states_user ON conversation_group_states(user_id);
CREATE INDEX idx_conversation_group_states_run ON conversation_group_states(source_run_id);
CREATE TABLE conversation_organizer_runs (
 is_task_conv BOOLEAN NOT NULL DEFAULT FALSE,
 id VARCHAR(64) PRIMARY KEY, user_id VARCHAR(255) NOT NULL, status VARCHAR(16) NOT NULL,
 stage VARCHAR(32) NOT NULL DEFAULT 'snapshot', snapshot_json JSON NOT NULL, snapshot_hash VARCHAR(64) NOT NULL,
 model_config_json JSON NOT NULL, preparation_json JSON, stream_json JSON, checkpoint_json JSON, proposal_json JSON, result_json JSON,
 progress_current BIGINT NOT NULL DEFAULT 0, progress_total BIGINT NOT NULL DEFAULT 0,
 version BIGINT NOT NULL DEFAULT 1, job_id VARCHAR(64) NOT NULL DEFAULT '', error_code VARCHAR(64) NOT NULL DEFAULT '',
 error_message TEXT NOT NULL DEFAULT '', created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL,
 finished_at TIMESTAMP, undone_at TIMESTAMP
);
CREATE INDEX idx_conversation_organizer_runs_user ON conversation_organizer_runs(user_id);
CREATE INDEX idx_conversation_organizer_runs_status ON conversation_organizer_runs(status);
CREATE INDEX idx_conversation_organizer_runs_job ON conversation_organizer_runs(job_id);
CREATE UNIQUE INDEX uk_conversation_organizer_active_user ON conversation_organizer_runs(user_id,is_task_conv) WHERE status IN ('pending','running','applying');
CREATE TABLE conversation_organizer_snapshot_items (
 ordinal INTEGER NOT NULL DEFAULT 0,
 frozen_input JSON,
 preparation_status VARCHAR(16) NOT NULL DEFAULT '',
 preparation_reason VARCHAR(64) NOT NULL DEFAULT '',
 preparation_error VARCHAR(64) NOT NULL DEFAULT '',
 assignment VARCHAR(255) NOT NULL DEFAULT '',

 run_id VARCHAR(64) NOT NULL REFERENCES conversation_organizer_runs(id) ON DELETE CASCADE,
 conversation_id VARCHAR(36) NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
 user_id VARCHAR(255) NOT NULL, title TEXT NOT NULL, summary TEXT NOT NULL,
 title_revision BIGINT NOT NULL DEFAULT 0, metadata_revision BIGINT NOT NULL DEFAULT 0,
 created_at TIMESTAMP NOT NULL, PRIMARY KEY(run_id, conversation_id)
);
CREATE INDEX idx_conversation_organizer_snapshot_conversation ON conversation_organizer_snapshot_items(conversation_id);
CREATE INDEX idx_conversation_organizer_snapshot_user ON conversation_organizer_snapshot_items(user_id);
CREATE TABLE conversation_organizer_candidates (
 run_id VARCHAR(64) NOT NULL REFERENCES conversation_organizer_runs(id) ON DELETE CASCADE,
 id VARCHAR(255) NOT NULL, data JSON NOT NULL, PRIMARY KEY (run_id,id)
);
CREATE INDEX idx_organizer_items_cursor ON conversation_organizer_snapshot_items(run_id,ordinal);
CREATE INDEX idx_organizer_items_assignment ON conversation_organizer_snapshot_items(run_id,assignment,ordinal);
CREATE TABLE conversation_organizer_changes (
 id VARCHAR(64) PRIMARY KEY, run_id VARCHAR(64) NOT NULL REFERENCES conversation_organizer_runs(id) ON DELETE CASCADE,
 conversation_id VARCHAR(36) NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
 before_group_id VARCHAR(36), after_group_id VARCHAR(36), after_member_revision BIGINT NOT NULL DEFAULT 0,
 kind VARCHAR(16) NOT NULL, created_at TIMESTAMP NOT NULL, undone_at TIMESTAMP
);
CREATE INDEX idx_conversation_organizer_changes_run ON conversation_organizer_changes(run_id);
CREATE INDEX idx_conversation_organizer_changes_conversation ON conversation_organizer_changes(conversation_id);

-- +migrate Dialect sqlite
ALTER TABLE conversations ADD COLUMN title_source VARCHAR(16) NOT NULL DEFAULT 'unknown';
ALTER TABLE conversations ADD COLUMN title_revision BIGINT NOT NULL DEFAULT 0;
CREATE TABLE conversation_opening_metadata (
 conversation_id VARCHAR(36) PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
 user_id VARCHAR(255) NOT NULL,
 summary TEXT NOT NULL DEFAULT '', intent_status VARCHAR(16) NOT NULL DEFAULT '', missing_context JSON,
 input_json JSON NOT NULL, source_history_ids JSON NOT NULL,
 source_hash VARCHAR(64) NOT NULL, evidence_hash VARCHAR(64) NOT NULL, opening_turns INTEGER NOT NULL,
 seed_revision BIGINT NOT NULL DEFAULT 1, metadata_revision BIGINT NOT NULL DEFAULT 0,
 title_revision BIGINT NOT NULL DEFAULT 0, generator_version VARCHAR(32) NOT NULL,
 generation_count INTEGER NOT NULL DEFAULT 0, call_count INTEGER NOT NULL DEFAULT 0,
 window_closed BOOLEAN NOT NULL DEFAULT FALSE, status VARCHAR(16) NOT NULL,
 error_code VARCHAR(64) NOT NULL DEFAULT '', model_id JSON, usage_json JSON,
 job_id VARCHAR(64) NOT NULL DEFAULT '', backfill_id VARCHAR(64) NOT NULL DEFAULT '',
 updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_opening_user_status ON conversation_opening_metadata(user_id, status);
CREATE INDEX idx_opening_backfill ON conversation_opening_metadata(backfill_id);
CREATE TABLE conversation_opening_backfills (
 id VARCHAR(64) PRIMARY KEY, user_id VARCHAR(255) NOT NULL UNIQUE,
 version VARCHAR(32) NOT NULL, status VARCHAR(16) NOT NULL,
 cursor_time TIMESTAMP, cursor_id VARCHAR(36) NOT NULL DEFAULT '',
 scanned BIGINT NOT NULL DEFAULT 0, skipped BIGINT NOT NULL DEFAULT 0,
 scan_complete BOOLEAN NOT NULL DEFAULT FALSE,
 created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS chat_run_performance (
    run_id VARCHAR(64) PRIMARY KEY,
    conversation_id VARCHAR(36) NOT NULL,
    history_id VARCHAR(36) NOT NULL,
    user_id VARCHAR(255) NOT NULL,
    turn_seq INTEGER,
    schema_version INTEGER NOT NULL,
    status VARCHAR(32) NOT NULL,
    model VARCHAR(255) NOT NULL DEFAULT '',
    steps INTEGER NOT NULL DEFAULT 0 CHECK (steps >= 0),
    model_steps INTEGER NOT NULL DEFAULT 0 CHECK (model_steps >= 0),
    tool_steps INTEGER NOT NULL DEFAULT 0 CHECK (tool_steps >= 0),
    wall_ms BIGINT CHECK (wall_ms IS NULL OR wall_ms >= 0),
    model_ms BIGINT CHECK (model_ms IS NULL OR model_ms >= 0),
    tool_ms BIGINT CHECK (tool_ms IS NULL OR tool_ms >= 0),
    ttft_ms BIGINT CHECK (ttft_ms IS NULL OR ttft_ms >= 0),
    input_tokens BIGINT CHECK (input_tokens IS NULL OR input_tokens >= 0),
    output_tokens BIGINT CHECK (output_tokens IS NULL OR output_tokens >= 0),
    total_tokens BIGINT CHECK (total_tokens IS NULL OR total_tokens >= 0),
    cached_tokens BIGINT CHECK (cached_tokens IS NULL OR cached_tokens >= 0),
    cache_input_tokens BIGINT CHECK (cache_input_tokens IS NULL OR cache_input_tokens >= 0),
    reasoning_tokens BIGINT CHECK (reasoning_tokens IS NULL OR reasoning_tokens >= 0),
    max_input_tokens BIGINT CHECK (max_input_tokens IS NULL OR max_input_tokens >= 0),
    context_input_tokens BIGINT CHECK (context_input_tokens IS NULL OR context_input_tokens >= 0),
    observed_at TIMESTAMP WITH TIME ZONE NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chat_run_performance_conversation_id ON chat_run_performance(conversation_id);
CREATE INDEX IF NOT EXISTS idx_chat_run_performance_history_id ON chat_run_performance(history_id);
CREATE INDEX IF NOT EXISTS idx_chat_run_performance_user_id ON chat_run_performance(user_id);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS chat_run_performance (
    run_id TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    history_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    turn_seq INTEGER,
    schema_version INTEGER NOT NULL,
    status TEXT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    steps INTEGER NOT NULL DEFAULT 0 CHECK (steps >= 0),
    model_steps INTEGER NOT NULL DEFAULT 0 CHECK (model_steps >= 0),
    tool_steps INTEGER NOT NULL DEFAULT 0 CHECK (tool_steps >= 0),
    wall_ms INTEGER CHECK (wall_ms IS NULL OR wall_ms >= 0),
    model_ms INTEGER CHECK (model_ms IS NULL OR model_ms >= 0),
    tool_ms INTEGER CHECK (tool_ms IS NULL OR tool_ms >= 0),
    ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0),
    input_tokens INTEGER CHECK (input_tokens IS NULL OR input_tokens >= 0),
    output_tokens INTEGER CHECK (output_tokens IS NULL OR output_tokens >= 0),
    total_tokens INTEGER CHECK (total_tokens IS NULL OR total_tokens >= 0),
    cached_tokens INTEGER CHECK (cached_tokens IS NULL OR cached_tokens >= 0),
    cache_input_tokens INTEGER CHECK (cache_input_tokens IS NULL OR cache_input_tokens >= 0),
    reasoning_tokens INTEGER CHECK (reasoning_tokens IS NULL OR reasoning_tokens >= 0),
    max_input_tokens INTEGER CHECK (max_input_tokens IS NULL OR max_input_tokens >= 0),
    context_input_tokens INTEGER CHECK (context_input_tokens IS NULL OR context_input_tokens >= 0),
    observed_at DATETIME NOT NULL,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chat_run_performance_conversation_id ON chat_run_performance(conversation_id);
CREATE INDEX IF NOT EXISTS idx_chat_run_performance_history_id ON chat_run_performance(history_id);
CREATE INDEX IF NOT EXISTS idx_chat_run_performance_user_id ON chat_run_performance(user_id);

-- +migrate Dialect postgres,sqlite
CREATE TABLE IF NOT EXISTS conversation_fork_origins (
    conversation_id VARCHAR(36) PRIMARY KEY,
    source_conversation_id VARCHAR(36) NOT NULL,
    source_history_id VARCHAR(36) NOT NULL,
    source_seq INTEGER NOT NULL,
    source_history_revision VARCHAR(80) NOT NULL,
    source_prefix_revision VARCHAR(80) NOT NULL,
    source_title_snapshot VARCHAR(255) NOT NULL,
    forked_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_conversation_fork_origins_source_conversation_id ON conversation_fork_origins(source_conversation_id);
CREATE TABLE IF NOT EXISTS conversation_fork_requests (
    actor_user_id VARCHAR(255) NOT NULL,
    idempotency_key VARCHAR(128) NOT NULL,
    request_hash VARCHAR(80) NOT NULL,
    conversation_id VARCHAR(36) NOT NULL,
    created_at TIMESTAMP NOT NULL,
    PRIMARY KEY (actor_user_id, idempotency_key)
);

-- Durable review and host-delivery facts for opt-in controlled Workflow sessions.
ALTER TABLE plugin_sessions ADD COLUMN control_protocol VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN control_binding_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE plugin_session_steps ADD COLUMN review_required BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE plugin_session_steps ADD COLUMN submission_hash VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE plugin_session_steps ADD COLUMN executor_host VARCHAR(32) NOT NULL DEFAULT '';
CREATE TABLE workflow_review_checkpoints (
    id VARCHAR(36) PRIMARY KEY,
    session_id VARCHAR(36) NOT NULL,
    attempt_id VARCHAR(36) NOT NULL UNIQUE,
    step_id VARCHAR(64) NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    slots_json TEXT NOT NULL DEFAULT '[]',
    manifest_json TEXT NOT NULL DEFAULT '[]',
    manifest_hash VARCHAR(64) NOT NULL DEFAULT '',
    decision_command_id VARCHAR(255) NOT NULL DEFAULT '',
    accepted_by VARCHAR(255) NOT NULL DEFAULT '',
    accepted_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE INDEX idx_workflow_reviews_session_status ON workflow_review_checkpoints(session_id, status);
CREATE TABLE workflow_host_actions (
    id VARCHAR(36) PRIMARY KEY,
    session_id VARCHAR(36) NOT NULL,
    command_id VARCHAR(255) NOT NULL UNIQUE,
    kind VARCHAR(16) NOT NULL,
    binding_generation BIGINT NOT NULL,
    connector_id VARCHAR(128) NOT NULL,
    native_session_id VARCHAR(255) NOT NULL,
    execution_id VARCHAR(36) NOT NULL DEFAULT '',
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    dispatch_owner VARCHAR(128) NOT NULL DEFAULT '',
    dispatch_token_hash VARCHAR(64) NOT NULL DEFAULT '',
    dispatch_expires_at TIMESTAMP,
    last_error TEXT NOT NULL DEFAULT '',
    native_event_seq BIGINT NOT NULL DEFAULT 0,
    accepted_at TIMESTAMP,
    consumed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE INDEX idx_workflow_host_actions_delivery ON workflow_host_actions(connector_id, status, created_at);
CREATE INDEX idx_workflow_host_actions_session ON workflow_host_actions(session_id, created_at);
-- Vocabulary and Anki provider tables are consolidated from the v0.3 development migration.
-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS vocabulary_provider_settings (owner_id VARCHAR(64) PRIMARY KEY, selected_provider VARCHAR(16) NOT NULL DEFAULT 'anki', anki_endpoint TEXT NOT NULL DEFAULT 'http://127.0.0.1:8765', anki_deck_name TEXT NOT NULL DEFAULT 'LazyMind Vocabulary', anki_model_version INTEGER NOT NULL DEFAULT 1, created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE IF NOT EXISTS vocabulary_words (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, provider VARCHAR(16) NOT NULL, provider_note_id VARCHAR(64) NOT NULL DEFAULT '', normalized_term TEXT NOT NULL, term TEXT NOT NULL, language VARCHAR(16) NOT NULL DEFAULT 'en', phonetic TEXT NOT NULL DEFAULT '', part_of_speech TEXT NOT NULL DEFAULT '', meaning TEXT NOT NULL DEFAULT '', definition TEXT NOT NULL DEFAULT '', user_note TEXT NOT NULL DEFAULT '', created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS uk_vocabulary_word_owner_provider_term ON vocabulary_words(owner_id, provider, language, normalized_term);
CREATE TABLE IF NOT EXISTS vocabulary_examples (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, word_id VARCHAR(36) NOT NULL, provider_note_id VARCHAR(64) NOT NULL DEFAULT '', sentence TEXT NOT NULL, translation TEXT NOT NULL DEFAULT '', content_origin VARCHAR(32) NOT NULL DEFAULT 'user', created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX IF NOT EXISTS idx_vocabulary_examples_word ON vocabulary_examples(owner_id, word_id);
CREATE TABLE IF NOT EXISTS vocabulary_source_refs (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, word_id VARCHAR(36) NOT NULL, example_id VARCHAR(36), dataset_id VARCHAR(255) NOT NULL, document_id VARCHAR(128) NOT NULL, segment_id VARCHAR(255) NOT NULL DEFAULT '', page INTEGER, bbox_json TEXT NOT NULL DEFAULT '', selected_text TEXT NOT NULL DEFAULT '', context_sentence TEXT NOT NULL DEFAULT '', created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS uk_vocabulary_source_ref ON vocabulary_source_refs(owner_id, word_id, document_id, segment_id, context_sentence);
CREATE INDEX IF NOT EXISTS idx_vocabulary_source_document ON vocabulary_source_refs(owner_id, document_id);
CREATE TABLE IF NOT EXISTS vocabulary_provider_operations (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, provider VARCHAR(16) NOT NULL, operation_type VARCHAR(32) NOT NULL, payload_json TEXT NOT NULL, idempotency_key VARCHAR(128) NOT NULL, status VARCHAR(24) NOT NULL DEFAULT 'pending', retry_count INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS uk_vocabulary_operation_idempotency ON vocabulary_provider_operations(owner_id, idempotency_key);
CREATE INDEX IF NOT EXISTS idx_vocabulary_operations_pending ON vocabulary_provider_operations(owner_id, provider, status, created_at);
ALTER TABLE vocabulary_words ADD COLUMN mastered_at TIMESTAMP WITH TIME ZONE NULL;
CREATE TABLE IF NOT EXISTS vocabulary_review_cards (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, word_id VARCHAR(64) NOT NULL, fsrs_card_json TEXT NOT NULL, row_version BIGINT NOT NULL DEFAULT 1, suspended_at TIMESTAMP WITH TIME ZONE NULL, created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, word_id));
CREATE TABLE IF NOT EXISTS vocabulary_review_logs (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, rating INTEGER NOT NULL, fsrs_log_json TEXT NOT NULL, reviewed_at TIMESTAMP WITH TIME ZONE NOT NULL, created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP);
ALTER TABLE vocabulary_provider_settings ADD COLUMN local_default_wordbook_id VARCHAR(64) NOT NULL DEFAULT '', ADD COLUMN anki_last_sync_at TIMESTAMPTZ NULL, ADD COLUMN anki_last_sync_error TEXT NOT NULL DEFAULT '';
ALTER TABLE vocabulary_words ADD COLUMN origin_type VARCHAR(24) NOT NULL DEFAULT 'user', ADD COLUMN source_name TEXT NOT NULL DEFAULT '', ADD COLUMN source_version TEXT NOT NULL DEFAULT '', ADD COLUMN license_id TEXT NOT NULL DEFAULT '', ADD COLUMN source_locator TEXT NOT NULL DEFAULT '', ADD COLUMN archived_at TIMESTAMPTZ NULL;
ALTER TABLE vocabulary_examples ADD COLUMN source_name TEXT NOT NULL DEFAULT '', ADD COLUMN source_version TEXT NOT NULL DEFAULT '', ADD COLUMN license_id TEXT NOT NULL DEFAULT '', ADD COLUMN source_locator TEXT NOT NULL DEFAULT '';
ALTER TABLE vocabulary_source_refs ADD COLUMN document_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE vocabulary_provider_operations ADD COLUMN entity_id VARCHAR(64) NOT NULL DEFAULT '';
CREATE TABLE vocabulary_wordbooks (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', capability_key TEXT NOT NULL DEFAULT 'english_definition', question_types_json TEXT NOT NULL DEFAULT '["single_choice","text_input","cloze"]', archived_at TIMESTAMPTZ NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,name));
CREATE INDEX idx_vocabulary_wordbook_capability ON vocabulary_wordbooks(owner_id, capability_key);
CREATE TABLE learning_capability_profiles (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL DEFAULT '', profile_key TEXT NOT NULL DEFAULT '', custom_name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '', capability_refs_json JSONB NOT NULL DEFAULT '[]'::jsonb, builtin BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_profiles_owner ON learning_capability_profiles(owner_id, created_at);
CREATE TABLE learning_knowledge_base_capabilities (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, dataset_id VARCHAR(255) NOT NULL, capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, enabled BOOLEAN NOT NULL DEFAULT TRUE, display_order INTEGER NOT NULL DEFAULT 0, settings_json JSONB NOT NULL DEFAULT '{}'::jsonb, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(dataset_id, capability_key));
CREATE INDEX idx_learning_kb_cap_owner_dataset ON learning_knowledge_base_capabilities(owner_id, dataset_id);
CREATE TABLE learning_subjects (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, subject_kind TEXT NOT NULL, normalized_text TEXT NOT NULL, display_text TEXT NOT NULL, language TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, subject_kind, language, normalized_text));
CREATE TABLE learning_occurrences (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, subject_id VARCHAR(64) NOT NULL, dataset_id VARCHAR(255) NOT NULL DEFAULT '', document_id VARCHAR(255) NOT NULL DEFAULT '', segment_id VARCHAR(255) NOT NULL DEFAULT '', page INTEGER NULL, bbox_json JSONB NOT NULL DEFAULT '[]'::jsonb, selected_text TEXT NOT NULL, context_text TEXT NOT NULL DEFAULT '', start_offset INTEGER NOT NULL DEFAULT 0, end_offset INTEGER NOT NULL DEFAULT 0, document_revision TEXT NOT NULL DEFAULT '', created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_occurrence_document ON learning_occurrences(owner_id, document_id, subject_id);
CREATE UNIQUE INDEX uk_learning_occurrence ON learning_occurrences(owner_id,subject_id,document_id,document_revision,start_offset,end_offset);
CREATE TABLE learning_contents (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, subject_id VARCHAR(64) NOT NULL, occurrence_id VARCHAR(64) NOT NULL DEFAULT '', capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, schema_version INTEGER NOT NULL DEFAULT 1, content_json JSONB NOT NULL DEFAULT '{}'::jsonb, origin TEXT NOT NULL DEFAULT 'user', status TEXT NOT NULL DEFAULT 'published', provider_trace_id TEXT NOT NULL DEFAULT '', model_config_id TEXT NOT NULL DEFAULT '', generator_version TEXT NOT NULL DEFAULT '', user_edited BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_content_subject ON learning_contents(owner_id, capability_key, subject_id);
CREATE UNIQUE INDEX uk_learning_content ON learning_contents(owner_id,subject_id,occurrence_id,capability_key,schema_version);
CREATE TABLE learning_books (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, schema_version INTEGER NOT NULL DEFAULT 1, question_types_json JSONB NOT NULL DEFAULT '[]'::jsonb, generation_policy_json JSONB NOT NULL DEFAULT '{}'::jsonb, archived_at TIMESTAMPTZ NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, name));
CREATE TABLE learning_book_entries (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, book_id VARCHAR(64) NOT NULL, content_id VARCHAR(64) NOT NULL, status TEXT NOT NULL DEFAULT 'active', created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(book_id, content_id));
CREATE TABLE learning_presets (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, scope_type TEXT NOT NULL, scope_id TEXT NOT NULL DEFAULT '', document_revision TEXT NOT NULL DEFAULT '', capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, normalized_key TEXT NOT NULL, value_json JSONB NOT NULL DEFAULT '{}'::jsonb, schema_version INTEGER NOT NULL DEFAULT 1, origin TEXT NOT NULL DEFAULT 'user', status TEXT NOT NULL DEFAULT 'published', priority INTEGER NOT NULL DEFAULT 0, user_edited BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, scope_type, scope_id, capability_key, normalized_key, schema_version));
CREATE INDEX idx_learning_preset_lookup ON learning_presets(owner_id, capability_key, normalized_key, scope_type, scope_id);
CREATE TABLE learning_dictionary_imports (id VARCHAR(64) PRIMARY KEY, provider_key TEXT NOT NULL, source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_url TEXT NOT NULL DEFAULT '', checksum TEXT NOT NULL, imported_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(provider_key,source_name,source_version));
CREATE TABLE learning_dictionary_entries (id VARCHAR(64) PRIMARY KEY, provider_key TEXT NOT NULL, language TEXT NOT NULL, normalized_headword TEXT NOT NULL, display_headword TEXT NOT NULL, payload_json JSONB NOT NULL DEFAULT '{}'::jsonb, priority INTEGER NOT NULL DEFAULT 100, source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_locator TEXT NOT NULL DEFAULT '', UNIQUE(provider_key, language, normalized_headword, source_name, source_version));
CREATE INDEX idx_learning_dictionary_lookup ON learning_dictionary_entries(provider_key, language, normalized_headword, priority);
CREATE TABLE learning_question_instances (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, session_id VARCHAR(64) NOT NULL, question_type TEXT NOT NULL, question_type_version INTEGER NOT NULL DEFAULT 1, payload_json JSONB NOT NULL DEFAULT '{}'::jsonb, answer_spec_json JSONB NOT NULL DEFAULT '{}'::jsonb, explanation_json JSONB NOT NULL DEFAULT '{}'::jsonb, locale TEXT NOT NULL DEFAULT 'zh-CN', generator_type TEXT NOT NULL, generator_version TEXT NOT NULL DEFAULT '', model_config_id TEXT NOT NULL DEFAULT '', content_version TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'ready', created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_question_session ON learning_question_instances(owner_id, session_id, created_at);
CREATE TABLE learning_cards (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, book_id VARCHAR(64) NOT NULL, book_entry_id VARCHAR(64) NOT NULL, content_id VARCHAR(64) NOT NULL, question_type TEXT NOT NULL, fsrs_card_json JSONB NOT NULL, scheduler_version TEXT NOT NULL, row_version BIGINT NOT NULL DEFAULT 1, suspended BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,book_entry_id,question_type));
CREATE INDEX idx_learning_cards_due ON learning_cards(owner_id,book_id,suspended);
CREATE TABLE learning_review_sessions (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, book_id VARCHAR(64) NOT NULL, locale TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', total INTEGER NOT NULL DEFAULT 0, answered INTEGER NOT NULL DEFAULT 0, correct INTEGER NOT NULL DEFAULT 0, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, completed_at TIMESTAMPTZ NULL);
CREATE TABLE learning_review_session_items (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, session_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, question_instance_id VARCHAR(64) NOT NULL, position INTEGER NOT NULL, answered_at TIMESTAMPTZ NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(session_id,card_id));
CREATE TABLE learning_review_answers (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, session_id VARCHAR(64) NOT NULL, question_instance_id VARCHAR(64) NOT NULL, answer_json JSONB NOT NULL DEFAULT '{}'::jsonb, feedback_json JSONB NOT NULL DEFAULT '{}'::jsonb, rating TEXT NOT NULL, idempotency_key TEXT NOT NULL DEFAULT '', score DOUBLE PRECISION NOT NULL DEFAULT 0, correct BOOLEAN NOT NULL DEFAULT FALSE, answered_at TIMESTAMPTZ NOT NULL, UNIQUE(owner_id,idempotency_key));
CREATE TABLE learning_review_logs (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, rating TEXT NOT NULL, fsrs_log_json JSONB NOT NULL, idempotency_key TEXT NOT NULL DEFAULT '', reviewed_at TIMESTAMPTZ NOT NULL, UNIQUE(owner_id,idempotency_key));
CREATE TABLE learning_preanalysis_tasks (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, dataset_id VARCHAR(255) NOT NULL, document_id VARCHAR(128) NOT NULL, document_revision TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'queued', capability_keys_json JSONB NOT NULL DEFAULT '[]'::jsonb, request_json JSONB NOT NULL DEFAULT '{}'::jsonb, result_json JSONB NOT NULL DEFAULT '[]'::jsonb, error_message TEXT NOT NULL DEFAULT '', total INTEGER NOT NULL DEFAULT 0, completed INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, started_at TIMESTAMPTZ NULL, completed_at TIMESTAMPTZ NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_preanalysis_document ON learning_preanalysis_tasks(owner_id,dataset_id,document_id,created_at);
CREATE TABLE vocabulary_wordbook_entries (owner_id VARCHAR(64) NOT NULL, wordbook_id VARCHAR(64) NOT NULL, word_id VARCHAR(64) NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(owner_id,wordbook_id,word_id));
CREATE TABLE vocabulary_tags (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, name TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,name));
CREATE TABLE vocabulary_word_tags (owner_id VARCHAR(64) NOT NULL, word_id VARCHAR(64) NOT NULL, tag_id VARCHAR(64) NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(owner_id,word_id,tag_id));
CREATE TABLE vocabulary_example_tags (owner_id VARCHAR(64) NOT NULL, example_id VARCHAR(64) NOT NULL, tag_id VARCHAR(64) NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(owner_id,example_id,tag_id));
CREATE TABLE vocabulary_dictionary_imports (id VARCHAR(64) PRIMARY KEY, source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_url TEXT NOT NULL, checksum TEXT NOT NULL, imported_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(source_name,source_version));
CREATE TABLE vocabulary_dictionary_entries (id VARCHAR(64) PRIMARY KEY, language VARCHAR(16) NOT NULL, normalized_term TEXT NOT NULL, term TEXT NOT NULL, phonetic TEXT NOT NULL DEFAULT '', source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_locator TEXT NOT NULL DEFAULT '', priority INTEGER NOT NULL DEFAULT 100, UNIQUE(language,normalized_term,source_name,source_version));
CREATE INDEX idx_vocabulary_dictionary_lookup ON vocabulary_dictionary_entries(language,normalized_term,priority);
CREATE TABLE vocabulary_dictionary_senses (id VARCHAR(64) PRIMARY KEY, entry_id VARCHAR(64) NOT NULL, part_of_speech TEXT NOT NULL DEFAULT '', definition TEXT NOT NULL DEFAULT '', translation TEXT NOT NULL DEFAULT '', sense_order INTEGER NOT NULL DEFAULT 0);
CREATE TABLE vocabulary_dictionary_examples (id VARCHAR(64) PRIMARY KEY, entry_id VARCHAR(64) NOT NULL, sense_id VARCHAR(64) NOT NULL DEFAULT '', sentence TEXT NOT NULL, translation TEXT NOT NULL DEFAULT '', source_locator TEXT NOT NULL DEFAULT '', example_order INTEGER NOT NULL DEFAULT 0);
ALTER TABLE vocabulary_review_cards ADD COLUMN example_id VARCHAR(64) NOT NULL DEFAULT '', ADD COLUMN card_type VARCHAR(24) NOT NULL DEFAULT 'word_to_meaning', ADD COLUMN scheduler_version VARCHAR(24) NOT NULL DEFAULT 'go-fsrs/v3.3.1', ADD COLUMN parameters_version VARCHAR(64) NOT NULL DEFAULT 'default-v3';
ALTER TABLE vocabulary_review_cards DROP CONSTRAINT IF EXISTS vocabulary_review_cards_owner_id_word_id_key;
ALTER TABLE vocabulary_review_cards ADD CONSTRAINT uk_vocabulary_review_card_type UNIQUE(owner_id,word_id,example_id,card_type);
CREATE INDEX idx_vocabulary_review_due ON vocabulary_review_cards(owner_id,suspended_at);
ALTER TABLE vocabulary_review_logs ADD COLUMN idempotency_key VARCHAR(128) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX uk_vocabulary_review_idempotency ON vocabulary_review_logs(owner_id,idempotency_key) WHERE idempotency_key <> '';
CREATE TABLE vocabulary_fsrs_profiles (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, name TEXT NOT NULL, weights_json TEXT NOT NULL, desired_retention DOUBLE PRECISION NOT NULL DEFAULT 0.9, maximum_interval_days INTEGER NOT NULL DEFAULT 36500, scheduler_version VARCHAR(24) NOT NULL, source VARCHAR(24) NOT NULL DEFAULT 'default', active BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,name));
CREATE TABLE IF NOT EXISTS vocabulary_review_sessions (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, provider VARCHAR(16) NOT NULL, wordbook_id VARCHAR(255) NOT NULL DEFAULT '', wordbook_name TEXT NOT NULL DEFAULT '', started_at TIMESTAMP NOT NULL, completed_at TIMESTAMP NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, status VARCHAR(16) NOT NULL DEFAULT 'active', expires_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_sessions_owner ON vocabulary_review_sessions(owner_id,started_at);
CREATE TABLE IF NOT EXISTS vocabulary_review_session_items (id VARCHAR(64) PRIMARY KEY, session_id VARCHAR(64) NOT NULL, owner_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, word_id VARCHAR(64) NOT NULL DEFAULT '', term TEXT NOT NULL DEFAULT '', meaning TEXT NOT NULL DEFAULT '', prompt TEXT NOT NULL DEFAULT '', expected_answer TEXT NOT NULL DEFAULT '', card_type VARCHAR(32) NOT NULL DEFAULT '', status VARCHAR(16) NOT NULL DEFAULT 'queued', sequence INTEGER NOT NULL, row_version BIGINT NOT NULL, previewed_at TIMESTAMP NOT NULL, issued_at TIMESTAMP NULL, answered_at TIMESTAMP NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(session_id,card_id));
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_session_items_pending ON vocabulary_review_session_items(owner_id,session_id,status,sequence);
CREATE TABLE IF NOT EXISTS vocabulary_review_session_answers (id VARCHAR(64) PRIMARY KEY, session_id VARCHAR(64) NOT NULL, owner_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, word_id VARCHAR(64) NOT NULL DEFAULT '', term TEXT NOT NULL DEFAULT '', rating INTEGER NOT NULL, interval_before_days INTEGER NOT NULL DEFAULT 0, interval_after_days INTEGER NOT NULL DEFAULT 0, answered_at TIMESTAMP NOT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS idx_vocabulary_review_session_answer_card ON vocabulary_review_session_answers(session_id,card_id);
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_session_answers ON vocabulary_review_session_answers(owner_id,session_id,answered_at);
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_sessions_active ON vocabulary_review_sessions(owner_id,provider,wordbook_id,completed_at,expires_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_vocabulary_review_session_word ON vocabulary_review_session_items(session_id,word_id);

-- Knowledge-base processing levels
ALTER TABLE datasets ADD COLUMN processing_level VARCHAR(16) NOT NULL DEFAULT 'indexed';
ALTER TABLE datasets ADD COLUMN processing_revision BIGINT NOT NULL DEFAULT 1;
ALTER TABLE datasets ADD COLUMN transition_status VARCHAR(32) NOT NULL DEFAULT 'idle';
ALTER TABLE datasets ADD COLUMN reader_fallback_accepted BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE datasets ADD COLUMN processing_config JSON;
CREATE INDEX IF NOT EXISTS idx_datasets_processing_level ON datasets(processing_level);
CREATE TABLE IF NOT EXISTS document_processing_states (dataset_id VARCHAR(255) NOT NULL, document_id VARCHAR(128) NOT NULL, parse_status VARCHAR(16) NOT NULL DEFAULT 'pending', chunk_status VARCHAR(16) NOT NULL DEFAULT 'pending', index_status VARCHAR(16) NOT NULL DEFAULT 'pending', parse_error_code VARCHAR(64) NOT NULL DEFAULT '', parse_error_message TEXT NOT NULL DEFAULT '', chunk_error_code VARCHAR(64) NOT NULL DEFAULT '', chunk_error_message TEXT NOT NULL DEFAULT '', index_error_code VARCHAR(64) NOT NULL DEFAULT '', index_error_message TEXT NOT NULL DEFAULT '', source_fingerprint VARCHAR(128) NOT NULL DEFAULT '', parse_fingerprint VARCHAR(128) NOT NULL DEFAULT '', chunk_fingerprint VARCHAR(128) NOT NULL DEFAULT '', index_fingerprint VARCHAR(128) NOT NULL DEFAULT '', parser_version VARCHAR(128) NOT NULL DEFAULT '', chunker_version VARCHAR(128) NOT NULL DEFAULT '', embedding_version VARCHAR(128) NOT NULL DEFAULT '', parse_artifact_ref TEXT NOT NULL DEFAULT '', chunk_artifact_ref TEXT NOT NULL DEFAULT '', index_artifact_ref TEXT NOT NULL DEFAULT '', revision BIGINT NOT NULL DEFAULT 1, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(dataset_id,document_id));
CREATE INDEX IF NOT EXISTS idx_document_processing_status ON document_processing_states(dataset_id,parse_status,chunk_status,index_status);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS vocabulary_provider_settings (owner_id TEXT PRIMARY KEY, selected_provider TEXT NOT NULL DEFAULT 'anki', anki_endpoint TEXT NOT NULL DEFAULT 'http://127.0.0.1:8765', anki_deck_name TEXT NOT NULL DEFAULT 'LazyMind Vocabulary', anki_model_version INTEGER NOT NULL DEFAULT 1, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE IF NOT EXISTS vocabulary_words (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, provider TEXT NOT NULL, provider_note_id TEXT NOT NULL DEFAULT '', normalized_term TEXT NOT NULL, term TEXT NOT NULL, language TEXT NOT NULL DEFAULT 'en', phonetic TEXT NOT NULL DEFAULT '', part_of_speech TEXT NOT NULL DEFAULT '', meaning TEXT NOT NULL DEFAULT '', definition TEXT NOT NULL DEFAULT '', user_note TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS uk_vocabulary_word_owner_provider_term ON vocabulary_words(owner_id, provider, language, normalized_term);
CREATE TABLE IF NOT EXISTS vocabulary_examples (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, word_id TEXT NOT NULL, provider_note_id TEXT NOT NULL DEFAULT '', sentence TEXT NOT NULL, translation TEXT NOT NULL DEFAULT '', content_origin TEXT NOT NULL DEFAULT 'user', created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX IF NOT EXISTS idx_vocabulary_examples_word ON vocabulary_examples(owner_id, word_id);
CREATE TABLE IF NOT EXISTS vocabulary_source_refs (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, word_id TEXT NOT NULL, example_id TEXT, dataset_id TEXT NOT NULL, document_id TEXT NOT NULL, segment_id TEXT NOT NULL DEFAULT '', page INTEGER, bbox_json TEXT NOT NULL DEFAULT '', selected_text TEXT NOT NULL DEFAULT '', context_sentence TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS uk_vocabulary_source_ref ON vocabulary_source_refs(owner_id, word_id, document_id, segment_id, context_sentence);
CREATE INDEX IF NOT EXISTS idx_vocabulary_source_document ON vocabulary_source_refs(owner_id, document_id);
CREATE TABLE IF NOT EXISTS vocabulary_provider_operations (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, provider TEXT NOT NULL, operation_type TEXT NOT NULL, payload_json TEXT NOT NULL, idempotency_key TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending', retry_count INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS uk_vocabulary_operation_idempotency ON vocabulary_provider_operations(owner_id, idempotency_key);
CREATE INDEX IF NOT EXISTS idx_vocabulary_operations_pending ON vocabulary_provider_operations(owner_id, provider, status, created_at);
ALTER TABLE vocabulary_words ADD COLUMN mastered_at DATETIME NULL;
CREATE TABLE IF NOT EXISTS vocabulary_review_cards (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, word_id TEXT NOT NULL, fsrs_card_json TEXT NOT NULL, row_version INTEGER NOT NULL DEFAULT 1, suspended_at DATETIME NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, word_id));
CREATE TABLE IF NOT EXISTS vocabulary_review_logs (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, card_id TEXT NOT NULL, rating INTEGER NOT NULL, fsrs_log_json TEXT NOT NULL, reviewed_at DATETIME NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
ALTER TABLE vocabulary_provider_settings ADD COLUMN local_default_wordbook_id TEXT NOT NULL DEFAULT '';
ALTER TABLE vocabulary_provider_settings ADD COLUMN anki_last_sync_at DATETIME NULL;
ALTER TABLE vocabulary_provider_settings ADD COLUMN anki_last_sync_error TEXT NOT NULL DEFAULT '';
ALTER TABLE vocabulary_words ADD COLUMN origin_type TEXT NOT NULL DEFAULT 'user'; ALTER TABLE vocabulary_words ADD COLUMN source_name TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_words ADD COLUMN source_version TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_words ADD COLUMN license_id TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_words ADD COLUMN source_locator TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_words ADD COLUMN archived_at DATETIME NULL;
ALTER TABLE vocabulary_examples ADD COLUMN source_name TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_examples ADD COLUMN source_version TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_examples ADD COLUMN license_id TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_examples ADD COLUMN source_locator TEXT NOT NULL DEFAULT '';
ALTER TABLE vocabulary_source_refs ADD COLUMN document_revision TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_provider_operations ADD COLUMN entity_id TEXT NOT NULL DEFAULT '';
CREATE TABLE vocabulary_wordbooks (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', capability_key TEXT NOT NULL DEFAULT 'english_definition', question_types_json TEXT NOT NULL DEFAULT '["single_choice","text_input","cloze"]', archived_at DATETIME NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,name));
CREATE INDEX idx_vocabulary_wordbook_capability ON vocabulary_wordbooks(owner_id, capability_key);
CREATE TABLE learning_capability_profiles (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL DEFAULT '', profile_key TEXT NOT NULL DEFAULT '', custom_name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '', capability_refs_json TEXT NOT NULL DEFAULT '[]', builtin BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_profiles_owner ON learning_capability_profiles(owner_id, created_at);
CREATE TABLE learning_knowledge_base_capabilities (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, dataset_id TEXT NOT NULL, capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, enabled BOOLEAN NOT NULL DEFAULT TRUE, display_order INTEGER NOT NULL DEFAULT 0, settings_json TEXT NOT NULL DEFAULT '{}', created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(dataset_id, capability_key));
CREATE INDEX idx_learning_kb_cap_owner_dataset ON learning_knowledge_base_capabilities(owner_id, dataset_id);
CREATE TABLE learning_subjects (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, subject_kind TEXT NOT NULL, normalized_text TEXT NOT NULL, display_text TEXT NOT NULL, language TEXT NOT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, subject_kind, language, normalized_text));
CREATE TABLE learning_occurrences (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, subject_id TEXT NOT NULL, dataset_id TEXT NOT NULL DEFAULT '', document_id TEXT NOT NULL DEFAULT '', segment_id TEXT NOT NULL DEFAULT '', page INTEGER NULL, bbox_json TEXT NOT NULL DEFAULT '[]', selected_text TEXT NOT NULL, context_text TEXT NOT NULL DEFAULT '', start_offset INTEGER NOT NULL DEFAULT 0, end_offset INTEGER NOT NULL DEFAULT 0, document_revision TEXT NOT NULL DEFAULT '', created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_occurrence_document ON learning_occurrences(owner_id, document_id, subject_id);
CREATE UNIQUE INDEX uk_learning_occurrence ON learning_occurrences(owner_id,subject_id,document_id,document_revision,start_offset,end_offset);
CREATE TABLE learning_contents (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, subject_id TEXT NOT NULL, occurrence_id TEXT NOT NULL DEFAULT '', capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, schema_version INTEGER NOT NULL DEFAULT 1, content_json TEXT NOT NULL DEFAULT '{}', origin TEXT NOT NULL DEFAULT 'user', status TEXT NOT NULL DEFAULT 'published', provider_trace_id TEXT NOT NULL DEFAULT '', model_config_id TEXT NOT NULL DEFAULT '', generator_version TEXT NOT NULL DEFAULT '', user_edited BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_content_subject ON learning_contents(owner_id, capability_key, subject_id);
CREATE UNIQUE INDEX uk_learning_content ON learning_contents(owner_id,subject_id,occurrence_id,capability_key,schema_version);
CREATE TABLE learning_books (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, schema_version INTEGER NOT NULL DEFAULT 1, question_types_json TEXT NOT NULL DEFAULT '[]', generation_policy_json TEXT NOT NULL DEFAULT '{}', archived_at TIMESTAMP NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, name));
CREATE TABLE learning_book_entries (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, book_id TEXT NOT NULL, content_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(book_id, content_id));
CREATE TABLE learning_presets (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, scope_type TEXT NOT NULL, scope_id TEXT NOT NULL DEFAULT '', document_revision TEXT NOT NULL DEFAULT '', capability_key TEXT NOT NULL, capability_version INTEGER NOT NULL DEFAULT 1, normalized_key TEXT NOT NULL, value_json TEXT NOT NULL DEFAULT '{}', schema_version INTEGER NOT NULL DEFAULT 1, origin TEXT NOT NULL DEFAULT 'user', status TEXT NOT NULL DEFAULT 'published', priority INTEGER NOT NULL DEFAULT 0, user_edited BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id, scope_type, scope_id, capability_key, normalized_key, schema_version));
CREATE INDEX idx_learning_preset_lookup ON learning_presets(owner_id, capability_key, normalized_key, scope_type, scope_id);
CREATE TABLE learning_dictionary_imports (id TEXT PRIMARY KEY, provider_key TEXT NOT NULL, source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_url TEXT NOT NULL DEFAULT '', checksum TEXT NOT NULL, imported_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(provider_key,source_name,source_version));
CREATE TABLE learning_dictionary_entries (id TEXT PRIMARY KEY, provider_key TEXT NOT NULL, language TEXT NOT NULL, normalized_headword TEXT NOT NULL, display_headword TEXT NOT NULL, payload_json TEXT NOT NULL DEFAULT '{}', priority INTEGER NOT NULL DEFAULT 100, source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_locator TEXT NOT NULL DEFAULT '', UNIQUE(provider_key, language, normalized_headword, source_name, source_version));
CREATE INDEX idx_learning_dictionary_lookup ON learning_dictionary_entries(provider_key, language, normalized_headword, priority);
CREATE TABLE learning_question_instances (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, card_id TEXT NOT NULL, session_id TEXT NOT NULL, question_type TEXT NOT NULL, question_type_version INTEGER NOT NULL DEFAULT 1, payload_json TEXT NOT NULL DEFAULT '{}', answer_spec_json TEXT NOT NULL DEFAULT '{}', explanation_json TEXT NOT NULL DEFAULT '{}', locale TEXT NOT NULL DEFAULT 'zh-CN', generator_type TEXT NOT NULL, generator_version TEXT NOT NULL DEFAULT '', model_config_id TEXT NOT NULL DEFAULT '', content_version TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'ready', created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_question_session ON learning_question_instances(owner_id, session_id, created_at);
CREATE TABLE learning_cards (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, book_id TEXT NOT NULL, book_entry_id TEXT NOT NULL, content_id TEXT NOT NULL, question_type TEXT NOT NULL, fsrs_card_json TEXT NOT NULL, scheduler_version TEXT NOT NULL, row_version INTEGER NOT NULL DEFAULT 1, suspended BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,book_entry_id,question_type));
CREATE INDEX idx_learning_cards_due ON learning_cards(owner_id,book_id,suspended);
CREATE TABLE learning_review_sessions (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, book_id TEXT NOT NULL, locale TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', total INTEGER NOT NULL DEFAULT 0, answered INTEGER NOT NULL DEFAULT 0, correct INTEGER NOT NULL DEFAULT 0, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, completed_at TIMESTAMP NULL);
CREATE TABLE learning_review_session_items (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, session_id TEXT NOT NULL, card_id TEXT NOT NULL, question_instance_id TEXT NOT NULL, position INTEGER NOT NULL, answered_at TIMESTAMP NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(session_id,card_id));
CREATE TABLE learning_review_answers (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, session_id TEXT NOT NULL, question_instance_id TEXT NOT NULL, answer_json TEXT NOT NULL DEFAULT '{}', feedback_json TEXT NOT NULL DEFAULT '{}', rating TEXT NOT NULL, idempotency_key TEXT NOT NULL DEFAULT '', score REAL NOT NULL DEFAULT 0, correct BOOLEAN NOT NULL DEFAULT FALSE, answered_at TIMESTAMP NOT NULL, UNIQUE(owner_id,idempotency_key));
CREATE TABLE learning_review_logs (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, card_id TEXT NOT NULL, rating TEXT NOT NULL, fsrs_log_json TEXT NOT NULL, idempotency_key TEXT NOT NULL DEFAULT '', reviewed_at TIMESTAMP NOT NULL, UNIQUE(owner_id,idempotency_key));
CREATE TABLE learning_preanalysis_tasks (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, dataset_id TEXT NOT NULL, document_id TEXT NOT NULL, document_revision TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'queued', capability_keys_json TEXT NOT NULL DEFAULT '[]', request_json TEXT NOT NULL DEFAULT '{}', result_json TEXT NOT NULL DEFAULT '[]', error_message TEXT NOT NULL DEFAULT '', total INTEGER NOT NULL DEFAULT 0, completed INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, started_at TIMESTAMP NULL, completed_at TIMESTAMP NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX idx_learning_preanalysis_document ON learning_preanalysis_tasks(owner_id,dataset_id,document_id,created_at);
CREATE TABLE vocabulary_wordbook_entries (owner_id TEXT NOT NULL, wordbook_id TEXT NOT NULL, word_id TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(owner_id,wordbook_id,word_id));
CREATE TABLE vocabulary_tags (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, name TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,name));
CREATE TABLE vocabulary_word_tags (owner_id TEXT NOT NULL, word_id TEXT NOT NULL, tag_id TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(owner_id,word_id,tag_id));
CREATE TABLE vocabulary_example_tags (owner_id TEXT NOT NULL, example_id TEXT NOT NULL, tag_id TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(owner_id,example_id,tag_id));
CREATE TABLE vocabulary_dictionary_imports (id TEXT PRIMARY KEY, source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_url TEXT NOT NULL, checksum TEXT NOT NULL, imported_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(source_name,source_version));
CREATE TABLE vocabulary_dictionary_entries (id TEXT PRIMARY KEY, language TEXT NOT NULL, normalized_term TEXT NOT NULL, term TEXT NOT NULL, phonetic TEXT NOT NULL DEFAULT '', source_name TEXT NOT NULL, source_version TEXT NOT NULL, license_id TEXT NOT NULL, source_locator TEXT NOT NULL DEFAULT '', priority INTEGER NOT NULL DEFAULT 100, UNIQUE(language,normalized_term,source_name,source_version)); CREATE INDEX idx_vocabulary_dictionary_lookup ON vocabulary_dictionary_entries(language,normalized_term,priority);
CREATE TABLE vocabulary_dictionary_senses (id TEXT PRIMARY KEY, entry_id TEXT NOT NULL, part_of_speech TEXT NOT NULL DEFAULT '', definition TEXT NOT NULL DEFAULT '', translation TEXT NOT NULL DEFAULT '', sense_order INTEGER NOT NULL DEFAULT 0);
CREATE TABLE vocabulary_dictionary_examples (id TEXT PRIMARY KEY, entry_id TEXT NOT NULL, sense_id TEXT NOT NULL DEFAULT '', sentence TEXT NOT NULL, translation TEXT NOT NULL DEFAULT '', source_locator TEXT NOT NULL DEFAULT '', example_order INTEGER NOT NULL DEFAULT 0);
ALTER TABLE vocabulary_review_cards ADD COLUMN example_id TEXT NOT NULL DEFAULT ''; ALTER TABLE vocabulary_review_cards ADD COLUMN card_type TEXT NOT NULL DEFAULT 'word_to_meaning'; ALTER TABLE vocabulary_review_cards ADD COLUMN scheduler_version TEXT NOT NULL DEFAULT 'go-fsrs/v3.3.1'; ALTER TABLE vocabulary_review_cards ADD COLUMN parameters_version TEXT NOT NULL DEFAULT 'default-v3';
CREATE TABLE vocabulary_review_cards_next (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, word_id TEXT NOT NULL, example_id TEXT NOT NULL DEFAULT '', card_type TEXT NOT NULL DEFAULT 'word_to_meaning', fsrs_card_json TEXT NOT NULL, row_version INTEGER NOT NULL DEFAULT 1, suspended_at DATETIME NULL, scheduler_version TEXT NOT NULL DEFAULT 'go-fsrs/v3.3.1', parameters_version TEXT NOT NULL DEFAULT 'default-v3', created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,word_id,example_id,card_type)); INSERT INTO vocabulary_review_cards_next SELECT id,owner_id,word_id,example_id,card_type,fsrs_card_json,row_version,suspended_at,scheduler_version,parameters_version,created_at,updated_at FROM vocabulary_review_cards; DROP TABLE vocabulary_review_cards; ALTER TABLE vocabulary_review_cards_next RENAME TO vocabulary_review_cards; CREATE INDEX idx_vocabulary_review_due ON vocabulary_review_cards(owner_id,suspended_at);
ALTER TABLE vocabulary_review_logs ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT ''; CREATE UNIQUE INDEX uk_vocabulary_review_idempotency ON vocabulary_review_logs(owner_id,idempotency_key) WHERE idempotency_key <> '';
CREATE TABLE vocabulary_fsrs_profiles (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, name TEXT NOT NULL, weights_json TEXT NOT NULL, desired_retention REAL NOT NULL DEFAULT 0.9, maximum_interval_days INTEGER NOT NULL DEFAULT 36500, scheduler_version TEXT NOT NULL, source TEXT NOT NULL DEFAULT 'default', active INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(owner_id,name));
CREATE TABLE IF NOT EXISTS vocabulary_review_sessions (id VARCHAR(64) PRIMARY KEY, owner_id VARCHAR(64) NOT NULL, provider VARCHAR(16) NOT NULL, wordbook_id VARCHAR(255) NOT NULL DEFAULT '', wordbook_name TEXT NOT NULL DEFAULT '', started_at TIMESTAMP NOT NULL, completed_at TIMESTAMP NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, status VARCHAR(16) NOT NULL DEFAULT 'active', expires_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_sessions_owner ON vocabulary_review_sessions(owner_id,started_at);
CREATE TABLE IF NOT EXISTS vocabulary_review_session_items (id VARCHAR(64) PRIMARY KEY, session_id VARCHAR(64) NOT NULL, owner_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, word_id VARCHAR(64) NOT NULL DEFAULT '', term TEXT NOT NULL DEFAULT '', meaning TEXT NOT NULL DEFAULT '', prompt TEXT NOT NULL DEFAULT '', expected_answer TEXT NOT NULL DEFAULT '', card_type VARCHAR(32) NOT NULL DEFAULT '', status VARCHAR(16) NOT NULL DEFAULT 'queued', sequence INTEGER NOT NULL, row_version BIGINT NOT NULL, previewed_at TIMESTAMP NOT NULL, issued_at TIMESTAMP NULL, answered_at TIMESTAMP NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(session_id,card_id));
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_session_items_pending ON vocabulary_review_session_items(owner_id,session_id,status,sequence);
CREATE TABLE IF NOT EXISTS vocabulary_review_session_answers (id VARCHAR(64) PRIMARY KEY, session_id VARCHAR(64) NOT NULL, owner_id VARCHAR(64) NOT NULL, card_id VARCHAR(64) NOT NULL, word_id VARCHAR(64) NOT NULL DEFAULT '', term TEXT NOT NULL DEFAULT '', rating INTEGER NOT NULL, interval_before_days INTEGER NOT NULL DEFAULT 0, interval_after_days INTEGER NOT NULL DEFAULT 0, answered_at TIMESTAMP NOT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE UNIQUE INDEX IF NOT EXISTS idx_vocabulary_review_session_answer_card ON vocabulary_review_session_answers(session_id,card_id);
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_session_answers ON vocabulary_review_session_answers(owner_id,session_id,answered_at);
CREATE INDEX IF NOT EXISTS idx_vocabulary_review_sessions_active ON vocabulary_review_sessions(owner_id,provider,wordbook_id,completed_at,expires_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_vocabulary_review_session_word ON vocabulary_review_session_items(session_id,word_id);

-- Knowledge-base processing levels
ALTER TABLE datasets ADD COLUMN processing_level TEXT NOT NULL DEFAULT 'indexed';
ALTER TABLE datasets ADD COLUMN processing_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE datasets ADD COLUMN transition_status TEXT NOT NULL DEFAULT 'idle';
ALTER TABLE datasets ADD COLUMN reader_fallback_accepted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE datasets ADD COLUMN processing_config TEXT;
CREATE INDEX IF NOT EXISTS idx_datasets_processing_level ON datasets(processing_level);
CREATE TABLE IF NOT EXISTS document_processing_states (dataset_id VARCHAR(255) NOT NULL, document_id VARCHAR(128) NOT NULL, parse_status VARCHAR(16) NOT NULL DEFAULT 'pending', chunk_status VARCHAR(16) NOT NULL DEFAULT 'pending', index_status VARCHAR(16) NOT NULL DEFAULT 'pending', parse_error_code VARCHAR(64) NOT NULL DEFAULT '', parse_error_message TEXT NOT NULL DEFAULT '', chunk_error_code VARCHAR(64) NOT NULL DEFAULT '', chunk_error_message TEXT NOT NULL DEFAULT '', index_error_code VARCHAR(64) NOT NULL DEFAULT '', index_error_message TEXT NOT NULL DEFAULT '', source_fingerprint VARCHAR(128) NOT NULL DEFAULT '', parse_fingerprint VARCHAR(128) NOT NULL DEFAULT '', chunk_fingerprint VARCHAR(128) NOT NULL DEFAULT '', index_fingerprint VARCHAR(128) NOT NULL DEFAULT '', parser_version VARCHAR(128) NOT NULL DEFAULT '', chunker_version VARCHAR(128) NOT NULL DEFAULT '', embedding_version VARCHAR(128) NOT NULL DEFAULT '', parse_artifact_ref TEXT NOT NULL DEFAULT '', chunk_artifact_ref TEXT NOT NULL DEFAULT '', index_artifact_ref TEXT NOT NULL DEFAULT '', revision BIGINT NOT NULL DEFAULT 1, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(dataset_id,document_id));
CREATE INDEX IF NOT EXISTS idx_document_processing_status ON document_processing_states(dataset_id,parse_status,chunk_status,index_status);

-- Artifact V2 metadata baseline. Product write paths stay behind feature flags.
-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS artifacts (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(128) NOT NULL,
    owner_user_id VARCHAR(255) NOT NULL,
    project_id VARCHAR(36),
    kind VARCHAR(32) NOT NULL,
    title VARCHAR(255) NOT NULL,
    logical_key VARCHAR(255),
    status VARCHAR(24) NOT NULL,
    classification VARCHAR(32) NOT NULL DEFAULT 'internal',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL,
    deleted_at TIMESTAMP WITH TIME ZONE
);
CREATE INDEX IF NOT EXISTS idx_artifacts_owner_created ON artifacts (tenant_id, owner_user_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS uk_artifacts_owner_logical_key
ON artifacts (tenant_id, owner_user_id, logical_key)
WHERE deleted_at IS NULL AND logical_key IS NOT NULL AND logical_key <> '';

CREATE TABLE IF NOT EXISTS artifact_blobs (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id VARCHAR(128) NOT NULL,
    sha256 VARCHAR(64) NOT NULL,
    size BIGINT NOT NULL,
    mime_type VARCHAR(255) NOT NULL,
    storage_backend VARCHAR(32) NOT NULL,
    storage_key TEXT NOT NULL,
    encryption_key_ref VARCHAR(255),
    state VARCHAR(24) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    CONSTRAINT uk_artifact_blobs_tenant_hash_size UNIQUE (tenant_id, sha256, size)
);

CREATE TABLE IF NOT EXISTS artifact_revisions (
    id VARCHAR(36) PRIMARY KEY,
    artifact_id VARCHAR(36) NOT NULL,
    revision_no BIGINT NOT NULL,
    parent_revision_id VARCHAR(36),
    merge_parent_revision_id VARCHAR(36),
    blob_id VARCHAR(64),
    inline_json JSONB,
    content_type VARCHAR(64) NOT NULL,
    schema_name VARCHAR(128),
    schema_version VARCHAR(32),
    content_hash VARCHAR(80) NOT NULL,
    size BIGINT NOT NULL,
    caption TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    producer_type VARCHAR(32) NOT NULL,
    producer_id VARCHAR(128),
    producer_run_id VARCHAR(128),
    producer_event_id VARCHAR(128),
    created_by VARCHAR(255) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    CONSTRAINT uk_artifact_revision_no UNIQUE (artifact_id, revision_no)
);
CREATE INDEX IF NOT EXISTS idx_artifact_revisions_producer ON artifact_revisions (producer_run_id, producer_event_id);

CREATE TABLE IF NOT EXISTS artifact_heads (
    artifact_id VARCHAR(36) NOT NULL,
    channel VARCHAR(32) NOT NULL,
    revision_id VARCHAR(36) NOT NULL,
    version BIGINT NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL,
    PRIMARY KEY (artifact_id, channel)
);

CREATE TABLE IF NOT EXISTS artifact_bindings (
    id VARCHAR(36) PRIMARY KEY,
    artifact_id VARCHAR(36) NOT NULL,
    revision_id VARCHAR(36),
    scope_type VARCHAR(32) NOT NULL,
    scope_id VARCHAR(128) NOT NULL,
    role VARCHAR(32) NOT NULL,
    slot_key VARCHAR(255),
    list_item_key VARCHAR(128),
    position INTEGER,
    validity VARCHAR(24) NOT NULL,
    follow_head BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifact_bindings_scope ON artifact_bindings (scope_type, scope_id, role);

CREATE TABLE IF NOT EXISTS artifact_dependencies (
    output_revision_id VARCHAR(36) NOT NULL,
    input_revision_id VARCHAR(36) NOT NULL,
    role VARCHAR(64) NOT NULL,
    required BOOLEAN NOT NULL,
    PRIMARY KEY (output_revision_id, input_revision_id, role)
);

CREATE TABLE IF NOT EXISTS artifact_idempotency (
    tenant_id VARCHAR(128) NOT NULL,
    idempotency_key VARCHAR(255) NOT NULL,
    operation VARCHAR(64) NOT NULL,
    request_hash VARCHAR(64) NOT NULL,
    response_json JSONB NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    PRIMARY KEY (tenant_id, idempotency_key, operation)
);

CREATE TABLE IF NOT EXISTS artifact_event_outbox (
    id VARCHAR(36) PRIMARY KEY,
    event_type VARCHAR(64) NOT NULL,
    payload JSONB NOT NULL,
    status VARCHAR(24) NOT NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMP WITH TIME ZONE NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifact_outbox_retry ON artifact_event_outbox (status, next_attempt_at);

CREATE OR REPLACE FUNCTION artifact_revisions_immutable() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'artifact revision payload is immutable';
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS artifact_revisions_no_update ON artifact_revisions;
CREATE TRIGGER artifact_revisions_no_update
BEFORE UPDATE ON artifact_revisions
FOR EACH ROW EXECUTE PROCEDURE artifact_revisions_immutable();

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS artifacts (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    project_id TEXT,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    logical_key TEXT,
    status TEXT NOT NULL,
    classification TEXT NOT NULL DEFAULT 'internal',
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    deleted_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_artifacts_owner_created ON artifacts (tenant_id, owner_user_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS uk_artifacts_owner_logical_key
ON artifacts (tenant_id, owner_user_id, logical_key)
WHERE deleted_at IS NULL AND logical_key IS NOT NULL AND logical_key <> '';

CREATE TABLE IF NOT EXISTS artifact_blobs (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    size INTEGER NOT NULL,
    mime_type TEXT NOT NULL,
    storage_backend TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    encryption_key_ref TEXT,
    state TEXT NOT NULL,
    created_at DATETIME NOT NULL,
    UNIQUE (tenant_id, sha256, size)
);

CREATE TABLE IF NOT EXISTS artifact_revisions (
    id TEXT PRIMARY KEY,
    artifact_id TEXT NOT NULL,
    revision_no INTEGER NOT NULL,
    parent_revision_id TEXT,
    merge_parent_revision_id TEXT,
    blob_id TEXT,
    inline_json TEXT,
    content_type TEXT NOT NULL,
    schema_name TEXT,
    schema_version TEXT,
    content_hash TEXT NOT NULL,
    size INTEGER NOT NULL,
    caption TEXT,
    metadata TEXT NOT NULL DEFAULT '{}',
    producer_type TEXT NOT NULL,
    producer_id TEXT,
    producer_run_id TEXT,
    producer_event_id TEXT,
    created_by TEXT NOT NULL,
    created_at DATETIME NOT NULL,
    UNIQUE (artifact_id, revision_no)
);
CREATE INDEX IF NOT EXISTS idx_artifact_revisions_producer ON artifact_revisions (producer_run_id, producer_event_id);

CREATE TABLE IF NOT EXISTS artifact_heads (
    artifact_id TEXT NOT NULL,
    channel TEXT NOT NULL,
    revision_id TEXT NOT NULL,
    version INTEGER NOT NULL,
    updated_at DATETIME NOT NULL,
    PRIMARY KEY (artifact_id, channel)
);

CREATE TABLE IF NOT EXISTS artifact_bindings (
    id TEXT PRIMARY KEY,
    artifact_id TEXT NOT NULL,
    revision_id TEXT,
    scope_type TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    role TEXT NOT NULL,
    slot_key TEXT,
    list_item_key TEXT,
    position INTEGER,
    validity TEXT NOT NULL,
    follow_head INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifact_bindings_scope ON artifact_bindings (scope_type, scope_id, role);

CREATE TABLE IF NOT EXISTS artifact_dependencies (
    output_revision_id TEXT NOT NULL,
    input_revision_id TEXT NOT NULL,
    role TEXT NOT NULL,
    required INTEGER NOT NULL,
    PRIMARY KEY (output_revision_id, input_revision_id, role)
);

CREATE TABLE IF NOT EXISTS artifact_idempotency (
    tenant_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    operation TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    response_json TEXT NOT NULL,
    created_at DATETIME NOT NULL,
    PRIMARY KEY (tenant_id, idempotency_key, operation)
);

CREATE TABLE IF NOT EXISTS artifact_event_outbox (
    id TEXT PRIMARY KEY,
    event_type TEXT NOT NULL,
    payload TEXT NOT NULL,
    status TEXT NOT NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    next_attempt_at DATETIME NOT NULL,
    created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifact_outbox_retry ON artifact_event_outbox (status, next_attempt_at);

CREATE TRIGGER IF NOT EXISTS artifact_revisions_no_update
BEFORE UPDATE ON artifact_revisions
BEGIN
  SELECT RAISE(ABORT, 'artifact revision payload is immutable');
END;

-- +migrate Dialect postgres
CREATE TABLE conversation_tool_grants (
    conversation_id VARCHAR(36) NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    capability VARCHAR(128) NOT NULL CHECK (capability = 'shell' OR capability LIKE 'tool:%'),
    create_user_id VARCHAR(255) NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (conversation_id, capability)
);

-- +migrate Dialect sqlite
CREATE TABLE conversation_tool_grants (
    conversation_id VARCHAR(36) NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    capability VARCHAR(128) NOT NULL CHECK (capability = 'shell' OR capability LIKE 'tool:%'),
    create_user_id VARCHAR(255) NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (conversation_id, capability)
);
-- +migrate Dialect postgres,sqlite
CREATE TABLE IF NOT EXISTS external_capability_grants (
    id VARCHAR(64) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    agent VARCHAR(64) NOT NULL,
    capability_type VARCHAR(16) NOT NULL,
    capability_id VARCHAR(128) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    CONSTRAINT uk_external_capability_grant UNIQUE (owner_user_id, agent, capability_type, capability_id)
);
CREATE INDEX IF NOT EXISTS idx_external_capability_grants_owner_user_id ON external_capability_grants(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_external_capability_grants_agent ON external_capability_grants(agent);
CREATE INDEX IF NOT EXISTS idx_external_capability_grants_capability_id ON external_capability_grants(capability_id);
CREATE TABLE IF NOT EXISTS external_capability_invocations (
    id VARCHAR(80) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    agent VARCHAR(64) NOT NULL,
    invocation_id VARCHAR(80) NOT NULL DEFAULT '',
    capability_type VARCHAR(16) NOT NULL,
    capability_id VARCHAR(128) NOT NULL,
    capability_name VARCHAR(512) NOT NULL,
    status VARCHAR(32) NOT NULL,
    usage_json JSON NOT NULL,
    result_json JSON NOT NULL DEFAULT '{}',
    error_code VARCHAR(64) NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMP NOT NULL,
    finished_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_external_capability_invocations_owner_started ON external_capability_invocations(owner_user_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_external_capability_invocations_agent ON external_capability_invocations(agent);
CREATE INDEX IF NOT EXISTS idx_external_capability_invocations_invocation_id ON external_capability_invocations(invocation_id);
CREATE INDEX IF NOT EXISTS idx_external_capability_invocations_capability_type ON external_capability_invocations(capability_type);
CREATE INDEX IF NOT EXISTS idx_external_capability_invocations_capability_id ON external_capability_invocations(capability_id);
CREATE INDEX IF NOT EXISTS idx_external_capability_invocations_status ON external_capability_invocations(status);
-- +migrate Dialect *
CREATE TABLE IF NOT EXISTS academic_works (id VARCHAR(36) PRIMARY KEY, canonical_title TEXT NOT NULL, normalized_title TEXT NOT NULL, authors_json JSON NOT NULL, first_author_normalized VARCHAR(255) NOT NULL DEFAULT '', publication_year INTEGER NOT NULL DEFAULT 0, venue TEXT NOT NULL DEFAULT '', abstract TEXT NOT NULL DEFAULT '', doi_normalized VARCHAR(512) NOT NULL DEFAULT '', arxiv_id_base VARCHAR(64) NOT NULL DEFAULT '', external_ids_json JSON NOT NULL, metadata_provenance_json JSON NOT NULL, resolution_confidence DOUBLE PRECISION NOT NULL DEFAULT 0, created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS uk_academic_works_doi ON academic_works(doi_normalized) WHERE doi_normalized <> '';
CREATE UNIQUE INDEX IF NOT EXISTS uk_academic_works_arxiv ON academic_works(arxiv_id_base) WHERE arxiv_id_base <> '';
CREATE INDEX IF NOT EXISTS idx_academic_works_title ON academic_works(normalized_title);
CREATE TABLE IF NOT EXISTS academic_work_documents (academic_work_id VARCHAR(36) NOT NULL, dataset_id VARCHAR(255) NOT NULL, document_id VARCHAR(128) NOT NULL, version_kind VARCHAR(32) NOT NULL DEFAULT 'unknown', source_provider VARCHAR(64) NOT NULL DEFAULT '', source_locator TEXT NOT NULL DEFAULT '', source_version VARCHAR(64) NOT NULL DEFAULT '', content_sha256 VARCHAR(64) NOT NULL DEFAULT '', match_method VARCHAR(64) NOT NULL DEFAULT '', match_confidence DOUBLE PRECISION NOT NULL DEFAULT 0, is_preferred_version BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL, PRIMARY KEY(academic_work_id,dataset_id,document_id));
CREATE INDEX IF NOT EXISTS idx_academic_work_documents_dataset ON academic_work_documents(dataset_id);
CREATE INDEX IF NOT EXISTS idx_academic_work_documents_document ON academic_work_documents(document_id);
CREATE INDEX IF NOT EXISTS idx_academic_work_documents_hash ON academic_work_documents(content_sha256);
CREATE TABLE IF NOT EXISTS academic_references (id VARCHAR(36) PRIMARY KEY, source_document_id VARCHAR(128) NOT NULL, source_work_id VARCHAR(36) NOT NULL DEFAULT '', reference_key VARCHAR(64) NOT NULL DEFAULT '', raw_text TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', authors_json JSON NOT NULL, publication_year INTEGER NOT NULL DEFAULT 0, doi_normalized VARCHAR(512) NOT NULL DEFAULT '', arxiv_id_base VARCHAR(64) NOT NULL DEFAULT '', resolved_work_id VARCHAR(36) NOT NULL DEFAULT '', resolution_status VARCHAR(32) NOT NULL DEFAULT 'unresolved', resolution_method VARCHAR(64) NOT NULL DEFAULT '', resolution_confidence DOUBLE PRECISION NOT NULL DEFAULT 0, page INTEGER NOT NULL DEFAULT 0, bbox_json JSON NOT NULL, segment_ids_json JSON NOT NULL, extractor_name VARCHAR(128) NOT NULL DEFAULT '', extractor_version VARCHAR(64) NOT NULL DEFAULT '', source_fingerprint VARCHAR(128) NOT NULL DEFAULT '', created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL);
CREATE INDEX IF NOT EXISTS idx_academic_references_source ON academic_references(source_document_id);
CREATE INDEX IF NOT EXISTS idx_academic_references_work ON academic_references(resolved_work_id);
CREATE INDEX IF NOT EXISTS idx_academic_references_doi ON academic_references(doi_normalized);
CREATE INDEX IF NOT EXISTS idx_academic_references_arxiv ON academic_references(arxiv_id_base);
CREATE TABLE IF NOT EXISTS paper_import_batches (id VARCHAR(36) PRIMARY KEY, source_context_json JSON NOT NULL DEFAULT '{}', entry_type VARCHAR(32) NOT NULL, target_dataset_id VARCHAR(255) NOT NULL, target_pid VARCHAR(255) NOT NULL DEFAULT '', source_document_ids_json JSON NOT NULL, policy_snapshot_json JSON NOT NULL, status VARCHAR(32) NOT NULL, total_items INTEGER NOT NULL DEFAULT 0, completed_items INTEGER NOT NULL DEFAULT 0, failed_items INTEGER NOT NULL DEFAULT 0, skipped_items INTEGER NOT NULL DEFAULT 0, needs_action_items INTEGER NOT NULL DEFAULT 0, async_job_id VARCHAR(36) NOT NULL DEFAULT '', idempotency_key VARCHAR(128) NOT NULL DEFAULT '', created_by VARCHAR(255) NOT NULL, created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL);
CREATE INDEX IF NOT EXISTS idx_paper_import_batches_target ON paper_import_batches(target_dataset_id);
CREATE INDEX IF NOT EXISTS idx_paper_import_batches_status ON paper_import_batches(status);
CREATE INDEX IF NOT EXISTS idx_paper_import_batches_user ON paper_import_batches(created_by);
CREATE UNIQUE INDEX IF NOT EXISTS uk_paper_import_batches_idempotency ON paper_import_batches(created_by,idempotency_key) WHERE idempotency_key <> '';
CREATE TABLE IF NOT EXISTS paper_import_items (id VARCHAR(36) PRIMARY KEY, title_snapshot TEXT NOT NULL DEFAULT '', library_paper_id VARCHAR(255) NOT NULL DEFAULT '', result_kind VARCHAR(32) NOT NULL DEFAULT '', batch_id VARCHAR(36) NOT NULL, academic_work_id VARCHAR(36) NOT NULL, reference_ids_json JSON NOT NULL, presence_snapshot_json JSON NOT NULL, selected_candidate_json JSON NOT NULL, stage VARCHAR(32) NOT NULL, status VARCHAR(32) NOT NULL, content_sha256 VARCHAR(64) NOT NULL DEFAULT '', document_id VARCHAR(128) NOT NULL DEFAULT '', document_task_id VARCHAR(128) NOT NULL DEFAULT '', attempt_count INTEGER NOT NULL DEFAULT 0, error_code VARCHAR(64) NOT NULL DEFAULT '', error_details_json JSON NOT NULL, created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL);
CREATE INDEX IF NOT EXISTS idx_paper_import_items_batch ON paper_import_items(batch_id);
CREATE INDEX IF NOT EXISTS idx_paper_import_items_work ON paper_import_items(academic_work_id);
CREATE INDEX IF NOT EXISTS idx_paper_import_items_status ON paper_import_items(status);

-- +migrate Dialect postgres,sqlite
-- Personal MCP authentication mode. Existing encrypted headers remain compatible.
ALTER TABLE mcp_servers ADD COLUMN auth_type VARCHAR(16) NOT NULL DEFAULT '';
-- Result receipts are independent of browser storage and deployment versions.
CREATE TABLE IF NOT EXISTS conversation_result_reads (
    user_id VARCHAR(255) NOT NULL,
    conversation_id VARCHAR(36) NOT NULL,
    terminal_version VARCHAR(64) NOT NULL,
    PRIMARY KEY (user_id, conversation_id, terminal_version)
);
CREATE TABLE IF NOT EXISTS conversation_result_read_state (
    id BIGINT NOT NULL PRIMARY KEY,
    initialized BOOLEAN NOT NULL DEFAULT FALSE
);
-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS document_publication_operations (
 publication_id VARCHAR(64) NOT NULL DEFAULT '', connection_id VARCHAR(255) NOT NULL DEFAULT '',
 id VARCHAR(64) PRIMARY KEY, owner_user_id VARCHAR(255) NOT NULL,
 idempotency_key VARCHAR(128) NOT NULL, session_id VARCHAR(64) NOT NULL,
 slot_id VARCHAR(255) NOT NULL, item_index INTEGER NOT NULL,
 status VARCHAR(32) NOT NULL, source_revision_id VARCHAR(64) NOT NULL,
 source_revision INTEGER NOT NULL DEFAULT 0, source_draft_version BIGINT NOT NULL DEFAULT 0,
 source_schema TEXT NOT NULL DEFAULT '', source_content_type TEXT NOT NULL DEFAULT '',
 source_hash VARCHAR(64) NOT NULL DEFAULT '', source_value JSON,
 request_hash VARCHAR(64) NOT NULL DEFAULT '', provider VARCHAR(64) NOT NULL DEFAULT '',
 title TEXT NOT NULL DEFAULT '', parent_uri TEXT NOT NULL DEFAULT '', template TEXT NOT NULL DEFAULT '',
 allow_bound BOOLEAN NOT NULL DEFAULT FALSE, shared_target BOOLEAN NOT NULL DEFAULT FALSE,
 target_document JSON, remote_value JSON, candidate_value JSON, media_assets JSON, receipt_json JSON,
 result_revision_id VARCHAR(64) NOT NULL DEFAULT '', error_code VARCHAR(64) NOT NULL DEFAULT '',
 created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_document_publication_key ON document_publication_operations(owner_user_id,idempotency_key);
CREATE INDEX IF NOT EXISTS idx_document_publication_session ON document_publication_operations(session_id);
CREATE INDEX IF NOT EXISTS idx_document_publication_operations_publication_id ON document_publication_operations(publication_id);
CREATE TABLE IF NOT EXISTS document_publication_bindings (
 binding_scope VARCHAR(64) NOT NULL DEFAULT '', connection_id VARCHAR(255) NOT NULL DEFAULT '',
 last_success_hash VARCHAR(64) NOT NULL DEFAULT '', last_operation_id VARCHAR(64) NOT NULL DEFAULT '', last_success_at TIMESTAMP,
 id VARCHAR(64) PRIMARY KEY, session_id VARCHAR(64) NOT NULL, slot_id VARCHAR(255) NOT NULL,
 item_index INTEGER NOT NULL, owner_user_id VARCHAR(255) NOT NULL,
 pending_operation_id VARCHAR(64) NOT NULL DEFAULT '', provider VARCHAR(64) NOT NULL DEFAULT '',
 target_document JSON, remote_value JSON, source_revision_id VARCHAR(64) NOT NULL DEFAULT '',
 result_revision_id VARCHAR(64) NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_document_publication_item ON document_publication_bindings(session_id,slot_id,item_index,binding_scope);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS document_publication_operations (
 publication_id VARCHAR(64) NOT NULL DEFAULT '', connection_id VARCHAR(255) NOT NULL DEFAULT '',
 id VARCHAR(64) PRIMARY KEY, owner_user_id VARCHAR(255) NOT NULL,
 idempotency_key VARCHAR(128) NOT NULL, session_id VARCHAR(64) NOT NULL,
 slot_id VARCHAR(255) NOT NULL, item_index INTEGER NOT NULL,
 status VARCHAR(32) NOT NULL, source_revision_id VARCHAR(64) NOT NULL,
 source_revision INTEGER NOT NULL DEFAULT 0, source_draft_version BIGINT NOT NULL DEFAULT 0,
 source_schema TEXT NOT NULL DEFAULT '', source_content_type TEXT NOT NULL DEFAULT '',
 source_hash VARCHAR(64) NOT NULL DEFAULT '', source_value JSON,
 request_hash VARCHAR(64) NOT NULL DEFAULT '', provider VARCHAR(64) NOT NULL DEFAULT '',
 title TEXT NOT NULL DEFAULT '', parent_uri TEXT NOT NULL DEFAULT '', template TEXT NOT NULL DEFAULT '',
 allow_bound BOOLEAN NOT NULL DEFAULT FALSE, shared_target BOOLEAN NOT NULL DEFAULT FALSE,
 target_document JSON, remote_value JSON, candidate_value JSON, media_assets JSON, receipt_json JSON,
 result_revision_id VARCHAR(64) NOT NULL DEFAULT '', error_code VARCHAR(64) NOT NULL DEFAULT '',
 created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_document_publication_key ON document_publication_operations(owner_user_id,idempotency_key);
CREATE INDEX IF NOT EXISTS idx_document_publication_session ON document_publication_operations(session_id);
CREATE INDEX IF NOT EXISTS idx_document_publication_operations_publication_id ON document_publication_operations(publication_id);
CREATE TABLE IF NOT EXISTS document_publication_bindings (
 binding_scope VARCHAR(64) NOT NULL DEFAULT '', connection_id VARCHAR(255) NOT NULL DEFAULT '',
 last_success_hash VARCHAR(64) NOT NULL DEFAULT '', last_operation_id VARCHAR(64) NOT NULL DEFAULT '', last_success_at TIMESTAMP,
 id VARCHAR(64) PRIMARY KEY, session_id VARCHAR(64) NOT NULL, slot_id VARCHAR(255) NOT NULL,
 item_index INTEGER NOT NULL, owner_user_id VARCHAR(255) NOT NULL,
 pending_operation_id VARCHAR(64) NOT NULL DEFAULT '', provider VARCHAR(64) NOT NULL DEFAULT '',
 target_document JSON, remote_value JSON, source_revision_id VARCHAR(64) NOT NULL DEFAULT '',
 result_revision_id VARCHAR(64) NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_document_publication_item ON document_publication_bindings(session_id,slot_id,item_index,binding_scope);

-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS user_environment_variables (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    name VARCHAR(128) NOT NULL,
    value_ciphertext TEXT NOT NULL,
    credential_version INTEGER NOT NULL DEFAULT 2,
    credential_revision BIGINT NOT NULL DEFAULT 1,
    enabled BOOLEAN NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    deleted_at TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_user_env_user_name_active
    ON user_environment_variables (user_id, name)
    WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_user_env_user_enabled
    ON user_environment_variables (user_id, enabled);
CREATE INDEX IF NOT EXISTS idx_user_environment_variables_deleted_at
    ON user_environment_variables (deleted_at);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS user_environment_variables (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    name VARCHAR(128) NOT NULL,
    value_ciphertext TEXT NOT NULL,
    credential_version INTEGER NOT NULL DEFAULT 2,
    credential_revision INTEGER NOT NULL DEFAULT 1,
    enabled BOOLEAN NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    deleted_at DATETIME
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_user_env_user_name_active
    ON user_environment_variables (user_id, name)
    WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_user_env_user_enabled
    ON user_environment_variables (user_id, enabled);
CREATE INDEX IF NOT EXISTS idx_user_environment_variables_deleted_at
    ON user_environment_variables (deleted_at);

-- +migrate Dialect postgres
ALTER TABLE public.skills ADD COLUMN IF NOT EXISTS call_mode VARCHAR(16) NOT NULL DEFAULT 'on_demand';
ALTER TABLE public.skills ADD COLUMN IF NOT EXISTS sort_rank BIGINT NOT NULL DEFAULT 0;
ALTER TABLE public.skills ADD COLUMN IF NOT EXISTS original_revision_id VARCHAR(36);
ALTER TABLE public.skills ADD COLUMN IF NOT EXISTS field TEXT NOT NULL DEFAULT '';
ALTER TABLE public.skills ADD COLUMN IF NOT EXISTS aliases JSON NOT NULL DEFAULT '[]';
ALTER TABLE public.skills ADD COLUMN IF NOT EXISTS keywords JSON NOT NULL DEFAULT '[]';
UPDATE public.skills SET call_mode = CASE WHEN call_mode = 'disabled' OR NOT is_enabled THEN 'manual' WHEN call_mode IS NULL OR call_mode = '' THEN 'on_demand' ELSE call_mode END;
UPDATE public.skills SET sort_rank = FLOOR(EXTRACT(EPOCH FROM created_at) * 1000) WHERE sort_rank = 0;
UPDATE public.skills SET original_revision_id = (
    SELECT r.id FROM public.skill_revisions r WHERE r.skill_id = skills.id
    ORDER BY r.revision_no ASC, r.created_at ASC, r.id ASC LIMIT 1
) WHERE original_revision_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_skills_owner_call_mode_sort ON public.skills(owner_user_id, call_mode, sort_rank DESC, created_at DESC);

-- +migrate Dialect sqlite
ALTER TABLE skills ADD COLUMN call_mode VARCHAR(16) NOT NULL DEFAULT 'on_demand';
ALTER TABLE skills ADD COLUMN sort_rank BIGINT NOT NULL DEFAULT 0;
ALTER TABLE skills ADD COLUMN original_revision_id VARCHAR(36);
ALTER TABLE skills ADD COLUMN field TEXT NOT NULL DEFAULT '';
ALTER TABLE skills ADD COLUMN aliases JSON NOT NULL DEFAULT '[]';
ALTER TABLE skills ADD COLUMN keywords JSON NOT NULL DEFAULT '[]';
UPDATE skills SET call_mode = CASE WHEN call_mode = 'disabled' OR NOT is_enabled THEN 'manual' WHEN call_mode IS NULL OR call_mode = '' THEN 'on_demand' ELSE call_mode END;
UPDATE skills SET sort_rank = CAST(strftime('%s', created_at) AS INTEGER) * 1000 WHERE sort_rank = 0;
UPDATE skills SET original_revision_id = (
    SELECT r.id FROM skill_revisions r WHERE r.skill_id = skills.id
    ORDER BY r.revision_no ASC, r.created_at ASC, r.id ASC LIMIT 1
) WHERE original_revision_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_skills_owner_call_mode_sort ON skills(owner_user_id, call_mode, sort_rank DESC, created_at DESC);

-- +migrate Dialect postgres
CREATE TABLE evolution_model_validations (
    model_ref VARCHAR(160) PRIMARY KEY,
    validation_version VARCHAR(64) NOT NULL,
    evidence_id VARCHAR(255) NOT NULL,
    passed BOOLEAN NOT NULL DEFAULT FALSE,
    verified_at TIMESTAMP WITH TIME ZONE NOT NULL,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL
);
ALTER TABLE agent_threads ADD COLUMN status_observed_at TIMESTAMP WITH TIME ZONE NULL;

-- +migrate Dialect sqlite
CREATE TABLE evolution_model_validations (
    model_ref VARCHAR(160) PRIMARY KEY,
    validation_version VARCHAR(64) NOT NULL,
    evidence_id VARCHAR(255) NOT NULL,
    passed BOOLEAN NOT NULL DEFAULT FALSE,
    verified_at DATETIME NOT NULL,
    expires_at DATETIME NOT NULL
);
ALTER TABLE agent_threads ADD COLUMN status_observed_at DATETIME NULL;

-- +migrate Dialect postgres
ALTER TABLE user_chat_settings ADD COLUMN enable_tool_retrieval BOOLEAN NOT NULL DEFAULT false;

-- +migrate Dialect sqlite
ALTER TABLE user_chat_settings ADD COLUMN enable_tool_retrieval BOOLEAN NOT NULL DEFAULT false;
-- +migrate Dialect postgres,sqlite
CREATE TABLE IF NOT EXISTS skill_recordings (
    evidence TEXT NOT NULL DEFAULT '{}',
    attempt INTEGER NOT NULL DEFAULT 0,
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL,
    conversation_id VARCHAR(128) NOT NULL,
    skill_id VARCHAR(64) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    frames TEXT NOT NULL DEFAULT '[]',
    notes TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_skill_recordings_owner_conversation ON skill_recordings(user_id, conversation_id);
CREATE INDEX IF NOT EXISTS idx_skill_recordings_skill ON skill_recordings(skill_id);

CREATE UNIQUE INDEX IF NOT EXISTS idx_skill_recordings_active_user ON skill_recordings(user_id) WHERE status = 'generating';

-- +migrate Dialect postgres,sqlite
ALTER TABLE default_models ADD COLUMN vision BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE default_models ADD COLUMN model_settings TEXT NOT NULL DEFAULT '{}';
ALTER TABLE user_model_provider_group_models ADD COLUMN vision BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE user_model_provider_group_models ADD COLUMN input_token_limit VARCHAR(16);
ALTER TABLE user_model_provider_group_models ADD COLUMN max_output_tokens VARCHAR(16);

ALTER TABLE user_chat_settings ADD COLUMN default_permission_mode VARCHAR(32) NOT NULL DEFAULT 'always_ask';
ALTER TABLE user_chat_settings ADD COLUMN permission_version BIGINT NOT NULL DEFAULT 1;
ALTER TABLE conversations ADD COLUMN permission_mode VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN permission_version BIGINT NOT NULL DEFAULT 0;
UPDATE conversations SET
    permission_mode = COALESCE((SELECT permission_mode FROM conversation_workspace_bindings WHERE conversation_id = conversations.id), 'always_ask'),
    permission_version = COALESCE((SELECT permission_version FROM conversation_workspace_bindings WHERE conversation_id = conversations.id), 1);
CREATE TABLE IF NOT EXISTS tool_configuration_actions (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    conversation_id VARCHAR(36) NOT NULL,
    history_id VARCHAR(36) NOT NULL,
    run_id VARCHAR(64) NOT NULL,
    service VARCHAR(255) NOT NULL,
    label VARCHAR(255) NOT NULL,
    status VARCHAR(64) NOT NULL,
    revision VARCHAR(64) NOT NULL DEFAULT '',
    version BIGINT NOT NULL DEFAULT 1,
    delivered_version BIGINT NOT NULL DEFAULT 0,
    request_id VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tool_configuration_owner ON tool_configuration_actions(user_id, conversation_id);

ALTER TABLE mcp_servers ADD COLUMN discovery_enabled BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE mcp_servers SET discovery_enabled = TRUE WHERE enabled = TRUE;

-- +migrate Dialect postgres
ALTER TABLE user_schedules ADD COLUMN notification_config TEXT;
ALTER TABLE user_schedules ADD COLUMN notification_revision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE task_center_tasks ADD COLUMN notification_config TEXT;
ALTER TABLE task_center_tasks ADD COLUMN notification_revision BIGINT NOT NULL DEFAULT 0;

CREATE TABLE user_notification_preferences (
    user_id VARCHAR(255) PRIMARY KEY,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    revision BIGINT NOT NULL DEFAULT 1,
    defaults TEXT NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL
);
CREATE TABLE task_notifications (
 target_json JSON NOT NULL DEFAULT '{}',
 read_at TIMESTAMP,

    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    task_id VARCHAR(36) NOT NULL,
    schedule_id VARCHAR(36) NOT NULL,
    event_id VARCHAR(64) NOT NULL,
    event VARCHAR(16) NOT NULL,
    channel VARCHAR(16) NOT NULL,
    account_id VARCHAR(256) NOT NULL DEFAULT '',
    recipient_id VARCHAR(256) NOT NULL DEFAULT '',
    config_revision BIGINT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    content VARCHAR(16) NOT NULL,
    status VARCHAR(16) NOT NULL,
    reason VARCHAR(64) NOT NULL DEFAULT '',
    gateway_id VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL
);
CREATE INDEX idx_task_notifications_task ON task_notifications(task_id);
CREATE INDEX idx_task_notifications_pending ON task_notifications(user_id, status, created_at);
CREATE TABLE desktop_notification_receipts (
    notification_id VARCHAR(64) NOT NULL,
    device_id VARCHAR(256) NOT NULL,
    user_id VARCHAR(255) NOT NULL,
    status VARCHAR(32) NOT NULL,
    reason VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    PRIMARY KEY (notification_id, device_id)
);

-- +migrate Dialect sqlite
ALTER TABLE user_schedules ADD COLUMN notification_config TEXT;
ALTER TABLE user_schedules ADD COLUMN notification_revision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE task_center_tasks ADD COLUMN notification_config TEXT;
ALTER TABLE task_center_tasks ADD COLUMN notification_revision BIGINT NOT NULL DEFAULT 0;

CREATE TABLE user_notification_preferences (
    user_id VARCHAR(255) PRIMARY KEY,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    revision BIGINT NOT NULL DEFAULT 1,
    defaults TEXT NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE TABLE task_notifications (
 target_json JSON NOT NULL DEFAULT '{}',
 read_at TIMESTAMP,

    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    task_id VARCHAR(36) NOT NULL,
    schedule_id VARCHAR(36) NOT NULL,
    event_id VARCHAR(64) NOT NULL,
    event VARCHAR(16) NOT NULL,
    channel VARCHAR(16) NOT NULL,
    account_id VARCHAR(256) NOT NULL DEFAULT '',
    recipient_id VARCHAR(256) NOT NULL DEFAULT '',
    config_revision BIGINT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    content VARCHAR(16) NOT NULL,
    status VARCHAR(16) NOT NULL,
    reason VARCHAR(64) NOT NULL DEFAULT '',
    gateway_id VARCHAR(64) NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE INDEX idx_task_notifications_task ON task_notifications(task_id);
CREATE INDEX idx_task_notifications_pending ON task_notifications(user_id, status, created_at);
CREATE TABLE desktop_notification_receipts (
    notification_id VARCHAR(64) NOT NULL,
    device_id VARCHAR(256) NOT NULL,
    user_id VARCHAR(255) NOT NULL,
    status VARCHAR(32) NOT NULL,
    reason VARCHAR(64) NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    PRIMARY KEY (notification_id, device_id)
);
-- Public task display execution identity and authoritative timing.
-- +migrate Dialect postgres
ALTER TABLE sub_agent_tasks ADD COLUMN execution_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE sub_agent_tasks ADD COLUMN display_revision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE sub_agent_tasks ADD COLUMN started_at TIMESTAMPTZ;
ALTER TABLE sub_agent_tasks ADD COLUMN finished_at TIMESTAMPTZ;
ALTER TABLE sub_agent_steps ADD COLUMN execution_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE sub_agent_artifacts ADD COLUMN execution_id VARCHAR(64) NOT NULL DEFAULT '';
CREATE INDEX idx_subagent_public_steps ON sub_agent_steps(task_id, execution_id, role, seq);
CREATE INDEX idx_subagent_execution_artifacts ON sub_agent_artifacts(task_id, execution_id);

-- +migrate Dialect sqlite
ALTER TABLE sub_agent_tasks ADD COLUMN execution_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE sub_agent_tasks ADD COLUMN display_revision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE sub_agent_tasks ADD COLUMN started_at DATETIME;
ALTER TABLE sub_agent_tasks ADD COLUMN finished_at DATETIME;
ALTER TABLE sub_agent_steps ADD COLUMN execution_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE sub_agent_artifacts ADD COLUMN execution_id VARCHAR(64) NOT NULL DEFAULT '';
CREATE INDEX idx_subagent_public_steps ON sub_agent_steps(task_id, execution_id, role, seq);
CREATE INDEX idx_subagent_execution_artifacts ON sub_agent_artifacts(task_id, execution_id);

-- +migrate Dialect postgres,sqlite
ALTER TABLE datasets ADD COLUMN scene VARCHAR(32) NOT NULL DEFAULT 'general';
ALTER TABLE datasets ADD COLUMN resource_version BIGINT NOT NULL DEFAULT 1;
ALTER TABLE documents ADD COLUMN resource_version BIGINT NOT NULL DEFAULT 1;
CREATE TABLE resource_operation_receipts (
 tenant_id VARCHAR(36) NOT NULL,
 user_id VARCHAR(255) NOT NULL,
 operation_key VARCHAR(255) NOT NULL,
 action VARCHAR(64) NOT NULL,
 parameter_hash VARCHAR(64) NOT NULL,
 result JSON NOT NULL,
 created_at TIMESTAMP NOT NULL,
 PRIMARY KEY (tenant_id,user_id,operation_key)
);

-- +migrate Dialect postgres
CREATE FUNCTION knowledge_document_version() RETURNS trigger AS $$
BEGIN
 IF ROW(NEW.dataset_id,NEW.p_id,NEW.display_name,NEW.document_type,NEW.tags::text,NEW.file_id,NEW.ext::text,NEW.deleted_at)
    IS DISTINCT FROM ROW(OLD.dataset_id,OLD.p_id,OLD.display_name,OLD.document_type,OLD.tags::text,OLD.file_id,OLD.ext::text,OLD.deleted_at) THEN
   NEW.resource_version := GREATEST(NEW.resource_version, OLD.resource_version + 1);
 END IF;
 RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER knowledge_document_version BEFORE UPDATE ON documents FOR EACH ROW EXECUTE FUNCTION knowledge_document_version();
CREATE FUNCTION knowledge_dataset_membership_version() RETURNS trigger AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
   UPDATE datasets SET resource_version = resource_version + 1 WHERE id = NEW.dataset_id;
 ELSIF TG_OP = 'DELETE' THEN
   UPDATE datasets SET resource_version = resource_version + 1 WHERE id = OLD.dataset_id;
 ELSIF NEW.resource_version <> OLD.resource_version OR NEW.dataset_id IS DISTINCT FROM OLD.dataset_id THEN
   UPDATE datasets SET resource_version = resource_version + 1 WHERE id = OLD.dataset_id;
   IF NEW.dataset_id IS DISTINCT FROM OLD.dataset_id THEN
     UPDATE datasets SET resource_version = resource_version + 1 WHERE id = NEW.dataset_id;
   END IF;
 END IF;
 RETURN NULL;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER knowledge_dataset_membership_version AFTER INSERT OR UPDATE OR DELETE ON documents FOR EACH ROW EXECUTE FUNCTION knowledge_dataset_membership_version();

-- +migrate Dialect sqlite
CREATE TRIGGER knowledge_document_version AFTER UPDATE ON documents
WHEN NEW.resource_version = OLD.resource_version AND (
 NEW.dataset_id IS NOT OLD.dataset_id OR NEW.p_id IS NOT OLD.p_id OR NEW.display_name IS NOT OLD.display_name OR
 NEW.document_type IS NOT OLD.document_type OR NEW.tags IS NOT OLD.tags OR NEW.file_id IS NOT OLD.file_id OR
 NEW.ext IS NOT OLD.ext OR NEW.deleted_at IS NOT OLD.deleted_at)
BEGIN
 UPDATE documents SET resource_version = OLD.resource_version + 1 WHERE id = NEW.id;
END;
CREATE TRIGGER knowledge_dataset_membership_insert AFTER INSERT ON documents
BEGIN UPDATE datasets SET resource_version = resource_version + 1 WHERE id = NEW.dataset_id; END;
CREATE TRIGGER knowledge_dataset_membership_delete AFTER DELETE ON documents
BEGIN UPDATE datasets SET resource_version = resource_version + 1 WHERE id = OLD.dataset_id; END;
CREATE TRIGGER knowledge_dataset_membership_update AFTER UPDATE ON documents
WHEN NEW.resource_version <> OLD.resource_version OR NEW.dataset_id IS NOT OLD.dataset_id
BEGIN
 UPDATE datasets SET resource_version = resource_version + 1 WHERE id = OLD.dataset_id;
 UPDATE datasets SET resource_version = resource_version + 1 WHERE id = NEW.dataset_id AND NEW.dataset_id IS NOT OLD.dataset_id AND NEW.resource_version <> OLD.resource_version;
END;

-- +migrate Dialect postgres,sqlite
CREATE TABLE document_ownership_backfills (
 dataset_id VARCHAR(255) PRIMARY KEY,
 kb_id VARCHAR(255) NOT NULL,
 tenant_id VARCHAR(128) NOT NULL,
 max_association_id BIGINT NOT NULL,
 completed_at TIMESTAMP,
 created_at TIMESTAMP NOT NULL
);
CREATE TABLE rejected_document_publications (
 dataset_id VARCHAR(255) NOT NULL,
 external_doc_id VARCHAR(128) NOT NULL,
 PRIMARY KEY (dataset_id,external_doc_id)
);
-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS document_directories (
    id VARCHAR(36) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    name VARCHAR(255) NOT NULL,
    intent TEXT NOT NULL,
    organization TEXT NOT NULL,
    auto_add BOOLEAN NOT NULL DEFAULT true,
    pinned BOOLEAN NOT NULL DEFAULT false,
    ready BOOLEAN NOT NULL DEFAULT false,
    version BIGINT NOT NULL DEFAULT 1,
    last_used_at TIMESTAMP NOT NULL,
    use_until TIMESTAMP,
    organized_at TIMESTAMP,
    deleted_at TIMESTAMP,
    coverage_json JSON,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_document_directories_user_id ON document_directories(user_id);

CREATE TABLE IF NOT EXISTS document_directory_groups (
    id VARCHAR(36) PRIMARY KEY,
    directory_id VARCHAR(36) NOT NULL,
    parent_id VARCHAR(36) NOT NULL DEFAULT '',
    name VARCHAR(255) NOT NULL,
    position INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_document_directory_groups_directory_id ON document_directory_groups(directory_id);

CREATE TABLE IF NOT EXISTS document_directory_entries (
    id VARCHAR(36) PRIMARY KEY,
    directory_id VARCHAR(36) NOT NULL,
    resource_key VARCHAR(64) NOT NULL,
    group_id VARCHAR(36) NOT NULL DEFAULT '',
    source VARCHAR(32) NOT NULL,
    namespace TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    locator_json JSON,
    title TEXT NOT NULL,
    pinned BOOLEAN NOT NULL DEFAULT false,
    excluded BOOLEAN NOT NULL DEFAULT false,
    read_state VARCHAR(32) NOT NULL DEFAULT 'unread',
    confirmed BOOLEAN NOT NULL DEFAULT false,
    access_state VARCHAR(32) NOT NULL DEFAULT 'unknown',
    content_version TEXT NOT NULL DEFAULT '',
    content_state VARCHAR(32) NOT NULL DEFAULT 'unknown',
    read_at TIMESTAMP,
    evidence_json JSON,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_directory_resource ON document_directory_entries(directory_id, resource_key);

CREATE TABLE IF NOT EXISTS document_observations (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    conversation_id VARCHAR(128) NOT NULL,
    history_id VARCHAR(128) NOT NULL,
    run_id VARCHAR(128) NOT NULL,
    call_id VARCHAR(255) NOT NULL,
    query TEXT NOT NULL,
    payload_json JSON NOT NULL,
    batch_id VARCHAR(36) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_document_observations_user_id ON document_observations(user_id);

CREATE INDEX IF NOT EXISTS idx_document_observation_pending ON document_observations(conversation_id, batch_id);

CREATE TABLE IF NOT EXISTS document_directory_batches (
    id VARCHAR(36) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    parent_id VARCHAR(36) NOT NULL DEFAULT '',
    directory_id VARCHAR(36) NOT NULL DEFAULT '',
    job_id VARCHAR(64) NOT NULL DEFAULT '',
    trigger_id VARCHAR(255) NOT NULL,
    owner_key VARCHAR(255) NOT NULL,
    input_json JSON NOT NULL,
    status VARCHAR(32) NOT NULL,
    result_json JSON,
    acknowledged BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_document_directory_batches_user_id ON document_directory_batches(user_id);

CREATE INDEX IF NOT EXISTS idx_document_directory_batches_parent_id ON document_directory_batches(parent_id);

CREATE INDEX IF NOT EXISTS idx_document_directory_batches_directory_id ON document_directory_batches(directory_id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_directory_batch_trigger ON document_directory_batches(trigger_id, owner_key);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS document_directories (
    id VARCHAR(36) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    name VARCHAR(255) NOT NULL,
    intent TEXT NOT NULL,
    organization TEXT NOT NULL,
    auto_add BOOLEAN NOT NULL DEFAULT true,
    pinned BOOLEAN NOT NULL DEFAULT false,
    ready BOOLEAN NOT NULL DEFAULT false,
    version BIGINT NOT NULL DEFAULT 1,
    last_used_at TIMESTAMP NOT NULL,
    use_until TIMESTAMP,
    organized_at TIMESTAMP,
    deleted_at TIMESTAMP,
    coverage_json JSON,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_document_directories_user_id ON document_directories(user_id);

CREATE TABLE IF NOT EXISTS document_directory_groups (
    id VARCHAR(36) PRIMARY KEY,
    directory_id VARCHAR(36) NOT NULL,
    parent_id VARCHAR(36) NOT NULL DEFAULT '',
    name VARCHAR(255) NOT NULL,
    position INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_document_directory_groups_directory_id ON document_directory_groups(directory_id);

CREATE TABLE IF NOT EXISTS document_directory_entries (
    id VARCHAR(36) PRIMARY KEY,
    directory_id VARCHAR(36) NOT NULL,
    resource_key VARCHAR(64) NOT NULL,
    group_id VARCHAR(36) NOT NULL DEFAULT '',
    source VARCHAR(32) NOT NULL,
    namespace TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    locator_json JSON,
    title TEXT NOT NULL,
    pinned BOOLEAN NOT NULL DEFAULT false,
    excluded BOOLEAN NOT NULL DEFAULT false,
    read_state VARCHAR(32) NOT NULL DEFAULT 'unread',
    confirmed BOOLEAN NOT NULL DEFAULT false,
    access_state VARCHAR(32) NOT NULL DEFAULT 'unknown',
    content_version TEXT NOT NULL DEFAULT '',
    content_state VARCHAR(32) NOT NULL DEFAULT 'unknown',
    read_at TIMESTAMP,
    evidence_json JSON,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_directory_resource ON document_directory_entries(directory_id, resource_key);

CREATE TABLE IF NOT EXISTS document_observations (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    conversation_id VARCHAR(128) NOT NULL,
    history_id VARCHAR(128) NOT NULL,
    run_id VARCHAR(128) NOT NULL,
    call_id VARCHAR(255) NOT NULL,
    query TEXT NOT NULL,
    payload_json JSON NOT NULL,
    batch_id VARCHAR(36) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_document_observations_user_id ON document_observations(user_id);

CREATE INDEX IF NOT EXISTS idx_document_observation_pending ON document_observations(conversation_id, batch_id);

CREATE TABLE IF NOT EXISTS document_directory_batches (
    id VARCHAR(36) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    parent_id VARCHAR(36) NOT NULL DEFAULT '',
    directory_id VARCHAR(36) NOT NULL DEFAULT '',
    job_id VARCHAR(64) NOT NULL DEFAULT '',
    trigger_id VARCHAR(255) NOT NULL,
    owner_key VARCHAR(255) NOT NULL,
    input_json JSON NOT NULL,
    status VARCHAR(32) NOT NULL,
    result_json JSON,
    acknowledged BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_document_directory_batches_user_id ON document_directory_batches(user_id);

CREATE INDEX IF NOT EXISTS idx_document_directory_batches_parent_id ON document_directory_batches(parent_id);

CREATE INDEX IF NOT EXISTS idx_document_directory_batches_directory_id ON document_directory_batches(directory_id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_directory_batch_trigger ON document_directory_batches(trigger_id, owner_key);

-- +migrate Dialect postgres,sqlite
CREATE TABLE IF NOT EXISTS document_folder_inventories (
 id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(255) NOT NULL, conversation_id VARCHAR(128) NOT NULL,
 source_json JSON NOT NULL, state_json JSON NOT NULL, status VARCHAR(32) NOT NULL, version BIGINT NOT NULL,
 directory_id VARCHAR(36) NOT NULL DEFAULT '', batch_id VARCHAR(36) NOT NULL DEFAULT '',
 created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_document_folder_inventories_user_id ON document_folder_inventories(user_id);
CREATE INDEX IF NOT EXISTS idx_document_folder_inventories_directory_id ON document_folder_inventories(directory_id);
CREATE TABLE IF NOT EXISTS document_folder_nodes (
 id VARCHAR(64) PRIMARY KEY, inventory_id VARCHAR(36) NOT NULL, node_key VARCHAR(64) NOT NULL,
 parent_key VARCHAR(64) NOT NULL, path TEXT NOT NULL, name TEXT NOT NULL, kind VARCHAR(32) NOT NULL,
 listed BOOLEAN NOT NULL, resource_key VARCHAR(64) NOT NULL DEFAULT '', candidate_json JSON
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_folder_node ON document_folder_nodes(inventory_id,node_key);
CREATE INDEX IF NOT EXISTS idx_folder_parent ON document_folder_nodes(inventory_id,parent_key);

-- +migrate Dialect postgres
CREATE TABLE task_execution_timings (
    id VARCHAR(128) PRIMARY KEY,
    run_id VARCHAR(128) NOT NULL,
    conversation_id VARCHAR(36) NOT NULL,
    owner_user_id VARCHAR(255) NOT NULL,
    history_id VARCHAR(128) NOT NULL,
    workflow_session_id VARCHAR(36) NOT NULL DEFAULT '',
    status VARCHAR(24) NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1,
    requested_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX idx_task_execution_scope ON task_execution_timings(owner_user_id, conversation_id, run_id, requested_at);
CREATE INDEX idx_task_execution_history ON task_execution_timings(history_id);
CREATE INDEX idx_task_execution_workflow ON task_execution_timings(workflow_session_id, requested_at);
CREATE TABLE task_attempt_timings (
    id VARCHAR(255) PRIMARY KEY,
    execution_id VARCHAR(128) NOT NULL,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX idx_task_attempt_execution ON task_attempt_timings(execution_id);

-- +migrate Dialect sqlite
CREATE TABLE task_execution_timings (
    id VARCHAR(128) PRIMARY KEY,
    run_id VARCHAR(128) NOT NULL,
    conversation_id VARCHAR(36) NOT NULL,
    owner_user_id VARCHAR(255) NOT NULL,
    history_id VARCHAR(128) NOT NULL,
    workflow_session_id VARCHAR(36) NOT NULL DEFAULT '',
    status VARCHAR(24) NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1,
    requested_at DATETIME NOT NULL,
    finished_at DATETIME
);
CREATE INDEX idx_task_execution_scope ON task_execution_timings(owner_user_id, conversation_id, run_id, requested_at);
CREATE INDEX idx_task_execution_history ON task_execution_timings(history_id);
CREATE INDEX idx_task_execution_workflow ON task_execution_timings(workflow_session_id, requested_at);
CREATE TABLE task_attempt_timings (
    id VARCHAR(255) PRIMARY KEY,
    execution_id VARCHAR(128) NOT NULL,
    started_at DATETIME NOT NULL,
    finished_at DATETIME
);
CREATE INDEX idx_task_attempt_execution ON task_attempt_timings(execution_id);

-- +migrate Dialect postgres,sqlite
CREATE TABLE conversation_followups (
    id VARCHAR(36) PRIMARY KEY,
    conversation_id VARCHAR(36) NOT NULL,
    content JSON NOT NULL,
    text TEXT NOT NULL,
    mode VARCHAR(16) NOT NULL DEFAULT 'queued',
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    sort_order BIGINT NOT NULL DEFAULT 0,
    revision BIGINT NOT NULL DEFAULT 1,
    target_run_id VARCHAR(64) NOT NULL DEFAULT '',
    target_history_id VARCHAR(36) NOT NULL DEFAULT '',
    steer_id VARCHAR(64) NOT NULL DEFAULT '',
    idempotency_key VARCHAR(64) NOT NULL,
    error_code VARCHAR(64) NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    accepted_at TIMESTAMP,
    create_user_id VARCHAR(255) NOT NULL,
    create_user_name VARCHAR(255) NOT NULL,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    deleted_at TIMESTAMP
);

CREATE INDEX idx_conversation_followups_queue
    ON conversation_followups(conversation_id, status, sort_order);
CREATE UNIQUE INDEX uk_conversation_followups_idempotency
    ON conversation_followups(create_user_id, conversation_id, idempotency_key);

-- +migrate Dialect *
CREATE TABLE academic_document_states (
 metadata_json JSON NOT NULL DEFAULT '{}',
  document_id varchar(128) NOT NULL,
  dataset_id varchar(255) NOT NULL,
  kind varchar(16) NOT NULL,
  status varchar(16) NOT NULL,
  manual BOOLEAN NOT NULL,
  revision BIGINT NOT NULL,
  paper_id varchar(36) NOT NULL DEFAULT '',
  fingerprint varchar(128) NOT NULL DEFAULT '',
  error text NOT NULL DEFAULT '',
  updated_at TIMESTAMP NOT NULL,
  PRIMARY KEY (document_id)
);
CREATE INDEX idx_academic_document_states_dataset_id ON academic_document_states(dataset_id);
CREATE TABLE academic_user_paper_states (
  updated_at TIMESTAMP NOT NULL,
  user_id varchar(255) NOT NULL,
  dataset_id varchar(255) NOT NULL,
  paper_id varchar(36) NOT NULL,
  is_important BOOLEAN NOT NULL DEFAULT false,
  reading_status VARCHAR(16) NOT NULL DEFAULT 'unread',
  PRIMARY KEY (user_id, dataset_id, paper_id)
);
CREATE TABLE academic_expansions (
 preparation_json JSON NOT NULL DEFAULT '{}',
 preparation_revision BIGINT NOT NULL DEFAULT 0,
 budget_mode VARCHAR(16) NOT NULL DEFAULT 'balanced',
 reading_json JSON NOT NULL DEFAULT '{}',
 report_json JSON NOT NULL DEFAULT '{}',

 discovery_mode VARCHAR(32) NOT NULL DEFAULT 'external',
 seed_snapshot_json JSON NOT NULL DEFAULT '[]',
 discovery_json JSON NOT NULL DEFAULT '[]',
 progress_json JSON NOT NULL DEFAULT '{}',
  id varchar(36) NOT NULL,
  user_id varchar(255) NOT NULL,
  dataset_id varchar(255) NOT NULL,
  conversation_id varchar(36) DEFAULT NULL,
  request_key varchar(128) NOT NULL,
  request_owner varchar(255) NOT NULL,
  title text NOT NULL,
  goal varchar(16) NOT NULL,
  status varchar(32) NOT NULL,
  version BIGINT NOT NULL DEFAULT 0,
  result_json json NOT NULL,
  auto_review_id varchar(36) NOT NULL DEFAULT '',
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  deleted_at TIMESTAMP,
  PRIMARY KEY (id)
);
CREATE INDEX idx_academic_expansions_user_id ON academic_expansions(user_id);
CREATE INDEX idx_academic_expansions_dataset_id ON academic_expansions(dataset_id);
CREATE UNIQUE INDEX idx_academic_expansions_conversation_id ON academic_expansions(conversation_id);
CREATE UNIQUE INDEX uk_academic_expansion_request ON academic_expansions(request_key, request_owner);
CREATE INDEX idx_academic_expansions_deleted_at ON academic_expansions(deleted_at);
CREATE TABLE academic_expansion_rounds (
 report_json JSON NOT NULL DEFAULT '{}',

 discovery_mode VARCHAR(32) NOT NULL DEFAULT 'external',
  id varchar(36) NOT NULL,
  expansion_id varchar(36) NOT NULL,
  request_key varchar(128) NOT NULL,
  status varchar(32) NOT NULL,
  version BIGINT NOT NULL DEFAULT 0,
  input_json json NOT NULL,
  result_json json NOT NULL,
  session_id varchar(36) NOT NULL DEFAULT '',
  attempt_id varchar(36) NOT NULL DEFAULT '',
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX uk_academic_round ON academic_expansion_rounds(expansion_id, request_key);
CREATE TABLE academic_handoffs (
 dataset_id VARCHAR(255) NOT NULL DEFAULT '',
 reflection_first BOOLEAN NOT NULL DEFAULT false,
 mock_result_json JSON NOT NULL DEFAULT '{}',
  id varchar(36) NOT NULL,
  user_id varchar(255) NOT NULL,
  request_key varchar(128) NOT NULL,
  expansion_id varchar(36) NOT NULL DEFAULT '',
  version BIGINT NOT NULL DEFAULT 0,
  kind varchar(32) NOT NULL,
  conversation_id varchar(36) NOT NULL,
  input_json json NOT NULL,
  contents_json json NOT NULL,
  created_at TIMESTAMP NOT NULL,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX uk_academic_handoff ON academic_handoffs(user_id, request_key);
CREATE INDEX idx_academic_handoffs_expansion_id ON academic_handoffs(expansion_id);
CREATE TABLE academic_paper_contents (
 quality_json JSON NOT NULL DEFAULT '{}',

 source_provider VARCHAR(64) NOT NULL DEFAULT '',
 source_kind VARCHAR(16) NOT NULL DEFAULT 'legacy',
 source_version VARCHAR(64) NOT NULL DEFAULT '',
 source_key VARCHAR(128) NOT NULL DEFAULT 'legacy',
 parser_version VARCHAR(64) NOT NULL DEFAULT 'pdf-reader-v1',
 source_hash VARCHAR(64) NOT NULL DEFAULT '',
 source_dataset_id VARCHAR(255) NOT NULL DEFAULT '',
 source_document_id VARCHAR(128) NOT NULL DEFAULT '',
  id varchar(36) NOT NULL,
  user_id varchar(255) NOT NULL,
  paper_id varchar(36) NOT NULL,
  status varchar(16) NOT NULL,
  content_hash varchar(64) NOT NULL DEFAULT '',
  pages_json json NOT NULL,
  error text NOT NULL DEFAULT '',
  updated_at TIMESTAMP NOT NULL,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX uk_academic_content ON academic_paper_contents(user_id, paper_id, parser_version, source_key);
-- Complete editable paper-library state and optimistic concurrency revision.
-- +migrate Dialect postgres,sqlite
-- Immutable pre-normalization paper graph archive.
CREATE TABLE paper_libraries (
 dataset_id VARCHAR(255) NOT NULL PRIMARY KEY,
 data_json JSON NOT NULL,
 revision BIGINT NOT NULL DEFAULT 0 CHECK(revision >= 0),
 created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL
);

CREATE TABLE paper_library_folders (
 dataset_id VARCHAR(255) NOT NULL, id VARCHAR(255) NOT NULL, parent_id VARCHAR(255) NOT NULL DEFAULT '',
 name VARCHAR(255) NOT NULL, name_key VARCHAR(255) NOT NULL, revision BIGINT NOT NULL DEFAULT 1 CHECK(revision>0),
 created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL,
 PRIMARY KEY(dataset_id,id), UNIQUE(dataset_id,parent_id,name_key)
);
CREATE INDEX idx_library_folder_parent ON paper_library_folders(dataset_id,parent_id);
CREATE TABLE paper_library_entries (
 dataset_id VARCHAR(255) NOT NULL, id VARCHAR(255) NOT NULL, academic_work_id VARCHAR(36) NOT NULL,
 folder_id VARCHAR(255) NOT NULL DEFAULT '',
 tags_json JSON NOT NULL, metadata_json JSON NOT NULL, source VARCHAR(32) NOT NULL DEFAULT 'unknown',
 import_method VARCHAR(32) NOT NULL DEFAULT '', source_url TEXT NOT NULL DEFAULT '', arxiv_version VARCHAR(64) NOT NULL DEFAULT '',
 revision BIGINT NOT NULL DEFAULT 1 CHECK(revision>0), removed_at TIMESTAMP,
 created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL,
 PRIMARY KEY(dataset_id,id), UNIQUE(dataset_id,academic_work_id),
 FOREIGN KEY(academic_work_id) REFERENCES academic_works(id)
);
CREATE INDEX idx_library_entry_folder ON paper_library_entries(dataset_id,folder_id);
CREATE INDEX idx_library_entry_active ON paper_library_entries(dataset_id,removed_at);
CREATE TABLE paper_library_notes (
 dataset_id VARCHAR(255) NOT NULL, id VARCHAR(255) NOT NULL, paper_id VARCHAR(255) NOT NULL,
 title TEXT NOT NULL, content TEXT NOT NULL, kind VARCHAR(32) NOT NULL DEFAULT 'note',
 created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL, source_json JSON NOT NULL DEFAULT '{}',
 PRIMARY KEY(dataset_id,id), FOREIGN KEY(dataset_id,paper_id) REFERENCES paper_library_entries(dataset_id,id)
);
CREATE INDEX idx_library_note_paper ON paper_library_notes(dataset_id,paper_id);
CREATE TABLE paper_library_attachments (
 dataset_id VARCHAR(255) NOT NULL, id VARCHAR(255) NOT NULL, paper_id VARCHAR(255) NOT NULL,
 document_id VARCHAR(128) NOT NULL DEFAULT '', import_item_id VARCHAR(36) NOT NULL DEFAULT '',
 name TEXT NOT NULL, kind VARCHAR(32) NOT NULL DEFAULT 'pdf', source_url TEXT NOT NULL DEFAULT '',
 is_primary BOOLEAN NOT NULL DEFAULT FALSE, detached_at TIMESTAMP,
 created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL,
 PRIMARY KEY(dataset_id,id), FOREIGN KEY(dataset_id,paper_id) REFERENCES paper_library_entries(dataset_id,id)
);
CREATE INDEX idx_library_attachment_paper ON paper_library_attachments(dataset_id,paper_id);
CREATE INDEX idx_library_attachment_document ON paper_library_attachments(dataset_id,document_id);
CREATE UNIQUE INDEX uk_library_active_document ON paper_library_attachments(dataset_id,document_id) WHERE document_id<>'' AND detached_at IS NULL;

-- +migrate Dialect postgres,sqlite
CREATE TABLE paper_library_legacy_states (
 dataset_id VARCHAR(255) NOT NULL PRIMARY KEY,
 extras_json JSON NOT NULL,
 migrated_at TIMESTAMP,
 updated_at TIMESTAMP NOT NULL
);

-- +migrate Dialect postgres
UPDATE datasets SET scene='academic_papers'
 WHERE scene='general' AND ext->>'library_kind'='paper';

-- +migrate Dialect sqlite
UPDATE datasets SET scene='academic_papers'
 WHERE scene='general' AND CASE WHEN json_valid(ext) THEN json_extract(ext,'$.library_kind') ELSE NULL END='paper';

-- Promote the oldest active connection endpoint once. Keep rollback metadata
-- without storing API keys; connection/model IDs and ciphertext stay intact.
-- +migrate Dialect postgres,sqlite
CREATE TABLE model_provider_endpoint_backups (
    row_kind VARCHAR(16) NOT NULL,
    row_id VARCHAR(64) NOT NULL,
    base_url VARCHAR(1024) NOT NULL,
    is_verified BOOLEAN NOT NULL DEFAULT FALSE,
    credential_revision BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (row_kind, row_id)
);
INSERT INTO model_provider_endpoint_backups (row_kind, row_id, base_url, is_verified, credential_revision)
SELECT 'provider', p.id, p.base_url, FALSE, 0
FROM user_model_providers p
WHERE p.deleted_at IS NULL AND LOWER(TRIM(p.category)) = 'model';
INSERT INTO model_provider_endpoint_backups (row_kind, row_id, base_url, is_verified, credential_revision)
SELECT 'connection', g.id, g.base_url, g.is_verified, g.credential_revision
FROM user_model_provider_groups g
JOIN user_model_providers p ON p.id = g.user_model_provider_id AND p.create_user_id = g.create_user_id
WHERE p.deleted_at IS NULL AND g.deleted_at IS NULL AND LOWER(TRIM(p.category)) = 'model';
UPDATE user_model_providers
SET base_url = COALESCE((
    SELECT g.base_url FROM user_model_provider_groups g
    WHERE g.user_model_provider_id = user_model_providers.id
      AND g.create_user_id = user_model_providers.create_user_id AND g.deleted_at IS NULL
    ORDER BY g.created_at ASC, g.id ASC LIMIT 1
), base_url)
WHERE deleted_at IS NULL AND LOWER(TRIM(category)) = 'model';
UPDATE user_model_provider_groups
SET is_verified = CASE WHEN base_url <> (
        SELECT p.base_url FROM user_model_providers p WHERE p.id = user_model_provider_groups.user_model_provider_id
    ) THEN FALSE ELSE is_verified END,
    base_url = (SELECT p.base_url FROM user_model_providers p WHERE p.id = user_model_provider_groups.user_model_provider_id)
WHERE deleted_at IS NULL AND EXISTS (
    SELECT 1 FROM user_model_providers p
    WHERE p.id = user_model_provider_groups.user_model_provider_id
      AND p.create_user_id = user_model_provider_groups.create_user_id
      AND p.deleted_at IS NULL AND LOWER(TRIM(p.category)) = 'model'
);
-- Keep the local credential revision/ciphertext unchanged: V2 authentication
-- binds to that revision. Cloud revisions are independent; refresh their payload.
INSERT INTO credential_backup_outbox
(id, cloud_issuer, cloud_account_id, local_provider_group_id, local_credential_revision,
 operation, backup_state, attempt_count, next_attempt_at, last_error_code, created_at, updated_at)
SELECT b.id, b.cloud_issuer, b.cloud_account_id, g.id,
       CASE WHEN g.credential_revision < 1 THEN 1 ELSE g.credential_revision END,
       'upsert', 'pending', 0, CURRENT_TIMESTAMP, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
FROM cloud_credential_bindings b
JOIN cloud_credential_vault_accounts a ON a.cloud_issuer = b.cloud_issuer AND a.cloud_account_id = b.cloud_account_id
JOIN user_model_provider_groups g ON g.id = b.local_provider_group_id
JOIN model_provider_endpoint_backups old ON old.row_kind = 'connection' AND old.row_id = g.id
WHERE a.backup_enabled = TRUE AND old.base_url <> g.base_url
ON CONFLICT (cloud_issuer, cloud_account_id, local_provider_group_id) DO UPDATE SET
    local_credential_revision = excluded.local_credential_revision,
    operation = 'upsert', backup_state = 'pending', attempt_count = 0,
    next_attempt_at = CURRENT_TIMESTAMP, last_error_code = 0, updated_at = CURRENT_TIMESTAMP;

-- Supplier-wide selection references opaque key IDs; saved credential pools
-- and ciphertext are preserved. Go initializes legacy pools after decryption.
-- +migrate Dialect postgres,sqlite
ALTER TABLE user_model_providers ADD COLUMN active_key_group_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE user_model_providers ADD COLUMN active_key_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE user_model_providers ADD COLUMN active_key_initialized BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE user_model_providers ADD COLUMN active_key_revision BIGINT NOT NULL DEFAULT 0;

-- A supplier owns one private credential/model store. Legacy customized or
-- additional stores become independent custom suppliers without changing any
-- group/model IDs or encrypted credential AAD. Keep metadata for safe rollback.
-- +migrate Dialect postgres,sqlite
ALTER TABLE user_model_providers ADD COLUMN is_custom BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE user_model_providers ADD COLUMN protocol_name VARCHAR(255) NOT NULL DEFAULT '';
DROP INDEX IF EXISTS uk_user_model_providers_user_default_provider;
CREATE UNIQUE INDEX uk_user_model_providers_user_default_provider
ON user_model_providers (create_user_id, default_model_provider_id) WHERE is_custom = FALSE;

CREATE TABLE model_provider_custom_group_backups (
    group_id VARCHAR(64) PRIMARY KEY,
    provider_id VARCHAR(64) NOT NULL,
    custom_provider_id VARCHAR(64) NOT NULL,
    name VARCHAR(255) NOT NULL,
    base_url VARCHAR(1024) NOT NULL,
    is_verified BOOLEAN NOT NULL,
    credential_revision BIGINT NOT NULL,
    migrated_name VARCHAR(255) NOT NULL,
    migrated_base_url VARCHAR(1024) NOT NULL
);
WITH source_rows AS (
    SELECT g.id AS group_id, g.user_model_provider_id AS provider_id,
           g.name, g.base_url, g.is_verified, g.credential_revision, g.created_at,
           p.name AS provider_name, d.name AS catalog_name, d.base_url AS catalog_url,
           CASE WHEN old.base_url IS NOT NULL AND RTRIM(p.base_url, '/') = RTRIM((
               SELECT first_old.base_url
               FROM user_model_provider_groups first_group
               JOIN model_provider_endpoint_backups first_old ON first_old.row_kind = 'connection' AND first_old.row_id = first_group.id
               WHERE first_group.user_model_provider_id = p.id AND first_group.create_user_id = p.create_user_id
               ORDER BY first_group.created_at ASC, first_group.id ASC LIMIT 1
           ), '/') THEN old.base_url ELSE g.base_url END AS effective_url
    FROM user_model_provider_groups g
    JOIN user_model_providers p ON p.id = g.user_model_provider_id AND p.create_user_id = g.create_user_id
    JOIN default_model_providers d ON d.id = p.default_model_provider_id
    LEFT JOIN model_provider_endpoint_backups old ON old.row_kind = 'connection' AND old.row_id = g.id
    WHERE p.deleted_at IS NULL AND g.deleted_at IS NULL AND LOWER(TRIM(p.category)) = 'model'
), classified AS (
    SELECT source_rows.*,
           CASE WHEN TRIM(provider_name) = TRIM(catalog_name) AND TRIM(name) = TRIM(catalog_name)
                     AND RTRIM(effective_url, '/') = RTRIM(catalog_url, '/') THEN 1 ELSE 0 END AS standard
    FROM source_rows
), numbered AS (
    SELECT classified.*,
           SUM(standard) OVER (PARTITION BY provider_id ORDER BY created_at ASC, group_id ASC ROWS UNBOUNDED PRECEDING) AS standard_position,
           ROW_NUMBER() OVER (ORDER BY group_id ASC) AS migration_position
    FROM classified
)
INSERT INTO model_provider_custom_group_backups
(group_id, provider_id, custom_provider_id, name, base_url, is_verified, credential_revision, migrated_name, migrated_base_url)
SELECT group_id, provider_id,
       CASE WHEN standard = 1 AND standard_position = 1 THEN ''
            ELSE 'mpc20261022072824-' || CAST(migration_position AS VARCHAR(20)) || '-' || SUBSTR(group_id, 1, 24) END,
       name, base_url, is_verified, credential_revision,
       CASE WHEN standard = 1 AND standard_position = 1 THEN name
            WHEN TRIM(provider_name) <> TRIM(catalog_name) AND (TRIM(name) = TRIM(provider_name) OR TRIM(name) = TRIM(catalog_name) OR TRIM(name) = '') THEN provider_name
            WHEN TRIM(name) = '' THEN catalog_name || ' (' || SUBSTR(group_id, 1, 8) || ')'
            WHEN TRIM(name) = TRIM(catalog_name) OR TRIM(name) = TRIM(provider_name)
                 THEN SUBSTR(name, 1, 242) || ' (' || SUBSTR(group_id, 1, 8) || ')'
            ELSE name END,
       effective_url
FROM numbered;

CREATE TABLE model_provider_custom_parent_backups (
    provider_id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    migrated_name VARCHAR(255) NOT NULL,
    base_url VARCHAR(1024) NOT NULL,
    active_key_group_id VARCHAR(64) NOT NULL,
    active_key_id VARCHAR(64) NOT NULL,
    active_key_initialized BOOLEAN NOT NULL,
    active_key_revision BIGINT NOT NULL,
    migrated_base_url VARCHAR(1024) NOT NULL,
    migrated_key_revision BIGINT NOT NULL
);
INSERT INTO model_provider_custom_parent_backups
(provider_id, name, migrated_name, base_url, active_key_group_id, active_key_id, active_key_initialized, active_key_revision, migrated_base_url, migrated_key_revision)
SELECT p.id, p.name, d.name, p.base_url, p.active_key_group_id, p.active_key_id, p.active_key_initialized, p.active_key_revision,
       CASE WHEN EXISTS (SELECT 1 FROM model_provider_custom_group_backups b WHERE b.provider_id = p.id AND b.custom_provider_id <> '') THEN d.base_url ELSE p.base_url END,
       p.active_key_revision + CASE WHEN EXISTS (SELECT 1 FROM model_provider_custom_group_backups b WHERE b.provider_id = p.id AND b.custom_provider_id <> '') THEN 1 ELSE 0 END
FROM user_model_providers p JOIN default_model_providers d ON d.id = p.default_model_provider_id
WHERE p.deleted_at IS NULL AND LOWER(TRIM(p.category)) = 'model';

INSERT INTO user_model_providers
(id, default_model_provider_id, name, description, base_url, active_key_group_id, active_key_id,
 active_key_initialized, active_key_revision, category, capabilities, create_user_id, create_user_name,
 created_at, updated_at, deleted_at, is_custom, protocol_name)
SELECT b.custom_provider_id, p.default_model_provider_id, b.migrated_name, p.description, b.migrated_base_url,
       CASE WHEN p.active_key_group_id = g.id AND RTRIM(b.migrated_base_url, '/') = RTRIM(g.base_url, '/') THEN p.active_key_group_id ELSE '' END,
       CASE WHEN p.active_key_group_id = g.id AND RTRIM(b.migrated_base_url, '/') = RTRIM(g.base_url, '/') THEN p.active_key_id ELSE '' END,
       CASE WHEN p.active_key_initialized = TRUE AND p.active_key_id = '' THEN TRUE
            WHEN p.active_key_group_id = g.id AND RTRIM(b.migrated_base_url, '/') = RTRIM(g.base_url, '/') THEN p.active_key_initialized ELSE FALSE END,
       0, p.category, REPLACE(REPLACE(REPLACE(p.capabilities, 'multi_group,', ''), ',multi_group', ''), 'multi_group', ''),
       p.create_user_id, p.create_user_name, g.created_at, g.updated_at, NULL, TRUE, d.name
FROM model_provider_custom_group_backups b
JOIN user_model_provider_groups g ON g.id = b.group_id
JOIN user_model_providers p ON p.id = b.provider_id
JOIN default_model_providers d ON d.id = p.default_model_provider_id
WHERE b.custom_provider_id <> '';

UPDATE user_model_provider_groups
SET user_model_provider_id = (SELECT CASE WHEN b.custom_provider_id <> '' THEN b.custom_provider_id ELSE b.provider_id END FROM model_provider_custom_group_backups b WHERE b.group_id = user_model_provider_groups.id),
    name = (SELECT b.migrated_name FROM model_provider_custom_group_backups b WHERE b.group_id = user_model_provider_groups.id),
    base_url = (SELECT b.migrated_base_url FROM model_provider_custom_group_backups b WHERE b.group_id = user_model_provider_groups.id),
    is_verified = (SELECT CASE
        WHEN RTRIM(b.base_url, '/') <> RTRIM(b.migrated_base_url, '/') THEN FALSE
        WHEN b.custom_provider_id = '' THEN CASE WHEN p.active_key_group_id = '' OR p.active_key_group_id = b.group_id THEN b.is_verified ELSE FALSE END
        WHEN p.active_key_group_id = b.group_id AND p.active_key_id <> '' THEN b.is_verified
        WHEN p.active_key_id = '' AND p.active_key_initialized = FALSE AND TRIM(user_model_provider_groups.api_key) = '' AND TRIM(user_model_provider_groups.api_key_ciphertext) = '' THEN b.is_verified
        ELSE FALSE END
        FROM model_provider_custom_group_backups b JOIN user_model_providers p ON p.id = b.provider_id
        WHERE b.group_id = user_model_provider_groups.id)
WHERE id IN (SELECT group_id FROM model_provider_custom_group_backups);

UPDATE user_model_provider_group_models
SET user_model_provider_id = (SELECT g.user_model_provider_id FROM user_model_provider_groups g WHERE g.id = user_model_provider_group_models.user_model_provider_group_id)
WHERE user_model_provider_group_id IN (SELECT group_id FROM model_provider_custom_group_backups)
  AND EXISTS (SELECT 1 FROM user_model_provider_groups g WHERE g.id = user_model_provider_group_models.user_model_provider_group_id AND g.create_user_id = user_model_provider_group_models.create_user_id);

UPDATE user_model_providers
SET name = (SELECT b.migrated_name FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id),
    base_url = (SELECT b.migrated_base_url FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id),
    protocol_name = (SELECT d.name FROM default_model_providers d WHERE d.id = user_model_providers.default_model_provider_id),
    active_key_group_id = CASE WHEN EXISTS (SELECT 1 FROM model_provider_custom_group_backups g WHERE g.provider_id = user_model_providers.id AND g.group_id = user_model_providers.active_key_group_id AND g.custom_provider_id <> '') THEN '' ELSE active_key_group_id END,
    active_key_id = CASE WHEN EXISTS (SELECT 1 FROM model_provider_custom_group_backups g WHERE g.provider_id = user_model_providers.id AND g.group_id = user_model_providers.active_key_group_id AND g.custom_provider_id <> '') THEN '' ELSE active_key_id END,
    active_key_initialized = CASE WHEN active_key_group_id <> '' AND EXISTS (SELECT 1 FROM model_provider_custom_group_backups g WHERE g.provider_id = user_model_providers.id AND g.group_id = user_model_providers.active_key_group_id AND g.custom_provider_id <> '') THEN TRUE ELSE active_key_initialized END,
    active_key_revision = (SELECT b.migrated_key_revision FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id)
WHERE id IN (SELECT provider_id FROM model_provider_custom_parent_backups);

INSERT INTO credential_backup_outbox
(id, cloud_issuer, cloud_account_id, local_provider_group_id, local_credential_revision,
 operation, backup_state, attempt_count, next_attempt_at, last_error_code, created_at, updated_at)
SELECT b.id, b.cloud_issuer, b.cloud_account_id, g.id,
       CASE WHEN g.credential_revision < 1 THEN 1 ELSE g.credential_revision END,
       'upsert', 'pending', 0, CURRENT_TIMESTAMP, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
FROM cloud_credential_bindings b
JOIN cloud_credential_vault_accounts a ON a.cloud_issuer = b.cloud_issuer AND a.cloud_account_id = b.cloud_account_id
JOIN user_model_provider_groups g ON g.id = b.local_provider_group_id
JOIN model_provider_custom_group_backups old ON old.group_id = g.id
WHERE a.backup_enabled = TRUE AND old.custom_provider_id <> ''
ON CONFLICT (cloud_issuer, cloud_account_id, local_provider_group_id) DO UPDATE SET
    local_credential_revision = excluded.local_credential_revision,
    operation = 'upsert', backup_state = 'pending', attempt_count = 0,
    next_attempt_at = CURRENT_TIMESTAMP, last_error_code = 0, updated_at = CURRENT_TIMESTAMP;

-- Supplier request protocol overrides, PostgreSQL and SQLite.
-- +migrate Dialect postgres,sqlite
ALTER TABLE user_model_providers ADD COLUMN request_config TEXT NOT NULL DEFAULT '';
ALTER TABLE user_model_providers ADD COLUMN logo_data_url TEXT NOT NULL DEFAULT '';

-- Per-model capability declarations and runtime options.
ALTER TABLE user_model_provider_group_models ADD COLUMN model_settings TEXT NOT NULL DEFAULT '{}';
ALTER TABLE user_model_provider_group_models ADD COLUMN enabled BOOLEAN NOT NULL DEFAULT TRUE;

-- Personal AI reading preparation policy.
-- +migrate Dialect postgres,sqlite
CREATE TABLE user_reading_policies (
 user_id VARCHAR(255) PRIMARY KEY,
 policy_json TEXT NOT NULL,
 updated_at TIMESTAMP NOT NULL
);

-- Vocabulary cloud connections and durable outbound operations; portable PostgreSQL/SQLite SQL.
-- +migrate Dialect postgres,sqlite
CREATE TABLE IF NOT EXISTS vocabulary_cloud_connections (
    id VARCHAR(64) PRIMARY KEY,
    owner_id VARCHAR(64) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    token_cipher TEXT NOT NULL,
    account_key VARCHAR(64) NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    target_id TEXT NOT NULL DEFAULT '',
    target_name TEXT NOT NULL DEFAULT '',
    add_to_study BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    UNIQUE(owner_id, provider)
);

CREATE TABLE IF NOT EXISTS vocabulary_cloud_operations (
    id VARCHAR(64) PRIMARY KEY,
    owner_id VARCHAR(64) NOT NULL,
    connection_id VARCHAR(64) NOT NULL,
    provider VARCHAR(32) NOT NULL,
    word_id VARCHAR(64) NOT NULL,
    term TEXT NOT NULL,
    target_id TEXT NOT NULL,
    add_to_study BOOLEAN NOT NULL DEFAULT FALSE,
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    last_error TEXT NOT NULL DEFAULT '',
    job_id VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    UNIQUE(connection_id, word_id, target_id, add_to_study)
);
CREATE INDEX IF NOT EXISTS idx_vocabulary_cloud_operations_owner_updated
    ON vocabulary_cloud_operations(owner_id, updated_at);

-- +migrate Dialect postgres,sqlite
-- Bounded reading status/enrollment queries; resource_id stays the user concurrency key.
CREATE INDEX idx_reading_job_source ON async_jobs
    (create_user_id, (payload_json ->> 'dataset_id'), (payload_json ->> 'document_id'), (payload_json ->> 'source_sha256'), created_at DESC, id DESC)
    WHERE job_type = 'document_reading_preparation';
CREATE INDEX idx_reading_job_enrollment ON async_jobs
    (resource_type, create_user_id, (payload_json ->> 'dataset_id'), (payload_json ->> 'document_id'))
    WHERE job_type = 'document_reading_preparation';
CREATE INDEX idx_reading_job_daily ON async_jobs (job_type, resource_type, create_user_id, created_at);
CREATE INDEX idx_reading_document_candidates ON documents (create_user_id, created_at, id) WHERE deleted_at IS NULL;

-- GitHub Star invitation state.
-- +migrate Dialect postgres
CREATE TABLE IF NOT EXISTS user_github_star_prompts (
    user_id VARCHAR(255) PRIMARY KEY,
    prompted_task_ids TEXT NOT NULL DEFAULT '[]',
    last_prompt_at TIMESTAMP WITH TIME ZONE NULL,
    supported BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL
);

-- +migrate Dialect sqlite
CREATE TABLE IF NOT EXISTS user_github_star_prompts (
    user_id VARCHAR(255) PRIMARY KEY,
    prompted_task_ids TEXT NOT NULL DEFAULT '[]',
    last_prompt_at DATETIME NULL,
    supported BOOLEAN NOT NULL DEFAULT FALSE,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);

-- One durable identity and transition state for the shared text-vector space.
-- +migrate Dialect postgres,sqlite
CREATE TABLE IF NOT EXISTS embedding_index_states (
    scope VARCHAR(255) PRIMARY KEY,
    active_model_id VARCHAR(255) NOT NULL DEFAULT '',
    active_source VARCHAR(16) NOT NULL DEFAULT '',
    active_model_name VARCHAR(255) NOT NULL DEFAULT '',
    active_provider_name VARCHAR(255) NOT NULL DEFAULT '',
    signature VARCHAR(255) NOT NULL DEFAULT '',
    phase VARCHAR(32) NOT NULL DEFAULT 'ready',
    generation BIGINT NOT NULL DEFAULT 1,
    target_model_id VARCHAR(255) NOT NULL DEFAULT '',
    target_source VARCHAR(16) NOT NULL DEFAULT '',
    target_signature VARCHAR(255) NOT NULL DEFAULT '',
    updated_at TIMESTAMP NOT NULL
);

CREATE TABLE workflow_action_jobs (
 id VARCHAR(36) PRIMARY KEY,
 session_id VARCHAR(36) NOT NULL,
 slot_id VARCHAR(128) NOT NULL,
 list_index INTEGER NOT NULL,
 base_revision INTEGER NOT NULL,
 base_draft_version BIGINT,
 status VARCHAR(24) NOT NULL,
 version BIGINT NOT NULL,
 request_json TEXT NOT NULL,
 result_json TEXT NOT NULL,
 created_at TIMESTAMP NOT NULL,
 updated_at TIMESTAMP NOT NULL
);
CREATE INDEX idx_workflow_action_jobs_session ON workflow_action_jobs(session_id);

-- Personal durable paper guides
CREATE TABLE paper_guides (
 id VARCHAR(80) PRIMARY KEY, scope_key VARCHAR(64) NOT NULL UNIQUE, owner_id VARCHAR(128) NOT NULL,
 dataset_id VARCHAR(128) NOT NULL, document_id VARCHAR(128) NOT NULL, language VARCHAR(8) NOT NULL,
 published_revision_id TEXT NOT NULL DEFAULT '', candidate_revision_id TEXT NOT NULL DEFAULT '',
 epoch BIGINT NOT NULL DEFAULT 0, change_version BIGINT NOT NULL DEFAULT 0, deleted BOOLEAN NOT NULL DEFAULT FALSE,
 created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_paper_guides_document ON paper_guides(dataset_id, document_id);
CREATE INDEX idx_paper_guides_owner ON paper_guides(owner_id);
CREATE TABLE paper_guide_revisions (
 id VARCHAR(80) PRIMARY KEY, guide_id VARCHAR(80) NOT NULL, job_id TEXT NOT NULL DEFAULT '', epoch BIGINT NOT NULL DEFAULT 0,
 idempotency_key TEXT NOT NULL DEFAULT '', source_sha256 TEXT NOT NULL DEFAULT '', ir_digest TEXT NOT NULL DEFAULT '', snapshot_path TEXT NOT NULL DEFAULT '',
 model_json TEXT NOT NULL DEFAULT '{}', fingerprint TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'draft', stage TEXT NOT NULL DEFAULT 'queued',
 error_code TEXT NOT NULL DEFAULT '', dependency_id TEXT NOT NULL DEFAULT '', wait_count INTEGER NOT NULL DEFAULT 0,
 calls_used INTEGER NOT NULL DEFAULT 0, planned_calls INTEGER NOT NULL DEFAULT 0, extract_calls INTEGER NOT NULL DEFAULT 0, recovery_calls INTEGER NOT NULL DEFAULT 0,
 correction_count INTEGER NOT NULL DEFAULT 0, active_millis BIGINT NOT NULL DEFAULT 0, change_version BIGINT NOT NULL DEFAULT 0,
 created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_paper_guide_revisions_guide ON paper_guide_revisions(guide_id);
CREATE TABLE paper_guide_steps (
 id VARCHAR(80) PRIMARY KEY, revision_id VARCHAR(80) NOT NULL, step_key VARCHAR(160) NOT NULL, input_hash TEXT NOT NULL DEFAULT '',
 output_json TEXT NOT NULL DEFAULT '', review_json TEXT NOT NULL DEFAULT '', epoch BIGINT NOT NULL DEFAULT 0,
 version BIGINT NOT NULL DEFAULT 0, published BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
 CONSTRAINT idx_paper_guide_step_key UNIQUE(revision_id, step_key)
);
CREATE TABLE paper_guide_progress (
 owner_id VARCHAR(128) NOT NULL, revision_id VARCHAR(80) NOT NULL, section_key TEXT NOT NULL DEFAULT '', block_id TEXT NOT NULL DEFAULT '',
 "offset" INTEGER NOT NULL DEFAULT 0, mode TEXT NOT NULL DEFAULT 'article', updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
 PRIMARY KEY(owner_id, revision_id)
);
CREATE TABLE reading_usage (
 user_id VARCHAR(255) NOT NULL,
 category VARCHAR(32) NOT NULL,
 source_sha256 VARCHAR(64) NOT NULL,
 charged_at TIMESTAMP NOT NULL,
 PRIMARY KEY (user_id, category, source_sha256)
);
CREATE INDEX idx_automatic_reading_usage_day ON reading_usage (user_id, category, charged_at);

-- Keep prior automatic work idempotent after upgrade. Read-only cache hits
-- without a parser attempt or model request do not create study reservations.
INSERT INTO reading_usage (user_id, category, source_sha256, charged_at)
SELECT create_user_id, 'ai_study', payload_json ->> 'source_sha256', MIN(started_at)
FROM async_jobs
WHERE job_type = 'document_reading_preparation' AND resource_type = 'reading_automatic'
  AND started_at IS NOT NULL AND COALESCE(payload_json ->> 'source_sha256', '') <> ''
  AND CAST(COALESCE(result_json ->> 'model_requests', '0') AS INTEGER) > 0
GROUP BY create_user_id, payload_json ->> 'source_sha256';

INSERT INTO reading_usage (user_id, category, source_sha256, charged_at)
SELECT create_user_id, 'pdf_parse', payload_json ->> 'source_sha256', MIN(started_at)
FROM async_jobs
WHERE job_type = 'document_pdf_ir' AND started_at IS NOT NULL
  AND CAST(payload_json ->> 'automatic' AS TEXT) IN ('true', '1')
  AND COALESCE(payload_json ->> 'source_sha256', '') <> ''
GROUP BY create_user_id, payload_json ->> 'source_sha256';

-- Freeze existing run preferences before defaults can change.
-- +migrate Dialect postgres
UPDATE plugin_sessions SET approval_preferences = COALESCE((
    SELECT json_object_agg(step_id, approval_required)::text FROM workflow_approval_preferences
    WHERE user_id = plugin_sessions.create_user_id AND workflow_id = plugin_sessions.plugin_id
), '{}');

-- +migrate Dialect sqlite
UPDATE plugin_sessions SET approval_preferences = COALESCE((
    SELECT json_group_object(step_id, json(CASE WHEN approval_required THEN 'true' ELSE 'false' END)) FROM workflow_approval_preferences
    WHERE user_id = plugin_sessions.create_user_id AND workflow_id = plugin_sessions.plugin_id
), '{}');

-- +migrate Dialect postgres,sqlite
ALTER TABLE plugin_slot_revisions ADD COLUMN ppt_notes_revision_id VARCHAR(36);

ALTER TABLE plugin_revisions ADD COLUMN conversation_session_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN adaptive_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE plugin_sessions ADD COLUMN adaptive_error TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN adaptive_attempt_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE plugin_sessions ADD COLUMN adaptive_version_id VARCHAR(36) NOT NULL DEFAULT '';
CREATE TABLE workflow_conversation_versions (
 source_version_id VARCHAR(36) NOT NULL DEFAULT '',
 source_edit_version BIGINT NOT NULL DEFAULT 0,
 selection VARCHAR(16) NOT NULL DEFAULT 'adopted',
 trial_json TEXT NOT NULL DEFAULT '{}',
 comparison_json TEXT NOT NULL DEFAULT '{}',
 question TEXT NOT NULL DEFAULT '',
 question_step_id VARCHAR(64) NOT NULL DEFAULT '',
 answer TEXT NOT NULL DEFAULT '',
 id VARCHAR(36) PRIMARY KEY,
 session_id VARCHAR(36) NOT NULL,
 ordinal INTEGER NOT NULL,
 display_version VARCHAR(64) NOT NULL,
 base_resource_id VARCHAR(36) NOT NULL,
 revision_id VARCHAR(36) NOT NULL,
 files_json TEXT NOT NULL,
 summary TEXT NOT NULL,
 changes_json TEXT NOT NULL,
 outcome VARCHAR(16) NOT NULL,
 edit_version BIGINT NOT NULL DEFAULT 1,
 has_unvalidated_edits BOOLEAN NOT NULL DEFAULT FALSE,
 published_version VARCHAR(64) NOT NULL DEFAULT '',
 published_revision_id VARCHAR(36) NOT NULL DEFAULT '',
 created_at TIMESTAMP NOT NULL,
 updated_at TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX uk_workflow_conversation_version ON workflow_conversation_versions(session_id, ordinal);

CREATE TABLE workflow_adaptive_runs (
 requirements_json TEXT NOT NULL DEFAULT '[]',
 comparisons INTEGER NOT NULL DEFAULT 0,
 step_evaluation_limit INTEGER NOT NULL DEFAULT 0,
 reassessment_limit INTEGER NOT NULL DEFAULT 0,
 final_evaluation_limit INTEGER NOT NULL DEFAULT 0,
 step_evaluations INTEGER NOT NULL DEFAULT 0,
 reassessments INTEGER NOT NULL DEFAULT 0,
 final_evaluations INTEGER NOT NULL DEFAULT 0,

 session_id VARCHAR(36) PRIMARY KEY,
 criteria_json TEXT NOT NULL,
 evaluation_limit INTEGER NOT NULL,
 adjustment_limit INTEGER NOT NULL,
 execution_limit INTEGER NOT NULL,
 added_node_limit INTEGER NOT NULL,
 evaluations INTEGER NOT NULL,
 adjustments INTEGER NOT NULL,
 extra_executions INTEGER NOT NULL,
 added_nodes INTEGER NOT NULL,
 no_improvement_limit INTEGER NOT NULL,
 no_improvement INTEGER NOT NULL,
 reserved_steps_json TEXT NOT NULL DEFAULT '{}',
 user_recoveries INTEGER NOT NULL DEFAULT 0,
 user_recovery_steps_json TEXT NOT NULL DEFAULT '{}',
 stop_reason VARCHAR(64) NOT NULL,
 result VARCHAR(16) NOT NULL,
 acceptance VARCHAR(32) NOT NULL,
 best_assessment_id VARCHAR(36) NOT NULL,
 last_assessment_id VARCHAR(36) NOT NULL,
 created_at TIMESTAMP NOT NULL,
 updated_at TIMESTAMP NOT NULL
);
CREATE TABLE workflow_adaptive_assessments (
 claim_state_version BIGINT NOT NULL DEFAULT 0,
 boundary_task_id VARCHAR(64) NOT NULL DEFAULT '',
 lease_expires_at TIMESTAMP,
 feedback_json TEXT NOT NULL DEFAULT '{}',
 id VARCHAR(36) PRIMARY KEY,
 session_id VARCHAR(36) NOT NULL,
 task_id VARCHAR(64) NOT NULL,
 version_id VARCHAR(36) NOT NULL,
 revision_id VARCHAR(36) NOT NULL,
 scope VARCHAR(64) NOT NULL,
 phase VARCHAR(16) NOT NULL,
 verdict VARCHAR(32) NOT NULL,
 summary TEXT NOT NULL,
 checks_json TEXT NOT NULL,
 artifacts_json TEXT NOT NULL,
 met INTEGER NOT NULL,
 total INTEGER NOT NULL,
 complete BOOLEAN NOT NULL,
 created_at TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX uk_adaptive_assessment_task ON workflow_adaptive_assessments(session_id,task_id);
CREATE INDEX idx_adaptive_assessment_lease ON workflow_adaptive_assessments(phase, lease_expires_at);

-- Native synchronous callers wait until adaptive terminal processing finishes.
ALTER TABLE plugin_session_steps ADD COLUMN adaptive_boundary_pending BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE plugin_slot_revisions ADD COLUMN restored_from_revision INTEGER;

CREATE TABLE IF NOT EXISTS paper_draft_sections (
    session_id VARCHAR(36) NOT NULL REFERENCES plugin_sessions(id) ON DELETE CASCADE,
    scope_id VARCHAR(64) NOT NULL,
    section_id INTEGER NOT NULL,
    markdown TEXT NOT NULL,
    sha256 VARCHAR(64) NOT NULL,
    metadata TEXT NOT NULL,
    PRIMARY KEY (scope_id, section_id)
);

-- +migrate Dialect postgres,sqlite
ALTER TABLE skill_market_items ADD COLUMN display_i18n JSON NOT NULL DEFAULT '{}';
