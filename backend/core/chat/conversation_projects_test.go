package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/conversationgroup"
	"lazymind/core/localworkspace"
	"lazymind/core/store"
)

func TestProjectCreationInheritanceTrashAndRestore(t *testing.T) {
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	db := newConversationTestDB(t)
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	ctx := context.Background()
	uid := "user-1"
	root := projectWorkspacePath(t)
	path := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	grant, err := localworkspace.Register(ctx, db.DB, uid, localworkspace.RegisterInput{DisplayName: "directory", CanonicalPath: root, Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	create := func(id string, raw map[string]any) error {
		_, _, err := ensureConversationWithWorkspace(ctx, db.DB, id, id, nil, nil, uid, uid, false, "", nil, nil, raw)
		return err
	}
	if err := create("first", map[string]any{"workspace_id": grant.WorkspaceID, "project_name": "Named"}); err != nil {
		t.Fatal(err)
	}
	var member orm.ConversationGroupMember
	if err := db.Where("conversation_id=?", "first").Take(&member).Error; err != nil {
		t.Fatal(err)
	}
	projectID := member.GroupID
	if err := create("second", map[string]any{"group_id": projectID}); err != nil {
		t.Fatal(err)
	}
	member = orm.ConversationGroupMember{}
	if err := db.Where("conversation_id=?", "second").Take(&member).Error; err != nil || member.GroupID != projectID {
		t.Fatalf("project entry failed: %+v %v", member, err)
	}
	group := orm.ConversationGroup{ID: "ordinary", UserID: uid, Name: "ordinary", NormalizedName: "ordinary"}
	if err := db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	if err := create("conflict", map[string]any{"group_id": group.ID, "workspace_id": grant.WorkspaceID}); err == nil {
		t.Fatal("conflicting group and workspace accepted")
	}
	var count int64
	db.Model(&orm.Conversation{}).Where("id=?", "conflict").Count(&count)
	if count != 0 {
		t.Fatal("conflict left a conversation")
	}
	// All creation paths use the same inheritance helper; forks keep their own lifecycle.
	if err := conversationgroup.UserTransaction(ctx, db.DB, uid, func(tx *gorm.DB) error {
		if err := tx.Create(&orm.Conversation{ID: "fork", DisplayName: "fork", BaseModel: orm.BaseModel{CreateUserID: uid}}).Error; err != nil {
			return err
		}
		return conversationgroup.InheritProject(ctx, tx, uid, "first", "fork")
	}); err != nil {
		t.Fatal(err)
	}
	member = orm.ConversationGroupMember{}
	if err := db.Where("conversation_id=?", "fork").Take(&member).Error; err != nil || member.GroupID != projectID {
		t.Fatalf("inheritance: %+v %v", member, err)
	}
	if err := db.Model(&orm.Conversation{}).Where("id=?", "second").Update("archived_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	request := sidechatRequest(http.MethodDelete, "/api/core/conversation-groups/"+projectID, uid, "", map[string]string{"group_id": projectID})
	response := httptest.NewRecorder()
	DeleteConversationGroup(response, request)
	if response.Code != 200 {
		t.Fatalf("delete: %d %s", response.Code, response.Body.String())
	}
	db.Model(&orm.Conversation{}).Where("id IN ? AND deleted_at IS NOT NULL", []string{"first", "second", "fork"}).Count(&count)
	if count != 3 {
		t.Fatalf("trashed %d conversations", count)
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "keep" {
		t.Fatal("project deletion touched local files")
	}
	request = sidechatRequest(http.MethodPost, "/api/core/conversations/first:restore", uid, "", map[string]string{"name": "first", "conversation_id": "first"})
	response = httptest.NewRecorder()
	RestoreConversation(response, request)
	if response.Code != 200 {
		t.Fatalf("restore: %d %s", response.Code, response.Body.String())
	}
	var project orm.ConversationGroup
	if err := db.Where("id=?", projectID).Take(&project).Error; err != nil || project.DeletedAt != nil {
		t.Fatalf("project not restored: %+v %v", project, err)
	}
	db.Model(&orm.Conversation{}).Where("id IN ? AND deleted_at IS NOT NULL", []string{"second", "fork"}).Count(&count)
	if count != 2 {
		t.Fatal("restore revived unrelated conversations")
	}
	if err := create("reused", map[string]any{"workspace_id": grant.WorkspaceID}); err != nil {
		t.Fatal(err)
	}
	db.Model(&orm.ConversationGroup{}).Where("kind=?", conversationgroup.KindProject).Count(&count)
	if count != 1 {
		t.Fatalf("created duplicate project: %d", count)
	}
	// A replacement at the same path must not inherit the original project.
	if err := os.Rename(root, root+"-previous"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	root = canonicalProjectWorkspacePath(t, root)
	replacement, err := localworkspace.Register(ctx, db.DB, uid, localworkspace.RegisterInput{DisplayName: "replacement", CanonicalPath: root, Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if err := create("replacement", map[string]any{"workspace_id": replacement.WorkspaceID}); err == nil {
		t.Fatal("replacement inherited original project")
	}
	for _, model := range []any{&orm.Conversation{}, &orm.ConversationWorkspaceBinding{}} {
		column := "conversation_id"
		if _, ok := model.(*orm.Conversation); ok {
			column = "id"
		}
		if err := db.Model(model).Where(column+"=?", "replacement").Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("conflict failed to roll back %T: count=%d err=%v", model, count, err)
		}
	}
}

func projectWorkspacePath(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	return canonicalProjectWorkspacePath(t, root)
}

func canonicalProjectWorkspacePath(t *testing.T, root string) string {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

func TestDeleteOrdinaryGroupUngroupsMembersAndPreservesConversations(t *testing.T) {
	db := newConversationTestDB(t)
	store.Init(db.DB, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	const uid = "u1"
	group := orm.ConversationGroup{ID: "ordinary", UserID: uid, Name: "group", NormalizedName: "group", Pinned: true}
	if err := db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	expiry := yesterday.Add(30 * 24 * time.Hour)
	for _, id := range []string{"active", "pinned", "archived", "previously-trashed", "outside"} {
		conv := orm.Conversation{ID: id, BaseModel: orm.BaseModel{CreateUserID: uid}}
		switch id {
		case "pinned":
			conv.PinnedAt = &yesterday
		case "archived":
			conv.ArchivedAt = &yesterday
		case "previously-trashed":
			conv.DeletedAt, conv.TrashExpiresAt = &yesterday, &expiry
		}
		if err := db.Create(&conv).Error; err != nil {
			t.Fatal(err)
		}
		if id != "outside" {
			if err := db.Create(&orm.ConversationGroupMember{ConversationID: id, GroupID: group.ID, UserID: uid}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(id string) orm.Conversation {
		t.Helper()
		var conv orm.Conversation
		if err := db.Where("id=?", id).Take(&conv).Error; err != nil {
			t.Fatal(err)
		}
		return conv
	}
	remove := func(user string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		DeleteConversationGroup(rec, sidechatRequest(http.MethodDelete, "/", user, "", map[string]string{"group_id": group.ID}))
		if rec.Code != want {
			t.Fatalf("delete as %s: %d %s", user, rec.Code, rec.Body.String())
		}
	}
	remove("other-user", http.StatusNotFound)
	remove(uid, http.StatusOK)
	remove(uid, http.StatusNotFound)
	for _, id := range []string{"active", "pinned", "archived"} {
		conv := read(id)
		if conv.DeletedAt != nil || conv.TrashExpiresAt != nil {
			t.Fatalf("%s was moved to Trash", id)
		}
	}
	if pinned := read("pinned").PinnedAt; pinned == nil || !pinned.Equal(yesterday) {
		t.Fatal("group deletion changed the individual pin")
	}
	if archived := read("archived").ArchivedAt; archived == nil || !archived.Equal(yesterday) {
		t.Fatal("group deletion changed the archived state")
	}
	if old := read("previously-trashed"); old.TrashExpiresAt == nil || !old.TrashExpiresAt.Equal(expiry) {
		t.Fatal("group deletion changed an existing trash deadline")
	}
	if read("outside").DeletedAt != nil {
		t.Fatal("group deletion trashed an unrelated conversation")
	}
	visible := orderedConversationIDs(t, "")
	if !slices.Contains(visible, "active") || !slices.Contains(visible, "pinned") || slices.Contains(visible, "archived") {
		t.Fatalf("unexpected conversation history after ungrouping: %v", visible)
	}
	rec := httptest.NewRecorder()
	GetConversationDetail(rec, sidechatRequest(http.MethodGet, "/", uid, "", map[string]string{"name": "active"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("open ungrouped conversation: %d %s", rec.Code, rec.Body.String())
	}
	var count int64
	if err := db.Model(&orm.ConversationGroupMember{}).Where("group_id=?", group.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("ordinary group memberships after deletion: count=%d err=%v", count, err)
	}
	if err := db.Take(&group).Error; err != nil || group.DeletedAt == nil {
		t.Fatalf("ordinary group was not deleted: %v", err)
	}
}
