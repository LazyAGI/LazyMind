package academic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/asyncjob"
	"lazymind/core/chat"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/conversationgroup"
	"lazymind/core/log"
	"lazymind/core/store"
	"lazymind/core/taskcenter"
	"lazymind/core/workflow"
	"lazymind/core/workflow/displaystate"
	workflowdocument "lazymind/core/workflow/document"
	workflowstore "lazymind/core/workflow/store"
)

type WorkflowPaper struct {
	Paper             PaperRef `json:"paper"`
	IsSeed            bool     `json:"is_seed"`
	IsImportant       bool     `json:"is_important"`
	SeedRelation      string   `json:"seed_relation,omitempty"`
	DirectionRelation string   `json:"direction_relation,omitempty"`
	KeyContribution   string   `json:"key_contribution,omitempty"`
}
type ReviewWorkflowInput struct {
	ReviewScope         string          `json:"review_scope,omitempty"`
	UserInstruction     string          `json:"user_instruction"`
	CandidateDirections []string        `json:"candidate_directions"`
	SelectedDirections  []string        `json:"selected_directions"`
	Papers              []WorkflowPaper `json:"papers"`
}

const ChatLaunchJobType = "academic.chat_launch"

var errUnsupportedReviewExpansionMode = errors.New("new reviews support only quick or standard expansion")

type paperLaunch struct {
	SkipExpansion      bool     `json:"skip_expansion"`
	ReviewScope        string   `json:"review_scope,omitempty"`
	Kind               string   `json:"kind"`
	DatasetID          string   `json:"dataset_id"`
	DocumentIDs        []string `json:"document_ids"`
	PaperIDs           []string `json:"paper_ids,omitempty"`
	Direction          string   `json:"direction"`
	UserInstruction    string   `json:"user_instruction"`
	RequestKey         string   `json:"request_key"`
	ExpansionID        string   `json:"expansion_id,omitempty"`
	ExpansionVersion   *int64   `json:"expansion_version,omitempty"`
	ReflectionFirst    bool     `json:"reflection_first"`
	BudgetMode         string   `json:"budget_mode"`
	DirectionSelection string   `json:"direction_selection,omitempty"`
}

