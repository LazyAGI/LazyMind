package main

import "lazymind/core/chat"

func manualOpenAPISpec() map[string]any {
	schemas, paths := manualSchemas(), manualPaths()
	for name, schema := range githubStarSchemas() {
		schemas[name] = schema
	}
	for path, operations := range githubStarPaths() {
		paths[path] = operations
	}
	for name, schema := range academicWorkflowSchemas() {
		schemas[name] = schema
	}
	for path, operation := range academicWorkflowPaths() {
		paths[path] = operation
	}
	for name, schema := range documentDirectorySchemas() {
		schemas[name] = schema
	}
	for path, operations := range documentDirectoryPaths() {
		paths[path] = operations
	}
	for name, schema := range notificationSchemas() {
		schemas[name] = schema
	}
	for path, operations := range notificationPaths() {
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		for method, operation := range operations.(map[string]any) {
			paths[path].(map[string]any)[method] = operation
		}
	}
	ordinarySchemas, ordinaryPaths := ordinaryTaskOpenAPI()
	for name, schema := range ordinarySchemas {
		schemas[name] = schema
	}
	for name, schema := range subagentModelSchemas() {
		schemas[name] = schema
	}
	for path, operation := range ordinaryPaths {
		paths[path] = operation
	}
	for name, schema := range localExecutionSchemas() {
		schemas[name] = schema
	}
	for path, operations := range localExecutionPaths() {
		paths[path] = operations
	}
	for name, schema := range desktopCloudSchemas() {
		schemas[name] = schema
	}
	for path, operations := range desktopCloudPaths() {
		paths[path] = operations
	}
	for name, schema := range conversationGroupSchemas() {
		schemas[name] = schema
	}
	for path, operations := range conversationGroupPaths() {
		paths[path] = operations
	}
	for name, schema := range vocabularyCloudSchemas() {
		schemas[name] = schema
	}
	for path, operations := range vocabularyCloudPaths() {
		paths[path] = operations
	}
	for name, schema := range learningOpenAPISchemas() {
		schemas[name] = schema
	}
	for path, operations := range learningOpenAPIPaths() {
		paths[path] = operations
	}
	for name, schema := range pdfIROpenAPISchemas() {
		schemas[name] = schema
	}
	for path, operations := range pdfIROpenAPIPaths() {
		paths[path] = operations
	}
	for name, schema := range formulaExplanationOpenAPISchemas() {
		schemas[name] = schema
	}
	for path, operations := range formulaExplanationOpenAPIPaths() {
		paths[path] = operations
	}
	for name, schema := range paperGuideOpenAPISchemas() {
		schemas[name] = schema
	}
	for path, operations := range paperGuideOpenAPIPaths() {
		paths[path] = operations
	}
	for name, schema := range paperReadingOpenAPISchemas() {
		schemas[name] = schema
	}
	for path, operations := range paperReadingOpenAPIPaths() {
		paths[path] = operations
	}
	conversation := schemas["ConversationItem"].(map[string]any)["properties"].(map[string]any)
	conversation["group_id"] = nullableSchema(strSchema())
	conversation["group_kind"] = enumStringSchema("group", "project", "")
	conversation["organizing_run_id"] = nullableSchema(strSchema())
	return map[string]any{
		"components": map[string]any{
			"schemas": forkOpenAPISchemas(schemas),
		},
		"paths": forkOpenAPIPaths(paths),
	}
}

