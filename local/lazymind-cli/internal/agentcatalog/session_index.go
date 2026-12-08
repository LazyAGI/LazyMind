package agentcatalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const cursorDesktopSessionsSQL = `SELECT composerId,
	COALESCE(isArchived, 0) = 0 AND COALESCE(isSubagent, 0) = 0,
	json_extract(value, '$.name')
	FROM composerHeaders`

const workBuddySessionTitlesSQL = `SELECT id, custom_title, title FROM sessions
	WHERE (deleted_at IS NULL OR deleted_at < 0)
	AND status <> 'archived'`

type cursorDesktopSession struct {
	visible bool
	title   string
}

func cursorDesktopSessions(ctx context.Context) (map[string]cursorDesktopSession, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	db, err := openSessionIndex(filepath.Join(config, "Cursor", "User", "globalStorage", "state.vscdb"))
	if err != nil || db == nil {
		return nil, err
	}
	defer db.Close()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var hasHeaders, hasLegacyIndex bool
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'composerHeaders'),
		EXISTS (SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'ItemTable')`).
		Scan(&hasHeaders, &hasLegacyIndex); err != nil {
		return nil, err
	}
	if !hasHeaders {
		if hasLegacyIndex {
			return cursorLegacyDesktopSessions(ctx, tx)
		}
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, cursorDesktopSessionsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make(map[string]cursorDesktopSession)
	for rows.Next() {
		var id string
		var visible bool
		var title sql.NullString
		if err := rows.Scan(&id, &visible, &title); err != nil {
			return nil, err
		}
		sessions[id] = cursorDesktopSession{visible: visible, title: strings.TrimSpace(title.String)}
	}
	return sessions, rows.Err()
}

func cursorLegacyDesktopSessions(ctx context.Context, tx *sql.Tx) (map[string]cursorDesktopSession, error) {
	var value []byte
	err := tx.QueryRowContext(ctx, `SELECT value FROM ItemTable WHERE key = 'composer.composerHeaders'`).Scan(&value)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil || value == nil {
		return nil, err
	}
	var index struct {
		Headers []struct {
			ID         string `json:"composerId"`
			Name       string `json:"name"`
			IsArchived bool   `json:"isArchived"`
			IsSubagent bool   `json:"isSubagent"`
		} `json:"allComposers"`
	}
	if err := json.Unmarshal(value, &index); err != nil {
		return nil, err
	}
	sessions := make(map[string]cursorDesktopSession, len(index.Headers))
	for _, header := range index.Headers {
		sessions[header.ID] = cursorDesktopSession{visible: !header.IsArchived && !header.IsSubagent, title: strings.TrimSpace(header.Name)}
	}
	return sessions, nil
}

func workBuddyVisibleTitles(ctx context.Context, profile string) (map[string]string, error) {
	db, err := openSessionIndex(filepath.Join(profile, "workbuddy.db"))
	if err != nil || db == nil {
		return nil, err
	}
	defer db.Close()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// WorkBuddy added releases in its space/orphan-release migration. Earlier
	// profiles cannot promote a background session into the ordinary list.
	var hasReleaseColumn, hasSpaceColumn bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM pragma_table_info('sessions') WHERE name = 'released_from_automation_id'),
		EXISTS (SELECT 1 FROM pragma_table_info('sessions') WHERE name = 'space_id')`).
		Scan(&hasReleaseColumn, &hasSpaceColumn)
	if err != nil {
		return nil, err
	}
	ordinary := "COALESCE(is_background_automation, 0) = 0"
	if hasReleaseColumn {
		ordinary += " OR released_from_automation_id IS NOT NULL"
	}
	query := workBuddySessionTitlesSQL + " AND (" + ordinary + ")"
	if hasSpaceColumn {
		query += ` AND (space_id IS NULL OR space_id = '-1' OR EXISTS (
			SELECT 1 FROM spaces
			WHERE spaces.id = sessions.space_id AND spaces.deleted_at < 0 AND spaces.status = 'active'
		))`
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	titles := make(map[string]string)
	for rows.Next() {
		var id string
		var customTitle, nativeTitle sql.NullString
		if err := rows.Scan(&id, &customTitle, &nativeTitle); err != nil {
			return nil, err
		}
		title := strings.TrimSpace(customTitle.String)
		if title == "" {
			title = strings.TrimSpace(nativeTitle.String)
		}
		titles[id] = title
	}
	return titles, rows.Err()
}

func openSessionIndex(filename string) (*sql.DB, error) {
	if _, err := os.Stat(filename); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	path := filepath.ToSlash(filename)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	address := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	return sql.Open("sqlite", address.String())
}

// WorkBuddyProfile resolves the data directory shared by the runner and catalog.
func WorkBuddyProfile() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("WORKBUDDY_CONFIG_DIR")); configured != "" {
		return filepath.Abs(configured)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".workbuddy"), nil
}