func marshal(value any) json.RawMessage { b, _ := json.Marshal(value); return b }
func paperConversationInputs(histories []orm.ChatHistory) ([]string, []map[string]any) {
	updates := []string{}
	interactions := []map[string]any{}
	for _, history := range histories {
		var ext map[string]any
		_ = json.Unmarshal(history.Ext, &ext)
		source, _ := ext["synthetic_source"].(string)
		if text := strings.TrimSpace(history.RawContent); text != "" && strings.TrimSpace(source) == "" {
			updates = append(updates, text)
		}
		// A synthetic turn may ask a real question; retain its saved interaction.
		if ext["ask_pending"] != nil {
			interactions = append(interactions, map[string]any{"questions": ext["ask_pending"], "answered": ext["ask_answered"] == true, "answers": ext["ask_saved_answers"]})
		}
	}
	return updates, interactions
}
func newAcademicConversation(tx *gorm.DB, user, dataset, title, kind string) (string, error) {
	id := uuid.NewString()
	enabled := true
	mode := "auto"
	ext := marshal(map[string]any{"academic_task": kind})
	row := orm.Conversation{ID: id, DisplayName: title, ChannelID: "default", Ext: ext, Models: json.RawMessage(`[]`), SearchConfig: json.RawMessage(`{}`), SourceType: "academic", SourceDatasetID: dataset, SourceDisplayName: title, EnableWorkflow: &enabled, WorkflowMode: &mode, BaseModel: orm.BaseModel{CreateUserID: user, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}}
	return id, tx.Create(&row).Error
}
func resolvePaperSelection(r *http.Request, user, dataset string, ids []string) ([]WorkflowPaper, []map[string]string, error) {
	if !academicDataset(r, user, dataset) {
		return nil, nil, errors.New("academic knowledge base is not accessible")
	}
	result := []WorkflowPaper{}
	invalid := []map[string]string{}
	seenNodes := map[string]bool{}
	seenPapers := map[string]bool{}
	queue := append([]string(nil), ids...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seenNodes[id] {
			continue
		}
		seenNodes[id] = true
		var row orm.Document
		if err := store.DB().Where("id=? AND dataset_id=? AND deleted_at IS NULL", id, dataset).Take(&row).Error; err != nil {
			invalid = append(invalid, map[string]string{"document_id": id, "reason": "文件不存在或无权限"})
			continue
		}
		if strings.EqualFold(row.DocumentType, "FOLDER") {
			offset := 0
			for {
				var children []orm.Document
				if err := store.DB().Where("dataset_id=? AND p_id=? AND deleted_at IS NULL", dataset, id).Order("id").Limit(200).Offset(offset).Find(&children).Error; err != nil {
					return nil, nil, err
				}
				for _, child := range children {
					queue = append(queue, child.ID)
				}
				if len(children) < 200 {
					break
				}
				offset += len(children)
			}
			continue
		}
		var state orm.AcademicDocumentState
		if store.DB().Where("document_id=? AND kind='paper' AND paper_id<>''", id).Take(&state).Error != nil {
			invalid = append(invalid, map[string]string{"document_id": id, "reason": "尚未确认论文身份，请先识别或手动修正"})
			continue
		}
		if seenPapers[state.PaperID] {
			continue
		}
		var work orm.AcademicWork
		if err := store.DB().Where("id=?", state.PaperID).Take(&work).Error; err != nil {
			return nil, nil, err
		}
		seenPapers[work.ID] = true
		var mark orm.AcademicUserPaperState
		if err := store.DB().Where("user_id=? AND dataset_id=? AND paper_id=?", user, dataset, work.ID).Take(&mark).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, err
		}
		ref, refErr := datasetPaperRef(store.DB().WithContext(r.Context()), dataset, work)
		if refErr != nil {
			return nil, nil, refErr
		}
		ref.SourceDocumentID = id
		var link orm.AcademicWorkDocument
		if err := store.DB().Where("dataset_id=? AND document_id=? AND academic_work_id=?", dataset, id, work.ID).Take(&link).Error; err == nil {
			ref.SourceVersion, ref.SourceProvider = link.SourceVersion, link.SourceProvider
			pinPaperURLs(&ref)
		}
		result = append(result, WorkflowPaper{Paper: ref, IsSeed: true, IsImportant: mark.IsImportant})
	}
	return result, invalid, nil
}
func ResolvePaperSelection(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req paperLaunch
	if !parseJSON(r, &req) {
		replyError(w, 400, "INVALID_REQUEST", "invalid selection")
		return
	}
	papers, invalid, err := resolvePaperSelection(r, user, req.DatasetID, req.DocumentIDs)
	if err != nil {
		replyError(w, 403, "FORBIDDEN", err.Error())
		return
	}
	result := map[string]any{"papers": papers, "invalid": invalid}
	if req.Kind == "review" && req.SkipExpansion {
		materials, err := reviewSelectionMaterials(r, user, req.DatasetID, papers)
		if err != nil {
			replyError(w, 422, "REVIEW_NOT_READY", err.Error())
			return
		}
		result["materials"] = materials
	}
	common.ReplyJSON(w, result)
}
func LaunchPaperWorkflow(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req paperLaunch
	if !parseJSON(r, &req) || req.RequestKey == "" || len(req.RequestKey) > 128 {
		replyError(w, 400, "INVALID_REQUEST", "request_key is required")
		return
	}
	if req.Kind != "expansion" && req.Kind != "review" && req.Kind != "reflection" && req.Kind != "ppt" {
		replyError(w, 400, "INVALID_KIND", "invalid paper task")
		return
	}
	expands := req.Kind == "expansion" || req.Kind == "review" && !req.SkipExpansion && req.ExpansionID == ""
	if req.DirectionSelection != "" && (!expands || req.BudgetMode == "fast" ||
		(req.DirectionSelection != "all" && req.DirectionSelection != "manual")) {
		replyError(w, 400, "INVALID_REQUEST", "direction_selection must be all or manual for standard or deep expansion")
		return
	}
	if req.SkipExpansion && (req.Kind != "review" || req.ExpansionID != "" || strings.TrimSpace(req.Direction) != "" || len(req.DocumentIDs) == 0) {
		replyError(w, 400, "INVALID_REQUEST", "skip_expansion requires a review of selected library papers")
		return
	}
	if req.ReviewScope != "" && (!req.SkipExpansion || (req.ReviewScope != "selected" && req.ReviewScope != "direct_references")) {
		replyError(w, 400, "INVALID_REQUEST", "review_scope requires a direct library review")
		return
	}
	if strings.TrimSpace(req.Direction) != "" && len(req.DocumentIDs) > 0 {
		replyError(w, 400, "INVALID_REQUEST", "choose either a direction or library papers")
		return
	}
	if req.PaperIDs != nil && (req.Kind != "review" || (req.ExpansionID == "" && !req.SkipExpansion)) {
		replyError(w, 400, "INVALID_REQUEST", "paper_ids requires a review from expansion results")
		return
	}
	if req.ExpansionID != "" {
		if req.Kind != "review" {
			replyError(w, 400, "INVALID_REQUEST", "history only supports review")
			return
		}
		launchHistoryReview(w, r, user, req)
		return
	}
	papers, invalid, err := resolvePaperSelection(r, user, req.DatasetID, req.DocumentIDs)
	if err != nil {
		replyError(w, 403, "FORBIDDEN", err.Error())
		return
	}
	if len(invalid) > 0 && !req.SkipExpansion {
		replyError(w, 422, "INVALID_SELECTION", string(marshal(invalid)))
		return
	}
	if len(papers) == 0 && (strings.TrimSpace(req.Direction) == "" || (req.Kind != "expansion" && req.Kind != "review")) {
		replyError(w, 422, "PAPER_REQUIRED", "select at least one confirmed paper or supply a direction")
		return
	}
	instruction := strings.TrimSpace(req.UserInstruction)
	if req.Direction != "" {
		instruction = firstNonEmpty(instruction, req.Direction)
	}
	if instruction == "" {
		instruction = "围绕所选论文进行研究"
	}
	input := ReviewWorkflowInput{UserInstruction: instruction, CandidateDirections: []string{}, SelectedDirections: []string{}, Papers: papers}
	if req.SkipExpansion {
		launchSelectedReview(w, r, user, req, input)
		return
	}
	if req.Direction != "" {
		input.CandidateDirections = []string{req.Direction}
		input.SelectedDirections = []string{req.Direction}
	}
	var convID, recordID string
	err = conversationgroup.UserTransaction(r.Context(), store.DB(), user, func(tx *gorm.DB) error {
		if expands {
			var existing orm.AcademicExpansion
			if tx.Where("request_owner=? AND request_key=?", user, req.RequestKey).Take(&existing).Error == nil {
				if existing.DeletedAt != nil {
					return errors.New("request was deleted; start a new request")
				}
				convID = existing.ConversationID
				recordID = existing.ID
				return nil
			}
			if _, valid := depthFor(req.BudgetMode); !valid {
				return errors.New("invalid research depth")
			}
			if req.Kind == "review" && req.BudgetMode == "deep" {
				return errUnsupportedReviewExpansionMode
			}
			seeds, e := seedSources(tx, req.DatasetID, papers)
			if e != nil {
				return e
			}
			mode := firstNonEmpty(req.BudgetMode, "balanced")
			preparation := expansionPreparation{OriginalInstruction: instruction, UserInstruction: instruction, Answers: map[string]string{}, Questions: []preparationQuestion{}, Directions: []preparationDirection{}}
			if mode != "fast" {
				preparation.DirectionSelection = firstNonEmpty(req.DirectionSelection, "all")
			}
			record := orm.AcademicExpansion{DiscoveryMode: "external", SeedSnapshotJSON: marshal(seeds), DiscoveryJSON: json.RawMessage(`[]`), ID: uuid.NewString(), UserID: user, RequestOwner: user, RequestKey: req.RequestKey, DatasetID: req.DatasetID, Title: truncateTitle(instruction), Goal: req.Kind, Status: "preparing", ResultJSON: marshal(input), PreparationRevision: 1, PreparationJSON: marshal(preparation), BudgetMode: mode, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
			if mode == "fast" {
				scope := firstNonEmpty(strings.TrimSpace(req.Direction), "围绕所选论文")
				input.CandidateDirections = []string{scope}
				input.SelectedDirections = []string{scope}
				preparation.Selected = input.SelectedDirections
				preparation.Skipped = true
				convID, e = newAcademicConversation(tx, user, req.DatasetID, "论文扩展："+record.Title, "expansion")
				if e != nil {
					return e
				}
				record.ConversationID = convID
				record.Status = "pending"
				record.PreparationRevision = 0
				record.ResultJSON = marshal(input)
				record.PreparationJSON = marshal(preparation)
			}
			if e = tx.Create(&record).Error; e != nil {
				return e
			}
			recordID = record.ID
			if preparation.Skipped {
				return enqueueAcademicChat(r.Context(), tx, user, convID, "paper_expansion", directExpansionLaunchInstruction, "direct:"+record.ID)
			}
			return enqueuePreparation(r.Context(), tx, record)
		}
		handoff, e := createPaperHandoff(r.Context(), tx, user, req.DatasetID, "", 0, req.Kind, req.RequestKey, input, nil, req.ReflectionFirst)
		if e != nil {
			return e
		}
		convID = handoff.ConversationID
		return nil
	})
	if err != nil {
		if errors.Is(err, errUnsupportedReviewExpansionMode) {
			replyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
			return
		}
		replyError(w, 409, "LAUNCH_FAILED", err.Error())
		return
	}
	common.ReplyJSON(w, map[string]string{"conversation_id": convID, "expansion_id": recordID})
}
func truncateTitle(s string) string {
	r := []rune(s)
	if len(r) > 60 {
		return string(r[:60])
	}
	return s
}
func enqueueAcademicChat(ctx context.Context, tx *gorm.DB, user, conv, workflowID, query, key string) error {
	_, err := asyncjob.EnqueueInTransaction(ctx, tx, asyncjob.EnqueueRequest{JobType: ChatLaunchJobType, ResourceType: "conversation", ResourceID: conv, CreateUserID: user, IdempotencyKey: conv + ":" + key, Payload: map[string]string{"query": query, "workflow_id": workflowID}, MaxAttempts: 3})
	return err
}

type discardChatResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (d *discardChatResponse) Header() http.Header    { return d.header }
func (d *discardChatResponse) WriteHeader(status int) { d.status = status }
func (d *discardChatResponse) Write(b []byte) (int, error) {
	if d.body.Len() < 65536 {
		d.body.Write(b)
	}
	return len(b), nil
}
func (d *discardChatResponse) Flush() {}
func init() {
	chat.AcademicConversationContext = academicChatContext
	chat.AcademicConversationUpdated = func(ctx context.Context, db *gorm.DB, conversation string) {
		var session orm.WorkflowSession
		if db.WithContext(ctx).Where("conversation_id=? AND plugin_id='paper_expansion'", conversation).Order("created_at DESC").Take(&session).Error == nil && workflow.OnAcademicRuntimeChanged != nil {
			workflow.OnAcademicRuntimeChanged(ctx, db, session.ID)
			return
		}
		var history orm.ChatHistory
		if db.WithContext(ctx).Where("conversation_id=?", conversation).Order("seq DESC").Take(&history).Error == nil && history.RunStatus == "failed" {
			db.WithContext(ctx).Model(&orm.AcademicExpansion{}).Where("conversation_id=? AND deleted_at IS NULL", conversation).Updates(map[string]any{"status": "failed", "updated_at": time.Now().UTC()})
		}
	}
	asyncjob.Register(ChatLaunchJobType, runAcademicChat)
	asyncjob.Register("academic.project", projectAcademicResult)
	workflow.OnAcademicRuntimeChanged = func(ctx context.Context, db *gorm.DB, session string) {
		if db == nil || !db.Migrator().HasTable(&orm.AcademicExpansion{}) {
			return
		}
		var s orm.WorkflowSession
		if db.WithContext(ctx).Where("id=? AND plugin_id='paper_expansion'", session).Take(&s).Error != nil {
			return
		}
		var record orm.AcademicExpansion
		if db.WithContext(ctx).Where("conversation_id=? AND deleted_at IS NULL", s.ConversationID).Take(&record).Error != nil {
			return
		}
		payload := expansionProjectionPayload{SessionID: session}
		if s.Status == "completed" {
			if artifacts, err := workflowstore.New(db).ListArtifacts(ctx, record.UserID, session); err == nil {
				for i := range artifacts {
					if value, err := academicArtifactJSON(artifacts[i].Value); err == nil {
						artifacts[i].Value = value
					}
				}
				payload.CompletedArtifacts = artifacts
			}
		}
		req := asyncjob.EnqueueRequest{JobType: "academic.project", ResourceType: "academic_expansion", ResourceID: record.ID, CreateUserID: record.UserID, IdempotencyKey: uuid.NewString(), Payload: payload, MaxAttempts: 5}
		if err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
			_, err := asyncjob.EnqueueInTransaction(ctx, tx, req)
			return err
		}); err != nil {
			log.Logger.Error().Err(err).Str("session_id", session).Msg("enqueue paper expansion projection")
		}
	}
}
func runAcademicChat(ctx context.Context, job asyncjob.Job, _ asyncjob.Reporter) (asyncjob.Result, error) {
	var row orm.Conversation
	if err := store.DB().Where("id=? AND create_user_id=? AND deleted_at IS NULL", job.ResourceID, job.CreateUserID).Take(&row).Error; err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	var payload map[string]string
	if err := json.Unmarshal(job.PayloadJSON, &payload); err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	// A persisted history is the acceptance receipt; never replay a launched Chat.
	var count int64
	if err := store.DB().Model(&orm.ChatHistory{}).Where("conversation_id=?", row.ID).Count(&count).Error; err != nil {
		return asyncjob.Result{}, err
	}
	if count > 0 {
		return asyncjob.Result{}, nil
	}
	if err := store.DB().WithContext(ctx).Model(&orm.AcademicExpansion{}).Where("conversation_id=? AND user_id=? AND deleted_at IS NULL", row.ID, job.CreateUserID).Updates(map[string]any{"status": "running", "updated_at": time.Now().UTC()}).Error; err != nil {
		return asyncjob.Result{}, err
	}
	var task struct {
		Kind string `json:"academic_task"`
	}
	_ = json.Unmarshal(row.Ext, &task)
	name := firstNonEmpty(paperTaskNames[task.Kind], payload["workflow_id"])
	requestBody := map[string]any{"conversation_id": row.ID, "query": payload["query"], "stream": true, "enable_workflow": true, "enable_plugin": true, "workflow_mode": "auto", "mentions": []map[string]string{{"type": "workflow", "resource_id": "builtin:" + payload["workflow_id"], "display_name": name}}}
	if task.Kind == "ppt" {
		attachments, instruction, err := paperChatAttachments(ctx, store.DB(), job.CreateUserID, row.ID)
		if err != nil {
			return asyncjob.Result{}, err
		}
		query := payload["query"] + instruction
		requestBody["query"] = query
		requestBody["input"] = append([]map[string]any{{"input_type": "text", "text": query}}, attachments...)
	}
	body := marshal(requestBody)
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://internal/api/core/conversations:chat", bytes.NewReader(body))
	req.Header.Set("X-User-Id", job.CreateUserID)
	req.Header.Set("Content-Type", "application/json")
	response := &discardChatResponse{header: make(http.Header), status: 200}
	chat.ChatConversations(response, req)
	if response.status >= 400 {
		return asyncjob.Result{}, fmt.Errorf("chat launch returned HTTP %d: %s", response.status, response.body.String())
	}
	return asyncjob.Result{}, nil
}
func createPaperHandoff(ctx context.Context, tx *gorm.DB, user, dataset, record string, version int64, kind, key string, input ReviewWorkflowInput, contents []orm.AcademicPaperContent, reflectionFirst bool) (orm.AcademicHandoff, error) {
	var old orm.AcademicHandoff
	if tx.Where("user_id=? AND request_key=?", user, key).Take(&old).Error == nil {
		return old, nil
	}
	snapshot := handoffContentSnapshot{Sources: []paperSource{}, Contents: contents}
	refs := make([]PaperRef, 0, len(input.Papers))
	for _, paper := range input.Papers {
		refs = append(refs, paper.Paper)
		if paper.IsSeed {
			sources, err := seedSources(tx, dataset, []WorkflowPaper{paper})
			if err != nil {
				return old, err
			}
			snapshot.Sources = append(snapshot.Sources, sources[0])
		} else {
			source, err := matchingLibrarySource(tx, paperSource{Paper: paper.Paper, DatasetID: dataset})
			if err != nil {
				return old, err
			}
			snapshot.Sources = append(snapshot.Sources, source)
		}
	}
	inputJSON := marshal(input)
	if kind != "review" {
		task := PaperTaskInput{UserInstruction: input.UserInstruction, Papers: refs}
		if kind == "reflection" || kind == "ppt" {
			notes, err := paperTaskNotes(ctx, tx, dataset, refs)
			if err != nil {
				return old, err
			}
			task.Notes = notes
		}
		inputJSON = marshal(task)
	}
	conv, err := newAcademicConversation(tx, user, dataset, paperTaskNames[kind]+"："+truncateTitle(input.UserInstruction), kind)
	if err != nil {
		return old, err
	}
	handoff := orm.AcademicHandoff{DatasetID: dataset, ReflectionFirst: reflectionFirst, ID: uuid.NewString(), UserID: user, RequestKey: key, ExpansionID: record, Version: version, Kind: kind, ConversationID: conv, InputJSON: inputJSON, ContentsJSON: marshal(snapshot), CreatedAt: time.Now().UTC()}
	if err = tx.Create(&handoff).Error; err != nil {
		return handoff, err
	}
	query := "请生成" + paperTaskNames[kind] + "。\n" + input.UserInstruction
	if reflectionFirst {
		query += "\n先生成阅读心得，再携带心得和原论文清单生成汇报 PPT。"
	}
	workflowID := "paper_workflow_mock"
	if kind == "review" || kind == "reflection" {
		workflowID = "paper-writing"
	} else if kind == "ppt" {
		workflowID = "ppt-workflow"
	}
	return handoff, enqueueAcademicChat(ctx, tx, user, conv, workflowID, query, key)
}

