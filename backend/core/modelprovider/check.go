package modelprovider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/credentialvault"
	"lazymind/core/log"
	"lazymind/core/store"
)

const modelProviderCheckTimeout = 5 * time.Minute
const cloudServiceCheckTimeout = 30 * time.Second

const (
	minerUCheckFileName        = "lazymind-key-check.pdf"
	paddleOCRDefaultModel      = "PaddleOCR-VL-1.6"
	paddleOCROptionalPayload   = `{"useDocOrientationClassify":false,"useDocUnwarping":false,"useChartRecognition":true}`
	paddleOCRAcceptedNoFileMsg = "PaddleOCR API key accepted"
	minerUAcceptedMsg          = "MinerU API key accepted"
	tavilyAcceptedMsg          = "Tavily API key accepted"
	bingSearchAcceptedMsg      = "Bing Search API key accepted"
	googleSearchAcceptedMsg    = "Google Custom Search API key accepted"
	bochaSearchAcceptedMsg     = "Bocha Search API key accepted"
	sciverseSearchAcceptedMsg  = "Sciverse API key accepted"
	searchAPIAcceptedMsg       = "SearchApi API key accepted"
	keenableSearchAcceptedMsg  = "Keenable search accepted"
)

var sciverseDefaultMetaFields = []string{
	"title",
	"doi",
	"doc_id",
	"abstract",
	"author",
	"publication_published_year",
	"publication_venue_name_unified",
}

// recentVerifyCache stores sha256(group_id+base_url+api_key) → expiry time for dry_run results.
// Single-instance only; replace with Redis for multi-instance deployments.
var recentVerifyCache sync.Map

type checkModelProviderRequest struct {
	ProviderName string `json:"provider_name"`
	BaseURL      string `json:"base_url"`
	APIKey       string `json:"api_key"`
	DryRun       bool   `json:"dry_run"`
	Model        string `json:"model,omitempty"`
}

// algoModelCheckBody matches the read-only algorithm POST /api/model/check contract.
type algoModelCheckBody struct {
	Model           string                                   `json:"model,omitempty"`
	ModelsURL       string                                   `json:"models_url,omitempty"`
	Source          string                                   `json:"source"`
	URL             string                                   `json:"url"`
	APIKey          string                                   `json:"api_key"`
	SkipAuth        bool                                     `json:"skip_auth,omitempty"`
	RequestAdvanced *credentialvault.ProviderRequestAdvanced `json:"request_advanced,omitempty"`
}

