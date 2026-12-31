package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type chatRequest struct {
	Model         string            `json:"model"`
	Messages      []json.RawMessage `json:"messages"`
	Tools         []json.RawMessage `json:"tools,omitempty"`
	ToolChoice    json.RawMessage   `json:"tool_choice,omitempty"`
	Stream        bool              `json:"stream,omitempty"`
	StreamOptions *streamOptions    `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

type OpenAIToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Server struct {
	oc            *OpenCode
	modelMu       sync.Mutex
	models        []ModelInfo
	modelsFetched time.Time
}

func NewServer(oc *OpenCode) *Server {
	return &Server{oc: oc}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/v1/models", s.handleModels)
	mux.HandleFunc("/models", s.handleModels)
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeOpenAIError(w, http.StatusNotFound, "not_found", "route not found")
	})
	return withCORS(withLogging(mux))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "opencode-openai-proxy",
	})
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	models, err := s.listModels(r)
	if err != nil {
		var ocErr *OpenCodeError
		if errors.As(err, &ocErr) {
			writeOpenCodeError(w, ocErr)
			return
		}
		writeOpenAIError(w, http.StatusBadGateway, "opencode_models_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   models,
	})
}

func (s *Server) listModels(r *http.Request) ([]ModelInfo, error) {
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	if len(s.models) > 0 && time.Since(s.modelsFetched) < 5*time.Minute {
		return append([]ModelInfo(nil), s.models...), nil
	}
	models, err := s.oc.ListModels(r.Context())
	if err != nil {
		if len(s.models) > 0 {
			return append([]ModelInfo(nil), s.models...), nil
		}
		return nil, err
	}
	s.models = append([]ModelInfo(nil), models...)
	s.modelsFetched = time.Now()
	return append([]ModelInfo(nil), models...), nil
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	var req chatRequest
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON request: "+err.Error())
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	if len(req.Messages) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "messages must not be empty")
		return
	}

	prompt, err := buildProxyPrompt(req)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	result, err := s.oc.RunChat(r.Context(), req.Model, prompt)
	if err != nil {
		var ocErr *OpenCodeError
		if errors.As(err, &ocErr) {
			if r.Context().Err() != nil && ocErr.Status == 499 {
				return
			}
			writeOpenCodeError(w, ocErr)
			return
		}
		writeOpenAIError(w, http.StatusBadGateway, "opencode_error", err.Error())
		return
	}

	modelName := req.Model
	if req.Stream {
		includeUsage := req.StreamOptions != nil && req.StreamOptions.IncludeUsage
		writeStream(w, modelName, result, includeUsage)
		return
	}
	writeJSON(w, http.StatusOK, buildCompletion(modelName, result))
}

func buildCompletion(model string, result ChatResult) map[string]any {
	message := map[string]any{
		"role":    "assistant",
		"content": result.Content,
	}
	if result.Reasoning != "" {
		message["reasoning_content"] = result.Reasoning
	}
	if len(result.ToolCalls) > 0 {
		message["tool_calls"] = result.ToolCalls
	}
	completion := map[string]any{
		"id":      newID("chatcmpl-"),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{
			{
				"index":         0,
				"message":       message,
				"finish_reason": finishReason(result.ToolCalls),
			},
		},
	}
	if result.Usage != nil {
		completion["usage"] = result.Usage
	}
	return completion
}

func finishReason(calls []OpenAIToolCall) string {
	if len(calls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func writeStream(w http.ResponseWriter, model string, result ChatResult, includeUsage bool) {
	flusher, _ := w.(http.Flusher)
	headers := w.Header()
	headers.Set("Content-Type", "text/event-stream; charset=utf-8")
	headers.Set("Cache-Control", "no-cache, no-transform")
	headers.Set("Connection", "keep-alive")
	headers.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	id := newID("chatcmpl-")
	created := time.Now().Unix()
	send := func(choice map[string]any) {
		chunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []map[string]any{choice},
		}
		writeSSE(w, chunk)
		if flusher != nil {
			flusher.Flush()
		}
	}

	send(map[string]any{
		"index":         0,
		"delta":         map[string]any{"role": "assistant"},
		"finish_reason": nil,
	})

	if result.Reasoning != "" {
		for _, part := range splitText(result.Reasoning, 256) {
			send(map[string]any{
				"index":         0,
				"delta":         map[string]any{"reasoning_content": part},
				"finish_reason": nil,
			})
		}
	}
	if result.Content != "" {
		for _, part := range splitText(result.Content, 512) {
			send(map[string]any{
				"index":         0,
				"delta":         map[string]any{"content": part},
				"finish_reason": nil,
			})
		}
	}
	for index, call := range result.ToolCalls {
		send(map[string]any{
			"index": 0,
			"delta": map[string]any{
				"tool_calls": []map[string]any{
					{
						"index": index,
						"id":    call.ID,
						"type":  "function",
						"function": map[string]any{
							"name":      call.Function.Name,
							"arguments": call.Function.Arguments,
						},
					},
				},
			},
			"finish_reason": nil,
		})
	}

	send(map[string]any{
		"index":         0,
		"delta":         map[string]any{},
		"finish_reason": finishReason(result.ToolCalls),
	})

	if includeUsage && result.Usage != nil {
		usageChunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []map[string]any{},
			"usage":   result.Usage,
		}
		writeSSE(w, usageChunk)
		if flusher != nil {
			flusher.Flush()
		}
	}
	writeSSERaw(w, "[DONE]")
	if flusher != nil {
		flusher.Flush()
	}
}

func splitText(value string, size int) []string {
	if value == "" || size <= 0 {
		return nil
	}
	runes := []rune(value)
	parts := make([]string, 0, (len(runes)+size-1)/size)
	for start := 0; start < len(runes); start += size {
		end := start + size
		if end > len(runes) {
			end = len(runes)
		}
		parts = append(parts, string(runes[start:end]))
	}
	return parts
}

func writeSSE(w http.ResponseWriter, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	writeSSERaw(w, string(encoded))
}

func writeSSERaw(w http.ResponseWriter, data string) {
	fmt.Fprintf(w, "data: %s\n\n", data)
}

func writeOpenCodeError(w http.ResponseWriter, ocErr *OpenCodeError) {
	status := ocErr.Status
	if status <= 0 || status > 599 {
		status = http.StatusBadGateway
	}
	if ocErr.RetryAfterMs > 0 {
		seconds := (ocErr.RetryAfterMs + 999) / 1000
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	}
	typeName := strings.TrimSpace(ocErr.Type)
	if typeName == "" {
		typeName = "opencode_error"
	}
	code := strings.TrimPrefix(typeName, "provider.")
	writeOpenAIErrorWithCode(w, status, typeName, code, ocErr.Message)
}

func writeOpenAIError(w http.ResponseWriter, status int, typeName, message string) {
	writeOpenAIErrorWithCode(w, status, typeName, "", message)
}

func writeOpenAIErrorWithCode(w http.ResponseWriter, status int, typeName, code, message string) {
	errObject := map[string]any{
		"message": message,
		"type":    typeName,
	}
	if code != "" {
		errObject["code"] = code
	}
	writeJSON(w, status, map[string]any{"error": errObject})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type loggingWriter struct {
	http.ResponseWriter
	status int
}

func (w *loggingWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *loggingWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		writer := &loggingWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(writer, r)
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, writer.status, time.Since(started).Round(time.Millisecond))
	})
}