var errReviewInsufficientContents = errors.New("至少两篇不同论文全文解析成功后才能生成综述")

func snapshotReview(ctx context.Context, tx *gorm.DB, user, dataset string, input ReviewWorkflowInput, requireAllContents bool) (ReviewWorkflowInput, []orm.AcademicPaperContent, error) {
	seen := map[string]bool{}
	papers := []WorkflowPaper{}
	contents := []orm.AcademicPaperContent{}
	ready := 0
	readyHashes := map[string]bool{}
	for _, p := range input.Papers {
		if seen[p.Paper.PaperID] {
			continue
		}
		seen[p.Paper.PaperID] = true
		var work orm.AcademicWork
		if err := tx.Where("id=?", p.Paper.PaperID).Take(&work).Error; err != nil {
			return input, nil, err
		}
		ref, err := datasetPaperRef(tx, dataset, work)
		if err != nil {
			return input, nil, err
		}
		ref.SourceDocumentID = p.Paper.SourceDocumentID
		if p.Paper.SourceProvider != "" || p.Paper.SourceVersion != "" {
			ref.SourceVersion, ref.SourceProvider = p.Paper.SourceVersion, p.Paper.SourceProvider
			ref.PaperURL, ref.PDFURL = p.Paper.PaperURL, p.Paper.PDFURL
			pinPaperURLs(&ref)
		}
		p.Paper = ref
		var mark orm.AcademicUserPaperState
		if err := tx.Where("user_id=? AND dataset_id=? AND paper_id=?", user, dataset, work.ID).Take(&mark).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return input, nil, err
		}
		p.IsImportant = mark.IsImportant
		source := paperSource{Paper: p.Paper, DatasetID: dataset}
		if p.IsSeed {
			seeds, e := seedSources(tx, dataset, []WorkflowPaper{p})
			if e != nil {
				return input, nil, e
			}
			source = seeds[0]
		} else {
			var sourceErr error
			source, sourceErr = matchingLibrarySource(tx, source)
			if sourceErr != nil {
				return input, nil, sourceErr
			}
		}
		content, contentErr := findSourceContent(tx, user, source)
		available := false
		if contentErr == nil {
			contents = append(contents, content)
			available = usablePaperContent(content)
			if available && !readyHashes[content.SourceHash+content.ContentHash] {
				readyHashes[content.SourceHash+content.ContentHash] = true
				ready++
			}
		} else if !errors.Is(contentErr, gorm.ErrRecordNotFound) {
			return input, nil, contentErr
		}
		if requireAllContents && !available {
			return input, nil, errors.New("所选论文全文暂不可用，请刷新后重试")
		}
		papers = append(papers, p)
	}
	input.Papers = papers
	if ready < 2 {
		return input, contents, errReviewInsufficientContents
	}
	return input, contents, nil
}
func selectReviewPapers(input ReviewWorkflowInput, ids []string) (ReviewWorkflowInput, error) {
	if len(ids) == 0 {
		return input, errors.New("请至少选择两篇全文可用论文")
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	papers := make([]WorkflowPaper, 0, len(wanted))
	seen := make(map[string]bool, len(wanted))
	for _, paper := range input.Papers {
		id := paper.Paper.PaperID
		if wanted[id] && !seen[id] {
			papers = append(papers, paper)
			seen[id] = true
		}
	}
	if len(seen) != len(wanted) {
		return input, errors.New("所选论文不属于当前扩展成果，请重新选择")
	}
	input.Papers = papers
	return input, nil
}

func launchHistoryReview(w http.ResponseWriter, r *http.Request, user string, req paperLaunch) {
	if req.ExpansionVersion != nil && *req.ExpansionVersion <= 0 {
		replyError(w, 400, "INVALID_VERSION", "select a completed expansion version")
		return
	}
	var record orm.AcademicExpansion
	if store.DB().Where("id=? AND user_id=? AND deleted_at IS NULL", req.ExpansionID, user).Take(&record).Error != nil {
		replyError(w, 404, "NOT_FOUND", "expansion not found")
		return
	}
	if !academicDataset(r, user, record.DatasetID) {
		replyError(w, 403, "FORBIDDEN", "knowledge base is unavailable")
		return
	}
	var handoff orm.AcademicHandoff
	requestConflict := errors.New("request_key belongs to a different expansion version or paper selection")
	err := conversationgroup.UserTransaction(r.Context(), store.DB(), user, func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND deleted_at IS NULL", record.ID).Take(&record).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id=? AND request_key=?", user, req.RequestKey).Take(&handoff).Error; err == nil {
			if handoff.ExpansionID != record.ID || handoff.Kind != "review" || (req.ExpansionVersion != nil && handoff.Version != *req.ExpansionVersion) {
				return requestConflict
			}
			if req.PaperIDs != nil {
				var previous ReviewWorkflowInput
				if err := json.Unmarshal(handoff.InputJSON, &previous); err != nil {
					return err
				}
				selected, err := selectReviewPapers(previous, req.PaperIDs)
				if err != nil || len(selected.Papers) != len(previous.Papers) {
					return requestConflict
				}
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if record.Version == 0 {
			return errors.New("拓展尚未完成")
		}
		version := record.Version
		if req.ExpansionVersion != nil {
			version = *req.ExpansionVersion
		}
		input, err := completedExpansionInput(tx, record, version)
		if err != nil {
			return err
		}
		if req.UserInstruction != "" {
			input.UserInstruction += "\n\n" + req.UserInstruction
		}
		if req.PaperIDs != nil {
			selected, err := selectReviewPapers(input, req.PaperIDs)
			if err != nil {
				return err
			}
			input = selected
		}
		input, contents, e := snapshotReview(r.Context(), tx, user, record.DatasetID, input, req.PaperIDs != nil)
		if e != nil {
			return e
		}
		handoff, e = createPaperHandoff(r.Context(), tx, user, record.DatasetID, record.ID, version, "review", req.RequestKey, input, contents, false)
		return e
	})
	if err != nil {
		if errors.Is(err, requestConflict) {
			replyError(w, 409, "REQUEST_CONFLICT", err.Error())
			return
		}
		replyError(w, 422, "REVIEW_NOT_READY", err.Error())
		return
	}
	common.ReplyJSON(w, map[string]string{"conversation_id": handoff.ConversationID, "handoff_id": handoff.ID})
}

type expansionProjectionPayload struct {
	SessionID          string                   `json:"session_id"`
	CompletedArtifacts []workflowstore.Artifact `json:"completed_artifacts,omitempty"`
}

func academicArtifactJSON(raw json.RawMessage) (json.RawMessage, error) {
	value, err := workflowdocument.ReadArtifactValue(raw)
	if err != nil {
		return nil, err
	}
	return workflowdocument.ArtifactData(value), nil
}

func rejectExpansionResult(db *gorm.DB, record orm.AcademicExpansion, session orm.WorkflowSession, artifact workflowstore.Artifact, projectionErr error) (asyncjob.Result, error) {
	stale := false
	err := db.Transaction(func(tx *gorm.DB) error {
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND deleted_at IS NULL", record.ID).Take(&record).Error; e != nil {
			return e
		}
		var published orm.AcademicExpansionRound
		e := tx.Where("expansion_id=? AND status='completed'", record.ID).Order("version DESC").Take(&published).Error
		if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if e == nil {
			stale, e = publishedRoundAfter(tx, published, session, artifact)
			if e != nil {
				return e
			}
			if stale {
				return nil
			}
		}
		return tx.Model(&orm.AcademicExpansion{}).Where("id=? AND deleted_at IS NULL", record.ID).Where("EXISTS (SELECT 1 FROM plugin_sessions WHERE id=? AND state_version=? AND status='completed')", session.ID, session.StateVersion).Updates(map[string]any{"status": "failed", "updated_at": time.Now().UTC()}).Error
	})
	if err != nil {
		return asyncjob.Result{}, err
	}
	if stale {
		return asyncjob.Result{}, nil
	}
	return asyncjob.Result{Permanent: true}, projectionErr
}

