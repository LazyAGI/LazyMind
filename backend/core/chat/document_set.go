package chat

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
)

const documentSetSource = "document_set"
const readerSurface = "knowledge_document_preview"

var errDocumentScope = errors.New("所选原件与会话不一致，请重新选择并发起新问答")

// Only the server constructs this typed slice. A decoded JSON array cannot
// activate a reader without passing the original, scope and session checks.
type documentSet []doc.ReaderSource

func (s documentSet) context() map[string]any {
	return map[string]any{"paper_assistant": true, "document_set": s}
}

// Ignore harmless renames. Preserve order: citation numbers are positional.
func (s documentSet) key() string {
	ids := slices.Clone(s)
	for i := range ids {
		ids[i].Name = ""
	}
	data, _ := json.Marshal(ids)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
func (s documentSet) bind(c *orm.Conversation) {
	c.SourceType = documentSetSource
	c.SourceDocumentID = s.key()
	c.SourceContext, _ = json.Marshal(s.context())
	c.IsEphemeral = true
	c.EphemeralExpiresAt = nil
	c.SearchConfig = json.RawMessage("{}")
	c.DisplayName = "所选资料问答"
}

func (s documentSet) matches(raw json.RawMessage) bool {
	var saved struct {
		Paper     bool        `json:"paper_assistant"`
		Documents documentSet `json:"document_set"`
	}
	return len(s) > 0 && json.Unmarshal(raw, &saved) == nil && saved.Paper && s.key() == saved.Documents.key()
}

func (s documentSet) compatible(c orm.Conversation) bool {
	return len(s) > 0 && c.SourceType == documentSetSource && c.SourceDocumentID == s.key() && s.matches(c.SourceContext) &&
		c.ChatExecutor == ChatExecutorLazyMind && c.IsEphemeral && c.EphemeralExpiresAt == nil && c.ParentConversationID == nil &&
		c.RelationType == "" && !c.IsTaskConv && c.ArchivedAt == nil && c.DeletedAt == nil && conversationAgentProfile(c) != topicExplainerProfile
}

func (s documentSet) validHistory(histories []orm.ChatHistory, query, action string) bool {
	if action == chatActionRegeneration && (len(histories) == 0 || histories[len(histories)-1].RawContent != query) {
		return false
	}
	for _, h := range histories {
		var ext struct {
			Context json.RawMessage `json:"document_context"`
		}
		if json.Unmarshal(h.Ext, &ext) != nil || !s.matches(ext.Context) || h.RunStatus == "generating" {
			return false
		}
	}
	return true
}

func invalidSet() *common.AppError {
	return common.ResolveAppError("请仅指定 1 至 12 份不重复的原件并输入问题", 400)
}
func setConflict() *common.AppError { return common.ResolveAppError(errDocumentScope.Error(), 409) }

func parseDocumentSet(raw map[string]any) (documentSet, *common.AppError) {
	ctx, _ := raw["document_context"].(map[string]any)
	values, present := ctx["document_set"]
	if !present {
		return nil, nil
	}
	for k := range raw {
		switch k {
		case "conversation_id", "query", "stream", "surface", "document_context", "action", "initial_model_selection", "skip_sensitive_filter":
		default:
			return nil, invalidSet()
		}
	}
	if raw["surface"] != readerSurface || ctx["paper_assistant"] != true || len(ctx) != 2 {
		return nil, invalidSet()
	}
	if a, ok := raw["action"]; ok && a != chatActionNext && a != chatActionRegeneration {
		return nil, invalidSet()
	}
	// SSE may add a local preference intended for ordinary chats. The reader
	// does not allow a client override of content filtering.
	delete(raw, "skip_sensitive_filter")
	data, _ := json.Marshal(values)
	return decodeDocumentSet(data)
}

func decodeDocumentSet(data []byte) (documentSet, *common.AppError) {
	var s documentSet
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if !json.Valid(data) || dec.Decode(&s) != nil || len(s) < 1 || len(s) > 12 {
		return nil, invalidSet()
	}
	seen := map[[2]string]bool{}
	for _, item := range s {
		pair := [2]string{item.DatasetID, item.DocumentID}
		for _, id := range pair {
			if len(id) == 0 || len(id) > 255 || strings.TrimSpace(id) != id || strings.ContainsAny(id, "/\\%") || strings.IndexFunc(id, unicode.IsControl) >= 0 || id == "." || id == ".." {
				return nil, invalidSet()
			}
		}
		if seen[pair] {
			return nil, invalidSet()
		}
		seen[pair] = true
	}
	return s, nil
}

// The conversations route grants QA access, not document.read. Verify the
// current account independently, then enforce the ACL of every source.
func authorizeReaderAccount(r *http.Request, caller doc.DatasetCatalogCaller) *common.AppError {
	user := caller.UserID
	forbidden := common.ResolveAppError("无权读取所选资料", 403)
	if user == "" || caller.Authorization == "" {
		return forbidden
	}
	var reply struct {
		common.CurrentIdentity
		Data *common.CurrentIdentity `json:"data"`
	}
	if err := common.ApiPost(r.Context(), common.AuthServiceBaseURL()+"/auth/validate", nil, map[string]string{"Authorization": caller.Authorization}, &reply, 5*time.Second); err != nil {
		return common.ResolveAppError("暂时无法核对账号权限", 503)
	}
	id := reply.CurrentIdentity
	if reply.Data != nil {
		id = *reply.Data
	}
	if id.Subject != user || id.TenantID != caller.TenantID || id.Role != "admin" && !slices.Contains(id.Permissions, "*") && !slices.Contains(id.Permissions, "document.read") {
		return forbidden
	}
	return nil
}

func resolveDocumentSet(r *http.Request, db *gorm.DB, user string, in documentSet) (documentSet, *common.AppError) {
	caller := sidechatDatasetCaller(r, user)
	if err := authorizeReaderAccount(r, caller); err != nil {
		return nil, err
	}
	out := make(documentSet, len(in))
	for i, item := range in {
		original, err := doc.InspectReaderSource(r.Context(), db, caller, item.DatasetID, item.DocumentID)
		if err != nil {
			var e *doc.DocumentServiceError
			if errors.As(err, &e) {
				switch e.Code {
				case doc.DocumentServiceForbidden:
					return nil, common.ResolveAppError("无权读取所选资料", 403)
				case doc.DocumentServiceNotFound:
					return nil, setConflict()
				case doc.DocumentServiceUnsupported:
					return nil, common.ResolveAppError(e.Message, 400)
				}
			}
			return nil, common.ResolveAppError("暂时无法核对原件", 503)
		}
		if item.SHA256 != "" && !strings.EqualFold(item.SHA256, original.SHA256) {
			return nil, setConflict()
		}
		out[i] = original
	}
	return out, nil
}

func authorizeDocumentSetRead(w http.ResponseWriter, r *http.Request, db *gorm.DB, c orm.Conversation) (documentSet, bool) {
	if c.SourceType != documentSetSource {
		return nil, true
	}
	w.Header().Set("Cache-Control", "private, no-store")
	s, ok := savedDocumentSet(c)
	if !ok {
		common.ReplyAppErr(w, setConflict())
		return nil, false
	}
	s, err := resolveDocumentSet(r, db, c.CreateUserID, s)
	if err != nil {
		common.ReplyAppErr(w, err)
		return nil, false
	}
	return s, true
}

func savedDocumentSet(c orm.Conversation) (documentSet, bool) {
	var saved struct {
		Set json.RawMessage `json:"document_set"`
	}
	if json.Unmarshal(c.SourceContext, &saved) != nil {
		return nil, false
	}
	s, err := decodeDocumentSet(saved.Set)
	if err != nil || !s.compatible(c) {
		return nil, false
	}
	for _, source := range s {
		if len(source.SHA256) != 64 {
			return nil, false
		}
	}
	return s, true
}
