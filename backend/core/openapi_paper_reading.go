package main

func paperReadingOpenAPISchemas() map[string]any {
	hash := map[string]any{"type": "string", "pattern": "^[a-fA-F0-9]{64}$", "description": "Original PDF SHA-256; a supplied request hash must match the current source or the server returns409 before cache/model access."}
	ids := array(strSchema())
	evidence := array(refSchema("PDFFormulaEvidence"))
	return map[string]any{
		"ReadingDailyUsage":            objReq([]string{"used", "limit"}, prop("used", map[string]any{"type": "integer", "minimum": 0}), prop("limit", map[string]any{"type": "integer", "minimum": 1})),
		"PDFStructureStatus":           objReq([]string{"status", "available"}, prop("status", strSchema()), prop("available", boolSchema()), prop("error_code", strSchema()), prop("error_message", strSchema()), prop("source_sha256", hash), prop("model", strSchema())),
		"ReadingProviderSelection":     obj(prop("options", array(objReq([]string{"id", "label"}, prop("id", strSchema()), prop("label", strSchema())))), prop("default_label", strSchema()), prop("effective_label", strSchema()), prop("unavailable_reason", strSchema())),
		"ReadingPreparationPolicy":     objReq([]string{"preset", "modes", "limits"}, prop("preset", enumStringSchema("demand", "advance", "full", "custom")), prop("modes", objReq([]string{"pdf_parse", "ai_study"}, prop("pdf_parse", enumStringSchema("on_demand", "automatic", "disabled")), prop("ai_study", enumStringSchema("on_demand", "automatic", "disabled")))), prop("limits", objReq([]string{"daily_pdf_documents", "daily_study_documents", "automatic_concurrency"}, prop("daily_pdf_documents", map[string]any{"type": "integer", "minimum": 1, "maximum": 10000}), prop("daily_study_documents", map[string]any{"type": "integer", "minimum": 1, "maximum": 10000}), prop("automatic_concurrency", map[string]any{"type": "integer", "enum": []int{1}}))), prop("usage", obj(prop("pdf_parse", refSchema("ReadingDailyUsage")), prop("ai_study", refSchema("ReadingDailyUsage")))), prop("automatic_eligible_after", strSchema()), prop("parser_ref", strSchema()), prop("study_model_ref", strSchema()), prop("provider_selections", obj(prop("parser", refSchema("ReadingProviderSelection")), prop("study", refSchema("ReadingProviderSelection"))))),
		"ReadingPreparationRequest":    objReq([]string{"scopes"}, prop("regenerate", boolSchema()), prop("resume_job", strSchema()), prop("scopes", array(enumStringSchema("pdf_parse", "ai_study", "formula", "figure", "table")))),
		"ReadingStudyResult":           objReq([]string{"block_id", "summary"}, prop("block_id", strSchema()), prop("summary", strSchema()), prop("explanation", map[string]any{"oneOf": []any{refSchema("PDFFormulaExplanation"), refSchema("PDFVisualExplanation")}})),
		"ReadingCapabilityStatus":      objReq([]string{"id", "status", "completed", "total"}, prop("results", array(refSchema("ReadingStudyResult"))), prop("id", enumStringSchema("formula", "figure", "table")), prop("status", enumStringSchema("not_requested", "pending", "running", "partial", "succeeded", "failed", "unavailable", "empty")), prop("completed", map[string]any{"type": "integer", "minimum": 0}), prop("total", map[string]any{"type": "integer", "minimum": 0}), prop("running", map[string]any{"type": "integer", "minimum": 0}), prop("failed", map[string]any{"type": "integer", "minimum": 0}), prop("error_message", strSchema())),
		"ReadingPreparationStatus":     objReq([]string{"status"}, prop("round_completed", map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}}), prop("parse_status", strSchema()), prop("source_sha256", hash), prop("job_id", strSchema()), prop("status", enumStringSchema("not_requested", "pending", "running", "succeeded", "failed", "canceled")), prop("progress_current", map[string]any{"type": "integer"}), prop("progress_total", map[string]any{"type": "integer"}), prop("model_requests", map[string]any{"type": "integer"}), prop("error_code", strSchema()), prop("error_message", strSchema()), prop("scopes", array(strSchema())), prop("capabilities", array(refSchema("ReadingCapabilityStatus")))),
		"PDFPaperReadingRequest":       obj(prop("language", enumStringSchema("zh", "en")), prop("force", boolSchema()), prop("source_sha256", hash)),
		"PDFVisualExplanation":         objReq([]string{"summary", "observations", "evidence", "model", "warnings", "source_sha256"}, prop("summary", strSchema()), prop("observations", array(objReq([]string{"text", "evidence_ids", "inferred"}, prop("text", strSchema()), prop("evidence_ids", ids), prop("inferred", boolSchema())))), prop("evidence", evidence), prop("model", strSchema()), prop("warnings", array(strSchema())), prop("source_sha256", hash)),
		"PDFBlockTranslation":          objReq([]string{"block_id", "translated_text", "language", "model", "source_sha256"}, prop("block_id", strSchema()), prop("translated_text", strSchema()), prop("language", enumStringSchema("zh", "en")), prop("model", strSchema()), prop("source_sha256", hash)),
		"PDFVisualExplanationEnvelope": objReq([]string{"data"}, prop("data", refSchema("PDFVisualExplanation"))),
		"PDFBlockTranslationEnvelope":  objReq([]string{"data"}, prop("data", refSchema("PDFBlockTranslation"))),
	}
}
func paperReadingOpenAPIPaths() map[string]any {
	readingOperation := func(summary, schema string, body bool) map[string]any {
		responseSchema := schema
		if schema == "ReadingPreparationRequest" {
			responseSchema = "ReadingPreparationStatus"
		}
		op := map[string]any{"summary": summary, "responses": map[string]any{"200": response(200, "Personal policy or durable preparation status", obj(prop("data", refSchema(responseSchema)))), "400": response(400, "Invalid policy, dependency or limits", refSchema("ErrorResponse")), "403": response(403, "Generation prohibited by personal policy", refSchema("ErrorResponse"))}}
		if body {
			op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": refSchema(schema)}}}
		}
		return op
	}

	progress := readingOperation("Read preparation progress and saved study results", "ReadingPreparationStatus", false)
	progress["parameters"] = []any{map[string]any{"name": "block", "in": "query", "description": "Include the saved explanation for this block", "schema": strSchema()}}
	operation := func(summary, schema string, block bool) map[string]any {
		op := map[string]any{"summary": summary, "description": "Requires document read permission and current source-matched PDF IR. Uses only the selected chat model, without retrieval. Optional source_sha256 binds the request to the displayed PDF and rejects stale sources with409; every response includes the authoritative source_sha256. Language defaults to zh; force refreshes the user/document/source/parser/model/language cache. Evidence quotes and zero-based page coordinates come only from the source IR. Figure/table explanations are contextual: no image pixels are supplied. Paragraph translation accepts only authoritative textual blocks up to 8000 Unicode characters.", "requestBody": map[string]any{"required": false, "content": map[string]any{"application/json": map[string]any{"schema": refSchema("PDFPaperReadingRequest")}}}, "responses": map[string]any{"200": response(200, "Source-grounded reading result", refSchema(schema)), "400": response(400, "Invalid request", refSchema("ErrorResponse")), "404": response(404, "Missing or forbidden document/block", refSchema("ErrorResponse")), "409": response(409, "PDF structure missing or source changed", refSchema("ErrorResponse")), "422": response(422, "Model unavailable or source block too large", refSchema("ErrorResponse")), "502": response(502, "Model request failed or response invalid", refSchema("ErrorResponse"))}}
		if block {
			op["parameters"] = []any{map[string]any{"name": "block", "in": "path", "required": true, "schema": strSchema()}}
		}
		if schema == "PDFVisualExplanationEnvelope" {
			op["parameters"] = append(op["parameters"].([]any), map[string]any{"name": "cached_only", "in": "query", "description": "Only retrieve the current user's saved explanation. Return 204 on a miss without running the model.", "schema": boolSchema()})
			op["responses"].(map[string]any)["204"] = map[string]any{"description": "No saved explanation for this figure or table."}
		}
		return map[string]any{"post": op}
	}
	return map[string]any{
		"/datasets/{dataset}/documents/{document}/paper-questions": map[string]any{"post": map[string]any{
			"summary":    "Generate grounded deep-reading questions for the current paper",
			"parameters": []any{map[string]any{"name": "language", "in": "query", "required": true, "schema": enumStringSchema("en", "zh")}},
			"responses": map[string]any{"200": response(200, "Paper type and up to two validated questions; empty slots use localized defaults",
				obj(prop("data", objReq([]string{"paper_type", "questions"},
					prop("paper_type", enumStringSchema("empirical", "review", "theory", "qualitative", "unknown")),
					prop("questions", array(objReq([]string{"title", "description", "question", "angle"},
						prop("title", strSchema()), prop("description", strSchema()), prop("question", strSchema()),
						prop("angle", enumStringSchema("process", "findings"))))))))),
				"400": response(400, "Invalid language", refSchema("ErrorResponse")),
				"404": response(404, "Paper unavailable", refSchema("ErrorResponse"))}}},
		"/user/reading-preferences":                                                  map[string]any{"get": readingOperation("Read personal AI reading preferences and capability registry", "ReadingPreparationPolicy", false), "put": readingOperation("Replace personal preferences; never process historical documents", "ReadingPreparationPolicy", true)},
		"/datasets/{dataset}/documents/{document}:prepare-reading":                   map[string]any{"post": readingOperation("Prepare or resume this paper, or explicitly regenerate its readings", "ReadingPreparationRequest", true)},
		"/datasets/{dataset}/documents/{document}/reading-preparation":               map[string]any{"get": progress},
		"/datasets/{dataset}/documents/{document}/parse-status":                      map[string]any{"get": map[string]any{"summary": "Observe shared PDF structure and retrieval readiness without submitting new work", "responses": map[string]any{"200": response(200, "Observed parse state", obj(prop("status", enumStringSchema("not_requested", "parsed", "parsing", "failed", "unknown")), prop("task_id", strSchema()), prop("pdf_structure", refSchema("PDFStructureStatus")))), "202": response(202, "Existing parsing in progress", obj(prop("status", strSchema()), prop("pdf_structure", refSchema("PDFStructureStatus"))))}}},
		"/datasets/{dataset}/documents/{document}/pdf-ir/blocks/{block}/explanation": operation("Explain a figure or table using extracted text and cells", "PDFVisualExplanationEnvelope", true),
		"/datasets/{dataset}/documents/{document}/pdf-ir/blocks/{block}/translation": operation("Translate an authoritative original PDF paragraph", "PDFBlockTranslationEnvelope", true),
	}
}