// Compare the runtime's session, attempt and artifact order, including timestamp ties.
func publishedRoundAfter(tx *gorm.DB, round orm.AcademicExpansionRound, session orm.WorkflowSession, artifact workflowstore.Artifact) (bool, error) {
	if round.SessionID != session.ID {
		var published orm.WorkflowSession
		if e := tx.Where("id=?", round.SessionID).Take(&published).Error; e != nil {
			return false, e
		}
		if !published.CreatedAt.Equal(session.CreatedAt) {
			return published.CreatedAt.After(session.CreatedAt), nil
		}
		return published.ID > session.ID, nil
	}
	var attempt orm.WorkflowSessionStep
	if e := tx.Where("id=?", round.AttemptID).Take(&attempt).Error; e != nil {
		return false, e
	}
	if attempt.Attempt != artifact.Attempt {
		return attempt.Attempt > artifact.Attempt, nil
	}
	var previous orm.WorkflowSlotRevision
	if e := tx.Where("id=?", round.RequestKey).Take(&previous).Error; e != nil {
		return false, e
	}
	return previous.Revision >= artifact.Revision, nil
}

func projectAcademicResult(ctx context.Context, job asyncjob.Job, _ asyncjob.Reporter) (asyncjob.Result, error) {
	var record orm.AcademicExpansion
	db := store.DB().WithContext(ctx)
	if err := db.Where("id=? AND user_id=? AND deleted_at IS NULL", job.ResourceID, job.CreateUserID).Take(&record).Error; err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	if record.Status == "preparing" || record.Status == "awaiting_info" || record.Status == "awaiting_confirmation" || record.Status == "preparation_failed" {
		return asyncjob.Result{}, nil
	}
	var conv orm.Conversation
	if db.Where("id=? AND deleted_at IS NULL", record.ConversationID).Take(&conv).Error != nil {
		return asyncjob.Result{}, nil
	}
	var payload expansionProjectionPayload
	if err := json.Unmarshal(job.PayloadJSON, &payload); err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	var session orm.WorkflowSession
	if err := db.Where("id=? AND conversation_id=? AND create_user_id=?", payload.SessionID, conv.ID, record.UserID).Take(&session).Error; err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	var preparation expansionPreparation
	_ = json.Unmarshal(record.PreparationJSON, &preparation)
	if preparation.ConfirmedAt != nil {
		var fresh int64
		if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND created_at>=?", session.ID, *preparation.ConfirmedAt).Count(&fresh).Error; err != nil {
			return asyncjob.Result{}, err
		}
		if fresh == 0 {
			return asyncjob.Result{}, nil
		}
	}
	artifacts, err := workflowstore.New(db).ListArtifacts(ctx, record.UserID, session.ID)
	if err != nil {
		return asyncjob.Result{}, err
	}
	finalArtifacts := artifacts
	completedSnapshot := len(payload.CompletedArtifacts) > 0
	if completedSnapshot {
		finalArtifacts = payload.CompletedArtifacts
	}
	finalSlot, finalStep := "expansion_result", "compose_result"
	var listMarker *workflowstore.Artifact
	if record.BudgetMode == "fast" || record.BudgetMode == "balanced" {
		for i := range finalArtifacts {
			artifact := &finalArtifacts[i]
			if artifact.ProducerAttemptID == "" || artifact.Validity != "effective" || !artifact.Selected || artifact.Deleted {
				continue
			}
			switch artifact.Slot {
			case "expansion_list_ready": // Fast and historical standard runs.
				listMarker = artifact
				finalSlot, finalStep = "candidate_set", "expand_and_screen"
			case "screened_list_ready":
				listMarker = artifact
				finalSlot, finalStep = "screened_candidates", "screen_and_supplement"
			}
		}
	}
	progress := map[string]json.RawMessage{}
	for _, artifact := range artifacts {
		if artifact.Validity == "effective" && artifact.Selected && !artifact.Deleted {
			value, err := academicArtifactJSON(artifact.Value)
			if err != nil {
				return asyncjob.Result{}, err
			}
			if artifact.Slot == "candidate_set" || artifact.Slot == "screened_candidates" {
				var candidate map[string]any
				if json.Unmarshal(value, &candidate) == nil && (artifact.Slot == "screened_candidates" || candidate["screening_pending"] == true || candidate["list_mode"] == "deep") {
					stepID := "expand_and_screen"
					if artifact.Slot == "screened_candidates" {
						stepID = "screen_and_supplement"
					}
					var step orm.WorkflowSessionStep
					e := db.Where("id=? AND session_id=? AND step_id=? AND status='succeeded' AND validity='effective'", artifact.ProducerAttemptID, session.ID, stepID).Take(&step).Error
					if errors.Is(e, gorm.ErrRecordNotFound) {
						continue
					}
					if e != nil {
						return asyncjob.Result{}, e
					}
					if candidate["list_mode"] == "deep" {
						var previous map[string]struct {
							ArtifactID string `json:"artifact_id"`
							DelayMS    int64  `json:"projection_delay_ms"`
						}
						_ = json.Unmarshal(record.ProgressJSON, &previous)
						delay := max(0, time.Since(step.UpdatedAt).Milliseconds())
						if prior := previous[artifact.Slot]; prior.ArtifactID == artifact.ID {
							delay = prior.DelayMS
						}
						candidate["artifact_id"], candidate["projection_delay_ms"] = artifact.ID, delay
						value = marshal(candidate)
					}
				}
			}
			progress[artifact.Slot] = value
		}
	}
	view, err := displaystate.Read(db, session)
	if err != nil {
		return asyncjob.Result{}, err
	}
	status := view.Status
	switch status {
	case "paused":
		status = "stopped"
	case "waiting":
		status = "awaiting_input"
	}
	var histories []orm.ChatHistory
	if e := db.Where("conversation_id=?", record.ConversationID).Order("seq ASC").Find(&histories).Error; e != nil {
		return asyncjob.Result{}, e
	}
	if len(histories) > 0 && (status == "running" || status == "awaiting_input") {
		var ext map[string]any
		_ = json.Unmarshal(histories[len(histories)-1].Ext, &ext)
		answered, _ := ext["ask_answered"].(bool)
		if pending := ext["ask_pending"]; pending != nil && !answered {
			status = "awaiting_input"
			progress["interaction"] = marshal(pending)
		}
	}
	userUpdates, interactions := paperConversationInputs(histories)

	var latestSession orm.WorkflowSession
	if e := db.Where("conversation_id=?", record.ConversationID).Order("created_at DESC").Take(&latestSession).Error; e != nil {
		return asyncjob.Result{}, e
	}
	currentSession := latestSession.ID == session.ID
	publishingFinal := status == "completed" && slices.ContainsFunc(finalArtifacts, func(artifact workflowstore.Artifact) bool {
		return artifact.Slot == finalSlot && artifact.Validity == "effective" && !artifact.Deleted && artifact.Selected
	})
	if currentSession && !publishingFinal {
		if err = db.Model(&orm.AcademicExpansion{}).Where("id=? AND deleted_at IS NULL", record.ID).Where("EXISTS (SELECT 1 FROM plugin_sessions WHERE id=? AND state_version=?)", session.ID, session.StateVersion).Updates(map[string]any{"status": status, "progress_json": marshal(progress), "updated_at": time.Now().UTC()}).Error; err != nil {
			return asyncjob.Result{}, err
		}
	}
	if status == "failed" || status == "stopped" {
		var failed orm.WorkflowSessionStep
		if db.Where("session_id=? AND validity='effective'", session.ID).Order("created_at DESC").Take(&failed).Error == nil {
			now := time.Now().UTC()
			round := orm.AcademicExpansionRound{DiscoveryMode: record.DiscoveryMode, ID: uuid.NewString(), ExpansionID: record.ID, RequestKey: "failure:" + failed.ID + ":" + status, Status: status, Version: record.Version, InputJSON: record.ResultJSON, ResultJSON: marshal(progress), SessionID: session.ID, AttemptID: failed.ID, CreatedAt: failed.CreatedAt, UpdatedAt: now}
			if e := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&round).Error; e != nil {
				return asyncjob.Result{}, e
			}
		}
	}
	var effectiveResultID string
	for _, artifact := range finalArtifacts {
		if !completedSnapshot && session.Status != "completed" {
			break
		}
		if artifact.Slot != finalSlot || artifact.Validity != "effective" || artifact.Deleted || !artifact.Selected {
			continue
		}
		if listMarker != nil && (listMarker.ProducerAttemptID != artifact.ProducerAttemptID || listMarker.Attempt != artifact.Attempt) {
			continue
		}
		var step orm.WorkflowSessionStep
		// Artifacts carry the producer from the session's frozen workflow definition.
		// New research publishes directly from analysis; existing sessions retain their own terminal step.
		producerStep := firstNonEmpty(artifact.StepID, finalStep)
		q := db.Where("session_id=? AND step_id=? AND status='succeeded'", session.ID, producerStep)
		if !completedSnapshot {
			q = q.Where("validity='effective'")
		}
		if artifact.ProducerAttemptID != "" {
			q = q.Where("id=?", artifact.ProducerAttemptID)
		} else {
			q = q.Where("attempt=?", artifact.Attempt)
		}
		if q.Take(&step).Error != nil {
			continue
		}
		var input ReviewWorkflowInput
		raw, err := academicArtifactJSON(artifact.Value)
		if err != nil {
			return asyncjob.Result{}, err
		}
		var wrapped string
		if json.Unmarshal(raw, &wrapped) == nil {
			raw = []byte(wrapped)
		}
		if err = json.Unmarshal(raw, &input); err != nil {
			return rejectExpansionResult(db, record, session, artifact, err)
		}
		if listMarker != nil {
			var list struct {
				Mode string `json:"list_mode"`
			}
			if e := json.Unmarshal(raw, &list); e != nil {
				return rejectExpansionResult(db, record, session, artifact, e)
			}
			if list.Mode != record.BudgetMode {
				return rejectExpansionResult(db, record, session, artifact, errors.New("paper list mode does not match the confirmed depth"))
			}
		}
		if len(input.SelectedDirections) == 0 || len(input.CandidateDirections) == 0 {
			return rejectExpansionResult(db, record, session, artifact, errors.New("expansion requires selected directions"))
		}
		candidates := map[string]bool{}
		for _, d := range input.CandidateDirections {
			candidates[d] = true
		}
		for _, d := range input.SelectedDirections {
			if !candidates[d] {
				return rejectExpansionResult(db, record, session, artifact, errors.New("selected direction is not a candidate"))
			}
		}
		if slices.ContainsFunc(artifacts, func(current workflowstore.Artifact) bool {
			return current.ID == artifact.ID && current.Validity == "effective" && current.Selected && !current.Deleted
		}) {
			effectiveResultID = artifact.ID
		}
		roundInput := input
		err = conversationgroup.UserTransaction(ctx, db, record.UserID, func(tx *gorm.DB) error {
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND deleted_at IS NULL", record.ID).Take(&record).Error; e != nil {
				return e
			}
			var exists int64
			if e := tx.Model(&orm.AcademicExpansionRound{}).Where("expansion_id=? AND request_key=?", record.ID, artifact.ID).Count(&exists).Error; e != nil {
				return e
			}
			if exists > 0 {
				if currentSession && publishingFinal && effectiveResultID == artifact.ID {
					return tx.Model(&record).Where("EXISTS (SELECT 1 FROM plugin_sessions WHERE id=? AND state_version=?)", session.ID, session.StateVersion).
						Updates(map[string]any{"status": status, "progress_json": marshal(progress)}).Error
				}
				return nil
			}
			input := roundInput
			var newest orm.AcademicExpansionRound
			newestErr := tx.Where("expansion_id=? AND status='completed'", record.ID).Order("version DESC").Take(&newest).Error
			if newestErr != nil && !errors.Is(newestErr, gorm.ErrRecordNotFound) {
				return newestErr
			}
			if newestErr == nil {
				stale, e := publishedRoundAfter(tx, newest, session, artifact)
				if e != nil {
					return e
				}
				if stale {
					return nil
				}
			}
			merged := map[string]WorkflowPaper{}
			sources := map[string]paperSource{}
			order := []string{}
			for _, p := range input.Papers {
				id := p.Paper.PaperID
				if id == "" {
					return errors.New("paper_id is required")
				}
				var work orm.AcademicWork
				if e := tx.Where("id=?", id).Take(&work).Error; e != nil {
					return e
				}
				source, sourceErr := expansionSource(tx, record, id)
				if sourceErr != nil {
					return fmt.Errorf("%w: %v", errUnregisteredExpansionPaper, sourceErr)
				}
				p.Paper, p.IsSeed = source.Paper, source.IsSeed
				sources[id] = source

				var mark orm.AcademicUserPaperState
				if e := tx.Where("user_id=? AND dataset_id=? AND paper_id=?", record.UserID, record.DatasetID, id).Take(&mark).Error; e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
					return e
				}
				p.IsImportant = mark.IsImportant
				if old, ok := merged[id]; ok {
					p.IsSeed = p.IsSeed || old.IsSeed
				} else {
					order = append(order, id)
				}
				merged[id] = p
			}
			input.Papers = []WorkflowPaper{}
			for _, id := range order {
				input.Papers = append(input.Papers, merged[id])
			}
			if strings.TrimSpace(input.UserInstruction) == "" {
				return errors.New("user instruction missing")
			}
			var preparation expansionPreparation
			_ = json.Unmarshal(record.PreparationJSON, &preparation)
			base := firstNonEmpty(preparation.UserInstruction, record.Title)
			for _, answer := range preparation.AnsweredQuestions {
				base += "\n补充：" + answer.Question + "：" + answer.Answer
			}
			input.UserInstruction = paperUserInstruction(base, userUpdates)
			version := record.Version + 1
			now := time.Now().UTC()
			report, e := expansionReportSnapshot(tx, record, session.ID, step.ID, finalArtifacts)
			if e != nil {
				return e
			}
			round := orm.AcademicExpansionRound{DiscoveryMode: record.DiscoveryMode, ID: uuid.NewString(), ExpansionID: record.ID, RequestKey: artifact.ID, Status: "completed", Version: version, InputJSON: marshal(map[string]any{"workflow_input": roundInput, "user_updates": userUpdates, "interactions": interactions, "preparation": json.RawMessage(record.PreparationJSON)}), ResultJSON: marshal(input), ReportJSON: report, SessionID: session.ID, AttemptID: step.ID, CreatedAt: artifact.CreatedAt, UpdatedAt: now}
			if e := tx.Create(&round).Error; e != nil {
				return e
			}
			for _, id := range order {
				if _, err := findSourceContent(tx, record.UserID, sources[id]); errors.Is(err, gorm.ErrRecordNotFound) {
					if _, err = enqueuePaperContent(ctx, tx, record.UserID, sources[id]); err != nil {
						return err
					}
				} else if err != nil {
					return err
				}
			}
			updates := map[string]any{"version": version, "result_json": marshal(input), "report_json": report, "updated_at": now}
			if currentSession && publishingFinal && effectiveResultID == artifact.ID {
				var current int64
				if e := tx.Model(&orm.WorkflowSession{}).Where("id=? AND state_version=?", session.ID, session.StateVersion).Count(&current).Error; e != nil {
					return e
				}
				if current != 0 {
					updates["status"], updates["progress_json"] = status, marshal(progress)
				}
			}
			return tx.Model(&record).Updates(updates).Error
		})
		if err != nil {
			if errors.Is(err, errUnregisteredExpansionPaper) {
				return rejectExpansionResult(db, record, session, artifact, err)
			}
			return asyncjob.Result{}, err
		}
	}
	if currentSession && status == "completed" && session.Status == "completed" && effectiveResultID != "" && record.Goal == "review" && record.AutoReviewID == "" {
		err = advanceAutomaticReview(ctx, db, record, session, effectiveResultID)
	}
	return asyncjob.Result{}, err
}