func manualSchemas() map[string]any {
	return map[string]any{
		"ScheduleDependencyResponse": objReq([]string{"id", "source_schedule_id", "source_name", "window_type", "incomplete_policy", "max_wait_seconds"},
			prop("id", strSchema()), prop("source_schedule_id", strSchema()), prop("source_name", strSchema()),
			prop("window_type", strSchema()), prop("content_types", array(strSchema())), prop("incomplete_policy", strSchema()), prop("max_wait_seconds", intSchema())),
		"ScheduleResponse": objReq([]string{"id", "user_id", "name", "remark", "cron_expr", "timezone", "prompt_template", "group_position", "enabled", "run_count", "next_run_at", "created_at"},
			prop("id", strSchema()), prop("user_id", strSchema()), prop("name", strSchema()), prop("remark", strSchema()),
			prop("cron_expr", strSchema()), prop("timezone", strSchema()), prop("prompt_template", strSchema()),
			prop("kb_ids", array(strSchema())), prop("file_ids", array(strSchema())), prop("group_id", strSchema()),
			prop("group_position", intSchema()), prop("dependencies", nullableSchema(array(refSchema("ScheduleDependencyResponse")))),
			prop("enabled", boolSchema()), prop("run_count", intSchema()), prop("last_run_at", strSchema()), prop("next_run_at", strSchema()), prop("created_at", strSchema())),
		"ScheduleListResponse": objReq([]string{"items", "total"}, prop("items", array(refSchema("ScheduleResponse"))), prop("total", intSchema())),
		"ScheduleRunResponse":  objReq([]string{"task_id", "conversation_id"}, prop("task_id", strSchema()), prop("conversation_id", strSchema()), prop("status", strSchema())),
		"AutomationGroupResponse": objReq([]string{"id", "name", "remark", "timezone", "enabled", "created_at", "task_count"},
			prop("id", strSchema()), prop("name", strSchema()), prop("remark", strSchema()), prop("timezone", strSchema()),
			prop("enabled", boolSchema()), prop("created_at", strSchema()), prop("task_count", intSchema())),
		"AutomationGroupListResponse":  objReq([]string{"items", "total"}, prop("items", array(refSchema("AutomationGroupResponse"))), prop("total", intSchema())),
		"AutomationGroupCreateRequest": objReq([]string{"name"}, prop("name", strSchema()), prop("remark", strSchema()), prop("timezone", strSchema())),
		"ScheduleMoveRequest":          obj(prop("group_id", nullableSchema(strSchema())), prop("position", intSchema())),
		"ChatExport": objReq([]string{"index", "title", "filename", "content_type", "start", "end", "export_id"},
			prop("index", intSchema()), prop("title", strSchema()), prop("filename", strSchema()),
			prop("content_type", enumStringSchema("text/markdown")), prop("start", intSchema()), prop("end", intSchema()), prop("export_id", strSchema())),
		"CreateChatExportRequest": objReq([]string{"history_id", "export_id", "filename", "content_type", "content"},
			prop("history_id", strSchema()), prop("export_id", strSchema()), prop("filename", strSchema()),
			prop("content_type", enumStringSchema("text/markdown")), prop("content", strSchema())),
		"ChatExportArtifactResponse": obj(prop("code", intSchema()), prop("data", obj(
			prop("artifact_id", strSchema()), prop("conversation_id", strSchema()), prop("history_id", strSchema()),
			prop("producer_type", strSchema()), prop("filename", strSchema()), prop("slot", strSchema()),
			prop("content_type", strSchema()), prop("seq", intSchema()), prop("value", obj(prop("text", strSchema()))),
			prop("caption", strSchema()), prop("created_at", strSchema())))),
		"EmptyObject": obj(),
		"LocalWorkspace": objReq([]string{"workspace_id", "display_name", "path", "status", "version", "source"},
			prop("workspace_id", strSchema()), prop("display_name", strSchema()), prop("path", strSchema()),
			prop("status", enumStringSchema("active", "revoked", "path_unavailable")), prop("version", int64Schema()),
			prop("source", enumStringSchema("local", "desktop")),
			prop("affected_task_count", int64Schema()),
			prop("permission_mode", enumStringSchema("always_ask", "ask_as_needed", "allow_all")), prop("permission_version", int64Schema())),
		"LocalWorkspaceListResponse": objReq([]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()),
			prop("data", objReq([]string{"items"}, prop("items", array(refSchema("LocalWorkspace")))))),
		"LocalWorkspaceBindingResponse": objReq([]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()),
			prop("data", objReq([]string{"status"}, prop("status", enumStringSchema("none", "active", "revoked", "path_unavailable")),
				prop("workspace_id", strSchema()), prop("workspace", refSchema("LocalWorkspace")), prop("affected_task_count", int64Schema()),
				prop("permission_mode", enumStringSchema("always_ask", "ask_as_needed", "allow_all")), prop("permission_version", int64Schema())))),
		"LocalWorkspacePermissionResponse": objReq([]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()),
			prop("data", objReq([]string{"permission_mode", "permission_version", "effective_at"},
				prop("permission_mode", enumStringSchema("always_ask", "ask_as_needed", "allow_all")), prop("permission_version", int64Schema()), prop("user_permission_version", int64Schema()), prop("effective_at", enumStringSchema("next_request"))))),
		"LocalWorkspaceRevokeResponse": objReq([]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()),
			prop("data", objReq([]string{"workspace_id", "status", "version", "affected_task_count", "stop_requested", "stop_failed_count"},
				prop("workspace_id", strSchema()), prop("status", enumStringSchema("revoked")), prop("version", int64Schema()),
				prop("affected_task_count", int64Schema()), prop("stop_requested", boolSchema()), prop("stop_failed_count", int64Schema())))),
		"LocalWorkspaceErrorResponse": objReq([]string{"code", "message"}, prop("code", intSchema()), prop("message", strSchema()),
			prop("data", obj(prop("detail", obj(prop("reason", strSchema())))))),
		"ErrorResponse": obj(
			prop("code", intSchema()),
			prop("message", strSchema()),
		),
		"CurrentMemoryDocument": map[string]any{
			"type": "object",
			"additionalProperties": map[string]any{
				"oneOf": []any{
					map[string]any{
						"type":     "string",
						"nullable": true,
					},
					array(strSchema()),
					refSchema("CurrentMemoryDocument"),
				},
			},
		},
		"CurrentMemoryLocalizedText": map[string]any{
			"type":                 "object",
			"additionalProperties": strSchema(),
		},
		"CurrentMemoryPresentationField": objReq(
			[]string{"path", "labels", "summary_role"},
			prop("path", strSchema()),
			prop("labels", refSchema("CurrentMemoryLocalizedText")),
			prop("summary_role", enumStringSchema("title", "subtitle", "description", "tag", "none")),
		),
		"CurrentMemoryPresentationSection": objReq(
			[]string{"path", "labels", "fields"},
			prop("path", strSchema()),
			prop("labels", refSchema("CurrentMemoryLocalizedText")),
			prop("fields", array(refSchema("CurrentMemoryPresentationField"))),
		),
		"CurrentMemoryPresentation": objReq(
			[]string{"fallbacks", "sections"},
			prop("fallbacks", map[string]any{
				"type":                 "object",
				"additionalProperties": refSchema("CurrentMemoryLocalizedText"),
			}),
			prop("sections", array(refSchema("CurrentMemoryPresentationSection"))),
		),
		"CurrentMemorySoulData": objReq(
			[]string{"document", "template_version", "presentation", "updated_at"},
			prop("document", refSchema("CurrentMemoryDocument")),
			prop("template_version", intSchema()),
			prop("presentation", refSchema("CurrentMemoryPresentation")),
			prop("updated_at", int64Schema()),
		),
		"CurrentMemorySoulResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("CurrentMemorySoulData")),
		),
		"CurrentMemoryOperation": objReq(
			[]string{"op", "path"},
			prop("op", enumStringSchema("set", "clear", "add", "remove")),
			prop("path", strSchema()),
			prop("value", strSchema()),
		),
		"CurrentMemoryOperationsRequest": objReq(
			[]string{"operations"},
			prop("operations", array(refSchema("CurrentMemoryOperation"))),
		),
		"CurrentMemoryProfileData": objReq(
			[]string{"document", "template_version", "presentation", "updated_at"},
			prop("document", refSchema("CurrentMemoryDocument")),
			prop("template_version", intSchema()),
			prop("presentation", refSchema("CurrentMemoryPresentation")),
			prop("updated_at", int64Schema()),
		),
		"CurrentMemoryProfileResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("CurrentMemoryProfileData")),
		),
		"CurrentMemoryAvatarData": objReq(
			[]string{"kind", "content_type", "size", "updated_at"},
			prop("kind", enumStringSchema("soul", "profile")),
			prop("content_type", enumStringSchema("image/png", "image/jpeg", "image/webp")),
			prop("size", int64Schema()),
			prop("updated_at", int64Schema()),
		),
		"CurrentMemoryAvatarResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("CurrentMemoryAvatarData")),
		),
		"CurrentMemoryPreferenceItem": objReq(
			[]string{"name", "summary", "created_at", "updated_at"},
			prop("name", strSchema()),
			prop("summary", strSchema()),
			prop("created_at", dateTimeSchema()),
			prop("updated_at", dateTimeSchema()),
		),
		"CurrentMemoryPreferenceProjectionState": objReq(
			[]string{"stored_items", "full_projection_chars", "projected_items", "projected_chars", "projection_truncated", "max_chars"},
			prop("max_chars", intSchema()),
			prop("stored_items", intSchema()),
			prop("full_projection_chars", intSchema()),
			prop("projected_items", intSchema()),
			prop("projected_chars", intSchema()),
			prop("projection_truncated", boolSchema()),
		),
		"CurrentMemoryReferenceSource": objReq(
			[]string{"kind", "conversation_id"},
			prop("kind", enumStringSchema("memory_review", "chat_explicit")),
			prop("conversation_id", strSchema()),
		),
		"CurrentMemoryReference": objReq(
			[]string{"name", "summary", "created_at", "updated_at", "source", "application_scenarios", "preference_details", "reason"},
			prop("name", strSchema()),
			prop("summary", strSchema()),
			prop("created_at", dateTimeSchema()),
			prop("updated_at", dateTimeSchema()),
			prop("source", refSchema("CurrentMemoryReferenceSource")),
			prop("application_scenarios", strSchema()),
			prop("preference_details", strSchema()),
			prop("reason", strSchema()),
		),
		"CurrentMemoryPreferenceListData": objReq(
			[]string{"items", "total_size", "etag", "updated_at", "projection_state"},
			prop("items", array(refSchema("CurrentMemoryPreferenceItem"))),
			prop("total_size", int64Schema()),
			prop("etag", strSchema()),
			prop("updated_at", int64Schema()),
			prop("projection_state", refSchema("CurrentMemoryPreferenceProjectionState")),
		),
		"PreferenceOrganizerReceipt": objReq(
			[]string{"operation_id", "action", "names", "status", "changes", "applied_steps", "failed_steps"},
			prop("operation_id", strSchema()),
			prop("action", enumStringSchema("merge", "move_to_episode", "delete")),
			prop("names", array(strSchema())),
			prop("status", enumStringSchema("pending", "applied", "idempotent", "partial", "failed", "unknown")),
			prop("changes", intSchema()),
			prop("applied_steps", array(strSchema())),
			prop("failed_steps", array(strSchema())),
			prop("before_etag", strSchema()),
			prop("etag", strSchema()),
			prop("episode_id", strSchema()),
		),
		"PreferenceOrganizerResult": obj(
			prop("passes_attempted", intSchema()),
			prop("passes", array(refSchema("PreferenceOrganizerPass"))),
			prop("total_changes", intSchema()),
			// Keep budget_exhausted readable in historical task results; new runs do not emit it.
			prop("outcome", enumStringSchema("organized", "organized_with_remaining", "no_safe_changes", "budget_exhausted", "stale_state", "partial", "failed")),
			prop("reason", strSchema()),
			prop("target_reached", boolSchema()),
			prop("stop_reason", strSchema()),
			prop("initial_state", refSchema("PreferenceOrganizerState")),
			prop("final_state", refSchema("PreferenceOrganizerState")),
			prop("observed_state", refSchema("PreferenceOrganizerState")),
		),
		"PreferenceOrganizerState": objReq(
			[]string{"stored_items", "full_projection_chars", "projected_items", "projected_chars", "projection_truncated", "etag"},
			prop("stored_items", intSchema()),
			prop("full_projection_chars", intSchema()),
			prop("projected_items", intSchema()),
			prop("projected_chars", intSchema()),
			prop("projection_truncated", boolSchema()),
			prop("etag", strSchema()),
			prop("max_chars", intSchema()),
			prop("updated_at", dateTimeSchema()),
		),
		"PreferenceOrganizerPass": objReq(
			[]string{"pass_number", "plan_hash", "before", "receipts", "changes", "operation_count", "outcome"},
			prop("pass_number", intSchema()),
			prop("plan_hash", strSchema()),
			prop("before", refSchema("PreferenceOrganizerState")),
			prop("after", nullableSchema(refSchema("PreferenceOrganizerState"))),
			prop("receipts", array(refSchema("PreferenceOrganizerReceipt"))),
			prop("changes", intSchema()),
			prop("operation_count", intSchema()),
			prop("outcome", strSchema()),
		),
		"PreferenceOrganizerTaskData": objReq(
			[]string{"task_id", "status", "created_at"},
			prop("task_id", strSchema()),
			prop("status", enumStringSchema("pending", "running", "done", "failed", "skipped")),
			prop("waiting_reason", enumStringSchema("memory_review", "resources")),
			prop("current_state", refSchema("PreferenceOrganizerState")),
			prop("result_validity", enumStringSchema("current", "stale", "unknown")),
			prop("invalidation_reason", enumStringSchema("state_unavailable", "missing_snapshot", "preference_changed", "budget_changed")),
			prop("result", refSchema("PreferenceOrganizerResult")),
			prop("error_code", strSchema()),
			prop("error_message", strSchema()),
			prop("created_at", dateTimeSchema()),
			prop("started_at", dateTimeSchema()),
			prop("finished_at", dateTimeSchema()),
		),
		"PreferenceOrganizerTaskResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()), prop("message", strSchema()),
			prop("data", nullableSchema(refSchema("PreferenceOrganizerTaskData"))),
		),
		"CurrentMemoryPreferenceListResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("CurrentMemoryPreferenceListData")),
		),
		"CurrentMemoryPreferenceDetailData": objReq(
			[]string{"item", "reference_status", "reference"},
			prop("item", refSchema("CurrentMemoryPreferenceItem")),
			prop("reference_status", enumStringSchema("available", "missing")),
			prop("reference", nullableSchema(refSchema("CurrentMemoryReference"))),
		),
		"CurrentMemoryPreferenceDetailResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("CurrentMemoryPreferenceDetailData")),
		),
		"CurrentMemoryPreferenceOrderRequest": objReq(
			[]string{"ordered_names", "expected_etag"},
			prop("ordered_names", array(strSchema())),
			prop("expected_etag", strSchema()),
		),
		"CurrentMemoryConflictData": obj(
			prop("current_etag", strSchema()),
		),
		"CurrentMemoryErrorResponse": objReq(
			[]string{"code", "message"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("CurrentMemoryConflictData")),
		),
		"ConversationOpeningState": objReq([]string{"batch", "pending", "revision", "completed", "failed", "skipped", "unprocessed"},
			prop("batch", obj(prop("id", strSchema()), prop("status", enumStringSchema("idle", "running", "paused", "done", "failed")), prop("scanned", int64Schema()), prop("scan_complete", boolSchema()))),
			prop("pending", int64Schema()), prop("revision", int64Schema()), prop("completed", int64Schema()), prop("failed", int64Schema()), prop("skipped", int64Schema()), prop("unprocessed", int64Schema())),
		"Algo": obj(
			prop("algo_id", strSchema()),
			prop("description", strSchema()),
			prop("display_name", strSchema()),
		),
		"ParserConfig": obj(
			prop("name", strSchema()),
			prop("params", obj()),
			prop("type", strSchema()),
		),
		"Dataset": obj(
			prop("name", strSchema()),
			prop("dataset_id", strSchema()),
			prop("display_name", strSchema()),
			prop("desc", strSchema()),
			prop("cover_image", strSchema()),
			prop("state", strSchema()),
			prop("is_empty", boolSchema()),
			prop("document_count", int64Schema()),
			prop("paper_count", int64Schema()),
			prop("pdf_attachment_count", int64Schema()),
			prop("document_size", int64Schema()),
			prop("segment_count", int64Schema()),
			prop("token_count", int64Schema()),
			prop("parsers", array(refSchema("ParserConfig"))),
			prop("algo", refSchema("Algo")),
			prop("creator", strSchema()),
			prop("is_owner", boolSchema()),
			prop("create_time", dateTimeSchema()),
			prop("update_time", dateTimeSchema()),
			prop("acl", array(strSchema())),
			prop("share_type", strSchema()),
			prop("type", strSchema()),
			prop("tags", array(strSchema())),
			prop("default_dataset", boolSchema()),
			prop("created_by_data_source", boolSchema()),
			prop("source_type", strSchema()),
		),
		"ListAlgosResponse":      obj(prop("algos", array(refSchema("Algo")))),
		"AllDatasetTagsResponse": obj(prop("tags", array(strSchema()))),
		"ListDatasetsResponse": obj(
			prop("datasets", array(refSchema("Dataset"))),
			prop("total_size", intSchema()),
			prop("next_page_token", strSchema()),
		),
		"SetDefaultDatasetRequest":   objReq([]string{"name"}, prop("name", strSchema())),
		"UnsetDefaultDatasetRequest": objReq([]string{"name"}, prop("name", strSchema())),
		"DocumentTableColumn": obj(
			prop("id", intSchema()),
			prop("display_name", strSchema()),
			prop("type", strSchema()),
			prop("desc", strSchema()),
			prop("sample", strSchema()),
			prop("source_column", strSchema()),
			prop("index_type", strSchema()),
		),
		"Doc": obj(
			prop("name", strSchema()),
			prop("document_id", strSchema()),
			prop("display_name", strSchema()),
			prop("document_size", int64Schema()),
			prop("dataset_id", strSchema()),
			prop("dataset_display", strSchema()),
			prop("p_id", strSchema()),
			prop("creator", strSchema()),
			prop("uri", strSchema()),
			prop("file_url", strSchema()),
			prop("download_file_url", strSchema()),
			prop("columns", array(refSchema("DocumentTableColumn"))),
			prop("create_time", strSchema()),
			prop("update_time", strSchema()),
			prop("tags", array(strSchema())),
			prop("file_id", strSchema()),
			prop("data_source_type", strSchema()),
			prop("file_system_path", strSchema()),
			prop("type", strSchema()),
			prop("convert_file_uri", strSchema()),
			prop("rel_path", strSchema()),
			prop("document_stage", strSchema()),
			prop("pdf_convert_result", strSchema()),
			prop("child_document_count", int64Schema()),
			prop("child_folder_count", int64Schema()),
			prop("recursive_document_count", int64Schema()),
			prop("recursive_folder_count", int64Schema()),
			prop("recursive_file_size", int64Schema()),
			prop("children", array(refSchema("Doc"))),
		),
		"ListDocumentsResponse": obj(
			prop("documents", array(refSchema("Doc"))),
			prop("total_size", intSchema()),
			prop("next_page_token", strSchema()),
		),
		"SearchDocumentsRequest": obj(
			prop("parent", strSchema()),
			prop("p_id", strSchema()),
			prop("dir_path", strSchema()),
			prop("order_by", strSchema()),
			prop("page_token", strSchema()),
			prop("page_size", intSchema()),
			prop("keyword", strSchema()),
			prop("recursive", boolSchema()),
		),
		"BatchDeleteDocumentRequest": objReq([]string{"parent", "names"}, prop("parent", strSchema()), prop("names", array(strSchema()))),
		"UserInfo":                   obj(prop("id", strSchema()), prop("name", strSchema())),
		"DocumentCreatorsResponse":   obj(prop("creators", array(refSchema("UserInfo")))),
		"DocumentTagsResponse":       obj(prop("tags", array(strSchema()))),
		"DatasetRole":                obj(prop("role", strSchema()), prop("display_name", strSchema())),
		"DatasetMember": obj(
			prop("name", strSchema()),
			prop("dataset_id", strSchema()),
			prop("user_id", strSchema()),
			prop("user", strSchema()),
			prop("group", strSchema()),
			prop("role", refSchema("DatasetRole")),
			prop("create_time", strSchema()),
			prop("group_id", strSchema()),
		),
		"ListDatasetMembersResponse": obj(
			prop("dataset_members", array(refSchema("DatasetMember"))),
			prop("next_page_token", strSchema()),
		),
		"SearchDatasetMemberRequest": obj(
			prop("parent", strSchema()),
			prop("name_prefix", strSchema()),
			prop("is_all", boolSchema()),
			prop("page_token", strSchema()),
			prop("page_size", intSchema()),
		),
		"BatchAddDatasetMemberRequest": obj(
			prop("parent", strSchema()),
			prop("user_name_list", array(strSchema())),
			prop("group_name_list", array(strSchema())),
			prop("user_id_list", array(strSchema())),
			prop("group_id_list", array(strSchema())),
			prop("role", obj(prop("role", strSchema()))),
		),
		"BatchAddDatasetMemberResponse": obj(prop("dataset_members", array(refSchema("DatasetMember")))),
		"UpdateDatasetMemberRequest": obj(
			prop("dataset_member", refSchema("DatasetMember")),
			prop("update_mask", obj(prop("paths", array(strSchema())))),
		),
		"TaskFile": obj(
			prop("display_name", strSchema()),
			prop("stored_name", strSchema()),
			prop("stored_path", strSchema()),
			prop("parse_stored_path", strSchema()),
			prop("file_size", int64Schema()),
			prop("relative_path", strSchema()),
			prop("content_type", strSchema()),
		),
		"TaskDocumentInfo": obj(
			prop("document_id", strSchema()),
			prop("display_name", strSchema()),
			prop("document_state", strSchema()),
			prop("document_size", int64Schema()),
		),
		"TaskInfo": obj(
			prop("total_document_size", int64Schema()),
			prop("total_document_count", int64Schema()),
			prop("succeed_document_size", int64Schema()),
			prop("succeed_document_count", int64Schema()),
			prop("succeed_token_count", int64Schema()),
			prop("failed_document_size", int64Schema()),
			prop("failed_document_count", int64Schema()),
			prop("filtered_document_count", int64Schema()),
		),
		"TaskPayload": obj(
			prop("data_source_type", strSchema()),
			prop("task_type", strSchema()),
			prop("document_pid", strSchema()),
			prop("display_name", strSchema()),
			prop("document_id", strSchema()),
			prop("document_ids", array(strSchema())),
			prop("files", array(refSchema("TaskFile"))),
			prop("reparse_groups", array(strSchema())),
			prop("reparse_mode", strSchema()),
			prop("document_tags", array(strSchema())),
			prop("target_dataset_id", strSchema()),
			prop("target_path", strSchema()),
			prop("target_pid", strSchema()),
		),
		"CreateTaskItem": obj(
			prop("task", refSchema("TaskPayload")),
			prop("task_id", strSchema()),
			prop("cross_dataset", boolSchema()),
			prop("upload_file_id", strSchema()),
			prop("content_hash", strSchema()),
		),
		"CreateTaskRequest": objReq([]string{"items"}, prop("paper_import", objReq([]string{"idempotency_key", "library_paper_id", "title"}, prop("idempotency_key", strSchema()), prop("library_paper_id", strSchema()), prop("title", strSchema()), prop("paper", obj()))), prop("parent", strSchema()), prop("items", array(refSchema("CreateTaskItem")))),
		"TaskResponse": obj(
			prop("name", strSchema()),
			prop("task_id", strSchema()),
			prop("document_id", strSchema()),
			prop("data_source_type", strSchema()),
			prop("task_state", strSchema()),
			prop("creator", strSchema()),
			prop("err_msg", strSchema()),
			prop("task_info", refSchema("TaskInfo")),
			prop("document_info", array(refSchema("TaskDocumentInfo"))),
			prop("files", array(refSchema("TaskFile"))),
			prop("create_time", strSchema()),
			prop("start_time", strSchema()),
			prop("finish_time", strSchema()),
			prop("display_name", strSchema()),
			prop("task_type", strSchema()),
			prop("target_dataset_id", strSchema()),
			prop("target_pid", strSchema()),
			prop("parse_stored_path", strSchema()),
			prop("pdf_convert_result", strSchema()),
			prop("convert_required", boolSchema()),
			prop("convert_status", strSchema()),
			prop("convert_error", strSchema()),
		),
		"CreateTasksResponse":      obj(prop("tasks", array(refSchema("TaskResponse"))), prop("paper_import_batch_id", strSchema())),
		"StartTaskRequest":         objReq([]string{"task_ids"}, prop("task_ids", array(strSchema())), prop("start_mode", strSchema())),
		"StartTaskResult":          obj(prop("task_id", strSchema()), prop("document_id", strSchema()), prop("display_name", strSchema()), prop("status", strSchema()), prop("submit_status", strSchema()), prop("message", strSchema())),
		"StartTasksResponse":       obj(prop("tasks", array(refSchema("StartTaskResult"))), prop("requested_count", intSchema()), prop("started_count", intSchema()), prop("failed_count", intSchema())),
		"SearchTasksRequest":       objReq([]string{"task_ids"}, prop("task_ids", array(strSchema())), prop("task_state", strSchema())),
		"SuspendJobRequest":        obj(prop("task_id", strSchema())),
		"ResumeTaskRequest":        obj(prop("task_id", strSchema())),
		"UploadFileResponse":       obj(prop("upload_file_id", strSchema()), prop("content_hash", strSchema()), prop("dataset_id", strSchema()), prop("filename", strSchema()), prop("stored_name", strSchema()), prop("stored_path", strSchema()), prop("relative_path", strSchema()), prop("document_pid", strSchema()), prop("document_tags", array(strSchema())), prop("file_size", int64Schema()), prop("content_type", strSchema()), prop("content_url", strSchema()), prop("download_url", strSchema()), prop("file_url", strSchema()), prop("status", strSchema()), prop("upload_scope", strSchema())),
		"UploadFilesResponse":      obj(prop("files", array(refSchema("UploadFileResponse")))),
		"CheckFileHashesRequest":   objReq([]string{"hashes"}, prop("hashes", array(strSchema()))),
		"CheckFileHashesResponse":  obj(prop("missing_hashes", array(strSchema()))),
		"InitUploadRequest":        objReq([]string{"filename"}, prop("document_pid", strSchema()), prop("relative_path", strSchema()), prop("filename", strSchema()), prop("file_size", int64Schema()), prop("content_type", strSchema()), prop("part_size", int64Schema()), prop("idempotency_key", strSchema())),
		"InitUploadResponse":       obj(prop("upload_id", strSchema()), prop("task_id", strSchema()), prop("document_id", strSchema()), prop("dataset_id", strSchema()), prop("stored_name", strSchema()), prop("upload_mode", strSchema()), prop("part_size", int64Schema()), prop("total_parts", intSchema()), prop("upload_state", strSchema()), prop("upload_scope", strSchema())),
		"UploadPartResponse":       obj(prop("upload_id", strSchema()), prop("part_number", intSchema()), prop("part_size", int64Schema()), prop("uploaded_parts", intSchema()), prop("total_parts", intSchema()), prop("upload_state", strSchema())),
		"CompleteUploadRequest":    obj(prop("auto_start", boolSchema()), prop("idempotency_key", strSchema())),
		"CompleteUploadResponse":   obj(prop("task_id", strSchema()), prop("upload_id", strSchema()), prop("document_id", strSchema()), prop("upload_file_id", strSchema()), prop("content_hash", strSchema()), prop("dataset_id", strSchema()), prop("stored_path", strSchema()), prop("parse_stored_path", strSchema()), prop("content_url", strSchema()), prop("download_url", strSchema()), prop("file_url", strSchema()), prop("file_size", int64Schema()), prop("convert_status", strSchema()), prop("convert_error", strSchema()), prop("upload_scope", strSchema())),
		"AbortUploadRequest":       obj(prop("reason", strSchema())),
		"AbortUploadResponse":      obj(prop("upload_id", strSchema()), prop("upload_state", strSchema())),
		"BatchUploadTasksResponse": obj(prop("tasks", array(refSchema("TaskResponse")))),
		"TransferBinding": obj(
			prop("source_document_id", strSchema()),
			prop("target_document_id", strSchema()),
			prop("source_lazy_doc_id", strSchema()),
			prop("target_lazy_doc_id", strSchema()),
			prop("display_name", strSchema()),
			prop("stored_path", strSchema()),
			prop("mode", strSchema()),
			prop("status", strSchema()),
			prop("error_message", strSchema()),
		),
		"ProcessingTaskStage":        obj(prop("name", strSchema()), prop("status", strSchema())),
		"ProcessingTaskItem":         obj(prop("id", strSchema()), prop("dataset_id", strSchema()), prop("dataset_name", strSchema()), prop("document_id", strSchema()), prop("document_name", strSchema()), prop("level", strSchema()), prop("status", strSchema()), prop("created_at", strSchema()), prop("error", strSchema()), prop("stages", array(refSchema("ProcessingTaskStage")))),
		"ProcessingTasksResponse":    obj(prop("items", array(refSchema("ProcessingTaskItem"))), prop("total", intSchema()), prop("page", intSchema()), prop("page_size", intSchema()), prop("unfinished_count", intSchema()), prop("counts", map[string]any{"type": "object", "additionalProperties": intSchema()})),
		"ListTasksResponse":          obj(prop("tasks", array(refSchema("TaskResponse"))), prop("total_size", intSchema()), prop("next_page_token", strSchema())),
		"PromptRequest":              objReq([]string{"display_name", "content"}, prop("display_name", strSchema()), prop("content", strSchema()), prop("category", strSchema())),
		"PromptPatchRequest":         obj(prop("display_name", strSchema()), prop("content", strSchema()), prop("category", strSchema())),
		"PromptCategoryRequest":      objReq([]string{"name"}, prop("name", strSchema())),
		"PromptCategory":             objReq([]string{"id", "name"}, prop("id", strSchema()), prop("name", strSchema())),
		"PromptCategoryListResponse": obj(prop("categories", array(refSchema("PromptCategory")))),
		"PromptPolishRequest": objReq([]string{"content", "user_instruct"},
			prop("content", strSchema()), prop("user_instruct", strSchema()), prop("allow_empty", boolSchema()),
			prop("full_content", strSchema()), prop("selection_ranges", array(refSchema("PolishSelectionRange")))),
		"PolishSelectionRange": objReq([]string{"start", "end", "content"},
			prop("start", int64Schema()), prop("end", int64Schema()), prop("content", strSchema())),
		"PolishParagraphResult": objReq([]string{"content", "old_content", "target_start", "target_end"},
			prop("content", strSchema()), prop("old_content", strSchema()),
			prop("target_start", int64Schema()), prop("target_end", int64Schema())),
		"PromptPolishResponse": obj(prop("content", strSchema()),
			prop("results", array(refSchema("PolishParagraphResult")))),
		"PromptItem":                       obj(prop("name", strSchema()), prop("id", strSchema()), prop("content", strSchema()), prop("display_name", strSchema()), prop("category", strSchema()), prop("source", strSchema()), prop("is_favorite", boolSchema()), prop("usage_count", int64Schema()), prop("last_used_at", strSchema()), prop("created_at", strSchema()), prop("updated_at", strSchema())),
		"PromptFacets":                     obj(prop("scopes", obj()), prop("categories", obj()), prop("category_total", int64Schema())),
		"PromptListResponse":               obj(prop("prompts", array(refSchema("PromptItem"))), prop("custom_categories", array(refSchema("PromptCategory"))), prop("next_page_token", strSchema()), prop("total", int64Schema()), prop("facets", refSchema("PromptFacets"))),
		"PromptStateResponse":              obj(prop("id", strSchema()), prop("is_favorite", boolSchema()), prop("usage_count", int64Schema()), prop("last_used_at", strSchema())),
		"ToolMethod":                       obj(prop("name", strSchema()), prop("summary", strSchema())),
		"ToolGroup":                        obj(prop("name", strSchema()), prop("label", strSchema()), prop("description", strSchema()), prop("methods", array(refSchema("ToolMethod"))), prop("can_disable", boolSchema()), prop("active", boolSchema()), prop("disabled", boolSchema())),
		"ToolListResponse":                 obj(prop("tool_groups", array(refSchema("ToolGroup"))), prop("page", intSchema()), prop("page_size", intSchema()), prop("total", intSchema())),
		"ToolStateResponse":                obj(prop("name", strSchema()), prop("disabled", boolSchema())),
		"ConversationResumeRequest":        objReq([]string{"conversation_id"}, prop("conversation_id", strSchema()), prop("history_id", strSchema())),
		"ConversationStopRequest":          objReq([]string{"conversation_id"}, prop("conversation_id", strSchema()), prop("history_id", strSchema())),
		"ConversationSetHistoryRequest":    objReq([]string{"set_history_id", "deleted_history_id"}, prop("set_history_id", strSchema()), prop("deleted_history_id", strSchema())),
		"ConversationBatchDeleteRequest":   objReq([]string{"conversation_ids"}, prop("conversation_ids", array(strSchema()))),
		"ConversationBatchDeleteResponse":  obj(prop("deleted_count", intSchema()), prop("deleted_ids", array(strSchema()))),
		"ConversationArchiveFolderRequest": objReq([]string{"name"}, prop("name", strSchema()), prop("kind", enumStringSchema("dialog", "task"))),
		"ConversationArchiveRequest":       obj(prop("folder_id", nullableSchema(strSchema())), prop("only_if_active", boolSchema())),
		"ConversationArchiveResponse": objReq([]string{"conversation_id", "newly_archived", "archived_at", "archived_ids"},
			prop("conversation_id", strSchema()), prop("newly_archived", boolSchema()), prop("archived_at", dateTimeSchema()), prop("archived_ids", array(strSchema()))),
		"ConversationUnarchiveRequest": obj(prop("expected_archived_at", dateTimeSchema())),
		"ConversationArchiveFolder": objReq(
			[]string{"id", "name", "dialog_count", "task_count", "total_count", "created_at", "updated_at"},
			prop("id", strSchema()), prop("name", strSchema()),
			prop("dialog_count", int64Schema()), prop("task_count", int64Schema()), prop("total_count", int64Schema()),
			prop("created_at", dateTimeSchema()), prop("updated_at", dateTimeSchema()),
		),
		"ConversationArchiveFolderListResponse": objReq(
			[]string{"folders", "unfiled_dialog_count", "unfiled_task_count", "unfiled_total_count"},
			prop("folders", array(refSchema("ConversationArchiveFolder"))),
			prop("unfiled_dialog_count", int64Schema()), prop("unfiled_task_count", int64Schema()), prop("unfiled_total_count", int64Schema()),
		),
		"ConversationArchiveFolderCreateResponse": objReq([]string{"folder"}, prop("folder", refSchema("ConversationArchiveFolder"))),
		"ConversationArchiveFolderDeleteResponse": objReq([]string{"moved_count"}, prop("moved_count", int64Schema())),
		"ConversationRecoveryItem": objReq(
			[]string{"conversation_id", "display_name", "kind", "create_time", "update_time"},
			prop("conversation_id", strSchema()), prop("display_name", strSchema()),
			prop("kind", enumStringSchema("dialog", "task")), prop("folder_id", nullableSchema(strSchema())),
			prop("archive_folder_name", strSchema()), prop("create_time", dateTimeSchema()), prop("update_time", dateTimeSchema()),
			prop("archived_at", dateTimeSchema()), prop("deleted_at", dateTimeSchema()), prop("trash_expires_at", dateTimeSchema()),
		),
		"ConversationRecoveryListResponse": objReq(
			[]string{"items", "total", "page", "page_size"},
			prop("items", array(refSchema("ConversationRecoveryItem"))), prop("total", int64Schema()),
			prop("page", intSchema()), prop("page_size", intSchema()),
		),
		"RecoveryDeleteCountResponse": obj(prop("deleted_count", intSchema())),
		"WorkflowTrashItem": objReq(
			[]string{"id", "name", "deleted_at", "trash_expires_at", "updated_at"},
			prop("id", strSchema()), prop("name", strSchema()), prop("workflow_id", strSchema()),
			prop("published_workflow_ref", strSchema()), prop("published_status_before_trash", strSchema()),
			prop("deleted_at", dateTimeSchema()), prop("trash_expires_at", dateTimeSchema()), prop("updated_at", dateTimeSchema()),
		),
		"WorkflowTrashListData": objReq(
			[]string{"records", "total", "page", "page_size"}, prop("records", array(refSchema("WorkflowTrashItem"))),
			prop("total", int64Schema()), prop("page", intSchema()), prop("page_size", intSchema()),
		),
		"WorkflowTrashListResponse": objReq(
			[]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()), prop("data", refSchema("WorkflowTrashListData")),
		),
		"CoreEmptyResponse":      objReq([]string{"code", "message"}, prop("code", intSchema()), prop("message", strSchema())),
		"WorkflowTrashEmptyData": obj(prop("purged", intSchema())),
		"WorkflowTrashEmptyResponse": objReq(
			[]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()), prop("data", refSchema("WorkflowTrashEmptyData")),
		),
		"TaskCenterStepInfo": objReq(
			[]string{"step_id", "status"}, prop("step_id", strSchema()), prop("title", strSchema()),
			prop("status", strSchema()), prop("current_phase", strSchema()), prop("summary", strSchema()), prop("artifact", strSchema()),
		),
		"TaskCenterScheduleSummary": objReq(
			[]string{"id", "name", "cron_expr", "timezone", "enabled", "run_count", "next_run_at"},
			prop("id", strSchema()), prop("name", strSchema()), prop("cron_expr", strSchema()), prop("timezone", strSchema()),
			prop("enabled", boolSchema()), prop("run_count", intSchema()), prop("last_run_at", dateTimeSchema()), prop("next_run_at", dateTimeSchema()),
		),
		"TaskCenterTaskResponse": objReq(
			[]string{"id", "user_id", "conversation_id", "conversation_state", "task_type", "status", "steps", "created_at", "updated_at"},
			prop("id", strSchema()), prop("user_id", strSchema()), prop("conversation_id", strSchema()),
			prop("conversation_state", enumStringSchema("active", "archived", "trash", "missing")), prop("conversation_title", strSchema()),
			prop("workflow_session_id", strSchema()), prop("task_type", strSchema()), prop("title", strSchema()), prop("status", strSchema()),
			prop("schedule_id", strSchema()), prop("schedule_name", strSchema()), prop("steps", array(refSchema("TaskCenterStepInfo"))),
			prop("schedule", refSchema("TaskCenterScheduleSummary")),
			prop("progress", obj()), prop("created_at", dateTimeSchema()), prop("updated_at", dateTimeSchema()),
			prop("finished_at", dateTimeSchema()), prop("waiting_reason", strSchema()),
		),
		"TaskCenterStatusCounts": obj(
			prop("all", int64Schema()), prop("pending", int64Schema()), prop("waiting", int64Schema()),
			prop("waiting_inputs", int64Schema()), prop("running", int64Schema()), prop("succeeded", int64Schema()),
			prop("failed", int64Schema()), prop("canceled", int64Schema()),
		),
		"TaskRemovalPreview": objReq([]string{"task_id", "task_count", "conversation_count", "active_task_count", "impact_version"}, prop("task_id", strSchema()), prop("task_count", intSchema()), prop("conversation_count", intSchema()), prop("active_task_count", intSchema()), prop("impact_version", strSchema())),
		"TaskRemovalRequest": obj(prop("impact_version", strSchema())),
		"TaskRemovalResult":  objReq([]string{"removed_task_ids", "trashed_conversation_ids", "cancellation_pending"}, prop("removed_task_ids", array(strSchema())), prop("trashed_conversation_ids", array(strSchema())), prop("cancellation_pending", boolSchema())),
		"TaskCenterWorkbenchGroup": objReq([]string{"items", "total", "page"},
			prop("items", array(refSchema("TaskCenterTaskResponse"))), prop("total", intSchema()), prop("page", intSchema())),
		"TaskCenterWorkbenchResponse": objReq([]string{"groups", "page_size"},
			prop("groups", objReq([]string{"attention", "running", "paused", "failed", "recent", "canceled"},
				prop("attention", refSchema("TaskCenterWorkbenchGroup")), prop("running", refSchema("TaskCenterWorkbenchGroup")),
				prop("paused", refSchema("TaskCenterWorkbenchGroup")), prop("failed", refSchema("TaskCenterWorkbenchGroup")),
				prop("recent", refSchema("TaskCenterWorkbenchGroup")), prop("canceled", refSchema("TaskCenterWorkbenchGroup")))),
			prop("page_size", intSchema())),
		"TaskCenterTaskListResponse": objReq(
			[]string{"items", "total", "page", "page_size"}, prop("items", array(refSchema("TaskCenterTaskResponse"))),
			prop("total", int64Schema()), prop("page", intSchema()), prop("page_size", intSchema()), prop("status_counts", refSchema("TaskCenterStatusCounts")),
		),
		"ConversationFeedbackRequest": objReq(
			[]string{"history_id", "type"},
			prop("history_id", strSchema()),
			prop("type", feedbackTypeSchema()),
			prop("reason", strSchema()),
			prop("expected_answer", strSchema()),
		),
		"ConversationSwitchStatusRequest":  objReq([]string{"status"}, prop("status", intSchema())),
		"ConversationSwitchStatusResponse": obj(prop("status", intSchema())),
		"ConversationChatStatusResponse":   obj(prop("is_generating", boolSchema())),
		"ConversationFollowUp": objReq(
			[]string{"id", "conversation_id", "content", "text", "mode", "status", "sort_order", "revision", "created_at", "updated_at"},
			prop("id", strSchema()), prop("conversation_id", strSchema()), prop("content", obj()), prop("text", strSchema()),
			prop("mode", enumStringSchema("queued", "steer")),
			prop("status", enumStringSchema("pending", "steering", "accepted", "failed", "dispatching")),
			prop("sort_order", int64Schema()), prop("revision", int64Schema()),
			prop("target_run_id", strSchema()), prop("target_history_id", strSchema()), prop("steer_id", strSchema()),
			prop("error_code", strSchema()), prop("error_message", strSchema()), prop("accepted_at", dateTimeSchema()),
			prop("created_at", dateTimeSchema()), prop("updated_at", dateTimeSchema()),
		),
		"ConversationFollowUpCreateRequest": objReq(
			[]string{"text", "content", "idempotency_key"},
			prop("text", strSchema()), prop("content", obj()), prop("idempotency_key", strSchema()),
		),
		"ConversationFollowUpUpdateRequest": objReq(
			[]string{"text", "content"}, prop("text", strSchema()), prop("content", obj()),
		),
		"ConversationFollowUpReorderRequest": objReq(
			[]string{"ordered_ids"}, prop("ordered_ids", array(strSchema())),
		),
		"ConversationFollowUpSteerRequest": obj(prop("expected_run_id", strSchema())),
		"ConversationFollowUpCompleteRequest": objReq(
			[]string{"success"}, prop("success", boolSchema()), prop("requeue", boolSchema()), prop("error_code", strSchema()), prop("error_message", strSchema()),
		),
		"ConversationFollowUpResponse": objReq(
			[]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()), prop("data", refSchema("ConversationFollowUp")),
		),
		"ConversationFollowUpClaimData": obj(prop("item", nullableSchema(refSchema("ConversationFollowUp")))),
		"ConversationFollowUpClaimResponse": objReq(
			[]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()), prop("data", refSchema("ConversationFollowUpClaimData")),
		),
		"ConversationFollowUpListData": objReq(
			[]string{"items", "active_run_id", "supports_steering"},
			prop("items", array(refSchema("ConversationFollowUp"))), prop("active_run_id", strSchema()), prop("supports_steering", boolSchema()),
		),
		"ConversationFollowUpListResponse": objReq(
			[]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()), prop("data", refSchema("ConversationFollowUpListData")),
		),
		"ConversationFollowUpSteerData": objReq(
			[]string{"item", "delivery_mode"}, prop("item", refSchema("ConversationFollowUp")),
			prop("delivery_mode", enumStringSchema("queued", "steer")), prop("reason", strSchema()),
		),
		"ConversationFollowUpSteerResponse": objReq(
			[]string{"code", "message", "data"}, prop("code", intSchema()), prop("message", strSchema()), prop("data", refSchema("ConversationFollowUpSteerData")),
		),
		"ConversationRunningStatusItem": objReq([]string{"conversation_id", "status"},
			prop("conversation_id", strSchema()), prop("status", enumStringSchema("running", "idle", "unknown")),
			prop("terminal_status", enumStringSchema("completed", "failed", "canceled")),
			prop("terminal_version", strSchema()), prop("terminal_read", boolSchema())),
		"ConversationResultReadRequest": objReq([]string{"terminal_version"}, prop("terminal_version", map[string]any{"type": "string", "minLength": 1, "maxLength": 64})),
		"ConversationBatchStatusRequest": objReq([]string{"conversation_ids"}, prop("conversation_ids", map[string]any{
			"type": "array", "minItems": 1, "maxItems": 100, "items": map[string]any{"type": "string", "minLength": 1, "maxLength": 64},
		})),
		"ConversationBatchStatusResponse": objReq([]string{"statuses"}, prop("statuses", array(refSchema("ConversationRunningStatusItem")))),
		"ConversationItem":                conversationItemSchema(false),
		"ConversationDetailItem":          conversationItemSchema(true),
		"ConversationPinResponse": objReq(
			[]string{"conversation_id", "is_pinned"},
			prop("conversation_id", strSchema()), prop("is_pinned", boolSchema()), prop("pinned_at", nullableSchema(dateTimeSchema())),
			prop("history_order", nullableSchema(int64Schema())),
			prop("order_updates", array(objReq([]string{"conversation_id", "history_order"}, prop("conversation_id", strSchema()), prop("history_order", int64Schema())))),
		),
		"ConversationReorderRequest": objReq(
			[]string{"target_conversation_id", "position"},
			prop("target_conversation_id", strSchema()), prop("position", enumStringSchema("before", "after")),
		),
		"ExternalExecutionInvocation": obj(
			prop("total", intSchema()), prop("running", intSchema()), prop("succeeded", intSchema()),
			prop("failed", intSchema()), prop("interrupted", intSchema()), prop("tools", array(strSchema())),
		),
		"ExternalExecutionWorkflow": obj(
			prop("session_id", strSchema()), prop("workflow_id", strSchema()), prop("status", strSchema()),
			prop("current_step_id", strSchema()), prop("state_version", int64Schema()),
			prop("artifact_count", int64Schema()), prop("artifact_revision_count", int64Schema()),
		),
		"ExternalExecutionProjection": obj(
			prop("run_id", strSchema()), prop("history_id", strSchema()), prop("provider", strSchema()),
			prop("status", enumStringSchema("pending", "running", "completed", "failed", "stopped")),
			prop("host_id", strSchema()), prop("host_online", boolSchema()), prop("claim_count", intSchema()),
			prop("recovery_count", intSchema()), prop("event_count", int64Schema()),
			prop("invocation", refSchema("ExternalExecutionInvocation")),
			prop("workflows", array(refSchema("ExternalExecutionWorkflow"))),
			prop("artifact_count", int64Schema()), prop("artifact_revision_count", int64Schema()),
			prop("error_message", strSchema()), prop("claimed_at", dateTimeSchema()),
			prop("last_heartbeat_at", dateTimeSchema()), prop("completed_at", dateTimeSchema()),
			prop("created_at", dateTimeSchema()), prop("updated_at", dateTimeSchema()),
		),
		"FailedRunAttempt": obj(
			prop("result", strSchema()), prop("run_id", strSchema()),
			prop("run_status", enumStringSchema("failed", "interrupted")),
			prop("run_terminal", refSchema("RunTerminal")), prop("model_route", refSchema("ChatModelRoute")), prop("model_switches", array(refSchema("ChatModelSwitchRecord"))),
			prop("create_time", dateTimeSchema()),
		),
		"RunPerformanceMetrics": objReq(
			[]string{"schema_version", "steps", "model_steps", "tool_steps"},
			prop("schema_version", intSchema()),
			prop("turn_seq", intSchema()),
			prop("steps", intSchema()),
			prop("model_steps", intSchema()),
			prop("tool_steps", intSchema()),
			prop("wall_ms", int64Schema()),
			prop("model_ms", int64Schema()),
			prop("tool_ms", int64Schema()),
			prop("ttft_ms", int64Schema()),
			prop("model", strSchema()),
			prop("input_tokens", int64Schema()),
			prop("output_tokens", int64Schema()),
			prop("total_tokens", int64Schema()),
			prop("cached_tokens", int64Schema()),
			prop("cache_input_tokens", int64Schema()),
			prop("reasoning_tokens", int64Schema()),
			prop("max_input_tokens", int64Schema()),
			prop("context_input_tokens", int64Schema()),
			prop("cache_hit_rate", float64Schema()),
			prop("tok_s", float64Schema()),
			prop("context_ratio", float64Schema()),
		),
		"ChatModelRoute": obj(
			prop("mode", enumStringSchema("auto", "fixed")), prop("strategy", strSchema()),
			prop("task_class", enumStringSchema("simple", "balanced", "complex", "long_context", "fixed", "auto")),
			prop("reason", enumStringSchema("simple_task", "complex_task", "long_context", "session_sticky", "default_balanced", "retry_same_model", "fixed", "initial_selection", "model_unavailable", "model_fallback")),
			prop("model_id", strSchema()), prop("provider_id", strSchema()), prop("provider_name", strSchema()), prop("provider_display_name", strSchema()), prop("provider_is_custom", boolSchema()),
			prop("model_name", strSchema()), prop("source", enumStringSchema("own", "shared", "cloud")),
			prop("selection_version", int64Schema()),
		),
		"ConversationHistoryItem": obj(prop("exports", array(refSchema("ChatExport"))),
			prop("fork_read_only", boolSchema()), prop("synthetic_source", strSchema()),
			prop("seq", intSchema()), prop("query", strSchema()), prop("result", strSchema()), prop("id", strSchema()), prop("feed_back", intSchema()), prop("sources", array(obj())), prop("input", array(obj())), prop("reasoning_content", strSchema()), prop("thinking_activity", strSchema()), prop("thinking_time_s", int64Schema()), prop("reason", strSchema()), prop("expected_answer", strSchema()), prop("create_time", strSchema()), prop("run_id", strSchema()), prop("run_status", strSchema()), prop("prompt_questions", array(strSchema())), prop("run_terminal", refSchema("RunTerminal")), prop("performance_metrics", refSchema("RunPerformanceMetrics")), prop("failed_attempts", array(refSchema("FailedRunAttempt"))), prop("execution", refSchema("ExternalExecutionProjection")), prop("model_route", refSchema("ChatModelRoute")), prop("model_switches", array(refSchema("ChatModelSwitchRecord"))), prop("model_output", refSchema("ChatModelOutput")),
		),
		"ConversationDetailResponse":      obj(prop("conversation", refSchema("ConversationDetailItem"))),
		"ConversationHistoryListResponse": obj(prop("older_page_token", strSchema()), prop("newer_page_token", strSchema()), prop("conversation_id", strSchema()), prop("name", strSchema()), prop("history", array(refSchema("ConversationHistoryItem"))), prop("total_size", int64Schema()), prop("next_page_token", strSchema())),
		"ConversationTrailItem": obj(
			prop("history_id", strSchema()), prop("seq", intSchema()), prop("summary", strSchema()), prop("question", strSchema()), prop("depth", intSchema()), prop("parent_history_id", strSchema()), prop("source", strSchema()), prop("create_time", strSchema()),
		),
		"ConversationTrailListResponse": obj(prop("conversation_id", strSchema()), prop("name", strSchema()), prop("items", array(refSchema("ConversationTrailItem"))), prop("total_size", int64Schema()), prop("next_page_token", strSchema())),
		"ConversationListResponse":      obj(prop("conversations", array(refSchema("ConversationItem"))), prop("total_size", int64Schema()), prop("next_page_token", strSchema()), prop("selection_complete", boolSchema())),
		"EpisodeMemory": objReq(
			[]string{
				"id",
				"conversation_id",
				"source_kind",
				"episode_type",
				"summary",
				"occurred_at_ms",
				"recorded_at_ms",
				"hit_count",
			},
			prop("id", strSchema()),
			prop("conversation_id", strSchema()),
			prop("source_kind", enumStringSchema("chat_explicit", "memory_review")),
			prop("episode_type", enumStringSchema("decision", "progress", "result", "blocker", "event")),
			prop("summary", strSchema()),
			prop("occurred_at_ms", int64Schema()),
			prop("recorded_at_ms", int64Schema()),
			prop("hit_count", int64Schema()),
		),
		"EpisodeMemoryListData": objReq(
			[]string{"items", "total_size", "next_page_token"},
			prop("supports_page_number", boolSchema()),
			prop("items", array(refSchema("EpisodeMemory"))),
			prop("total_size", int64Schema()),
			prop("next_page_token", strSchema()),
		),
		"EpisodeMemoryListResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("EpisodeMemoryListData")),
		),
		"EpisodeMemoryDetailResponse": objReq(
			[]string{"code", "message", "data"},
			prop("code", intSchema()),
			prop("message", strSchema()),
			prop("data", refSchema("EpisodeMemory")),
		),
		"SetChatHistoryResponse": obj(prop("history_id", strSchema())),
		"ModelFailureCode":       enumStringSchema(chat.ModelFailureCodes()...),
		"ChatErrorResponse": objReq([]string{"code", "message"},
			prop("code", intSchema()), prop("message", strSchema()), prop("data", refSchema("ChatErrorData"))),
		"ChatErrorData": obj(
			prop("run_terminal", refSchema("RunTerminal")),
			prop("detail", map[string]any{"description": "Legacy error detail; persisted chat failures include history_id."})),
		"RunTerminal": objReq(
			[]string{"status", "reason", "partial_output"},
			prop("status", enumStringSchema("completed", "interrupted", "failed", "cancelled")),
			prop("reason", enumStringSchema("normal", "awaiting_user_input", "model_incomplete", "model_failure", "runtime_failure", "user_cancelled")),
			prop("code", strSchema()),
			prop("partial_output", boolSchema()),
			prop("model_call_id", strSchema()),
			prop("model_invoked", boolSchema()),
			prop("diagnostic_id", strSchema()),
			prop("transport_diagnostic", objReq([]string{"code"}, prop("code", enumStringSchema("upstream_stream_failed", "upstream_stream_timeout")))),
		),
		"ChatModelSwitchIdentity": objReq([]string{"candidate_id", "source", "model_id", "provider_group_id"},
			prop("candidate_id", strSchema()), prop("source", enumStringSchema("own", "shared", "cloud")), prop("model_id", strSchema()), prop("provider_group_id", strSchema()), prop("provider_name", strSchema()), prop("provider_display_name", strSchema()), prop("provider_is_custom", boolSchema()), prop("model_name", strSchema())),
		"ChatModelSwitchedData":       modelSwitchDataSchema(),
		"ChatModelOutput":             objReq([]string{"run_id", "call_index"}, prop("run_id", strSchema()), prop("call_index", map[string]any{"type": "integer", "minimum": 0, "description": "Monotonic within this run. Host model calls start at 1; Core uses a closed 0 cursor to bind a new run."}), prop("phase", map[string]any{"type": "string", "enum": []string{"begin", "commit", "rollback"}, "description": "Absent on model content. Boundaries checkpoint, commit, or restore the current call. Fenced delta_mode=replace snapshots replace body, reasoning_content, sources, and exports including explicit empty values. The first resume snapshot hydrates its cursor even when already closed."})),
		"ChatModelSwitchRecord":       map[string]any{"allOf": []any{refSchema("ChatModelSwitchedData"), objReq([]string{"event_id"}, prop("event_id", strSchema()))}},
		"ModelCallFinishedData":       objReq([]string{"model_call_id", "attempt_count", "kind", "has_semantic_output"}, prop("model_call_id", strSchema()), prop("attempt_count", intSchema()), prop("kind", enumStringSchema("finish", "failure", "cancelled")), prop("has_semantic_output", boolSchema()), prop("finish", strSchema()), prop("failure", obj(prop("origin", strSchema()), prop("code", strSchema()), prop("diagnostic_id", strSchema())))),
		"ChatRuntimeEvent":            obj(prop("schema_version", intSchema()), prop("event_id", strSchema()), prop("run_id", strSchema()), prop("type", enumStringSchema("model_retry_scheduled", "model_call_finished", "model_switched", "run_finished")), prop("data", obj())),
		"ChatChunkResponse":           obj(prop("exports", array(refSchema("ChatExport"))), prop("conversation_id", strSchema()), prop("seq", intSchema()), prop("message", strSchema()), prop("delta", strSchema()), prop("delta_mode", enumStringSchema("append", "replace")), prop("history_id", strSchema()), prop("sources", array(obj())), prop("prompt_questions", array(strSchema())), prop("reasoning_content", strSchema()), prop("thinking_activity", strSchema()), prop("thinking_duration_s", int64Schema()), prop("capability_dependency", obj()), prop("runtime_event", refSchema("ChatRuntimeEvent")), prop("performance_metrics", refSchema("RunPerformanceMetrics")), prop("execution", refSchema("ExternalExecutionProjection")), prop("model_route", refSchema("ChatModelRoute")), prop("model_switches", array(refSchema("ChatModelSwitchRecord"))), prop("model_output", refSchema("ChatModelOutput"))),
		"ACLApiResponse":              obj(prop("code", intSchema()), prop("message", strSchema()), prop("data", obj())),
		"AddACLRequest":               objReq([]string{"grantee_type", "grantee_id", "permission"}, prop("grantee_type", strSchema()), prop("grantee_id", strSchema()), prop("permission", strSchema()), prop("expires_at", dateTimeSchema())),
		"UpdateACLRequest":            objReq([]string{"permission"}, prop("permission", strSchema()), prop("expires_at", dateTimeSchema())),
		"BatchAddACLItem":             objReq([]string{"grantee_type", "grantee_id", "permission"}, prop("grantee_type", strSchema()), prop("grantee_id", strSchema()), prop("permission", strSchema())),
		"BatchAddACLRequest":          objReq([]string{"items"}, prop("items", array(refSchema("BatchAddACLItem")))),
		"PermissionBatchRequest":      objReq([]string{"kb_ids"}, prop("kb_ids", array(strSchema()))),
		"ACLListItem":                 obj(prop("id", int64Schema()), prop("grantee_type", strSchema()), prop("grantee_id", strSchema()), prop("permission", strSchema()), prop("created_at", dateTimeSchema())),
		"ACLListData":                 obj(prop("list", array(refSchema("ACLListItem")))),
		"AddACLData":                  obj(prop("acl_id", int64Schema())),
		"BatchAddACLData":             obj(prop("count", intSchema()), prop("invalid_count", intSchema()), prop("failed_count", intSchema())),
		"PermissionResult":            obj(prop("permissions", array(strSchema())), prop("source", strSchema())),
		"PermissionBatchItem":         obj(prop("kb_id", strSchema()), prop("permissions", array(strSchema()))),
		"CanResult":                   obj(prop("allowed", boolSchema())),
		"KBListRow":                   obj(prop("id", strSchema()), prop("name", strSchema()), prop("visibility", strSchema()), prop("permissions", array(strSchema()))),
		"KBListResult":                obj(prop("total", int64Schema()), prop("list", array(refSchema("KBListRow")))),
		"AuthorizationSubjectGrant":   obj(prop("grantee_type", strSchema()), prop("grantee_id", strSchema()), prop("permissions", array(strSchema()))),
		"GetKBAuthorizationResponse":  obj(prop("kb_id", strSchema()), prop("grants", array(refSchema("AuthorizationSubjectGrant")))),
		"SetKBAuthorizationRequest":   obj(prop("grants", array(refSchema("AuthorizationSubjectGrant")))),
		"SetKBAuthorizationData":      obj(prop("kb_id", strSchema()), prop("subject_count", intSchema()), prop("acl_rows", intSchema())),
		"GrantPrincipal":              obj(prop("grantee_type", strSchema()), prop("grantee_id", strSchema()), prop("name", strSchema())),
		"ListGrantPrincipalsResponse": obj(prop("users", array(refSchema("GrantPrincipal"))), prop("groups", array(refSchema("GrantPrincipal")))),
	}
}

