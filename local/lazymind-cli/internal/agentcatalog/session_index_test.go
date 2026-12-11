package agentcatalog

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"lazymind/agentconnector/internal/chatagent"

	_ "modernc.org/sqlite"
)

func TestCursorSessionsTrackDesktopIndexWithRetainedTranscripts(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	index := newCursorTestIndex(t)
	transcripts := filepath.Join(home, ".cursor", "projects", "sample", "agent-transcripts")
	writeTranscript := func(id string) {
		writeSessionFixture(t, filepath.Join(transcripts, id, id+".jsonl"),
			`{"role":"user","message":{"content":[{"type":"text","text":"Question"}]}}`+"\n")
	}
	for _, id := range []string{"archive-next", "delete-next", "desktop", "cli"} {
		writeTranscript(id)
	}
	writeSessionFixture(t, filepath.Join(home, ".cursor", "chats", "sample", "cli", "meta.json"),
		`{"hasConversation":true,"cwd":"/workspace"}`)
	execSessionFixture(t, index, `INSERT INTO composerHeaders (composerId, isArchived, isSubagent) VALUES
		('archive-next', 0, 0), ('delete-next', 0, 0), ('desktop', 0, 0)`)
	sessions, err := CursorSessions(t.Context())
	assertCatalogThreads(t, sessions, err, "archive-next", "delete-next", "desktop", "cli")

	execSessionFixture(t, index, `UPDATE composerHeaders SET isArchived=1 WHERE composerId='archive-next'`)
	execSessionFixture(t, index, `DELETE FROM composerHeaders WHERE composerId='delete-next'`)
	writeTranscript("subagent")
	execSessionFixture(t, index, `INSERT INTO composerHeaders (composerId, isArchived, isSubagent) VALUES ('subagent', 0, 1)`)

	sessions, err = CursorSessions(t.Context())
	assertCatalogThreads(t, sessions, err, "desktop", "cli")
}

func TestCursorSessionsUseCurrentDesktopTitle(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	index := newCursorTestIndex(t)
	execSessionFixture(t, index, `INSERT INTO composerHeaders (composerId, isArchived, isSubagent, value)
		VALUES ('desktop', 0, 0, '{"name":"测试会话A"}')`)
	writeSessionFixture(t, filepath.Join(home, ".cursor", "projects", "sample", "agent-transcripts", "desktop", "desktop.jsonl"),
		`{"role":"user","message":{"content":[{"type":"text","text":"首条用户消息"}]}}`+"\n")

	expectTitle := func(want string) {
		t.Helper()
		sessions, err := CursorSessions(t.Context())
		assertCatalogThreads(t, sessions, err, "desktop")
		if got := sessions[0].DisplayName; got != want {
			t.Fatalf("display name = %q, want %q", got, want)
		}
	}
	expectTitle("测试会话A")
	execSessionFixture(t, index, `UPDATE composerHeaders SET value='{"name":"测试会话B"}' WHERE composerId='desktop'`)
	expectTitle("测试会话B")
	execSessionFixture(t, index, `UPDATE composerHeaders SET value='{}' WHERE composerId='desktop'`)
	expectTitle("首条用户消息")
}

func TestCursorSessionsReadLegacyDesktopIndexUntilMigrated(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	index := newCursorTestIndex(t)
	execSessionFixture(t, index, `ALTER TABLE composerHeaders RENAME TO pendingHeaders`)
	execSessionFixture(t, index, `CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value BLOB)`)
	execSessionFixture(t, index, `INSERT INTO ItemTable VALUES ('composer.composerHeaders', ?)`, []byte(`{
		"allComposers": [
			{"composerId":"legacy","name":"Legacy title"},
			{"composerId":"archived","isArchived":true},
			{"composerId":"subagent","isSubagent":true}
		]}`))
	for _, id := range []string{"legacy", "archived", "subagent", "cli", "migrated"} {
		writeSessionFixture(t, filepath.Join(home, ".cursor", "projects", "sample", "agent-transcripts", id, id+".jsonl"),
			`{"role":"user","message":{"content":[{"type":"text","text":"Question"}]}}`+"\n")
	}
	writeSessionFixture(t, filepath.Join(home, ".cursor", "chats", "sample", "cli", "meta.json"),
		`{"hasConversation":true,"cwd":"/workspace"}`)

	sessions, err := CursorSessions(t.Context())
	assertCatalogThreads(t, sessions, err, "cli", "legacy")
	for _, session := range sessions {
		if session.ThreadID == "legacy" && session.DisplayName != "Legacy title" {
			t.Errorf("legacy desktop title = %q", session.DisplayName)
		}
	}

	execSessionFixture(t, index, `ALTER TABLE pendingHeaders RENAME TO composerHeaders`)
	execSessionFixture(t, index, `INSERT INTO composerHeaders (composerId) VALUES ('migrated')`)
	sessions, err = CursorSessions(t.Context())
	assertCatalogThreads(t, sessions, err, "cli", "migrated")
}