func advanceAutomaticReview(ctx context.Context, db *gorm.DB, record orm.AcademicExpansion, session orm.WorkflowSession, artifactID string) error {
	return conversationgroup.UserTransaction(ctx, db, record.UserID, func(tx *gorm.DB) error {
		var latest orm.AcademicExpansion
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND deleted_at IS NULL", record.ID).Take(&latest).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if latest.Status != "completed" || latest.AutoReviewID != "" {
			return nil
		}
		var current orm.WorkflowSession
		if err := tx.Where("conversation_id=?", latest.ConversationID).Order("created_at DESC").Take(&current).Error; err != nil {
			return err
		}
		if current.ID != session.ID || current.StateVersion != session.StateVersion || current.Status != "completed" {
			return nil
		}
		var round orm.AcademicExpansionRound
		if err := tx.Where("expansion_id=? AND version=? AND status='completed'", latest.ID, latest.Version).Take(&round).Error; err != nil {
			return err
		}
		if round.RequestKey != artifactID || round.SessionID != session.ID {
			return nil
		}
		research, err := readExpansionResearchState(round.ReportJSON)
		if err != nil || research.ResearchComplete != nil && !*research.ResearchComplete {
			return err
		}
		var input ReviewWorkflowInput
		if err := json.Unmarshal(round.ResultJSON, &input); err != nil {
			return err
		}
		snapshot, contents, snapshotErr := snapshotReview(ctx, tx, latest.UserID, latest.DatasetID, input, false)
		if snapshotErr != nil && !errors.Is(snapshotErr, errReviewInsufficientContents) {
			return snapshotErr
		}
		if slices.ContainsFunc(contents, paperContentProcessing) {
			// Recheck the effective result, since a new round may start while we wait.
			const interval = 5 * time.Second
			runAt := time.Now().Truncate(interval).Add(interval)
			_, err := asyncjob.EnqueueInTransaction(ctx, tx, asyncjob.EnqueueRequest{
				JobType: "academic.project", ResourceType: "academic_expansion", ResourceID: latest.ID, CreateUserID: latest.UserID,
				IdempotencyKey: fmt.Sprintf("review:%s:%d:%d", latest.ID, latest.Version, runAt.Unix()),
				Payload:        expansionProjectionPayload{SessionID: session.ID}, RunAt: runAt, MaxAttempts: 3,
			})
			return err
		}
		if snapshotErr != nil {
			return nil
		}
		contents = slices.DeleteFunc(contents, func(content orm.AcademicPaperContent) bool { return !usablePaperContent(content) })
		paperIDs := make([]string, 0, len(contents))
		for _, content := range contents {
			paperIDs = append(paperIDs, content.PaperID)
		}
		snapshot, err = selectReviewPapers(snapshot, paperIDs)
		if err != nil {
			return err
		}
		handoff, err := createPaperHandoff(ctx, tx, latest.UserID, latest.DatasetID, latest.ID, round.Version, "review", "auto:"+latest.ID, snapshot, contents, false)
		if err != nil {
			return err
		}
		return tx.Model(&latest).Update("auto_review_id", handoff.ID).Error
	})
}

