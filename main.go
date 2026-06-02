package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

//go:embed static/*
var staticFiles embed.FS

type config struct {
	Addr          string
	LiteLLMBase   string
	LiteLLMAPIKey string
	Model         string
	LoginUser     string
	LoginPass     string
	APITimeout    time.Duration
}

type server struct {
	cfg          config
	client       *http.Client
	sessionToken string
}

type summarizeRequest struct {
	Text        string `json:"text"`
	MeetingName string `json:"meeting_name"`
	Language    string `json:"language"`
	Detail      string `json:"detail"`
}

type summarizeResponse struct {
	Summary string `json:"summary"`
	Model   string `json:"model"`
}

type openAIChatRequest struct {
	Model       string          `json:"model"`
	Messages    []openAIMessage `json:"messages"`
	Temperature float64         `json:"temperature"`
	MaxTokens   int             `json:"max_tokens"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIChatResponse struct {
	Choices []struct {
		Message      openAIMessage `json:"message"`
		FinishReason string        `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage *openAIUsage `json:"usage,omitempty"`
}

type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func main() {
	cfg := loadConfig()
	srv := &server{
		cfg:          cfg,
		sessionToken: randomToken(),
		client: &http.Client{
			Timeout: cfg.APITimeout,
		},
	}

	staticRoot, err := fs.Sub(staticFiles, "static")
	if err != nil {
		log.Fatal(err)
	}

	fileServer := http.FileServer(http.FS(staticRoot))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", srv.handleLoginPage)
	mux.HandleFunc("POST /api/login", srv.handleLogin)
	mux.HandleFunc("POST /api/logout", srv.handleLogout)
	mux.HandleFunc("GET /api/health", srv.requireAuth(srv.handleHealth))
	mux.HandleFunc("POST /api/extract", srv.requireAuth(srv.handleExtract))
	mux.HandleFunc("POST /api/summarize", srv.requireAuth(srv.handleSummarize))
	mux.Handle("/static/", http.StripPrefix("/static/", fileServer))
	mux.HandleFunc("/", srv.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		fileServer.ServeHTTP(w, r)
	}))

	log.Printf("meeting summary web listening on %s, model=%s, litellm=%s", cfg.Addr, cfg.Model, cfg.LiteLLMBase)
	if err := http.ListenAndServe(cfg.Addr, mux); err != nil {
		log.Fatal(err)
	}
}

func loadConfig() config {
	return config{
		Addr:          env("ADDR", ":16025"),
		LiteLLMBase:   strings.TrimRight(env("LITELLM_BASE_URL", "http://127.0.0.1:4000/v1"), "/"),
		LiteLLMAPIKey: env("LITELLM_API_KEY", "sk-local"),
		Model:         env("LITELLM_MODEL", "gemma-local-gpu0"),
		LoginUser:     env("LOGIN_USER", "renault"),
		LoginPass:     env("LOGIN_PASSWORD", "renault123"),
		APITimeout:    5 * time.Minute,
	}
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func (s *server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
		"model":  s.cfg.Model,
		"api":    s.cfg.LiteLLMBase,
	})
}

func (s *server) handleSummarize(w http.ResponseWriter, r *http.Request) {
	var req summarizeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}

	req.Text = normalizeTranscript(req.Text)
	req.MeetingName = strings.TrimSpace(req.MeetingName)
	req.Language = normalizeLanguage(req.Language)
	req.Detail = normalizeDetail(req.Detail)
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "请先上传或粘贴会议文本")
		return
	}

	summary, err := s.summarize(r.Context(), req)
	if err != nil {
		log.Printf("summarize failed: %v", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, summarizeResponse{
		Summary: summary,
		Model:   s.cfg.Model,
	})
}

func (s *server) summarize(ctx context.Context, req summarizeRequest) (string, error) {
	maxTokens := estimateMaxTokens(req.Text, req.Detail)
	result, finishReason, usage, err := s.callLiteLLM(ctx, req, maxTokens)
	if err != nil {
		return "", err
	}
	logSummaryResult(req, maxTokens, finishReason, usage, result)
	if finishReason == "length" {
		retryTokens := retryMaxTokens(maxTokens, req.Detail)
		if retryTokens > maxTokens {
			log.Printf("summary reached max_tokens, retrying with larger budget: first=%d retry=%d", maxTokens, retryTokens)
			result, finishReason, usage, err = s.callLiteLLM(ctx, req, retryTokens)
			if err != nil {
				return "", err
			}
			logSummaryResult(req, retryTokens, finishReason, usage, result)
		}
	}
	if finishReason == "length" {
		return "", errors.New("会议纪要生成达到输出上限，已避免返回半截结果；请减少原文长度、选择“简洁”，或提高服务的最大输出配置")
	}
	return result, nil
}

