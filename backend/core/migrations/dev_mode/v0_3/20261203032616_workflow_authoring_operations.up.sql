ALTER TABLE plugin_drafts ADD COLUMN authoring_request_hash VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE plugin_drafts ADD COLUMN authoring_context_json TEXT NOT NULL DEFAULT '{}';