func conversationItemSchema(includeSourceContext bool) map[string]any {
	properties := []map[string]any{
		prop("name", strSchema()),
		prop("conversation_id", strSchema()),
		prop("display_name", strSchema()),
		prop("title_revision", int64Schema()),
		prop("metadata_pending", boolSchema()),
		prop("summary", strSchema()),
		prop("fork_origin", nullableSchema(refSchema("ConversationForkOrigin"))),
		prop("fork_capability", refSchema("ConversationForkCapability")),
		prop("has_fork_descendants", boolSchema()),
		prop("search_config", obj()),
		prop("user", strSchema()),
		prop("chat_times", int64Schema()),
		prop("total_feedback_like", int64Schema()),
		prop("total_feedback_unlike", int64Schema()),
		prop("create_time", strSchema()),
		prop("update_time", strSchema()),
		prop("pinned_at", nullableSchema(dateTimeSchema())),
		prop("is_pinned", boolSchema()),
		prop("history_order", nullableSchema(int64Schema())),
		prop("models", array(strSchema())),
		prop("chat_executor", enumStringSchema("lazymind", "codex", "cursor", "workbuddy", "deepseek-harness")),
		prop("thinking_depth", enumStringSchema("low", "medium", "high", "max")),
		prop("assistant", enumStringSchema("lazymind", "codex", "cursor", "workbuddy", "deepseek-harness")),
		prop("project_key", strSchema()),
		prop("project_name", strSchema()),
		prop("parent_conversation_id", nullableSchema(strSchema())),
		prop("relation_type", enumStringSchema("", "sidechat", "fork")),
		prop("parent_display_name", strSchema()),
	}
	if includeSourceContext {
		properties = append(properties, prop("library_scope_unavailable", boolSchema()))
		message := map[string]any{"type": "object", "additionalProperties": true}
		properties = append(properties,
			prop("source_history_id", nullableSchema(strSchema())),
			prop("source_seq", nullableSchema(intSchema())),
			prop("selected_text", strSchema()),
			prop("source_context", nullableSchema(obj(prop("messages", array(message))))),
		)
	} else {
		properties = append(properties, prop("summary", strSchema()))
	}
	return obj(properties...)
}