func ListExpansions(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	dataset := r.URL.Query().Get("dataset_id")
	if !academicDataset(r, user, dataset) {
		replyError(w, 403, "FORBIDDEN", "knowledge base unavailable")
		return
	}
	var rows []orm.AcademicExpansion
	if err := store.DB().Where("user_id=? AND dataset_id=? AND deleted_at IS NULL", user, dataset).Order("updated_at DESC").Find(&rows).Error; err != nil {
		replyError(w, 500, "READ_FAILED", err.Error())
		return
	}
	response := map[string]any{"items": rows}
	if r.URL.Query().Get("include_reviews") == "true" {
		items, err := listExpansionRecords(store.DB().WithContext(r.Context()), user, rows)
		if err != nil {
			replyError(w, 500, "READ_FAILED", err.Error())
			return
		}
		reviews, err := listReviewRecords(store.DB(), user, dataset, rows)
		if err != nil {
			replyError(w, 500, "READ_FAILED", err.Error())
			return
		}
		response["items"], response["reviews"] = items, reviews
	}
	common.ReplyJSON(w, response)
}
func GetExpansion(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	var record orm.AcademicExpansion
	if store.DB().Where("id=? AND user_id=? AND deleted_at IS NULL", mux.Vars(r)["expansion_id"], user).Take(&record).Error != nil {
		replyError(w, 404, "NOT_FOUND", "expansion not found")
		return
	}
	if !academicDataset(r, user, record.DatasetID) {
		replyError(w, 403, "FORBIDDEN", "knowledge base unavailable")
		return
	}
	var rounds []orm.AcademicExpansionRound
	if err := store.DB().Where("expansion_id=?", record.ID).Order("created_at").Find(&rounds).Error; err != nil {
		replyError(w, 500, "READ_FAILED", err.Error())
		return
	}
	chatStatus := "uncreated"
	if record.ConversationID != "" {
		chatStatus = "deleted"
	}
	var conv orm.Conversation
	if store.DB().Where("id=? AND create_user_id=?", record.ConversationID, user).Take(&conv).Error == nil {
		chatStatus = "available"
		if conv.DeletedAt != nil {
			chatStatus = "trashed"
		}
	}
	var input ReviewWorkflowInput
	_ = json.Unmarshal(record.ResultJSON, &input)
	ids := []string{}
	for _, p := range input.Papers {
		ids = append(ids, p.Paper.PaperID)
	}
	contents, err := readExpansionContents(store.DB().WithContext(r.Context()), record, ids)
	if err != nil {
		replyError(w, 500, "READ_FAILED", err.Error())
		return
	}

	presence, err := presenceForWorks(r.Context(), r, user, ids, record.DatasetID, true)
	if err != nil {
		replyError(w, 500, "READ_FAILED", err.Error())
		return
	}
	for i := range presence {
		source, e := expansionSource(store.DB(), record, presence[i].WorkID)
		if e != nil {
			continue
		}
		presence[i].Importing, err = activePaperImport(r.Context(), user, record.DatasetID, presence[i].WorkID, source.Paper.SourceVersion, source.Paper.SourceProvider)
		if err != nil {
			replyError(w, 500, "IMPORT_QUERY_FAILED", err.Error())
			return
		}
	}

	handoffs := []academicHandoffLink{}
	if err := store.DB().Model(&orm.AcademicHandoff{}).Select("id", "kind", "conversation_id", "version").Where("user_id=? AND expansion_id=?", user, record.ID).Order("created_at").Find(&handoffs).Error; err != nil {
		replyError(w, 500, "READ_FAILED", err.Error())
		return
	}
	var histories []orm.ChatHistory
	if err := func() error {
		if record.ConversationID == "" {
			return nil
		}
		return store.DB().Select("id", "raw_content", "ext", "seq").Where("conversation_id=?", record.ConversationID).Order("seq").Find(&histories).Error
	}(); err != nil {
		replyError(w, 500, "READ_FAILED", err.Error())
		return
	}
	updates, interactions := paperConversationInputs(histories)
	importance := make(map[string]bool, len(ids))
	for _, id := range ids {
		importance[id] = false
	}
	if len(ids) > 0 {
		var marks []orm.AcademicUserPaperState
		if err := store.DB().Where("user_id=? AND dataset_id=? AND paper_id IN ?", user, record.DatasetID, ids).Find(&marks).Error; err != nil {
			replyError(w, 500, "READ_FAILED", err.Error())
			return
		}
		for _, mark := range marks {
			importance[mark.PaperID] = mark.IsImportant
		}
	}
	depth, _ := depthForExpansion(record)
	var searches []paperDiscovery
	if len(record.DiscoveryJSON) > 0 {
		if err := json.Unmarshal(record.DiscoveryJSON, &searches); err != nil {
			replyError(w, 500, "READ_FAILED", err.Error())
			return
		}
	}
	steps, err := expansionStepProgress(r.Context(), store.DB(), record)
	if err != nil {
		replyError(w, 500, "READ_FAILED", err.Error())
		return
	}
	response := map[string]any{"record": record, "research_guidance": depth.Guidance, "source_queries": searchQueryReceipts(searches), "rounds": rounds, "chat_status": chatStatus, "contents": contents, "material_progress": summarizeExpansionContents(contents), "handoffs": handoffs, "presence": presence, "paper_importance": importance, "user_updates": updates, "interactions": interactions}
	if len(steps) > 0 {
		response["workflow_steps"] = steps
	}
	common.ReplyJSON(w, response)
}

