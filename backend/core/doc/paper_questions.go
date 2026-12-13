package doc

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sync/singleflight"
	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/paperguide"
	"lazymind/core/pdfir"
	"lazymind/core/store"
)

const questionsVersion = "paper-questions-v1"

var questionGeneration singleflight.Group

type readingQuestion struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Question    string `json:"question"`
	Angle       string `json:"angle"`
}
type paperQuestions struct {
	Type      string            `json:"paper_type"`
	Questions []readingQuestion `json:"questions"`
}

func questionExcerpt(text string, limit int) string {
	chars := []rune(strings.Join(strings.Fields(text), " "))
	return string(chars[:min(len(chars), limit)])
}

func questionPassages(meta []byte, displayName string, doc *pdfir.Document) (string, []string) {
	var metadata struct {
		Title    string
		Abstract string
		Keywords []string
	}
	_ = json.Unmarshal(meta, &metadata)
	title := questionExcerpt(metadata.Title, 600)
	if title == "" {
		title = questionExcerpt(displayName, 600)
	}
	passages := []string{}
	add := func(text string, limit int) {
		if text = questionExcerpt(text, limit); text != "" {
			passages = append(passages, text)
		}
	}
	add(metadata.Abstract, 2200)
	add(strings.Join(metadata.Keywords, ", "), 400)
	if doc == nil {
		return title, passages
	}
	headings, prose := 0, 0
	follow := 0
	for _, block := range doc.Blocks {
		heading, kind := paperguide.SourceHeading(block)
		if kind == "references" || kind == "appendix" {
			break
		}
		if heading != "" && headings < 40 {
			add(heading, 140)
			headings++
			if kind == "abstract" || kind == "conclusion" || strings.Contains(strings.ToLower(heading), "contribution") {
				follow = 2
			}
			if heading == strings.TrimSpace(block.Text) {
				continue
			}
		}
		switch block.Type {
		case "abstract", "paragraph", "text":
			if (prose < 10 || follow > 0) && prose < 24 && strings.TrimSpace(block.Text) != "" {
				add(block.Text, 1000)
				prose++
				if follow > 0 {
					follow--
				}
			}
		}
	}
	return title, passages
}

func inferQuestionType(title string, passages []string) string {
	heading := strings.ToLower(title)
	// Explicit self-descriptions also work when the display name is a numeric PDF identifier.
	intro := strings.ToLower(strings.Join(passages[:min(4, len(passages))], " "))
	for _, group := range []struct {
		kind            string
		titles, phrases []string
	}{
		{"review", []string{"a survey", "survey of", "survey on", "survey:", "systematic review", "scoping review", "literature review", "meta-analysis", "综述", "述评"}, []string{"this survey", "this systematic review", "we review", "本文综述"}},
		{"qualitative", []string{"qualitative", "case study", "case studies", "质性", "案例研究"}, []string{"we interviewed", "semi-structured interviews", "本案例研究"}},
		{"theory", []string{"a theory of", "theoretical", "position paper", "理论研究", "观点论文"}, []string{"we prove", "we theorize", "in this position paper", "本文证明"}},
		{"empirical", []string{"empirical", "experimental study", "randomized trial", "实证", "实验研究"}, []string{"we evaluate", "our experiments", "we conducted an experiment", "实验结果表明"}},
	} {
		for _, mark := range group.titles {
			if strings.Contains(heading, mark) {
				return group.kind
			}
		}
		for _, mark := range group.phrases {
			if strings.Contains(intro, mark) {
				return group.kind
			}
		}
	}
	return "unknown"
}

func groundedQuestions(raw []byte, hint string, passages []string) paperQuestions {
	result := paperQuestions{Type: hint, Questions: []readingQuestion{}}
	var model struct {
		Type      string `json:"paper_type"`
		Questions []struct {
			readingQuestion
			Dimension string
			Basis     string
		}
	}
	if json.Unmarshal(raw, &model) != nil {
		return result
	}
	switch model.Type {
	case "empirical", "review", "theory", "qualitative", "unknown":
		result.Type = model.Type
	}
	if result.Type == "unknown" {
		return result
	}
	dimensions, titles, prompts := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, item := range model.Questions {
		q := item.readingQuestion
		q.Title, q.Description, q.Question = strings.TrimSpace(q.Title), strings.TrimSpace(q.Description), strings.TrimSpace(q.Question)
		dim := strings.ToLower(strings.TrimSpace(item.Dimension))
		quote := questionExcerpt(item.Basis, 400)
		if dim == "" || dimensions[dim] || q.Title == "" || titles[q.Title] || q.Description == "" || q.Question == "" || prompts[q.Question] || (q.Angle != "process" && q.Angle != "findings") || len([]rune(quote)) < 5 {
			continue
		}
		for _, passage := range passages {
			if strings.Contains(passage, quote) {
				result.Questions = append(result.Questions, q)
				dimensions[dim], titles[q.Title], prompts[q.Question] = true, true, true
				break
			}
		}
		if len(result.Questions) == 2 {
			break
		}
	}
	return result
}

