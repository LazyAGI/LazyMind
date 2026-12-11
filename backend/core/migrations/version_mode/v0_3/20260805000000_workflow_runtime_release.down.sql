ALTER TABLE plugin_drafts DROP COLUMN authoring_context_json;
ALTER TABLE plugin_drafts DROP COLUMN authoring_request_hash;

DROP TABLE IF EXISTS paper_draft_sections;

ALTER TABLE plugin_session_steps DROP COLUMN adaptive_boundary_pending;
DROP TABLE workflow_adaptive_assessments;
DROP TABLE workflow_adaptive_runs;

-- Preserve historical snapshots, but restore the published baseline for older runtimes.
UPDATE plugin_session_steps SET validity='stale' WHERE session_id IN (
 SELECT session_id FROM workflow_conversation_versions WHERE ordinal > 0
);
UPDATE plugin_slot_revisions SET validity='stale', selected=FALSE WHERE session_id IN (
 SELECT session_id FROM workflow_conversation_versions WHERE ordinal > 0
);
UPDATE plugin_sessions SET
 plugin_revision_id=(SELECT revision_id FROM workflow_conversation_versions WHERE session_id=plugin_sessions.id AND ordinal=0),
 plugin_revision_no=(SELECT r.revision_no FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 plugin_ref=(SELECT p.plugin_ref FROM plugins p JOIN workflow_conversation_versions v ON v.base_resource_id=p.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 plugin_tree_hash=(SELECT r.tree_hash FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 graph_hash=(SELECT r.graph_hash FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 graph_schema_version=(SELECT r.graph_schema_version FROM plugin_revisions r JOIN workflow_conversation_versions v ON v.revision_id=r.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 plugin_remote_root=(SELECT 'remote://' || p.relative_root FROM plugins p JOIN workflow_conversation_versions v ON v.base_resource_id=p.id WHERE v.session_id=plugin_sessions.id AND v.ordinal=0),
 current_step_id='',
 status='stopped'
WHERE id IN (SELECT session_id FROM workflow_conversation_versions WHERE ordinal > 0);
DROP TABLE workflow_conversation_versions;
ALTER TABLE plugin_revisions DROP COLUMN conversation_session_id;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_version_id;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_attempt_id;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_error;
ALTER TABLE plugin_sessions DROP COLUMN adaptive_enabled;

ALTER TABLE plugin_slot_revisions DROP COLUMN restored_from_revision;
DROP TABLE IF EXISTS paper_guide_progress;
DROP TABLE IF EXISTS paper_guide_steps;
DROP TABLE IF EXISTS paper_guide_revisions;
DROP TABLE IF EXISTS paper_guides;

ALTER TABLE plugin_slot_revisions DROP COLUMN ppt_notes_revision_id;
-- +migrate Dialect postgres,sqlite
DROP INDEX IF EXISTS idx_reading_job_source;
DROP INDEX IF EXISTS idx_reading_job_enrollment;
DROP INDEX IF EXISTS idx_reading_job_daily;
DROP INDEX IF EXISTS idx_reading_document_candidates;

ALTER TABLE user_model_provider_group_models DROP COLUMN enabled;
ALTER TABLE user_model_provider_group_models DROP COLUMN model_settings;
ALTER TABLE default_models DROP COLUMN model_settings;
-- +migrate Dialect postgres,sqlite
ALTER TABLE user_model_providers DROP COLUMN logo_data_url;
ALTER TABLE user_model_providers DROP COLUMN request_config;

-- Restore only migration-owned associations. New custom suppliers remain as
-- independent legacy providers; their technical name is restored for old code,
-- with their display name retained on the private credential/model store.
-- +migrate Dialect postgres,sqlite
UPDATE user_model_provider_groups
SET user_model_provider_id = (SELECT b.provider_id FROM model_provider_custom_group_backups b WHERE b.group_id = user_model_provider_groups.id),
    name = (SELECT CASE WHEN user_model_provider_groups.name = b.migrated_name THEN b.name ELSE user_model_provider_groups.name END FROM model_provider_custom_group_backups b WHERE b.group_id = user_model_provider_groups.id),
    base_url = (SELECT CASE WHEN RTRIM(user_model_provider_groups.base_url, '/') = RTRIM(b.migrated_base_url, '/') THEN b.base_url ELSE user_model_provider_groups.base_url END FROM model_provider_custom_group_backups b WHERE b.group_id = user_model_provider_groups.id),
    is_verified = (SELECT CASE WHEN user_model_provider_groups.credential_revision = b.credential_revision AND RTRIM(user_model_provider_groups.base_url, '/') = RTRIM(b.migrated_base_url, '/') THEN b.is_verified ELSE FALSE END FROM model_provider_custom_group_backups b WHERE b.group_id = user_model_provider_groups.id)
WHERE EXISTS (SELECT 1 FROM model_provider_custom_group_backups b
    WHERE b.group_id = user_model_provider_groups.id
      AND (user_model_provider_groups.user_model_provider_id = b.custom_provider_id OR user_model_provider_groups.user_model_provider_id = b.provider_id));

UPDATE user_model_provider_group_models
SET user_model_provider_id = (SELECT g.user_model_provider_id FROM user_model_provider_groups g WHERE g.id = user_model_provider_group_models.user_model_provider_group_id)
WHERE user_model_provider_group_id IN (SELECT group_id FROM model_provider_custom_group_backups)
  AND EXISTS (SELECT 1 FROM user_model_provider_groups g WHERE g.id = user_model_provider_group_models.user_model_provider_group_id AND g.create_user_id = user_model_provider_group_models.create_user_id);

-- Do not revive a stale pre-migration choice after credentials or custom choice
-- changed. IDs and pools survive, allowing manual selection after rollback.
UPDATE user_model_providers
SET name = (SELECT CASE WHEN user_model_providers.name = b.migrated_name THEN b.name ELSE user_model_providers.name END FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id),
    base_url = (SELECT CASE WHEN RTRIM(user_model_providers.base_url, '/') = RTRIM(b.migrated_base_url, '/') THEN b.base_url ELSE user_model_providers.base_url END FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id),
    active_key_group_id = (SELECT CASE WHEN user_model_providers.active_key_revision = b.migrated_key_revision AND NOT EXISTS (
        SELECT 1 FROM model_provider_custom_group_backups gb
        LEFT JOIN user_model_provider_groups g ON g.id = gb.group_id
        LEFT JOIN user_model_providers cp ON cp.id = gb.custom_provider_id
        WHERE gb.provider_id = b.provider_id AND (g.credential_revision <> gb.credential_revision OR COALESCE(cp.active_key_revision, 0) <> 0)
    ) THEN b.active_key_group_id ELSE '' END FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id),
    active_key_id = (SELECT CASE WHEN user_model_providers.active_key_revision = b.migrated_key_revision AND NOT EXISTS (
        SELECT 1 FROM model_provider_custom_group_backups gb
        LEFT JOIN user_model_provider_groups g ON g.id = gb.group_id
        LEFT JOIN user_model_providers cp ON cp.id = gb.custom_provider_id
        WHERE gb.provider_id = b.provider_id AND (g.credential_revision <> gb.credential_revision OR COALESCE(cp.active_key_revision, 0) <> 0)
    ) THEN b.active_key_id ELSE '' END FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id),
    active_key_initialized = (SELECT CASE WHEN user_model_providers.active_key_revision = b.migrated_key_revision AND NOT EXISTS (
        SELECT 1 FROM model_provider_custom_group_backups gb
        LEFT JOIN user_model_provider_groups g ON g.id = gb.group_id
        LEFT JOIN user_model_providers cp ON cp.id = gb.custom_provider_id
        WHERE gb.provider_id = b.provider_id AND (g.credential_revision <> gb.credential_revision OR COALESCE(cp.active_key_revision, 0) <> 0)
    ) THEN b.active_key_initialized ELSE TRUE END FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id),
    active_key_revision = (SELECT CASE WHEN user_model_providers.active_key_revision = b.migrated_key_revision THEN b.active_key_revision ELSE user_model_providers.active_key_revision END FROM model_provider_custom_parent_backups b WHERE b.provider_id = user_model_providers.id)
WHERE id IN (SELECT provider_id FROM model_provider_custom_parent_backups);

UPDATE user_model_provider_groups SET is_verified = FALSE
WHERE user_model_provider_id IN (SELECT p.id FROM user_model_providers p JOIN model_provider_custom_parent_backups b ON b.provider_id = p.id WHERE p.active_key_initialized = TRUE AND p.active_key_id = '' AND b.active_key_id <> '');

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

DELETE FROM user_model_providers
WHERE id IN (SELECT custom_provider_id FROM model_provider_custom_group_backups WHERE custom_provider_id <> '')
  AND NOT EXISTS (SELECT 1 FROM user_model_provider_groups g WHERE g.user_model_provider_id = user_model_providers.id)
  AND NOT EXISTS (SELECT 1 FROM user_model_provider_group_models m WHERE m.user_model_provider_id = user_model_providers.id);

-- Synthetic source IDs allow post-up custom suppliers to survive the old
-- one-catalog-copy unique index. Group display names and all runtime data remain.
UPDATE user_model_providers SET default_model_provider_id = id,
    name = CASE WHEN protocol_name <> '' THEN protocol_name ELSE name END
WHERE is_custom = TRUE;
DROP TABLE model_provider_custom_group_backups;
DROP TABLE model_provider_custom_parent_backups;
DROP INDEX IF EXISTS uk_user_model_providers_user_default_provider;
ALTER TABLE user_model_providers DROP COLUMN protocol_name;
ALTER TABLE user_model_providers DROP COLUMN is_custom;
-- +migrate Dialect postgres
CREATE UNIQUE INDEX uk_user_model_providers_user_default_provider ON user_model_providers (create_user_id, default_model_provider_id);

-- Saved pools are retained when reverting the selection preference.
-- +migrate Dialect postgres,sqlite
ALTER TABLE user_model_providers DROP COLUMN active_key_revision;
ALTER TABLE user_model_providers DROP COLUMN active_key_initialized;
ALTER TABLE user_model_providers DROP COLUMN active_key_id;
ALTER TABLE user_model_providers DROP COLUMN active_key_group_id;

-- +migrate Dialect postgres,sqlite
UPDATE user_model_providers SET base_url = (
    SELECT b.base_url FROM model_provider_endpoint_backups b WHERE b.row_kind = 'provider' AND b.row_id = user_model_providers.id
) WHERE id IN (SELECT row_id FROM model_provider_endpoint_backups WHERE row_kind = 'provider');
UPDATE user_model_provider_groups
SET base_url = (SELECT b.base_url FROM model_provider_endpoint_backups b WHERE b.row_kind = 'connection' AND b.row_id = user_model_provider_groups.id),
    is_verified = (SELECT CASE WHEN b.credential_revision = user_model_provider_groups.credential_revision THEN b.is_verified ELSE FALSE END FROM model_provider_endpoint_backups b WHERE b.row_kind = 'connection' AND b.row_id = user_model_provider_groups.id)
WHERE id IN (SELECT row_id FROM model_provider_endpoint_backups WHERE row_kind = 'connection');
-- Re-upload restored URLs when cloud backup is enabled.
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
WHERE a.backup_enabled = TRUE
ON CONFLICT (cloud_issuer, cloud_account_id, local_provider_group_id) DO UPDATE SET
    local_credential_revision = excluded.local_credential_revision,
    operation = 'upsert', backup_state = 'pending', attempt_count = 0,
    next_attempt_at = CURRENT_TIMESTAMP, last_error_code = 0, updated_at = CURRENT_TIMESTAMP;
DROP TABLE model_provider_endpoint_backups;

-- +migrate Dialect *
DROP TABLE IF EXISTS academic_paper_contents;
DROP TABLE IF EXISTS academic_handoffs;
DROP TABLE IF EXISTS academic_expansion_rounds;
DROP TABLE IF EXISTS academic_expansions;
DROP TABLE IF EXISTS academic_user_paper_states;
DROP TABLE IF EXISTS academic_document_states;

-- +migrate Dialect postgres,sqlite
DROP INDEX IF EXISTS uk_conversation_followups_idempotency;
DROP INDEX IF EXISTS idx_conversation_followups_queue;
DROP TABLE IF EXISTS conversation_followups;

DROP TABLE IF EXISTS document_folder_nodes;
DROP TABLE IF EXISTS document_folder_inventories;

-- +migrate Dialect *
DROP TABLE IF EXISTS task_attempt_timings;
DROP TABLE IF EXISTS task_execution_timings;

-- +migrate Dialect postgres,sqlite
DROP TABLE IF EXISTS paper_library_legacy_states;
DROP TABLE IF EXISTS paper_libraries;
DROP TABLE IF EXISTS paper_library_attachments;
DROP TABLE IF EXISTS paper_library_notes;
DROP TABLE IF EXISTS paper_library_entries;
DROP TABLE IF EXISTS paper_library_folders;
DROP TABLE rejected_document_publications;
DROP TABLE document_ownership_backfills;

-- +migrate Dialect postgres
DROP TRIGGER knowledge_dataset_membership_version ON documents;
DROP TRIGGER knowledge_document_version ON documents;
DROP FUNCTION knowledge_dataset_membership_version();
DROP FUNCTION knowledge_document_version();
-- +migrate Dialect sqlite
DROP TRIGGER knowledge_dataset_membership_update;
DROP TRIGGER knowledge_dataset_membership_delete;
DROP TRIGGER knowledge_dataset_membership_insert;
DROP TRIGGER knowledge_document_version;

-- +migrate Dialect postgres,sqlite
DROP TABLE resource_operation_receipts;
ALTER TABLE documents DROP COLUMN resource_version;
ALTER TABLE datasets DROP COLUMN resource_version;
ALTER TABLE datasets DROP COLUMN scene;

-- +migrate Dialect postgres,sqlite
DROP INDEX IF EXISTS idx_user_environment_variables_deleted_at;
DROP INDEX IF EXISTS idx_user_env_user_enabled;
DROP INDEX IF EXISTS idx_user_env_user_name_active;
DROP TABLE IF EXISTS user_environment_variables;
UPDATE conversation_workspace_bindings SET
    permission_mode = COALESCE((SELECT NULLIF(permission_mode, '') FROM conversations WHERE id = conversation_id), permission_mode),
    permission_version = COALESCE((SELECT NULLIF(permission_version, 0) FROM conversations WHERE id = conversation_id), permission_version);
ALTER TABLE conversations DROP COLUMN permission_version;
ALTER TABLE conversations DROP COLUMN permission_mode;
ALTER TABLE user_chat_settings DROP COLUMN permission_version;
ALTER TABLE user_chat_settings DROP COLUMN default_permission_mode;
DROP TABLE IF EXISTS tool_configuration_actions;
ALTER TABLE mcp_servers DROP COLUMN discovery_enabled;

-- Personal MCP authentication mode. Existing encrypted headers remain compatible.
ALTER TABLE mcp_servers DROP COLUMN auth_type;
DROP TABLE IF EXISTS external_agent_skill_sources;
DROP TABLE IF EXISTS external_agent_workflow_tasks;
DROP TABLE IF EXISTS document_publication_bindings;
DROP TABLE IF EXISTS document_publication_operations;
DROP TABLE IF EXISTS workflow_host_actions;
DROP TABLE IF EXISTS workflow_review_checkpoints;
ALTER TABLE plugin_session_steps DROP COLUMN submission_hash;
ALTER TABLE plugin_session_steps DROP COLUMN executor_host;
ALTER TABLE plugin_session_steps DROP COLUMN review_required;
ALTER TABLE plugin_sessions DROP COLUMN control_binding_json;
ALTER TABLE plugin_sessions DROP COLUMN control_protocol;

-- +migrate Dialect postgres
DROP INDEX IF EXISTS public.idx_conversation_workspace_bindings_workspace;
DROP TABLE IF EXISTS public.conversation_workspace_bindings;
DROP INDEX IF EXISTS public.idx_local_workspaces_user_recent;
DROP TABLE IF EXISTS public.local_workspaces;

-- +migrate Dialect sqlite
DROP INDEX IF EXISTS idx_conversation_workspace_bindings_workspace;
DROP TABLE IF EXISTS conversation_workspace_bindings;
DROP INDEX IF EXISTS idx_local_workspaces_user_recent;
DROP TABLE IF EXISTS local_workspaces;

-- +migrate Dialect postgres
DROP TABLE IF EXISTS conversation_tool_grants;
-- +migrate Dialect sqlite
DROP TABLE IF EXISTS conversation_tool_grants;

-- Artifact V2 metadata baseline. Product write paths stay behind feature flags.
-- +migrate Dialect postgres
DROP TRIGGER IF EXISTS artifact_revisions_no_update ON artifact_revisions;
DROP FUNCTION IF EXISTS artifact_revisions_immutable();
DROP TABLE IF EXISTS artifact_event_outbox;
DROP TABLE IF EXISTS artifact_idempotency;
DROP TABLE IF EXISTS artifact_dependencies;
DROP TABLE IF EXISTS artifact_bindings;
DROP TABLE IF EXISTS artifact_heads;
DROP TABLE IF EXISTS artifact_revisions;
DROP TABLE IF EXISTS artifact_blobs;
DROP TABLE IF EXISTS artifacts;

-- +migrate Dialect sqlite
DROP TRIGGER IF EXISTS artifact_revisions_no_update;
DROP TABLE IF EXISTS artifact_event_outbox;
DROP TABLE IF EXISTS artifact_idempotency;
DROP TABLE IF EXISTS artifact_dependencies;
DROP TABLE IF EXISTS artifact_bindings;
DROP TABLE IF EXISTS artifact_heads;
DROP TABLE IF EXISTS artifact_revisions;
DROP TABLE IF EXISTS artifact_blobs;
DROP TABLE IF EXISTS artifacts;

-- +migrate Dialect postgres,sqlite
DROP TABLE IF EXISTS external_capability_invocations;
DROP TABLE IF EXISTS external_capability_grants;
DROP TABLE IF EXISTS conversation_fork_requests;
DROP TABLE IF EXISTS conversation_fork_origins;
DROP INDEX IF EXISTS idx_vocabulary_review_session_word;
DROP INDEX IF EXISTS idx_vocabulary_review_sessions_active;

-- These columns are introduced by the current mainline release and must be
-- removed when rolling the aggregate back to the previous release.
-- +migrate Dialect postgres,sqlite
ALTER TABLE user_model_provider_group_models DROP COLUMN max_output_tokens;
ALTER TABLE user_model_provider_group_models DROP COLUMN input_token_limit;
ALTER TABLE user_model_provider_group_models DROP COLUMN vision;
ALTER TABLE default_models DROP COLUMN vision;

-- +migrate Dialect postgres
ALTER TABLE plugin_sessions DROP COLUMN last_stopped_at;
ALTER TABLE plugin_human_artifacts DROP COLUMN IF EXISTS draft_version;
DROP TABLE IF EXISTS conversation_organizer_changes;
DROP TABLE IF EXISTS conversation_organizer_candidates;
DROP TABLE IF EXISTS conversation_organizer_snapshot_items;
DROP TABLE IF EXISTS conversation_organizer_runs;
DROP TABLE IF EXISTS conversation_group_states;
DROP TABLE IF EXISTS conversation_group_members;
DROP TABLE IF EXISTS conversation_groups;
DROP TABLE IF EXISTS public.workflow_approval_preferences;
DROP INDEX IF EXISTS idx_user_selected_cloud_models_public_key;
DROP TABLE IF EXISTS user_selected_cloud_models;
ALTER TABLE conversations DROP COLUMN IF EXISTS chat_model_source;
DROP INDEX IF EXISTS idx_credential_backup_outbox_due;
DROP TABLE IF EXISTS credential_backup_outbox;
DROP TABLE IF EXISTS cloud_credential_bindings;
DROP TABLE IF EXISTS cloud_credential_vault_accounts;
DROP TABLE IF EXISTS cloud_resource_bindings;
ALTER TABLE user_model_provider_groups DROP COLUMN IF EXISTS credential_revision;
ALTER TABLE public.task_center_tasks DROP CONSTRAINT IF EXISTS chk_tct_task_type;
UPDATE public.task_center_tasks SET task_type = 'plugin_run' WHERE task_type = 'workflow_run';
ALTER TABLE public.task_center_tasks
    ADD CONSTRAINT chk_tct_task_type
    CHECK (((task_type)::text = ANY (ARRAY[
        'plugin_run'::text,
        'background_chat'::text,
        'scheduled'::text
    ])));

DROP INDEX IF EXISTS public.idx_skill_revision_distributions_archive;
DROP TABLE IF EXISTS public.skill_revision_distributions;
DROP INDEX IF EXISTS public.idx_skill_distribution_bindings_uid;
DROP TABLE IF EXISTS public.skill_distribution_bindings;
DROP INDEX IF EXISTS public.idx_skill_distribution_entries_blob;
DROP TABLE IF EXISTS public.skill_distribution_entries;
DROP INDEX IF EXISTS public.idx_skill_distribution_artifacts_uid_version;
DROP TABLE IF EXISTS public.skill_distribution_artifacts;
UPDATE public.conversations AS conversation
SET enable_plugin = CASE
        WHEN (SELECT backup.enable_plugin_was_null
              FROM public.conversation_policy_snapshot_backups AS backup
              WHERE backup.conversation_id = conversation.id) THEN NULL
        ELSE conversation.enable_plugin
    END,
    plugin_mode = CASE
        WHEN (SELECT backup.plugin_mode_was_null
              FROM public.conversation_policy_snapshot_backups AS backup
              WHERE backup.conversation_id = conversation.id) THEN NULL
        ELSE conversation.plugin_mode
    END,
    enable_subagent = CASE
        WHEN (SELECT backup.enable_subagent_was_null
              FROM public.conversation_policy_snapshot_backups AS backup
              WHERE backup.conversation_id = conversation.id) THEN NULL
        ELSE conversation.enable_subagent
    END
WHERE EXISTS (
    SELECT 1 FROM public.conversation_policy_snapshot_backups AS backup
    WHERE backup.conversation_id = conversation.id
 );
DROP TABLE IF EXISTS public.conversation_policy_snapshot_backups;

DROP TABLE IF EXISTS writer_download_conversions;
DROP INDEX IF EXISTS idx_multi_answers_chat_histories_run_id;
ALTER TABLE multi_answers_chat_histories DROP COLUMN IF EXISTS run_terminal;
ALTER TABLE multi_answers_chat_histories DROP COLUMN IF EXISTS run_status;
ALTER TABLE multi_answers_chat_histories DROP COLUMN IF EXISTS run_id;
DROP INDEX IF EXISTS idx_chat_histories_run_id;
ALTER TABLE chat_histories DROP COLUMN IF EXISTS run_terminal;
ALTER TABLE chat_histories DROP COLUMN IF EXISTS run_status;
ALTER TABLE chat_histories DROP COLUMN IF EXISTS run_id;
DROP INDEX IF EXISTS idx_chat_histories_conversation_seq;
DROP TABLE IF EXISTS agent_invocations;
ALTER TABLE conversations
    DROP COLUMN IF EXISTS thinking_depth,
    DROP COLUMN IF EXISTS chat_executor;
ALTER TABLE user_ui_preferences
    DROP COLUMN IF EXISTS workflow_trust_notice_dismissed,
    DROP COLUMN IF EXISTS performance_stats_enabled,
    DROP COLUMN IF EXISTS sensitive_word_filter_enabled,
    DROP COLUMN IF EXISTS document_parsing_enabled,
    DROP COLUMN IF EXISTS document_directories_enabled,
    DROP COLUMN IF EXISTS document_directories_generation,
    DROP COLUMN IF EXISTS workflows_enabled,
    DROP COLUMN IF EXISTS mcp_enabled,
    DROP COLUMN IF EXISTS skills_enabled,
    DROP COLUMN IF EXISTS schedules_enabled,
    DROP COLUMN IF EXISTS task_center_enabled;
ALTER TABLE sub_agent_tasks DROP COLUMN IF EXISTS writing_subtasks;
ALTER TABLE sub_agent_tasks DROP COLUMN IF EXISTS sources;
ALTER TABLE plugin_transition_commands DROP COLUMN IF EXISTS retry_origin;
DROP TABLE IF EXISTS external_agent_operations;
DROP TABLE IF EXISTS external_chat_hosts;
DROP TABLE IF EXISTS external_chat_run_events;
DROP TABLE IF EXISTS external_agent_runs;
DROP TABLE IF EXISTS external_agent_sessions;
DROP TABLE IF EXISTS external_agent_bindings;
DROP TABLE IF EXISTS public.episode_memories;
DROP TABLE IF EXISTS public.memory_current_entries;
DROP INDEX IF EXISTS public.idx_chat_histories_algorithm_create_time;
ALTER TABLE public.chat_histories DROP COLUMN IF EXISTS algorithm_id;
DROP INDEX IF EXISTS idx_plugin_drafts_user_trash;
DROP INDEX IF EXISTS idx_plugin_drafts_user_plugin_id;
CREATE UNIQUE INDEX IF NOT EXISTS idx_plugin_drafts_user_plugin_id
    ON plugin_drafts(created_by, plugin_id) WHERE plugin_id != '';
ALTER TABLE task_center_tasks DROP COLUMN IF EXISTS archived_reason;
ALTER TABLE skills DROP COLUMN IF EXISTS trash_expires_at;
ALTER TABLE plugin_drafts DROP COLUMN IF EXISTS published_status_before_trash;
ALTER TABLE plugin_drafts DROP COLUMN IF EXISTS trash_expires_at;
ALTER TABLE plugin_drafts DROP COLUMN IF EXISTS deleted_at;
DROP INDEX IF EXISTS idx_conversations_user_archive_folder;
DROP INDEX IF EXISTS idx_conversations_user_lifecycle;
DROP INDEX IF EXISTS idx_conversations_user_pinned_history;
DROP INDEX IF EXISTS idx_conversations_parent_relation;
DROP INDEX IF EXISTS idx_conversations_ephemeral_expiry;
DROP INDEX IF EXISTS idx_conversations_user_source;
DROP INDEX IF EXISTS idx_conversations_user_ephemeral_history;
DROP TABLE IF EXISTS conversation_archive_folders;
ALTER TABLE conversations DROP CONSTRAINT IF EXISTS chk_conversations_relation_type;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_context;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_selected_text;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_seq;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_history_id;
ALTER TABLE conversations DROP COLUMN IF EXISTS relation_type;
ALTER TABLE conversations DROP COLUMN IF EXISTS parent_conversation_id;
ALTER TABLE conversations DROP COLUMN IF EXISTS chat_model_version;
ALTER TABLE conversations DROP COLUMN IF EXISTS chat_model_snapshot;
ALTER TABLE conversations DROP COLUMN IF EXISTS chat_model_id;
ALTER TABLE conversations DROP COLUMN IF EXISTS chat_model_mode;
ALTER TABLE conversations DROP COLUMN IF EXISTS unpinned_history_order;
ALTER TABLE conversations DROP COLUMN IF EXISTS history_order;
ALTER TABLE conversations DROP COLUMN IF EXISTS pinned_at;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_display_name;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_document_id;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_dataset_id;
ALTER TABLE conversations DROP COLUMN IF EXISTS source_type;
ALTER TABLE conversations DROP COLUMN IF EXISTS ephemeral_expires_at;
ALTER TABLE conversations DROP COLUMN IF EXISTS is_ephemeral;
ALTER TABLE conversations DROP COLUMN IF EXISTS archive_folder_id;
ALTER TABLE conversations DROP COLUMN IF EXISTS trash_expires_at;
ALTER TABLE conversations DROP COLUMN IF EXISTS archived_at;
ALTER TABLE plugin_drafts DROP COLUMN IF EXISTS driver_content;
ALTER TABLE plugin_attempt_input_bindings
    DROP COLUMN IF EXISTS content_hash,
    DROP COLUMN IF EXISTS source_revision,
    DROP COLUMN IF EXISTS source_id,
    DROP COLUMN IF EXISTS source_type;
DROP TABLE IF EXISTS workflow_input_bindings;
DROP TABLE IF EXISTS workflow_input_resources;
DROP TABLE IF EXISTS workflow_outbox;
DROP INDEX IF EXISTS idx_plugin_session_steps_claim;
ALTER TABLE plugin_session_steps
    DROP COLUMN IF EXISTS result_json,
    DROP COLUMN IF EXISTS terminal_code,
    DROP COLUMN IF EXISTS progress_json,
    DROP COLUMN IF EXISTS heartbeat_at,
    DROP COLUMN IF EXISTS lease_expires_at,
    DROP COLUMN IF EXISTS fencing_generation,
    DROP COLUMN IF EXISTS lease_token,
    DROP COLUMN IF EXISTS lease_owner;
DROP TABLE IF EXISTS workflow_events;
DROP TABLE IF EXISTS workflow_commands;
DROP TABLE IF EXISTS workflow_preparations;
DROP INDEX IF EXISTS idx_plugins_source_skill;
ALTER TABLE plugins
    DROP COLUMN IF EXISTS source_draft_id,
    DROP COLUMN IF EXISTS source_skill_tree_hash,
    DROP COLUMN IF EXISTS source_skill_revision_no,
    DROP COLUMN IF EXISTS source_skill_revision_id,
    DROP COLUMN IF EXISTS source_skill_name,
    DROP COLUMN IF EXISTS source_skill_id;
DROP INDEX IF EXISTS idx_plugin_sessions_origin;
ALTER TABLE plugin_sessions
    DROP COLUMN IF EXISTS approval_preferences,
    DROP COLUMN IF EXISTS approval_mode,
    DROP COLUMN IF EXISTS workflow_mode,
    DROP COLUMN IF EXISTS controller_host,
    DROP COLUMN IF EXISTS origin_ref,
    DROP COLUMN IF EXISTS origin_host;
ALTER TABLE user_plugin_settings DROP COLUMN IF EXISTS call_mode;
ALTER TABLE public.user_chat_settings
    DROP COLUMN IF EXISTS enable_tool_retrieval,
    DROP COLUMN IF EXISTS quick_question_defaults,
    DROP COLUMN IF EXISTS new_task_defaults;
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'user_chat_settings'
          AND column_name = 'enable_workflow'
    ) AND NOT EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'user_chat_settings'
          AND column_name = 'enable_plugin'
    ) THEN
        ALTER TABLE public.user_chat_settings RENAME COLUMN enable_workflow TO enable_plugin;
    ELSIF NOT EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'user_chat_settings'
          AND column_name = 'enable_plugin'
    ) THEN
        ALTER TABLE public.user_chat_settings ADD COLUMN enable_plugin BOOLEAN NOT NULL DEFAULT TRUE;
    END IF;
END $$;

-- +migrate Dialect sqlite
ALTER TABLE plugin_sessions DROP COLUMN last_stopped_at;
DROP TABLE IF EXISTS workflow_approval_preferences;
DROP INDEX IF EXISTS idx_user_selected_cloud_models_public_key;
DROP TABLE IF EXISTS user_selected_cloud_models;
ALTER TABLE conversations DROP COLUMN chat_model_source;
DROP INDEX IF EXISTS idx_credential_backup_outbox_due;
DROP TABLE IF EXISTS credential_backup_outbox;
DROP TABLE IF EXISTS cloud_credential_bindings;
DROP TABLE IF EXISTS cloud_credential_vault_accounts;
DROP TABLE IF EXISTS cloud_resource_bindings;
ALTER TABLE user_model_provider_groups DROP COLUMN credential_revision;
UPDATE task_center_tasks SET task_type = 'plugin_run' WHERE task_type = 'workflow_run';

DROP INDEX IF EXISTS `idx_skill_revision_distributions_archive`;
DROP TABLE IF EXISTS `skill_revision_distributions`;
DROP INDEX IF EXISTS `idx_skill_distribution_bindings_uid`;
DROP TABLE IF EXISTS `skill_distribution_bindings`;
DROP INDEX IF EXISTS `idx_skill_distribution_entries_blob`;
DROP TABLE IF EXISTS `skill_distribution_entries`;
DROP INDEX IF EXISTS `idx_skill_distribution_artifacts_uid_version`;
DROP TABLE IF EXISTS `skill_distribution_artifacts`;
UPDATE conversations
SET enable_plugin = CASE
        WHEN (SELECT backup.enable_plugin_was_null
              FROM conversation_policy_snapshot_backups AS backup
              WHERE backup.conversation_id = conversations.id) THEN NULL
        ELSE enable_plugin
    END,
    plugin_mode = CASE
        WHEN (SELECT backup.plugin_mode_was_null
              FROM conversation_policy_snapshot_backups AS backup
              WHERE backup.conversation_id = conversations.id) THEN NULL
        ELSE plugin_mode
    END,
    enable_subagent = CASE
        WHEN (SELECT backup.enable_subagent_was_null
              FROM conversation_policy_snapshot_backups AS backup
              WHERE backup.conversation_id = conversations.id) THEN NULL
        ELSE enable_subagent
    END
 WHERE id IN (SELECT conversation_id FROM conversation_policy_snapshot_backups);
DROP TABLE IF EXISTS conversation_policy_snapshot_backups;

DROP TABLE IF EXISTS writer_download_conversions;
DROP INDEX IF EXISTS idx_multi_answers_chat_histories_run_id;
ALTER TABLE multi_answers_chat_histories DROP COLUMN run_terminal;
ALTER TABLE multi_answers_chat_histories DROP COLUMN run_status;
ALTER TABLE multi_answers_chat_histories DROP COLUMN run_id;
DROP INDEX IF EXISTS idx_chat_histories_run_id;
ALTER TABLE chat_histories DROP COLUMN run_terminal;
ALTER TABLE chat_histories DROP COLUMN run_status;
ALTER TABLE chat_histories DROP COLUMN run_id;
DROP INDEX IF EXISTS idx_chat_histories_conversation_seq;
DROP TABLE IF EXISTS agent_invocations;
ALTER TABLE conversations DROP COLUMN thinking_depth;
ALTER TABLE conversations DROP COLUMN chat_executor;
ALTER TABLE user_ui_preferences DROP COLUMN workflow_trust_notice_dismissed;
ALTER TABLE user_ui_preferences DROP COLUMN performance_stats_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN sensitive_word_filter_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN document_parsing_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN document_directories_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN document_directories_generation;
ALTER TABLE user_ui_preferences DROP COLUMN workflows_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN mcp_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN skills_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN schedules_enabled;
ALTER TABLE user_ui_preferences DROP COLUMN task_center_enabled;
ALTER TABLE sub_agent_tasks DROP COLUMN writing_subtasks;
ALTER TABLE sub_agent_tasks DROP COLUMN sources;
ALTER TABLE plugin_transition_commands DROP COLUMN retry_origin;
DROP TABLE IF EXISTS external_agent_operations;
DROP TABLE IF EXISTS external_chat_hosts;
DROP TABLE IF EXISTS external_chat_run_events;
DROP TABLE IF EXISTS external_agent_runs;
DROP TABLE IF EXISTS external_agent_sessions;
DROP TABLE IF EXISTS external_agent_bindings;
DROP TABLE IF EXISTS episode_memories;
DROP TABLE IF EXISTS memory_current_entries;
DROP INDEX IF EXISTS idx_chat_histories_algorithm_create_time;
ALTER TABLE chat_histories DROP COLUMN algorithm_id;
DROP INDEX IF EXISTS idx_plugin_drafts_user_trash;
DROP INDEX IF EXISTS idx_plugin_drafts_user_plugin_id;
CREATE UNIQUE INDEX IF NOT EXISTS idx_plugin_drafts_user_plugin_id
    ON plugin_drafts(created_by, plugin_id) WHERE plugin_id != '';
ALTER TABLE task_center_tasks DROP COLUMN archived_reason;
ALTER TABLE skills DROP COLUMN trash_expires_at;
ALTER TABLE plugin_drafts DROP COLUMN published_status_before_trash;
ALTER TABLE plugin_drafts DROP COLUMN trash_expires_at;
ALTER TABLE plugin_drafts DROP COLUMN deleted_at;
DROP INDEX IF EXISTS idx_conversations_user_archive_folder;
DROP INDEX IF EXISTS idx_conversations_user_lifecycle;
DROP INDEX IF EXISTS idx_conversations_user_pinned_history;
DROP INDEX IF EXISTS idx_conversations_parent_relation;
DROP INDEX IF EXISTS idx_conversations_ephemeral_expiry;
DROP INDEX IF EXISTS idx_conversations_user_source;
DROP INDEX IF EXISTS idx_conversations_user_ephemeral_history;
DROP TABLE IF EXISTS conversation_archive_folders;
ALTER TABLE conversations DROP COLUMN source_context;
ALTER TABLE conversations DROP COLUMN source_selected_text;
ALTER TABLE conversations DROP COLUMN source_seq;
ALTER TABLE conversations DROP COLUMN source_history_id;
ALTER TABLE conversations DROP COLUMN relation_type;
ALTER TABLE conversations DROP COLUMN parent_conversation_id;
ALTER TABLE conversations DROP COLUMN chat_model_version;
ALTER TABLE conversations DROP COLUMN chat_model_snapshot;
ALTER TABLE conversations DROP COLUMN chat_model_id;
ALTER TABLE conversations DROP COLUMN chat_model_mode;
ALTER TABLE conversations DROP COLUMN unpinned_history_order;
ALTER TABLE conversations DROP COLUMN history_order;
ALTER TABLE conversations DROP COLUMN pinned_at;
ALTER TABLE conversations DROP COLUMN source_display_name;
ALTER TABLE conversations DROP COLUMN source_document_id;
ALTER TABLE conversations DROP COLUMN source_dataset_id;
ALTER TABLE conversations DROP COLUMN source_type;
ALTER TABLE conversations DROP COLUMN ephemeral_expires_at;
ALTER TABLE conversations DROP COLUMN is_ephemeral;
ALTER TABLE conversations DROP COLUMN archive_folder_id;
ALTER TABLE conversations DROP COLUMN trash_expires_at;
ALTER TABLE conversations DROP COLUMN archived_at;
ALTER TABLE plugin_drafts DROP COLUMN driver_content;
ALTER TABLE plugin_attempt_input_bindings DROP COLUMN content_hash;
ALTER TABLE plugin_attempt_input_bindings DROP COLUMN source_revision;
ALTER TABLE plugin_attempt_input_bindings DROP COLUMN source_id;
ALTER TABLE plugin_attempt_input_bindings DROP COLUMN source_type;
DROP TABLE IF EXISTS workflow_input_bindings;
DROP TABLE IF EXISTS workflow_input_resources;
DROP TABLE IF EXISTS workflow_outbox;
DROP INDEX IF EXISTS idx_plugin_session_steps_claim;
ALTER TABLE plugin_session_steps DROP COLUMN result_json;
ALTER TABLE plugin_session_steps DROP COLUMN terminal_code;
ALTER TABLE plugin_session_steps DROP COLUMN progress_json;
ALTER TABLE plugin_session_steps DROP COLUMN heartbeat_at;
ALTER TABLE plugin_session_steps DROP COLUMN lease_expires_at;
ALTER TABLE plugin_session_steps DROP COLUMN fencing_generation;
ALTER TABLE plugin_session_steps DROP COLUMN lease_token;
ALTER TABLE plugin_session_steps DROP COLUMN lease_owner;
DROP TABLE IF EXISTS workflow_events;
DROP TABLE IF EXISTS workflow_commands;
DROP TABLE IF EXISTS workflow_preparations;
DROP INDEX IF EXISTS idx_plugins_source_skill;
ALTER TABLE plugins DROP COLUMN source_draft_id;
ALTER TABLE plugins DROP COLUMN source_skill_tree_hash;
ALTER TABLE plugins DROP COLUMN source_skill_revision_no;
ALTER TABLE plugins DROP COLUMN source_skill_revision_id;
ALTER TABLE plugins DROP COLUMN source_skill_name;
ALTER TABLE plugins DROP COLUMN source_skill_id;
DROP INDEX IF EXISTS idx_plugin_sessions_origin;
ALTER TABLE plugin_sessions DROP COLUMN approval_preferences;
ALTER TABLE plugin_sessions DROP COLUMN approval_mode;
ALTER TABLE plugin_sessions DROP COLUMN workflow_mode;
ALTER TABLE plugin_sessions DROP COLUMN controller_host;
ALTER TABLE plugin_sessions DROP COLUMN origin_ref;
ALTER TABLE plugin_sessions DROP COLUMN origin_host;
ALTER TABLE user_plugin_settings DROP COLUMN call_mode;
ALTER TABLE user_chat_settings DROP COLUMN quick_question_defaults;
ALTER TABLE user_chat_settings DROP COLUMN new_task_defaults;
ALTER TABLE user_chat_settings DROP COLUMN enable_tool_retrieval;
CREATE TABLE IF NOT EXISTS user_chat_settings_next (
    user_id varchar(255),
    enable_plugin numeric NOT NULL DEFAULT true,
    plugin_mode varchar(16) NOT NULL DEFAULT "dynamic",
    enable_subagent numeric NOT NULL DEFAULT true,
    updated_at datetime NOT NULL,
    PRIMARY KEY (user_id)
);
DELETE FROM user_chat_settings_next;
INSERT INTO user_chat_settings_next (user_id, enable_plugin, plugin_mode, enable_subagent, updated_at)
SELECT user_id, enable_workflow, plugin_mode, enable_subagent, updated_at FROM user_chat_settings;
DROP TABLE user_chat_settings;
ALTER TABLE user_chat_settings_next RENAME TO user_chat_settings;

-- +migrate Dialect postgres
DROP INDEX IF EXISTS public.idx_knowledge_market_installs_user;
DROP TABLE IF EXISTS public.knowledge_market_installs;
DROP INDEX IF EXISTS public.idx_knowledge_market_items_category_status;
DROP TABLE IF EXISTS public.knowledge_market_items;

-- +migrate Dialect sqlite
DROP INDEX IF EXISTS `idx_knowledge_market_installs_user`;
DROP TABLE IF EXISTS `knowledge_market_installs`;
DROP INDEX IF EXISTS `idx_knowledge_market_items_category_status`;
DROP TABLE IF EXISTS `knowledge_market_items`;

-- +migrate Dialect postgres,sqlite
DROP TABLE IF EXISTS conversation_result_reads;
DROP TABLE IF EXISTS conversation_result_read_state;

-- +migrate Dialect postgres
DROP INDEX IF EXISTS public.uk_dataset_user_states_user_dataset;
DROP TABLE IF EXISTS public.dataset_user_states;

-- +migrate Dialect sqlite
DROP INDEX IF EXISTS uk_dataset_user_states_user_dataset;
DROP TABLE IF EXISTS dataset_user_states;

-- +migrate Dialect postgres
ALTER TABLE public.user_model_provider_group_models
    DROP COLUMN IF EXISTS free_auto_select_base_urls;
ALTER TABLE public.user_model_provider_group_models
    DROP COLUMN IF EXISTS free_auto_select_priority;
ALTER TABLE public.default_models
    DROP COLUMN IF EXISTS free_auto_select_base_urls;
ALTER TABLE public.default_models
    DROP COLUMN IF EXISTS free_auto_select_priority;

-- +migrate Dialect sqlite
ALTER TABLE user_model_provider_group_models
    DROP COLUMN free_auto_select_base_urls;
ALTER TABLE user_model_provider_group_models
    DROP COLUMN free_auto_select_priority;
ALTER TABLE default_models
    DROP COLUMN free_auto_select_base_urls;
ALTER TABLE default_models
    DROP COLUMN free_auto_select_priority;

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
-- Partial unique indexes allowed a live skill to reuse a trashed name or
-- relative_root. Restore the historical full unique indexes by removing those
-- colliding trashed rows first.
DROP INDEX IF EXISTS uk_skills_owner_identity;
DROP INDEX IF EXISTS uk_skills_owner_relative_root;
DELETE FROM skills
WHERE id IN (
    SELECT id FROM (
        SELECT trashed.id
        FROM skills AS trashed
        INNER JOIN skills AS live
            ON live.deleted_at IS NULL
            AND live.owner_user_id = trashed.owner_user_id
            AND live.category = trashed.category
            AND live.skill_name = trashed.skill_name
        WHERE trashed.deleted_at IS NOT NULL
    ) AS identity_conflicts
);
DELETE FROM skills
WHERE id IN (
    SELECT id FROM (
        SELECT trashed.id
        FROM skills AS trashed
        INNER JOIN skills AS live
            ON live.deleted_at IS NULL
            AND live.owner_user_id = trashed.owner_user_id
            AND live.relative_root = trashed.relative_root
        WHERE trashed.deleted_at IS NOT NULL
    ) AS relative_root_conflicts
);
CREATE UNIQUE INDEX uk_skills_owner_identity
    ON skills(owner_user_id, category, skill_name);
CREATE UNIQUE INDEX uk_skills_owner_relative_root
    ON skills(owner_user_id, relative_root);

-- +migrate Dialect postgres
DROP INDEX IF EXISTS public.uniq_active_preference_organizer;
DROP INDEX IF EXISTS public.uniq_resource_update_running_lane;
DROP INDEX IF EXISTS public.idx_resource_update_tasks_lane_pending;
DELETE FROM public.resource_update_tasks WHERE task_type = 'organize_preference';
ALTER TABLE public.resource_update_tasks DROP CONSTRAINT IF EXISTS chk_resource_update_tasks_task_type;
ALTER TABLE public.resource_update_tasks DROP CONSTRAINT IF EXISTS chk_resource_update_tasks_trigger_type;
ALTER TABLE public.resource_update_tasks ADD CONSTRAINT chk_resource_update_tasks_trigger_type
    CHECK ((trigger_type)::text IN ('scheduled', 'conversation_idle', 'manual', 'review_result', 'auto_evo_enabled'));
ALTER TABLE public.resource_update_tasks
    DROP COLUMN run_id, DROP COLUMN lane_order_at, DROP COLUMN lane_priority, DROP COLUMN lane_key, DROP COLUMN result_json;

-- +migrate Dialect sqlite
DROP INDEX IF EXISTS uniq_active_preference_organizer;
DROP INDEX IF EXISTS uniq_resource_update_running_lane;
DROP INDEX IF EXISTS idx_resource_update_tasks_lane_pending;
DELETE FROM resource_update_tasks WHERE task_type = 'organize_preference';
ALTER TABLE resource_update_tasks DROP COLUMN lane_order_at;
ALTER TABLE resource_update_tasks DROP COLUMN lane_priority;
ALTER TABLE resource_update_tasks DROP COLUMN run_id;
ALTER TABLE resource_update_tasks DROP COLUMN lane_key;
ALTER TABLE resource_update_tasks DROP COLUMN result_json;

-- Conversation opening metadata
-- +migrate Dialect postgres
DELETE FROM async_jobs WHERE job_type IN ('conversation.opening', 'conversation.opening.backfill');
DROP TABLE IF EXISTS conversation_opening_metadata;
DROP TABLE IF EXISTS conversation_opening_backfills;
ALTER TABLE conversations DROP COLUMN title_revision;
ALTER TABLE conversations DROP COLUMN title_source;
DELETE FROM user_selected_models WHERE model_type = 'conversation_metadata';

-- +migrate Dialect sqlite
DELETE FROM async_jobs WHERE job_type IN ('conversation.opening', 'conversation.opening.backfill');
DROP TABLE IF EXISTS conversation_organizer_changes;
DROP TABLE IF EXISTS conversation_organizer_candidates;
DROP TABLE IF EXISTS conversation_organizer_snapshot_items;
DROP TABLE IF EXISTS conversation_organizer_runs;
DROP TABLE IF EXISTS conversation_group_states;
DROP TABLE IF EXISTS conversation_group_members;
DROP TABLE IF EXISTS conversation_groups;

-- +migrate Dialect postgres
DROP INDEX IF EXISTS public.idx_skills_owner_call_mode_sort;
ALTER TABLE public.skills DROP COLUMN IF EXISTS keywords;
ALTER TABLE public.skills DROP COLUMN IF EXISTS aliases;
ALTER TABLE public.skills DROP COLUMN IF EXISTS field;
ALTER TABLE public.skills DROP COLUMN IF EXISTS original_revision_id;
ALTER TABLE public.skills DROP COLUMN IF EXISTS sort_rank;
ALTER TABLE public.skills DROP COLUMN IF EXISTS call_mode;

-- +migrate Dialect sqlite
DROP INDEX IF EXISTS idx_skills_owner_call_mode_sort;
ALTER TABLE skills DROP COLUMN keywords;
ALTER TABLE skills DROP COLUMN aliases;
ALTER TABLE skills DROP COLUMN field;
ALTER TABLE skills DROP COLUMN original_revision_id;
ALTER TABLE skills DROP COLUMN sort_rank;
ALTER TABLE skills DROP COLUMN call_mode;
DROP TABLE IF EXISTS conversation_opening_metadata;
DROP TABLE IF EXISTS conversation_opening_backfills;
ALTER TABLE conversations DROP COLUMN title_revision;
ALTER TABLE conversations DROP COLUMN title_source;
DELETE FROM user_selected_models WHERE model_type = 'conversation_metadata';

-- +migrate Dialect postgres
DROP TABLE IF EXISTS document_processing_states;
DROP INDEX IF EXISTS idx_datasets_processing_level;
ALTER TABLE datasets DROP COLUMN IF EXISTS processing_config;
ALTER TABLE datasets DROP COLUMN IF EXISTS reader_fallback_accepted;
ALTER TABLE datasets DROP COLUMN IF EXISTS transition_status;
ALTER TABLE datasets DROP COLUMN IF EXISTS processing_revision;
ALTER TABLE datasets DROP COLUMN IF EXISTS processing_level;

DROP TABLE IF EXISTS chat_run_performance;
DROP TABLE IF EXISTS vocabulary_review_session_answers;
DROP TABLE IF EXISTS vocabulary_review_session_items;
DROP TABLE IF EXISTS vocabulary_review_sessions;

-- +migrate Dialect *
DROP TABLE IF EXISTS paper_import_items;
DROP TABLE IF EXISTS paper_import_batches;
DROP TABLE IF EXISTS academic_references;
DROP TABLE IF EXISTS academic_work_documents;
DROP TABLE IF EXISTS academic_works;

-- +migrate Dialect postgres
ALTER TABLE agent_threads DROP COLUMN IF EXISTS status_observed_at;
DROP TABLE IF EXISTS evolution_model_validations;

-- +migrate Dialect sqlite
ALTER TABLE agent_threads DROP COLUMN status_observed_at;
DROP TABLE IF EXISTS evolution_model_validations;

-- +migrate Dialect postgres,sqlite
DROP TABLE IF EXISTS skill_recordings;
DROP TABLE IF EXISTS vocabulary_provider_operations;
DROP TABLE IF EXISTS vocabulary_fsrs_profiles;
DROP TABLE IF EXISTS vocabulary_dictionary_examples;
DROP TABLE IF EXISTS vocabulary_dictionary_senses;
DROP TABLE IF EXISTS vocabulary_dictionary_entries;
DROP TABLE IF EXISTS vocabulary_dictionary_imports;
DROP TABLE IF EXISTS vocabulary_example_tags;
DROP TABLE IF EXISTS vocabulary_word_tags;
DROP TABLE IF EXISTS vocabulary_tags;
DROP TABLE IF EXISTS vocabulary_wordbook_entries;
DROP TABLE IF EXISTS learning_question_instances;
DROP TABLE IF EXISTS learning_preanalysis_tasks;
DROP TABLE IF EXISTS learning_review_logs;
DROP TABLE IF EXISTS learning_review_answers;
DROP TABLE IF EXISTS learning_review_session_items;
DROP TABLE IF EXISTS learning_review_sessions;
DROP TABLE IF EXISTS learning_cards;
DROP TABLE IF EXISTS learning_dictionary_entries;
DROP TABLE IF EXISTS learning_dictionary_imports;
DROP TABLE IF EXISTS learning_presets;
DROP TABLE IF EXISTS learning_book_entries;
DROP TABLE IF EXISTS learning_books;
DROP TABLE IF EXISTS learning_contents;
DROP TABLE IF EXISTS learning_occurrences;
DROP TABLE IF EXISTS learning_subjects;
DROP TABLE IF EXISTS learning_knowledge_base_capabilities;
DROP TABLE IF EXISTS learning_capability_profiles;
DROP TABLE IF EXISTS vocabulary_wordbooks;
DROP TABLE IF EXISTS vocabulary_review_logs;
DROP TABLE IF EXISTS vocabulary_review_cards;
DROP TABLE IF EXISTS vocabulary_source_refs;
DROP TABLE IF EXISTS vocabulary_examples;
DROP TABLE IF EXISTS vocabulary_words;
DROP TABLE IF EXISTS vocabulary_provider_settings;

-- +migrate Dialect sqlite
DROP TABLE IF EXISTS document_processing_states;
DROP INDEX IF EXISTS idx_datasets_processing_level;
ALTER TABLE datasets DROP COLUMN processing_config;
ALTER TABLE datasets DROP COLUMN reader_fallback_accepted;
ALTER TABLE datasets DROP COLUMN transition_status;
ALTER TABLE datasets DROP COLUMN processing_revision;
ALTER TABLE datasets DROP COLUMN processing_level;

DROP TABLE IF EXISTS chat_run_performance;
DROP TABLE IF EXISTS vocabulary_provider_operations;
DROP TABLE IF EXISTS vocabulary_fsrs_profiles;
DROP TABLE IF EXISTS vocabulary_dictionary_examples;
DROP TABLE IF EXISTS vocabulary_dictionary_senses;
DROP TABLE IF EXISTS vocabulary_dictionary_entries;
DROP TABLE IF EXISTS vocabulary_dictionary_imports;
DROP TABLE IF EXISTS vocabulary_example_tags;
DROP TABLE IF EXISTS vocabulary_word_tags;
DROP TABLE IF EXISTS vocabulary_tags;
DROP TABLE IF EXISTS vocabulary_wordbook_entries;
DROP TABLE IF EXISTS learning_question_instances;
DROP TABLE IF EXISTS learning_preanalysis_tasks;
DROP TABLE IF EXISTS learning_review_logs;
DROP TABLE IF EXISTS learning_review_answers;
DROP TABLE IF EXISTS learning_review_session_items;
DROP TABLE IF EXISTS learning_review_sessions;
DROP TABLE IF EXISTS learning_cards;
DROP TABLE IF EXISTS learning_dictionary_entries;
DROP TABLE IF EXISTS learning_dictionary_imports;
DROP TABLE IF EXISTS learning_presets;
DROP TABLE IF EXISTS learning_book_entries;
DROP TABLE IF EXISTS learning_books;
DROP TABLE IF EXISTS learning_contents;
DROP TABLE IF EXISTS learning_occurrences;
DROP TABLE IF EXISTS learning_subjects;
DROP TABLE IF EXISTS learning_knowledge_base_capabilities;
DROP TABLE IF EXISTS learning_capability_profiles;
DROP TABLE IF EXISTS vocabulary_wordbooks;
DROP TABLE IF EXISTS vocabulary_review_logs;
DROP TABLE IF EXISTS vocabulary_review_cards;
DROP TABLE IF EXISTS vocabulary_source_refs;
DROP TABLE IF EXISTS vocabulary_examples;
DROP TABLE IF EXISTS vocabulary_words;
DROP TABLE IF EXISTS vocabulary_provider_settings;
DROP TABLE IF EXISTS vocabulary_review_session_answers;
DROP TABLE IF EXISTS vocabulary_review_session_items;
DROP TABLE IF EXISTS vocabulary_review_sessions;
-- +migrate Dialect postgres
DROP TABLE IF EXISTS desktop_notification_receipts;
DROP TABLE IF EXISTS task_notifications;
DROP TABLE IF EXISTS user_notification_preferences;
ALTER TABLE task_center_tasks DROP COLUMN notification_revision;
ALTER TABLE task_center_tasks DROP COLUMN notification_config;
ALTER TABLE user_schedules DROP COLUMN notification_revision;
ALTER TABLE user_schedules DROP COLUMN notification_config;

-- +migrate Dialect sqlite
DROP TABLE IF EXISTS desktop_notification_receipts;
DROP TABLE IF EXISTS task_notifications;
DROP TABLE IF EXISTS user_notification_preferences;
ALTER TABLE task_center_tasks DROP COLUMN notification_revision;
ALTER TABLE task_center_tasks DROP COLUMN notification_config;
ALTER TABLE user_schedules DROP COLUMN notification_revision;
ALTER TABLE user_schedules DROP COLUMN notification_config;
-- Public task display execution identity and authoritative timing.
-- +migrate Dialect postgres
DROP INDEX IF EXISTS idx_subagent_execution_artifacts;
DROP INDEX IF EXISTS idx_subagent_public_steps;
ALTER TABLE sub_agent_artifacts DROP COLUMN execution_id;
ALTER TABLE sub_agent_steps DROP COLUMN execution_id;
ALTER TABLE sub_agent_tasks DROP COLUMN finished_at;
ALTER TABLE sub_agent_tasks DROP COLUMN started_at;
ALTER TABLE sub_agent_tasks DROP COLUMN display_revision;
ALTER TABLE sub_agent_tasks DROP COLUMN execution_id;

-- +migrate Dialect sqlite
DROP INDEX IF EXISTS idx_subagent_execution_artifacts;
DROP INDEX IF EXISTS idx_subagent_public_steps;
ALTER TABLE sub_agent_artifacts DROP COLUMN execution_id;
ALTER TABLE sub_agent_steps DROP COLUMN execution_id;
ALTER TABLE sub_agent_tasks DROP COLUMN finished_at;
ALTER TABLE sub_agent_tasks DROP COLUMN started_at;
ALTER TABLE sub_agent_tasks DROP COLUMN display_revision;
ALTER TABLE sub_agent_tasks DROP COLUMN execution_id;

-- +migrate Dialect postgres
DROP TABLE IF EXISTS document_directory_batches;
DROP TABLE IF EXISTS document_observations;
DROP TABLE IF EXISTS document_directory_entries;
DROP TABLE IF EXISTS document_directory_groups;
DROP TABLE IF EXISTS document_directories;

-- +migrate Dialect sqlite
DROP TABLE IF EXISTS document_directory_batches;
DROP TABLE IF EXISTS document_observations;
DROP TABLE IF EXISTS document_directory_entries;
DROP TABLE IF EXISTS document_directory_groups;
DROP TABLE IF EXISTS document_directories;

-- Personal AI reading preparation policy.
-- +migrate Dialect postgres,sqlite
DROP TABLE IF EXISTS user_reading_policies;

-- +migrate Dialect postgres,sqlite
DROP TABLE IF EXISTS vocabulary_cloud_operations;
DROP TABLE IF EXISTS vocabulary_cloud_connections;

-- +migrate Dialect postgres,sqlite
DROP TABLE IF EXISTS user_github_star_prompts;
DROP TABLE IF EXISTS embedding_index_states;

DROP TABLE IF EXISTS workflow_action_jobs;
DROP TABLE IF EXISTS reading_usage;

-- +migrate Dialect postgres,sqlite
ALTER TABLE skill_market_items DROP COLUMN display_i18n;