func expansionStepProgress(ctx context.Context, db *gorm.DB, record orm.AcademicExpansion) ([]workflow.StepProgress, error) {
	if record.ConversationID == "" || slices.Contains([]string{"preparing", "awaiting_info", "awaiting_confirmation", "preparation_failed"}, record.Status) {
		return nil, nil
	}
	var session orm.WorkflowSession
	err := db.WithContext(ctx).Where("conversation_id=? AND create_user_id=? AND plugin_id=?", record.ConversationID, record.UserID, "paper_expansion").
		Order("created_at DESC").Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return workflow.ReadStepProgress(ctx, db, &session)
}
func DeleteExpansion(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if !parseJSON(r, &req) || !req.Confirm {
		replyError(w, 400, "CONFIRM_REQUIRED", "confirm deletion of result and expansion Chat")
		return
	}
	err := conversationgroup.UserTransaction(r.Context(), store.DB(), user, func(tx *gorm.DB) error {
		var record orm.AcademicExpansion
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND user_id=?", mux.Vars(r)["expansion_id"], user).Take(&record).Error; e != nil {
			return e
		}
		if record.DeletedAt != nil {
			return nil
		}
		if _, e := asyncjob.CancelResourceJobs(r.Context(), tx, PreparationJobType, "academic_expansion", record.ID, "expansion deleted"); e != nil {
			return e
		}
		if e := func() error {
			if record.ConversationID == "" {
				return nil
			}
			return taskcenter.RemoveAcademicConversation(r.Context(), tx, user, record.ConversationID)
		}(); e != nil {
			return e
		}
		return tx.Model(&record).Updates(map[string]any{"deleted_at": time.Now().UTC(), "status": "cancelled"}).Error
	})
	if err != nil {
		replyError(w, 409, "DELETE_FAILED", err.Error())
		return
	}
	common.ReplyJSON(w, map[string]bool{"deleted": true})
}

var _ io.Writer = (*discardChatResponse)(nil)