func manualPaths() map[string]any {
	return map[string]any{
		"/local-workspaces":                                     map[string]any{"get": op("List local workspaces", nil, nil, response(200, "Workspace list", refSchema("LocalWorkspaceListResponse")))},
		"/local-workspaces/{workspace_id}:revoke":               map[string]any{"post": op("Revoke local workspace", []map[string]any{param("path", "workspace_id", true, strSchema())}, jsonBody(objReq([]string{"version"}, prop("version", int64Schema())), true), response(200, "Workspace revoked", refSchema("LocalWorkspaceRevokeResponse")))},
		"/conversations/{conversation_id}:workspace":            map[string]any{"get": op("Get conversation workspace binding", []map[string]any{param("path", "conversation_id", true, strSchema())}, nil, response(200, "Workspace binding", refSchema("LocalWorkspaceBindingResponse")))},
		"/conversations/{conversation_id}:workspace-permission": map[string]any{"put": op("Update conversation permission and user default, with or without a workspace", []map[string]any{param("path", "conversation_id", true, strSchema())}, jsonBody(objReq([]string{"permission_mode", "version"}, prop("permission_mode", enumStringSchema("always_ask", "ask_as_needed", "allow_all")), prop("version", int64Schema()), prop("user_permission_version", int64Schema())), true), response(200, "Permission applies to next request", refSchema("LocalWorkspacePermissionResponse")))},
		"/dataset/algos":                                        map[string]any{"get": op("Dataset algorithm list", nil, nil, response(200, "Algorithm list", refSchema("ListAlgosResponse")))},
		"/dataset/tags":                                         map[string]any{"get": op("Dataset tags", queryParams(param("name", "order_by", false, strSchema()), param("query", "keyword", false, strSchema())), nil, response(200, "Dataset tags", refSchema("AllDatasetTagsResponse")))},
		"/datasets": map[string]any{
			"get":  op("Dataset list", queryParams(param("query", "page_token", false, strSchema()), param("query", "page_size", false, intSchema()), param("query", "order_by", false, strSchema()), param("query", "keyword", false, strSchema()), param("query", "tags", false, array(strSchema())), param("query", "source", false, strSchema())), nil, response(200, "Dataset list", refSchema("ListDatasetsResponse"))),
			"post": op("Create dataset", queryParams(param("query", "dataset_id", false, strSchema())), jsonBody(refSchema("Dataset"), false), response(200, "Created dataset", refSchema("Dataset"))),
		},
		"/datasets/{dataset}": map[string]any{
			"get":    op("Get dataset", nil, nil, response(200, "Dataset details", refSchema("Dataset"))),
			"delete": op("Delete dataset", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
			"patch":  op("Update dataset", nil, jsonBody(refSchema("Dataset"), false), response(200, "Updated dataset", refSchema("Dataset"))),
		},
		"/datasets/{dataset}:setDefault":   map[string]any{"post": op("Set as default dataset", nil, jsonBody(refSchema("SetDefaultDatasetRequest"), true), response(200, "Set successfully", refSchema("EmptyObject")))},
		"/datasets/{dataset}:unsetDefault": map[string]any{"post": op("Unset default dataset", nil, jsonBody(refSchema("UnsetDefaultDatasetRequest"), true), response(200, "Unset successfully", refSchema("EmptyObject")))},
		"/datasets/{dataset}/documents": map[string]any{
			"get":  op("Document list", queryParams(param("query", "page_token", false, strSchema()), param("query", "page_size", false, intSchema())), nil, response(200, "Document list", refSchema("ListDocumentsResponse"))),
			"post": op("Create document", queryParams(param("query", "document_id", false, strSchema())), jsonBody(refSchema("Doc"), false), response(200, "Created document", refSchema("Doc"))),
		},
		"/datasets/{dataset}/documents/{document}": map[string]any{
			"get":    op("Get document", nil, nil, response(200, "Document details", refSchema("Doc"))),
			"delete": op("Delete document", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
			"patch":  op("Update document", nil, jsonBody(refSchema("Doc"), false), response(200, "Updated document", refSchema("Doc"))),
		},
		"/datasets/{dataset}/documents/{document}:content":  map[string]any{"get": op("Preview document content", nil, nil, map[string]any{"description": "Document binary content", "content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}})},
		"/datasets/{dataset}/documents/{document}:download": map[string]any{"get": op("Download document", nil, nil, map[string]any{"description": "Document download content", "content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}})},
		"/datasets/{dataset}/documents:search":              map[string]any{"post": op("Search documents", nil, jsonBody(refSchema("SearchDocumentsRequest"), false), response(200, "Document search results", refSchema("ListDocumentsResponse")))},
		"/documents:search":                                 map[string]any{"post": op("textSearch documents", nil, jsonBody(refSchema("SearchDocumentsRequest"), false), response(200, "textDocument search results", refSchema("ListDocumentsResponse")))},
		"/datasets/{dataset}:batchDelete":                   map[string]any{"post": op("BatchDelete document", nil, jsonBody(refSchema("BatchDeleteDocumentRequest"), true), response(200, "Deleted successfully", refSchema("EmptyObject")))},
		"/document/creators":                                map[string]any{"get": op("Document creator list", nil, nil, response(200, "Creator list", refSchema("DocumentCreatorsResponse")))},
		"/document/tags":                                    map[string]any{"get": op("Document tag list", nil, nil, response(200, "Document tag list", refSchema("DocumentTagsResponse")))},
		"/datasets/{dataset}/members":                       map[string]any{"get": op("Dataset member list", nil, nil, response(200, "Member list", refSchema("ListDatasetMembersResponse")))},
		"/datasets/{dataset}/members/{user_id}": map[string]any{
			"get":    op("textUser ID Get datasetMember", nil, nil, response(200, "Member details", refSchema("DatasetMember"))),
			"delete": op("textUser ID Delete datasetMember", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
			"patch":  op("textUser ID Update datasetMember", nil, jsonBody(refSchema("UpdateDatasetMemberRequest"), true), response(200, "Updated member", refSchema("DatasetMember"))),
		},
		"/datasets/{dataset}/members/groups/{group_id}": map[string]any{
			"delete": op("Delete dataset group member", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
			"patch":  op("Update dataset group member", nil, jsonBody(refSchema("UpdateDatasetMemberRequest"), true), response(200, "Updated member", refSchema("DatasetMember"))),
		},
		"/datasets/{dataset}/members:search": map[string]any{"post": op("Search dataset members", queryParams(param("query", "name_prefix", false, strSchema())), jsonBody(refSchema("SearchDatasetMemberRequest"), false), response(200, "Member search results", refSchema("ListDatasetMembersResponse")))},
		"/datasets/{dataset}:batchAddMember": map[string]any{"post": op("Batch add dataset members", nil, jsonBody(refSchema("BatchAddDatasetMemberRequest"), true), response(200, "Added members", refSchema("BatchAddDatasetMemberResponse")))},
		"/knowledge-processing/tasks":        map[string]any{"get": op("Latest document processing tasks", queryParams(param("query", "page", false, intSchema()), param("query", "status", false, strSchema()), param("query", "level", false, strSchema()), param("query", "q", false, strSchema())), nil, response(200, "Permission-scoped latest processing attempts", refSchema("ProcessingTasksResponse")))},
		"/datasets/{dataset}/tasks": map[string]any{
			"get":  op("Task list", queryParams(param("query", "page_token", false, strSchema()), param("query", "page_size", false, intSchema()), param("query", "task_state", false, strSchema()), param("query", "task_type", false, strSchema()), param("query", "document_id", false, strSchema()), param("query", "document_pid", false, strSchema())), nil, response(200, "Task list", refSchema("ListTasksResponse"))),
			"post": op("Create task", nil, jsonBody(refSchema("CreateTaskRequest"), true), response(200, "Created task", refSchema("CreateTasksResponse"))),
		},
		"/datasets/{dataset}/tasks:search":                      map[string]any{"post": op("Search tasks by task ID", nil, jsonBody(refSchema("SearchTasksRequest"), true), response(200, "Task search results", refSchema("ListTasksResponse")))},
		"/datasets/{dataset}/uploads":                           map[string]any{"post": multipartOp("Upload file", []map[string]any{param("formData", "relative_path", false, strSchema()), param("formData", "document_pid", false, strSchema()), param("formData", "document_tags", false, strSchema())}, response(200, "Upload filetext", refSchema("UploadFilesResponse")))},
		"/datasets/{dataset}/uploads:checkHashes":               map[string]any{"post": op("Check reusable file hashes", nil, jsonBody(refSchema("CheckFileHashesRequest"), true), response(200, "Missing file hashes", refSchema("CheckFileHashesResponse")))},
		"/datasets/{dataset}/uploads/{upload_file_id}:content":  map[string]any{"get": op("PreviewtextUpload file", nil, nil, map[string]any{"description": "textUpload filetext", "content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}})},
		"/datasets/{dataset}/uploads/{upload_file_id}:download": map[string]any{"get": op("DownloadtextUpload file", nil, nil, map[string]any{"description": "textUpload fileDownloadtext", "content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}})},
		"/datasets/{dataset}/tasks:batchUpload":                 map[string]any{"post": multipartOp("BatchUploadtextCreate task", []map[string]any{param("formData", "relative_path", false, strSchema()), param("formData", "document_pid", false, strSchema()), param("formData", "document_tags", false, strSchema())}, response(200, "CreatetextTask list", refSchema("BatchUploadTasksResponse")))},
		"/datasets/{dataset}/tasks/{task}": map[string]any{
			"get":    op("Get task", nil, nil, response(200, "Task details", refSchema("TaskResponse"))),
			"delete": op("Delete task", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
		},
		"/datasets/{dataset}/tasks:start":                             map[string]any{"post": op("Start task", nil, jsonBody(refSchema("StartTaskRequest"), true), response(200, "Start result", refSchema("StartTasksResponse")))},
		"/datasets/{dataset}/tasks/{task}:resume":                     map[string]any{"post": op("Resume task", nil, jsonBody(refSchema("ResumeTaskRequest"), false), response(200, "Resume result", refSchema("StartTasksResponse")))},
		"/datasets/{dataset}/tasks/{task}:suspend":                    map[string]any{"post": op("Suspend task", nil, jsonBody(refSchema("SuspendJobRequest"), true), response(200, "Suspended successfully", refSchema("EmptyObject")))},
		"/datasets/{dataset}/uploads:initUpload":                      map[string]any{"post": op("Initialize dataset upload", nil, jsonBody(refSchema("InitUploadRequest"), true), response(200, "Upload initialization result", refSchema("InitUploadResponse")))},
		"/datasets/{dataset}/uploads/{upload_id}/parts/{part_number}": map[string]any{"put": binaryOp("Upload part", response(200, "Part upload result", refSchema("UploadPartResponse")))},
		"/datasets/{dataset}/uploads/{upload_id}:complete":            map[string]any{"post": op("Complete upload", nil, jsonBody(refSchema("CompleteUploadRequest"), false), response(200, "Complete uploadtext", refSchema("CompleteUploadResponse")))},
		"/datasets/{dataset}/uploads/{upload_id}:abort":               map[string]any{"post": op("Abort upload", nil, jsonBody(refSchema("AbortUploadRequest"), false), response(200, "Abort uploadtext", refSchema("AbortUploadResponse")))},
		"/temp/uploads":                                 map[string]any{"post": multipartOp("Upload temp file", nil, response(200, "Upload filetext", refSchema("UploadFilesResponse")))},
		"/temp/uploads:initUpload":                      map[string]any{"post": op("Initialize temp multipart upload", nil, jsonBody(refSchema("InitUploadRequest"), true), response(200, "Upload initialization result", refSchema("InitUploadResponse")))},
		"/temp/uploads/{upload_id}/parts/{part_number}": map[string]any{"put": binaryOp("Upload temp part", response(200, "Part upload result", refSchema("UploadPartResponse")))},
		"/temp/uploads/{upload_id}:complete":            map[string]any{"post": op("Complete temp upload", nil, jsonBody(refSchema("CompleteUploadRequest"), false), response(200, "Complete uploadtext", refSchema("CompleteUploadResponse")))},
		"/temp/uploads/{upload_id}:abort":               map[string]any{"post": op("Abort temp upload", nil, jsonBody(refSchema("AbortUploadRequest"), false), response(200, "Abort uploadtext", refSchema("AbortUploadResponse")))},
		"/prompts": map[string]any{
			"get":  op("Prompt list", queryParams(param("query", "page_size", false, intSchema()), param("query", "page_token", false, strSchema()), param("query", "keyword", false, strSchema()), param("query", "category", false, strSchema()), param("query", "scope", false, strSchema()), param("query", "sort", false, strSchema()), param("query", "locale", false, strSchema())), nil, response(200, "Prompt list", refSchema("PromptListResponse"))),
			"post": op("Create prompt", nil, jsonBody(refSchema("PromptRequest"), true), response(200, "Created prompt", refSchema("PromptItem"))),
		},
		"/prompt_categories": map[string]any{
			"get":  op("Prompt category list", nil, nil, response(200, "Prompt category list", refSchema("PromptCategoryListResponse"))),
			"post": op("Create prompt category", nil, jsonBody(refSchema("PromptCategoryRequest"), true), response(200, "Created prompt category", refSchema("PromptCategory"))),
		},
		"/prompt_categories/{name}": map[string]any{
			"delete": op("Delete prompt category", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
		},
		"/prompts:polish": map[string]any{"post": op("Polish prompt", nil, jsonBody(refSchema("PromptPolishRequest"), true), response(200, "Polished prompt", refSchema("PromptPolishResponse")))},
		"/prompts/{name}": map[string]any{
			"get":    op("Get prompt", nil, nil, response(200, "Prompt details", refSchema("PromptItem"))),
			"patch":  op("Update prompt", nil, jsonBody(refSchema("PromptPatchRequest"), true), response(200, "Updated prompt", refSchema("PromptItem"))),
			"delete": op("Delete prompt", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
		},
		"/prompts/{name}:favorite":                           map[string]any{"post": op("Favorite prompt", nil, nil, response(200, "Favorited successfully", refSchema("PromptStateResponse")))},
		"/prompts/{name}:unfavorite":                         map[string]any{"post": op("Unfavorite prompt", nil, nil, response(200, "Unfavorited successfully", refSchema("PromptStateResponse")))},
		"/prompts/{name}:use":                                map[string]any{"post": op("Record prompt usage", nil, nil, response(200, "Usage recorded", refSchema("PromptStateResponse")))},
		"/tools":                                             map[string]any{"get": op("Tool list", queryParams(param("query", "keyword", false, strSchema()), param("query", "page", false, intSchema()), param("query", "page_size", false, intSchema())), nil, response(200, "Tool list", refSchema("ToolListResponse")))},
		"/tools/{tool_name}:disable":                         map[string]any{"post": op("Disable tool", nil, nil, response(200, "Tool disabled", refSchema("ToolStateResponse")))},
		"/tools/{tool_name}:enable":                          map[string]any{"post": op("Enable tool", nil, nil, response(200, "Tool enabled", refSchema("ToolStateResponse")))},
		"/conversations/{conversation_id}/artifacts":         map[string]any{"post": op("Save a finalized Main Chat export", nil, jsonBody(refSchema("CreateChatExportRequest"), true), response(200, "Saved artifact (idempotent)", refSchema("ChatExportArtifactResponse")))},
		"/conversations:resumeChat":                          map[string]any{"post": sseOp("Resume conversation stream", jsonBody(refSchema("ConversationResumeRequest"), true), response(200, "SSE streaming response item is ChatChunkResponse wrapped by result", refSchema("ChatChunkResponse")))},
		"/conversations:stopChatGeneration":                  map[string]any{"post": op("Stop conversation generation", nil, jsonBody(refSchema("ConversationStopRequest"), true), response(200, "Stopped successfully", refSchema("EmptyObject")))},
		"/conversations/{conversation_id}:toolLimitDecision": map[string]any{"post": op("Choose whether to continue after the tool-round limit", nil, nil, response(200, "Decision forwarded", refSchema("EmptyObject")))},
		"/conversations/{conversation_id}:status":            map[string]any{"get": op("Get conversation status", nil, nil, response(200, "Conversation status", refSchema("ConversationChatStatusResponse")))},
		"/conversations/{conversation_id}/follow-ups": map[string]any{
			"get":  op("List queued and steering messages", nil, nil, response(200, "Follow-up queue", refSchema("ConversationFollowUpListResponse"))),
			"post": op("Queue a message while a task is running", nil, jsonBody(refSchema("ConversationFollowUpCreateRequest"), true), response(200, "Queued message", refSchema("ConversationFollowUpResponse"))),
		},
		"/conversations/{conversation_id}/follow-ups/{follow_up_id}": map[string]any{
			"patch":  op("Edit a pending queued message", nil, jsonBody(refSchema("ConversationFollowUpUpdateRequest"), true), response(200, "Updated message", refSchema("ConversationFollowUpResponse"))),
			"delete": op("Delete a pending queued message", nil, nil, response(200, "Deleted message", refSchema("CoreEmptyResponse"))),
		},
		"/conversations/{conversation_id}/follow-ups:reorder":                 map[string]any{"post": op("Reorder all pending queued messages", nil, jsonBody(refSchema("ConversationFollowUpReorderRequest"), true), response(200, "Updated order", refSchema("CoreEmptyResponse")))},
		"/conversations/{conversation_id}/follow-ups:claim-next":              map[string]any{"post": op("Atomically claim the next queued message", nil, nil, response(200, "Claimed message", refSchema("ConversationFollowUpClaimResponse")))},
		"/conversations/{conversation_id}/follow-ups/{follow_up_id}:steer":    map[string]any{"post": op("Submit pending input as guidance for the active run", nil, jsonBody(refSchema("ConversationFollowUpSteerRequest"), false), response(200, "Steering delivery result", refSchema("ConversationFollowUpSteerResponse")))},
		"/conversations/{conversation_id}/follow-ups/{follow_up_id}:complete": map[string]any{"post": op("Complete an ordinary queued-message dispatch", nil, jsonBody(refSchema("ConversationFollowUpCompleteRequest"), true), response(200, "Dispatch recorded", refSchema("CoreEmptyResponse")))},
		"/conversations/{conversation_id}/follow-ups/{follow_up_id}:retry":    map[string]any{"post": op("Retry a failed queued or steering message", nil, nil, response(200, "Retry pending", refSchema("ConversationFollowUpResponse")))},
		"/conversations/{name}": map[string]any{
			"get":    op("Get conversation", nil, nil, response(200, "Conversationtext", refSchema("ConversationDetailItem"))),
			"delete": op("Delete conversation", nil, nil, response(200, "Deleted successfully", refSchema("EmptyObject"))),
		},
		"/conversations/{name}:detail": map[string]any{"get": op(
			"Get conversation metadata",
			[]map[string]any{param("path", "name", true, strSchema())},
			nil,
			response(200, "Conversation metadata (no chat history; use :history)", refSchema("ConversationDetailResponse")),
		)},
		"/conversations/{name}:history": map[string]any{"get": op(
			"List conversation history (paginated)",
			conversationHistoryListParams(),
			nil,
			response(200, "Chat history page ordered by seq descending; may include in-flight turns from Redis", refSchema("ConversationHistoryListResponse")),
		)},
		"/conversations/{conversation_id}/histories/{history_id}:prompt-questions": map[string]any{"post": op(
			"Generate three follow-up questions for one completed paper answer",
			[]map[string]any{param("path", "conversation_id", true, strSchema()), param("path", "history_id", true, strSchema())},
			nil,
			response(200, "Suggested questions", obj(prop("questions", array(strSchema())))),
		)},
		"/conversations/{name}:trail": map[string]any{"get": op(
			"List conversation trail metadata (paginated)",
			conversationTrailListParams(),
			nil,
			response(200, "Conversation navigation metadata ordered by seq ascending", refSchema("ConversationTrailListResponse")),
		)},
		"/conversation-archive-folders": map[string]any{
			"get": op("List conversation archive folders", queryParams(param("query", "kind", false, enumStringSchema("dialog", "task"))), nil, response(200, "Archive folders", refSchema("ConversationArchiveFolderListResponse"))),
			"post": map[string]any{
				"summary": "Create a conversation archive folder", "requestBody": jsonBody(refSchema("ConversationArchiveFolderRequest"), true),
				"responses": map[string]any{"201": response(201, "Archive folder created", refSchema("ConversationArchiveFolderCreateResponse"))},
			},
		},
		"/conversation-archive-folders/{folder_id}": map[string]any{
			"patch": op(
				"Rename a conversation archive folder",
				queryParams(param("path", "folder_id", true, strSchema())),
				jsonBody(refSchema("ConversationArchiveFolderRequest"), true),
				response(200, "Archive folder renamed", refSchema("EmptyObject")),
			),
			"delete": op(
				"Delete a conversation archive folder",
				queryParams(
					param("path", "folder_id", true, strSchema()),
					param("query", "move_to_folder_id", false, strSchema()),
				),
				nil,
				response(200, "Archive folder deleted", refSchema("ConversationArchiveFolderDeleteResponse")),
			),
		},
		"/conversations:archived": map[string]any{"get": op(
			"List archived conversations", recoveryListParams(true), nil,
			response(200, "Archived conversation page", refSchema("ConversationRecoveryListResponse")),
		)},
		"/conversations:trash": map[string]any{
			"get":    op("List trashed conversations", recoveryListParams(false), nil, response(200, "Conversation trash page", refSchema("ConversationRecoveryListResponse"))),
			"delete": op("Empty conversation trash for one kind", queryParams(param("query", "kind", true, enumStringSchema("dialog", "task"))), nil, response(200, "Conversation trash emptied", refSchema("RecoveryDeleteCountResponse"))),
		},
		"/conversations/{conversation_id}:archive": map[string]any{"post": op(
			"Archive or move a conversation", queryParams(param("path", "conversation_id", true, strSchema())), jsonBody(refSchema("ConversationArchiveRequest"), true),
			response(200, "Conversation archived", refSchema("ConversationArchiveResponse")),
		)},
		"/conversations/{conversation_id}:unarchive": map[string]any{"post": op(
			"Unarchive a conversation. A stale expected_archived_at returns business code 2004815; an already active conversation satisfies a conditional retry.", queryParams(param("path", "conversation_id", true, strSchema())), jsonBody(refSchema("ConversationUnarchiveRequest"), false), response(200, "Conversation unarchived", refSchema("EmptyObject")),
		)},
		"/conversations/{conversation_id}:pin": map[string]any{"post": op(
			"Pin a conversation", queryParams(param("path", "conversation_id", true, strSchema())), nil, response(200, "Conversation pinned", refSchema("ConversationPinResponse")),
		)},
		"/conversations/{conversation_id}:unpin": map[string]any{"post": op(
			"Unpin a conversation", queryParams(param("path", "conversation_id", true, strSchema())), nil, response(200, "Conversation unpinned", refSchema("ConversationPinResponse")),
		)},
		"/conversations/{conversation_id}:reorder": map[string]any{"post": op(
			"Move a conversation within its pinned, recent, group, project or sibling list without changing relationships", queryParams(param("path", "conversation_id", true, strSchema())), jsonBody(refSchema("ConversationReorderRequest"), true),
			response(200, "Conversation reordered", refSchema("ConversationPinResponse")),
		)},
		"/conversations/{conversation_id}:restore": map[string]any{"post": op(
			"Restore a trashed conversation", queryParams(param("path", "conversation_id", true, strSchema())), nil, response(200, "Conversation restored", refSchema("EmptyObject")),
		)},
		"/conversations/{conversation_id}:purge": map[string]any{"delete": op(
			"Permanently delete a trashed conversation", queryParams(param("path", "conversation_id", true, strSchema())), nil, response(200, "Conversation permanently deleted", refSchema("EmptyObject")),
		)},
		"/workflow-drafts:trash": map[string]any{
			"get":    op("List workflow draft trash", recoveryPageParams(), nil, response(200, "Workflow trash page", refSchema("WorkflowTrashListResponse"))),
			"delete": op("Empty workflow draft trash", nil, nil, response(200, "Workflow trash emptied", refSchema("WorkflowTrashEmptyResponse"))),
		},
		"/workflow-drafts/{draft_id}:restore": map[string]any{"post": op(
			"Restore a workflow draft", queryParams(param("path", "draft_id", true, strSchema())), nil, response(200, "Workflow restored", refSchema("CoreEmptyResponse")),
		)},
		"/workflow-drafts/{draft_id}:purge": map[string]any{"delete": op(
			"Permanently delete a workflow draft", queryParams(param("path", "draft_id", true, strSchema())), nil, response(200, "Workflow permanently deleted", refSchema("CoreEmptyResponse")),
		)},
		"/schedules": map[string]any{"get": op(
			"List schedules", queryParams(param("query", "include_disabled", false, boolSchema())), nil,
			response(200, "Schedules", refSchema("ScheduleListResponse")),
		)},
		"/automation-groups": map[string]any{
			"get":  op("List automation groups", nil, nil, response(200, "Automation groups", refSchema("AutomationGroupListResponse"))),
			"post": op("Create an automation group", nil, jsonBody(refSchema("AutomationGroupCreateRequest"), true), response(200, "Automation group", refSchema("AutomationGroupResponse"))),
		},
		"/schedules/{schedule_id}:enable":  map[string]any{"post": op("Enable schedule", queryParams(param("path", "schedule_id", true, strSchema())), nil, response(200, "Schedule", refSchema("ScheduleResponse")))},
		"/schedules/{schedule_id}:run-now": map[string]any{"post": op("Run schedule now", queryParams(param("path", "schedule_id", true, strSchema())), nil, response(200, "Scheduled run", refSchema("ScheduleRunResponse")))},
		"/schedules/{schedule_id}:move": map[string]any{"post": op(
			"Move a schedule to an automation group", queryParams(param("path", "schedule_id", true, strSchema())),
			jsonBody(refSchema("ScheduleMoveRequest"), true), map[string]any{"description": "Schedule moved"},
		)},
		"/task-center/workbench": map[string]any{"get": op(
			"Summarize task categories with paginated previews", queryParams(
				param("query", "task_type", false, strSchema()), param("query", "keyword", false, strSchema()),
				param("query", "category", false, enumStringSchema("attention", "running", "paused", "failed", "recent", "canceled")),
				param("query", "page", false, intSchema()),
				param("query", "page_size", false, map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 4}),
			), nil, response(200, "Task-center workbench", refSchema("TaskCenterWorkbenchResponse")),
		)},
		"/task-center/tasks": map[string]any{"get": op(
			"List task-center tasks", queryParams(
				param("query", "conversation_id", false, strSchema()),
				param("query", "status", false, strSchema()), param("query", "task_type", false, strSchema()),
				param("query", "keyword", false, strSchema()), param("query", "page", false, intSchema()), param("query", "page_size", false, intSchema()),
				param("query", "workflow_session_id", false, strSchema()),
			), nil, response(200, "Task-center task page", refSchema("TaskCenterTaskListResponse")),
		)},
		"/task-center/tasks/{task_id}/removal-preview": map[string]any{"get": op("Preview removal of a task and related conversations", queryParams(param("path", "task_id", true, strSchema())), nil, response(200, "Removal impact", refSchema("TaskRemovalPreview")))},
		"/task-center/tasks/{task_id}:remove":          map[string]any{"post": op("Move task and related conversations to Trash", queryParams(param("path", "task_id", true, strSchema())), jsonBody(refSchema("TaskRemovalRequest"), false), response(200, "Removal committed", refSchema("TaskRemovalResult")))},
		"/task-center/tasks/{task_id}": map[string]any{"get": op(
			"Get a task-center task", queryParams(param("path", "task_id", true, strSchema())), nil,
			response(200, "Task-center task", refSchema("TaskCenterTaskResponse")),
		)},
		"/task-center/schedules/{schedule_id}/tasks": map[string]any{"get": op(
			"List tasks for a schedule", queryParams(
				param("path", "schedule_id", true, strSchema()), param("query", "page", false, intSchema()), param("query", "page_size", false, intSchema()),
			), nil, response(200, "Schedule task page", refSchema("TaskCenterTaskListResponse")),
		)},
		"/conversations/metadata-backfill": map[string]any{
			"get":  op("Conversation metadata progress", nil, nil, response(200, "Metadata progress", refSchema("ConversationOpeningState"))),
			"post": op("Start, pause, resume or retry conversation metadata backfill", nil, jsonBody(objReq([]string{"action"}, prop("action", enumStringSchema("start", "pause", "resume", "retry"))), true), response(200, "Metadata progress", refSchema("ConversationOpeningState"))),
		},
		"/conversations/{name}/title": map[string]any{"patch": op("Rename conversation with title revision protection", queryParams(param("path", "name", true, strSchema())), jsonBody(objReq([]string{"display_name", "title_revision"}, prop("display_name", strSchema()), prop("title_revision", int64Schema())), true), response(200, "Updated title", obj(prop("display_name", strSchema()), prop("title_revision", int64Schema()))))},
		"/conversations":              map[string]any{"get": op("Conversation list", queryParams(param("query", "keyword", false, strSchema()), param("query", "assistant", false, enumStringSchema("lazymind", "codex", "cursor", "workbuddy", "deepseek-harness")), param("query", "page_size", false, intSchema()), param("query", "page_token", false, strSchema()), param("query", "selection_snapshot", false, boolSchema()), param("query", "selection_group_id", false, strSchema()), param("query", "view", false, enumStringSchema("document_preview_history")), param("query", "source_dataset_id", false, strSchema()), param("query", "source_document_id", false, strSchema()), param("query", "conversation_id", false, strSchema())), nil, response(200, "Conversation list", refSchema("ConversationListResponse")))},
		"/memory/soul": map[string]any{
			"get": map[string]any{
				"summary": "Get current user's Soul memory",
				"responses": map[string]any{
					"200": response(200, "Current Soul document", refSchema("CurrentMemorySoulResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Soul document is missing", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Soul document is invalid or unavailable", refSchema("CurrentMemoryErrorResponse")),
				},
			},
			"patch": map[string]any{
				"summary":     "Apply operations to current user's Soul memory",
				"description": "Applies an atomic batch of set operations. Core migrates legacy content and retries an internal content compare-and-swap up to three times.",
				"requestBody": jsonBody(refSchema("CurrentMemoryOperationsRequest"), true),
				"responses": map[string]any{
					"200": response(200, "Updated Soul document", refSchema("CurrentMemorySoulResponse")),
					"400": response(400, "Invalid partial Soul document", refSchema("CurrentMemoryErrorResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Soul document is missing", refSchema("CurrentMemoryErrorResponse")),
					"409": response(409, "Soul document kept changing during the update", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Soul document is invalid or unavailable", refSchema("CurrentMemoryErrorResponse")),
				},
			},
		},
		"/memory/profile": map[string]any{
			"get": map[string]any{
				"summary": "Get current user's Profile memory",
				"responses": map[string]any{
					"200": response(200, "Current Profile document", refSchema("CurrentMemoryProfileResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Profile document is missing", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Profile document is invalid or unavailable", refSchema("CurrentMemoryErrorResponse")),
				},
			},
			"patch": map[string]any{
				"summary":     "Apply operations to current user's Profile memory",
				"description": "Applies an atomic batch. Scalar fields accept set/clear; list fields accept add/remove/clear.",
				"requestBody": jsonBody(refSchema("CurrentMemoryOperationsRequest"), true),
				"responses": map[string]any{
					"200": response(200, "Updated Profile document", refSchema("CurrentMemoryProfileResponse")),
					"400": response(400, "Invalid partial Profile document", refSchema("CurrentMemoryErrorResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Profile document is missing", refSchema("CurrentMemoryErrorResponse")),
					"409": response(409, "Profile document kept changing during the update", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Profile document is invalid or unavailable", refSchema("CurrentMemoryErrorResponse")),
				},
			},
		},
		"/memory/soul/avatar":    currentMemoryAvatarPath("Soul"),
		"/memory/profile/avatar": currentMemoryAvatarPath("Profile"),
		"/memory/preferences": map[string]any{
			"get": map[string]any{
				"summary": "List current user's Preference memory",
				"responses": map[string]any{
					"200": response(200, "Current ordered Preference items", refSchema("CurrentMemoryPreferenceListResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Preference index is missing", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Preference index is invalid or unavailable", refSchema("CurrentMemoryErrorResponse")),
				},
			},
		},
		"/memory/preferences:organize": map[string]any{
			"get": map[string]any{
				"summary": "Get current user active or most recent Preference Organizer task",
				"responses": map[string]any{
					"200": response(200, "Active task, latest task, or null", refSchema("PreferenceOrganizerTaskResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Query failed", refSchema("CurrentMemoryErrorResponse")),
				},
			},
			"post": map[string]any{
				"summary": "Create or return the active Preference Organizer task",
				"responses": map[string]any{
					"202": response(202, "Preference Organizer task accepted", refSchema("PreferenceOrganizerTaskResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Preference Organizer task could not be created", refSchema("CurrentMemoryErrorResponse")),
				},
			},
		},
		"/memory/preferences:organize/{task_id}": map[string]any{
			"get": map[string]any{
				"summary":    "Get a Preference Organizer task",
				"parameters": []map[string]any{param("path", "task_id", true, strSchema())},
				"responses": map[string]any{
					"200": response(200, "Preference Organizer task status", refSchema("PreferenceOrganizerTaskResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Preference Organizer task was not found", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Preference Organizer task could not be queried", refSchema("CurrentMemoryErrorResponse")),
				},
			},
		},
		"/memory/preferences:order": map[string]any{
			"put": map[string]any{
				"summary":     "Replace the order of current user's Preference items",
				"description": "ordered_names must be an exact, unnormalized permutation of every current Preference name. expected_etag must equal the list response etag.",
				"requestBody": jsonBody(refSchema("CurrentMemoryPreferenceOrderRequest"), true),
				"responses": map[string]any{
					"200": response(200, "Reordered Preference items", refSchema("CurrentMemoryPreferenceListResponse")),
					"400": response(400, "ordered_names is not an exact permutation", refSchema("CurrentMemoryErrorResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Preference index is missing", refSchema("CurrentMemoryErrorResponse")),
					"409": response(409, "Preference etag conflict; data.current_etag contains the latest etag", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Preference index is invalid or unavailable", refSchema("CurrentMemoryErrorResponse")),
				},
			},
		},
		"/memory/preferences/{name}": map[string]any{
			"get": map[string]any{
				"summary": "Get a current Preference item and its reference detail",
				"parameters": []map[string]any{
					param("path", "name", true, strSchema()),
				},
				"description": "A missing reference file is represented by HTTP 200 with reference_status=missing and reference=null.",
				"responses": map[string]any{
					"200": response(200, "Preference item detail", refSchema("CurrentMemoryPreferenceDetailResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"404": response(404, "Preference item is missing", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Preference or reference document is invalid", refSchema("CurrentMemoryErrorResponse")),
				},
			},
			"delete": map[string]any{
				"summary": "Delete a current Preference item",
				"parameters": []map[string]any{
					param("path", "name", true, strSchema()),
				},
				"description": "Atomically removes the item and its now-unreferenced reference file. Missing items, including other users' items, are idempotent success.",
				"responses": map[string]any{
					"204": map[string]any{"description": "Deleted or already absent"},
					"401": response(401, "Gateway user identity is missing", refSchema("CurrentMemoryErrorResponse")),
					"500": response(500, "Stored Preference index is invalid or unavailable", refSchema("CurrentMemoryErrorResponse")),
				},
			},
		},
		"/memory/episodes": map[string]any{
			"get": map[string]any{
				"summary": "List current user's Episode Memory",
				"parameters": queryParams(
					param("query", "page_size", false, intSchema()),
					param("query", "page_token", false, strSchema()),
					param("query", "page", false, map[string]any{"type": "integer", "minimum": 1, "description": "One-based page number. Mutually exclusive with page_token."}),
				),
				"responses": map[string]any{
					"200": response(200, "Episode Memory page", refSchema("EpisodeMemoryListResponse")),
					"400": response(400, "Invalid page size or cursor", refSchema("ErrorResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("ErrorResponse")),
					"500": response(500, "Episode Memory list is unavailable", refSchema("ErrorResponse")),
				},
			},
		},
		"/memory/episodes/{episode_id}": map[string]any{
			"get": map[string]any{
				"summary": "Get an Episode Memory item",
				"parameters": []map[string]any{
					param("path", "episode_id", true, strSchema()),
				},
				"responses": map[string]any{
					"200": response(200, "Episode Memory item", refSchema("EpisodeMemoryDetailResponse")),
					"401": response(401, "Gateway user identity is missing", refSchema("ErrorResponse")),
					"404": response(404, "Episode Memory item does not exist for this user", refSchema("ErrorResponse")),
					"500": response(500, "Episode Memory detail is unavailable", refSchema("ErrorResponse")),
				},
			},
			"delete": map[string]any{
				"summary": "Delete an Episode Memory item",
				"parameters": []map[string]any{
					param("path", "episode_id", true, strSchema()),
				},
				"responses": map[string]any{
					"204": map[string]any{"description": "Deleted or already absent"},
					"401": response(401, "Gateway user identity is missing", refSchema("ErrorResponse")),
					"500": response(500, "Episode Memory deletion failed", refSchema("ErrorResponse")),
				},
			},
		},
		"/conversations:setChatHistory": map[string]any{"post": op("Set conversation history", nil, jsonBody(refSchema("ConversationSetHistoryRequest"), true), response(200, "Set result", refSchema("SetChatHistoryResponse")))},
		"/conversations:batchDelete":    map[string]any{"post": op("Batch delete conversations", nil, jsonBody(refSchema("ConversationBatchDeleteRequest"), true), response(200, "Batch deleted conversations", refSchema("ConversationBatchDeleteResponse")))},
		"/conversations:batchStatus":    map[string]any{"post": op("Get a content-free status snapshot for up to 100 accessible conversations (32 KiB request limit)", nil, jsonBody(refSchema("ConversationBatchStatusRequest"), true), response(200, "Running, idle, or unknown; inaccessible conversations are omitted", refSchema("ConversationBatchStatusResponse")))},
		"/conversations/{conversation_id}:readResult": map[string]any{"post": map[string]any{
			"summary":     "Acknowledge exactly one conversation result version (idempotent)",
			"parameters":  queryParams(param("path", "conversation_id", true, strSchema())),
			"requestBody": jsonBody(refSchema("ConversationResultReadRequest"), true),
			"responses": map[string]any{
				"204": map[string]any{"description": "Result acknowledged"},
				"400": response(400, "Invalid result confirmation", refSchema("ErrorResponse")),
				"404": response(404, "Conversation not found", refSchema("ErrorResponse")),
				"409": response(409, "Result version changed", refSchema("ErrorResponse")),
				"500": response(500, "Unable to confirm result", refSchema("ErrorResponse")),
			},
		}},
		"/conversations:feedBackChatHistory": map[string]any{"post": op("Feedback conversation history", nil, jsonBody(refSchema("ConversationFeedbackRequest"), true), response(200, "Feedback succeeded", refSchema("EmptyObject")))},
		"/conversation:switchStatus": map[string]any{
			"get":  op("Get multi-answer switch status", nil, nil, response(200, "Multi-answer switch status", refSchema("ConversationSwitchStatusResponse"))),
			"post": op("SetMulti-answer switch status", nil, jsonBody(refSchema("ConversationSwitchStatusRequest"), true), response(200, "SettextMulti-answer switch status", refSchema("ConversationSwitchStatusResponse"))),
		},
		"/kb/list":               map[string]any{"get": op("Knowledge base list", queryParams(param("query", "permission", false, strSchema()), param("query", "keyword", false, strSchema()), param("query", "page", false, intSchema()), param("query", "page_size", false, intSchema())), nil, aclResponse(refSchema("KBListResult")))},
		"/kb/permission/batch":   map[string]any{"post": op("Batch query knowledge base permissions", nil, jsonBody(refSchema("PermissionBatchRequest"), true), aclResponse(array(refSchema("PermissionBatchItem"))))},
		"/kb/{kb_id}/permission": map[string]any{"get": op("Query knowledge base permissions", nil, nil, aclResponse(refSchema("PermissionResult")))},
		"/kb/{kb_id}/can":        map[string]any{"get": op("Check knowledge base operation permission", queryParams(param("query", "action", true, strSchema())), nil, aclResponse(refSchema("CanResult")))},
		"/kb/{kb_id}/acl": map[string]any{
			"get":  op("ACL list", queryParams(param("query", "grantee_type", false, strSchema())), nil, aclResponse(refSchema("ACLListData"))),
			"post": op("Add ACL", nil, jsonBody(refSchema("AddACLRequest"), true), aclResponse(refSchema("AddACLData"))),
		},
		"/kb/{kb_id}/acl/batch": map[string]any{"post": op("BatchAdd ACL", nil, jsonBody(refSchema("BatchAddACLRequest"), true), aclResponse(refSchema("BatchAddACLData")))},
		"/kb/{kb_id}/acl/{acl_id}": map[string]any{
			"put":    op("Update ACL", nil, jsonBody(refSchema("UpdateACLRequest"), true), aclResponse(refSchema("EmptyObject"))),
			"delete": op("Delete ACL", nil, nil, aclResponse(refSchema("EmptyObject"))),
		},
		"/kb/{kb_id}/authorization": map[string]any{
			"get":  op("Get knowledge base authorization", nil, nil, aclResponse(refSchema("GetKBAuthorizationResponse"))),
			"post": op("Set knowledge base authorization", nil, jsonBody(refSchema("SetKBAuthorizationRequest"), true), aclResponse(refSchema("SetKBAuthorizationData"))),
		},
		"/kb/grant-principals": map[string]any{"get": op("Get grantable principals", nil, nil, aclResponse(refSchema("ListGrantPrincipalsResponse")))},
	}
}

func obj(props ...map[string]any) map[string]any {
	m := map[string]any{"type": "object", "properties": map[string]any{}}
	p := m["properties"].(map[string]any)
	for _, item := range props {
		for k, v := range item {
			p[k] = v
		}
	}
	return m
}

func objReq(required []string, props ...map[string]any) map[string]any {
	m := obj(props...)
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func prop(name string, schema map[string]any) map[string]any { return map[string]any{name: schema} }
func strSchema() map[string]any                              { return map[string]any{"type": "string"} }
func boolSchema() map[string]any                             { return map[string]any{"type": "boolean"} }
func intSchema() map[string]any                              { return map[string]any{"type": "integer"} }
func int64Schema() map[string]any                            { return map[string]any{"type": "integer", "format": "int64"} }
func float64Schema() map[string]any                          { return map[string]any{"type": "number", "format": "double"} }
func dateTimeSchema() map[string]any                         { return map[string]any{"type": "string", "format": "date-time"} }
func array(item map[string]any) map[string]any               { return map[string]any{"type": "array", "items": item} }
func feedbackTypeSchema() map[string]any {
	return map[string]any{
		"description": "Feedback type. 0 or FEED_BACK_TYPE_UNSPECIFIED cancels feedback; 1 or FEED_BACK_TYPE_LIKE likes; 2 or FEED_BACK_TYPE_UNLIKE dislikes. Cancelling or changing away from unlike clears reason and expected_answer.",
		"oneOf": []any{
			map[string]any{
				"type": "integer",
				"enum": []any{0, 1, 2},
			},
			map[string]any{
				"type": "string",
				"enum": []any{
					"FEED_BACK_TYPE_UNSPECIFIED",
					"FEED_BACK_TYPE_LIKE",
					"FEED_BACK_TYPE_UNLIKE",
				},
			},
		},
	}
}
func refSchema(name string) map[string]any {
	return map[string]any{"$ref": "#/components/schemas/" + name}
}

func param(in, name string, required bool, schema map[string]any) map[string]any {
	return map[string]any{"in": in, "name": name, "required": required, "schema": schema}
}

func queryParams(params ...map[string]any) []map[string]any { return params }

func conversationHistoryListParams() []map[string]any {
	return []map[string]any{
		param("query", "anchor_history_id", false, strSchema()),
		param("query", "anchor_page_token", false, strSchema()),
		param("path", "name", true, map[string]any{
			"type":        "string",
			"description": "Conversation ID or resource name (e.g. conv-1 or conversations/conv-1; :history suffix is stripped)",
		}),
		param("query", "page_size", false, map[string]any{
			"type":        "integer",
			"description": "Page size (default 20, max 100)",
		}),
		param("query", "page_token", false, map[string]any{
			"type":        "string",
			"description": "Pagination offset token from a previous response next_page_token",
		}),
	}
}

func conversationTrailListParams() []map[string]any {
	return []map[string]any{
		param("path", "name", true, map[string]any{
			"type":        "string",
			"description": "Conversation ID or resource name (e.g. conv-1 or conversations/conv-1; :trail suffix is stripped)",
		}),
		param("query", "page_size", false, map[string]any{
			"type":        "integer",
			"description": "Page size (default 20, max 100)",
		}),
		param("query", "page_token", false, map[string]any{
			"type":        "string",
			"description": "Pagination offset token from a previous response next_page_token",
		}),
	}
}

func recoveryPageParams() []map[string]any {
	return queryParams(
		param("query", "keyword", false, strSchema()),
		param("query", "page", false, intSchema()),
		param("query", "page_size", false, intSchema()),
	)
}

func recoveryListParams(withFolder bool) []map[string]any {
	params := recoveryPageParams()
	params = append(params, param("query", "kind", true, enumStringSchema("dialog", "task")))
	if withFolder {
		params = append(params, param("query", "folder_id", false, strSchema()))
	}
	return params
}

func jsonBody(schema map[string]any, required bool) map[string]any {
	return map[string]any{"required": required, "content": map[string]any{"application/json": map[string]any{"schema": schema}}}
}

func nullableSchema(schema map[string]any) map[string]any {
	if reference, ok := schema["$ref"]; ok && len(schema) == 1 {
		return map[string]any{
			"allOf":    []any{map[string]any{"$ref": reference}},
			"nullable": true,
		}
	}
	cloned := make(map[string]any, len(schema)+1)
	for key, value := range schema {
		cloned[key] = value
	}
	cloned["nullable"] = true
	return cloned
}

func enumStringSchema(values ...string) map[string]any {
	schema := strSchema()
	items := make([]any, 0, len(values))
	for _, value := range values {
		items = append(items, value)
	}
	schema["enum"] = items
	return schema
}

func multipartOp(summary string, formParams []map[string]any, resp map[string]any) map[string]any {
	props := map[string]any{"files": map[string]any{"type": "array", "items": map[string]any{"type": "string", "format": "binary"}}}
	for _, p := range formParams {
		name := p["name"].(string)
		props[name] = p["schema"]
	}
	return map[string]any{
		"summary":     summary,
		"requestBody": map[string]any{"required": true, "content": map[string]any{"multipart/form-data": map[string]any{"schema": map[string]any{"type": "object", "properties": props}}}},
		"responses":   map[string]any{"200": resp},
	}
}

func binaryOp(summary string, resp map[string]any) map[string]any {
	return map[string]any{
		"summary":     summary,
		"requestBody": map[string]any{"required": true, "content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}},
		"responses":   map[string]any{"200": resp},
	}
}

func sseOp(summary string, body map[string]any, resp map[string]any) map[string]any {
	return map[string]any{
		"summary":     summary,
		"requestBody": body,
		"responses":   map[string]any{"200": map[string]any{"description": resp["description"], "content": map[string]any{"text/event-stream": map[string]any{"schema": resp["content"].(map[string]any)["application/json"].(map[string]any)["schema"]}}}},
	}
}

func response(status int, desc string, schema map[string]any) map[string]any {
	return map[string]any{"description": desc, "content": map[string]any{"application/json": map[string]any{"schema": schema}}}
}

func currentMemoryAvatarPath(label string) map[string]any {
	errorResponse := refSchema("CurrentMemoryErrorResponse")
	return map[string]any{
		"get": map[string]any{
			"summary": "Get current user's " + label + " avatar",
			"responses": map[string]any{
				"200": avatarBinaryResponse(label + " avatar"),
				"401": response(401, "Gateway user identity is missing", errorResponse),
				"404": response(404, label+" avatar is not configured", errorResponse),
				"500": response(500, "Stored avatar is invalid or unavailable", errorResponse),
			},
		},
		"put": map[string]any{
			"summary": "Upload current user's " + label + " avatar",
			"requestBody": map[string]any{
				"required": true,
				"content": map[string]any{
					"multipart/form-data": map[string]any{
						"schema": objReq(
							[]string{"file"},
							prop("file", map[string]any{"type": "string", "format": "binary"}),
						),
					},
				},
			},
			"responses": map[string]any{
				"200": response(200, "Uploaded avatar metadata", refSchema("CurrentMemoryAvatarResponse")),
				"400": response(400, "Avatar file is invalid or unsupported", errorResponse),
				"401": response(401, "Gateway user identity is missing", errorResponse),
				"413": response(413, "Avatar file exceeds 2 MiB", errorResponse),
				"500": response(500, "Avatar upload failed", errorResponse),
			},
		},
		"delete": map[string]any{
			"summary": "Delete current user's " + label + " avatar",
			"responses": map[string]any{
				"204": map[string]any{"description": "Deleted or already absent"},
				"401": response(401, "Gateway user identity is missing", errorResponse),
				"500": response(500, "Avatar deletion failed", errorResponse),
			},
		},
	}
}

func avatarBinaryResponse(description string) map[string]any {
	content := map[string]any{}
	for _, contentType := range []string{"image/png", "image/jpeg", "image/webp"} {
		content[contentType] = map[string]any{
			"schema": map[string]any{"type": "string", "format": "binary"},
		}
	}
	return map[string]any{"description": description, "content": content}
}

func aclResponse(schema map[string]any) map[string]any {
	return map[string]any{
		"description": "OK",
		"content": map[string]any{
			"application/json": map[string]any{
				"schema": map[string]any{
					"allOf": []any{
						refSchema("ACLApiResponse"),
						map[string]any{"type": "object", "properties": map[string]any{"data": schema}},
					},
				},
			},
		},
	}
}

func op(summary string, params []map[string]any, body map[string]any, resp map[string]any) map[string]any {
	m := map[string]any{"summary": summary, "responses": map[string]any{"200": resp}}
	if len(params) > 0 {
		m["parameters"] = params
	}
	if body != nil {
		m["requestBody"] = body
	}
	return m
}

// A Host switch is a successful model change, independent of SDK lifecycle IDs.
func modelSwitchDataSchema() map[string]any {
	window := func() map[string]any {
		return map[string]any{"type": "integer", "format": "int64", "minimum": 1, "nullable": true}
	}
	return objReq([]string{"switch_index", "from", "to", "reason_code", "from_max_input_tokens", "to_max_input_tokens", "context_compacted"},
		prop("switch_index", map[string]any{"type": "integer", "minimum": 1}), prop("from", refSchema("ChatModelSwitchIdentity")), prop("to", refSchema("ChatModelSwitchIdentity")), prop("reason_code", strSchema()), prop("from_max_input_tokens", window()), prop("to_max_input_tokens", window()), prop("context_compacted", boolSchema()))
}