func TestWorkBuddySessionsUseNativeVisibility(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	profile := filepath.Join(home, ".workbuddy")
	index := newWorkBuddyTestIndex(t, profile)
	execSessionFixture(t, index, `INSERT INTO sessions (id, deleted_at, status, is_playground, is_background_automation) VALUES
		('home', NULL, 'completed', 1, NULL),
		('deleted', 1787334456295, 'completed', 0, 0),
		('archived', NULL, 'archived', 0, 0),
		('background', NULL, 'completed', 0, 1),
		('released', -1, 'completed', 0, 1)`)
	for _, id := range []string{"home", "deleted", "archived", "background", "released"} {
		writeSessionFixture(t, filepath.Join(profile, "projects", "sample", id+".jsonl"),
			fmt.Sprintf(`{"sessionId":%q,"cwd":"/workspace"}`+"\n", id))
	}

	sessions, err := WorkBuddySessions(t.Context())
	assertCatalogThreads(t, sessions, err, "home")

	execSessionFixture(t, index, `ALTER TABLE sessions ADD COLUMN released_from_automation_id TEXT`)
	execSessionFixture(t, index, `UPDATE sessions SET released_from_automation_id='automation' WHERE id='released'`)
	sessions, err = WorkBuddySessions(t.Context())
	assertCatalogThreads(t, sessions, err, "home", "released")

	execSessionFixture(t, index, `ALTER TABLE sessions ADD COLUMN space_id TEXT`)
	execSessionFixture(t, index, `CREATE TABLE spaces (id TEXT PRIMARY KEY, deleted_at INTEGER, status TEXT)`)
	execSessionFixture(t, index, `INSERT INTO spaces VALUES ('project', -1, 'active')`)
	execSessionFixture(t, index, `UPDATE sessions SET space_id='-1' WHERE id='home'`)
	execSessionFixture(t, index, `UPDATE sessions SET space_id='project' WHERE id='released'`)
	sessions, err = WorkBuddySessions(t.Context())
	assertCatalogThreads(t, sessions, err, "home", "released")

	execSessionFixture(t, index, `UPDATE spaces SET deleted_at=1787334456295 WHERE id='project'`)
	sessions, err = WorkBuddySessions(t.Context())
	assertCatalogThreads(t, sessions, err, "home")
}

func TestWorkBuddySessionsUseCurrentNativeTitle(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	profile := filepath.Join(home, ".workbuddy")
	index := newWorkBuddyTestIndex(t, profile)
	execSessionFixture(t, index, `INSERT INTO sessions (id, status, is_playground, title, custom_title)
		VALUES ('workbuddy-thread', 'completed', 1, '原生标题', '测试A')`)
	writeSessionFixture(t, filepath.Join(profile, "projects", "sample", "workbuddy-thread.jsonl"),
		`{"sessionId":"workbuddy-thread","cwd":"/workspace"}`+"\n"+
			`{"type":"message","role":"user","id":"turn-1","content":[{"type":"input_text","text":"首条用户消息"}]}`+"\n")

	expectTitle := func(want string) {
		t.Helper()
		sessions, err := WorkBuddySessions(t.Context())
		assertCatalogThreads(t, sessions, err, "workbuddy-thread")
		if got := sessions[0].DisplayName; got != want {
			t.Fatalf("display name = %q, want %q", got, want)
		}
	}
	expectTitle("测试A")
	execSessionFixture(t, index, `UPDATE sessions SET custom_title='测试B' WHERE id='workbuddy-thread'`)
	expectTitle("测试B")
	execSessionFixture(t, index, `UPDATE sessions SET custom_title=? WHERE id='workbuddy-thread'`, " \t ")
	expectTitle("原生标题")
	execSessionFixture(t, index, `UPDATE sessions SET title=NULL, custom_title=NULL WHERE id='workbuddy-thread'`)
	expectTitle("首条用户消息")
}

func newCursorTestIndex(t *testing.T) *sql.DB {
	t.Helper()
	config := t.TempDir()
	t.Setenv("APPDATA", config)
	t.Setenv("XDG_CONFIG_HOME", config)
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return newTestSessionIndex(t, filepath.Join(config, "Cursor", "User", "globalStorage", "state.vscdb"), `CREATE TABLE composerHeaders (
		composerId TEXT PRIMARY KEY, isArchived INTEGER, isSubagent INTEGER, value TEXT)`)
}

func newWorkBuddyTestIndex(t *testing.T, profile string) *sql.DB {
	t.Helper()
	return newTestSessionIndex(t, filepath.Join(profile, "workbuddy.db"), `CREATE TABLE sessions (
		id TEXT PRIMARY KEY, deleted_at INTEGER, status TEXT NOT NULL, is_playground INTEGER NOT NULL,
		is_background_automation INTEGER, title TEXT, custom_title TEXT)`)
}

func newTestSessionIndex(t *testing.T, path, schema string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	execSessionFixture(t, db, schema)
	return db
}

func execSessionFixture(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func writeSessionFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertCatalogThreads(t *testing.T, sessions []chatagent.NativeSession, err error, want ...string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(sessions))
	for _, session := range sessions {
		got = append(got, session.ThreadID)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("catalog threads = %v, want %v", got, want)
	}
}
