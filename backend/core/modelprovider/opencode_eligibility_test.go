package modelprovider

import "testing"

func TestResolveOpenCodeModel(t *testing.T) {
	tests := []struct {
		name, provider, model, baseURL, technicalType string
		isDefault                                     bool
		wantOK                                        bool
		wantModel, wantBaseURL                        string
	}{
		{"qwen llm", "Qwen", "qwen-plus", "https://dashscope.aliyuncs.com/", "llm", true, true, "alibaba-cn/qwen-plus", "https://dashscope.aliyuncs.com/compatible-mode/v1"},
		{"openai vlm", "OpenAI", "gpt-6-luna", "https://api.openai.com/v1/", "vlm", true, true, "openai/gpt-6-luna", "https://api.openai.com/v1"},
		{"pr14 openai addition", "OpenAI", "gpt-5.5", "https://api.openai.com/v1/", "vlm", true, true, "openai/gpt-5.5", "https://api.openai.com/v1"},
		{"retired openai ids rejected", "OpenAI", "gpt-5", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"retired openai ids rejected", "OpenAI", "gpt-5-mini", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"retired openai ids rejected", "OpenAI", "gpt-5-nano", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"retired openai ids rejected", "OpenAI", "gpt-5-pro", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"retired openai ids rejected", "OpenAI", "o3", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"deprecated openai ids rejected", "OpenAI", "gpt-4.1", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"deprecated openai ids rejected", "OpenAI", "gpt-4.1-mini", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"deprecated openai ids rejected", "OpenAI", "gpt-4o-mini", "https://api.openai.com/v1/", "vlm", true, false, "", ""},
		{"namespaced id preserved", "SiliconFlow", "Pro/moonshotai/Kimi-K2.6", "https://api.siliconflow.cn/v1/", "vlm", true, true, "siliconflow-cn/Pro/moonshotai/Kimi-K2.6", "https://api.siliconflow.cn/v1"},
		{"custom chat model uses known provider adapter", "OpenAI", "deepseek-v4-flash", "https://gateway.example.com/v1/", "llm", false, true, "openai/deepseek-v4-flash", "https://gateway.example.com/v1"},
		{"unknown built-in model rejected", "OpenAI", "deepseek-v4-flash", "https://gateway.example.com/v1/", "llm", true, false, "", ""},
		{"unsupported siliconflow built-in rejected", "SiliconFlow", "Qwen/Qwen3-8B", "https://api.siliconflow.cn/v1/", "llm", true, false, "", ""},
		{"unknown namespace rejected", "SiliconFlow", "Other/Kimi-K2.6", "https://api.siliconflow.cn/v1/", "llm", true, false, "", ""},
		{"unknown provider rejected", "Custom", "gpt-6-luna", "https://example.com/v1", "llm", false, false, "", ""},
		{"non chat model rejected", "Qwen", "qwen-plus", "https://dashscope.aliyuncs.com/", "embed", false, false, "", ""},
		{"empty endpoint rejected", "OpenAI", "gpt-6-luna", "", "vlm", false, false, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ResolveOpenCodeModel(tt.provider, tt.model, tt.baseURL, tt.technicalType, tt.isDefault)
			if ok != tt.wantOK || got.Model != tt.wantModel || got.BaseURL != tt.wantBaseURL {
				t.Fatalf("ResolveOpenCodeModel() = (%+v, %v), want model=%q baseURL=%q ok=%v", got, ok, tt.wantModel, tt.wantBaseURL, tt.wantOK)
			}
		})
	}
}