func (s *server) callLiteLLM(ctx context.Context, req summarizeRequest, maxTokens int) (string, string, *openAIUsage, error) {
	chatReq := openAIChatRequest{
		Model: s.cfg.Model,
		Messages: []openAIMessage{
			{
				Role:    "system",
				Content: buildSystemPrompt(req.Language, req.Detail),
			},
			{
				Role:    "user",
				Content: buildUserPrompt(req),
			},
		},
		Temperature: 0.2,
		MaxTokens:   maxTokens,
	}

	body, err := json.Marshal(chatReq)
	if err != nil {
		return "", "", nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.LiteLLMBase+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", "", nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+s.cfg.LiteLLMAPIKey)

	resp, err := s.client.Do(httpReq)
	if err != nil {
		return "", "", nil, fmt.Errorf("调用 LiteLLM 会议纪要模型失败: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", "", nil, fmt.Errorf("读取 LiteLLM 响应失败: %w", err)
	}

	var chatResp openAIChatResponse
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return "", "", nil, fmt.Errorf("LiteLLM 返回非 JSON: %s", strings.TrimSpace(string(respBody)))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if chatResp.Error != nil && chatResp.Error.Message != "" {
			return "", "", chatResp.Usage, fmt.Errorf("LiteLLM 返回 %d: %s", resp.StatusCode, chatResp.Error.Message)
		}
		return "", "", chatResp.Usage, fmt.Errorf("LiteLLM 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if chatResp.Error != nil && chatResp.Error.Message != "" {
		return "", "", chatResp.Usage, errors.New(chatResp.Error.Message)
	}
	if len(chatResp.Choices) == 0 {
		return "", "", chatResp.Usage, errors.New("LiteLLM 没有返回会议纪要")
	}

	result := strings.TrimSpace(chatResp.Choices[0].Message.Content)
	if result == "" {
		return "", chatResp.Choices[0].FinishReason, chatResp.Usage, errors.New("LiteLLM 返回空会议纪要")
	}
	return result, chatResp.Choices[0].FinishReason, chatResp.Usage, nil
}

func buildSystemPrompt(language, detail string) string {
	return fmt.Sprintf(`You are a senior executive assistant who writes precise and complete meeting minutes.
Write the minutes in %s.
Use Markdown.
Extract only facts supported by the transcript. If a field is missing, write "未提及" or the equivalent in the target language.
Preserve names, numbers, dates, product names, technical terms, risks, decisions, owners, deadlines, and open questions.
Do not invent attendees, conclusions, action owners, or dates.
The output must include these sections:
# 会议纪要
## 基本信息
## 参会人员
## 会议目标
## 议题与讨论要点
## 关键结论
## 待办事项
## 风险与问题
## 后续安排
Detail level: %s.`, languageName(language), detailName(detail))
}

func buildUserPrompt(req summarizeRequest) string {
	name := req.MeetingName
	if name == "" {
		name = "未命名会议"
	}
	return fmt.Sprintf("会议名称：%s\n\n会议原文：\n%s", name, req.Text)
}

func normalizeTranscript(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.TrimSpace(text)
}

func normalizeLanguage(language string) string {
	switch strings.TrimSpace(language) {
	case "en":
		return "en"
	default:
		return "zh"
	}
}

func normalizeDetail(detail string) string {
	switch strings.TrimSpace(detail) {
	case "brief", "detailed":
		return strings.TrimSpace(detail)
	default:
		return "standard"
	}
}

func languageName(code string) string {
	switch code {
	case "en":
		return "English"
	default:
		return "Chinese"
	}
}

func detailName(detail string) string {
	switch detail {
	case "brief":
		return "brief and executive-friendly"
	case "detailed":
		return "detailed, with complete discussion points and action-item context"
	default:
		return "standard, concise but complete"
	}
}

func estimateMaxTokens(text, detail string) int {
	runes := len([]rune(text))
	maxTokens := runes/2 + 2200
	if detail == "brief" {
		maxTokens = runes/3 + 1800
	}
	if detail == "detailed" {
		maxTokens = runes/2 + 3600
	}
	if maxTokens < 1600 {
		return 1600
	}
	if maxTokens > 12000 {
		return 12000
	}
	return maxTokens
}

func retryMaxTokens(current int, detail string) int {
	limit := 16000
	if detail == "brief" {
		limit = 12000
	}
	if current >= limit {
		return current
	}
	next := current * 2
	if next > limit {
		return limit
	}
	return next
}

func logSummaryResult(req summarizeRequest, maxTokens int, finishReason string, usage *openAIUsage, result string) {
	if usage == nil {
		log.Printf("summary result detail=%s input_chars=%d max_tokens=%d finish_reason=%q output_chars=%d",
			req.Detail, len([]rune(req.Text)), maxTokens, finishReason, len([]rune(result)))
		return
	}
	log.Printf("summary result detail=%s input_chars=%d max_tokens=%d finish_reason=%q output_chars=%d prompt_tokens=%d completion_tokens=%d total_tokens=%d",
		req.Detail,
		len([]rune(req.Text)),
		maxTokens,
		finishReason,
		len([]rune(result)),
		usage.PromptTokens,
		usage.CompletionTokens,
		usage.TotalTokens)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
