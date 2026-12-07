package agentcatalog

import (
	"context"
	"database/sql"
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
	rows, err := db.QueryContext(ctx, cursorDesktopSessionsSQL)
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

func workBuddyVisibleTitles(ctx context.Context, profile string) (map[string]string, error) {
	db, err := openSessionIndex(filepath.Join(profile, "workbuddy.db"))
	if err != nil || db == nil {
		return nil, err
	}
	defer db.Close()

	// WorkBuddy added releases in its space/orphan-release migration. Earlier
	// profiles cannot promote a background session into the ordinary list.
	var hasReleaseColumn bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM pragma_table_info('sessions') WHERE name = 'released_from_automation_id'
	)`).Scan(&hasReleaseColumn)
	if err != nil {
		return nil, err
	}
	ordinary := "COALESCE(is_background_automation, 0) = 0"
	if hasReleaseColumn {
		ordinary += " OR released_from_automation_id IS NOT NULL"
	}
	rows, err := db.QueryContext(ctx, workBuddySessionTitlesSQL+" AND ("+ordinary+")")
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
