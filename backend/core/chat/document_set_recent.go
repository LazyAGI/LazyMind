package chat

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
)

// Limit work even if every stored selection has expired. Once the byte budget
// has been reached, finish the current set but do not open another original.
// One set may contain up to twelve 100 MiB PDFs.
const (
	recentPageSize   = 10
	recentCandidates = 128
	recentOriginals  = 24
	recentReadBudget = 128 << 20
)

type recentReaderCursor struct {
	Dataset string    `json:"d"`
	At      time.Time `json:"t"`
	ID      string    `json:"i"`
}

func recentPageToken(dataset string, c orm.Conversation) string {
	raw, _ := json.Marshal(recentReaderCursor{dataset, c.UpdatedAt, c.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Filter using the existing owner + ephemeral + activity index. JSON membership
// is only a prefilter. Check the actual order, digest and every ACL in Go.
func recentScopeQuery(db *gorm.DB, user, dataset, token string) (*gorm.DB, error) {
	q := db.Model(&orm.Conversation{}).
		Where("create_user_id=? AND is_ephemeral=? AND deleted_at IS NULL AND archived_at IS NULL AND is_task_conv=?", user, true, false).
		Where("source_type=? AND ephemeral_expires_at IS NULL", documentSetSource)
	if token != "" {
		var cursor recentReaderCursor
		if len(token) > 2048 {
			return nil, errDocumentScope
		}
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.Dataset != dataset || cursor.ID == "" || cursor.At.IsZero() {
			return nil, errDocumentScope
		}
		q = q.Where("(updated_at, id) < (?, ?)", cursor.At, cursor.ID)
	}
	switch db.Dialector.Name() {
	case "postgres":
		material, _ := json.Marshal([]map[string]string{{"dataset_id": dataset}})
		q = q.Where("(source_context->'document_set')::jsonb @> CAST(? AS jsonb)", string(material))
	case "sqlite":
		// JSON is stored as bytes by GORM. Invalid legacy rows must not abort
		// the entire history page or be interpreted as a different selection.
		q = q.Where(`EXISTS (SELECT 1 FROM json_each(
    CASE WHEN json_valid(CAST(source_context AS TEXT)) THEN CAST(source_context AS TEXT) ELSE '{}' END,
    '$.document_set') AS selection
    WHERE CASE WHEN selection.type='object' THEN json_extract(selection.value, '$.dataset_id') END=?)`, dataset)
	}
	return q.Order("updated_at DESC, id DESC").Limit(recentCandidates + 1), nil
}

type recentSource struct {
	doc.ReaderSource
	Library string `json:"dataset_name"`
}
type recentDocumentChat struct {
	ID      string    `json:"conversation_id"`
	Summary string    `json:"summary"`
	Updated time.Time `json:"update_time"`
	Context struct {
		Paper     bool           `json:"paper_assistant"`
		Documents []recentSource `json:"document_set"`
	} `json:"document_context"`
}

// Cache current identities only for this request, including missing originals.
// Never key by the saved SHA alone: identical PDFs can have different ACLs.
type readerChecks struct {
	files map[[2]string]doc.ReaderSource
	bytes int64
}

func (checks *readerChecks) verify(r *http.Request, db *gorm.DB, caller doc.DatasetCatalogCaller, scope documentSet) (sources []recentSource, stop bool, err error) {
	missing := 0
	for _, s := range scope {
		if _, ok := checks.files[[2]string{s.DatasetID, s.DocumentID}]; !ok {
			missing++
		}
	}
	if len(checks.files)+missing > recentOriginals || missing > 0 && checks.bytes >= recentReadBudget {
		return nil, true, nil
	}
	for _, s := range scope {
		key := [2]string{s.DatasetID, s.DocumentID}
		file, known := checks.files[key]
		if !known {
			file, err = doc.InspectReaderSource(r.Context(), db, caller, s.DatasetID, s.DocumentID)
			checks.bytes += file.Size
			if err != nil {
				if !unavailableToReader(err) {
					return nil, false, err
				}
				file = doc.ReaderSource{}
			}
			checks.files[key] = file
		}
		if file.SHA256 != s.SHA256 {
			return nil, false, nil
		}
		sources = append(sources, recentSource{ReaderSource: file})
	}
	return sources, false, nil
}

func unavailableToReader(err error) bool {
	var e *doc.DocumentServiceError
	return errors.As(err, &e) && (e.Code == doc.DocumentServiceForbidden || e.Code == doc.DocumentServiceNotFound || e.Code == doc.DocumentServiceUnsupported)
}

func listRecentDocumentSets(w http.ResponseWriter, r *http.Request, db *gorm.DB, user string) {
	w.Header().Set("Cache-Control", "private, no-store")
	params := r.URL.Query()
	dataset := strings.TrimSpace(params.Get("dataset_id"))
	if dataset == "" || len(dataset) > 255 {
		common.ReplyErr(w, "missing dataset", 400)
		return
	}
	limit := recentPageSize
	if value := params.Get("page_size"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 {
			common.ReplyErr(w, "invalid page size", 400)
			return
		}
		limit = min(n, limit)
	}
	caller := sidechatDatasetCaller(r, user)
	if err := authorizeReaderAccount(r, caller); err != nil {
		common.ReplyAppErr(w, err)
		return
	}
	db = db.WithContext(r.Context())
	if _, err := doc.ReaderDatasetName(r.Context(), db, caller, dataset); err != nil {
		if !unavailableToReader(err) {
			common.ReplyErr(w, "暂时无法核对资料库", 503)
			return
		}
		common.ReplyErr(w, "无权读取所选资料", 403)
		return
	}
	query, err := recentScopeQuery(db, user, dataset, params.Get("page_token"))
	if err != nil {
		common.ReplyErr(w, "invalid page token", 400)
		return
	}
	var rows []orm.Conversation
	if err := query.Select("id,updated_at,source_context,source_type,source_document_id,chat_executor,is_ephemeral,parent_conversation_id,relation_type,ext").Find(&rows).Error; err != nil {
		common.ReplyErr(w, "query conversations failed", 500)
		return
	}
	out := make([]recentDocumentChat, 0, limit)
	checks := readerChecks{files: make(map[[2]string]doc.ReaderSource)}
	next := ""
	for i, c := range rows {
		if i == recentCandidates || len(out) == limit {
			next = recentPageToken(dataset, rows[i-1])
			break
		}
		scope, ok := savedDocumentSet(c)
		if !ok {
			continue
		}
		belongs := false
		for _, s := range scope {
			if s.DatasetID == dataset {
				belongs = true
				break
			}
		}
		if !belongs {
			continue
		}
		sources, stop, err := checks.verify(r, db, caller, scope)
		if err != nil {
			common.ReplyErr(w, "暂时无法核对原件", 503)
			return
		}
		if stop {
			next = recentPageToken(dataset, rows[i-1])
			break
		}
		if len(sources) == 0 {
			continue
		}
		// Read no question or answer until the full set has passed validation.
		var h orm.ChatHistory
		err = db.Select("raw_content, ext").Where("conversation_id=?", c.ID).Order("seq, create_time, id").Take(&h).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			common.ReplyErr(w, "query conversations failed", 500)
			return
		}
		var meta struct {
			Context json.RawMessage `json:"document_context"`
		}
		if json.Unmarshal(h.Ext, &meta) != nil || !scope.matches(meta.Context) {
			continue
		}
		question := []rune(strings.Join(strings.Fields(h.RawContent), " "))
		if len(question) > 160 {
			question = append(question[:159], '…')
		}
		item := recentDocumentChat{ID: c.ID, Summary: string(question), Updated: c.UpdatedAt.UTC()}
		item.Context.Paper = true
		item.Context.Documents = sources
		out = append(out, item)
	}
	// A large selection can take seconds to hash. Recheck current access
	// once per library before disclosing any names or questions.
	names := make(map[string]string)
	denied := make(map[string]bool)
	visible := out[:0]
	for _, item := range out {
		valid := true
		for j, source := range item.Context.Documents {
			id := source.DatasetID
			if _, ok := names[id]; !ok {
				name, err := doc.ReaderDatasetName(r.Context(), db, caller, id)
				if err != nil {
					if !unavailableToReader(err) {
						common.ReplyErr(w, "暂时无法核对资料库", 503)
						return
					}
					denied[id] = true
				}
				names[id] = name
			}
			if denied[id] {
				valid = false
				break
			}
			item.Context.Documents[j].Library = names[id]
		}
		if valid {
			visible = append(visible, item)
		}
	}
	writeConversationJSON(w, 200, map[string]any{"conversations": visible, "next_page_token": next})
}
