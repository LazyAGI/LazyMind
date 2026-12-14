package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"lazymind/core/agent"
	"lazymind/core/algo"
	"lazymind/core/chat"
	"lazymind/core/common/taskdisplay"
	"lazymind/core/credentialvault"
	"lazymind/core/datasource"
	"lazymind/core/doc"
	"lazymind/core/evalset"
	"lazymind/core/knowledge_market"
	"lazymind/core/mcp"
	"lazymind/core/modelconfig"
	"lazymind/core/modelprovider"
	"lazymind/core/modelsettings"
	"lazymind/core/showcase"
	"lazymind/core/wordgroup"
	"lazymind/core/workflow"
	"lazymind/core/workflow/document"
	workflowstore "lazymind/core/workflow/store"
)

type workflowSlotsReadData struct {
	Slots []workflow.SlotResponse `json:"slots"`
}
type workflowSessionReadData struct {
	Session *workflow.SessionResponse `json:"session" nullable:"true" required:"true"`
}
type workflowArtifactListReadData struct {
	Artifacts []workflowstore.Artifact `json:"artifacts"`
}
type workflowSlotVersionsReadData struct {
	Versions []workflowSlotVersionRead `json:"versions"`
}
type workflowSlotsReadResponse struct {
	Code    int                   `json:"code"`
	Message string                `json:"message"`
	Data    workflowSlotsReadData `json:"data"`
}
type workflowSessionReadResponse struct {
	Code    int                     `json:"code"`
	Message string                  `json:"message"`
	Data    workflowSessionReadData `json:"data"`
}
type generatedWorkflowStartResponse struct {
	Code    int                                   `json:"code"`
	Message string                                `json:"message"`
	Data    workflow.GeneratedWorkflowStartResult `json:"data"`
}
type workflowArtifactReadResponse struct {
	ContractVersion string                 `json:"contract_version"`
	RequestID       string                 `json:"request_id"`
	OK              bool                   `json:"ok"`
	Result          workflowstore.Artifact `json:"result"`
}
type workflowArtifactListReadResponse struct {
	ContractVersion string                       `json:"contract_version"`
	RequestID       string                       `json:"request_id"`
	OK              bool                         `json:"ok"`
	Result          workflowArtifactListReadData `json:"result"`
}

// The versions endpoint uses a map because formal-version fields are conditional.
type workflowSlotVersionRead struct {
	ArtifactID      string                    `json:"artifact_id"`
	Revision        int                       `json:"revision"`
	ChangeSource    string                    `json:"change_source"`
	CreatedAt       time.Time                 `json:"created_at"`
	Selected        bool                      `json:"selected"`
	ContentType     string                    `json:"content_type,omitempty"`
	ContentSnapshot json.RawMessage           `json:"content_snapshot,omitempty"`
	DraftVersion    int64                     `json:"draft_version,omitempty"`
	Version         int                       `json:"version,omitempty"`
	ProviderSynced  bool                      `json:"provider_synced,omitempty"`
	Document        *document.Descriptor      `json:"document,omitempty"`
	DocumentError   *document.ProjectionError `json:"document_error,omitempty"`
}
type workflowSlotVersionsReadResponse struct {
	Code    int                          `json:"code"`
	Message string                       `json:"message"`
	Data    workflowSlotVersionsReadData `json:"data"`
}

// These schema markers describe the action-specific branches of the shared
// document action routes. Runtime decoding remains strict for each concrete request.
type documentActionPreviewOpenAPIRequest struct{}
type documentActionPreviewOpenAPIData struct{}
type documentActionExecuteOpenAPIRequest struct{}
type documentActionExecuteOpenAPIData struct{}
type documentActionPreviewOpenAPIResponse struct {
	Code    int                              `json:"code"`
	Message string                           `json:"message"`
	Data    documentActionPreviewOpenAPIData `json:"data"`
}
type documentRewriteExecuteOpenAPIResponse struct {
	Code    int                              `json:"code"`
	Message string                           `json:"message"`
	Data    documentActionExecuteOpenAPIData `json:"data"`
}
type documentProvidersOpenAPIResponse struct {
	Code    int                          `json:"code"`
	Message string                       `json:"message"`
	Data    algo.DocumentProviderCatalog `json:"data"`
}
type documentProvidersErrorOpenAPIData struct {
	Code string `json:"code" enum:"IDENTITY_REQUIRED,PERMISSION_DENIED,DOCUMENT_PROVIDERS_INVALID,DOCUMENT_PROVIDERS_UNAVAILABLE,DOCUMENT_PROVIDERS_RESULT_INVALID"`
}
type documentProvidersErrorOpenAPIResponse struct {
	Code    int                               `json:"code"`
	Message string                            `json:"message"`
	Data    documentProvidersErrorOpenAPIData `json:"data"`
}
type documentActionErrorOpenAPIData struct {
	OperationID    string `json:"operation_id,omitempty"`
	Provider       string `json:"provider,omitempty"`
	ProviderSynced *bool  `json:"provider_synced,omitempty"`
	ArtifactSaved  *bool  `json:"artifact_saved,omitempty"`
	Retryable      *bool  `json:"retryable,omitempty"`
	Cause          string `json:"cause,omitempty" enum:"PANDOC_NOT_FOUND,PANDOC_NOT_EXECUTABLE,PANDOC_VERSION_UNSUPPORTED,PANDOC_TIMEOUT,PANDOC_INPUT_TOO_LARGE,PANDOC_OUTPUT_TOO_LARGE,PANDOC_TEMPLATE_INVALID,PANDOC_FILTER_FAILED,PANDOC_CONVERSION_FAILED"`

	Code string `json:"code" enum:"IDENTITY_REQUIRED,PERMISSION_DENIED,ARTIFACT_NOT_FOUND,REVISION_REQUIRED,REVISION_CONFLICT,DRAFT_VERSION_REQUIRED,DRAFT_VERSION_CONFLICT,SESSION_NOT_EDITABLE,DOCUMENT_ACTION_INVALID,DOCUMENT_ACTION_UNSUPPORTED,MODEL_CONFIG_REQUIRED,SELECTION_STALE,SELECTION_AMBIGUOUS,ARTIFACT_IN_USE,DOCUMENT_ACTION_FAILED,DOCUMENT_CONVERSION_FAILED,DOCUMENT_PROVIDERS_UNAVAILABLE,DOCUMENT_ACTION_RESULT_INVALID,DOCUMENT_ACTION_SAVE_FAILED,CROSS_REFERENCE_SELECTION_INVALID,CROSS_REFERENCE_TARGET_NOT_FOUND,PUBLICATION_NOT_FOUND,PUBLICATION_IN_PROGRESS,PUBLICATION_STATE_CONFLICT,PUBLICATION_RECOVERY_CLOSED,PUBLICATION_IDEMPOTENCY_CONFLICT,PUBLICATION_ALREADY_BOUND,PUBLICATION_OUTCOME_UNKNOWN,PROVIDER_SYNC_LOCAL_CONFLICT,PROVIDER_SYNC_LOCAL_PERSIST_FAILED,PROVIDER_CREDENTIALS_UNAVAILABLE,PROVIDER_BINDING_CONFLICT"`
}
type documentActionErrorOpenAPIResponse struct {
	Code    int                            `json:"code"`
	Message string                         `json:"message"`
	Data    documentActionErrorOpenAPIData `json:"data"`
}

type documentPublicationPath struct {
	OperationID string `path:"operation_id"`
}
type documentPublicationReadResponse struct {
	Code    int                                `json:"code"`
	Message string                             `json:"message"`
	Data    workflow.DocumentPublicationStatus `json:"data"`
}
type documentPublicationGroupResponse struct {
	Code    int                                    `json:"code" required:"true"`
	Message string                                 `json:"message"`
	Data    workflow.DocumentPublicationGroupState `json:"data" required:"true"`
}
type publicationTargetCheckResponse struct {
	Code int                             `json:"code" required:"true"`
	Data workflow.PublicationTargetCheck `json:"data" required:"true"`
}
type publicationPreflightResponse struct {
	Code int                                 `json:"code" required:"true"`
	Data workflow.PublicationPreflightResult `json:"data" required:"true"`
}
type documentImageExportResponse struct {
	Code    int                               `json:"code" required:"true"`
	Message string                            `json:"message"`
	Data    workflow.DocumentImageExportState `json:"data" required:"true"`
}
type documentPublicationLookupResponse struct {
	Code    int                                `json:"code"`
	Message string                             `json:"message"`
	Data    workflow.DocumentPublicationLookup `json:"data"`
}
type documentPublicationResultResponse struct {
	Code    int                            `json:"code"`
	Message string                         `json:"message"`
	Data    workflow.DocumentPublishResult `json:"data"`
}
type documentArtifactPatchRequest struct {
	NumberingUpdate  *workflow.DocumentNumberingUpdate `json:"numbering_update,omitempty"`
	Mode             string                            `json:"mode,omitempty" enum:"draft,checkpoint"`
	BaseRevision     int                               `json:"base_revision" required:"true"`
	BaseDraftVersion *int64                            `json:"base_draft_version,omitempty"`
	ContentType      string                            `json:"content_type"`
	Value            json.RawMessage                   `json:"value" required:"true"`
	Caption          *string                           `json:"caption,omitempty"`
	CommandID        string                            `json:"command_id" required:"true"`
}

type schemaSource struct {
	Type   any
	Ref    string
	Inline map[string]any
}

type openAPIBody struct {
	Required    bool
	ContentType string
	Schema      schemaSource
}

type openAPIResponse struct {
	Description string
	ContentType string
	Schema      schemaSource
}

type openAPIOperation struct {
	Method      string
	Path        string
	Summary     string
	Description string
	Tags        []string
	PathParams  any
	QueryParams any
	Headers     any
	RequestBody *openAPIBody
	Responses   map[int]openAPIResponse
}

type schemaBuilder struct {
	components map[string]any
	seen       map[reflect.Type]string
}

func newSchemaBuilder() *schemaBuilder {
	return &schemaBuilder{
		components: map[string]any{},
		seen:       map[reflect.Type]string{},
	}
}

func operationRegistryOpenAPISpec() map[string]any {
	builder := newSchemaBuilder()
	// Workflow responses reuse the ordinary display contract. Its owner adds
	// constraints and shared Chat references that reflection alone cannot infer.
	builder.seen[reflect.TypeOf(taskdisplay.OrdinaryTaskView{})] = "OrdinaryTaskView"
	builder.seen[reflect.TypeOf(taskdisplay.OrdinaryRunView{})] = "OrdinaryRunView"
	paths := map[string]any{}
	for _, op := range append(registeredCoreOperations(), workflowControlOperations()...) {
		pathItem, _ := paths[op.Path].(map[string]any)
		if pathItem == nil {
			pathItem = map[string]any{}
			paths[op.Path] = pathItem
		}
		pathItem[strings.ToLower(op.Method)] = op.toOpenAPI(builder)
	}
	return map[string]any{
		"components": map[string]any{
			"schemas": builder.components,
		},
		"paths": paths,
	}
}

func (op openAPIOperation) toOpenAPI(builder *schemaBuilder) map[string]any {
	result := map[string]any{
		"summary": op.Summary,
	}
	if strings.TrimSpace(op.Description) != "" {
		result["description"] = op.Description
	}
	if len(op.Tags) > 0 {
		result["tags"] = op.Tags
	}

	params := make([]map[string]any, 0)
	params = append(params, buildStructParameters(op.PathParams, "path", builder)...)
	params = append(params, buildStructParameters(op.QueryParams, "query", builder)...)
	params = append(params, buildStructParameters(op.Headers, "header", builder)...)
	if len(params) > 0 {
		items := make([]any, 0, len(params))
		for _, item := range params {
			items = append(items, item)
		}
		result["parameters"] = items
	}

	if op.RequestBody != nil {
		contentType := op.RequestBody.ContentType
		if contentType == "" {
			contentType = "application/json"
		}
		result["requestBody"] = map[string]any{
			"required": op.RequestBody.Required,
			"content": map[string]any{
				contentType: map[string]any{
					"schema": builder.schemaFromSource(op.RequestBody.Schema),
				},
			},
		}
	}

	responses := map[string]any{}
	for _, code := range sortedStatusCodes(op.Responses) {
		resp := op.Responses[code]
		description := resp.Description
		if description == "" {
			description = httpStatusText(code)
		}
		contentType := resp.ContentType
		if contentType == "" {
			contentType = "application/json"
		}
		entry := map[string]any{"description": description}
		if schema := builder.schemaFromSource(resp.Schema); schema != nil {
			entry["content"] = map[string]any{
				contentType: map[string]any{"schema": schema},
			}
		}
		responses[fmt.Sprintf("%d", code)] = entry
	}
	if len(responses) == 0 {
		responses["200"] = map[string]any{"description": "OK"}
	}
	result["responses"] = responses
	return result
}

func buildStructParameters(v any, location string, builder *schemaBuilder) []map[string]any {
	if v == nil {
		return nil
	}
	t := reflect.TypeOf(v)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	params := make([]map[string]any, 0)
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		name, ok := field.Tag.Lookup(location)
		if !ok || strings.TrimSpace(name) == "" || name == "-" {
			continue
		}
		schema := builder.schemaForType(field.Type)
		if schema == nil {
			continue
		}
		required := location == "path" || field.Tag.Get("required") == "true"
		param := map[string]any{
			"name":     name,
			"in":       location,
			"required": required,
			"schema":   schema,
		}
		if values := openAPIEnumValues(field.Tag.Get("enum")); len(values) > 0 {
			schema["enum"] = values
		}
		if description := strings.TrimSpace(field.Tag.Get("desc")); description != "" {
			param["description"] = description
		}
		params = append(params, param)
	}
	return params
}

func openAPIEnumValues(raw string) []any {
	parts := strings.Split(raw, ",")
	values := make([]any, 0, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value != "" {
			values = append(values, value)
		}
	}
	return values
}

func (b *schemaBuilder) schemaFromSource(source schemaSource) map[string]any {
	if source.Inline != nil {
		return source.Inline
	}
	if source.Ref != "" {
		return refSchema(source.Ref)
	}
	if source.Type == nil {
		return nil
	}
	return b.schemaForType(reflect.TypeOf(source.Type))
}

func (b *schemaBuilder) schemaForType(t reflect.Type) map[string]any {
	if t == reflect.TypeOf(documentActionExecuteOpenAPIRequest{}) {
		return map[string]any{"oneOf": []any{b.schemaForType(reflect.TypeOf(workflow.DocumentRewriteExecuteRequest{})), b.schemaForType(reflect.TypeOf(workflow.DocumentNumberingExecuteRequest{})), b.schemaForType(reflect.TypeOf(workflow.DocumentCrossReferenceExecuteRequest{})), b.schemaForType(reflect.TypeOf(workflow.DocumentPublishRequest{}))}, "discriminator": map[string]any{"propertyName": "action"}}
	}
	if t == reflect.TypeOf(documentActionExecuteOpenAPIData{}) {
		return map[string]any{"oneOf": []any{b.schemaForType(reflect.TypeOf(workflow.DocumentRewriteExecuteResult{})), b.schemaForType(reflect.TypeOf(workflow.DocumentNumberingExecuteResult{})), b.schemaForType(reflect.TypeOf(workflow.DocumentPublishResult{}))}}
	}
	if t == reflect.TypeOf(documentActionPreviewOpenAPIRequest{}) {
		return map[string]any{"oneOf": []any{b.schemaForType(reflect.TypeOf(workflow.DocumentRewritePreviewRequest{})), b.schemaForType(reflect.TypeOf(workflow.DocumentConvertPreviewRequest{})), b.schemaForType(reflect.TypeOf(workflow.DocumentNumberingPreviewRequest{})), b.schemaForType(reflect.TypeOf(workflow.DocumentCrossReferencePreviewRequest{}))}, "discriminator": map[string]any{"propertyName": "action"}}
	}
	if t == reflect.TypeOf(documentActionPreviewOpenAPIData{}) {
		return map[string]any{"oneOf": []any{b.schemaForType(reflect.TypeOf(workflow.DocumentRewritePreviewResult{})), b.schemaForType(reflect.TypeOf(workflow.DocumentRewriteRangesResult{})), b.schemaForType(reflect.TypeOf(workflow.DocumentConvertResult{})), b.schemaForType(reflect.TypeOf(workflow.DocumentNumberingResult{})), b.schemaForType(reflect.TypeOf(workflow.DocumentCrossReferenceTargetsResult{})), b.schemaForType(reflect.TypeOf(workflow.DocumentCrossReferencePreviewResult{}))}}
	}
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if schema := inlineSpecialSchema(t); schema != nil {
		return schema
	}
	if isPrimitiveKind(t.Kind()) || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map || t.Kind() == reflect.Interface {
		return b.inlineSchemaForType(t)
	}
	if t.Kind() == reflect.Struct {
		name := schemaNameForType(t)
		if existing, ok := b.seen[t]; ok {
			return refSchema(existing)
		}
		b.seen[t] = name
		b.components[name] = b.inlineSchemaForType(t)
		return refSchema(name)
	}
	return map[string]any{"type": "string"}
}

func (b *schemaBuilder) inlineSchemaForType(t reflect.Type) map[string]any {
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if schema := inlineSpecialSchema(t); schema != nil {
		return schema
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		schema := map[string]any{"type": "integer"}
		if t.Kind() == reflect.Int64 {
			schema["format"] = "int64"
		}
		return schema
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		schema := map[string]any{"type": "integer", "minimum": 0}
		if t.Kind() == reflect.Uint64 {
			schema["format"] = "int64"
		}
		return schema
	case reflect.Float32:
		return map[string]any{"type": "number", "format": "float"}
	case reflect.Float64:
		return map[string]any{"type": "number", "format": "double"}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": b.schemaForType(t.Elem())}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return obj()
		}
		return map[string]any{"type": "object", "additionalProperties": b.schemaForType(t.Elem())}
	case reflect.Interface:
		return obj()
	case reflect.Struct:
		properties := map[string]any{}
		required := make([]string, 0)
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			if !field.IsExported() {
				continue
			}
			name, omitEmpty, skip := jsonFieldName(field)
			if skip {
				continue
			}
			propertySchema := b.schemaForType(field.Type)
			if description := strings.TrimSpace(field.Tag.Get("desc")); description != "" {
				propertySchema["description"] = description
			}
			if values := openAPIEnumValues(field.Tag.Get("enum")); len(values) > 0 {
				propertySchema["enum"] = values
			}
			if field.Tag.Get("nullable") == "true" {
				propertySchema = nullableSchema(propertySchema)
			}
			if field.Tag.Get("freeform") == "true" {
				propertySchema["additionalProperties"] = true
			}
			properties[name] = propertySchema
			if field.Tag.Get("required") == "true" || (!omitEmpty && !isOptionalField(field.Type)) {
				required = append(required, name)
			}
		}
		sort.Strings(required)
		result := map[string]any{"type": "object", "properties": properties}
		if t == reflect.TypeOf(workflow.DocumentCrossReferencePreviewInput{}) {
			branches := []any{}
			for _, operation := range []string{"list_targets", "add", "remove", "retarget"} {
				fields := map[string]any{"operation": map[string]any{"type": "string", "enum": []string{operation}}}
				required := []string{"operation"}
				if operation != "list_targets" {
					fields["selection"] = properties["selection"]
					required = append(required, "selection")
				}
				if operation == "add" || operation == "retarget" {
					fields["target_id"] = map[string]any{"type": "string", "minLength": 1}
					required = append(required, "target_id")
				}
				branches = append(branches, map[string]any{"type": "object", "additionalProperties": false, "properties": fields, "required": required})
			}
			result["oneOf"] = branches
			result["discriminator"] = map[string]any{"propertyName": "operation"}
			result["additionalProperties"] = false
		}
		// Keep the rewrite response disjoint from the numbering response, which
		// also carries revision identity but adds a document view.
		if t == reflect.TypeOf(workflow.DocumentRewriteExecuteResult{}) {
			result["additionalProperties"] = false
		}
		if len(required) > 0 {
			result["required"] = required
		}
		return result
	default:
		return map[string]any{"type": "string"}
	}
}

