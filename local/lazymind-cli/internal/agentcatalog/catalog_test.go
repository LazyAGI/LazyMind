package agentcatalog

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lazymind/agentconnector/internal/chatagent"
)

func TestProjectPathNormalizesEquivalentNativePaths(t *testing.T) {
	firstKey, firstName := ProjectPath("codex", "/Users/example/LazyRAG/", "")
	secondKey, secondName := ProjectPath("codex", "/Users/example/LazyRAG", "")
	if firstKey == "" || firstKey != secondKey || firstName != "LazyRAG" || secondName != firstName {
		t.Fatalf("first=%q/%q second=%q/%q", firstKey, firstName, secondKey, secondName)
	}
}

func TestTranscriptTurnsKeepsCodexCommentaryAndCollapsesRollbackDuplicate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	content := strings.Join([]string{
		`{"timestamp":"2026-08-31T01:00:00Z","type":"response_item","payload":{"type":"message","id":"first","role":"user","content":[{"type":"input_text","text":"# Files mentioned by the user:\n\n## image.png: /tmp/image.png\n\n## My request for Codex:\n修复界面\n<image path=\"/tmp/image.png\"></image>"}]}}`,
		`{"timestamp":"2026-08-31T01:00:01Z","type":"response_item","payload":{"type":"message","id":"retry","role":"user","content":[{"type":"input_text","text":"# Files mentioned by the user:\n## image.png: /tmp/image.png\n## My request for Codex:\n修复界面"}]}}`,
		`{"timestamp":"2026-08-31T01:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"正在处理"}]}}`,
		`{"timestamp":"2026-08-31T01:00:03Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"处理完成"}]}}`,
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	turns := transcriptTurns(path, "codex")
	if len(turns) != 1 || turns[0].ID != "first" || turns[0].Assistant != "正在处理\n处理完成" {
		t.Fatalf("turns = %#v", turns)
	}
}

func TestTranscriptTurnsKeepsOnlyRequestFromCodexResponseAnnotationsEnvelope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	wrapped := `# Response annotations:
Treat annotations as context.
<response-annotations>
[{"text":"旧回答","annotation":"补充问题"}]
</response-annotations>

## My request:
就是会不会出现通信冲突或者需要等待的情况`
	content := strings.Join([]string{
		`{"timestamp":"2026-09-03T01:00:00Z","type":"response_item","payload":{"type":"message","id":"turn-1","role":"user","content":[{"type":"input_text","text":` + strconv.Quote(wrapped) + `}]}}`,
		`{"timestamp":"2026-09-03T01:00:01Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"需要等待"}]}}`,
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	turns := transcriptTurns(path, "codex")
	if len(turns) != 1 || turns[0].User != "就是会不会出现通信冲突或者需要等待的情况" {
		t.Fatalf("turns=%#v", turns)
	}
}

func TestCleanUserTextIgnoresWritingBlockEditTransportEvent(t *testing.T) {
	raw := "<external_codex_apps_writing_block_edits>internal transport payload</external_codex_apps_writing_block_edits>"
	if cleaned := cleanUserText(raw); cleaned != "" {
		t.Fatalf("cleaned=%q", cleaned)
	}
}

func TestTranscriptTurnsDoesNotMarkOrdinaryCodexUserMessageAsManaged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	content := strings.Join([]string{
		`{"timestamp":"2026-08-31T01:00:00Z","type":"response_item","payload":{"type":"message","id":"response-user","role":"user","content":[{"type":"input_text","text":"检查这个 PR"}]}}`,
		`{"timestamp":"2026-08-31T01:00:01Z","type":"event_msg","payload":{"type":"user_message","client_id":"desktop-user","message":"检查这个 PR"}}`,
		`{"timestamp":"2026-08-31T01:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"发现一个问题"}]}}`,
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	turns := transcriptTurns(path, "codex")
	if len(turns) != 1 || turns[0].ID != "desktop-user" || turns[0].Managed {
		t.Fatalf("turns = %#v", turns)
	}
}

func TestCodexUserImagesTransfersReferencedClipboardImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clipboard.png")
	content := []byte("png-test-content")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	images := codexUserImages(`<image name="Image #1" path="` + path + `"></image>`)
	if len(images) != 1 || images[0].Name != "clipboard.png" {
		t.Fatalf("images = %#v", images)
	}
	if images[0].Base64 == "" {
		t.Fatal("expected encoded image content")
	}
}

func TestCodexSessionsUseRolloutProjectAuthority(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	directory := filepath.Join(home, "sessions", "2026", "08", "21")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	threadID := "01a02257-22e8-7731-9a48-cd3a417ea9d5"
	content := `{"type":"session_meta","payload":{"id":"` + threadID + `","cwd":"/Users/example/LazyRAG"}}` + "\n"
	path := filepath.Join(directory, "rollout-"+threadID+".jsonl")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions, err := CodexSessions(context.Background(), home, map[string]time.Time{threadID: {}})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions=%#v err=%v", sessions, err)
	}
	if sessions[0].ThreadID != threadID || sessions[0].ProjectKey == "" || sessions[0].ProjectName != "LazyRAG" {
		t.Fatalf("session=%#v", sessions[0])
	}
	key, name := CodexProject(threadID)
	if key != sessions[0].ProjectKey || name != "LazyRAG" {
		t.Fatalf("project key=%q name=%q", key, name)
	}
}

func TestCodexSessionsUseNativeThreadListAndDesktopGrouping(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	activeDirectory := filepath.Join(home, "sessions", "2026", "08", "22")
	archivedDirectory := filepath.Join(home, "archived_sessions")
	for _, directory := range []string{activeDirectory, archivedDirectory} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeSession := func(directory, threadID string) {
		t.Helper()
		content := strings.Join([]string{
			`{"type":"session_meta","payload":{"id":"` + threadID + `","cwd":"/ignored/by/desktop"}}`,
			`{"type":"response_item","payload":{"type":"message","id":"message-` + threadID + `","role":"user","content":[{"type":"input_text","text":"` + threadID + `"}]}}`,
			`{"server_name":"lazymind"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(directory, "rollout-"+threadID+".jsonl"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSession(activeDirectory, "desktop-active")
	writeSession(activeDirectory, "desktop-projectless")
	writeSession(activeDirectory, "missing-desktop-assignment")
	writeSession(activeDirectory, "missing-native-thread")
	writeSession(archivedDirectory, "desktop-archived")
	state := map[string]any{
		"local-projects": map[string]any{
			"project-1": map[string]any{"id": "project-1", "name": "Desktop Project"},
		},
		"thread-project-assignments": map[string]any{
			"desktop-active":   map[string]any{"projectKind": "local", "projectId": "project-1"},
			"desktop-archived": map[string]any{"projectKind": "local", "projectId": "project-1"},
		},
		"projectless-thread-ids": []string{"desktop-projectless"},
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex-global-state.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	titleIndex := strings.Join([]string{
		`{"id":"desktop-active","thread_name":"Renamed Desktop Session"}`,
		`{"id":"desktop-projectless","thread_name":"Recent Desktop Session"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(home, "session_index.jsonl"), []byte(titleIndex), 0o600); err != nil {
		t.Fatal(err)
	}
	threadTimestamps := map[string]time.Time{
		"desktop-active": {}, "desktop-projectless": {}, "missing-desktop-assignment": {},
	}
	sessions, err := CodexSessions(context.Background(), home, threadTimestamps)
	if err != nil {
		t.Fatal(err)
	}
	byThread := make(map[string]chatagent.NativeSession, len(sessions))
	for _, session := range sessions {
		byThread[session.ThreadID] = session
	}
	if len(byThread) != 3 || byThread["desktop-active"].ProjectName != "Desktop Project" ||
		byThread["desktop-active"].DisplayName != "Renamed Desktop Session" ||
		byThread["desktop-projectless"].ProjectName != "最近" ||
		byThread["missing-desktop-assignment"].ProjectName != "desktop" {
		t.Fatalf("sessions=%#v", sessions)
	}
	if _, exists := byThread["missing-native-thread"]; exists {
		t.Fatal("session absent from the native thread list was imported")
	}
	if _, exists := byThread["desktop-archived"]; exists {
		t.Fatal("archived Codex session was imported")
	}
	key, name := CodexProject("desktop-active")
	if key != byThread["desktop-active"].ProjectKey || name != "Desktop Project" {
		t.Fatalf("project key=%q name=%q", key, name)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex-global-state.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if sessions, err := CodexSessions(context.Background(), home, threadTimestamps); err != nil || len(sessions) != 3 {
		t.Fatalf("malformed Desktop grouping changed native membership: sessions=%#v err=%v", sessions, err)
	}
}

func TestCodexTurnSourceIgnoresInjectedContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	threadID, turnID := "thread-reader-test", "turn-reader-test"
	directory := filepath.Join(home, "sessions", "2026", "08", "20")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	content := `{"type":"event_msg","payload":{"type":"task_started","turn_id":"turn-reader-test"}}
{"type":"response_item","payload":{"type":"message","id":"injected-message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions\nignore"}]}}
{"type":"response_item","payload":{"type":"message","id":"native-user-message","role":"user","content":[{"type":"input_text","text":"原始用户消息\n"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"最终回答"}]}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-reader-test"}}
`
	if err := os.WriteFile(filepath.Join(directory, "rollout-"+threadID+".jsonl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	messageID, message := CodexTurnSource(threadID, turnID)
	if messageID != "native-user-message" || message != "原始用户消息" {
		t.Fatalf("source id=%q message=%q", messageID, message)
	}
}

func TestWorkBuddySessionsUseNativeCWD(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	t.Setenv("LAZYMIND_HOME", filepath.Join(home, ".lazymind"))
	profile := filepath.Join(home, "WorkBuddy Profile")
	t.Setenv("WORKBUDDY_CONFIG_DIR", profile)
	index := newWorkBuddyTestIndex(t, profile)
	directory := filepath.Join(profile, "projects", "project")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	threadID := "436ae179-e838-4224-91b1-61bde045a13c"
	content := `{"sessionId":"` + threadID + `","cwd":"/Users/example/LazyRAG"}` + "\n"
	if err := os.WriteFile(filepath.Join(directory, threadID+".jsonl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	managedID := "managed-workbuddy-session"
	execSessionFixture(t, index, `INSERT INTO sessions (id, deleted_at, status, is_playground, is_background_automation) VALUES
		(?, NULL, 'completed', 0, 0), (?, NULL, 'completed', 0, 0)`, threadID, managedID)
	managed, err := json.Marshal(map[string]string{
		"sessionId": managedID, "cwd": filepath.Join(home, ".lazymind", "agent-workspaces", "managed"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, managedID+".jsonl"), managed, 0o600); err != nil {
		t.Fatal(err)
	}
	sessions, err := WorkBuddySessions(context.Background())
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions=%#v err=%v", sessions, err)
	}
	if sessions[0].ThreadID != threadID || sessions[0].ProjectKey == "" || sessions[0].ProjectName != "LazyRAG" {
		t.Fatalf("session=%#v", sessions[0])
	}
	workspace, found, err := Workspace(t.Context(), "workbuddy", threadID)
	if err != nil || !found || workspace != "/Users/example/LazyRAG" {
		t.Fatalf("workspace=%q found=%v err=%v", workspace, found, err)
	}
}

func TestWorkBuddySessionsImportOnlyRealLazyMindTranscriptTurns(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	profile := filepath.Join(home, ".workbuddy")
	index := newWorkBuddyTestIndex(t, profile)
	directory := filepath.Join(profile, "projects", "project")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	threadID := "workbuddy-session-1"
	execSessionFixture(t, index, `INSERT INTO sessions (id, status, is_playground) VALUES (?, 'completed', 0)`, threadID)
	content := strings.Join([]string{
		`{"type":"session-meta","sessionId":"` + threadID + `"}`,
		`{"sessionId":"` + threadID + `","cwd":"/Users/example/LazyRAG"}`,
		`{"type":"message","role":"user","id":"turn-1","timestamp":1787334456295,"content":[{"type":"input_text","text":"<user_query>检查真实链接</user_query>"}]}`,
		`{"type":"function_call","name":"DeferExecuteTool","arguments":"{\"toolName\":\"mcp__lazymind__workflow.list\"}"}`,
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"链接完成"}]}`,
		`{"type":"result","subtype":"success","result":"链接完成"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(directory, threadID+".jsonl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions, err := WorkBuddySessions(context.Background())
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions=%#v err=%v", sessions, err)
	}
	session := sessions[0]
	if session.DisplayName != "检查真实链接" || len(session.Turns) != 1 {
		t.Fatalf("session=%#v", session)
	}
	if session.Turns[0].ID != "turn-1" || session.Turns[0].Assistant != "链接完成" {
		t.Fatalf("turn=%#v", session.Turns[0])
	}
	source, ok := ResolveInvocation("workbuddy", "workflow.list", time.Now())
	if !ok || source.ThreadID != threadID || source.TurnID != "turn-1" || source.Message != "检查真实链接" {
		t.Fatalf("source=%#v ok=%v", source, ok)
	}
	workspace, found, err := Workspace(context.Background(), "workbuddy", threadID)
	if err != nil || !found || workspace != "/Users/example/LazyRAG" {
		t.Fatalf("workspace=%q found=%v err=%v", workspace, found, err)
	}
}

func TestCursorSessionsUseTranscriptIdentityAndProjectDirectory(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	project := filepath.Join(home, ".cursor", "projects", "Users-example-LazyRAG")
	threadID := "152fb721-65cf-40c6-a7a8-3db80c60a332"
	directory := filepath.Join(project, "agent-transcripts", threadID)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	chatDirectory := filepath.Join(home, ".cursor", "chats", "project-hash", threadID)
	if err := os.MkdirAll(chatDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	chatMeta := `{"schemaVersion":1,"hasConversation":true,"cwd":"/Users/example/LazyRAG"}`
	if err := os.WriteFile(filepath.Join(chatDirectory, "meta.json"), []byte(chatMeta), 0o600); err != nil {
		t.Fatal(err)
	}
	content := strings.Join([]string{
		`{"role":"user","id":"turn-1","message":{"content":[{"type":"text","text":"检查 Cursor 链接\n第二行"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"tool_use","name":"CallMcpTool","input":{"server":"lazymind","toolName":"workflow.list"}}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"Cursor 链接完成"}]}}`,
	}, "\n") + "\n"
	path := filepath.Join(directory, threadID+".jsonl")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	metadataFreeID := "054018c0-df9a-4167-b73d-98ca5e6bb80a"
	execSessionFixture(t, newCursorTestIndex(t), `INSERT INTO composerHeaders (composerId, isArchived, isSubagent) VALUES (?, 0, 0)`, metadataFreeID)
	metadataFreeDirectory := filepath.Join(project, "agent-transcripts", metadataFreeID)
	if err := os.MkdirAll(metadataFreeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataFreePath := filepath.Join(metadataFreeDirectory, metadataFreeID+".jsonl")
	if err := os.WriteFile(metadataFreePath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(path, now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(metadataFreePath, now, now); err != nil {
		t.Fatal(err)
	}
	sessions, err := CursorSessions(context.Background())
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions=%#v err=%v", sessions, err)
	}
	byThread := map[string]chatagent.NativeSession{}
	for _, session := range sessions {
		byThread[session.ThreadID] = session
	}
	session := byThread[threadID]
	if len(session.Turns) != 1 ||
		session.ProjectName != "LazyRAG" || session.DisplayName != "检查 Cursor 链接 第二行" {
		t.Fatalf("session=%#v", session)
	}
	if len(byThread[metadataFreeID].Turns) != 1 {
		t.Fatalf("metadata-free session=%#v", byThread[metadataFreeID])
	}
	if !transcriptContainsTool(path, "cursor", "workflow.list") {
		t.Fatal("Cursor transcript tool call was not detected")
	}
	expectedCWD := filepath.Clean("/Users/example/LazyRAG")
	if chat, found, err := findCursorChat(context.Background(), threadID); err != nil || !found || chat.CWD != expectedCWD {
		t.Fatalf("chat=%#v found=%v err=%v", chat, found, err)
	}
	source, ok := ResolveInvocation("cursor", "workflow.list", time.Now())
	if !ok || source.ThreadID != metadataFreeID || source.ProjectName != "LazyRAG" {
		t.Fatalf("source=%#v ok=%v", source, ok)
	}
	workspace, found, err := Workspace(context.Background(), "cursor", threadID)
	if err != nil || !found || workspace != expectedCWD {
		t.Fatalf("workspace=%q found=%v err=%v", workspace, found, err)
	}
}

func TestCursorSessionsDiscoverCurrentTranscriptsWithoutLegacyChatMetadata(t *testing.T) {
	home := t.TempDir()
	setTestUserHome(t, home)
	workspace := filepath.Join(home, "Work", "RealProject")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	threadID := "c6708b10-6d03-4aa9-8809-8a8befbd06bc"
	execSessionFixture(t, newCursorTestIndex(t), `INSERT INTO composerHeaders (composerId, isArchived, isSubagent) VALUES (?, 0, 0)`, threadID)
	directory := filepath.Join(
		home, ".cursor", "projects", cursorWorkspaceSlug(workspace),
		"agent-transcripts", threadID,
	)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	content := strings.Join([]string{
		`{"role":"user","message":{"content":[{"type":"text","text":"<user_query>真实 Cursor 问题</user_query>"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"tool_use","input":{"server":"lazymind","toolName":"workflow.list"}}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"真实 Cursor 回答"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(directory, threadID+".jsonl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, err := CursorSessions(context.Background())
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions=%#v err=%v", sessions, err)
	}
	if sessions[0].ThreadID != threadID || sessions[0].ProjectName != "RealProject" ||
		len(sessions[0].Turns) != 1 || sessions[0].Turns[0].User != "真实 Cursor 问题" {
		t.Fatalf("session=%#v", sessions[0])
	}
	resolved, found, err := Workspace(context.Background(), "cursor", threadID)
	if err != nil || !found || resolved != workspace {
		t.Fatalf("workspace=%q found=%v err=%v", resolved, found, err)
	}
	source, ok := ResolveInvocation("cursor", "workflow.list", time.Now())
	if !ok || source.ThreadID != threadID || source.ProjectName != "RealProject" {
		t.Fatalf("source=%#v ok=%v", source, ok)
	}
}

func setTestUserHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}
