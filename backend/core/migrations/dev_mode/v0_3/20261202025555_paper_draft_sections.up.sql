CREATE TABLE IF NOT EXISTS paper_draft_sections (
    session_id VARCHAR(36) NOT NULL REFERENCES plugin_sessions(id) ON DELETE CASCADE,
    scope_id VARCHAR(64) NOT NULL,
    section_id INTEGER NOT NULL,
    markdown TEXT NOT NULL,
    sha256 VARCHAR(64) NOT NULL,
    metadata TEXT NOT NULL,
    PRIMARY KEY (scope_id, section_id)
);