func inlineSpecialSchema(t reflect.Type) map[string]any {
	if t == reflect.TypeOf(workflow.DocumentRewritePreviewInput{}) {
		text := map[string]any{"type": "string", "minLength": 1}
		branches := []any{map[string]any{"type": "object", "additionalProperties": false, "required": []string{"instruction", "selection"}, "properties": map[string]any{"instruction": text, "selection": inlineSpecialSchema(reflect.TypeOf(workflow.DocumentRewriteSelection{}))}}}
		for _, kind := range []string{"markdown", "ir"} {
			fields := map[string]any{"selected_text": text}
			required := []string{"selected_text"}
			if kind == "ir" {
				fields["node_id"] = text
				required = []string{"node_id"}
			}
			item := map[string]any{"type": "object", "additionalProperties": false, "properties": fields, "required": required}
			var items any = item
			if kind == "markdown" {
				offsets := map[string]any{"selected_text": text, "start": map[string]any{"type": "integer", "minimum": 0}, "end": map[string]any{"type": "integer", "minimum": 1}}
				items = map[string]any{"oneOf": []any{item, map[string]any{"type": "object", "additionalProperties": false, "properties": offsets, "required": []string{"selected_text", "start", "end"}}}}
			}
			branches = append(branches, map[string]any{"type": "object", "additionalProperties": false, "required": []string{"instruction", "type", "selection_ranges"}, "properties": map[string]any{"instruction": text, "type": map[string]any{"type": "string", "enum": []string{kind}}, "selection_ranges": map[string]any{"type": "array", "minItems": 1, "items": items}}})
		}
		return map[string]any{"oneOf": branches}
	}

	if t == reflect.TypeOf(workflow.DocumentConvertSnapshot{}) {
		return map[string]any{"oneOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "object", "additionalProperties": true}}, "description": "Inline Markdown text or Writer IR object; never a file locator."}
	}
	if t == reflect.TypeOf(workflow.DocumentCrossReferenceSelection{}) {
		branches := []any{}
		for _, representation := range []string{"markdown", "ir"} {
			fields := map[string]any{"type": map[string]any{"type": "string", "enum": []string{representation}}, "selected_text": map[string]any{"type": "string", "minLength": 1}}
			required := []string{"type", "selected_text"}
			if representation == "ir" {
				fields["node_id"] = map[string]any{"type": "string", "minLength": 1}
				required = append(required, "node_id")
			}
			branches = append(branches, map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": fields})
		}
		return map[string]any{"oneOf": branches, "discriminator": map[string]any{"propertyName": "type"}}
	}
	if t == reflect.TypeOf(workflow.DocumentRewriteSelection{}) {
		branches := []any{}
		for _, variant := range []struct{ kind, field string }{{"markdown", "selected_text"}, {"ir", "node_id"}} {
			branches = append(branches, map[string]any{"type": "object", "additionalProperties": false, "required": []string{"type", variant.field}, "properties": map[string]any{
				"type": map[string]any{"type": "string", "enum": []string{variant.kind}}, variant.field: map[string]any{"type": "string", "minLength": 1},
			}})
		}
		return map[string]any{"oneOf": branches, "discriminator": map[string]any{"propertyName": "type"}}
	}

	if t.PkgPath() == "time" && t.Name() == "Time" {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	if t.PkgPath() == "encoding/json" && t.Name() == "RawMessage" {
		return map[string]any{}
	}
	return nil
}

func jsonFieldName(field reflect.StructField) (name string, omitEmpty bool, skip bool) {
	jsonTag := field.Tag.Get("json")
	if jsonTag == "-" {
		return "", false, true
	}
	if jsonTag == "" {
		return lowerCamel(field.Name), false, false
	}
	parts := strings.Split(jsonTag, ",")
	name = strings.TrimSpace(parts[0])
	if name == "" {
		name = lowerCamel(field.Name)
	}
	for _, part := range parts[1:] {
		if strings.TrimSpace(part) == "omitempty" {
			omitEmpty = true
		}
	}
	return name, omitEmpty, false
}

func lowerCamel(v string) string {
	if v == "" {
		return v
	}
	return strings.ToLower(v[:1]) + v[1:]
}

func isOptionalField(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		return true
	}
	switch t.Kind() {
	case reflect.Map, reflect.Slice, reflect.Interface:
		return true
	default:
		return false
	}
}

func isPrimitiveKind(kind reflect.Kind) bool {
	switch kind {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

func schemaNameForType(t reflect.Type) string {
	// Keep the public document Artifact schema stable when exposing executor outputs.
	if t.PkgPath() == "lazymind/core/workflow/executor" && t.Name() == "Artifact" {
		return "WorkflowExecutionArtifact"
	}
	if name := t.Name(); name != "" {
		return name
	}
	return strings.ReplaceAll(t.String(), ".", "_")
}

func sortedStatusCodes(responses map[int]openAPIResponse) []int {
	codes := make([]int, 0, len(responses))
	for code := range responses {
		codes = append(codes, code)
	}
	sort.Ints(codes)
	return codes
}

func httpStatusText(code int) string {
	switch code {
	case 200:
		return "OK"
	case 201:
		return "Created"
	case 204:
		return "No Content"
	case 400:
		return "Bad Request"
	case 401:
		return "Unauthorized"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 500:
		return "Internal Server Error"
	default:
		return "Response"
	}
}

type datasetPathParams struct {
	Dataset string `path:"dataset"`
}

type documentPathParams struct {
	Dataset  string `path:"dataset"`
	Document string `path:"document"`
}

type databaseConnectionPathParams struct {
	Connection string `path:"connection"`
}

type deleteDatabaseConnectionOpenAPIResponse struct {
	Deleted bool `json:"deleted"`
}

type taskPathParams struct {
	Dataset string `path:"dataset"`
	Task    string `path:"task"`
}

type uploadPathParams struct {
	Dataset  string `path:"dataset"`
	UploadID string `path:"upload_id"`
}

type exportConversationFilePathParams struct {
	FileID string `path:"file_id"`
}

type conversationPathParams struct {
	Name string `path:"name"`
}

type toolConfigurationQueryParams struct {
	HistoryID string `query:"history_id" desc:"Optional history whose configuration cards should be returned."`
}

type conversationModelPathParams struct {
	ConversationID string `path:"conversation_id"`
}

type chatModelsQueryParams struct {
	ConversationID string `query:"conversation_id" desc:"Optional owned conversation whose saved model selection should be restored."`
}

type chatModelSelectionOpenAPI struct {
	LogoDataURL  string `json:"logo_data_url,omitempty" desc:"Optional normalized PNG logo inherited from the selected supplier, including a shared model."`
	Mode         string `json:"mode" enum:"fixed,auto"`
	ModelID      string `json:"model_id,omitempty"`
	ProviderID   string `json:"provider_id,omitempty"`
	ProviderName string `json:"provider_name,omitempty"`
	GroupID      string `json:"group_id,omitempty"`
	GroupName    string `json:"group_name,omitempty"`
	ModelName    string `json:"model_name,omitempty"`
	Source       string `json:"source,omitempty" enum:"own,shared,cloud"`
	Version      int64  `json:"version"`
	Availability string `json:"availability" enum:"available,unavailable"`
}

type chatModelListOpenAPIItem struct {
	ID           string   `json:"id"`
	LogoDataURL  string   `json:"logo_data_url,omitempty" desc:"Optional normalized PNG supplier logo data URL. Display metadata only."`
	Name         string   `json:"name"`
	GroupID      string   `json:"group_id"`
	GroupName    string   `json:"group_name"`
	Source       string   `json:"source" enum:"own,shared,cloud"`
	Capabilities []string `json:"capabilities"`
	Badges       []string `json:"badges"`
	Availability string   `json:"availability" enum:"available,degraded,unavailable"`
	Lifecycle    string   `json:"lifecycle" enum:"active,deprecated,retired"`
	Current      bool     `json:"current"`
	Default      bool     `json:"default"`
	Shared       bool     `json:"shared"`
}

type chatModelProviderOpenAPIItem struct {
	LogoDataURL string                     `json:"logo_data_url,omitempty"`
	ID          string                     `json:"id"`
	Name        string                     `json:"name"`
	IsCustom    bool                       `json:"is_custom"`
	Source      string                     `json:"source" enum:"own,shared,cloud"`
	Models      []chatModelListOpenAPIItem `json:"models"`
}

type chatModelsOpenAPIResponse struct {
	Selection           chatModelSelectionOpenAPI      `json:"selection"`
	DefaultSelection    chatModelSelectionOpenAPI      `json:"default_selection"`
	Providers           []chatModelProviderOpenAPIItem `json:"providers"`
	SwitchAllowed       bool                           `json:"switch_allowed"`
	SwitchBlockedReason string                         `json:"switch_blocked_reason,omitempty" enum:"generating,workflow_running,background_task_running"`
	AutoAvailable       bool                           `json:"auto_available"`
}

type patchConversationModelOpenAPIRequest struct {
	Mode            string `json:"mode" enum:"fixed,auto"`
	ModelID         string `json:"model_id,omitempty" desc:"Required only when mode is fixed."`
	Source          string `json:"source,omitempty" enum:"own,shared,cloud" desc:"Fixed selection source; omitted by legacy clients for local models."`
	ExpectedVersion int64  `json:"expected_version"`
}

type patchConversationModelOpenAPIResponse struct {
	Selection chatModelSelectionOpenAPI `json:"selection"`
}

type sidechatParentPathParams struct {
	ParentID string `path:"parent_id"`
}

type sidechatChildPathParams struct {
	ChildID string `path:"child_id"`
}

type createSidechatOpenAPIRequest struct {
	SourceHistoryID string `json:"source_history_id,omitempty"`
	SourceSeq       *int   `json:"source_seq,omitempty"`
	SelectedText    string `json:"selected_text,omitempty"`
	ThinkingDepth   string `json:"thinking_depth,omitempty" enum:"low,medium,high,max"`
}

type updateSidechatSourceOpenAPIRequest struct {
	SourceHistoryID string `json:"source_history_id,omitempty"`
	SourceSeq       *int   `json:"source_seq,omitempty"`
	SelectedText    string `json:"selected_text,omitempty"`
}

type sidechatPublicSourceContextOpenAPI struct {
	Messages []map[string]any `json:"messages,omitempty"`
}

type sidechatConversationOpenAPI struct {
	ID                   string                              `json:"id"`
	ConversationID       string                              `json:"conversation_id"`
	DisplayName          string                              `json:"display_name"`
	ParentConversationID *string                             `json:"parent_conversation_id,omitempty"`
	RelationType         string                              `json:"relation_type" enum:"sidechat,fork"`
	SourceHistoryID      *string                             `json:"source_history_id,omitempty"`
	SourceSeq            *int                                `json:"source_seq,omitempty"`
	SelectedText         string                              `json:"selected_text,omitempty"`
	SourceContext        *sidechatPublicSourceContextOpenAPI `json:"source_context,omitempty"`
	ParentDisplayName    string                              `json:"parent_display_name,omitempty"`
	SearchConfig         map[string]any                      `json:"search_config,omitempty"`
	ChatModelMode        *string                             `json:"chat_model_mode,omitempty" enum:"fixed,auto"`
	ChatModelID          *string                             `json:"chat_model_id,omitempty"`
	ChatModelSource      *string                             `json:"chat_model_source,omitempty" enum:"own,shared,cloud"`
	ChatModelVersion     int64                               `json:"chat_model_version"`
	ThinkingDepth        string                              `json:"thinking_depth,omitempty" enum:"low,medium,high,max"`
	IsEphemeral          bool                                `json:"is_ephemeral"`
}

type sidechatConversationOpenAPIResponse struct {
	Conversation sidechatConversationOpenAPI `json:"conversation"`
}

type conversationSearchConfigOpenAPIRequest struct {
	DatasetIDs []string `json:"dataset_ids,omitempty" desc:"Optional. Replace knowledge bases; omit to preserve the current selection."`
	Creators   []string `json:"creators,omitempty" desc:"Optional. Replace document creator filters; omit to preserve them."`
	Tags       []string `json:"tags,omitempty" desc:"Optional. Replace document tag filters; omit to preserve them."`
}

type conversationSearchConfigOpenAPIResponse struct {
	ConversationID string         `json:"conversation_id"`
	SearchConfig   map[string]any `json:"search_config"`
}

type toolPathParams struct {
	ToolName string `path:"tool_name"`
}

type toolListQueryParams struct {
	Keyword  string `query:"keyword"`
	Page     int32  `query:"page"`
	PageSize int32  `query:"page_size"`
}

type localizedCatalogHeaders struct {
	AcceptLanguage string `header:"Accept-Language" desc:"Optional UI locale. zh and zh-* use zh-CN; en and en-* use en-US. Missing or unsupported values default to zh-CN."`
}

type mcpServerListQueryParams struct {
	Keyword  string `query:"keyword"`
	Page     int32  `query:"page"`
	PageSize int32  `query:"page_size"`
}

type mcpServerPathParams struct {
	ID string `path:"id"`
}

type mcpDeleteServerOpenAPIResponse struct {
	ID string `json:"id"`
}

type toolMethodOpenAPIResponse struct {
	Name    string `json:"name"`
	Summary string `json:"summary,omitempty"`
}

type toolGroupOpenAPIResponse struct {
	Name        string                      `json:"name"`
	Label       string                      `json:"label,omitempty"`
	Description string                      `json:"description,omitempty"`
	Methods     []toolMethodOpenAPIResponse `json:"methods,omitempty"`
	CanDisable  bool                        `json:"can_disable"`
	Active      bool                        `json:"active"`
	Disabled    bool                        `json:"disabled"`
}

type toolListOpenAPIResponse struct {
	ToolGroups []toolGroupOpenAPIResponse `json:"tool_groups"`
	Page       int32                      `json:"page"`
	PageSize   int32                      `json:"page_size"`
	Total      int32                      `json:"total"`
}

type toolStateOpenAPIResponse struct {
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}

type promptPathParams struct {
	Name string `path:"name"`
}

type promptListQueryParams struct {
	PageSize  int32  `query:"page_size"`
	PageToken string `query:"page_token"`
	Keyword   string `query:"keyword"`
	Category  string `query:"category"`
	Scope     string `query:"scope"`
	Sort      string `query:"sort"`
	Locale    string `query:"locale"`
}

type showcaseCasePathParams struct {
	CaseID string `path:"case_id"`
}

type showcaseListQueryParams struct {
	Keyword  string `query:"keyword"`
	Category string `query:"category"`
}

type promptGetQueryParams struct {
	Locale string `query:"locale"`
}

type promptCategoryOpenAPIResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type promptCategoryListOpenAPIResponse struct {
	Categories []promptCategoryOpenAPIResponse `json:"categories"`
}

type promptCategoryCreateOpenAPIRequest struct {
	Name string `json:"name"`
}

type promptCreateOpenAPIRequest struct {
	DisplayName string `json:"display_name"`
	Content     string `json:"content"`
	Category    string `json:"category"`
}

type promptPatchOpenAPIRequest struct {
	DisplayName string `json:"display_name"`
	Content     string `json:"content"`
	Category    string `json:"category"`
}

type promptPolishOpenAPIRequest struct {
	Content      string `json:"content"`
	UserInstruct string `json:"user_instruct"`
}

type promptPolishOpenAPIResponse struct {
	Content string `json:"content"`
}

type promptItemOpenAPIResponse struct {
	Name        string `json:"name"`
	ID          string `json:"id"`
	Content     string `json:"content"`
	DisplayName string `json:"display_name"`
	Category    string `json:"category"`
	Source      string `json:"source"`
	IsFavorite  bool   `json:"is_favorite"`
	UsageCount  int64  `json:"usage_count"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

type promptFacetOpenAPIResponse struct {
	Scopes        map[string]int64 `json:"scopes"`
	Categories    map[string]int64 `json:"categories"`
	CategoryTotal int64            `json:"category_total"`
}

type promptListOpenAPIResponse struct {
	Prompts          []promptItemOpenAPIResponse     `json:"prompts"`
	CustomCategories []promptCategoryOpenAPIResponse `json:"custom_categories"`
	NextPageToken    string                          `json:"next_page_token"`
	Total            int64                           `json:"total"`
	Facets           promptFacetOpenAPIResponse      `json:"facets"`
}

type promptStateOpenAPIResponse struct {
	ID         string `json:"id"`
	IsFavorite bool   `json:"is_favorite"`
	UsageCount int64  `json:"usage_count"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

type agentThreadPathParams struct {
	ThreadID string `path:"thread_id"`
}

type agentThreadGatePathParams struct {
	ThreadID string `path:"thread_id"`
	Step     string `path:"step"`
	Version  int32  `path:"version"`
}

type agentThreadGateVersionPathParams struct {
	ThreadID string `path:"thread_id"`
	Version  int32  `path:"version"`
}

type agentThreadTracePathParams struct {
	ThreadID string `path:"thread_id"`
	TraceID  string `path:"trace_id"`
}

type agentThreadTraceCompareQueryParams struct {
	A string `query:"a" required:"true"`
	B string `query:"b" required:"true"`
}

type agentThreadABTestCaseDetailsQueryParams struct {
	PageSize  int32  `query:"page_size"`
	PageToken string `query:"page_token"`
	Keyword   string `query:"keyword"`
	Outcome   string `query:"outcome"`
}

type agentThreadEventsQueryParams struct {
	StepID string `query:"step_id"`
}

type agentThreadEventTraceQueryParams struct {
	StepID string `query:"step_id" required:"true"`
}

type agentThreadListQueryParams struct {
	PageSize  int32  `query:"page_size"`
	PageToken string `query:"page_token"`
}

type agentCandidateListQueryParams struct {
	ThreadID  string `query:"thread_id" required:"true"`
	Status    string `query:"status"`
	PageSize  int32  `query:"page_size"`
	PageToken string `query:"page_token"`
}

type agentCandidatePathParams struct {
	CandidateID string `path:"candidate_id:.*"`
}

type agentRouterAlgorithmPathParams struct {
	AlgorithmID string `path:"algorithm_id"`
}

type agentRouterQueryParams struct {
	RouterAdminURL string `query:"router_admin_url" desc:"Optional Router admin origin override."`
	RouterChatURL  string `query:"router_chat_url" desc:"Optional Router chat stream URL override."`
}

type agentRouterTrafficQueryParams struct {
	StartTime   string `query:"start_time" required:"true" desc:"Inclusive UTC RFC3339 start time."`
	EndTime     string `query:"end_time" required:"true" desc:"Exclusive UTC RFC3339 end time."`
	Granularity string `query:"granularity" required:"true" enum:"hour,day"`
}

type agentRouterAlgorithmQueryParams struct {
	ThreadID       string `query:"thread_id" desc:"Filter by owning Evo thread."`
	AlgorithmID    string `query:"algorithm_id" desc:"Filter by exact algorithm id."`
	Status         string `query:"status" enum:"all,starting,active,disabled,missing" desc:"Filter by live Router status; defaults to all."`
	RouterAdminURL string `query:"router_admin_url" desc:"Optional Router admin origin override."`
	RouterChatURL  string `query:"router_chat_url" desc:"Optional Router chat stream URL override."`
}

type agentRouterOwnerInput struct {
	ThreadID     string `json:"thread_id" required:"true" desc:"Owning Evo thread id."`
	CandidateRef string `json:"candidate_ref,omitempty" desc:"Candidate artifact reference used for audit."`
}

type agentRouterActionRequest struct {
	Action           string  `json:"action" required:"true" enum:"healthcheck,start,restart,stop"`
	WaitReadySeconds float64 `json:"wait_ready_seconds,omitempty" desc:"Start or restart readiness timeout in seconds; default 180, maximum 900."`
}

type agentRouterABStrategyRequest struct {
	Weights        map[string]int         `json:"weights,omitempty" nullable:"true" desc:"Algorithm weights. Omit or set null to clear the strategy and return to default routing."`
	Reason         string                 `json:"reason,omitempty" desc:"Audit reason for the strategy change."`
	Owner          *agentRouterOwnerInput `json:"owner,omitempty" desc:"Optional Evo owner recorded in the AB audit."`
	RouterAdminURL string                 `json:"router_admin_url,omitempty" desc:"Optional Router admin origin override."`
	RouterChatURL  string                 `json:"router_chat_url,omitempty" desc:"Optional Router chat stream URL override."`
}

type agentRouterInstance struct {
	Host       string `json:"host"`
	Port       int32  `json:"port"`
	Status     string `json:"status"`
	Failures   int32  `json:"failures"`
	InstanceID string `json:"instance_id"`
}

type agentRouterHealth struct {
	Status           string                `json:"status" enum:"passed,failed,stopped"`
	AlgorithmStatus  string                `json:"algorithm_status,omitempty" enum:"starting,active,disabled,missing"`
	HealthyInstances int32                 `json:"healthy_instances"`
	Instances        []agentRouterInstance `json:"instances" required:"true"`
}

type agentRouterStrategyView struct {
	Active  bool           `json:"active"`
	ID      *int64         `json:"id" required:"true" nullable:"true" desc:"Router strategy id; null when inactive."`
	Weights map[string]int `json:"weights" required:"true" desc:"Effective routing weights; {default: 100} when AB routing is inactive."`
}

type agentRouterStatusCounts struct {
	EvoOwned int32 `json:"evo_owned"`
	Active   int32 `json:"active"`
	Healthy  int32 `json:"healthy"`
}

type agentRouterStatusResponse struct {
	Status         string                  `json:"status" enum:"ok"`
	RouterAdminURL string                  `json:"router_admin_url"`
	Algorithms     agentRouterStatusCounts `json:"algorithms"`
	ABStrategy     agentRouterStrategyView `json:"ab_strategy"`
}

type agentRouterAlgorithm struct {
	AlgorithmID      string  `json:"algorithm_id"`
	Name             string  `json:"name"`
	Status           string  `json:"status" enum:"starting,active,disabled,missing"`
	HealthyInstances int32   `json:"healthy_instances"`
	InstanceCount    int32   `json:"instance_count"`
	ThreadID         *string `json:"thread_id" required:"true" nullable:"true"`
	CreatedAt        *string `json:"created_at" required:"true" nullable:"true"`
}

type agentRouterAlgorithmListResponse struct {
	Items []agentRouterAlgorithm `json:"items" required:"true"`
}

type agentRouterActionResponse struct {
	Status      string            `json:"status" enum:"passed,failed,stopped"`
	AlgorithmID string            `json:"algorithm_id"`
	Action      string            `json:"action" enum:"healthcheck,start,restart,stop"`
	Healthcheck agentRouterHealth `json:"healthcheck"`
}

type agentRouterDeleteResponse struct {
	Status               string   `json:"status" enum:"deleted"`
	AlgorithmID          string   `json:"algorithm_id"`
	RouterStatus         string   `json:"router_status" enum:"missing,disabled"`
	RouterRecordRetained bool     `json:"router_record_retained"`
	LedgerDeleted        bool     `json:"ledger_deleted"`
	ArtifactsDeleted     int32    `json:"artifacts_deleted"`
	Workspace            string   `json:"workspace" enum:"deleted,missing,retained_external,retained_shared"`
	RetainedHistory      []string `json:"retained_history" required:"true"`
}

type agentRouterABAudit struct {
	ThreadID     string `json:"thread_id,omitempty"`
	CandidateRef string `json:"candidate_ref,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

type agentRouterMutationResponse struct {
	ID         *int64         `json:"id,omitempty"`
	Status     string         `json:"status,omitempty" enum:"cleared"`
	Weights    map[string]int `json:"weights,omitempty"`
	IsActive   *bool          `json:"is_active,omitempty"`
	Normalized *bool          `json:"normalized,omitempty"`
}

type agentRouterABStrategyResponse struct {
	Active         bool                         `json:"active"`
	ID             *int64                       `json:"id" required:"true" nullable:"true" desc:"Router strategy id; null when inactive."`
	Weights        map[string]int               `json:"weights" required:"true"`
	UpdatedBy      agentRouterABAudit           `json:"updated_by"`
	RouterResponse *agentRouterMutationResponse `json:"router_response,omitempty" desc:"Present after PUT; contains the Router mutation result."`
}

type agentRouterErrorDetail struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type agentRouterErrorResponse struct {
	Detail agentRouterErrorDetail `json:"detail"`
}

type agentThreadOpenAPIResponse struct {
	RuntimeStatus  string         `json:"runtime_status,omitempty"`
	CleanupPending bool           `json:"cleanup_pending,omitempty"`
	StatusSource   string         `json:"status_source" enum:"live,cached"`
	ObservedAt     *string        `json:"observed_at,omitempty"`
	ThreadID       string         `json:"thread_id"`
	CurrentTaskID  string         `json:"current_task_id,omitempty"`
	Status         string         `json:"status"`
	ThreadPayload  map[string]any `json:"thread_payload,omitempty"`
	CreatedAt      string         `json:"created_at"`
	UpdatedAt      string         `json:"updated_at"`
}

type agentThreadListOpenAPIResponse struct {
	CurrentThreadID string                       `json:"current_thread_id,omitempty"`
	Threads         []agentThreadOpenAPIResponse `json:"threads"`
	TotalSize       int64                        `json:"total_size"`
	NextPageToken   string                       `json:"next_page_token"`
}

type skillPathParams struct {
	SkillID string `path:"skill_id"`
}

type datasetQueryParams struct {
	PageToken string   `query:"page_token"`
	PageSize  int32    `query:"page_size"`
	OrderBy   string   `query:"order_by" enum:"latest_updated,most_used,recent_used" desc:"Sort datasets by latest_updated (default), most_used (per current user usage), or recent_used (latest of last used and content update)."`
	Keyword   string   `query:"keyword"`
	Tags      []string `query:"tags"`
	Source    string   `query:"source" enum:"manual,cloud,official_installed" desc:"Filter datasets by creation source: manual (local upload), cloud (cloud document sync) or official_installed (installed from the knowledge plaza)."`
	Scene     string   `query:"scene" desc:"Filter datasets by knowledge scene, for example academic_papers."`
}

type createDatasetQueryParams struct {
	DatasetID string `query:"dataset_id"`
}

type listDocumentsQueryParams struct {
	PageToken string `query:"page_token"`
	PageSize  int32  `query:"page_size"`
}

type listWordGroupsQueryParams struct {
	PageToken string `query:"page_token"`
	PageSize  int32  `query:"page_size"`
}

type listUserModelProvidersQueryParams struct {
	Category        string `query:"category"`
	ExcludeCategory string `query:"exclude_category"`
	Keyword         string `query:"keyword"`
}

type checkModelProviderOpenAPIRequest struct {
	ProviderName string  `json:"provider_name,omitempty"`
	BaseURL      string  `json:"base_url,omitempty"`
	APIKey       *string `json:"api_key,omitempty" desc:"Omit to check the supplier's enabled key. An explicit empty string tests a keyless connection."`
	Model        string  `json:"model,omitempty"`
	DryRun       bool    `json:"dry_run,omitempty"`
}

type modelProviderGroupPathParams struct {
	ModelProviderID string `path:"model_provider_id"`
}

type modelProviderGroupByIDPathParams struct {
	ModelProviderID string `path:"model_provider_id"`
	GroupID         string `path:"group_id"`
}

type modelProviderSavedKeyPathParams struct {
	ModelProviderID string `path:"model_provider_id"`
	GroupID         string `path:"group_id"`
	KeyID           string `path:"key_id"`
}

type providerRequestProtocolOpenAPIItem struct {
	Protocol          string `json:"protocol" enum:"openai,anthropic,gemini,openai-responses"`
	Name              string `json:"name"`
	BaseURL           string `json:"base_url"`
	DefaultBaseURL    string `json:"default_base_url"`
	Supported         bool   `json:"supported" desc:"Whether this protocol can be configured: declared for the built-in service (or user-configurable custom service) and supported by the current runtime."`
	ProviderSupported *bool  `json:"provider_supported,omitempty" desc:"Official protocol declaration for this built-in service. False means undeclared, not proven vendor rejection. Omitted for custom suppliers."`
	RuntimeSupported  bool   `json:"runtime_supported" desc:"Whether the current runtime adapter implements this protocol for this service, independently of the official declaration."`
}

type providerRequestConfigOpenAPIResponse struct {
	AdvancedUnavailable bool                                     `json:"advanced_unavailable,omitempty" desc:"Legacy encrypted options could not be read. Preserve them unless the user explicitly chooses to replace or clear them."`
	Advanced            *credentialvault.ProviderRequestAdvanced `json:"advanced,omitempty" desc:"Custom headers, query parameters and extra JSON body, stored locally as plaintext JSON. Omit on updates to preserve; an empty object clears. Authentication, model/input and streaming fields are managed by LazyMind."`
	DefaultProtocol     string                                   `json:"default_protocol" enum:"openai,openai-responses,anthropic"`
	Protocols           []providerRequestProtocolOpenAPIItem     `json:"protocols"`
}

type updateProviderRequestConfigOpenAPIRequest struct {
	Advanced        *credentialvault.ProviderRequestAdvanced `json:"advanced,omitempty" desc:"Custom headers, query parameters and extra JSON body, stored locally as plaintext JSON. Omit on updates to preserve; an empty object clears. Authentication, model/input and streaming fields are managed by LazyMind."`
	DefaultProtocol string                                   `json:"default_protocol" enum:"openai,openai-responses,anthropic"`
	Endpoints       map[string]string                        `json:"endpoints,omitempty" desc:"Optional API-root overrides keyed by openai, openai-responses or anthropic. Empty resets that protocol to its default root. Unsupported protocol keys are rejected."`
}

type replaceModelProviderKeyOpenAPIRequest struct {
	APIKey string `json:"api_key"`
}

type replaceModelProviderKeyOpenAPIResponse struct {
	KeyID   string `json:"key_id"`
	Enabled bool   `json:"enabled"`
}

type revealModelProviderKeyOpenAPIResponse struct {
	APIKey string `json:"api_key" desc:"The selected saved secret, returned only by an explicit owner-authorized action with Cache-Control: no-store."`
}

type createCustomModelProviderOpenAPIRequest struct {
	LogoDataURL      *string `json:"logo_data_url,omitempty" desc:"Optional PNG data URL, at most 128 by 128 pixels and 96 KiB decoded. Empty uses the default custom supplier icon."`
	Name             string  `json:"name"`
	SourceProviderID string  `json:"source_provider_id" desc:"An owned model provider whose technical protocol is used for this custom supplier."`
	BaseURL          string  `json:"base_url"`
}

type createCustomModelProviderOpenAPIResponse struct {
	LogoDataURL string `json:"logo_data_url,omitempty"`
	ID          string `json:"id"`
	GroupID     string `json:"group_id" desc:"Private credential/model storage ID retained for API compatibility."`
}

type updateCustomModelProviderOpenAPIRequest struct {
	LogoDataURL *string `json:"logo_data_url,omitempty" desc:"Optional normalized PNG supplier logo. Omit to preserve; empty restores the default icon."`
	Name        *string `json:"name,omitempty" desc:"Optional custom supplier display name. Omit for a logo-only edit."`
}

type customModelProviderMutationOpenAPIResponse struct {
	LogoDataURL string `json:"logo_data_url,omitempty"`
	ID          string `json:"id"`
}

type deleteCustomModelProviderQueryParams struct {
	ConfirmIndexedDowngrade bool `query:"confirm_indexed_downgrade" desc:"Explicitly confirm knowledge-base index downgrade when deleting an embedding supplier."`
}

type deleteCustomModelProviderOpenAPIResponse struct {
	ID                       string `json:"id"`
	DowngradedKnowledgeBases int    `json:"downgraded_knowledge_bases"`
}

type updateModelProviderGroupOpenAPIRequest struct {
	Name    string `json:"name"`
	BaseURL string `json:"base_url,omitempty"`
	APIKey  string `json:"api_key,omitempty"`
	Verify  bool   `json:"verify" desc:"Legacy flag. Model suppliers save independently of network validation; use the check or model probe endpoint separately."`
}

type updateModelProviderEndpointOpenAPIRequest struct {
	BaseURL string `json:"base_url"`
}

type updateModelProviderEndpointOpenAPIResponse struct {
	ID      string `json:"id"`
	BaseURL string `json:"base_url"`
}

type setActiveModelProviderKeyOpenAPIRequest struct {
	GroupID string `json:"group_id" desc:"Connection containing the saved key; empty with key_id disables the supplier's active key."`
	KeyID   string `json:"key_id" desc:"Opaque saved key ID. At most one key can be enabled across all connections to a supplier."`
}

type setActiveModelProviderKeyOpenAPIResponse struct {
	GroupID string `json:"group_id"`
	KeyID   string `json:"key_id"`
}

type createModelProviderGroupOpenAPIRequest struct {
	Name    string `json:"name"`
	BaseURL string `json:"base_url,omitempty"`
	APIKey  string `json:"api_key,omitempty"`
	Verify  bool   `json:"verify" desc:"Legacy flag. Model suppliers save independently of network validation; use the check or model probe endpoint separately."`
}

type createModelProviderGroupOpenAPIResponse struct {
	ID                  string                                `json:"id"`
	UserModelProviderID string                                `json:"user_model_provider_id"`
	Name                string                                `json:"name"`
	BaseURL             string                                `json:"base_url"`
	IsVerified          bool                                  `json:"is_verified"`
	Check               *modelprovider.CheckModelProviderData `json:"check,omitempty"`
}

type deleteModelProviderGroupOpenAPIResponse struct {
	ID string `json:"id"`
}

type listRemoteGroupModelsOpenAPIItem struct {
	FeatureSupport *modelsettings.FeatureFlags `json:"feature_support,omitempty" desc:"Explicit provider/catalog capability evidence; absent means unknown."`
	ModelSettings  *modelsettings.Settings     `json:"model_settings,omitempty" desc:"Existing saved declarations and enabled overrides, preserved during discovery."`
	ID             string                      `json:"id"`
	Name           string                      `json:"name"`
	ModelType      string                      `json:"model_type"`
	Input          []string                    `json:"input"`
	Output         []string                    `json:"output"`
	SubTypes       []string                    `json:"sub_types,omitempty" desc:"Provider discovery classifications, retained as a set. A blank model_type with nonempty sub_types is intentionally unresolved, not an invitation to guess from a catalog."`
	MaxInputTokens *string                     `json:"max_input_tokens,omitempty"`
	Added          bool                        `json:"added"`
}

type listRemoteGroupModelsOpenAPIResponse struct {
	URL    string                             `json:"url"`
	Models []listRemoteGroupModelsOpenAPIItem `json:"models"`
}

type addModelProviderGroupModelOpenAPIRequest struct {
	ModelSettings   *modelsettings.Settings `json:"model_settings,omitempty" desc:"Per-model support declarations, enabled feature overrides and text embedding options. Missing feature flags remain unknown. Omit on updates to preserve, or pass an empty object to clear explicit settings."`
	Vision          bool                    `json:"vision,omitempty" desc:"Whether this LLM accepts image input"`
	Name            string                  `json:"name"`
	ModelType       string                  `json:"model_type" desc:"Supported technical model type, or an empty string to save an unclassified model. Unclassified models require a supported type before runtime use."`
	MaxInputTokens  *string                 `json:"max_input_tokens,omitempty" desc:"Optional context window. Explicit discovered values are preserved for unclassified models. When omitted for LLM/VLM models, resolves from config/model_context_windows.yaml with a 128K fallback; unclassified models have no inferred default."`
	InputTokenLimit *string                 `json:"input_token_limit,omitempty" desc:"Optional maximum input tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
	MaxOutputTokens *string                 `json:"max_output_tokens,omitempty" desc:"Optional maximum generated output tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
}

type addModelProviderGroupModelOpenAPIResponse struct {
	ModelSettings            *modelsettings.Settings `json:"model_settings,omitempty" desc:"Per-model support declarations, enabled feature overrides and text embedding options. Missing feature flags remain unknown. Omit on updates to preserve, or pass an empty object to clear explicit settings."`
	Vision                   bool                    `json:"vision" desc:"Whether this LLM accepts image input"`
	ID                       string                  `json:"id"`
	UserModelProviderID      string                  `json:"user_model_provider_id"`
	UserModelProviderGroupID string                  `json:"user_model_provider_group_id"`
	Name                     string                  `json:"name"`
	ModelType                string                  `json:"model_type"`
	ProviderName             string                  `json:"provider_name"`
	GroupName                string                  `json:"group_name"`
	BaseURL                  string                  `json:"base_url"`
	IsDefault                bool                    `json:"is_default"`
	MaxInputTokens           *string                 `json:"max_input_tokens,omitempty" desc:"Stored context window, including an explicit discovered value on an unclassified model; for example 262144, 128K, or 1M" nullable:"true"`
	InputTokenLimit          *string                 `json:"input_token_limit,omitempty" desc:"Optional maximum input tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
	MaxOutputTokens          *string                 `json:"max_output_tokens,omitempty" desc:"Optional maximum generated output tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
}

type addModelProviderGroupModelsOpenAPIRequest struct {
	Models []addModelProviderGroupModelOpenAPIRequest `json:"models" desc:"One to 1000 models. Existing active names are returned without overwriting saved metadata; deleted models are restored with their original UUID."`
}

type addModelProviderGroupModelsOpenAPIFailure struct {
	Name    string `json:"name"`
	Message string `json:"message" desc:"Safe per-model validation failure."`
}

type addModelProviderGroupModelsOpenAPIResponse struct {
	Models        []addModelProviderGroupModelOpenAPIResponse `json:"models"`
	AddedCount    int                                         `json:"added_count"`
	ExistingCount int                                         `json:"existing_count"`
	TotalCount    int64                                       `json:"total_count" desc:"Total active saved models in this group after the batch, including models outside the request."`
	Failures      []addModelProviderGroupModelsOpenAPIFailure `json:"failures"`
}

type updateModelProviderGroupModelOpenAPIRequest struct {
	ModelSettings   *modelsettings.Settings `json:"model_settings,omitempty" desc:"Per-model support declarations, enabled feature overrides and text embedding options. Missing feature flags remain unknown. Omit on updates to preserve, or pass an empty object to clear explicit settings."`
	Name            *string                 `json:"name,omitempty" desc:"Optional API model identifier; 1 to 512 UTF-8 bytes. Preserves the local model UUID."`
	ModelType       *string                 `json:"model_type,omitempty" desc:"Optional technical model type, or empty to keep an unreferenced model unclassified. Non-empty types must be compatible with the supplier runtime protocol and existing references."`
	Vision          *bool                   `json:"vision,omitempty" desc:"Optional image-input support for chat models."`
	MaxInputTokens  *string                 `json:"max_input_tokens,omitempty" desc:"Optional stored context window for LLM/VLM or unclassified models, for example 262144, 128K, or 1M. Empty clears an unclassified model's value; omitted fields remain unchanged."`
	InputTokenLimit *string                 `json:"input_token_limit,omitempty" desc:"Optional maximum input tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
	MaxOutputTokens *string                 `json:"max_output_tokens,omitempty" desc:"Optional maximum generated output tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
	Customize       bool                    `json:"customize,omitempty" desc:"Explicitly convert a changed catalog model to a user override. Required when editing catalog metadata; no-op requests do not convert it."`
	Enabled         *bool                   `json:"enabled,omitempty" desc:"Optional saved-model enablement. Disabled models keep their UUID and configuration and stay out of default selection."`
}

type listModelProviderGroupModelsOpenAPIItem struct {
	ModelSettings            *modelsettings.Settings `json:"model_settings,omitempty" desc:"Per-model support declarations, enabled feature overrides and text embedding options. Missing feature flags remain unknown. Omit on updates to preserve, or pass an empty object to clear explicit settings."`
	LogoDataURL              string                  `json:"logo_data_url,omitempty"`
	Vision                   bool                    `json:"vision" desc:"Whether this LLM accepts image input"`
	ID                       string                  `json:"id"`
	Source                   string                  `json:"source" enum:"own,cloud"`
	ProviderID               string                  `json:"provider_id"`
	ProviderGroupID          string                  `json:"provider_group_id,omitempty"`
	UserModelProviderID      string                  `json:"user_model_provider_id,omitempty"`
	UserModelProviderGroupID string                  `json:"user_model_provider_group_id,omitempty"`
	Name                     string                  `json:"name"`
	ModelType                string                  `json:"model_type"`
	ProviderName             string                  `json:"provider_name"`
	BrandKey                 string                  `json:"brand_key,omitempty"`
	ServiceKey               string                  `json:"service_key,omitempty"`
	IsCustom                 bool                    `json:"is_custom"`
	GroupName                string                  `json:"group_name,omitempty"`
	BaseURL                  string                  `json:"base_url,omitempty"`
	IsDefault                bool                    `json:"is_default"`
	IsEditable               bool                    `json:"is_editable" desc:"Whether this option supports image editing"`
	MaxInputTokens           *string                 `json:"max_input_tokens" desc:"Stored model context window, including explicit values on custom or unclassified models, for example 262144, 128K, or 1M; null when not configured or unsupported" nullable:"true"`
	InputTokenLimit          *string                 `json:"input_token_limit,omitempty" desc:"Optional maximum input tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
	MaxOutputTokens          *string                 `json:"max_output_tokens,omitempty" desc:"Optional maximum generated output tokens, independent of context window. Positive integer or K/M suffix; empty string restores automatic behavior." nullable:"true"`
	Availability             string                  `json:"availability" enum:"available,degraded,unavailable"`
	Enabled                  bool                    `json:"enabled" desc:"False when the saved model is disabled. Disabled models keep their configuration."`
	Lifecycle                string                  `json:"lifecycle" enum:"active,deprecated,retired"`
	ReadOnly                 bool                    `json:"read_only"`
	Capabilities             []string                `json:"capabilities"`
}

type listModelProviderGroupModelsOpenAPIResponse struct {
	Models []listModelProviderGroupModelsOpenAPIItem `json:"models"`
}

type listUserModelsByModelTypeQueryParams struct {
	ModelType string `query:"model_type"`
}

type selectedModelOpenAPIItem struct {
	ModelSettings            *modelsettings.Settings `json:"model_settings,omitempty"`
	LogoDataURL              string                  `json:"logo_data_url,omitempty"`
	ModelKey                 string                  `json:"model_key"`
	ModelType                string                  `json:"model_type,omitempty" desc:"Actual stored technical model type, independent of the default model role; omitted for cloud models without local metadata"`
	Vision                   *bool                   `json:"vision,omitempty" desc:"Actual configured vision support, including explicit false; omitted when unknown for cloud models"`
	ModelID                  string                  `json:"model_id"`
	Source                   string                  `json:"source" enum:"own,cloud"`
	ProviderID               string                  `json:"provider_id"`
	ProviderGroupID          string                  `json:"provider_group_id,omitempty"`
	UserModelProviderID      string                  `json:"user_model_provider_id,omitempty"`
	UserModelProviderGroupID string                  `json:"user_model_provider_group_id,omitempty"`
	Name                     string                  `json:"name"`
	ProviderName             string                  `json:"provider_name"`
	BrandKey                 string                  `json:"brand_key,omitempty"`
	ServiceKey               string                  `json:"service_key,omitempty"`
	IsCustom                 bool                    `json:"is_custom"`
	GroupName                string                  `json:"group_name,omitempty"`
	BaseURL                  string                  `json:"base_url,omitempty"`
	IsDefault                bool                    `json:"is_default" desc:"True when the selection was copied from catalog YAML"`
	IsEditable               bool                    `json:"is_editable" desc:"Whether the selected model supports image editing"`
	MaxInputTokens           *string                 `json:"max_input_tokens" desc:"Maximum selected catalog LLM, VLM, or embedding-model input context window, for example 512, 128K, or 1M; null for other, custom, or unknown models" nullable:"true"`
	Availability             string                  `json:"availability" enum:"available,degraded,unavailable"`
	UnavailableReason        string                  `json:"unavailable_reason,omitempty"`
	ReadOnly                 bool                    `json:"read_only"`
}

type listSelectedModelsOpenAPIResponse struct {
	Selections []selectedModelOpenAPIItem `json:"selections"`
}

type setSelectedModelOpenAPIItem struct {
	ModelKey string `json:"model_key"`
	ModelID  string `json:"model_id"`
	Source   string `json:"source,omitempty" enum:"own,cloud"`
}

type setSelectedModelsOpenAPIRequest struct {
	Selections []setSelectedModelOpenAPIItem `json:"selections"`
}

type modelProviderGroupModelPathParams struct {
	ModelProviderID string `path:"model_provider_id"`
	GroupID         string `path:"group_id"`
	ModelID         string `path:"model_id"`
}

type deleteModelProviderGroupModelOpenAPIResponse struct {
	ID string `json:"id"`
}

type verifiedProviderQueryParams struct {
	Category string `query:"category"`
}

type verifiedProviderGroupOpenAPIItem struct {
	GroupID             string `json:"group_id"`
	UserModelProviderID string `json:"user_model_provider_id"`
	ProviderName        string `json:"provider_name"`
	GroupName           string `json:"group_name"`
	BaseURL             string `json:"base_url"`
	Category            string `json:"category"`
}

type verifiedProviderOpenAPIResponse struct {
	Ready        bool   `json:"ready"`
	Source       string `json:"source,omitempty"`
	SharedByName string `json:"shared_by_name,omitempty"`
	SharedByID   string `json:"shared_by_id,omitempty"`
	ProviderName string `json:"provider_name,omitempty"`
	GroupName    string `json:"group_name,omitempty"`
}

type verifiedProviderGroupsOpenAPIResponse struct {
	Groups []verifiedProviderGroupOpenAPIItem `json:"groups"`
}

type setSelectedProviderOpenAPIRequest struct {
	Selections []setSelectedProviderOpenAPIItem `json:"selections"`
}

type setSelectedProviderOpenAPIItem struct {
	Category string `json:"category"`
	GroupID  string `json:"group_id"`
}

type selectedProviderOpenAPIItem struct {
	Category            string `json:"category"`
	GroupID             string `json:"group_id"`
	UserModelProviderID string `json:"user_model_provider_id"`
	ProviderName        string `json:"provider_name"`
	GroupName           string `json:"group_name"`
	BaseURL             string `json:"base_url"`
	Share               bool   `json:"share"`
}

type selectedProvidersOpenAPIResponse struct {
	Selections []selectedProviderOpenAPIItem `json:"selections"`
}

type setSharedProviderOpenAPIRequest struct {
	GroupID string `json:"group_id"`
	Share   bool   `json:"share"`
}

type userModelProviderOpenAPIItem struct {
	LogoDataURL            string                           `json:"logo_data_url,omitempty"`
	ID                     string                           `json:"id"`
	DefaultModelProviderID string                           `json:"default_model_provider_id"`
	Name                   string                           `json:"name"`
	IsCustom               bool                             `json:"is_custom"`
	ProtocolName           string                           `json:"protocol_name"`
	BrandKey               string                           `json:"brand_key,omitempty" desc:"Stable built-in navigation brand; absent for custom providers. Independent of the runtime protocol."`
	ServiceKey             string                           `json:"service_key,omitempty" desc:"Stable configurable service within the brand. Each service owns independent credentials and models."`
	Description            string                           `json:"description"`
	BaseURL                string                           `json:"base_url"`
	BaseURLPresets         []modelProviderBaseURLPresetItem `json:"base_url_presets,omitempty"`
	Category               string                           `json:"category"`
	IsConfigured           bool                             `json:"is_configured"`
	Capabilities           []string                         `json:"capabilities"`
	ModelTypes             []string                         `json:"model_types"`
}

type modelProviderBaseURLPresetItem struct {
	Key            string `json:"key"`
	Value          string `json:"value"`
	Label          string `json:"label,omitempty"`
	APIKeyRequired *bool  `json:"api_key_required,omitempty"`
}

type listUserModelProvidersOpenAPIResponse struct {
	Providers []userModelProviderOpenAPIItem `json:"providers"`
}

type modelProviderGroupKeyOpenAPIItem struct {
	ID      string `json:"id"`
	Masked  string `json:"masked"`
	Enabled bool   `json:"enabled"`
}

type listModelProviderGroupsOpenAPIItem struct {
	ID                  string                             `json:"id"`
	UserModelProviderID string                             `json:"user_model_provider_id"`
	Name                string                             `json:"name"`
	BaseURL             string                             `json:"base_url"`
	Keys                []modelProviderGroupKeyOpenAPIItem `json:"keys"`
	HasAPIKey           bool                               `json:"has_api_key"`
	ModelCount          int                                `json:"model_count" description:"Number of undeleted models owned by the current user in this supplier group; returned without loading model contents"`
	IsVerified          bool                               `json:"is_verified"`
	CredentialStatus    string                             `json:"credential_status,omitempty"`
}

type listModelProviderGroupsOpenAPIResponse struct {
	Groups []listModelProviderGroupsOpenAPIItem `json:"groups"`
}

type listTasksQueryParams struct {
	PageToken   string `query:"page_token"`
	PageSize    int32  `query:"page_size"`
	TaskState   string `query:"task_state"`
	TaskType    string `query:"task_type"`
	DocumentID  string `query:"document_id"`
	DocumentPID string `query:"document_pid"`
}

type resourceUpdateTaskPathParams struct {
	TaskID string `path:"task_id"`
}

type reviewResultPathParams struct {
	ReviewResultID string `path:"review_result_id"`
}

type resourceVersionPathParams struct {
	VersionID string `path:"version_id"`
}

type resourceUpdateTaskListQueryParams struct {
	Page         int32  `query:"page"`
	PageSize     int32  `query:"page_size"`
	Status       string `query:"status"`
	ResourceType string `query:"resource_type"`
	TaskType     string `query:"task_type"`
}

type skillReviewTaskListQueryParams struct {
	Page      int32  `query:"page"`
	PageSize  int32  `query:"page_size"`
	Status    string `query:"status"`
	RequestID string `query:"requestid"`
}

type skillReviewResultListQueryParams struct {
	Page         int32  `query:"page"`
	PageSize     int32  `query:"page_size"`
	ReviewStatus string `query:"review_status"`
	Type         string `query:"type"`
	SkillName    string `query:"skill_name"`
	RequestID    string `query:"requestid"`
}

type resourceVersionListQueryParams struct {
	Page         int32  `query:"page"`
	PageSize     int32  `query:"page_size"`
	ResourceType string `query:"resource_type"`
	ResourceID   string `query:"resource_id"`
}

type resourceUpdateTaskOpenAPIResponse struct {
	ID             string  `json:"id"`
	TaskType       string  `json:"task_type"`
	ResourceType   string  `json:"resource_type"`
	UserID         string  `json:"user_id"`
	ResourceID     string  `json:"resource_id"`
	TriggerType    string  `json:"trigger_type"`
	TriggerID      string  `json:"trigger_id"`
	Status         string  `json:"status"`
	ReviewResultID string  `json:"review_result_id,omitempty"`
	ResultID       string  `json:"result_id,omitempty"`
	ErrorCode      string  `json:"error_code,omitempty"`
	ErrorMessage   string  `json:"error_message,omitempty"`
	AttemptCount   int32   `json:"attempt_count"`
	NextRunAt      string  `json:"next_run_at"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	StartedAt      *string `json:"started_at,omitempty"`
	FinishedAt     *string `json:"finished_at,omitempty"`
}

type resourceUpdateTaskListOpenAPIResponse struct {
	Items    []resourceUpdateTaskOpenAPIResponse `json:"items"`
	Page     int32                               `json:"page"`
	PageSize int32                               `json:"page_size"`
	Total    int64                               `json:"total"`
}

type skillReviewResultOpenAPIResponse struct {
	ID             string                         `json:"id"`
	SkillName      string                         `json:"skill_name"`
	Type           string                         `json:"type"`
	ReviewStatus   string                         `json:"review_status"`
	UserID         string                         `json:"userid"`
	RequestID      string                         `json:"requestid"`
	SkillContent   string                         `json:"skill_content,omitempty"`
	CurrentContent string                         `json:"current_content,omitempty"`
	Diff           string                         `json:"diff,omitempty"`
	DiffEntryLines []diffEntryLineOpenAPIResponse `json:"diff_entry_lines,omitempty"`
	Summary        string                         `json:"summary"`
	Time           string                         `json:"time"`
}

type skillReviewResultListOpenAPIResponse struct {
	Items    []skillReviewResultOpenAPIResponse `json:"items"`
	Page     int32                              `json:"page"`
	PageSize int32                              `json:"page_size"`
	Total    int64                              `json:"total"`
}

type skillReviewSummaryOpenAPIResponse struct {
	QualifiedSessionCount int32                              `json:"qualified_session_count"`
	UserTurnCount         int32                              `json:"user_turn_count"`
	ToolCallCount         int32                              `json:"tool_call_count"`
	MinUserTurns          int32                              `json:"min_user_turns"`
	MinToolTurns          int32                              `json:"min_tool_turns"`
	QuantityThreshold     int32                              `json:"quantity_threshold"`
	WindowStart           string                             `json:"window_start"`
	WindowEnd             string                             `json:"window_end"`
	RunningTask           *resourceUpdateTaskOpenAPIResponse `json:"running_task,omitempty"`
	RunningRequestID      string                             `json:"running_requestid,omitempty"`
}

type skillReviewRunOpenAPIResponse struct {
	Task      resourceUpdateTaskOpenAPIResponse `json:"task"`
	Summary   skillReviewSummaryOpenAPIResponse `json:"summary"`
	RequestID string                            `json:"requestid"`
}

type skillReviewTaskStatusOpenAPIResponse struct {
	Task        resourceUpdateTaskOpenAPIResponse `json:"task"`
	RequestID   string                            `json:"requestid"`
	Status      string                            `json:"status"`
	RunStatus   string                            `json:"run_status,omitempty"`
	ResultCount int64                             `json:"result_count"`
}

type skillReviewTaskListOpenAPIResponse struct {
	Items    []skillReviewTaskStatusOpenAPIResponse `json:"items"`
	Page     int32                                  `json:"page"`
	PageSize int32                                  `json:"page_size"`
	Total    int64                                  `json:"total"`
}

type skillOrganizeOpenAPIRequest struct {
	Mode        string   `json:"mode,omitempty" enum:"light,deep" desc:"Organization level; defaults to light. Light changes descriptions and search metadata only. Deep also permits refactoring, merging and deduplication."`
	RequestID   string   `json:"requestid"`
	Skills      []string `json:"skills"`
	ArtifactDir string   `json:"artifact_dir,omitempty"`
}

type skillOrganizeOpenAPIResponse struct {
	Status    string `json:"status"`
	RequestID string `json:"requestid"`
	TaskID    string `json:"taskid"`
}

type skillOrganizeApprovalItemOpenAPIResponse struct {
	ID              string   `json:"id"`
	Type            string   `json:"type"`
	Status          string   `json:"status"`
	SourceKeys      []string `json:"source_keys"`
	TargetSourceKey string   `json:"target_source_key"`
	TargetName      string   `json:"target_name"`
	SourceSkillIDs  []string `json:"source_skill_ids"`
	TargetSkillID   string   `json:"target_skill_id"`
	DeleteKeys      []string `json:"delete_keys"`
	DependsOn       []string `json:"depends_on"`
	Content         string   `json:"content,omitempty"`
	Error           string   `json:"error,omitempty"`
}

type skillOrganizeApprovalTaskOpenAPIResponse struct {
	RequestID string                                     `json:"request_id"`
	Items     []skillOrganizeApprovalItemOpenAPIResponse `json:"items"`
	Error     string                                     `json:"error,omitempty"`
}

type skillOrganizeApprovalListOpenAPIResponse struct {
	Tasks []skillOrganizeApprovalTaskOpenAPIResponse `json:"tasks"`
}

type skillOrganizeApprovalResolveOpenAPIRequest struct {
	RequestID string   `json:"request_id"`
	ItemIDs   []string `json:"item_ids"`
	Action    string   `json:"action" enum:"accept,reject,revoke"`
}

type skillOrganizeApprovalResolveItemOpenAPIResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type skillOrganizeApprovalResolveOpenAPIResponse struct {
	Results []skillOrganizeApprovalResolveItemOpenAPIResponse `json:"results"`
}

type skillMaintenanceTaskOpenAPIResponse struct {
	ID        string `json:"id"`
	RequestID string `json:"request_id"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	StartedAt string `json:"started_at"`
}

type skillMaintenanceStatusOpenAPIResponse struct {
	HasActiveTask bool                                 `json:"has_active_task"`
	Task          *skillMaintenanceTaskOpenAPIResponse `json:"task,omitempty"`
	Message       string                               `json:"message,omitempty"`
}

type resourceVersionOpenAPIResponse struct {
	ID            string `json:"id"`
	ResourceType  string `json:"resource_type"`
	ResourceID    string `json:"resource_id"`
	UserID        string `json:"user_id"`
	ChangeSource  string `json:"change_source"`
	FromVersion   int64  `json:"from_version"`
	ToVersion     int64  `json:"to_version"`
	SourceRefType string `json:"source_ref_type"`
	SourceRefID   string `json:"source_ref_id"`
	BeforeContent string `json:"before_content"`
	AfterContent  string `json:"after_content"`
	Diff          string `json:"diff"`
	CreatedAt     string `json:"created_at"`
}

type resourceVersionListOpenAPIResponse struct {
	Items    []resourceVersionOpenAPIResponse `json:"items"`
	Page     int32                            `json:"page"`
	PageSize int32                            `json:"page_size"`
	Total    int64                            `json:"total"`
}

type latestVersionChangeOpenAPIResponse struct {
	ChangeSource  string `json:"change_source"`
	SourceRefType string `json:"source_ref_type"`
	SourceRefID   string `json:"source_ref_id"`
	ChangedAt     string `json:"changed_at"`
}

type skillGenerateOpenAPIRequest struct {
	UserInstruct string `json:"user_instruct"`
}

type skillGenerateOpenAPIResponse struct {
	DraftStatus        string `json:"draft_status"`
	DraftSourceVersion int64  `json:"draft_source_version"`
	DraftPath          string `json:"draft_path"`
	Outdated           bool   `json:"outdated"`
}

type skillDraftPreviewOpenAPIResponse struct {
	SkillID            string `json:"skill_id"`
	ReviewResultID     string `json:"review_result_id"`
	ReviewStatus       string `json:"review_status"`
	DraftStatus        string `json:"draft_status"`
	DraftSourceVersion int64  `json:"draft_source_version"`
	Diff               string `json:"diff"`
	Outdated           bool   `json:"outdated"`
}

type shareItemPathParams struct {
	ShareItemID string `path:"share_item_id"`
}

type skillListQueryParams struct {
	Keyword  string   `query:"keyword"`
	Category string   `query:"category"`
	Tags     []string `query:"tags"`
	Page     int32    `query:"page"`
	PageSize int32    `query:"page_size"`
	NameOnly bool     `query:"name_only" desc:"When true, keyword matches only the skill name (case-insensitive literal substring). Defaults to false for full-text search. Filtering applies before pagination and total count."`
}

type installedSkillListQueryParams struct {
	Source   string   `query:"source" enum:"builtin,internal,external" desc:"Filter by origin. Builtin UID takes precedence over internal/external storage categories; category remains an independent legacy filter."`
	Keyword  string   `query:"keyword"`
	Category string   `query:"category"`
	Tags     []string `query:"tags"`
	Page     int32    `query:"page"`
	PageSize int32    `query:"page_size"`
	NameOnly bool     `query:"name_only" desc:"When true, keyword matches only the skill name (case-insensitive literal substring). Defaults to false for full-text search. Filtering applies before pagination and total count."`
}

type shareListQueryParams struct {
	Status   string `query:"status"`
	Page     int32  `query:"page"`
	PageSize int32  `query:"page_size"`
}

type skillSourceOpenAPIRequest struct {
	Type     string `json:"type" desc:"Source type: uploaded_zip or url."`
	UploadID string `json:"upload_id,omitempty" desc:"Completed upload id when type is uploaded_zip."`
	URL      string `json:"url,omitempty" desc:"ZIP URL when type is url."`
}

type skillCreateManagedOpenAPIRequest struct {
	Name        string                    `json:"name,omitempty" desc:"Optional fallback name for URL imports when SKILL.md frontmatter has no valid name. Valid frontmatter takes precedence; uploaded ZIP imports derive the name from the package."`
	Category    string                    `json:"category,omitempty" desc:"Legacy inline-create field. ZIP and URL imports always use external."`
	Source      skillSourceOpenAPIRequest `json:"source"`
	Description string                    `json:"description,omitempty" desc:"Optional fallback description for URL imports when SKILL.md frontmatter has no description. Valid frontmatter takes precedence; uploaded ZIP imports derive the description from the package."`
	Tags        []string                  `json:"tags,omitempty"`
	AutoEvo     *bool                     `json:"auto_evo,omitempty"`
	IsEnabled   *bool                     `json:"is_enabled,omitempty"`
	Field       string                    `json:"field,omitempty" desc:"Capability field for search; independent of the internal/external storage category."`
	Aliases     []string                  `json:"aliases,omitempty" desc:"Search aliases; omit to preserve existing values, use an empty array to clear."`
	Keywords    []string                  `json:"keywords,omitempty" desc:"Search keywords; omit to preserve existing values, use an empty array to clear."`
	CallMode    *string                   `json:"call_mode,omitempty" enum:"manual,on_demand,priority,disabled" desc:"Calling policy; disabled is a legacy alias for manual."`
}

type skillUpdateManagedOpenAPIRequest struct {
	Name        *string                    `json:"name,omitempty" desc:"Optional. Rename the directory skill."`
	Category    *string                    `json:"category,omitempty" desc:"Optional. Move the skill to another category."`
	Description *string                    `json:"description,omitempty" desc:"Optional. Update the description and the current execution SKILL.md; preserve the original revision."`
	Tags        []string                   `json:"tags,omitempty" desc:"Optional. Replace tags; omit to keep tags unchanged."`
	AutoEvo     *bool                      `json:"auto_evo,omitempty" desc:"Optional. Enable or disable automatic evolution."`
	IsEnabled   *bool                      `json:"is_enabled,omitempty" desc:"Optional. Enable or disable the skill."`
	CallMode    *string                    `json:"call_mode,omitempty" enum:"manual,on_demand,priority,disabled" desc:"Calling policy. manual requires explicit selection; disabled is a legacy alias for manual."`
	Source      *skillSourceOpenAPIRequest `json:"source,omitempty" desc:"Optional. Replace the whole skill directory from an uploaded ZIP or URL."`
	Field       *string                    `json:"field,omitempty" desc:"Capability field for search; independent of the internal/external storage category."`
	Aliases     []string                   `json:"aliases,omitempty" desc:"Search aliases; omit to preserve existing values, use an empty array to clear."`
	Keywords    []string                   `json:"keywords,omitempty" desc:"Search keywords; omit to preserve existing values, use an empty array to clear."`
}

type skillDraftSummaryOpenAPIResponse struct {
	HasUncommittedDraft bool   `json:"has_uncommitted_draft"`
	TaskID              string `json:"task_id,omitempty"`
	Version             int64  `json:"version"`
	Type                string `json:"type,omitempty" desc:"Draft type. create identifies a Skill that has no formal revision yet."`
	Status              string `json:"status,omitempty"`
}

type skillListItemOpenAPIResponse struct {
	OriginBuiltinSkillUID string                              `json:"origin_builtin_skill_uid" desc:"Builtin source UID, or empty when not builtin. Identity is independent of name and storage category."`
	ID                    string                              `json:"id"`
	SkillID               string                              `json:"skill_id"`
	Name                  string                              `json:"name"`
	SkillName             string                              `json:"skill_name,omitempty"`
	Description           string                              `json:"description"`
	Category              string                              `json:"category"`
	Tags                  []string                            `json:"tags"`
	HeadRevisionID        string                              `json:"head_revision_id"`
	FileContent           string                              `json:"file_content,omitempty"`
	IsEnabled             bool                                `json:"is_enabled"`
	CallMode              string                              `json:"call_mode"`
	SortRank              int64                               `json:"sort_rank"`
	Draft                 skillDraftSummaryOpenAPIResponse    `json:"draft"`
	LatestVersionChange   *latestVersionChangeOpenAPIResponse `json:"latest_version_change,omitempty"`
	DeletedAt             *string                             `json:"deleted_at,omitempty"`
	DeletedBy             string                              `json:"deleted_by,omitempty"`
	Field                 string                              `json:"field,omitempty" desc:"Capability field for search; independent of the internal/external storage category."`
	Aliases               []string                            `json:"aliases,omitempty" desc:"Search aliases; omit to preserve existing values, use an empty array to clear."`
	Keywords              []string                            `json:"keywords,omitempty" desc:"Search keywords; omit to preserve existing values, use an empty array to clear."`
	OriginalRevisionID    string                              `json:"original_revision_id" desc:"Immutable initial revision, if known; never substitutes the latest execution revision."`
	AutoEvo               bool                                `json:"auto_evo"`
}

type skillListOpenAPIResponse struct {
	Items    []skillListItemOpenAPIResponse `json:"items"`
	Page     int32                          `json:"page"`
	PageSize int32                          `json:"page_size"`
	Total    int32                          `json:"total"`
}

type skillTagsOpenAPIResponse struct {
	Tags []string `json:"tags"`
}

type skillCategoriesOpenAPIResponse struct {
	Categories []string `json:"categories"`
}

type skillDetailOpenAPIResponse struct {
	OriginBuiltinSkillUID string                              `json:"origin_builtin_skill_uid" desc:"Builtin source UID, or empty when not builtin. Identity is independent of name and storage category."`
	ID                    string                              `json:"id"`
	SkillID               string                              `json:"skill_id"`
	Name                  string                              `json:"name"`
	SkillName             string                              `json:"skill_name,omitempty"`
	Description           string                              `json:"description"`
	Category              string                              `json:"category"`
	Tags                  []string                            `json:"tags"`
	HeadRevisionID        string                              `json:"head_revision_id"`
	FileContent           string                              `json:"file_content,omitempty"`
	IsEnabled             bool                                `json:"is_enabled"`
	CallMode              string                              `json:"call_mode"`
	SortRank              int64                               `json:"sort_rank"`
	Draft                 skillDraftSummaryOpenAPIResponse    `json:"draft"`
	LatestVersionChange   *latestVersionChangeOpenAPIResponse `json:"latest_version_change,omitempty"`
	Field                 string                              `json:"field,omitempty" desc:"Capability field for search; independent of the internal/external storage category."`
	Aliases               []string                            `json:"aliases,omitempty" desc:"Search aliases; omit to preserve existing values, use an empty array to clear."`
	Keywords              []string                            `json:"keywords,omitempty" desc:"Search keywords; omit to preserve existing values, use an empty array to clear."`
	OriginalRevisionID    string                              `json:"original_revision_id" desc:"Immutable initial revision, if known; never substitutes the latest execution revision."`
	AutoEvo               bool                                `json:"auto_evo"`
}

type skillWriteOpenAPIResponse struct {
	SkillID        string `json:"skill_id"`
	HeadRevisionID string `json:"head_revision_id,omitempty"`
}

type skillCreateOpenAPIResponse struct {
	SkillID              string                                     `json:"skill_id"`
	HeadRevisionID       string                                     `json:"head_revision_id"`
	SkillName            string                                     `json:"skill_name"`
	Category             string                                     `json:"category"`
	CanonicalRuntimeName string                                     `json:"canonical_runtime_name" desc:"Canonical name accepted by explicit_resource_bindings.skill_names."`
	Aliases              []string                                   `json:"aliases" desc:"Persisted import names also accepted by explicit_resource_bindings.skill_names."`
	Warnings             []skillNormalizationWarningOpenAPIResponse `json:"warnings"`
}

type skillNormalizationWarningOpenAPIResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type skillFileQueryParams struct {
	Path string `query:"path" required:"true"`
}

type skillFSQueryParams struct {
	Path string `query:"path"`
}

type skillRevisionPathParams struct {
	SkillID    string `path:"skill_id"`
	RevisionID string `path:"revision_id"`
}

type builtinSkillPathParams struct {
	BuiltinSkillUID string `path:"builtin_skill_uid"`
}

type builtinSkillOpenAPIResponse struct {
	BuiltinSkillUID    string            `json:"builtin_skill_uid"`
	Name               string            `json:"name"`
	Description        string            `json:"description"`
	Category           string            `json:"category"`
	Provider           string            `json:"provider,omitempty"`
	Content            string            `json:"content"`
	Installed          bool              `json:"installed"`
	InstalledSkillID   string            `json:"installed_skill_id,omitempty"`
	Tags               []string          `json:"tags"`
	DisplayName        string            `json:"display_name,omitempty" desc:"Localized marketplace title; canonical name remains unchanged."`
	DisplayDescription string            `json:"display_description,omitempty" desc:"Localized marketplace introduction, independent of SKILL.md."`
	DisplayLocale      string            `json:"display_locale,omitempty"`
	TagLabels          map[string]string `json:"tag_labels,omitempty"`
	SearchText         string            `json:"search_text,omitempty" desc:"Marketplace search text across all localized names and introductions, independent of display locale."`
}

type builtinSkillListOpenAPIResponse struct {
	Items []builtinSkillOpenAPIResponse `json:"items"`
	Total int                           `json:"total"`
}

type skillDistributionConflictOpenAPIResponse struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type skillDistributionUpgradeStatusOpenAPIResponse struct {
	Managed              bool                                       `json:"managed"`
	UpdateAvailable      bool                                       `json:"update_available"`
	Pending              bool                                       `json:"pending"`
	CurrentVersion       string                                     `json:"current_version,omitempty"`
	CurrentArchiveSHA256 string                                     `json:"current_archive_sha256,omitempty"`
	PendingVersion       string                                     `json:"pending_version,omitempty"`
	PendingArchiveSHA256 string                                     `json:"pending_archive_sha256,omitempty"`
	LatestVersion        string                                     `json:"latest_version,omitempty"`
	LatestArchiveSHA256  string                                     `json:"latest_archive_sha256,omitempty"`
	Conflicts            []skillDistributionConflictOpenAPIResponse `json:"conflicts"`
}

type skillDistributionUpgradePrepareOpenAPIResponse struct {
	DraftVersion int64                                         `json:"draft_version"`
	AutoMerged   bool                                          `json:"auto_merged"`
	Conflicts    []skillDistributionConflictOpenAPIResponse    `json:"conflicts"`
	Status       skillDistributionUpgradeStatusOpenAPIResponse `json:"status"`
}

type skillTreeNodeOpenAPIResponse struct {
	Name     string                         `json:"name"`
	Path     string                         `json:"path"`
	Type     string                         `json:"type"`
	Children []skillTreeNodeOpenAPIResponse `json:"children,omitempty"`
	BlobHash string                         `json:"blob_hash,omitempty"`
	Size     int64                          `json:"size,omitempty"`
	Mime     string                         `json:"mime,omitempty"`
	FileType string                         `json:"file_type,omitempty"`
	Binary   bool                           `json:"binary,omitempty"`
}

type skillFileOpenAPIResponse struct {
	Path        string `json:"path"`
	Content     string `json:"content,omitempty"`
	Binary      bool   `json:"binary"`
	DownloadURL string `json:"download_url,omitempty"`
	Mime        string `json:"mime,omitempty"`
	FileType    string `json:"file_type,omitempty"`
	BlobHash    string `json:"blob_hash,omitempty"`
}

type skillFSListOpenAPIResponse struct {
	Items []skillTreeNodeOpenAPIResponse `json:"items"`
}

type skillExistsOpenAPIResponse struct {
	Exists bool `json:"exists"`
}

type skillDraftStateOpenAPIResponse struct {
	HasUncommittedDraft bool   `json:"has_uncommitted_draft"`
	DraftVersion        int64  `json:"draft_version"`
	BaseRevisionID      string `json:"base_revision_id,omitempty"`
	TaskID              string `json:"task_id,omitempty"`
	ConversationID      string `json:"conversation_id,omitempty"`
}

type skillDraftStatusOpenAPIResponse struct {
	BaseRevisionID      string `json:"base_revision_id,omitempty"`
	TaskID              string `json:"task_id,omitempty"`
	ConversationID      string `json:"conversation_id,omitempty"`
	DraftVersion        int64  `json:"draft_version"`
	HasUncommittedDraft bool   `json:"has_uncommitted_draft"`
	OverlayCount        int64  `json:"overlay_count"`
}

type skillDraftWriteTextOpenAPIRequest struct {
	Path                 string `json:"path"`
	Content              string `json:"content"`
	ExpectedDraftVersion int64  `json:"expected_draft_version"`
}

type skillDraftUploadOpenAPIRequest struct {
	Path                 string `json:"path"`
	UploadID             string `json:"upload_id"`
	ExpectedDraftVersion int64  `json:"expected_draft_version"`
}

type skillDraftMkdirOpenAPIRequest struct {
	Path                 string `json:"path"`
	ExpectedDraftVersion int64  `json:"expected_draft_version"`
}

type skillDraftDeleteOpenAPIRequest struct {
	Path                 string `json:"path,omitempty"`
	Recursive            bool   `json:"recursive,omitempty"`
	ExpectedDraftVersion int64  `json:"expected_draft_version,omitempty"`
}

type skillDraftMoveOpenAPIRequest struct {
	From                 string `json:"from"`
	To                   string `json:"to"`
	ExpectedDraftVersion int64  `json:"expected_draft_version"`
}

type skillDraftMutationOpenAPIResponse struct {
	DraftVersion int64  `json:"draft_version"`
	BlobHash     string `json:"blob_hash,omitempty"`
}

type skillCommitOpenAPIRequest struct {
	DraftVersion int64 `json:"draft_version"`
}

type skillCommitOpenAPIResponse struct {
	RevisionID string `json:"revision_id"`
	RevisionNo int64  `json:"revision_no"`
}

type skillRevisionOpenAPIResponse struct {
	ID               string `json:"id"`
	RevisionID       string `json:"revision_id"`
	SkillID          string `json:"skill_id"`
	ParentRevisionID string `json:"parent_revision_id,omitempty"`
	RevisionNo       int64  `json:"revision_no"`
	TreeHash         string `json:"tree_hash"`
	Message          string `json:"message,omitempty"`
	ChangeSource     string `json:"change_source"`
	CreatedBy        string `json:"created_by,omitempty"`
	CreatedAt        string `json:"created_at"`
	FileContent      string `json:"file_content,omitempty"`
	IsHead           bool   `json:"is_head"`
}

type skillRevisionListOpenAPIResponse struct {
	Items []skillRevisionOpenAPIResponse `json:"items"`
}

type skillRollbackOpenAPIRequest struct {
	TargetRevisionID string `json:"target_revision_id,omitempty"`
	RevisionID       string `json:"revision_id,omitempty"`
}

type skillRollbackWarningOpenAPIResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type skillRollbackDiffFileOpenAPIResponse struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type skillRollbackDiffTreeOpenAPIResponse struct {
	Files []skillRollbackDiffFileOpenAPIResponse `json:"files"`
}

type skillRollbackPreviewOpenAPIResponse struct {
	TreeDiff skillRollbackDiffTreeOpenAPIResponse  `json:"tree_diff"`
	Warnings []skillRollbackWarningOpenAPIResponse `json:"warnings"`
}

type skillRollbackOpenAPIResponse struct {
	HeadRevisionID string `json:"head_revision_id"`
	RevisionNo     int64  `json:"revision_no"`
}

type diffRefOpenAPIRequest struct {
	Type       string `json:"type"`
	SkillID    string `json:"skill_id,omitempty"`
	RevisionID string `json:"revision_id,omitempty"`
	UploadID   string `json:"upload_id,omitempty"`
}

type diffOpenAPIRequest struct {
	Old          diffRefOpenAPIRequest `json:"old"`
	New          diffRefOpenAPIRequest `json:"new"`
	Path         string                `json:"path,omitempty"`
	ContextLines int                   `json:"context_lines,omitempty"`
	Mode         string                `json:"mode,omitempty"`
	OldStart     int                   `json:"old_start,omitempty"`
	NewStart     int                   `json:"new_start,omitempty"`
	Lines        int                   `json:"lines,omitempty"`
}

type diffEntryLineOpenAPIResponse struct {
	Type                    string `json:"type"`
	Text                    string `json:"text"`
	HTML                    string `json:"html,omitempty"`
	OldLine                 int    `json:"oldLine,omitempty"`
	NewLine                 int    `json:"newLine,omitempty"`
	DisplayNoNewLineWarning bool   `json:"displayNoNewLineWarning,omitempty"`
}

type diffFileOpenAPIResponse struct {
	Path           string                         `json:"path"`
	Type           string                         `json:"type"`
	Status         string                         `json:"status"`
	Binary         bool                           `json:"binary"`
	TooLarge       bool                           `json:"too_large"`
	CacheWritten   bool                           `json:"cache_written"`
	DiffEntryLines []diffEntryLineOpenAPIResponse `json:"diff_entry_lines"`
}

type diffTreeOpenAPIResponse struct {
	UserID       string                    `json:"user_id,omitempty"`
	Files        []diffFileOpenAPIResponse `json:"files"`
	CacheWritten bool                      `json:"cache_written"`
}

type remoteFSListQueryParams struct {
	UserID string `query:"user_id" required:"true" desc:"Required. Target user id used to resolve skills owned by the user."`
	Path   string `query:"path" required:"true" desc:"RemoteFS path. Use skills for categories, skills/<category> for package list, or skills/<category>/<skill_name>[/rel_path] for package content."`
	TaskID string `query:"task_id,omitempty" desc:"Optional for skills root/category list; required when path enters a package. Prefix review_ reads/writes existing draft, org_ is skill organization, other values are skill_editor session ids."`
	Mode   string `query:"mode" enum:"auto,manual" desc:"Conversation mode. auto marks a newly created Skill draft for idle-time auto commit."`
}

type remoteFSQueryParams struct {
	UserID   string `query:"user_id" required:"true" desc:"Required. Target user id used to resolve skills owned by the user."`
	Path     string `query:"path" required:"true" desc:"RemoteFS package path: skills/<category>/<skill_name>[/rel_path]."`
	TaskID   string `query:"task_id" required:"true" desc:"Required package content task id. Prefix review_ reads/writes existing draft, org_ is skill organization, other values are skill_editor session ids."`
	Encoding string `query:"encoding,omitempty" enum:"raw,base64" desc:"Optional content encoding for GET /remote-fs/content."`
	Mode     string `query:"mode" enum:"auto,manual" desc:"Conversation mode."`
}

type remoteFSTaskQueryParams struct {
	UserID string `query:"user_id" required:"true" desc:"Required. Target user id used to resolve skills owned by the user."`
	TaskID string `query:"task_id" required:"true" desc:"Required mutation task id. Prefix review_ writes existing draft, org_ is skill organization, other values are skill_editor session ids."`
	Mode   string `query:"mode" enum:"auto,manual" desc:"Conversation mode. auto marks a newly created Skill draft for idle-time auto commit."`
}

type remoteFSUserQueryParams struct {
	UserID string `query:"user_id" required:"true" desc:"Required. Target user id used to resolve skills owned by the user."`
}

type remoteFSDeleteQueryParams struct {
	UserID    string `query:"user_id" required:"true" desc:"Required. Target user id used to resolve skills owned by the user."`
	Path      string `query:"path" required:"true" desc:"RemoteFS path to delete."`
	TaskID    string `query:"task_id,omitempty" desc:"Required for package-internal delete; not required for confirmed permanent package purge."`
	Permanent bool   `query:"permanent,omitempty" desc:"Required true for package root physical purge."`
	Confirm   bool   `query:"confirm,omitempty" desc:"Required true for package root physical purge."`
}

type remoteFSSkillInstallOpenAPIRequest struct {
	URL              string `json:"url,omitempty" desc:"Skill source page or direct HTTP(S) ZIP URL. Mutually exclusive with package_zip_base64."`
	PackageZIPBase64 string `json:"package_zip_base64,omitempty" desc:"Complete ZIP package, base64 encoded; maximum decoded size 100 MiB."`
	ExpectedName     string `json:"expected_name,omitempty" desc:"Optional expected package frontmatter name for byte imports."`
}

type remoteFSSkillInstallOpenAPIResponse struct {
	Status    string                                     `json:"status" enum:"installed,already_installed"`
	SkillID   string                                     `json:"skill_id"`
	SkillKey  string                                     `json:"skill_key"`
	SourceURL string                                     `json:"source_url,omitempty"`
	Enabled   bool                                       `json:"enabled"`
	Warnings  []skillNormalizationWarningOpenAPIResponse `json:"warnings,omitempty"`
}

type remoteFSDirOpenAPIRequest struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
}

type remoteFSCopyOpenAPIRequest struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Overwrite bool   `json:"overwrite"`
}

type remoteFSMoveOpenAPIRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type remoteFSTrashOpenAPIRequest struct {
	Path string `json:"path"`
}

type remoteFSItemOpenAPIResponse struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Type     string `json:"type"`
	Size     int64  `json:"size,omitempty"`
	Mime     string `json:"mime,omitempty"`
	FileType string `json:"file_type,omitempty"`
	Binary   bool   `json:"binary,omitempty"`
}

type remoteFSListOpenAPIResponse struct {
	Items []remoteFSItemOpenAPIResponse `json:"items"`
}

type remoteFSInfoOpenAPIResponse struct {
	Path     string `json:"path"`
	Type     string `json:"type"`
	Size     int64  `json:"size,omitempty"`
	Mime     string `json:"mime,omitempty"`
	FileType string `json:"file_type,omitempty"`
	Binary   bool   `json:"binary,omitempty"`
}

type remoteFSExistsOpenAPIResponse struct {
	Exists bool `json:"exists"`
}

type remoteFSBase64ContentOpenAPIResponse struct {
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

type okOpenAPIResponse struct {
	OK bool `json:"ok"`
}

type marketItemPathParams struct {
	MarketItemID string `path:"market_item_id"`
}

type marketInstallOpenAPIRequest struct {
	MarketItemID string `json:"market_item_id,omitempty"`
}

type marketInstallOpenAPIResponse struct {
	SkillID string `json:"skill_id"`
}

type marketPublishOpenAPIRequest struct {
	Name               string                    `json:"name,omitempty" desc:"Deprecated and ignored; the skill name is read from SKILL.md."`
	Tags               []string                  `json:"tags" desc:"Marketplace discovery tags."`
	Category           string                    `json:"category,omitempty" desc:"Deprecated compatibility field; converted to one marketplace tag when tags is empty."`
	Source             skillSourceOpenAPIRequest `json:"source"`
	DisplayName        string                    `json:"display_name,omitempty" desc:"Chinese marketplace title; does not rename the source skill."`
	DisplayDescription string                    `json:"display_description,omitempty" desc:"Chinese marketplace introduction; does not modify the source package."`
	TagLabels          map[string]string         `json:"tag_labels,omitempty" desc:"Chinese labels keyed by canonical marketplace tag value."`
}

type marketPublishOpenAPIResponse struct {
	MarketItemID  string `json:"market_item_id"`
	SourceSkillID string `json:"source_skill_id"`
}

type marketEditOpenAPIRequest struct {
	Name               *string                    `json:"name,omitempty"`
	Tags               []string                   `json:"tags,omitempty" desc:"Marketplace discovery tags."`
	Category           *string                    `json:"category,omitempty" desc:"Deprecated compatibility field; converted to one marketplace tag when tags is omitted."`
	Description        *string                    `json:"description,omitempty"`
	Source             *skillSourceOpenAPIRequest `json:"source,omitempty"`
	VersionNote        *string                    `json:"version_note,omitempty"`
	DisplayName        *string                    `json:"display_name,omitempty"`
	DisplayDescription *string                    `json:"display_description,omitempty"`
	TagLabels          map[string]string          `json:"tag_labels,omitempty"`
}

type marketItemOpenAPIResponse struct {
	ID                 string                      `json:"id,omitempty"`
	MarketItemID       string                      `json:"market_item_id"`
	SourceSkillID      string                      `json:"source_skill_id,omitempty"`
	Status             string                      `json:"status,omitempty"`
	Tags               []string                    `json:"tags"`
	Installed          bool                        `json:"installed,omitempty"`
	InstalledSkillID   string                      `json:"installed_skill_id,omitempty"`
	Icon               string                      `json:"icon,omitempty"`
	SortOrder          int                         `json:"sort_order,omitempty"`
	VersionNote        string                      `json:"version_note,omitempty"`
	PublishedAt        string                      `json:"published_at,omitempty"`
	CreatedAt          string                      `json:"created_at,omitempty"`
	UpdatedAt          string                      `json:"updated_at,omitempty"`
	Source             *skillDetailOpenAPIResponse `json:"source,omitempty"`
	DisplayName        string                      `json:"display_name,omitempty"`
	DisplayDescription string                      `json:"display_description,omitempty"`
	DisplayLocale      string                      `json:"display_locale,omitempty"`
	TagLabels          map[string]string           `json:"tag_labels,omitempty"`
}

type marketTagsOpenAPIResponse struct {
	Tags      []string          `json:"tags"`
	TagLabels map[string]string `json:"tag_labels,omitempty"`
}

type marketListOpenAPIResponse struct {
	Items    []marketItemOpenAPIResponse `json:"items"`
	Page     int32                       `json:"page"`
	PageSize int32                       `json:"page_size"`
	Total    int32                       `json:"total"`
}

type marketDeleteOpenAPIResponse struct {
	Deleted       bool   `json:"deleted"`
	MarketItemID  string `json:"market_item_id"`
	SourceSkillID string `json:"source_skill_id"`
}

type knowledgeMarketItemPathParams struct {
	MarketItemID string `path:"market_item_id"`
}

type knowledgeMarketListQueryParams struct {
	Category string `query:"category" desc:"Filter by category: industry or evaluation." enum:"industry,evaluation"`
	Domain   string `query:"domain" desc:"Filter by exact domain."`
	Keyword  string `query:"keyword" desc:"Case-insensitive match on name, description or domain; tags are not searched."`
	Page     int32  `query:"page"`
	PageSize int32  `query:"page_size"`
}

type knowledgeMarketListItemOpenAPIResponse struct {
	ID              string   `json:"id"`
	Category        string   `json:"category"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Icon            string   `json:"icon"`
	Domain          string   `json:"domain"`
	Tags            []string `json:"tags"`
	Version         string   `json:"version"`
	OnlineAccessURL string   `json:"online_access_url"`
	DataSource      string   `json:"data_source"`
	SortOrder       int      `json:"sort_order"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

type knowledgeMarketListOpenAPIResponse struct {
	Items    []knowledgeMarketListItemOpenAPIResponse `json:"items"`
	Page     int32                                    `json:"page"`
	PageSize int32                                    `json:"page_size"`
	Total    int32                                    `json:"total"`
}

type knowledgeMarketDetailOpenAPIResponse struct {
	ID              string   `json:"id"`
	Category        string   `json:"category"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Icon            string   `json:"icon"`
	Domain          string   `json:"domain"`
	Tags            []string `json:"tags"`
	Version         string   `json:"version"`
	VersionDate     string   `json:"version_date"`
	VersionNote     string   `json:"version_note"`
	PackageURL      string   `json:"package_url"`
	PackageRevision string   `json:"package_revision"`
	DataSource      string   `json:"data_source"`
	SampleQuestions []string `json:"sample_questions"`
	SortOrder       int      `json:"sort_order"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

type knowledgeMarketDomainsGroupOpenAPIResponse struct {
	Industry   []string `json:"industry"`
	Evaluation []string `json:"evaluation"`
}

type knowledgeMarketDomainsOpenAPIResponse struct {
	Domains knowledgeMarketDomainsGroupOpenAPIResponse `json:"domains"`
}

type knowledgeMarketInstallOpenAPIResponse struct {
	JobID       string `json:"job_id"`
	State       string `json:"state"`
	ParentJobID string `json:"parent_job_id,omitempty" desc:"Public installation task to follow for an index retry. The job_id can identify an internal index job."`
}

type knowledgeMarketInstallPreviewOpenAPIResponse struct {
	Code    int                             `json:"code"`
	Message string                          `json:"message"`
	Data    knowledge_market.InstallPreview `json:"data"`
}

type knowledgeMarketPrebuiltUpdatePreviewOpenAPIResponse struct {
	Code    int                                    `json:"code"`
	Message string                                 `json:"message"`
	Data    knowledge_market.PrebuiltUpdatePreview `json:"data"`
}

type knowledgeMarketTaskPathParams struct {
	JobID string `path:"job_id"`
}

type knowledgeMarketTaskErrorOpenAPIResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type knowledgeMarketTaskCancelOpenAPIResponse struct {
	StopRequested bool   `json:"stop_requested,omitempty"`
	JobID         string `json:"job_id"`
	Canceled      int    `json:"canceled"`
	Running       int    `json:"running"`
	Unknown       int    `json:"unknown"`
}

type knowledgeMarketTaskDeletedOpenAPIResponse struct {
	JobID string `json:"job_id"`
}

type knowledgeMarketTaskListQueryParams struct {
	Page     int32  `query:"page"`
	PageSize int32  `query:"page_size"`
	Status   string `query:"status" enum:"pending,running,succeeded,failed,canceled" desc:"Filter background tasks by async job status."`
	JobType  string `query:"job_type" desc:"Async job type or all; defaults to knowledge_market_install."`
	View     string `query:"view" enum:"summary" desc:"Summary omits per-file failures; pagination is clamped to available pages."`
}

type knowledgeMarketTaskFilesQueryParams struct {
	Page     int32  `query:"page"`
	PageSize int32  `query:"page_size" desc:"Default 10, maximum 100."`
	Status   string `query:"status" enum:"success,failed,canceled,unfinished" desc:"Default failed."`
}

type knowledgeMarketTaskCancelQueryParams struct {
	Scope string `query:"scope" enum:"index" desc:"Cancel only indexing started by this installation. Omit to stop file submission or cancel waiting files."`
}

type knowledgeMarketUpdateQueryParams struct {
	PreviewDigest string `query:"preview_digest" desc:"Require the same installed and target releases returned by the read-only update preview."`
}

type knowledgeMarketTaskFileOpenAPIResponse struct {
	FileID     string `json:"file_id"`
	Name       string `json:"name"`
	Status     string `json:"status" enum:"success,failed,canceled,unfinished"`
	ReasonCode string `json:"reason_code" enum:"success,canceled,waiting,processing,unknown,parse_failed,import_failed,missing_task,rate_limited"`
}

type knowledgeMarketTaskFileCountsOpenAPIResponse struct {
	Success    int `json:"success"`
	Failed     int `json:"failed"`
	Canceled   int `json:"canceled"`
	Unfinished int `json:"unfinished"`
}

type knowledgeMarketTaskFilesOpenAPIResponse struct {
	Items                []knowledgeMarketTaskFileOpenAPIResponse     `json:"items"`
	Page                 int                                          `json:"page"`
	PageSize             int                                          `json:"page_size"`
	Total                int                                          `json:"total"`
	Counts               knowledgeMarketTaskFileCountsOpenAPIResponse `json:"counts"`
	FileDetailsAvailable bool                                         `json:"file_details_available"`
}

type knowledgeMarketTaskProgressOpenAPIResponse struct {
	Current int64 `json:"current"`
	Total   int64 `json:"total"`
}

type knowledgeMarketTaskListItemOpenAPIResponse struct {
	IndexProgress  *knowledge_market.InstallIndexProgress   `json:"index_progress,omitempty"`
	DatasetDeleted bool                                     `json:"dataset_deleted,omitempty"`
	Parse          *knowledgeMarketTaskParseOpenAPIResponse `json:"parse,omitempty"`
	DisplayState   string                                   `json:"display_state,omitempty"`
	CanCancel      bool                                     `json:"can_cancel,omitempty"`
	CanCancelIndex bool                                     `json:"can_cancel_index,omitempty"`
	CanRetry       bool                                     `json:"can_retry,omitempty"`
	CanDelete      bool                                     `json:"can_delete,omitempty"`

	Stage          string                                     `json:"stage,omitempty"`
	OverallPercent int64                                      `json:"overall_percent,omitempty"`
	JobID          string                                     `json:"job_id"`
	JobType        string                                     `json:"job_type"`
	JobStatus      string                                     `json:"job_status"`
	InstallState   string                                     `json:"install_state"`
	MarketItemID   string                                     `json:"market_item_id"`
	Name           string                                     `json:"name"`
	Icon           string                                     `json:"icon"`
	Progress       knowledgeMarketTaskProgressOpenAPIResponse `json:"progress"`
	DatasetID      string                                     `json:"dataset_id"`
	ErrorMessage   string                                     `json:"error_message"`
	CreatedAt      string                                     `json:"created_at"`
	FinishedAt     string                                     `json:"finished_at,omitempty"`
}

type knowledgeMarketTaskListOpenAPIResponse struct {
	UnfinishedCount int                                          `json:"unfinished_count" desc:"Current user's unfinished knowledge market tasks across all pages and filters, including ongoing file parsing."`
	Items           []knowledgeMarketTaskListItemOpenAPIResponse `json:"items"`
	Page            int32                                        `json:"page"`
	PageSize        int32                                        `json:"page_size"`
	Total           int32                                        `json:"total"`
}

type knowledgeMarketTaskPayloadOpenAPIResponse struct {
	MarketItemID string `json:"market_item_id"`
	Revision     string `json:"revision,omitempty"`
	Force        bool   `json:"force,omitempty"`
}

// knowledgeMarketTaskResultOpenAPIResponse describes the structured success
// result. Install: {dataset_id, submitted}; single update additionally carries
// updated/skipped/reason/removed; update-all carries checked plus the spawned
// item id lists.
type knowledgeMarketTaskResultOpenAPIResponse struct {
	TaskIDs      []string                                    `json:"task_ids,omitempty"`
	Failures     []knowledgeMarketFileFailureOpenAPIResponse `json:"failures,omitempty"`
	Parse        *knowledgeMarketTaskParseOpenAPIResponse    `json:"parse,omitempty"`
	DatasetID    string                                      `json:"dataset_id"`
	Submitted    int                                         `json:"submitted"`
	Reason       string                                      `json:"reason,omitempty"`
	Removed      int                                         `json:"removed,omitempty"`
	Checked      int                                         `json:"checked,omitempty"`
	UpdatedItems []string                                    `json:"updated_items,omitempty"`
	SkippedItems []string                                    `json:"skipped_items,omitempty"`
}

type knowledgeMarketTaskParseOpenAPIResponse struct {
	Canceled int                                         `json:"canceled,omitempty"`
	Unknown  int                                         `json:"unknown,omitempty"`
	State    string                                      `json:"state"`
	Total    int                                         `json:"total"`
	Pending  int                                         `json:"pending"`
	Parsing  int                                         `json:"parsing"`
	Done     int                                         `json:"done"`
	Failed   int                                         `json:"failed"`
	Failures []knowledgeMarketFileFailureOpenAPIResponse `json:"failures,omitempty"`
}

type knowledgeMarketFileFailureOpenAPIResponse struct {
	TaskID string `json:"task_id,omitempty"`
	Name   string `json:"name"`
	Reason string `json:"reason" enum:"parse_failed,import_failed,missing_task,rate_limited"`
}

type knowledgeMarketTaskDetailOpenAPIResponse struct {
	IndexProgress  *knowledge_market.InstallIndexProgress `json:"index_progress,omitempty"`
	DisplayState   string                                 `json:"display_state,omitempty"`
	CanCancel      bool                                   `json:"can_cancel,omitempty"`
	CanCancelIndex bool                                   `json:"can_cancel_index,omitempty"`
	CanRetry       bool                                   `json:"can_retry,omitempty"`
	CanDelete      bool                                   `json:"can_delete,omitempty"`

	JobID          string                                     `json:"job_id"`
	JobType        string                                     `json:"job_type"`
	JobStatus      string                                     `json:"job_status"`
	InstallState   string                                     `json:"install_state"`
	MarketItemID   string                                     `json:"market_item_id"`
	Name           string                                     `json:"name"`
	Icon           string                                     `json:"icon"`
	Progress       knowledgeMarketTaskProgressOpenAPIResponse `json:"progress"`
	DatasetID      string                                     `json:"dataset_id"`
	ErrorMessage   string                                     `json:"error_message"`
	CreatedAt      string                                     `json:"created_at"`
	FinishedAt     string                                     `json:"finished_at,omitempty"`
	StartedAt      string                                     `json:"started_at,omitempty"`
	UpdatedAt      string                                     `json:"updated_at,omitempty"`
	AttemptCount   int                                        `json:"attempt_count"`
	MaxAttempts    int                                        `json:"max_attempts"`
	Payload        knowledgeMarketTaskPayloadOpenAPIResponse  `json:"payload"`
	Result         *knowledgeMarketTaskResultOpenAPIResponse  `json:"result"`
	Stage          string                                     `json:"stage"`
	OverallPercent int64                                      `json:"overall_percent"`
	Parse          knowledgeMarketTaskParseOpenAPIResponse    `json:"parse"`
}

type knowledgeMarketInstallsOpenAPIResponseItem struct {
	MarketItemID      string `json:"market_item_id"`
	Name              string `json:"name"`
	Icon              string `json:"icon"`
	Domain            string `json:"domain"`
	InstallState      string `json:"install_state"`
	InstalledVersion  string `json:"installed_version"`
	PrebuiltInstalled bool   `json:"prebuilt_installed,omitempty"`
	DatasetID         string `json:"dataset_id"`
	InstalledAt       string `json:"installed_at,omitempty"`
	UpdatedAt         string `json:"updated_at"`
	Active            bool   `json:"active"`
}

type knowledgeMarketInstallsOpenAPIResponse struct {
	Items []knowledgeMarketInstallsOpenAPIResponseItem `json:"items"`
	Total int                                          `json:"total"`
}

type skillDeleteOpenAPIResponse struct {
	Deleted bool `json:"deleted"`
}

type skillRestoreOpenAPIResponse struct {
	Restored bool   `json:"restored"`
	SkillID  string `json:"skill_id"`
}

type skillPurgeOpenAPIResponse struct {
	Purged  bool   `json:"purged"`
	SkillID string `json:"skill_id"`
}

type skillEmptyTrashOpenAPIResponse struct {
	Purged int `json:"purged"`
}

type skillDiscardOpenAPIResponse struct {
	Discarded bool `json:"discarded"`
}

type shareSkillOpenAPIRequest struct {
	TargetUserIDs  []string `json:"target_user_ids,omitempty"`
	TargetGroupIDs []string `json:"target_group_ids,omitempty"`
	Message        string   `json:"message,omitempty"`
}

type skillShareCreateItemOpenAPIResponse struct {
	ID                 string  `json:"id"`
	ShareTaskID        string  `json:"share_task_id"`
	TargetUserID       string  `json:"target_user_id"`
	TargetUserName     string  `json:"target_user_name"`
	Status             string  `json:"status"`
	TargetRelativeRoot string  `json:"target_relative_root,omitempty"`
	AcceptedAt         *string `json:"accepted_at,omitempty"`
	RejectedAt         *string `json:"rejected_at,omitempty"`
	TargetRootSkillID  string  `json:"target_root_skill_id,omitempty"`
	ErrorMessage       string  `json:"error_message,omitempty"`
	CreatedAt          string  `json:"created_at"`
	UpdatedAt          string  `json:"updated_at"`
}

type skillShareCreateOpenAPIResponse struct {
	ShareTaskID string                                `json:"share_task_id"`
	Items       []skillShareCreateItemOpenAPIResponse `json:"items"`
}

type skillShareTargetStatusSummaryOpenAPIResponse struct {
	PendingAccept int64 `json:"pending_accept"`
	Completed     int64 `json:"completed"`
	Rejected      int64 `json:"rejected"`
	Failed        int64 `json:"failed"`
}

type skillShareTargetItemOpenAPIResponse struct {
	TargetUserID      string  `json:"target_user_id"`
	TargetUserName    string  `json:"target_user_name"`
	Status            string  `json:"status"`
	ShareItemID       string  `json:"share_item_id"`
	ShareTaskID       string  `json:"share_task_id"`
	Message           string  `json:"message"`
	AcceptedAt        *string `json:"accepted_at,omitempty"`
	RejectedAt        *string `json:"rejected_at,omitempty"`
	TargetRootSkillID string  `json:"target_root_skill_id,omitempty"`
	ErrorMessage      string  `json:"error_message,omitempty"`
	SharedAt          string  `json:"shared_at"`
	UpdatedAt         string  `json:"updated_at"`
}

type skillShareTargetsOpenAPIResponse struct {
	SkillID       string                                       `json:"skill_id"`
	StatusSummary skillShareTargetStatusSummaryOpenAPIResponse `json:"status_summary"`
	Items         []skillShareTargetItemOpenAPIResponse        `json:"items"`
	Page          int32                                        `json:"page"`
	PageSize      int32                                        `json:"page_size"`
	Total         int64                                        `json:"total"`
}

type skillShareListItemOpenAPIResponse struct {
	ShareItemID       string  `json:"share_item_id"`
	ShareTaskID       string  `json:"share_task_id"`
	Status            string  `json:"status"`
	SourceUserID      string  `json:"source_user_id"`
	SourceUserName    string  `json:"source_user_name"`
	TargetUserID      string  `json:"target_user_id"`
	TargetUserName    string  `json:"target_user_name"`
	SourceSkillID     string  `json:"source_skill_id"`
	SourceCategory    string  `json:"source_category"`
	Message           string  `json:"message"`
	AcceptedAt        *string `json:"accepted_at,omitempty"`
	RejectedAt        *string `json:"rejected_at,omitempty"`
	TargetRootSkillID string  `json:"target_root_skill_id,omitempty"`
	ErrorMessage      string  `json:"error_message,omitempty"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

type skillShareListOpenAPIResponse struct {
	Items    []skillShareListItemOpenAPIResponse `json:"items"`
	Page     int32                               `json:"page"`
	PageSize int32                               `json:"page_size"`
	Total    int64                               `json:"total"`
}

type skillShareDetailOpenAPIResponse struct {
	ShareItemID string                     `json:"share_item_id"`
	Status      string                     `json:"status"`
	Message     string                     `json:"message"`
	Source      skillDetailOpenAPIResponse `json:"source"`
}

type skillShareAcceptOpenAPIResponse struct {
	Accepted          bool   `json:"accepted"`
	TargetRootSkillID string `json:"target_root_skill_id"`
}

type skillShareRejectOpenAPIResponse struct {
	Rejected bool `json:"rejected"`
}

type personalizationSettingOpenAPIRequest struct {
	Enabled bool `json:"enabled"`
}

type personalizationSettingOpenAPIResponse struct {
	Enabled bool `json:"enabled"`
}

type chatConversationDefaultsOpenAPI struct {
	ChatExecutor   string `json:"chat_executor" enum:"lazymind,codex,cursor,workbuddy,deepseek-harness"`
	EnableWorkflow bool   `json:"enable_workflow"`
	WorkflowMode   string `json:"workflow_mode" enum:"auto,dynamic"`
	EnableSubagent bool   `json:"enable_subagent"`
}

type chatEntryDefaultsOpenAPI struct {
	ThinkingDepth        string                          `json:"thinking_depth" enum:"low,medium,high,max"`
	ConversationSettings chatConversationDefaultsOpenAPI `json:"conversation_settings"`
}

type chatConversationDefaultsPatchOpenAPIRequest struct {
	ChatExecutor   *string `json:"chat_executor,omitempty" enum:"lazymind,codex,cursor,workbuddy,deepseek-harness"`
	EnableWorkflow *bool   `json:"enable_workflow,omitempty"`
	WorkflowMode   *string `json:"workflow_mode,omitempty" enum:"auto,dynamic"`
	EnableSubagent *bool   `json:"enable_subagent,omitempty"`
}

type chatEntryDefaultsPatchOpenAPIRequest struct {
	ThinkingDepth        *string                                      `json:"thinking_depth,omitempty" enum:"low,medium,high,max"`
	ConversationSettings *chatConversationDefaultsPatchOpenAPIRequest `json:"conversation_settings,omitempty"`
}

type userChatSettingsPatchOpenAPIRequest struct {
	DefaultPermissionMode *string                               `json:"default_permission_mode,omitempty" enum:"always_ask,ask_as_needed,allow_all"`
	PermissionVersion     *int64                                `json:"permission_version,omitempty"`
	EnableToolRetrieval   *bool                                 `json:"enable_tool_retrieval,omitempty"`
	EnableWorkflow        *bool                                 `json:"enable_workflow,omitempty"`
	WorkflowMode          *string                               `json:"workflow_mode,omitempty"`
	EnableSubagent        *bool                                 `json:"enable_subagent,omitempty"`
	QuickQuestion         *chatEntryDefaultsPatchOpenAPIRequest `json:"quick_question,omitempty"`
	NewTask               *chatEntryDefaultsPatchOpenAPIRequest `json:"new_task,omitempty"`
}

type userChatSettingsOpenAPIResponse struct {
	DefaultPermissionMode string                   `json:"default_permission_mode" enum:"always_ask,ask_as_needed,allow_all"`
	PermissionVersion     int64                    `json:"permission_version"`
	EnableToolRetrieval   bool                     `json:"enable_tool_retrieval"`
	EnableWorkflow        bool                     `json:"enable_workflow"`
	WorkflowMode          string                   `json:"workflow_mode"`
	EnableSubagent        bool                     `json:"enable_subagent"`
	QuickQuestion         chatEntryDefaultsOpenAPI `json:"quick_question"`
	NewTask               chatEntryDefaultsOpenAPI `json:"new_task"`
	UpdatedAt             string                   `json:"updated_at"`
}

type userUIPreferencesPatchOpenAPIRequest struct {
	ChatPreferenceNoticeDismissed *bool   `json:"chat_preference_notice_dismissed,omitempty"`
	WorkflowTrustNoticeDismissed  *bool   `json:"workflow_trust_notice_dismissed,omitempty"`
	DeveloperModeActive           *bool   `json:"developer_mode_active,omitempty"`
	SensitiveWordFilterEnabled    *bool   `json:"sensitive_word_filter_enabled,omitempty"`
	AcceptedUserAgreementVersion  *string `json:"accepted_user_agreement_version,omitempty"`
	TaskCenterEnabled             *bool   `json:"task_center_enabled,omitempty"`
	SchedulesEnabled              *bool   `json:"schedules_enabled,omitempty"`
	SkillsEnabled                 *bool   `json:"skills_enabled,omitempty"`
	WorkflowsEnabled              *bool   `json:"workflows_enabled,omitempty"`
	MCPEnabled                    *bool   `json:"mcp_enabled,omitempty"`
	DocumentParsingEnabled        *bool   `json:"document_parsing_enabled,omitempty"`
	DocumentDirectoriesEnabled    *bool   `json:"document_directories_enabled,omitempty"`
	PerformanceStatsEnabled       *bool   `json:"performance_stats_enabled,omitempty"`
}

type userUIPreferencesOpenAPIResponse struct {
	ChatPreferenceNoticeDismissed bool   `json:"chat_preference_notice_dismissed"`
	WorkflowTrustNoticeDismissed  bool   `json:"workflow_trust_notice_dismissed"`
	DeveloperModeActive           bool   `json:"developer_mode_active"`
	SensitiveWordFilterEnabled    bool   `json:"sensitive_word_filter_enabled"`
	AcceptedUserAgreementVersion  string `json:"accepted_user_agreement_version"`
	TaskCenterEnabled             bool   `json:"task_center_enabled"`
	SchedulesEnabled              bool   `json:"schedules_enabled"`
	SkillsEnabled                 bool   `json:"skills_enabled"`
	WorkflowsEnabled              bool   `json:"workflows_enabled"`
	MCPEnabled                    bool   `json:"mcp_enabled"`
	DocumentParsingEnabled        bool   `json:"document_parsing_enabled"`
	DocumentDirectoriesEnabled    bool   `json:"document_directories_enabled"`
	PerformanceStatsEnabled       bool   `json:"performance_stats_enabled"`
	UserPreferenceConfigured      bool   `json:"user_preference_configured"`
	UserProfileConfigured         bool   `json:"user_profile_configured"`
	UpdatedAt                     string `json:"updated_at"`
}

type settingsFeatureControlsOpenAPIResponse struct {
	TaskCenterEnabled          bool `json:"task_center_enabled"`
	SchedulesEnabled           bool `json:"schedules_enabled"`
	SkillsEnabled              bool `json:"skills_enabled"`
	WorkflowsEnabled           bool `json:"workflows_enabled"`
	MCPEnabled                 bool `json:"mcp_enabled"`
	DocumentParsingEnabled     bool `json:"document_parsing_enabled"`
	DocumentDirectoriesEnabled bool `json:"document_directories_enabled"`
}

type settingsOverviewCountsOpenAPIResponse struct {
	ModelProviders   int64 `json:"model_providers"`
	ExternalServices int64 `json:"external_services"`
	Total            int64 `json:"total"`
	Enabled          int64 `json:"enabled"`
	Verified         int64 `json:"verified"`
	Runnable         int64 `json:"runnable"`
	Configured       int64 `json:"configured"`
}

type settingsOverviewSectionOpenAPIResponse struct {
	ModelSupplierPreview []modelprovider.ConfiguredModelSupplier `json:"model_supplier_preview,omitempty"`
	ID                   string                                  `json:"id"`
	Title                string                                  `json:"title"`
	Route                string                                  `json:"route"`
	RawEnabled           *bool                                   `json:"raw_enabled,omitempty"`
	EffectiveEnabled     *bool                                   `json:"effective_enabled,omitempty"`
	Counts               settingsOverviewCountsOpenAPIResponse   `json:"counts"`
	Status               string                                  `json:"status"`
	Detail               string                                  `json:"detail"`
}

type settingsOverviewIssueOpenAPIResponse struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Section  string `json:"section"`
}

type settingsOverviewOpenAPIResponse struct {
	Controls  settingsFeatureControlsOpenAPIResponse   `json:"controls"`
	Sections  []settingsOverviewSectionOpenAPIResponse `json:"sections"`
	Issues    []settingsOverviewIssueOpenAPIResponse   `json:"issues"`
	UpdatedAt string                                   `json:"updated_at"`
}

type settingsCheckResultOpenAPIResponse struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Section string `json:"section"`
}

type settingsChecksOpenAPIResponse struct {
	StartedAt  string                               `json:"started_at"`
	FinishedAt string                               `json:"finished_at"`
	Results    []settingsCheckResultOpenAPIResponse `json:"results"`
}

type localFSChatSettingOpenAPIRequest struct {
	Enabled bool `json:"enabled"`
}

type localFSChatSettingOpenAPIResponse struct {
	Enabled bool `json:"enabled"`
}

type systemGenerateOpenAPIResponse struct {
	DraftStatus        string `json:"draft_status"`
	DraftSourceVersion int64  `json:"draft_source_version"`
	DraftContent       string `json:"draft_content"`
}

type systemDraftPreviewOpenAPIResponse struct {
	ReviewResultID     string `json:"review_result_id"`
	ReviewStatus       string `json:"review_status"`
	DraftStatus        string `json:"draft_status"`
	DraftSourceVersion int64  `json:"draft_source_version"`
	CurrentContent     string `json:"current_content"`
	DraftContent       string `json:"draft_content"`
	Diff               string `json:"diff"`
}

type systemConfirmOpenAPIResponse struct {
	Content string `json:"content"`
	Version int64  `json:"version"`
}

type systemDiscardOpenAPIResponse struct {
	Discarded bool `json:"discarded"`
}

type internalSkillCreateOpenAPIRequest struct {
	SessionID string `json:"session_id"`
	Category  string `json:"category"`
	SkillName string `json:"skill_name"`
	Content   string `json:"content"`
}

type evalSetImportPreviewOpenAPIRequest struct {
	File     string `json:"file" required:"true"`
	FileType string `json:"file_type,omitempty"`
}

type workflowDraftPathParams struct {
	DraftID string `path:"draft_id"`
}

type writerDocumentSyncPathParams struct {
	SessionID string `path:"session_id"`
	SlotID    string `path:"slot_id"`
	ListIndex int    `path:"list_index"`
}

type writerDocumentSyncOpenAPIRequest struct {
	BaseRevision     int             `json:"base_revision"`
	BaseDraftVersion *int64          `json:"base_draft_version,omitempty"`
	SourceDocument   json.RawMessage `json:"source_document" required:"true"`
	RevisedDocument  json.RawMessage `json:"revised_document" required:"true"`
	Mode             string          `json:"mode,omitempty" enum:"draft,checkpoint"`
}

type writerDocumentWriteBackPathParams struct {
	SessionID string `path:"session_id"`
}

type writerDocumentWriteBackOpenAPIRequest struct {
	BaseRevision     int             `json:"base_revision"`
	BaseDraftVersion *int64          `json:"base_draft_version,omitempty"`
	Slot             string          `json:"slot,omitempty"`
	Provider         string          `json:"provider,omitempty"`
	Template         string          `json:"template,omitempty"`
	SourceDocument   json.RawMessage `json:"source_document,omitempty"`
	RevisedDocument  json.RawMessage `json:"revised_document,omitempty"`
}

type artifactActionPathParams struct {
	SessionID string `path:"session_id"`
	SlotID    string `path:"slot_id"`
	ListIndex int    `path:"list_index"`
}

type artifactActionPreviewOpenAPIRequest struct {
	Action           string                     `json:"action"`
	BaseRevision     int                        `json:"base_revision"`
	BaseDraftVersion *int64                     `json:"base_draft_version,omitempty"`
	Input            map[string]json.RawMessage `json:"input" required:"true"`
}

type slotItemPatchOpenAPIRequest struct {
	Value            json.RawMessage `json:"value" required:"true"`
	ContentType      string          `json:"content_type,omitempty"`
	Caption          *string         `json:"caption,omitempty"`
	Mode             string          `json:"mode,omitempty" enum:"draft,checkpoint"`
	BaseRevision     int             `json:"base_revision"`
	BaseDraftVersion *int64          `json:"base_draft_version,omitempty"`
}

type writerDocumentSaveOpenAPIRequest struct {
	BaseRevision     int             `json:"base_revision"`
	BaseDraftVersion *int64          `json:"base_draft_version,omitempty"`
	Document         json.RawMessage `json:"document" required:"true"`
	Slot             string          `json:"slot,omitempty"`
	NumberingUpdate  map[string]any  `json:"numbering_update,omitempty"`
	Mode             string          `json:"mode,omitempty" enum:"draft,checkpoint"`
}

type translationOpenAPIRequest struct {
	Text   string `json:"text"`
	Target string `json:"target,omitempty"`
	Source string `json:"source,omitempty"`
}

type translationOpenAPIResponse struct {
	TranslatedText string `json:"translated_text"`
	Source         string `json:"source"`
	Target         string `json:"target"`
}

type translationDocumentProviderOpenAPIItem struct {
	GroupID      string `json:"group_id"`
	ProviderName string `json:"provider_name"`
	GroupName    string `json:"group_name"`
}

type translationStatusOpenAPIResponse struct {
	Configured        bool                                     `json:"configured"`
	Provider          string                                   `json:"provider,omitempty"`
	SelectedGroupID   string                                   `json:"selected_group_id,omitempty"`
	DocumentSupported bool                                     `json:"document_supported"`
	DocumentProviders []translationDocumentProviderOpenAPIItem `json:"document_providers"`
}

func registeredCoreOperations() []openAPIOperation {
	jsonBodyOf := func(v any, required bool) *openAPIBody {
		return &openAPIBody{Required: required, ContentType: "application/json", Schema: schemaSource{Type: v}}
	}
	multipartBodyOf := func(v any, required bool) *openAPIBody {
		return &openAPIBody{Required: required, ContentType: "multipart/form-data", Schema: schemaSource{Type: v}}
	}
	resp := func(description string, v any) openAPIResponse {
		return openAPIResponse{Description: description, ContentType: "application/json", Schema: schemaSource{Type: v}}
	}
	routerErrorResp := resp("Router management error", agentRouterErrorResponse{})
	rawResp := func(description string) openAPIResponse {
		return openAPIResponse{Description: description, ContentType: "application/octet-stream", Schema: schemaSource{Inline: map[string]any{"type": "string", "format": "binary"}}}
	}
	refResp := func(description, name string) openAPIResponse {
		return openAPIResponse{Description: description, ContentType: "application/json", Schema: schemaSource{Ref: name}}
	}
	evoObjectSchema := map[string]any{
		"type":                 "object",
		"additionalProperties": true,
	}
	evoJSONBody := func(required bool) *openAPIBody {
		return &openAPIBody{Required: required, ContentType: "application/json", Schema: schemaSource{Inline: evoObjectSchema}}
	}
	evoJSONResp := func(description string) openAPIResponse {
		return openAPIResponse{Description: description, ContentType: "application/json", Schema: schemaSource{Inline: evoObjectSchema}}
	}
	evoStreamResp := openAPIResponse{
		Description: "Evo event stream",
		ContentType: "text/event-stream",
		Schema: schemaSource{Inline: map[string]any{
			"type": "string",
		}},
	}
	evoDownloadResp := openAPIResponse{
		Description: "Evo download",
		ContentType: "application/octet-stream",
		Schema: schemaSource{Inline: map[string]any{
			"type":   "string",
			"format": "binary",
		}},
	}
	evoGateContentResp := openAPIResponse{
		Description: "Evo gate content",
		ContentType: "application/json",
		Schema: schemaSource{Inline: map[string]any{
			"type":                 "object",
			"additionalProperties": true,
		}},
	}
	return []openAPIOperation{
		{Method: "GET", Path: "/document-providers", Summary: "List current document provider IDs and declared capabilities", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{
			200: resp("Provider registry declarations; does not imply credentials, sync policy or publication authorization", documentProvidersOpenAPIResponse{}),
			400: resp("Missing identity or unsupported request input", documentProvidersErrorOpenAPIResponse{}),
			403: resp("Permission denied", documentProvidersErrorOpenAPIResponse{}),
			409: {Description: "External lease operation not permitted"},
			502: resp("Provider registry unavailable or malformed", documentProvidersErrorOpenAPIResponse{}),
		}},
		{Method: "POST", Path: "/workflow-artifacts/{artifact_id}/document-actions:preview", Summary: "Preview a document rewrite, conversion, numbering or cross-reference action", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(documentActionPreviewOpenAPIRequest{}, true), Responses: map[int]openAPIResponse{
			200: resp("Document preview result", documentActionPreviewOpenAPIResponse{}), 400: resp("Invalid input or missing baseline/model", documentActionErrorOpenAPIResponse{}), 403: resp("Permission denied", documentActionErrorOpenAPIResponse{}), 404: resp("Artifact not found", documentActionErrorOpenAPIResponse{}), 409: resp("Stale baseline, preview or unavailable mutation", documentActionErrorOpenAPIResponse{}), 422: resp("Unsupported document action", documentActionErrorOpenAPIResponse{}), 500: resp("Document action could not be saved", documentActionErrorOpenAPIResponse{}), 502: resp("Document action service failed", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/workflow-artifacts/{artifact_id}/document-actions:execute", Summary: "Apply a document rewrite, numbering or cross-reference update", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(documentActionExecuteOpenAPIRequest{}, true), Responses: map[int]openAPIResponse{
			200: resp("Document save result", documentRewriteExecuteOpenAPIResponse{}), 400: resp("Invalid input or missing baseline/model", documentActionErrorOpenAPIResponse{}), 403: resp("Permission denied", documentActionErrorOpenAPIResponse{}), 404: resp("Artifact not found", documentActionErrorOpenAPIResponse{}), 409: resp("Stale baseline, preview or unavailable mutation", documentActionErrorOpenAPIResponse{}), 422: resp("Unsupported document action", documentActionErrorOpenAPIResponse{}), 500: resp("Document action could not be saved", documentActionErrorOpenAPIResponse{}), 502: resp("Document action service failed", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/workflow-authoring/v1/drafts", Summary: "Create an idempotent authoring draft with durable task source", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(workflow.CreateAuthoringDraftRequest{}, true), Responses: map[int]openAPIResponse{200: {Description: "Saved draft and optional diagnostics"}, 409: {Description: "Creation key conflict"}}},
		{Method: "PUT", Path: "/workflow-authoring/v1/drafts/{draft_id}/files", Summary: "Atomically update related draft files at an expected version", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(workflow.UpdateAuthoringDraftFilesRequest{}, true), Responses: map[int]openAPIResponse{200: {Description: "Saved draft and optional version-bound diagnostics"}, 409: {Description: "Draft version conflict"}}},
		{Method: "POST", Path: "/workflow-authoring/v1/drafts/{draft_id}:start", Summary: "Start an unpublished generated workflow with an editable initial version", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(workflow.StartGeneratedWorkflowRequest{}, true), Responses: map[int]openAPIResponse{
			200: resp("Generated conversation workflow", generatedWorkflowStartResponse{}), 400: {Description: "Disabled workflow or invalid draft"}, 403: {Description: "Conversation is unavailable"}, 404: {Description: "Draft or conversation not found"}, 409: {Description: "Draft or start request changed"},
		}},
		{Method: "GET", Path: "/workflow-sessions/{session_id}/slots", Summary: "Read Workflow artifacts with document descriptors", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Workflow artifact read result", workflowSlotsReadResponse{})}},
		{Method: "GET", Path: "/workflow-sessions/{session_id}", Summary: "Read Workflow artifacts with document descriptors", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Workflow artifact read result", workflowSessionReadResponse{})}},
		{Method: "GET", Path: "/conversations/{conversation_id}/workflow-sessions:active", Summary: "Read Workflow artifacts with document descriptors", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Workflow artifact read result", workflowSessionReadResponse{})}},
		{Method: "GET", Path: "/conversations/{conversation_id}/workflow-sessions:latest", Summary: "Read Workflow artifacts with document descriptors", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Workflow artifact read result", workflowSessionReadResponse{})}},
		{Method: "GET", Path: "/workflow-sessions/{session_id}/artifacts", Summary: "Read Workflow artifacts with document descriptors", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Workflow artifact read result", workflowArtifactListReadResponse{})}},
		{Method: "GET", Path: "/document-publications/{operation_id}", Summary: "Read an owned publication outcome", Tags: []string{"workflow"}, PathParams: documentPublicationPath{}, Responses: map[int]openAPIResponse{200: resp("Publication status", documentPublicationReadResponse{}), 404: resp("Publication not found", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/workflow-artifacts/{artifact_id}/image-exports", Summary: "Prepare images referenced by the current document snapshot", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(workflow.DocumentImageExportRequest{}, true), Responses: map[int]openAPIResponse{200: resp("Image export accepted", documentImageExportResponse{}), 400: resp("Invalid snapshot", documentActionErrorOpenAPIResponse{}), 403: resp("Permission denied", documentActionErrorOpenAPIResponse{}), 409: resp("Document changed", documentActionErrorOpenAPIResponse{}), 422: resp("No downloadable images", documentActionErrorOpenAPIResponse{}), 429: resp("Too many exports", documentActionErrorOpenAPIResponse{})}},
		{Method: "GET", Path: "/workflow-artifacts/{artifact_id}/image-exports/{export_id}", Summary: "Read owned image export progress and individual outcomes", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Image export", documentImageExportResponse{}), 404: resp("Export not found", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/workflow-artifacts/{artifact_id}/image-exports/{export_id}:retry", Summary: "Retry missing images without changing the captured document", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Image export accepted", documentImageExportResponse{}), 404: resp("Export not found", documentActionErrorOpenAPIResponse{}), 410: resp("Export expired", documentActionErrorOpenAPIResponse{})}},
		{Method: "GET", Path: "/workflow-artifacts/{artifact_id}/image-exports/{export_id}/files/{file_id}", Summary: "Download an owned image archive or original image", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: {Description: "Image or ZIP attachment", ContentType: "application/octet-stream", Schema: schemaSource{Inline: map[string]any{"type": "string", "format": "binary"}}}, 404: resp("File not found", documentActionErrorOpenAPIResponse{}), 410: resp("Export expired", documentActionErrorOpenAPIResponse{})}},
		{Method: "GET", Path: "/document-providers/obsidian/status", Summary: "Inspect configured Obsidian vault availability on the executor", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Obsidian availability", publicationTargetCheckResponse{}), 502: resp("Executor unavailable", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/workflow-artifacts/{artifact_id}/publications:preflight", Summary: "Check saved document destinations without writing documents", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(workflow.DocumentPublicationGroupRequest{}, true), Responses: map[int]openAPIResponse{200: resp("Target checks", publicationPreflightResponse{}), 409: resp("Document changed", documentActionErrorOpenAPIResponse{}), 422: resp("Target invalid", documentActionErrorOpenAPIResponse{})}},
		{Method: "GET", Path: "/workflow-artifacts/{artifact_id}/publications", Summary: "Read current per-platform synchronization state and confirmed preferences", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Publication targets", documentPublicationGroupResponse{}), 404: resp("Artifact not found", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/workflow-artifacts/{artifact_id}/publications", Summary: "Confirm publication of the current saved document to independent targets", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(workflow.DocumentPublicationGroupRequest{}, true), Responses: map[int]openAPIResponse{200: resp("Accepted publication", documentPublicationGroupResponse{}), 400: resp("Invalid targets", documentActionErrorOpenAPIResponse{}), 409: resp("Document or publication changed", documentActionErrorOpenAPIResponse{}), 422: resp("Target unsupported", documentActionErrorOpenAPIResponse{})}},
		{Method: "GET", Path: "/workflow-artifacts/{artifact_id}/publication", Summary: "Find the blocking or latest owned document publication", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Publication lookup", documentPublicationLookupResponse{}), 404: resp("Artifact not found", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/document-publications/{operation_id}:recover", Summary: "Recover local publication tracking without repeating a provider write", Tags: []string{"workflow"}, PathParams: documentPublicationPath{}, RequestBody: jsonBodyOf(workflow.DocumentPublicationRecoveryRequest{}, true), Responses: map[int]openAPIResponse{200: resp("Recovered publication status", documentPublicationReadResponse{}), 400: resp("Explicit recovery confirmation required", documentActionErrorOpenAPIResponse{}), 404: resp("Publication not found", documentActionErrorOpenAPIResponse{}), 409: resp("Publication state changed", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/document-publications/{operation_id}:cancel", Summary: "Cancel a publication before its external write", Tags: []string{"workflow"}, PathParams: documentPublicationPath{}, Responses: map[int]openAPIResponse{200: resp("Canceled publication", documentPublicationReadResponse{}), 404: resp("Publication not found", documentActionErrorOpenAPIResponse{}), 409: resp("Write already started", documentActionErrorOpenAPIResponse{})}},
		{Method: "POST", Path: "/document-publications/{operation_id}:retry-local", Summary: "Save a confirmed publication without repeating the provider write", Tags: []string{"workflow"}, PathParams: documentPublicationPath{}, Responses: map[int]openAPIResponse{200: resp("Saved publication", documentPublicationResultResponse{}), 404: resp("Publication not found", documentActionErrorOpenAPIResponse{}), 409: resp("Local baseline changed", documentActionErrorOpenAPIResponse{}), 500: resp("Local persistence failed", documentActionErrorOpenAPIResponse{})}},
		{Method: "PATCH", Path: "/workflow-artifacts/{artifact_id}", Summary: "Save an Artifact with revision and draft preconditions", Tags: []string{"workflow"}, RequestBody: jsonBodyOf(documentArtifactPatchRequest{}, true), Responses: map[int]openAPIResponse{200: resp("Saved artifact", workflowArtifactReadResponse{}), 400: resp("Draft baseline required", documentActionErrorOpenAPIResponse{}), 409: resp("Artifact baseline changed", documentActionErrorOpenAPIResponse{})}},
		{Method: "GET", Path: "/workflow-artifacts/{artifact_id}", Summary: "Read Workflow artifacts with document descriptors", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Workflow artifact read result", workflowArtifactReadResponse{})}},
		{Method: "GET", Path: "/workflow-sessions/{session_id}/slots/{slot_id}/items/idx/{list_index}/versions", Summary: "Read Workflow artifacts with document descriptors", Tags: []string{"workflow"}, Responses: map[int]openAPIResponse{200: resp("Workflow artifact read result", workflowSlotVersionsReadResponse{})}},
		{
			Method:      "PATCH",
			Path:        "/workflow-sessions/{session_id}/slots/{slot_id}/items/idx/{list_index}",
			Summary:     "Save a Workflow slot item draft or checkpoint",
			Tags:        []string{"workflow"},
			PathParams:  artifactActionPathParams{},
			RequestBody: jsonBodyOf(slotItemPatchOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Workflow slot item save result")},
		},
		{
			Method:      "POST",
			Path:        "/workflow-sessions/{session_id}/slots/{slot_id}/items/idx/{list_index}:action-preview",
			Summary:     "Preview a Workflow-owned artifact action",
			Tags:        []string{"workflow"},
			PathParams:  artifactActionPathParams{},
			RequestBody: jsonBodyOf(artifactActionPreviewOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Artifact action preview")},
		},
		{
			Method:      "POST",
			Path:        "/workflow-sessions/{session_id}/slots/{slot_id}/items/idx/{list_index}:action-execute",
			Summary:     "Execute a Workflow-owned artifact action",
			Tags:        []string{"workflow"},
			PathParams:  artifactActionPathParams{},
			RequestBody: jsonBodyOf(artifactActionPreviewOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Artifact action execute result")},
		},
		{
			Method:      "POST",
			Path:        "/workflow-sessions/{session_id}/writer-document:save",
			Summary:     "Save an edited Writer document draft or checkpoint",
			Tags:        []string{"workflow", "writer"},
			PathParams:  writerDocumentWriteBackPathParams{},
			RequestBody: jsonBodyOf(writerDocumentSaveOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Writer document save result")},
		},
		{
			Method:      "POST",
			Path:        "/workflow-sessions/{session_id}/slots/{slot_id}/items/idx/{list_index}:sync-writer-document",
			Summary:     "Sync an edited WriterDocument to its cloud provider",
			Tags:        []string{"workflow", "writer"},
			PathParams:  writerDocumentSyncPathParams{},
			RequestBody: jsonBodyOf(writerDocumentSyncOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("WriterDocument sync result")},
		},
		{
			Method:      "POST",
			Path:        "/workflow-sessions/{session_id}/writer-document:write-back",
			Summary:     "Write the active WriterDocument back to its cloud provider",
			Tags:        []string{"workflow", "writer"},
			PathParams:  writerDocumentWriteBackPathParams{},
			RequestBody: jsonBodyOf(writerDocumentWriteBackOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("WriterDocument write-back result")},
		},
		{
			Method: "GET", Path: "/knowledge/options", Summary: "Available knowledge configuration and upload limits", Tags: []string{"datasets"}, Responses: map[int]openAPIResponse{200: evoJSONResp("Knowledge options")},
		},
		{
			Method:      "GET",
			Path:        "/datasets",
			Summary:     "Dataset list",
			Tags:        []string{"datasets"},
			QueryParams: datasetQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Dataset list", doc.ListDatasetsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets",
			Summary:     "Create dataset",
			Tags:        []string{"datasets"},
			QueryParams: createDatasetQueryParams{},
			RequestBody: jsonBodyOf(doc.Dataset{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Created dataset", doc.Dataset{})},
		},
		{
			Method:     "GET",
			Path:       "/datasets/{dataset}",
			Summary:    "Get dataset",
			Tags:       []string{"datasets"},
			PathParams: datasetPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Dataset details", doc.Dataset{})},
		},
		{
			Method:      "PATCH",
			Path:        "/datasets/{dataset}",
			Summary:     "Update dataset",
			Tags:        []string{"datasets"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.Dataset{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Updated dataset", doc.Dataset{})},
		},
		{
			Method:     "DELETE",
			Path:       "/datasets/{dataset}",
			Summary:    "Delete dataset",
			Tags:       []string{"datasets"},
			PathParams: datasetPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Cleanup submission", doc.ResourceOperationResult{})},
		},
		{
			Method: "GET", Path: "/datasets/{dataset}/deletion", Summary: "Get dataset cleanup progress", Tags: []string{"datasets"}, PathParams: datasetPathParams{},
			Responses: map[int]openAPIResponse{200: resp("Cleanup progress", doc.DatasetDeletionProgress{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}:setDefault",
			Summary:     "Set as default dataset",
			Tags:        []string{"datasets"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.SetDefaultDatasetRequest{}, true),
			Responses:   map[int]openAPIResponse{200: refResp("Set successfully", "EmptyObject")},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}:unsetDefault",
			Summary:     "Unset default dataset",
			Tags:        []string{"datasets"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.UnsetDefaultDatasetRequest{}, true),
			Responses:   map[int]openAPIResponse{200: refResp("Unset successfully", "EmptyObject")},
		},
		{
			Method:    "GET",
			Path:      "/data-sources/local-fs-chat-setting",
			Summary:   "Get local filesystem chat setting",
			Tags:      []string{"data-sources"},
			Responses: map[int]openAPIResponse{200: resp("Local filesystem chat setting", localFSChatSettingOpenAPIResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/data-sources/local-fs-chat-setting",
			Summary:     "Update local filesystem chat setting",
			Tags:        []string{"data-sources"},
			RequestBody: jsonBodyOf(localFSChatSettingOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated local filesystem chat setting", localFSChatSettingOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/data-sources/database-connections",
			Summary:   "List database connections",
			Tags:      []string{"data-sources"},
			Responses: map[int]openAPIResponse{200: resp("Database connection list", datasource.ListDatabaseConnectionsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/data-sources/database-connections",
			Summary:     "Create database connection",
			Tags:        []string{"data-sources"},
			RequestBody: jsonBodyOf(datasource.DatabaseConnectionRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created database connection", datasource.DatabaseConnectionResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/data-sources/database-connections/{connection}",
			Summary:    "Get database connection",
			Tags:       []string{"data-sources"},
			PathParams: databaseConnectionPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Database connection", datasource.DatabaseConnectionResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/data-sources/database-connections/{connection}",
			Summary:     "Update database connection",
			Tags:        []string{"data-sources"},
			PathParams:  databaseConnectionPathParams{},
			RequestBody: jsonBodyOf(datasource.UpdateDatabaseConnectionRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated database connection", datasource.DatabaseConnectionResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/data-sources/database-connections/{connection}",
			Summary:    "Delete database connection",
			Tags:       []string{"data-sources"},
			PathParams: databaseConnectionPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Deleted database connection", deleteDatabaseConnectionOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/builtin-skills",
			Summary:     "List builtin directory skills",
			Description: "Lists immutable built-in templates and their installation state for the current user.",
			Tags:        []string{"skills"},
			Responses:   map[int]openAPIResponse{200: resp("Builtin skill list", builtinSkillListOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/data-sources/database-connections/{connection}:check",
			Summary:    "Check database connection",
			Tags:       []string{"data-sources"},
			PathParams: databaseConnectionPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Database connection check result", datasource.CheckDatabaseConnectionResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/data-sources/database-connections/{connection}:secret",
			Summary:    "Get database connection secret",
			Tags:       []string{"data-sources"},
			PathParams: databaseConnectionPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Database connection secret", datasource.DatabaseConnectionSecretResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/eval-sets",
			Summary:     "List eval sets",
			Tags:        []string{"eval-sets"},
			QueryParams: evalset.ListEvalSetsQuery{},
			Responses:   map[int]openAPIResponse{200: resp("Eval set list", evalset.ListEvalSetsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/eval-sets",
			Summary:     "Create eval set",
			Tags:        []string{"eval-sets"},
			RequestBody: jsonBodyOf(evalset.CreateEvalSetRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created eval set", evalset.EvalSetResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/eval-sets/datasets",
			Summary:   "List eval set dataset options",
			Tags:      []string{"eval-sets"},
			Responses: map[int]openAPIResponse{200: resp("Dataset options", evalset.DatasetOptionsResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/eval-sets/question-types",
			Summary:   "List eval set question type options",
			Tags:      []string{"eval-sets"},
			Responses: map[int]openAPIResponse{200: resp("Question type options", evalset.QuestionTypeOptionsResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/eval-set-import-templates/{file_type}",
			Summary:    "Download eval set import template",
			Tags:       []string{"eval-set-imports"},
			PathParams: evalset.ImportTemplatePathParams{},
			Responses: map[int]openAPIResponse{200: {
				Description: "Import template file",
				ContentType: "application/octet-stream",
				Schema: schemaSource{Inline: map[string]any{
					"type":   "string",
					"format": "binary",
				}},
			}},
		},
		{
			Method:      "POST",
			Path:        "/eval-sets/imports:preview",
			Summary:     "Preview eval set import",
			Tags:        []string{"eval-set-imports"},
			RequestBody: multipartBodyOf(evalSetImportPreviewOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Eval set import preview", evalset.ImportPreviewResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/eval-sets:import",
			Summary:     "Create eval set by import",
			Tags:        []string{"eval-set-imports"},
			RequestBody: jsonBodyOf(evalset.CreateEvalSetByImportRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created eval set import task", evalset.CreateEvalSetByImportResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/eval-set-import-tasks/{task_id}",
			Summary:    "Get eval set import task",
			Tags:       []string{"eval-set-imports"},
			PathParams: evalset.EvalSetImportTaskPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Eval set import task", evalset.EvalSetImportTaskResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/eval-sets/{eval_set_id}/question-types",
			Summary:     "List eval set question types",
			Tags:        []string{"eval-set-items"},
			PathParams:  evalset.EvalSetPathParams{},
			QueryParams: evalset.ListEvalSetQuestionTypesQuery{},
			Responses:   map[int]openAPIResponse{200: resp("Question type options", evalset.QuestionTypeOptionsResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/eval-sets/{eval_set_id}/items:invalidReferences",
			Summary:     "List eval set items with invalid references",
			Tags:        []string{"eval-set-items"},
			PathParams:  evalset.EvalSetPathParams{},
			QueryParams: evalset.ListEvalSetItemsQuery{},
			Responses:   map[int]openAPIResponse{200: resp("Invalid reference eval set item list", evalset.ListEvalSetItemsResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/eval-sets/{eval_set_id}/items",
			Summary:     "List eval set items",
			Tags:        []string{"eval-set-items"},
			PathParams:  evalset.EvalSetPathParams{},
			QueryParams: evalset.ListEvalSetItemsQuery{},
			Responses:   map[int]openAPIResponse{200: resp("Eval set item list", evalset.ListEvalSetItemsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/eval-sets/{eval_set_id}/imports",
			Summary:     "Append eval set import",
			Tags:        []string{"eval-set-imports"},
			PathParams:  evalset.EvalSetPathParams{},
			RequestBody: jsonBodyOf(evalset.AppendEvalSetImportRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Appended eval set import task", evalset.AppendEvalSetImportResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/eval-sets/{eval_set_id}/items",
			Summary:     "Create eval set item",
			Tags:        []string{"eval-set-items"},
			PathParams:  evalset.EvalSetPathParams{},
			RequestBody: jsonBodyOf(evalset.CreateEvalSetItemRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created eval set item", evalset.EvalSetItemResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/eval-sets/{eval_set_id}/items:batchDelete",
			Summary:     "Batch delete eval set items",
			Tags:        []string{"eval-set-items"},
			PathParams:  evalset.EvalSetPathParams{},
			RequestBody: jsonBodyOf(evalset.BatchDeleteEvalSetItemsRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Deleted eval set items", evalset.BatchDeleteEvalSetItemsResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/eval-sets/{eval_set_id}/items/{item_id}",
			Summary:     "Update eval set item",
			Tags:        []string{"eval-set-items"},
			PathParams:  evalset.EvalSetItemPathParams{},
			RequestBody: jsonBodyOf(evalset.UpdateEvalSetItemRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated eval set item", evalset.EvalSetItemResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/eval-sets/{eval_set_id}/items/{item_id}",
			Summary:    "Delete eval set item",
			Tags:       []string{"eval-set-items"},
			PathParams: evalset.EvalSetItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Deleted eval set item", evalset.DeleteEvalSetItemResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/eval-sets/{eval_set_id}",
			Summary:    "Get eval set",
			Tags:       []string{"eval-sets"},
			PathParams: evalset.EvalSetPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Eval set details", evalset.EvalSetResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/eval-sets/{eval_set_id}",
			Summary:     "Update eval set",
			Tags:        []string{"eval-sets"},
			PathParams:  evalset.EvalSetPathParams{},
			RequestBody: jsonBodyOf(evalset.UpdateEvalSetRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated eval set", evalset.EvalSetResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/eval-sets/{eval_set_id}",
			Summary:    "Delete eval set",
			Tags:       []string{"eval-sets"},
			PathParams: evalset.EvalSetPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Deleted eval set", evalset.DeleteEvalSetResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/datasets/{dataset}/documents",
			Summary:     "Document list",
			Tags:        []string{"documents"},
			PathParams:  datasetPathParams{},
			QueryParams: listDocumentsQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Document list", doc.ListDocumentsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/documents",
			Summary:     "Create document",
			Tags:        []string{"documents"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.Doc{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Created document", doc.Doc{})},
		},
		{
			Method:     "GET",
			Path:       "/datasets/{dataset}/documents/{document}",
			Summary:    "Get document",
			Tags:       []string{"documents"},
			PathParams: documentPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Document details", doc.Doc{})},
		},
		{
			Method:      "PATCH",
			Path:        "/datasets/{dataset}/documents/{document}",
			Summary:     "Update document",
			Tags:        []string{"documents"},
			PathParams:  documentPathParams{},
			RequestBody: jsonBodyOf(doc.Doc{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Updated document", doc.Doc{})},
		},
		{
			Method:     "DELETE",
			Path:       "/datasets/{dataset}/documents/{document}",
			Summary:    "Delete document",
			Tags:       []string{"documents"},
			PathParams: documentPathParams{},
			Responses:  map[int]openAPIResponse{200: refResp("Deleted successfully", "EmptyObject")},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/documents:search",
			Summary:     "Search documents",
			Tags:        []string{"documents"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.SearchDocumentsRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Document search results", doc.ListDocumentsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/documents:listByDatasets",
			Summary:     "List documents by datasets",
			Tags:        []string{"documents"},
			RequestBody: jsonBodyOf(doc.ListDatasetDocumentsRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Dataset document list", doc.ListDocumentsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/documents:search",
			Summary:     "textSearch documents",
			Tags:        []string{"documents"},
			RequestBody: jsonBodyOf(doc.SearchDocumentsRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("textDocument search results", doc.ListDocumentsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/system-query/documents:aggregate",
			Summary:     "Aggregate documents",
			Tags:        []string{"documents"},
			RequestBody: jsonBodyOf(doc.AggregateDocumentsRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Document aggregate results", doc.AggregateDocumentsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}:batchDelete",
			Summary:     "BatchDelete document",
			Tags:        []string{"documents"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.BatchDeleteDocumentRequest{}, true),
			Responses:   map[int]openAPIResponse{200: refResp("Deleted successfully", "EmptyObject")},
		},
		{
			Method:      "GET",
			Path:        "/datasets/{dataset}/tasks",
			Summary:     "Task list",
			Tags:        []string{"tasks"},
			PathParams:  datasetPathParams{},
			QueryParams: listTasksQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Task list", doc.ListTasksResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/tasks",
			Summary:     "Create task",
			Tags:        []string{"tasks"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.CreateTaskRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created task", doc.CreateTasksResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/tasks:search",
			Summary:     "Search tasks by task ID",
			Tags:        []string{"tasks"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.SearchTasksRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Task search results", doc.ListTasksResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/datasets/{dataset}/tasks/{task}",
			Summary:    "Get task",
			Tags:       []string{"tasks"},
			PathParams: taskPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Task details", doc.TaskResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/datasets/{dataset}/tasks/{task}",
			Summary:    "Delete task",
			Tags:       []string{"tasks"},
			PathParams: taskPathParams{},
			Responses:  map[int]openAPIResponse{200: refResp("Deleted successfully", "EmptyObject")},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/tasks:start",
			Summary:     "Start task",
			Tags:        []string{"tasks"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.StartTaskRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Start result", doc.StartTasksResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/tasks/{task}:resume",
			Summary:     "Resume task",
			Tags:        []string{"tasks"},
			PathParams:  taskPathParams{},
			RequestBody: jsonBodyOf(doc.ResumeTaskRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Resume result", doc.StartTasksResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/tasks/{task}:suspend",
			Summary:     "Suspend task",
			Tags:        []string{"tasks"},
			PathParams:  taskPathParams{},
			RequestBody: jsonBodyOf(doc.SuspendJobRequest{}, true),
			Responses:   map[int]openAPIResponse{200: refResp("Suspended successfully", "EmptyObject")},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/uploads:checkHashes",
			Summary:     "Check reusable file hashes",
			Tags:        []string{"tasks"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.CheckFileHashesRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Missing file hashes", doc.CheckFileHashesResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/uploads:initUpload",
			Summary:     "Initialize dataset upload",
			Tags:        []string{"tasks"},
			PathParams:  datasetPathParams{},
			RequestBody: jsonBodyOf(doc.InitUploadRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Upload initialization result", doc.InitUploadResponse{})},
		},
		{
			Method:  "PUT",
			Path:    "/datasets/{dataset}/uploads/{upload_id}/parts/{part_number}",
			Summary: "UploadDatasettext",
			Tags:    []string{"tasks"},
			PathParams: struct {
				Dataset    string `path:"dataset"`
				UploadID   string `path:"upload_id"`
				PartNumber string `path:"part_number"`
			}{},
			RequestBody: &openAPIBody{Required: true, ContentType: "application/octet-stream", Schema: schemaSource{Inline: map[string]any{"type": "string", "format": "binary"}}},
			Responses:   map[int]openAPIResponse{200: refResp("Part upload result", "UploadPartResponse")},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/uploads/{upload_id}:complete",
			Summary:     "Complete upload",
			Tags:        []string{"tasks"},
			PathParams:  uploadPathParams{},
			RequestBody: jsonBodyOf(doc.CompleteUploadRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Complete uploadtext", doc.CompleteUploadResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/datasets/{dataset}/uploads/{upload_id}:abort",
			Summary:     "Abort upload",
			Tags:        []string{"tasks"},
			PathParams:  uploadPathParams{},
			RequestBody: jsonBodyOf(doc.AbortUploadRequest{}, false),
			Responses:   map[int]openAPIResponse{200: refResp("Abort uploadtext", "AbortUploadResponse")},
		},
		{
			Method:      "POST",
			Path:        "/temp/uploads:initUpload",
			Summary:     "Initialize temp multipart upload",
			Tags:        []string{"uploads"},
			RequestBody: jsonBodyOf(doc.InitUploadRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Upload initialization result", doc.InitUploadResponse{})},
		},
		{
			Method:  "PUT",
			Path:    "/temp/uploads/{upload_id}/parts/{part_number}",
			Summary: "Upload temp filetext",
			Tags:    []string{"uploads"},
			PathParams: struct {
				UploadID   string `path:"upload_id"`
				PartNumber string `path:"part_number"`
			}{},
			RequestBody: &openAPIBody{Required: true, ContentType: "application/octet-stream", Schema: schemaSource{Inline: map[string]any{"type": "string", "format": "binary"}}},
			Responses:   map[int]openAPIResponse{200: refResp("Part upload result", "UploadPartResponse")},
		},
		{
			Method:  "POST",
			Path:    "/temp/uploads/{upload_id}:complete",
			Summary: "textUpload",
			Tags:    []string{"uploads"},
			PathParams: struct {
				UploadID string `path:"upload_id"`
			}{},
			RequestBody: jsonBodyOf(doc.CompleteUploadRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Complete uploadtext", doc.CompleteUploadResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills",
			Summary:     "List skills",
			Tags:        []string{"skills"},
			QueryParams: installedSkillListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill list", skillListOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/skills/tags",
			Summary:   "List skill tags",
			Tags:      []string{"skills"},
			Responses: map[int]openAPIResponse{200: resp("Skill tag list", skillTagsOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/skills/maintenance-task",
			Summary:   "Get current user's active Skill maintenance task",
			Tags:      []string{"skills"},
			Responses: map[int]openAPIResponse{200: resp("Skill maintenance task status", skillMaintenanceStatusOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/skills/categories",
			Summary:   "List skill categories",
			Tags:      []string{"skills"},
			Responses: map[int]openAPIResponse{200: resp("Skill category list", skillCategoriesOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skill-review:when-to-use-choice",
			Summary:     "Retired description-based invocation choices",
			Description: "Always returns HTTP 410. Use PATCH /skills/{skill_id} with call_mode to control invocation; descriptions are never changed by this endpoint.",
			Tags:        []string{"skills"},
			Responses:   map[int]openAPIResponse{410: {Description: "Endpoint retired; update the skill calling mode instead"}},
		},
		{
			Method:      "POST",
			Path:        "/skill_organize",
			Summary:     "Submit skill organize task",
			Description: "Submits 2 to 20 internal SkillV2 files for organization. Light mode is the default and changes descriptions and search metadata only; deep mode also permits refactoring, merging and deduplication. The task runs asynchronously in the algorithm service.",
			Tags:        []string{"skills"},
			RequestBody: jsonBodyOf(skillOrganizeOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill organize task accepted", skillOrganizeOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skill_organize/approvals",
			Summary:     "List completed skill organize approvals",
			Description: "Returns pending, stale and accepted plan items once the organize task finishes writing, including item-level approval errors.",
			Tags:        []string{"skills"},
			Responses:   map[int]openAPIResponse{200: resp("Skill organize approvals", skillOrganizeApprovalListOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skill_organize/approvals:resolve",
			Summary:     "Accept, reject, or revoke skill organize items",
			Description: "Applies one plan item at a time. A merge updates the target skill and removes its source skills together. Reject discards a pending item. Revoke restores an accepted item when no later edit exists.",
			Tags:        []string{"skills"},
			RequestBody: jsonBodyOf(skillOrganizeApprovalResolveOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill organize approval results", skillOrganizeApprovalResolveOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skill-organize/tasks",
			Summary:     "List current user's Skill organize tasks",
			Tags:        []string{"skills"},
			QueryParams: skillReviewTaskListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill organize task list", skillReviewTaskListOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills",
			Summary:     "Create directory skill",
			Description: "Creates one directory-based skill from an uploaded ZIP or URL. The package must contain SKILL.md. Valid frontmatter metadata takes precedence. For URL imports, request name and description are fallbacks when frontmatter fields are missing; uploaded ZIP imports derive metadata from the package. URL and ZIP imports use category external.",
			Tags:        []string{"skills"},
			RequestBody: jsonBodyOf(skillCreateManagedOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created skill", skillCreateOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/builtin-skills/{builtin_skill_uid}:enable",
			Summary:    "Enable builtin directory skill",
			Tags:       []string{"skills"},
			PathParams: builtinSkillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Enabled builtin skill", skillDetailOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}/distribution-upgrade",
			Summary:    "Get builtin Skill distribution upgrade status",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Distribution upgrade status", skillDistributionUpgradeStatusOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}/distribution-upgrade:prepare",
			Summary:     "Prepare a three-way builtin Skill distribution upgrade draft",
			Description: "Merges the installed distribution base, current user Head, and latest builtin package. The candidate is staged in the existing Skill draft/review workflow.",
			Tags:        []string{"skills"},
			PathParams:  skillPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Prepared distribution upgrade", skillDistributionUpgradePrepareOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}",
			Summary:    "Get directory skill details",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill details", skillDetailOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/skills/{skill_id}",
			Summary:     "Update directory skill",
			Description: "Partially updates skill metadata. When source is present, the whole directory is replaced from an uploaded ZIP or URL after draft conflict checks.",
			Tags:        []string{"skills"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillUpdateManagedOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated skill", skillWriteOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/skills/{skill_id}",
			Summary:     "Move skill to trash",
			Description: "Logically deletes a skill by moving it to the recycle bin.",
			Tags:        []string{"skills"},
			PathParams:  skillPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Moved skill to trash", skillDeleteOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills:trash",
			Summary:     "List trashed skills",
			Description: "Lists skills in the current user's recycle bin.",
			Tags:        []string{"skills"},
			QueryParams: skillListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Trashed skill list", skillListOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/skills:trash",
			Summary:     "Empty skill trash",
			Description: "Permanently deletes every skill in the current user's recycle bin.",
			Tags:        []string{"skills"},
			Responses:   map[int]openAPIResponse{200: resp("Emptied skill trash", skillEmptyTrashOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skills/{skill_id}:trash",
			Summary:    "Move skill to trash",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Moved skill to trash", skillDeleteOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skills/{skill_id}:restore",
			Summary:    "Restore skill from trash",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Restored skill", skillRestoreOpenAPIResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/skills/{skill_id}:purge",
			Summary:    "Permanently delete trashed skill",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Purged skill", skillPurgeOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}/tree",
			Summary:    "Get skill tree",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill tree", skillTreeNodeOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}/file",
			Summary:     "Read skill file",
			Tags:        []string{"skills"},
			PathParams:  skillPathParams{},
			QueryParams: skillFileQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill file", skillFileOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}/fs/list",
			Summary:     "List skill directory entries",
			Tags:        []string{"skill-fs"},
			PathParams:  skillPathParams{},
			QueryParams: skillFSQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill directory entries", skillFSListOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}/fs/info",
			Summary:     "Get skill path info",
			Tags:        []string{"skill-fs"},
			PathParams:  skillPathParams{},
			QueryParams: skillFileQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill path info", skillTreeNodeOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}/fs/exists",
			Summary:     "Check skill path exists",
			Tags:        []string{"skill-fs"},
			PathParams:  skillPathParams{},
			QueryParams: skillFileQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill path exists", skillExistsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}/fs/content",
			Summary:     "Read skill file content",
			Tags:        []string{"skill-fs"},
			PathParams:  skillPathParams{},
			QueryParams: skillFileQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill file content", skillFileOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}/fs/download",
			Summary:     "Download skill file",
			Tags:        []string{"skill-fs"},
			PathParams:  skillPathParams{},
			QueryParams: skillFileQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill file download", skillFileOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}/draft/exists",
			Summary:    "Check skill draft exists",
			Tags:       []string{"skill-drafts"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill draft state", skillDraftStateOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}/draft/status",
			Summary:    "Get skill draft status",
			Tags:       []string{"skill-drafts"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill draft status", skillDraftStatusOpenAPIResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/skills/{skill_id}/draft/fs/text",
			Summary:     "Write text file to skill draft",
			Tags:        []string{"skill-drafts"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillDraftWriteTextOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill draft mutation", skillDraftMutationOpenAPIResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/skills/{skill_id}/draft/fs/upload",
			Summary:     "Write uploaded file to skill draft",
			Tags:        []string{"skill-drafts"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillDraftUploadOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill draft mutation", skillDraftMutationOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}/draft/fs/dir",
			Summary:     "Create directory in skill draft",
			Tags:        []string{"skill-drafts"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillDraftMkdirOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill draft mutation", skillDraftMutationOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/skills/{skill_id}/draft/fs/path",
			Summary:     "Delete path from skill draft",
			Tags:        []string{"skill-drafts"},
			PathParams:  skillPathParams{},
			QueryParams: skillFSQueryParams{},
			RequestBody: jsonBodyOf(skillDraftDeleteOpenAPIRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Skill draft mutation", skillDraftMutationOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}/draft/fs/move",
			Summary:     "Move path in skill draft",
			Tags:        []string{"skill-drafts"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillDraftMoveOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill draft mutation", skillDraftMutationOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}/commit",
			Summary:     "Commit skill draft",
			Tags:        []string{"skill-revisions"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillCommitOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Committed skill draft", skillCommitOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}/revisions",
			Summary:    "List skill revisions",
			Tags:       []string{"skill-revisions"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill revisions", skillRevisionListOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}/revisions/{revision_id}",
			Summary:    "Get skill revision",
			Tags:       []string{"skill-revisions"},
			PathParams: skillRevisionPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill revision", skillRevisionOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}/revisions/{revision_id}/tree",
			Summary:    "Get skill revision tree",
			Tags:       []string{"skill-revisions"},
			PathParams: skillRevisionPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill revision tree", skillTreeNodeOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}/revisions/{revision_id}/file",
			Summary:     "Read skill revision file",
			Tags:        []string{"skill-revisions"},
			PathParams:  skillRevisionPathParams{},
			QueryParams: skillFileQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill revision file", skillFileOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}/rollback/preview",
			Summary:     "Preview skill rollback",
			Tags:        []string{"skill-revisions"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillRollbackOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill rollback preview", skillRollbackPreviewOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}/rollback",
			Summary:     "Rollback skill",
			Tags:        []string{"skill-revisions"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillRollbackOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Rolled back skill", skillRollbackOpenAPIResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/skills/{skill_id}/revisions/{revision_id}",
			Summary:    "Delete skill revision",
			Tags:       []string{"skill-revisions"},
			PathParams: skillRevisionPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Deleted skill revision", skillDeleteOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}:generate",
			Summary:     "Generate skill draft",
			Tags:        []string{"skills"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(skillGenerateOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Generated skill draft", skillGenerateOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skills/{skill_id}:draft-preview",
			Summary:    "Preview skill draft diff",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill draft preview", skillDraftPreviewOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skills/{skill_id}:confirm",
			Summary:    "Confirm skill draft",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Confirmed skill", skillDetailOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skills/{skill_id}:discard",
			Summary:    "Discard skill draft",
			Tags:       []string{"skills"},
			PathParams: skillPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Discarded skill draft", skillDiscardOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skills/{skill_id}:share",
			Summary:     "Share skill",
			Tags:        []string{"skill-shares"},
			PathParams:  skillPathParams{},
			RequestBody: jsonBodyOf(shareSkillOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created share task", skillShareCreateOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skills/{skill_id}:shares",
			Summary:     "List latest skill share status by target user",
			Tags:        []string{"skill-shares"},
			PathParams:  skillPathParams{},
			QueryParams: shareListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Skill share targets", skillShareTargetsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skill-shares/incoming",
			Summary:     "List incoming skill shares",
			Tags:        []string{"skill-shares"},
			QueryParams: shareListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Incoming share list", skillShareListOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skill-shares/outgoing",
			Summary:     "List outgoing skill shares",
			Tags:        []string{"skill-shares"},
			QueryParams: shareListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Outgoing share list", skillShareListOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skill-shares/{share_item_id}",
			Summary:    "Get skill share item",
			Tags:       []string{"skill-shares"},
			PathParams: shareItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Skill share detail", skillShareDetailOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skill-shares/{share_item_id}:accept",
			Summary:    "Accept skill share",
			Tags:       []string{"skill-shares"},
			PathParams: shareItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Accepted share", skillShareAcceptOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skill-shares/{share_item_id}:reject",
			Summary:    "Reject skill share",
			Tags:       []string{"skill-shares"},
			PathParams: shareItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Rejected share", skillShareRejectOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skill-diff/tree",
			Summary:     "Compare skill trees",
			Tags:        []string{"skill-diff"},
			RequestBody: jsonBodyOf(diffOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill tree diff", diffTreeOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skill-diff/file",
			Summary:     "Compare skill file",
			Tags:        []string{"skill-diff"},
			RequestBody: jsonBodyOf(diffOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Skill file diff", diffFileOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/skill-market",
			Summary:     "List published market skills",
			Tags:        []string{"skill-market"},
			QueryParams: skillListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Market skill list", marketListOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/skill-market/tags",
			Summary:   "List published market skill tags",
			Tags:      []string{"skill-market"},
			Responses: map[int]openAPIResponse{200: resp("Market skill tag list", marketTagsOpenAPIResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/skill-market/{market_item_id}",
			Summary:    "Get market skill details",
			Tags:       []string{"skill-market"},
			PathParams: marketItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Market skill item", marketItemOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skill-market:install",
			Summary:     "Install skill from market",
			Tags:        []string{"skill-market"},
			RequestBody: jsonBodyOf(marketInstallOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Installed market skill", marketInstallOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skill-market/{market_item_id}:install",
			Summary:    "Install skill from market item",
			Tags:       []string{"skill-market"},
			PathParams: marketItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Installed market skill", marketInstallOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/admin/skill-market",
			Summary:     "Publish market skill item",
			Tags:        []string{"skill-market"},
			RequestBody: jsonBodyOf(marketPublishOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Published market skill", marketPublishOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/admin/skill-market/{market_item_id}",
			Summary:     "Edit market skill item",
			Tags:        []string{"skill-market"},
			PathParams:  marketItemPathParams{},
			RequestBody: jsonBodyOf(marketEditOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Edited market skill", marketItemOpenAPIResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/admin/skill-market/{market_item_id}",
			Summary:    "Permanently delete market skill item",
			Tags:       []string{"skill-market"},
			PathParams: marketItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Deleted market skill", marketDeleteOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/admin/skill-market/{market_item_id}:offline",
			Summary:    "Unpublish market skill item",
			Tags:       []string{"skill-market"},
			PathParams: marketItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Unpublished market skill", marketItemOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skill-market/admin/items",
			Summary:     "Publish market skill item",
			Tags:        []string{"skill-market"},
			RequestBody: jsonBodyOf(marketPublishOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Published market skill", marketPublishOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/skill-market/admin/items/{market_item_id}",
			Summary:     "Edit market skill item",
			Tags:        []string{"skill-market"},
			PathParams:  marketItemPathParams{},
			RequestBody: jsonBodyOf(marketEditOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Edited market skill", marketItemOpenAPIResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/skill-market/admin/items/{market_item_id}",
			Summary:    "Permanently delete market skill item",
			Tags:       []string{"skill-market"},
			PathParams: marketItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Deleted market skill", marketDeleteOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/skill-market/admin/items/{market_item_id}:unpublish",
			Summary:    "Unpublish market skill item",
			Tags:       []string{"skill-market"},
			PathParams: marketItemPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Unpublished market skill", marketItemOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/knowledge-market",
			Summary:     "List published knowledge market items",
			Description: "Read-only catalog browsing. Filters combine with AND semantics; only published items are returned.",
			Tags:        []string{"knowledge-market"},
			QueryParams: knowledgeMarketListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Knowledge market item list", knowledgeMarketListOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/knowledge-market/domains",
			Summary:   "List knowledge market domains grouped by category",
			Tags:      []string{"knowledge-market"},
			Responses: map[int]openAPIResponse{200: resp("Knowledge market domains", knowledgeMarketDomainsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/knowledge-market/items/{market_item_id}",
			Summary:     "Get knowledge market item details",
			Description: "Returns the full catalog entry including its latest version, download package URL/revision and sample questions. 404 when the item does not exist or is not published.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketItemPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Knowledge market item", knowledgeMarketDetailOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/knowledge-market/items/{market_item_id}/install-preview",
			Summary:     "Preview installation of a prebuilt knowledge base",
			Description: "Returns verified release counts and embedding model availability. If the model is ready, the response includes a short-lived confirmation value for this user, release, and model. Previewing has no installation side effects.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketItemPathParams{},
			Responses: map[int]openAPIResponse{
				200: resp("Prebuilt knowledge market installation preview", knowledgeMarketInstallPreviewOpenAPIResponse{}),
				400: refResp("User or market item ID is missing", "ErrorResponse"),
				404: refResp("Published market item not found or prebuilt preview is unavailable", "ErrorResponse"),
				502: refResp("Release metadata is invalid or unavailable", "ErrorResponse"),
			},
		},
		{
			Method:      "GET",
			Path:        "/knowledge-market/items/{market_item_id}/update-preview",
			Summary:     "Preview changes to an installed prebuilt knowledge base",
			Description: "Compares verified release manifests and reports changed source document IDs and the size of the required chunk objects. This read-only operation does not download chunk objects, enqueue tasks, or modify the installed knowledge base.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketItemPathParams{},
			Responses: map[int]openAPIResponse{
				200: resp("Prebuilt knowledge market update preview", knowledgeMarketPrebuiltUpdatePreviewOpenAPIResponse{}),
				400: refResp("User or market item ID is missing", "ErrorResponse"),
				403: refResp("Dataset access denied", "ErrorResponse"),
				404: refResp("Published or installed knowledge base not found", "ErrorResponse"),
				409: refResp("Prebuilt installation is not eligible for preview or its release source changed", "ErrorResponse"),
				502: refResp("Release metadata is invalid or unavailable", "ErrorResponse"),
			},
		},
		{
			Method:      "POST",
			Path:        "/knowledge-market/items/{market_item_id}:install",
			Summary:     "Install an official knowledge base",
			Description: "Enqueues the install job. Prebuilt items default to text chunks. An indexed request requires a valid confirmation value from the install preview and records the confirmed model and release for the job. Prebuilt jobs currently import text chunks. An empty body preserves the existing original-source install behavior. Poll progress at GET /knowledge-market/tasks/{job_id}.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketItemPathParams{},
			RequestBody: jsonBodyOf(knowledge_market.InstallRequest{}, false),
			Responses: map[int]openAPIResponse{
				200: resp("Install job enqueued", knowledgeMarketInstallOpenAPIResponse{}),
				400: refResp("Invalid install request or missing confirmation", "ErrorResponse"),
				404: refResp("Published market item not found", "ErrorResponse"),
				409: refResp("Install conflict or confirmation must be renewed", "ErrorResponse"),
				502: refResp("Release metadata is invalid or unavailable", "ErrorResponse"),
			},
		},
		{
			Method:      "POST",
			Path:        "/knowledge-market/items/{market_item_id}:update",
			Summary:     "Update one installed official knowledge base",
			Description: "Enqueues a background update job. Original-source installations refresh their documents from the new package. Prebuilt installations download only new or changed documents, keep documents removed upstream, and preserve unchanged documents and their indexes. When a preview digest is supplied, it must still match both releases.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketItemPathParams{},
			QueryParams: knowledgeMarketUpdateQueryParams{},
			Responses: map[int]openAPIResponse{
				200: resp("Update job enqueued", knowledgeMarketInstallOpenAPIResponse{}),
				400: refResp("Invalid update preview digest", "ErrorResponse"),
				404: refResp("Published or installed knowledge base not found", "ErrorResponse"),
				409: refResp("The update preview changed or the installation is busy", "ErrorResponse"),
			},
		},
		{
			Method:      "POST",
			Path:        "/knowledge-market:update-all",
			Summary:     "One-click update of all installed official knowledge bases",
			Description: "Enqueues a check-only batch job that compares every installed item and spawns an independent update job per changed item. A second batch for the same user returns 409.",
			Tags:        []string{"knowledge-market"},
			Responses:   map[int]openAPIResponse{200: resp("Update-all job enqueued", knowledgeMarketInstallOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/knowledge-market/tasks",
			Summary:     "List background knowledge market tasks",
			Description: "Returns the current user's knowledge market tasks (default job type knowledge_market_install; pass job_type for update/update-all) with market item info and install-state enrichment.",
			Tags:        []string{"knowledge-market"},
			QueryParams: knowledgeMarketTaskListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Background install task list", knowledgeMarketTaskListOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/knowledge-market/tasks/{job_id}",
			Summary:     "Get background knowledge market task detail",
			Description: "Returns one knowledge market task (install/update/update-all) with payload, result and the derived stage/overall progress. 404 when the job does not exist or belongs to another user.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketTaskPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Background install task detail", knowledgeMarketTaskDetailOpenAPIResponse{})},
		},
		{
			Method: "GET", Path: "/knowledge-market/tasks/{job_id}/files",
			Summary:     "List files for one knowledge market task",
			Description: "Returns the current user's job-owned file page and all four counts. Historical file snapshots are immutable. Unknown states are unfinished. Aggregate-only history reports file_details_available=false. Page numbers are clamped; page and page_size must be positive integers, page_size at most 100.",
			Tags:        []string{"knowledge-market"}, PathParams: knowledgeMarketTaskPathParams{}, QueryParams: knowledgeMarketTaskFilesQueryParams{},
			Responses: map[int]openAPIResponse{200: resp("Task file page", knowledgeMarketTaskFilesOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/knowledge-market/tasks/{job_id}",
			Summary:     "Delete terminal knowledge market task history",
			Description: "Deletes only the current user's terminal task record; keeps the knowledge base and documents. Active submissions or parsing return 409.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketTaskPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Deleted task", knowledgeMarketTaskDeletedOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/knowledge-market/tasks/{job_id}:retry",
			Summary:     "Retry knowledge market processing or indexing",
			Description: "Retries failed file processing while retaining successful files. For an indexed prebuilt installation, resubmits only confirmed indexing failures or work that was never sent. The parent_job_id identifies the public task to follow. Recovering an already accepted receipt without submitting new work returns the original installation job_id with state succeeded. Active or ineligible work returns 409.",
			Tags:        []string{"knowledge-market"},
			PathParams:  knowledgeMarketTaskPathParams{},
			Responses: map[int]openAPIResponse{
				200: resp("Retry accepted or an original receipt recovered", knowledgeMarketInstallOpenAPIResponse{}),
				409: refResp("Active or ineligible work", "ErrorResponse"),
			},
		},

		{
			Method: "POST", Path: "/knowledge-market/tasks/{job_id}:cancel",
			Summary:     "Stop further submission and cancel waiting processing or indexing",
			Description: "Without a scope, stops the current user's latest single-item submission or cancels waiting files. With scope=index, stops further indexing submissions and attempts to cancel waiting indexing tasks after the installed text is ready. Running work continues. Text, chunks and completed indexes are retained. Counts report confirmed cancellations, running work and outcomes requiring recheck. No automatic replay after response loss.",
			Tags:        []string{"knowledge-market"}, PathParams: knowledgeMarketTaskPathParams{},
			QueryParams: knowledgeMarketTaskCancelQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Cancellation outcome", knowledgeMarketTaskCancelOpenAPIResponse{}), 400: resp("Invalid cancellation scope", knowledgeMarketTaskErrorOpenAPIResponse{}), 401: resp("Authentication required", knowledgeMarketTaskErrorOpenAPIResponse{}), 403: resp("Dataset access denied", knowledgeMarketTaskErrorOpenAPIResponse{}), 404: resp("Task not found", knowledgeMarketTaskErrorOpenAPIResponse{}), 409: resp("Task cannot be canceled", knowledgeMarketTaskErrorOpenAPIResponse{}), 503: resp("Cancellation service unavailable", knowledgeMarketTaskErrorOpenAPIResponse{})},
		},

		{
			Method:      "GET",
			Path:        "/knowledge-market/installs",
			Summary:     "List my knowledge market installs",
			Description: "Returns the current user's install records (all states, no pagination) so plaza cards and the \"my knowledge bases\" tab can map each item to its install state.",
			Tags:        []string{"knowledge-market"},
			Responses:   map[int]openAPIResponse{200: resp("My knowledge market installs", knowledgeMarketInstallsOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/skill/create",
			Summary:     "Create skill directly from internal request",
			Tags:        []string{"skill-evolution"},
			RequestBody: jsonBodyOf(internalSkillCreateOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created skill", skillWriteOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/remote-fs/list",
			Summary:     "List remote skill filesystem path",
			Description: "List skills root/category without task_id, or list package content with task-aware view selection.",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem list", remoteFSListOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/remote-fs/info",
			Summary:     "Get remote skill filesystem path info",
			Description: "Package paths require task_id so RemoteFS can choose publish view, current task draft view, or review draft view.",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem info", remoteFSInfoOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/remote-fs/exists",
			Summary:     "Check remote skill filesystem path exists",
			Description: "Package paths require task_id so RemoteFS can choose publish view, current task draft view, or review draft view.",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem exists", remoteFSExistsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/remote-fs/content",
			Summary:     "Read remote skill filesystem content",
			Description: "Reads package content using task_id semantics: review_ sees existing draft, org_ and editor session ids see publish unless they own the current draft.",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSQueryParams{},
			Responses:   map[int]openAPIResponse{200: rawResp("Remote filesystem raw content")},
		},
		{
			Method:      "PUT",
			Path:        "/remote-fs/content",
			Summary:     "Write remote skill filesystem content",
			Description: "Writes raw body bytes into the task draft. review_ may write an existing draft without changing draft ownership; org_ and editor session ids conflict with another task draft.",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSQueryParams{},
			RequestBody: &openAPIBody{Required: true, ContentType: "application/octet-stream", Schema: schemaSource{Inline: map[string]any{"type": "string", "format": "binary"}}},
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem write result", okOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/remote-fs/skills:install",
			Summary:     "Atomically install a linked or uploaded skill",
			Description: "Uses the same source adapters, package limits, and metadata validation as personal imports. New skills are disabled. An already installed source is returned unchanged, including its current enabled state. Requires internal service authentication and user_id/task_id.",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSTaskQueryParams{},
			RequestBody: jsonBodyOf(remoteFSSkillInstallOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Complete skill installation", remoteFSSkillInstallOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/remote-fs/dir",
			Summary:     "Create remote skill filesystem directory or empty package",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSTaskQueryParams{},
			RequestBody: jsonBodyOf(remoteFSDirOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem mkdir result", okOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/remote-fs/path",
			Summary:     "Delete remote skill filesystem path",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSDeleteQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem delete result", okOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/remote-fs/copy",
			Summary:     "Copy remote skill filesystem path",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSTaskQueryParams{},
			RequestBody: jsonBodyOf(remoteFSCopyOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem copy result", okOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/remote-fs/move",
			Summary:     "Move remote skill filesystem path",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSTaskQueryParams{},
			RequestBody: jsonBodyOf(remoteFSMoveOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem move result", okOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/remote-fs/trash",
			Summary:     "Trash remote skill package",
			Tags:        []string{"remote-fs"},
			QueryParams: remoteFSUserQueryParams{},
			RequestBody: jsonBodyOf(remoteFSTrashOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Remote filesystem trash result", okOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers",
			Summary:     "List user model providers",
			Description: "Per-user model provider list. Missing catalog rows are synced from default_model_providers on each request. Query parameter category filters by provider category (default model when category and exclude_category are both omitted). Query parameter exclude_category excludes a category (e.g. exclude_category=model returns ocr and search providers). Query parameter keyword filters by provider name case-insensitively.",
			Tags:        []string{"model_providers"},
			QueryParams: listUserModelProvidersQueryParams{},
			Headers:     localizedCatalogHeaders{},
			Responses:   map[int]openAPIResponse{200: resp("User model provider list", listUserModelProvidersOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers",
			Summary:     "Create a custom model supplier",
			Description: "Creates an independent supplier with a display name, endpoint and technical protocol inherited from an owned source provider. Includes one private storage group; no credential is returned.",
			Tags:        []string{"model_providers"},
			RequestBody: jsonBodyOf(createCustomModelProviderOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created custom supplier", createCustomModelProviderOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/model_providers/{model_provider_id}",
			Summary:     "Rename a custom model supplier",
			Description: "Changes an owned custom supplier's display name without changing its technical protocol, credentials, model IDs or selections. Catalog suppliers cannot be renamed.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupPathParams{},
			RequestBody: jsonBodyOf(updateCustomModelProviderOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Renamed custom supplier", customModelProviderMutationOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/model_providers/{model_provider_id}",
			Summary:     "Delete a custom model supplier",
			Description: "Soft-deletes an owned custom supplier and its private models/credentials. Catalog suppliers cannot be deleted. Corresponding saved default selections are cleared.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupPathParams{},
			QueryParams: deleteCustomModelProviderQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Deleted custom supplier", deleteCustomModelProviderOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/{model_provider_id}/reset",
			Summary:     "Reset a built-in model supplier",
			Description: "Clears the current user's keys, models, saved selections and request configuration, and restores the catalog endpoint. Keeps the built-in supplier. Rejects removal of embeddings while indexed knowledge bases exist.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Reset supplier", deleteCustomModelProviderOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers:with_groups",
			Summary:     "List user model providers that have groups",
			Description: "Returns user_model_providers for the current user that have at least one non-deleted row in user_model_provider_groups. The current user identity is injected by the auth gateway from the token. Same response shape as GET /model_providers.",
			Tags:        []string{"model_providers"},
			Headers:     localizedCatalogHeaders{},
			Responses:   map[int]openAPIResponse{200: resp("User model providers with groups", listUserModelProvidersOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}:check",
			Summary:     "Check model provider connectivity",
			Description: "Checks the provider's model-list endpoint with a bounded read-only request. No inference is performed, even when a legacy model field is present. Missing model-list support is distinct from an invalid model and does not undo saved credentials; use a saved model's probe for an inference test. Model suppliers use their shared endpoint and currently enabled key when api_key is omitted. Explicit empty api_key tests a keyless connection. Failures include a safe reason code without provider text or secrets. OCR cloud services retain their existing check behavior.",
			Tags:        []string{"model_providers"},
			RequestBody: jsonBodyOf(checkModelProviderOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("data: success and message from provider check", modelprovider.CheckModelProviderData{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/features",
			Summary:     "Get model feature flags",
			Description: "Returns feature flags derived from the algorithm service runtime_models.yaml. Result is permanently cached after the first successful fetch. image_embed_enabled is true when a cross_modal_embed role is configured.",
			Tags:        []string{"model_providers"},
			Responses:   map[int]openAPIResponse{200: resp("Feature flags", modelprovider.ModelFeaturesResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/models",
			Summary:     "List current user's selectable models",
			Description: "Merges non-deleted models from the current user's verified provider groups with the account-visible LazyMind Cloud system catalog. source distinguishes own from cloud; Cloud items are read-only and never expose credentials, endpoints, or upstream configuration. model_type optionally filters by a runtime role.",
			Tags:        []string{"model_providers"},
			QueryParams: listUserModelsByModelTypeQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Models list", listModelProviderGroupModelsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/selected_models",
			Summary:     "Get selected models by model_type",
			Description: "Returns the authoritative own or Cloud selection for each model_type. An unavailable Cloud selection remains visible through its public snapshot and never exposes credentials or Cloud-only entitlement details.",
			Tags:        []string{"model_providers"},
			Responses:   map[int]openAPIResponse{200: resp("Selected models", listSelectedModelsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/embedding/index-state",
			Summary:     "Get shared text-vector index state",
			Description: "Reports the persisted text embedding model identity and how many knowledge bases have indexed or pending document vectors. A legacy index without a recorded signature is reported as unknown, never inferred from the current model selection.",
			Tags:        []string{"model_providers"},
			Responses:   map[int]openAPIResponse{200: resp("Text-vector index state", modelprovider.EmbeddingIndexStatusResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/embedding/switch-preview",
			Summary:     "Check whether a text embedding model can replace the active model",
			Description: "Probes the saved candidate through the document embedding runtime and compares its passage and query signatures with the recorded deployment-wide text-vector identity. Legacy indexes without a recorded signature are unverified and require vector cleanup before a change. Preview never changes selections or knowledge bases; a later save rechecks the current state.",
			Tags:        []string{"model_providers"},
			RequestBody: jsonBodyOf(modelprovider.EmbeddingSwitchPreviewRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Embedding switch assessment", modelprovider.EmbeddingSwitchPreviewResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/embedding/clear-chunks",
			Summary:     "Clear text vectors and optionally activate a replacement embedding model",
			Description: "Requires the current generation and explicit administrator confirmation. Clears text vectors while preserving originals, parsed content, chunks and image vectors. An empty model_id performs credential-independent recovery without activating a model. Otherwise the server verifies and activates the replacement independently of browser cancellation. Replaying a completed request does not clear the new index. Documents await explicit reindexing.",
			Tags:        []string{"model_providers"},
			RequestBody: jsonBodyOf(modelprovider.EmbeddingClearRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Chunks cleared and target model activated", modelprovider.EmbeddingClearResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/model_providers/selected_models",
			Summary:     "Save selected models by model_type",
			Description: "Upserts model choices by runtime role. source defaults to own for legacy clients. Cloud choices are validated against the current account-visible catalog, stored separately from personal Providers, cannot be shared, and do not persist credentials or endpoints.",
			Tags:        []string{"model_providers"},
			RequestBody: jsonBodyOf(setSelectedModelsOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Saved selected models", listSelectedModelsOpenAPIResponse{})},
		},

		{
			Method:      "PUT",
			Path:        "/model_providers/{model_provider_id}/endpoint",
			Summary:     "Update a model supplier's shared endpoint",
			Description: "Updates the current user's model supplier endpoint and all its connection instances atomically. Keys and model IDs are retained; changing the endpoint invalidates connection verification. Other provider categories are not supported.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupPathParams{},
			RequestBody: jsonBodyOf(updateModelProviderEndpointOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated supplier endpoint", updateModelProviderEndpointOpenAPIResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/model_providers/{model_provider_id}/keys/active",
			Summary:     "Set the single enabled key for a model supplier",
			Description: "Atomically enables a saved key for every connection to a model supplier without requiring its model-list endpoint to succeed. Changing the enabled key clears its diagnostic verification status. Both IDs empty disables the current key without selecting a replacement. Plaintext credentials are never returned.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupPathParams{},
			RequestBody: jsonBodyOf(setActiveModelProviderKeyOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Supplier active key", setActiveModelProviderKeyOpenAPIResponse{})},
		},
		{
			Method: "GET", Path: "/model_providers/{model_provider_id}/request-config",
			Summary:     "Get supplier request protocols and endpoint overrides",
			Description: "Returns per-protocol API roots and the active default. Gemini and OpenAI Responses are listed with supported false until their runtime adapters are available.",
			Tags:        []string{"model_providers"}, PathParams: modelProviderGroupPathParams{},
			Responses: map[int]openAPIResponse{200: resp("Supplier request configuration", providerRequestConfigOpenAPIResponse{})},
		},
		{
			Method: "PUT", Path: "/model_providers/{model_provider_id}/request-config",
			Summary:     "Update supplier request configuration",
			Description: "Stores OpenAI/Anthropic endpoint overrides. Selecting a different default updates the effective runtime adapter and endpoint for existing model IDs, retains saved keys and default selections, and requires verification again. Anthropic defaults require chat/vision-only model lists. Unchanged saves preserve verification and native supplier adapters.",
			Tags:        []string{"model_providers"}, PathParams: modelProviderGroupPathParams{},
			RequestBody: jsonBodyOf(updateProviderRequestConfigOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Supplier request configuration", providerRequestConfigOpenAPIResponse{})},
		},
		{
			Method: "PUT", Path: "/model_providers/{model_provider_id}/groups/{group_id}/keys/{key_id}",
			Summary:     "Replace one saved supplier API key",
			Description: "Atomically replaces a saved model supplier key without a network check. Replacing the enabled slot keeps it enabled; editing another slot never enables it. Connectivity is checked separately. Returns the new opaque key ID without plaintext.",
			Tags:        []string{"model_providers"}, PathParams: modelProviderSavedKeyPathParams{},
			RequestBody: jsonBodyOf(replaceModelProviderKeyOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Replaced key", replaceModelProviderKeyOpenAPIResponse{})},
		},
		{
			Method: "POST", Path: "/model_providers/{model_provider_id}/groups/{group_id}/keys/{key_id}/reveal",
			Summary:     "Explicitly reveal one saved supplier API key",
			Description: "Owner-authorized explicit reveal for copy/view actions. Returns one saved secret with Cache-Control: no-store; list responses remain masked.",
			Tags:        []string{"model_providers"}, PathParams: modelProviderSavedKeyPathParams{},
			Responses: map[int]openAPIResponse{200: resp("Selected saved key", revealModelProviderKeyOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/{model_provider_id}/groups",
			Summary:     "List model provider connection groups",
			Description: "Lists non-deleted groups for the user model provider. model_provider_id is the id from GET /model_providers. Keys are returned only as opaque IDs and masked values; plaintext credentials are never returned.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Group list", listModelProviderGroupsOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/{model_provider_id}/groups",
			Summary:     "Create model provider connection group",
			Description: "Creates a connection instance (name, optional api_key) under the given user model provider. Model suppliers always use their shared endpoint; base_url is optional and ignored for model suppliers. Other categories require base_url. OCR cloud services validate the submitted API key against the provider API before saving. The api_key is not returned in the response body.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupPathParams{},
			RequestBody: jsonBodyOf(createModelProviderGroupOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created group", createModelProviderGroupOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}",
			Summary:     "Update model provider connection group",
			Description: "Updates name and optionally api_key for a connection instance. Model suppliers always use their shared endpoint; base_url is ignored for model suppliers. Other categories may update base_url. OCR cloud services validate the effective API key against the provider API before saving. Omit api_key or send an empty string to keep the existing API key. The api_key is not returned in the response body.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupByIDPathParams{},
			RequestBody: jsonBodyOf(updateModelProviderGroupOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated group", createModelProviderGroupOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}",
			Summary:     "Delete model provider connection group",
			Description: "Soft-deletes the group and its user_model_provider_group_models rows. The current user identity is injected by the auth gateway from the token.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupByIDPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Deleted group", deleteModelProviderGroupOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/remote_models",
			Summary:     "List models advertised by a connection group",
			Description: "Lists models with the supplier's saved API root and enabled credential, preserving native protocol paths and explicit API versions. SiliconFlow merges its unfiltered list with documented sub_type queries and retains all classification evidence. Catalog recognition prefers exact IDs and basenames, then compares basenames ignoring case and dot, hyphen and underscore separators. Digits and other suffixes are preserved; explicit unknowns and conflicts block broader matching. vLLM may use its loaded model identity to recognize a served alias through the public catalog, preserves the served ID, and uses max_model_len as the actual context window. Filesystem paths are not returned. Coarse embedding evidence and conflicting types stay unresolved. Each item indicates whether it is already saved; discovery does not overwrite manual model types. Provider failures expose safe reason codes instead of upstream text.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupByIDPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Remote models list", listRemoteGroupModelsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/models",
			Summary:     "List models under a connection group",
			Description: "Lists non-deleted user_model_provider_group_models for the group. Each item includes is_default (true when copied from default_models seeding; false for user-added models) and nullable max_input_tokens, the stored context window expressed as a string such as 262144, 128K, or 1M. Unclassified models retain an explicitly saved context window and have no inferred default.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupByIDPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Group models list", listModelProviderGroupModelsOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/models",
			Summary:     "Add custom model under a connection group",
			Description: "Creates a user_model_provider_group_models row with is_default false. An empty model_type saves an unclassified model without inferring a runtime capability. Name must be unique within the group among active rows. Explicit max_input_tokens is retained for unclassified and LLM/VLM models; when omitted for llm or vlm, resolves from config/model_context_windows.yaml by model name with a 128K fallback. Unclassified models cannot be selected or probed until assigned a supported type. provider_name and base_url are taken from the user provider and group. Response group_name is user_model_provider_groups.name (not stored on the model row).",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupByIDPathParams{},
			RequestBody: jsonBodyOf(addModelProviderGroupModelOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created group model", addModelProviderGroupModelOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/models:batch",
			Summary:     "Add multiple models under a connection group",
			Description: "Imports up to 1000 models with one ownership check and one transaction. Existing active names are returned with their saved metadata unchanged; deleted names retain their UUID when restored. Duplicate names are counted once. Invalid entries return per-model failures while valid entries are saved; a database failure rolls back the whole batch. Empty technical types and explicit context windows follow the single-model inventory contract. No upstream model or inference requests are made.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupByIDPathParams{},
			RequestBody: jsonBodyOf(addModelProviderGroupModelsOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Saved and existing models with per-item failures", addModelProviderGroupModelsOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/models/{model_id}:probe",
			Summary:     "Test one saved model with a minimal inference request",
			Description: "Tests an owned model with its saved supplier protocol, shared API address and currently enabled key. No credential or metadata overrides are accepted. Does not modify verification, credentials, models or default selections. Media probes do not download output; accepted video tasks are distinct from completed inference.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupModelPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Bounded model availability result without provider text or secrets", modelprovider.ModelProbeResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/models/{model_id}:embedding-signature",
			Summary:     "Fingerprint one saved text embedding model",
			Description: "Computes SHA-256 digests for fixed passage and query samples through the saved model's actual embedding runtime, including its configured prefixes. Returns only digests and dimension, never vectors, credentials or upstream text. A ready result can be compared with a previously recorded signature; unsupported and failed results cannot establish compatibility. The request body must be empty and no model settings are changed.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupModelPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Candidate embedding signatures or an unverified result", modelprovider.EmbeddingSignatureResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/models/{model_id}",
			Summary:     "Update a connection group model",
			Description: "Updates model metadata without replacing its UUID or default/conversation references. At least one metadata field must be supplied. Catalog models require customize=true for actual changes and become user overrides; unchanged saves do not convert them. Supported fields are the API model identifier, technical model type, chat vision support, and context window for unclassified or LLM/VLM models. Changing an unclassified model to LLM/VLM preserves an existing explicit context window unless overridden. Type/vision changes incompatible with existing references, or in-use embedding identity changes, return 409 without changing references or knowledge-base processing levels.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupModelPathParams{},
			RequestBody: jsonBodyOf(updateModelProviderGroupModelOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated group model", listModelProviderGroupModelsOpenAPIItem{})},
		},
		{
			Method:      "DELETE",
			Path:        "/model_providers/{model_provider_id}/groups/{group_id}/models/{model_id}",
			Summary:     "Delete model under a connection group",
			Description: "Soft-deletes one user_model_provider_group_models row. The current user identity is injected by the auth gateway from the token.",
			Tags:        []string{"model_providers"},
			PathParams:  modelProviderGroupModelPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Deleted group model", deleteModelProviderGroupModelOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/translation/status",
			Summary:     "Get translation configuration status",
			Description: "Reports the current user's selected translation provider and verified, configured document-capable provider groups. Keyless providers require no credentials. Group IDs can select a source for a document job without changing the default. Secrets are never returned.",
			Tags:        []string{"translation"},
			Responses:   map[int]openAPIResponse{200: resp("Translation configuration status", translationStatusOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/translation/initialize",
			Summary:     "Initialize free translation connections",
			Description: "Provisions free connections and a default for the current user, preserving an existing available selection. Status queries are read-only.",
			Tags:        []string{"translation"},
			Responses:   map[int]openAPIResponse{200: resp("Translation configuration status", translationStatusOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/translation:translate",
			Summary:     "Translate selected document text",
			Description: "Translates up to 5000 characters with the current user's selected translation provider. Some providers require server-side credentials; keyless sources may be less stable.",
			Tags:        []string{"translation"},
			RequestBody: jsonBodyOf(translationOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Translated text", translationOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/personalization-setting",
			Summary:   "Get personalization setting",
			Tags:      []string{"personalization"},
			Responses: map[int]openAPIResponse{200: resp("Personalization setting", personalizationSettingOpenAPIResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/personalization-setting",
			Summary:     "Set personalization setting",
			Tags:        []string{"personalization"},
			RequestBody: jsonBodyOf(personalizationSettingOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated personalization setting", personalizationSettingOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/user/chat-settings",
			Summary:     "Get quick-question and new-task defaults",
			Description: "Returns independent thinking-depth and conversation defaults for the quick-question and new-task entry points. Legacy flat fields remain available and mirror the new-task conversation defaults.",
			Tags:        []string{"user"},
			Responses:   map[int]openAPIResponse{200: resp("Current user's chat entry defaults", userChatSettingsOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/user/chat-settings",
			Summary:     "Partially update quick-question and new-task defaults",
			Description: "Every field is optional. Send quick_question or new_task to update one entry profile without replacing the other. Legacy flat fields remain accepted for installed clients.",
			Tags:        []string{"user"},
			RequestBody: jsonBodyOf(userChatSettingsPatchOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated chat entry defaults", userChatSettingsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/chat/models",
			Summary:     "List usable chat models and resolve the current selection",
			Description: "Returns non-deleted personal/shared LLMs plus account-visible LazyMind Cloud LLMs and resolves the current source-aware selection. Credentials, endpoint configuration, entitlement details, and upstream Cloud configuration are never returned.",
			Tags:        []string{"chat"},
			QueryParams: chatModelsQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Chat model selection and providers", chatModelsOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/conversations/{conversation_id}/model",
			Summary:     "Switch the conversation chat model",
			Description: "Uses expected_version for optimistic locking and rejects changes while chat generation, a Workflow, or a background task is active. Fixed mode affects only the llm role from the next request onward.",
			Tags:        []string{"conversations"},
			PathParams:  conversationModelPathParams{},
			RequestBody: jsonBodyOf(patchConversationModelOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated conversation model selection", patchConversationModelOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/conversations/{parent_id}/sidechat",
			Summary:     "Create an ephemeral side conversation",
			Description: "Freezes the selected parent history boundary as read-only model context. The child starts with basic chat only and remains hidden from conversation lists until retained.",
			Tags:        []string{"conversations"},
			PathParams:  sidechatParentPathParams{},
			RequestBody: jsonBodyOf(createSidechatOpenAPIRequest{}, false),
			Responses:   map[int]openAPIResponse{200: resp("Created side conversation", sidechatConversationOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/conversations/{child_id}/sidechat",
			Summary:     "Update a side conversation's source",
			Description: "Freezes the selected parent history boundary as the existing side conversation's read-only model context. Preserves its messages, identity, settings, and retained status. Rejects updates while the conversation is busy.",
			Tags:        []string{"conversations"},
			PathParams:  sidechatChildPathParams{},
			RequestBody: jsonBodyOf(updateSidechatSourceOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated side conversation source", sidechatConversationOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/conversations/{child_id}/retain",
			Summary:     "Retain a side conversation",
			Description: "Promotes an ephemeral side conversation into visible history after at least one completed turn.",
			Tags:        []string{"conversations"},
			PathParams:  sidechatChildPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Retained side conversation", sidechatConversationOpenAPIResponse{})},
		},
		{
			Method:      "DELETE",
			Path:        "/conversations/{child_id}/sidechat",
			Summary:     "Discard an ephemeral side conversation",
			Description: "Permanently clears an unretained side conversation and its dependent records.",
			Tags:        []string{"conversations"},
			PathParams:  sidechatChildPathParams{},
			Responses:   map[int]openAPIResponse{204: {Description: "Side conversation discarded"}},
		},
		{
			Method:    "GET",
			Path:      "/user/ui-preferences",
			Summary:   "Get current user's UI preferences",
			Tags:      []string{"user"},
			Responses: map[int]openAPIResponse{200: resp("Current user's UI preferences", userUIPreferencesOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/user/ui-preferences",
			Summary:     "Partially update current user's UI preferences",
			Description: "Partial update. Every field inside the request body is optional; send only fields that should change. Updating schedules_enabled pauses or resumes scheduled execution; updating skills_enabled sets all current user skills to the same state; updating workflows_enabled independently sets all available workflows in one transaction.",
			Tags:        []string{"user"},
			RequestBody: jsonBodyOf(userUIPreferencesPatchOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated current user's UI preferences", userUIPreferencesOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/settings/overview",
			Summary:   "Get current user's settings overview",
			Tags:      []string{"settings"},
			Responses: map[int]openAPIResponse{200: resp("Settings overview", settingsOverviewOpenAPIResponse{})},
		},
		{
			Method:    "POST",
			Path:      "/settings/checks",
			Summary:   "Run current user's settings checks",
			Tags:      []string{"settings"},
			Responses: map[int]openAPIResponse{200: resp("Settings checks", settingsChecksOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/prompts",
			Summary:     "Prompt list",
			Tags:        []string{"prompts"},
			QueryParams: promptListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Prompt list", promptListOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/prompts",
			Summary:     "Create prompt",
			Tags:        []string{"prompts"},
			RequestBody: jsonBodyOf(promptCreateOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created prompt", promptItemOpenAPIResponse{})},
		},
		{
			Method:    "GET",
			Path:      "/prompt_categories",
			Summary:   "Prompt category list",
			Tags:      []string{"prompts"},
			Responses: map[int]openAPIResponse{200: resp("Prompt category list", promptCategoryListOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/prompt_categories",
			Summary:     "Create prompt category",
			Tags:        []string{"prompts"},
			RequestBody: jsonBodyOf(promptCategoryCreateOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created prompt category", promptCategoryOpenAPIResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/prompt_categories/{name}",
			Summary:    "Delete prompt category",
			Tags:       []string{"prompts"},
			PathParams: promptPathParams{},
			Responses:  map[int]openAPIResponse{200: refResp("Deleted successfully", "EmptyObject")},
		},
		{
			Method:      "POST",
			Path:        "/prompts:polish",
			Summary:     "Polish prompt",
			Tags:        []string{"prompts"},
			RequestBody: jsonBodyOf(promptPolishOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Polished prompt", promptPolishOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/prompts/{name}",
			Summary:     "Get prompt",
			Tags:        []string{"prompts"},
			PathParams:  promptPathParams{},
			QueryParams: promptGetQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Prompt details", promptItemOpenAPIResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/prompts/{name}",
			Summary:     "Update prompt",
			Tags:        []string{"prompts"},
			PathParams:  promptPathParams{},
			RequestBody: jsonBodyOf(promptPatchOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated prompt", promptItemOpenAPIResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/prompts/{name}",
			Summary:    "Delete prompt",
			Tags:       []string{"prompts"},
			PathParams: promptPathParams{},
			Responses:  map[int]openAPIResponse{200: refResp("Deleted successfully", "EmptyObject")},
		},
		{
			Method:     "POST",
			Path:       "/prompts/{name}:favorite",
			Summary:    "Favorite prompt",
			Tags:       []string{"prompts"},
			PathParams: promptPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Favorited successfully", promptStateOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/prompts/{name}:unfavorite",
			Summary:    "Unfavorite prompt",
			Tags:       []string{"prompts"},
			PathParams: promptPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Unfavorited successfully", promptStateOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/prompts/{name}:use",
			Summary:    "Record prompt usage",
			Tags:       []string{"prompts"},
			PathParams: promptPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Usage recorded", promptStateOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/showcase/cases",
			Summary:     "Showcase case list",
			Tags:        []string{"showcase"},
			QueryParams: showcaseListQueryParams{},
			Headers:     localizedCatalogHeaders{},
			Responses:   map[int]openAPIResponse{200: resp("Showcase case list", showcase.ShowcaseCaseListResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/showcase/cases/{case_id}",
			Summary:    "Showcase case details",
			Tags:       []string{"showcase"},
			PathParams: showcaseCasePathParams{},
			Headers:    localizedCatalogHeaders{},
			Responses:  map[int]openAPIResponse{200: resp("Showcase case details", showcase.ShowcaseCase{})},
		},
		{
			Method:      "GET",
			Path:        "/tools",
			Summary:     "Tool list",
			Tags:        []string{"tools"},
			QueryParams: toolListQueryParams{},
			Headers:     localizedCatalogHeaders{},
			Responses:   map[int]openAPIResponse{200: resp("Tool list", toolListOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/tools/{tool_name}:disable",
			Summary:    "Disable tool",
			Tags:       []string{"tools"},
			PathParams: toolPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Tool disabled", toolStateOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/tools/{tool_name}:enable",
			Summary:    "Enable tool",
			Tags:       []string{"tools"},
			PathParams: toolPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Tool enabled", toolStateOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/mcp_servers",
			Summary:     "List MCP servers",
			Tags:        []string{"mcp_servers"},
			QueryParams: mcpServerListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("MCP server list", mcp.ListServersResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/mcp_servers",
			Summary:     "Create MCP server",
			Tags:        []string{"mcp_servers"},
			RequestBody: jsonBodyOf(mcp.CreateServerRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created MCP server", mcp.ServerResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/mcp_servers:enabled",
			Summary:     "Enable or disable owned MCP servers",
			Tags:        []string{"mcp_servers"},
			RequestBody: jsonBodyOf(mcp.BulkUpdateServerEnabledRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Bulk updated MCP servers", mcp.BulkUpdateServerEnabledResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/mcp_servers/{id}",
			Summary:    "Get MCP server",
			Tags:       []string{"mcp_servers"},
			PathParams: mcpServerPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("MCP server", mcp.ServerResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/mcp_servers/{id}",
			Summary:     "Update MCP server",
			Tags:        []string{"mcp_servers"},
			PathParams:  mcpServerPathParams{},
			RequestBody: jsonBodyOf(mcp.UpdateServerRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated MCP server", mcp.ServerResponse{})},
		},
		{
			Method:     "DELETE",
			Path:       "/mcp_servers/{id}",
			Summary:    "Delete MCP server",
			Tags:       []string{"mcp_servers"},
			PathParams: mcpServerPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Deleted MCP server", mcpDeleteServerOpenAPIResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/mcp_servers/{id}:check",
			Summary:    "Check MCP server",
			Tags:       []string{"mcp_servers"},
			PathParams: mcpServerPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("MCP server check result", mcp.CheckResponse{})},
		},
		{
			Method:     "POST",
			Path:       "/mcp_servers/{id}:discover",
			Summary:    "Discover MCP server tools",
			Tags:       []string{"mcp_servers"},
			PathParams: mcpServerPathParams{},
			Responses:  map[int]openAPIResponse{200: resp("Discovered MCP tools", mcp.DiscoverResponse{})},
		},
		{
			Method: "POST", Path: "/mcp_servers/{id}/oauth/authorize", Summary: "Authorize personal MCP server", Tags: []string{"mcp_servers"}, PathParams: mcpServerPathParams{}, Responses: map[int]openAPIResponse{200: resp("Authorization URL", mcp.OAuthResponse{})},
		},
		{
			Method: "POST", Path: "/mcp_servers/{id}/oauth/callback", Summary: "Complete personal MCP authorization", Tags: []string{"mcp_servers"}, PathParams: mcpServerPathParams{}, RequestBody: jsonBodyOf(mcp.OAuthCallbackRequest{}, true), Responses: map[int]openAPIResponse{200: resp("Authorization status", mcp.OAuthResponse{})},
		},
		{
			Method: "DELETE", Path: "/mcp_servers/{id}/oauth", Summary: "Disconnect personal MCP authorization", Tags: []string{"mcp_servers"}, PathParams: mcpServerPathParams{}, Responses: map[int]openAPIResponse{200: resp("Authorization status", mcp.OAuthResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/mcp_servers/{id}/tools",
			Summary:     "Update MCP server tools",
			Tags:        []string{"mcp_servers"},
			PathParams:  mcpServerPathParams{},
			RequestBody: jsonBodyOf(mcp.UpdateToolsRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated MCP server tools", mcp.ServerResponse{})},
		},
		{
			Method: "GET", Path: "/conversations/{conversation_id}/tool-configuration-actions",
			Summary: "List verified tool configuration actions", Tags: []string{"conversations"},
			QueryParams: toolConfigurationQueryParams{},
			PathParams:  conversationModelPathParams{},
			Responses:   map[int]openAPIResponse{200: resp("Configuration actions", chat.ToolConfigurationListResponse{})},
		},
		{
			Method:      "PATCH",
			Path:        "/conversations/{name}:search-config",
			Summary:     "Update conversation search filters",
			Description: "Replaces any supplied knowledge-base, creator, or tag filters while preserving omitted search settings.",
			Tags:        []string{"conversations"},
			PathParams:  conversationPathParams{},
			RequestBody: jsonBodyOf(conversationSearchConfigOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated conversation search config", conversationSearchConfigOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/conversation:export",
			Summary:     "Export conversations",
			Tags:        []string{"conversations"},
			RequestBody: jsonBodyOf(chat.ExportConversationsRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Export conversation files", chat.ExportConversationsResponse{})},
		},
		{
			Method:     "GET",
			Path:       "/conversation:export/files/{file_id}",
			Summary:    "Download exported conversation file",
			Tags:       []string{"conversations"},
			PathParams: exportConversationFilePathParams{},
			Responses:  map[int]openAPIResponse{200: {Description: "Exported conversation file", ContentType: "application/octet-stream", Schema: schemaSource{Inline: map[string]any{"type": "string", "format": "binary"}}}},
		},
		{
			Method: "GET", Path: "/agent/evolution-models", Summary: "List validated evolution models",
			Description: "Personal and explicitly shared Core model candidates with current capability evidence. Connection verification alone never admits a model. A missing available_default_ref requires explicit selection; no silent fallback.",
			Tags:        []string{"agent"}, Responses: map[int]openAPIResponse{200: resp("Evolution models", modelconfig.EvolutionModels{})},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads",
			Summary:     "List agent threads",
			Description: "List the current user's Core thread index entries. Core refreshes status from Evo when available.",
			Tags:        []string{"agent"},
			QueryParams: agentThreadListQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Agent thread list", agentThreadListOpenAPIResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads",
			Summary:     "Create agent thread",
			Description: "Creates an Evo thread. Optional evo_model_ref selects a validated, authorized, version-bound model for this request only. Core resolves credentials and stores a public model_at_creation summary in thread_payload. An omitted reference uses only the configured available default. Client llm_config and model_at_creation are ignored.",
			Tags:        []string{"agent"},
			RequestBody: evoJSONBody(true),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Created agent thread")},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/events:stream",
			Summary:     "Stream agent thread events",
			Description: "Proxies Evo GET /threads/{thread_id}/events:stream.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			QueryParams: agentThreadEventsQueryParams{},
			Responses:   map[int]openAPIResponse{200: evoStreamResp},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/event-trace:stream",
			Summary:     "Stream agent thread event trace",
			Description: "Proxies Evo GET /threads/{thread_id}/event-trace:stream.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			QueryParams: agentThreadEventTraceQueryParams{},
			Responses:   map[int]openAPIResponse{200: evoStreamResp},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/steps",
			Summary:     "List agent thread steps",
			Description: "Proxies Evo GET /threads/{thread_id}/steps. Core does not read or write step detail rows for this endpoint.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo thread steps")},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/gates",
			Summary:     "List agent thread gates",
			Description: "Proxies Evo GET /threads/{thread_id}/gates.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo gate list")},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/gates/{step}/versions/{version}:download",
			Summary:     "Download agent thread gate version",
			Description: "Proxies Evo GET /threads/{thread_id}/gates/{step}/versions/{version}:download.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadGatePathParams{},
			QueryParams: struct {
				Format string `query:"format" enum:"json"`
			}{},
			Responses: map[int]openAPIResponse{200: evoDownloadResp},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/gates/{step}/versions/{version}",
			Summary:     "Get agent thread gate version",
			Description: "Proxies Evo GET /threads/{thread_id}/gates/{step}/versions/{version}.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadGatePathParams{},
			Responses:   map[int]openAPIResponse{200: evoGateContentResp},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/gates/abtest/versions/{version}/case-details",
			Summary:     "List AB test case details for a gate version",
			Description: "Proxies Evo GET /threads/{thread_id}/gates/abtest/versions/{version}/case-details.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadGateVersionPathParams{},
			QueryParams: agentThreadABTestCaseDetailsQueryParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo AB test case detail page")},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/results/traces:compare",
			Summary:     "Compare agent traces",
			Description: "Proxies Evo GET /threads/{thread_id}/results/traces:compare.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			QueryParams: agentThreadTraceCompareQueryParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo trace comparison")},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/results/traces/{trace_id}",
			Summary:     "Get agent trace detail",
			Description: "Proxies Evo GET /threads/{thread_id}/results/traces/{trace_id}.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadTracePathParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo trace detail")},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}",
			Summary:     "Get agent thread",
			Description: "Returns the current user's local thread index entry with status refreshed from Evo when available.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Agent thread")},
		},
		{
			Method:      "DELETE",
			Path:        "/agent/threads/{thread_id}",
			Summary:     "Delete agent thread",
			Description: "Deletes the Evo thread when present and removes Core's local thread index and active-thread row.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Deleted agent thread")},
		},
		{
			Method:      "GET",
			Path:        "/agent/threads/{thread_id}/messages",
			Summary:     "List agent thread messages",
			Description: "Proxies Evo GET /threads/{thread_id}/messages.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			QueryParams: struct {
				PageSize  int32  `query:"page_size"`
				PageToken string `query:"page_token"`
			}{},
			Responses: map[int]openAPIResponse{200: evoJSONResp("Evo thread messages")},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads/{thread_id}/messages",
			Summary:     "Send agent thread message",
			Description: "Proxies Evo POST /threads/{thread_id}/messages.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			RequestBody: evoJSONBody(true),
			Responses:   map[int]openAPIResponse{200: evoStreamResp},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads/{thread_id}/start",
			Summary:     "Start agent thread",
			Description: "Proxies Evo start and updates Core's local thread status and active-thread lock.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			RequestBody: evoJSONBody(false),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo command response")},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads/{thread_id}/pause",
			Summary:     "Pause agent thread",
			Description: "Proxies Evo pause and updates Core's local thread status.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			RequestBody: evoJSONBody(false),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo command response")},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads/{thread_id}/resume",
			Summary:     "Resume agent thread",
			Description: "Resumes a paused Evo thread after ownership and active-thread checks; reconciles Core's local status.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			RequestBody: evoJSONBody(false),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo command response")},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads/{thread_id}/cancel",
			Summary:     "Cancel agent thread",
			Description: "Proxies Evo cancel and releases Core's active-thread lock for the thread.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			RequestBody: evoJSONBody(false),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo command response")},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads/{thread_id}/retry",
			Summary:     "Retry agent thread",
			Description: "Proxies Evo retry and updates Core's local thread status and active-thread lock.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			RequestBody: evoJSONBody(false),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo command response")},
		},
		{
			Method:      "POST",
			Path:        "/agent/threads/{thread_id}/continue",
			Summary:     "Continue agent thread",
			Description: "Proxies Evo continue and updates Core's local thread status and active-thread lock.",
			Tags:        []string{"agent"},
			PathParams:  agentThreadPathParams{},
			RequestBody: evoJSONBody(false),
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo command response")},
		},
		{
			Method:      "GET",
			Path:        "/agent/candidates",
			Summary:     "List Evo candidates",
			Description: "Proxies Evo GET /candidates for a current-user thread. The thread_id query parameter is required by Core for ownership enforcement.",
			Tags:        []string{"agent"},
			QueryParams: agentCandidateListQueryParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo candidate list")},
		},
		{
			Method:      "GET",
			Path:        "/agent/candidates/{candidate_id:.*}",
			Summary:     "Get Evo candidate",
			Description: "Proxies Evo GET /candidates/{candidate_id} after validating the thread_id prefix belongs to the current user.",
			Tags:        []string{"agent"},
			PathParams:  agentCandidatePathParams{},
			Responses:   map[int]openAPIResponse{200: evoJSONResp("Evo candidate")},
		},
		{
			Method:      "GET",
			Path:        "/agent/router/status",
			Summary:     "Get Evo router status",
			Description: "Returns Router availability, Evo-owned algorithm counts, and the current AB strategy. Evo error status and body are passed through unchanged.",
			Tags:        []string{"agent"},
			QueryParams: agentRouterQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Router status", agentRouterStatusResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/agent/router/algorithms",
			Summary:     "List Evo router algorithms",
			Description: "Lists the Router default plus one ABTest-approved Evo algorithm per thread, enriched with live Router state.",
			Tags:        []string{"agent"},
			QueryParams: agentRouterAlgorithmQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Evo-owned Router algorithms", agentRouterAlgorithmListResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/agent/router/algorithms/{algorithm_id}/action",
			Summary:     "Run Evo router algorithm action",
			Description: "Runs healthcheck, start, restart, or stop for an Evo-owned algorithm. Start reactivates a stopped algorithm; restart may restart or reactivate it; stop keeps its Evo ledger record.",
			Tags:        []string{"agent"},
			PathParams:  agentRouterAlgorithmPathParams{},
			QueryParams: agentRouterQueryParams{},
			RequestBody: jsonBodyOf(agentRouterActionRequest{}, true),
			Responses: map[int]openAPIResponse{
				200: resp("Router algorithm action result", agentRouterActionResponse{}),
				404: routerErrorResp,
				409: routerErrorResp,
				422: evoJSONResp("Invalid Router algorithm action"),
			},
		},
		{
			Method:      "DELETE",
			Path:        "/agent/router/algorithms/{algorithm_id}",
			Summary:     "Delete Evo router algorithm",
			Description: "Stops the algorithm and deletes its Evo ledger entry, candidate artifacts, and managed workspace. Returns 409 while the algorithm is referenced by the active AB strategy. Router metadata is retained as disabled when Router already knew the algorithm.",
			Tags:        []string{"agent"},
			PathParams:  agentRouterAlgorithmPathParams{},
			QueryParams: agentRouterQueryParams{},
			Responses: map[int]openAPIResponse{
				200: resp("Deleted Evo router algorithm", agentRouterDeleteResponse{}),
				404: routerErrorResp,
				409: routerErrorResp,
			},
		},
		{
			Method:      "GET",
			Path:        "/agent/router/ab-strategy",
			Summary:     "Get Evo router AB strategy",
			Description: "Returns the effective Router weights and the latest Evo AB audit metadata. When AB routing is inactive, weights is {default: 100}.",
			Tags:        []string{"agent"},
			QueryParams: agentRouterQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Router AB strategy", agentRouterABStrategyResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/agent/router/traffic-stats",
			Summary:     "Get Router traffic statistics",
			Description: "Aggregates persisted single-answer chat histories by the final Router algorithm, excluding task conversations and unattributed legacy rows.",
			Tags:        []string{"agent"},
			QueryParams: agentRouterTrafficQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Router traffic statistics", agent.RouterTrafficStatsResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/agent/router/ab-strategy",
			Summary:     "Update Evo router AB strategy",
			Description: "Activates the supplied positive integer weights after ownership and health validation. Omit weights or set it to null to clear AB routing and return to the default algorithm.",
			Tags:        []string{"agent"},
			RequestBody: jsonBodyOf(agentRouterABStrategyRequest{}, true),
			Responses: map[int]openAPIResponse{
				200: resp("Updated Router AB strategy", agentRouterABStrategyResponse{}),
				404: routerErrorResp,
				409: routerErrorResp,
				422: evoJSONResp("Invalid Router AB strategy"),
			},
		},
		{
			Method:  "POST",
			Path:    "/temp/uploads/{upload_id}:abort",
			Summary: "AborttextUpload",
			Tags:    []string{"uploads"},
			PathParams: struct {
				UploadID string `path:"upload_id"`
			}{},
			RequestBody: jsonBodyOf(doc.AbortUploadRequest{}, false),
			Responses:   map[int]openAPIResponse{200: refResp("Abort uploadtext", "AbortUploadResponse")},
		},
		{
			Method:      "POST",
			Path:        "/word_group:checkExists",
			Summary:     "Check which words already exist",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.CheckWordsExistRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Existing words among term and aliases", wordgroup.CheckWordsExistResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/word_group:update",
			Summary:     "Update word group (term, description, lock, replace aliases)",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.UpdateWordGroupRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Updated word group", wordgroup.CreateWordGroupResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/word_group:search",
			Summary:     "Search word groups by keyword and optional source (paginated list)",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.SearchWordGroupsRequest{}, true),
			Responses: map[int]openAPIResponse{
				200: resp("Word group search results", wordgroup.ListWordGroupsResponse{}),
			},
		},
		{
			Method:      "GET",
			Path:        "/word_group",
			Summary:     "List word groups (term row updated_at DESC)",
			Tags:        []string{"word_group"},
			QueryParams: listWordGroupsQueryParams{},
			Responses: map[int]openAPIResponse{
				200: resp("Word group list", wordgroup.ListWordGroupsResponse{}),
			},
		},
		{
			Method:  "GET",
			Path:    "/word_group/{group_id}",
			Summary: "Get word group detail by group_id",
			Tags:    []string{"word_group"},
			PathParams: struct {
				GroupID string `path:"group_id"`
			}{},
			Responses: map[int]openAPIResponse{200: resp("Word group detail", wordgroup.CreateWordGroupResponse{})},
		},
		{
			Method:  "DELETE",
			Path:    "/word_group/{group_id}",
			Summary: "Delete word group by group_id",
			Tags:    []string{"word_group"},
			PathParams: struct {
				GroupID string `path:"group_id"`
			}{},
			Responses: map[int]openAPIResponse{200: resp("Deleted word group", wordgroup.DeleteWordGroupResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/word_group:batchDelete",
			Summary:     "Batch soft-delete word groups by group_ids",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.BatchDeleteWordGroupsRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Batch deleted word groups", wordgroup.BatchDeleteWordGroupsResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/word_group:merge",
			Summary:     "Merge word groups: soft-delete merged groups' words, recreate master group from term, aliases, description",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.MergeWordGroupsRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Merged word group", wordgroup.CreateWordGroupResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/word_group_conflict:mergeAndAddWord",
			Summary:     "Merge word groups from merges list, add word into group_ids, resolve conflict",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.MergeAndAddWordRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Merged word groups with added word (one item per merge batch)", wordgroup.MergeAndAddWordResponse{})},
		},
		{
			Method:      "POST",
			Path:        "/word_group",
			Summary:     "Create word group",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.CreateWordGroupRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Created word group", wordgroup.CreateWordGroupResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/word_group_conflict",
			Summary:     "List pending word group conflicts (updated_at DESC)",
			Tags:        []string{"word_group"},
			QueryParams: listWordGroupsQueryParams{},
			Responses: map[int]openAPIResponse{
				200: resp("Word group conflict list", wordgroup.ListWordGroupConflictsResponse{}),
			},
		},
		{
			Method:      "POST",
			Path:        "/word_group_conflict:addToGroup",
			Summary:     "Add conflict word to selected groups",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.AddWordGroupConflictToGroupsRequest{}, true),
			Responses: map[int]openAPIResponse{
				200: resp("Conflict word add-to-group result", wordgroup.AddWordGroupConflictToGroupsResponse{}),
			},
		},
		{
			Method:      "POST",
			Path:        "/word_group_conflict:createGroup",
			Summary:     "Create word group from conflict and optionally add conflict word to existing groups",
			Description: "Creates a new word group (term, aliases, description). If group_ids is non-empty, inserts the conflict word as alias into each existing group (skips duplicates). Soft-deletes the conflict row by id.",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.CreateWordGroupFromConflictRequest{}, true),
			Responses: map[int]openAPIResponse{
				200: resp("Created word group from conflict", wordgroup.CreateWordGroupFromConflictResponse{}),
			},
		},
		{
			Method:  "DELETE",
			Path:    "/word_group_conflict/{id}",
			Summary: "Soft-delete a word group conflict by id",
			Tags:    []string{"word_group"},
			PathParams: struct {
				ID string `path:"id"`
			}{},
			Responses: map[int]openAPIResponse{
				200: resp("Deleted word group conflict", wordgroup.DeleteWordGroupConflictResponse{}),
			},
		},
		{
			Method:      "POST",
			Path:        "/inner/word_group:apply",
			Summary:     "Internal: apply word-group actions in batch (algorithm → core)",
			Tags:        []string{"word_group"},
			RequestBody: jsonBodyOf(wordgroup.ApplyWordGroupActionRequest{}, true),
			Responses: map[int]openAPIResponse{
				200: resp("Per-item apply results", wordgroup.ApplyWordGroupActionBatchResponse{}),
			},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/verified",
			Summary:     "Check whether a provider category is ready",
			Description: "Checks the current user's selected provider for the given category first, then falls back to a shared provider selection. This endpoint does not return selectable group details.",
			Tags:        []string{"model_providers"},
			QueryParams: verifiedProviderQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Provider ready state", verifiedProviderOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/provider_groups",
			Summary:     "List verified provider groups for the current user",
			Description: "Lists verified provider groups owned by the current user for the given non-model category (for example ocr or search). Shared provider groups are intentionally excluded from this selectable list.",
			Tags:        []string{"model_providers"},
			QueryParams: verifiedProviderQueryParams{},
			Responses:   map[int]openAPIResponse{200: resp("Current user's verified provider groups", verifiedProviderGroupsOpenAPIResponse{})},
		},
		{
			Method:      "GET",
			Path:        "/model_providers/selected_providers",
			Summary:     "Get selected provider groups (OCR, search, etc.)",
			Description: "Returns the current user's selected provider group for each non-model category.",
			Tags:        []string{"model_providers"},
			Responses:   map[int]openAPIResponse{200: resp("Selected providers", selectedProvidersOpenAPIResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/model_providers/selected_providers",
			Summary:     "Set selected provider group for a category",
			Description: "Upserts selected provider groups by category. Request shape mirrors selected_models: selections contains category and group_id. Send an empty group_id to clear a category selection.",
			Tags:        []string{"model_providers"},
			RequestBody: jsonBodyOf(setSelectedProviderOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: resp("Saved selected providers", selectedProvidersOpenAPIResponse{})},
		},
		{
			Method:      "PUT",
			Path:        "/model_providers/selected_providers/share",
			Summary:     "Set shared provider group for a category",
			Description: "Sets or clears the share flag for a selected provider row. Only one share=true row is allowed per category. Protected by document.write permission.",
			Tags:        []string{"model_providers"},
			RequestBody: jsonBodyOf(setSharedProviderOpenAPIRequest{}, true),
			Responses:   map[int]openAPIResponse{200: refResp("Updated share flag", "EmptyObject")},
		},
	}
}