// modelCheckResponse mirrors the algorithm /api/model/check JSON (internal parse only).
type modelCheckResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Model   string `json:"model,omitempty"`
	Source  string `json:"source,omitempty"`
	URL     string `json:"url,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// CheckModelProviderData is the API response for a model check (mirrors algorithm fields we expose).
type CheckModelProviderData struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// doCheck calls the appropriate algorithm endpoint based on provider category and returns the result.
func doCheck(ctx context.Context, category, providerName, baseURL, apiKey, model string, advanced ...credentialvault.ProviderRequestAdvanced) (*modelCheckResponse, error) {
	var checkEndpoint string
	switch category {
	case "ocr":
		checkEndpoint = "/api/ocr/check"
	case "search":
		checkEndpoint = "/api/search/check"
	default:
		checkEndpoint = "/api/model/check"
	}
	upstream := common.JoinURL(common.ChatServiceEndpoint(), checkEndpoint)
	body := algoModelCheckBody{
		Model:    model,
		Source:   LazyLLMSource(providerName),
		URL:      LazyLLMBaseURL(providerName, baseURL),
		APIKey:   apiKey,
		SkipAuth: apiKey == "",
	}
	if checkEndpoint == "/api/model/check" {
		if len(advanced) > 0 && !advanced[0].Empty() {
			body.RequestAdvanced = &advanced[0]
		}
		modelsURL, err := ProviderModelsListURL(providerName, baseURL)
		if err != nil {
			return &modelCheckResponse{Success: false, Message: "provider connection check failed", Reason: "invalid_request"}, nil
		}
		body.ModelsURL = modelsURL
	}
	var result modelCheckResponse
	if err := common.ApiPost(ctx, upstream, body, nil, &result, modelProviderCheckTimeout); err != nil {
		var httpErr *common.HTTPError
		reason := FailureCodeForRemoteModels(0, nil, err)
		if errors.As(err, &httpErr) {
			reason = FailureCodeForRemoteModels(httpErr.StatusCode, httpErr.Body, nil)
		}
		return &modelCheckResponse{Success: false, Message: "provider connection check failed", Reason: reason}, errors.New("provider connection check failed")
	}
	if !result.Success {
		result.Reason = safeConnectionReason(result.Reason)
		result.Message = "provider connection check failed"
	} else {
		result.Reason = ""
		result.Message = "model connection is available"
	}
	return &result, nil
}

func doProviderGroupCheck(ctx context.Context, category, providerName, baseURL, apiKey, model string, parents ...orm.UserModelProvider) (*modelCheckResponse, error) {
	if category == "ocr" && isSupportedOCRCloudProvider(providerName) {
		return doOCRCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	}
	if usesSearchCloudServiceCheck(category, providerName) {
		return doSearchCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	}
	var advanced credentialvault.ProviderRequestAdvanced
	if len(parents) > 0 && hasSharedProviderEndpoint(parents[0]) {
		var err error
		advanced, err = ResolveProviderRequestAdvanced(parents[0])
		if err != nil {
			return nil, errors.New("read advanced request configuration failed")
		}
	}
	if category == "model" && model == "" && len(parents) > 0 {
		brand, _ := ProviderServiceIdentity(parents[0])
		source := LazyLLMSource(providerName)
		if brand == "Doubao" && (source == "doubao" || source == "openai" || source == "claude") {
			return doArkCredentialCheck(ctx, providerName, baseURL, apiKey, advanced)
		}
	}
	return doCheck(ctx, category, providerName, baseURL, apiKey, model, advanced)
}

func isSupportedOCRCloudProvider(providerName string) bool {
	switch normalizeProviderName(providerName) {
	case "mineru", "paddleocr":
		return true
	default:
		return false
	}
}

func isSupportedSearchCloudProvider(providerName string) bool {
	switch normalizeProviderName(providerName) {
	case "openalex", "tavily", "bing", "bingsearch", "google", "googlesearch", "googlecustomsearch", "bocha", "bochasearch", "sciverse", "sciversesearch", "searchapi", "searchapisearch", "keenable", "keenablesearch":
		return true
	default:
		return false
	}
}

func usesSearchCloudServiceCheck(category, providerName string) bool {
	if category == "search" {
		return true
	}
	return category == "datasource" && isSupportedSearchCloudProvider(providerName)
}

func shouldVerifyCloudServiceOnSave(category, providerName string) bool {
	return usesSearchCloudServiceCheck(category, providerName) || category == "ocr" && isSupportedOCRCloudProvider(providerName)
}

func doOCRCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	switch normalizeProviderName(providerName) {
	case "mineru":
		return doMinerUCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	case "paddleocr":
		return doPaddleOCRCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	default:
		return &modelCheckResponse{Success: false, Message: "unsupported OCR cloud service"}, nil
	}
}

func doSearchCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	switch normalizeProviderName(providerName) {
	case "openalex":
		endpoint, err := url.Parse(strings.TrimRight(baseURL, "/") + "/works")
		if err != nil {
			return nil, err
		}
		q := endpoint.Query()
		q.Set("search", "retrieval augmented generation")
		q.Set("per-page", "1")
		q.Set("api_key", apiKey)
		endpoint.RawQuery = q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return nil, err
		}
		return doSearchServiceCheckRequest(req, providerName, baseURL, apiKey, "OpenAlex API key accepted")

	case "tavily":
		return doTavilySearchCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	case "bing", "bingsearch":
		return doBingSearchCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	case "google", "googlesearch", "googlecustomsearch":
		return doGoogleCustomSearchCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	case "bocha", "bochasearch":
		return doBochaSearchCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	case "sciverse", "sciversesearch":
		return doSciverseSearchCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	case "searchapi", "searchapisearch":
		return doSearchAPICloudServiceCheck(ctx, providerName, baseURL, apiKey)
	case "keenable", "keenablesearch":
		return doKeenableSearchCloudServiceCheck(ctx, providerName, baseURL, apiKey)
	default:
		return &modelCheckResponse{Success: false, Message: "unsupported search cloud service"}, nil
	}
}

func doMinerUCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	payload := map[string]any{
		"files": []map[string]string{
			{"name": minerUCheckFileName},
		},
		"model_version": "vlm",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal mineru check body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, minerUFileURLBatchEndpoint(baseURL), bytes.NewReader(body))
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	// mineru.net serves a *.mineru.org.cn wildcard cert that does not cover mineru.net,
	// so standard TLS verification fails. Skip verification for this specific check only.
	client := &http.Client{
		Timeout: cloudServiceCheckTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
		},
	}
	return doCloudServiceCheckRequestWithClient(client, req, providerName, baseURL, apiKey, minerUAcceptedMsg)
}

func doPaddleOCRCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("model", paddleOCRDefaultModel); err != nil {
		return nil, fmt.Errorf("write paddleocr model field: %w", err)
	}
	if err := writer.WriteField("optionalPayload", paddleOCROptionalPayload); err != nil {
		return nil, fmt.Errorf("write paddleocr optional payload: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close paddleocr multipart body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(baseURL), &body)
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "bearer "+apiKey)

	return doCloudServiceCheckRequest(req, providerName, baseURL, apiKey, paddleOCRAcceptedNoFileMsg)
}

func doTavilySearchCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	payload := map[string]any{
		"query":       "lazymind key check",
		"max_results": 1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal tavily check body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tavilySearchEndpoint(baseURL), bytes.NewReader(body))
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	return doSearchServiceCheckRequest(req, providerName, baseURL, apiKey, tavilyAcceptedMsg)
}

func doBingSearchCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	endpoint, err := addQueryParams(bingSearchEndpoint(baseURL), url.Values{
		"q":              []string{"lazymind key check"},
		"count":          []string{"1"},
		"responseFilter": []string{"Webpages"},
	})
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Ocp-Apim-Subscription-Key", apiKey)

	return doSearchServiceCheckRequest(req, providerName, baseURL, apiKey, bingSearchAcceptedMsg)
}

func doGoogleCustomSearchCloudServiceCheck(ctx context.Context, providerName, baseURL, credential string) (*modelCheckResponse, error) {
	apiKey, searchEngineID := splitGoogleCustomSearchCredential(credential)
	if apiKey == "" || searchEngineID == "" {
		return &modelCheckResponse{
			Success: false,
			Message: "Google Custom Search requires API Key and Search Engine ID",
			Source:  providerName,
			URL:     baseURL,
		}, nil
	}
	endpoint, err := addQueryParams(googleCustomSearchEndpoint(baseURL), url.Values{
		"key": []string{apiKey},
		"cx":  []string{searchEngineID},
		"q":   []string{"lazymind key check"},
		"num": []string{"1"},
	})
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), credential), Source: providerName, URL: baseURL}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), credential), Source: providerName, URL: baseURL}, nil
	}

	return doSearchServiceCheckRequest(req, providerName, baseURL, credential, googleSearchAcceptedMsg)
}

func doBochaSearchCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	payload := map[string]any{
		"query": "lazymind key check",
		"count": 1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal bocha check body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bochaSearchEndpoint(baseURL), bytes.NewReader(body))
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	return doSearchServiceCheckRequest(req, providerName, baseURL, apiKey, bochaSearchAcceptedMsg)
}

func doSciverseSearchCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	payload := map[string]any{
		"fields":    sciverseDefaultMetaFields,
		"page":      1,
		"query":     "lazymind key check",
		"page_size": 1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal sciverse check body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sciverseMetaSearchEndpoint(baseURL), bytes.NewReader(body))
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	return doSearchServiceCheckRequest(req, providerName, baseURL, apiKey, sciverseSearchAcceptedMsg)
}

func minerUFileURLBatchEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/file-urls/batch") {
		return base
	}
	return common.JoinURL(base, "file-urls/batch")
}

func tavilySearchEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/search") {
		return base
	}
	return common.JoinURL(base, "search")
}

func bingSearchEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/v7.0/search") {
		return base
	}
	return common.JoinURL(base, "v7.0/search")
}

func googleCustomSearchEndpoint(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/")
}

func bochaSearchEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/v1/web-search") {
		return base
	}
	return common.JoinURL(base, "v1/web-search")
}

func sciverseMetaSearchEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/meta-search") {
		return base
	}
	return common.JoinURL(base, "meta-search")
}

// doSearchAPICloudServiceCheck reads the account endpoint, so checking a key does not run a search.
func doSearchAPICloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, common.JoinURL(baseURL, "me"), nil)
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)

	return doSearchServiceCheckRequest(req, providerName, baseURL, apiKey, searchAPIAcceptedMsg)
}

func doKeenableSearchCloudServiceCheck(ctx context.Context, providerName, baseURL, apiKey string) (*modelCheckResponse, error) {
	payload := map[string]any{
		"query":       "lazymind key check",
		"max_results": 1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal keenable check body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, keenableSearchEndpoint(baseURL, apiKey), bytes.NewReader(body))
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey)}, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Keenable-Title", "LazyMind")
	if strings.TrimSpace(apiKey) != "" && strings.ToLower(strings.TrimSpace(apiKey)) != "public" {
		req.Header.Set("X-API-Key", apiKey)
	}

	return doSearchServiceCheckRequest(req, providerName, baseURL, apiKey, keenableSearchAcceptedMsg)
}

func keenableSearchEndpoint(baseURL, apiKey string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/v1/search") || strings.HasSuffix(base, "/v1/search/public") {
		return base
	}
	if strings.TrimSpace(apiKey) != "" && strings.ToLower(strings.TrimSpace(apiKey)) != "public" {
		return common.JoinURL(base, "v1/search")
	}
	return common.JoinURL(base, "v1/search/public")
}

func splitGoogleCustomSearchCredential(credential string) (string, string) {
	parts := strings.SplitN(strings.TrimSpace(credential), "|", 2)
	if len(parts) != 2 {
		return strings.TrimSpace(credential), ""
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

func addQueryParams(rawURL string, values url.Values) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	for key, entries := range values {
		for _, entry := range entries {
			query.Add(key, entry)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func doSearchServiceCheckRequest(req *http.Request, providerName, baseURL, apiKey, successMessage string) (*modelCheckResponse, error) {
	resp, err := (&http.Client{Timeout: cloudServiceCheckTimeout}).Do(req)
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey), Source: providerName, URL: baseURL}, nil
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey), Source: providerName, URL: baseURL}, nil
	}
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return &modelCheckResponse{Success: true, Message: successMessage, Source: providerName, URL: baseURL}, nil
	}

	message := cloudServiceCheckFailureMessage(resp.StatusCode, respBytes, apiKey)
	return &modelCheckResponse{Success: false, Message: message, Source: providerName, URL: baseURL}, nil
}

func doCloudServiceCheckRequest(req *http.Request, providerName, baseURL, apiKey, successMessage string) (*modelCheckResponse, error) {
	return doCloudServiceCheckRequestWithClient(
		&http.Client{Timeout: cloudServiceCheckTimeout},
		req, providerName, baseURL, apiKey, successMessage,
	)
}

func doCloudServiceCheckRequestWithClient(client *http.Client, req *http.Request, providerName, baseURL, apiKey, successMessage string) (*modelCheckResponse, error) {
	resp, err := client.Do(req)
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey), Source: providerName, URL: baseURL}, nil
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return &modelCheckResponse{Success: false, Message: safeCheckMessage(err.Error(), apiKey), Source: providerName, URL: baseURL}, nil
	}
	if cloudServiceCheckAccepted(resp.StatusCode, respBytes) {
		return &modelCheckResponse{Success: true, Message: successMessage, Source: providerName, URL: baseURL}, nil
	}

	message := cloudServiceCheckFailureMessage(resp.StatusCode, respBytes, apiKey)
	return &modelCheckResponse{Success: false, Message: message, Source: providerName, URL: baseURL}, nil
}

func cloudServiceCheckAccepted(statusCode int, respBytes []byte) bool {
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		return true
	}
	if statusCode == http.StatusBadRequest || statusCode == http.StatusUnprocessableEntity {
		return !looksLikeAuthFailure(respBytes)
	}
	return false
}

func looksLikeAuthFailure(respBytes []byte) bool {
	text := strings.ToLower(strings.TrimSpace(string(respBytes)))
	if text == "" {
		return false
	}
	authSignals := []string{
		"unauthorized",
		"forbidden",
		"invalid token",
		"invalid api key",
		"invalid apikey",
		"api key invalid",
		"token invalid",
		"authentication",
		"authorization",
	}
	for _, signal := range authSignals {
		if strings.Contains(text, signal) {
			return true
		}
	}
	return false
}

func cloudServiceCheckFailureMessage(statusCode int, respBytes []byte, apiKey string) string {
	message := extractCloudServiceMessage(respBytes)
	if message == "" {
		message = fmt.Sprintf("cloud service returned HTTP %d", statusCode)
	}
	return safeCheckMessage(message, apiKey)
}

func extractCloudServiceMessage(respBytes []byte) string {
	body := strings.TrimSpace(string(respBytes))
	if body == "" {
		return ""
	}
	var payload any
	if err := json.Unmarshal(respBytes, &payload); err != nil {
		return body
	}
	return extractCloudServiceMessageValue(payload)
}

func extractCloudServiceMessageValue(value any) string {
	switch v := value.(type) {
	case map[string]any:
		for _, key := range []string{"message", "msg", "error", "detail", "reason", "errorMsg"} {
			if raw, ok := v[key]; ok {
				if text := extractCloudServiceMessageValue(raw); text != "" {
					return text
				}
			}
		}
		for _, raw := range v {
			if text := extractCloudServiceMessageValue(raw); text != "" {
				return text
			}
		}
	case []any:
		for _, raw := range v {
			if text := extractCloudServiceMessageValue(raw); text != "" {
				return text
			}
		}
	case string:
		return strings.TrimSpace(v)
	case float64, bool, int, int64, uint64:
		return fmt.Sprint(v)
	}
	return ""
}

func safeCheckMessage(message, apiKey string) string {
	const maxLen = 240
	text := strings.TrimSpace(strings.Join(strings.Fields(message), " "))
	if apiKey != "" {
		text = strings.ReplaceAll(text, apiKey, "[api_key]")
	}
	if text == "" {
		text = "cloud service verification failed"
	}
	if len(text) > maxLen {
		return text[:maxLen] + "..."
	}
	return text
}

func normalizeProviderName(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return -1
	}, value)
}

// verifyCheckCacheKey returns the sha256 hex key for the dry_run cache.
func verifyCheckCacheKey(groupID, baseURL, apiKey string) string {
	h := sha256.Sum256([]byte(groupID + "|" + baseURL + "|" + apiKey))
	return fmt.Sprintf("%x", h)
}

// CheckGroup proxies to the algorithm service for connectivity validation.
// Supports dry_run=true (test only, no DB write) and dry_run=false (test + persist the result).
func CheckGroup(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		checkModelProviderRequest
		APIKey *string `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		common.ReplyErr(w, "invalid body", http.StatusBadRequest)
		return
	}
	req := payload.checkModelProviderRequest
	if payload.APIKey != nil {
		req.APIKey = *payload.APIKey
	}
	urlStr := strings.TrimSpace(req.BaseURL)
	submittedURL := urlStr
	apiKey := strings.TrimSpace(req.APIKey)
	model := strings.TrimSpace(req.Model)

	userID := strings.TrimSpace(store.UserID(r))
	if userID == "" {
		common.ReplyErr(w, "missing X-User-Id", http.StatusBadRequest)
		return
	}
	parentID := strings.TrimSpace(mux.Vars(r)["model_provider_id"])
	groupID := strings.TrimSpace(mux.Vars(r)["group_id"])
	if parentID == "" || groupID == "" {
		common.ReplyErr(w, "missing model_provider_id or group_id", http.StatusBadRequest)
		return
	}
	db := store.DB()
	if db == nil {
		common.ReplyErr(w, "store not initialized", http.StatusInternalServerError)
		return
	}

	// Load parent provider to determine category for routing.
	var parent orm.UserModelProvider
	if err := db.WithContext(r.Context()).
		Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", parentID, userID).
		Take(&parent).Error; err != nil {
		common.ReplyErr(w, "model provider not found", http.StatusNotFound)
		return
	}
	// The provider in the path is authoritative. A custom Base URL may be an
	// official API reverse proxy, so it must not change the provider source.
	source := RuntimeProviderName(parent)
	urlStr = LazyLLMBaseURL(RuntimeProviderName(parent), urlStr)
	var group orm.UserModelProviderGroup
	if err := db.WithContext(r.Context()).
		Where("id = ? AND user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", groupID, parentID, userID).
		Take(&group).Error; err != nil {
		common.ReplyErr(w, "group not found", http.StatusNotFound)
		return
	}
	if hasSharedProviderEndpoint(parent) {
		checkSharedProviderGroup(w, r, db, parent, group, req, payload.APIKey != nil)
		return
	}
	urlStr = connectionBaseURL(parent, urlStr)
	if urlStr == "" {
		urlStr = connectionBaseURL(parent, group.BaseURL)
	}
	if urlStr == "" {
		common.ReplyErr(w, "base_url is required", http.StatusBadRequest)
		return
	}
	if payload.APIKey == nil {
		storedKey, err := apiKeyForGroup(db.WithContext(r.Context()), &group)
		if err != nil {
			common.ReplyErr(w, "decrypt api key failed", http.StatusInternalServerError)
			return
		}
		if keys := splitAPIKeys(storedKey); len(keys) > 0 {
			apiKey = keys[0]
		}
	}
	// Official hosted endpoints require credentials. Self-hosted/custom
	// endpoints may deliberately run without authentication.
	if apiKey == "" && providerAPIKeyRequiredForBaseURL(r.Context(), db, parent, urlStr) {
		common.ReplyErr(w, "api_key is required", http.StatusBadRequest)
		return
	}

	checkStart := time.Now()
	algo, err := doProviderGroupCheck(r.Context(), parent.Category, source, urlStr, apiKey, model, parent)
	if !req.DryRun {
		verified := err == nil && algo != nil && algo.Success
		now := time.Now()
		updates := map[string]interface{}{
			"is_verified": verified,
			"updated_at":  now,
		}
		// The check request normally echoes the group's stored URL. When the
		// official provider URL was canonicalized for verification, persist the
		// same canonical value so runtime selection and UI display stay aligned.
		if !hasSharedProviderEndpoint(parent) && verified && normalizeBaseURLForCompare(group.BaseURL) == normalizeBaseURLForCompare(submittedURL) &&
			normalizeBaseURLForCompare(group.BaseURL) != normalizeBaseURLForCompare(urlStr) {
			updates["base_url"] = urlStr
		}
		tx := db.WithContext(r.Context()).
			Model(&orm.UserModelProviderGroup{}).
			Where("id = ? AND user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL AND base_url = ? AND credential_revision = ?", groupID, parentID, userID, group.BaseURL, group.CredentialRevision).
			Updates(updates)
		if tx.Error != nil {
			common.ReplyErr(w, "update group verify status failed", http.StatusInternalServerError)
			return
		}
		if tx.RowsAffected == 0 {
			var count int64
			db.WithContext(r.Context()).Model(&orm.UserModelProviderGroup{}).Where("id = ? AND user_model_provider_id = ? AND create_user_id = ? AND deleted_at IS NULL", groupID, parentID, userID).Count(&count)
			if count > 0 {
				common.ReplyErr(w, errConnectionChanged.Error(), http.StatusConflict)
			} else {
				common.ReplyErr(w, "group not found", http.StatusNotFound)
			}
			return
		}
	}
	if err != nil {
		log.Logger.Error().
			Err(err).
			Str("category", parent.Category).
			Str("provider_name", source).
			Str("base_url", urlStr).
			Str("user_id", userID).
			Dur("timeout", modelProviderCheckTimeout).
			Dur("elapsed", time.Since(checkStart)).
			Msg("model provider check failed")
		common.ReplyErrWithData(w, err.Error(), algo, http.StatusBadGateway)
		return
	}

	if req.DryRun {
		// dry_run: only test connectivity, do not write DB; cache result for 5 min.
		if algo.Success {
			cacheKey := verifyCheckCacheKey(groupID, urlStr, apiKey)
			recentVerifyCache.Store(cacheKey, time.Now().Add(5*time.Minute))
		}
		common.ReplyOK(w, CheckModelProviderData{Success: algo.Success, Message: algo.Message, Reason: algo.Reason})
		return
	}

	common.ReplyOK(w, CheckModelProviderData{Success: algo.Success, Message: algo.Message, Reason: algo.Reason})
}