// RecoverPaperExpansions reconciles committed Workflow state after a Core restart.
func RecoverPaperExpansions(ctx context.Context, db *gorm.DB) {
	var records []orm.AcademicExpansion
	if !db.Migrator().HasTable(&orm.AcademicExpansion{}) {
		return
	}
	if db.WithContext(ctx).Where("deleted_at IS NULL").Find(&records).Error != nil {
		return
	}
	for _, record := range records {
		if record.ConversationID == "" {
			continue
		}
		chat.AcademicConversationUpdated(ctx, db, record.ConversationID)
	}
}

func academicChatContext(ctx context.Context, db *gorm.DB, user, conversation string) string {
	if db == nil {
		return ""
	}
	if !db.Migrator().HasTable(&orm.AcademicExpansion{}) {
		return ""
	}
	var record orm.AcademicExpansion
	if db.WithContext(ctx).Select("id", "dataset_id", "goal", "version").Where("user_id=? AND conversation_id=? AND deleted_at IS NULL", user, conversation).Take(&record).Error == nil {
		return "论文任务定位信息（用户补充要求以当前消息为准）：\n" + string(marshal(map[string]any{"expansion_id": record.ID, "dataset_id": record.DatasetID, "goal": record.Goal, "version": record.Version})) + "\n使用 paper_expansion，通过 academic_expansion_context 读取原始要求、论文和历史。只补充这一条个人记录；综述由服务另建 Chat。"
	}
	var handoff orm.AcademicHandoff
	if db.WithContext(ctx).Select("id", "dataset_id", "kind").Where("user_id=? AND conversation_id=?", user, conversation).Take(&handoff).Error == nil {
		if handoff.Kind == "ppt" {
			return "" // The launch turn and its ordinary attachments retain the task.
		}
		context := string(marshal(map[string]any{"handoff_id": handoff.ID, "dataset_id": handoff.DatasetID, "kind": handoff.Kind}))
		if handoff.Kind == "review" {
			return "Paper review handoff:\n" + context + "\nStart paper-writing at literature_review. F2 reads this Chat's frozen selection and full texts directly; no input transcription is needed. Publish the real review. Do not start paper_expansion or submit a mock receipt."
		}
		if handoff.Kind == "reflection" {
			return "论文任务交接上下文：\n" + context + "\nFor the initial launch, use paper-writing and select reading_reflection with advance_step_and_hand_off. The step tool reads the frozen paper selection and original user_instruction from this Chat's handoff. Do not copy this JSON into paper_input, bind it as a manuscript, or submit a Mock receipt. After this initial reading_reflection execution, stop for user review without rereading published artifacts or advancing automatically. On subsequent turns, follow the current user request and Workflow Runtime. When the user confirms continuation, including through the Continue control, advance the returned ready_steps; if finish is the only Ready step, execute it without asking for another confirmation."
		}
		return "论文任务交接上下文：\n" + context + "\n读取完整交接后原样提交。材料已接收，生成能力待对接；不声称已生成正式文稿或 PPT。"
	}
	return ""
}

func notifyPaperRecords(ctx context.Context, db *gorm.DB, user, paper string) {
	var records []orm.AcademicExpansion
	if db.WithContext(ctx).Where("user_id=? AND deleted_at IS NULL", user).Find(&records).Error != nil {
		return
	}
	for _, record := range records {
		var input ReviewWorkflowInput
		if json.Unmarshal(record.ResultJSON, &input) != nil {
			continue
		}
		for _, p := range input.Papers {
			if p.Paper.PaperID == paper {
				var session orm.WorkflowSession
				if db.WithContext(ctx).Where("conversation_id=? AND plugin_id='paper_expansion'", record.ConversationID).Order("created_at DESC").Take(&session).Error == nil && workflow.OnAcademicRuntimeChanged != nil {
					workflow.OnAcademicRuntimeChanged(ctx, db, session.ID)
				}
				break
			}
		}
	}
}

// AcademicChatContext exposes only the current owner's navigation and task state.
func AcademicChatContext(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	view := r.URL.Query().Get("view")
	if view != "" && view != "summary" {
		replyError(w, 400, "INVALID_REQUEST", "unknown context view")
		return
	}
	conversation := r.URL.Query().Get("conversation_id")
	var conv orm.Conversation
	err := store.DB().Where("id=? AND create_user_id=? AND deleted_at IS NULL", conversation, user).Take(&conv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		replyError(w, 404, "NOT_FOUND", "Chat not found")
		return
	}
	if err != nil {
		replyError(w, 500, "READ_FAILED", "无法读取论文任务")
		return
	}
	var record orm.AcademicExpansion
	err = store.DB().Where("conversation_id=? AND user_id=? AND deleted_at IS NULL", conversation, user).Take(&record).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		replyError(w, 500, "READ_FAILED", "无法读取论文任务")
		return
	}
	if err == nil {
		if !academicDataset(r, user, record.DatasetID) {
			replyError(w, 403, "FORBIDDEN", "knowledge base unavailable")
			return
		}
		var input ReviewWorkflowInput
		_ = json.Unmarshal(record.ResultJSON, &input)
		ready, processing := 0, 0
		readyHashes := map[string]bool{}
		paperIDs := map[string]struct{}{}
		for _, paper := range input.Papers {
			if _, seen := paperIDs[paper.Paper.PaperID]; seen {
				continue
			}
			paperIDs[paper.Paper.PaperID] = struct{}{}
			source, e := expansionSource(store.DB(), record, paper.Paper.PaperID)
			if e != nil {
				continue
			}
			if content, e := findSourceContent(store.DB(), user, source); e == nil {
				hash := content.SourceHash + content.ContentHash
				if usablePaperContent(content) && !readyHashes[hash] {
					ready++
					readyHashes[hash] = true
				} else if paperContentProcessing(content) {
					processing++
				}
			}
		}

		next := ""
		if record.AutoReviewID != "" {
			var handoff orm.AcademicHandoff
			if store.DB().Where("id=? AND user_id=?", record.AutoReviewID, user).Take(&handoff).Error == nil {
				next = handoff.ConversationID
			}
		}
		research, err := readExpansionResearchState(record.ReportJSON)
		if err != nil {
			replyError(w, 500, "READ_FAILED", err.Error())
			return
		}
		common.ReplyJSON(w, academicChatSummary{expansionResearchState: research, Kind: "expansion", Goal: record.Goal, ExpansionID: record.ID, DatasetID: record.DatasetID, Status: record.Status, Version: record.Version, NextConversationID: next, ReadyCount: ready, ProcessingCount: processing, PaperCount: len(paperIDs)})
		return
	}
	var handoff orm.AcademicHandoff
	query := store.DB().Select("id", "dataset_id", "kind", "expansion_id", "version")
	if view != "summary" {
		query = query.Select("id", "dataset_id", "kind", "expansion_id", "version", "input_json", "reflection_first")
	}
	err = query.Where("conversation_id=? AND user_id=?", conversation, user).Take(&handoff).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		replyError(w, 500, "READ_FAILED", "无法读取论文任务")
		return
	}
	if err == nil {
		if !academicDataset(r, user, handoff.DatasetID) {
			replyError(w, 403, "FORBIDDEN", "knowledge base unavailable")
			return
		}
		source := ""
		dataset := handoff.DatasetID
		available := false
		if handoff.ExpansionID != "" && store.DB().Where("id=? AND user_id=?", handoff.ExpansionID, user).Take(&record).Error == nil {
			dataset = record.DatasetID
			if record.DeletedAt == nil {
				available = true
				var sourceChat orm.Conversation
				if store.DB().Where("id=? AND create_user_id=? AND deleted_at IS NULL", record.ConversationID, user).Take(&sourceChat).Error == nil {
					source = record.ConversationID
				}
			}
		}
		summary := academicChatSummary{HandoffID: handoff.ID, Kind: handoff.Kind, ExpansionID: handoff.ExpansionID, DatasetID: dataset, Version: handoff.Version, SourceConversationID: source, SourceAvailable: available, Status: "awaiting_downstream"}
		if view == "summary" {
			common.ReplyJSON(w, summary)
		} else {
			common.ReplyJSON(w, academicHandoffContext{academicChatSummary: summary, Input: handoff.InputJSON, ReflectionFirst: handoff.ReflectionFirst})
		}
		return
	}
	replyError(w, 404, "PAPER_TASK_NOT_FOUND", "paper task not found")
}