func GeneratePaperQuestions(w http.ResponseWriter, r *http.Request) {
	h := formulaExplanationHandler{loadModel: loadFormulaExplanationModel, generate: func(ctx context.Context, content, task string, cfg map[string]any) (string, error) {
		return generateStructuredPaperResult(ctx, content, task, questionsVersion, cfg)
	}}
	servePaperQuestions(w, r, h)
}

func servePaperQuestions(w http.ResponseWriter, r *http.Request, model formulaExplanationHandler) {
	lang := r.URL.Query().Get("language")
	if lang != "en" && lang != "zh" {
		formulaExplanationError(w, 400, "Question language must be zh or en.")
		return
	}
	datasetID, documentID := datasetIDFromPath(r), documentIDFromPath(r)
	dataset, _, allowed := requireDatasetPermission(r, datasetID, acl.PermissionDatasetRead)
	if !allowed {
		formulaExplanationError(w, 404, "Document not found or access denied.")
		return
	}
	ctx := r.Context()
	row, ext, err := loadDocumentFileMeta(ctx, datasetID, documentID)
	if err != nil || !paperGuideEligible(*dataset, row) {
		formulaExplanationError(w, 404, "Paper not found.")
		return
	}
	var state orm.AcademicDocumentState
	store.DB().WithContext(ctx).Where("dataset_id=? AND document_id=? AND kind='paper' AND status='succeeded'", datasetID, documentID).Limit(1).Find(&state)
	hash, _ := pdfIRHash(ext)
	var source *pdfir.Document
	if hash != "" {
		ir, _ := pdfIRStatusWithProjection(ctx, row, hash, false)
		source = ir.Document
	}
	title, passages := questionPassages(state.MetadataJSON, row.DisplayName, source)
	if source == nil && len(passages) == 0 {
		service, err := NewDocumentService(DocumentServiceDeps{DB: store.DB(), LazyDB: store.LazyLLMDB()})
		if err == nil {
			roots, err := service.ListDocumentChunks(ctx, DocumentChunksRequest{UserID: store.UserID(r), DatasetID: datasetID, DocumentID: documentID, Caller: datasetCatalogCallerFromRequest(r), SegmentGroup: RootNodeGroup, PageSize: 12})
			if err == nil {
				for _, root := range roots.Chunks {
					if text := questionExcerpt(root.Text, 1200); text != "" {
						passages = append(passages, text)
					}
				}
			}
		}
	}
	hint := inferQuestionType(title, passages)
	fallback := paperQuestions{Type: hint, Questions: []readingQuestion{}}
	if len(passages) == 0 {
		common.ReplyOK(w, fallback)
		return
	}
	user := store.UserID(r)
	config, identity, _, err := model.loadModel(ctx, user)
	if err != nil {
		common.ReplyOK(w, fallback)
		return
	}
	input := map[string]any{"language": lang, "title": title, "passages": passages}
	material, _ := json.Marshal([]any{questionsVersion, identity, hash, input, datasetID, documentID, user})
	key := pdfir.Digest(string(material))
	dir := filepath.Join(filepath.Dir(pdfIRSource(ext)), ".lazymind-artifacts", "paper-reading", pdfIRResource(datasetID, documentID), pdfir.Digest(user))
	path := filepath.Join(dir, "questions-"+key+".json")
	value, _, _ := questionGeneration.Do(key, func() (any, error) {
		if hash != "" {
			if raw, err := os.ReadFile(path); err == nil && json.Valid(raw) {
				return groundedQuestions(raw, hint, passages), nil
			}
		}
		content, _ := json.Marshal(input)
		raw, err := model.generate(ctx, string(content), "paper.reader.questions", config)
		if err != nil {
			return fallback, nil
		}
		result := groundedQuestions([]byte(raw), hint, passages)
		if hash != "" && len(result.Questions) > 0 {
			_ = savePaperReading(dir, path, json.RawMessage(raw))
		}
		return result, nil
	})
	_, currentExt, _, stillAllowed := loadPDFDocument(r, false)
	if !stillAllowed {
		formulaExplanationError(w, 404, "Paper not found.")
		return
	}
	if hash != "" {
		currentHash, err := pdfIRHash(currentExt)
		if err != nil || currentHash != hash {
			formulaExplanationError(w, 409, "The paper changed during question generation.")
			return
		}
	}
	common.ReplyOK(w, value)
}
