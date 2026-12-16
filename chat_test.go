package ekodb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// ============================================================================
// Chat Message Stream Tests
// ============================================================================

func TestExecuteToolSuccess(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/tools/execute": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}

			if body["tool"] != "count_records" {
				t.Errorf("Expected tool count_records, got %v", body["tool"])
			}

			// Verify params are sent correctly
			params, ok := body["params"].(map[string]interface{})
			if !ok {
				t.Errorf("Expected params to be a map, got %T", body["params"])
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if params["collection"] != "users" {
				t.Errorf("Expected params.collection=users, got %v", params["collection"])
			}

			// Verify chat_id is omitted when empty
			if _, exists := body["chat_id"]; exists {
				t.Errorf("Expected chat_id to be omitted when empty, but it was present: %v", body["chat_id"])
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"success": true,
				"result":  map[string]interface{}{"count": 42},
			})
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.ExecuteTool("count_records", map[string]interface{}{"collection": "users"}, "")
	if err != nil {
		t.Fatalf("ExecuteTool failed: %v", err)
	}
	if result["count"] != float64(42) {
		t.Errorf("Expected count 42, got %v", result["count"])
	}
}

func TestExecuteToolWithChatID(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/tools/execute": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}

			if body["chat_id"] != "chat_456" {
				t.Errorf("Expected chat_id chat_456, got %v", body["chat_id"])
			}

			// Verify params are sent correctly
			params, ok := body["params"].(map[string]interface{})
			if !ok {
				t.Errorf("Expected params to be a map, got %T", body["params"])
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if params["key"] != "greeting" {
				t.Errorf("Expected params.key=greeting, got %v", params["key"])
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"success": true,
				"result":  map[string]interface{}{"value": "hello"},
			})
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.ExecuteTool("kv_get", map[string]interface{}{"key": "greeting"}, "chat_456")
	if err != nil {
		t.Fatalf("ExecuteTool failed: %v", err)
	}
	if result["value"] != "hello" {
		t.Errorf("Expected value hello, got %v", result["value"])
	}
}

func TestExecuteToolFailure(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/tools/execute": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"error":   "permission denied",
			})
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.ExecuteTool("delete_collection", map[string]interface{}{"collection": "system"}, "")
	if err == nil {
		t.Fatal("Expected error for failed tool execution")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("Expected permission denied error, got %v", err)
	}
}

func TestExecuteToolNotFound(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/tools/execute": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("Not Found"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.ExecuteTool("count_records", map[string]interface{}{"collection": "users"}, "")
	if err != nil {
		t.Fatalf("Expected nil error for 404, got %v", err)
	}
	if result != nil {
		t.Errorf("Expected nil result for 404, got %v", result)
	}
}

func TestExecuteToolMethodNotAllowed(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/tools/execute": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte("Method Not Allowed"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.ExecuteTool("count_records", map[string]interface{}{"collection": "users"}, "")
	if err != nil {
		t.Fatalf("Expected nil error for 405, got %v", err)
	}
	if result != nil {
		t.Errorf("Expected nil result for 405, got %v", result)
	}
}

func TestChatMessageStream(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Accept") != "text/event-stream" {
				t.Errorf("Expected Accept: text/event-stream, got %s", r.Header.Get("Accept"))
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("ResponseWriter does not support Flusher")
			}

			// Send chunk events
			fmt.Fprintf(w, "data:{\"token\":\"Hello\"}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data:{\"token\":\" world\"}\n\n")
			flusher.Flush()
			// Send end event
			fmt.Fprintf(w, "data:{\"content\":\"Hello world\",\"message_id\":\"msg_1\",\"execution_time_ms\":42}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ch, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}

	var chunks []string
	var endEvent *ChatStreamEvent
	for event := range ch {
		switch event.Type {
		case "chunk":
			chunks = append(chunks, event.Content)
		case "end":
			endEvent = &event
		case "error":
			t.Fatalf("Unexpected error event: %s", event.Error)
		}
	}

	if len(chunks) != 2 {
		t.Errorf("Expected 2 chunks, got %d", len(chunks))
	}
	if chunks[0] != "Hello" {
		t.Errorf("Expected first chunk 'Hello', got '%s'", chunks[0])
	}
	if chunks[1] != " world" {
		t.Errorf("Expected second chunk ' world', got '%s'", chunks[1])
	}
	if endEvent == nil {
		t.Fatal("Expected end event")
	}
	if endEvent.MessageID != "msg_1" {
		t.Errorf("Expected message_id msg_1, got %s", endEvent.MessageID)
	}
	if endEvent.ExecutionTimeMs != 42 {
		t.Errorf("Expected execution_time_ms 42, got %d", endEvent.ExecutionTimeMs)
	}
}

func TestChatMessageStreamError(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data:{\"error\":\"Model unavailable\"}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ch, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}

	var gotError bool
	for event := range ch {
		if event.Type == "error" {
			gotError = true
			if event.Error != "Model unavailable" {
				t.Errorf("Expected error 'Model unavailable', got '%s'", event.Error)
			}
			if event.ErrorKind != "" || event.Provider != "" || event.ProviderStatus != nil || event.IsProviderFailure() {
				t.Errorf("a plain error must carry no classification: %+v", event)
			}
		}
	}
	if !gotError {
		t.Fatal("Expected error event")
	}
}

// The classification travels as one unit: without `error_kind` there is no
// provider failure, so `Provider` / `ProviderStatus` / `RetryAfterSecs` stay
// empty even if the frame happened to carry them.
func TestChatMessageStreamErrorWithoutKindCarriesNoClassification(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data: {\"error\":\"Model unavailable\",\"provider\":\"openai\",\"provider_status\":503,\"retry_after_secs\":5}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ch, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}
	var events []ChatStreamEvent
	for event := range ch {
		events = append(events, event)
	}
	if len(events) != 1 || events[0].Type != "error" || events[0].Error != "Model unavailable" {
		t.Fatalf("expected one plain error event, got %+v", events)
	}
	ev := events[0]
	if ev.ErrorKind != "" || ev.Provider != "" || ev.ProviderStatus != nil || ev.RetryAfterSecs != nil || ev.IsProviderFailure() {
		t.Fatalf("a frame without error_kind must carry no classification: %+v", ev)
	}
}

// A single SSE data line can carry a large token or tool payload; the
// scanner's default 64 KiB line limit must not truncate the stream silently.
func TestChatMessageStreamCarriesALongDataLine(t *testing.T) {
	long := strings.Repeat("x", 200*1024)
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data: {\"token\":\"%s\"}\n\n", long)
			fmt.Fprintf(w, "data: {\"content\":\"done\",\"message_id\":\"m1\"}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ch, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}
	var events []ChatStreamEvent
	for event := range ch {
		events = append(events, event)
	}
	if len(events) != 2 || events[0].Type != "chunk" || len(events[0].Content) != len(long) || events[1].Type != "end" {
		types := make([]string, 0, len(events))
		for _, e := range events {
			types = append(types, e.Type)
		}
		t.Fatalf("expected a %d-byte chunk then end, got %v", len(long), types)
	}
}

// A stream the scanner cannot read to the end (here: a line past the 1 MiB
// limit) is reported as an error event, never as a clean end.
func TestChatMessageStreamReportsAScannerFailure(t *testing.T) {
	huge := strings.Repeat("x", 2*1024*1024)
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data: {\"token\":\"%s\"}\n\n", huge)
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ch, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}
	var events []ChatStreamEvent
	for event := range ch {
		events = append(events, event)
	}
	if len(events) != 1 || events[0].Type != "error" || !strings.Contains(events[0].Error, "token too long") || events[0].IsProviderFailure() {
		t.Fatalf("expected one read-failure error event, got %+v", events)
	}
}

// A frame the server names `error` is an error whatever its payload calls
// the message, so a `message`-only payload is an error event rather than a
// frame to skip.
func TestChatMessageStreamEventNamedErrorWithMessageOnly(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "event: token\ndata: {\"token\":\"Hel\"}\n\n")
			fmt.Fprintf(w, "event: error\ndata: {\"message\":\"boom\"}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ch, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}

	var events []ChatStreamEvent
	for event := range ch {
		events = append(events, event)
	}
	if len(events) != 2 {
		t.Fatalf("expected a chunk and an error, got %+v", events)
	}
	if events[0].Type != "chunk" || events[0].Content != "Hel" {
		t.Fatalf("unexpected first event: %+v", events[0])
	}
	if events[1].Type != "error" || events[1].Error != "boom" || events[1].IsProviderFailure() {
		t.Fatalf("unexpected error event: %+v", events[1])
	}
}

// The deployment classifies a provider failure (error_kind, provider,
// provider_status, retry_after_secs); the event carries every field so a
// consumer can act on it without string-matching. A plain error stays bare.
func TestChatMessageStreamProviderFailure(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data:{\"error\":\"OpenAI API error 429 Too Many Requests\",\"error_kind\":\"provider_rate_limited\",\"provider\":\"openai\",\"provider_status\":429,\"retry_after_secs\":7}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ch, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}

	var got *ChatStreamEvent
	for event := range ch {
		if event.Type == "error" {
			e := event
			got = &e
		}
	}
	if got == nil {
		t.Fatal("Expected error event")
	}
	if got.Error != "OpenAI API error 429 Too Many Requests" {
		t.Errorf("Error = %q", got.Error)
	}
	if got.ErrorKind != "provider_rate_limited" {
		t.Errorf("ErrorKind = %q, want provider_rate_limited", got.ErrorKind)
	}
	if got.Provider != "openai" {
		t.Errorf("Provider = %q, want openai", got.Provider)
	}
	if got.ProviderStatus == nil || *got.ProviderStatus != 429 {
		t.Errorf("ProviderStatus = %v, want 429", got.ProviderStatus)
	}
	if got.RetryAfterSecs == nil || *got.RetryAfterSecs != 7 {
		t.Errorf("RetryAfterSecs = %v, want 7", got.RetryAfterSecs)
	}
	if !got.IsProviderFailure() {
		t.Errorf("a classified error is a provider failure")
	}
}

func TestChatMessageStreamHTTPError(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("Internal Server Error"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.ChatMessageStream(context.Background(), "session_1", ChatMessageRequest{Message: "Hi"})
	if err == nil {
		t.Fatal("Expected error for HTTP 500")
	}
}

// TestChatMessageStreamCancellation is the regression for #34: cancelling the
// context must release the streaming goroutine and connection even when the
// consumer stops draining the channel (so it can never leak).
func TestChatMessageStreamCancellation(t *testing.T) {
	released := make(chan struct{})
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("ResponseWriter does not support Flusher")
			}
			// Stream forever until the client disconnects (ctx cancel).
			defer close(released)
			for {
				select {
				case <-r.Context().Done():
					return
				default:
				}
				if _, err := fmt.Fprintf(w, "data:{\"token\":\"x\"}\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := client.ChatMessageStream(ctx, "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream failed: %v", err)
	}

	// Read one event, then stop draining and cancel.
	<-ch
	cancel()

	// The channel must close (goroutine exits) promptly.
	select {
	case _, open := <-drainUntilClosed(ch):
		_ = open
	case <-time.After(2 * time.Second):
		t.Fatal("stream goroutine did not exit after context cancellation (leak)")
	}

	// And the server handler must observe the disconnect.
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not observe client disconnect after cancellation")
	}
}

// drainUntilClosed reads from ch until it is closed, then signals on the returned
// channel. Used to detect goroutine exit without blocking the test forever.
func drainUntilClosed(ch chan ChatStreamEvent) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		for range ch {
		}
		close(done)
	}()
	return done
}

// TestChatMessageStreamNilContext verifies a nil context is treated as
// Background() instead of panicking in NewRequestWithContext / ctx.Done().
func TestChatMessageStreamNilContext(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/session_1/messages/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("ResponseWriter does not support Flusher")
			}
			fmt.Fprintf(w, "data:{\"token\":\"Hi\"}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data:{\"content\":\"Hi\",\"message_id\":\"m1\"}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)

	var nilCtx context.Context // nil — must not panic
	ch, err := client.ChatMessageStream(nilCtx, "session_1", ChatMessageRequest{Message: "Hi"})
	if err != nil {
		t.Fatalf("ChatMessageStream with nil context returned error: %v", err)
	}

	got := false
	for ev := range ch {
		if ev.Type == "chunk" || ev.Type == "end" {
			got = true
		}
	}
	if !got {
		t.Fatal("expected events from stream invoked with a nil context")
	}
}

// ============================================================================
// Raw Completion Stream With Progress Tests
// ============================================================================

func TestRawCompletionStreamWithProgress(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/complete/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data:{\"token\":\"The \"}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data:{\"token\":\"answer \"}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data:{\"token\":\"is 42\"}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data:{\"content\":\"The answer is 42\"}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	var tokens []string
	result, err := client.RawCompletionStreamWithProgress(RawCompletionRequest{
		SystemPrompt: "You are a test assistant.",
		Message:      "What is the answer?",
	}, func(token string) {
		tokens = append(tokens, token)
	})
	if err != nil {
		t.Fatalf("RawCompletionStreamWithProgress failed: %v", err)
	}

	if len(tokens) != 3 {
		t.Errorf("Expected 3 tokens, got %d", len(tokens))
	}
	if result.Content != "The answer is 42" {
		t.Errorf("Expected content 'The answer is 42', got '%s'", result.Content)
	}
}

func TestRawCompletionStreamWithProgressError(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/complete/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data:{\"token\":\"partial\"}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data:{\"error\":\"context length exceeded\"}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	var tokens []string
	_, err := client.RawCompletionStreamWithProgress(RawCompletionRequest{
		SystemPrompt: "Test",
		Message:      "Test",
	}, func(token string) {
		tokens = append(tokens, token)
	})
	if err == nil {
		t.Fatal("Expected error for LLM error event")
	}
	if len(tokens) != 1 {
		t.Errorf("Expected 1 token before error, got %d", len(tokens))
	}
}

func TestRawCompletionStreamWithProgressNilCallback(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/complete/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "data:{\"token\":\"OK\"}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data:{\"content\":\"OK\"}\n\n")
			flusher.Flush()
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.RawCompletionStreamWithProgress(RawCompletionRequest{
		SystemPrompt: "Test",
		Message:      "Test",
	}, nil)
	if err != nil {
		t.Fatalf("RawCompletionStreamWithProgress with nil callback failed: %v", err)
	}
	if result.Content != "OK" {
		t.Errorf("Expected content 'OK', got '%s'", result.Content)
	}
}

// ============================================================================
// User Function CRUD Tests
// ============================================================================

func TestSaveUserFunction(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/functions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status": "created", "id": "fn_1",
			})
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	id, err := client.SaveUserFunction(UserFunction{
		Label: "my_fn",
		Name:  "My Function",
		Functions: []FunctionStageConfig{
			StageFindAll("users"),
		},
	})
	if err != nil {
		t.Fatalf("SaveUserFunction failed: %v", err)
	}
	if id != "fn_1" {
		t.Errorf("Expected id fn_1, got %s", id)
	}
}

func TestGetUserFunction(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"GET /api/functions/my_fn": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"label": "my_fn", "name": "My Function",
			})
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	fn, err := client.GetUserFunction("my_fn")
	if err != nil {
		t.Fatalf("GetUserFunction failed: %v", err)
	}
	if fn.Label != "my_fn" {
		t.Errorf("Expected label my_fn, got %s", fn.Label)
	}
	if fn.Name != "My Function" {
		t.Errorf("Expected name 'My Function', got '%s'", fn.Name)
	}
}

func TestListUserFunctions(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"GET /api/functions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]interface{}{
				{"label": "fn_a", "name": "Function A"},
				{"label": "fn_b", "name": "Function B"},
			})
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	fns, err := client.ListUserFunctions(nil)
	if err != nil {
		t.Fatalf("ListUserFunctions failed: %v", err)
	}
	if len(fns) != 2 {
		t.Errorf("Expected 2 functions, got %d", len(fns))
	}
}

func TestListUserFunctionsWithTags(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"GET /api/functions*": func(w http.ResponseWriter, r *http.Request) {
			tags := r.URL.Query()["tag"]
			if !reflect.DeepEqual(tags, []string{"etl", "cron"}) {
				t.Errorf("tag parameters = %v, want [etl cron]", tags)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]interface{}{
				{"label": "fn_a", "name": "Function A"},
			})
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	fns, err := client.ListUserFunctions([]string{"etl", "cron"})
	if err != nil {
		t.Fatalf("ListUserFunctions with tags failed: %v", err)
	}
	if len(fns) != 1 {
		t.Errorf("Expected 1 function, got %d", len(fns))
	}
}

func TestUpdateUserFunction(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"PUT /api/functions/my_fn": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	err := client.UpdateUserFunction("my_fn", UserFunction{
		Label: "my_fn",
		Name:  "Updated Function",
		Functions: []FunctionStageConfig{
			StageFindAll("orders"),
		},
	})
	if err != nil {
		t.Fatalf("UpdateUserFunction failed: %v", err)
	}
}

func TestDeleteUserFunction(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"DELETE /api/functions/my_fn": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	err := client.DeleteUserFunction("my_fn")
	if err != nil {
		t.Fatalf("DeleteUserFunction failed: %v", err)
	}
}

func TestGetUserFunctionNotFound(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"GET /api/functions/nonexistent": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("Not Found"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.GetUserFunction("nonexistent")
	if err == nil {
		t.Fatal("Expected error for non-existent function")
	}
}

// ============================================================================
// agent_id Tests
// ============================================================================

func TestCreateChatSessionRequestAgentID(t *testing.T) {
	agentName := "my-agent"
	req := CreateChatSessionRequest{
		Collections: []CollectionConfig{{CollectionName: "docs"}},
		LLMProvider: "openai",
		AgentID:     &agentName,
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}
	if m["agent_id"] != "my-agent" {
		t.Errorf("Expected agent_id=my-agent, got %v", m["agent_id"])
	}
}

func TestCreateChatSessionRequestAgentIDOmitted(t *testing.T) {
	req := CreateChatSessionRequest{
		Collections: []CollectionConfig{{CollectionName: "docs"}},
		LLMProvider: "openai",
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}
	if _, exists := m["agent_id"]; exists {
		t.Error("Expected agent_id to be omitted when nil")
	}
}

func TestChatSessionAgentIDDeserialization(t *testing.T) {
	raw := `{"chat_id":"c1","created_at":"2026-01-01","updated_at":"2026-01-01","llm_provider":"openai","llm_model":"gpt-4","collections":[],"agent_id":"bot-1","message_count":0}`
	var session ChatSession
	if err := json.Unmarshal([]byte(raw), &session); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}
	if session.AgentID == nil || *session.AgentID != "bot-1" {
		t.Errorf("Expected agent_id=bot-1, got %v", session.AgentID)
	}
}

func TestChatSessionAgentIDMissing(t *testing.T) {
	raw := `{"chat_id":"c1","created_at":"2026-01-01","updated_at":"2026-01-01","llm_provider":"openai","llm_model":"gpt-4","collections":[],"message_count":0}`
	var session ChatSession
	if err := json.Unmarshal([]byte(raw), &session); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}
	if session.AgentID != nil {
		t.Error("Expected agent_id to be nil when absent")
	}
}

// ============================================================================
// client_tools / confirm_tools / exclude_tools Tests
// ============================================================================

func TestChatMessageRequestClientTools(t *testing.T) {
	req := ChatMessageRequest{
		Message: "hello",
		ClientTools: []ClientToolDef{
			{Name: "weather", Description: "Get weather", Parameters: map[string]interface{}{"type": "object"}},
		},
		ConfirmTools: []string{"shell_exec"},
		ExcludeTools: []string{"file_delete"},
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}
	tools := m["client_tools"].([]interface{})
	if len(tools) != 1 {
		t.Fatalf("Expected 1 client tool, got %d", len(tools))
	}
	tool := tools[0].(map[string]interface{})
	if tool["name"] != "weather" {
		t.Errorf("Expected tool name=weather, got %v", tool["name"])
	}
	confirm := m["confirm_tools"].([]interface{})
	if len(confirm) != 1 || confirm[0] != "shell_exec" {
		t.Errorf("Unexpected confirm_tools: %v", confirm)
	}
	exclude := m["exclude_tools"].([]interface{})
	if len(exclude) != 1 || exclude[0] != "file_delete" {
		t.Errorf("Unexpected exclude_tools: %v", exclude)
	}
}

func TestChatMessageRequestToolsOmittedWhenNil(t *testing.T) {
	req := ChatMessageRequest{Message: "hi"}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}
	for _, field := range []string{"client_tools", "confirm_tools", "exclude_tools"} {
		if _, exists := m[field]; exists {
			t.Errorf("Expected %s to be omitted when nil", field)
		}
	}
}

func TestChatMessageRequestDoesNotExposeRetiredForceSummarize(t *testing.T) {
	typeOfRequest := reflect.TypeOf(ChatMessageRequest{})
	for i := 0; i < typeOfRequest.NumField(); i++ {
		if typeOfRequest.Field(i).Tag.Get("json") == "force_summarize,omitempty" {
			t.Fatal("ChatMessageRequest must not expose the retired force_summarize field")
		}
	}
}

func TestClientToolDefSerialization(t *testing.T) {
	tool := ClientToolDef{
		Name:        "calc",
		Description: "Calculator",
		Parameters:  map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
	}
	data, err := json.Marshal(tool)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Failed to unmarshal: %v", err)
	}
	if m["name"] != "calc" {
		t.Errorf("Expected name=calc, got %v", m["name"])
	}
	if m["description"] != "Calculator" {
		t.Errorf("Expected description=Calculator, got %v", m["description"])
	}
}

// ============================================================================
// SubmitChatToolResult Tests
// ============================================================================

func TestSubmitChatToolResult(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/chat-123/tool-result": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["call_id"] != "call-456" {
				t.Errorf("Expected call_id=call-456, got %v", body["call_id"])
			}
			if body["success"] != true {
				t.Errorf("Expected success=true, got %v", body["success"])
			}
			result := body["result"].(map[string]interface{})
			if result["temp"] != "72F" {
				t.Errorf("Expected result.temp=72F, got %v", result["temp"])
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	err := client.SubmitChatToolResult("chat-123", "call-456", true, map[string]interface{}{"temp": "72F"}, "")
	if err != nil {
		t.Fatalf("SubmitChatToolResult failed: %v", err)
	}
}

func TestSubmitChatToolResultError(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/chat-123/tool-result": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["success"] != false {
				t.Errorf("Expected success=false, got %v", body["success"])
			}
			if body["error"] != "tool crashed" {
				t.Errorf("Expected error='tool crashed', got %v", body["error"])
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	err := client.SubmitChatToolResult("chat-123", "call-456", false, nil, "tool crashed")
	if err != nil {
		t.Fatalf("SubmitChatToolResult failed: %v", err)
	}
}

func TestSubmitChatToolKeepalive(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/chat-123/tool-result": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["call_id"] != "call-456" {
				t.Errorf("Expected call_id=call-456, got %v", body["call_id"])
			}
			if body["keepalive"] != true {
				t.Errorf("Expected keepalive=true, got %v", body["keepalive"])
			}
			if _, ok := body["success"]; ok {
				t.Errorf("Expected no success field on keepalive, got %v", body["success"])
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	err := client.SubmitChatToolKeepalive("chat-123", "call-456")
	if err != nil {
		t.Fatalf("SubmitChatToolKeepalive failed: %v", err)
	}
}

// ============================================================================
// CompactChat Tests
// ============================================================================

func TestCompactChat(t *testing.T) {
	summaryID := "msg-summary-1"
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/chat-123/compact": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["keep_recent"] != float64(5) {
				t.Errorf("Expected keep_recent=5, got %v", body["keep_recent"])
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"folded":10,"kept_recent":5,"summary_chars":420,"summary_message_id":"msg-summary-1","already_compact":false}`))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	keepRecent := 5
	resp, err := client.CompactChat("chat-123", &keepRecent)
	if err != nil {
		t.Fatalf("CompactChat failed: %v", err)
	}
	if resp.Folded != 10 {
		t.Errorf("Expected folded=10, got %d", resp.Folded)
	}
	if resp.KeptRecent != 5 {
		t.Errorf("Expected kept_recent=5, got %d", resp.KeptRecent)
	}
	if resp.SummaryChars != 420 {
		t.Errorf("Expected summary_chars=420, got %d", resp.SummaryChars)
	}
	if resp.SummaryMessageID == nil || *resp.SummaryMessageID != summaryID {
		t.Errorf("Expected summary_message_id=%q, got %v", summaryID, resp.SummaryMessageID)
	}
	if resp.AlreadyCompact {
		t.Errorf("Expected already_compact=false, got true")
	}
}

func TestCompactChatAlreadyCompact(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/chat/chat-456/compact": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if _, ok := body["keep_recent"]; ok {
				t.Errorf("Expected keep_recent to be omitted, got %v", body["keep_recent"])
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"folded":0,"kept_recent":3,"summary_chars":0,"summary_message_id":null,"already_compact":true}`))
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	resp, err := client.CompactChat("chat-456", nil)
	if err != nil {
		t.Fatalf("CompactChat failed: %v", err)
	}
	if !resp.AlreadyCompact {
		t.Errorf("Expected already_compact=true, got false")
	}
	if resp.SummaryMessageID != nil {
		t.Errorf("Expected summary_message_id=nil, got %v", *resp.SummaryMessageID)
	}
	if resp.Folded != 0 {
		t.Errorf("Expected folded=0, got %d", resp.Folded)
	}
}

// ============================================================================
// SubscribeSSE Tests
// ============================================================================

func TestSubscribeSSEParsesMutations(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"GET /api/subscribe/orders": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "event: subscribed\ndata: {}\n\n")
			_, _ = fmt.Fprintf(w, "event: mutation\ndata: %s\n\n",
				`{"collection":"orders","event":"insert","record_ids":["r1"],"timestamp":"2026-04-01T00:00:00Z"}`)
			_, _ = fmt.Fprintf(w, "event: mutation\ndata: %s\n\n",
				`{"collection":"orders","event":"update","record_ids":["r2"],"timestamp":"2026-04-01T00:01:00Z"}`)
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	sub, err := client.SubscribeSSE(context.Background(), "orders", nil)
	if err != nil {
		t.Fatalf("SubscribeSSE failed: %v", err)
	}

	var events []MutationNotification
	for n := range sub.Events {
		events = append(events, n)
	}

	if len(events) != 2 {
		t.Fatalf("Expected 2 events, got %d", len(events))
	}
	if events[0].Event != "insert" || events[0].RecordIDs[0] != "r1" {
		t.Errorf("Unexpected first event: %+v", events[0])
	}
	if events[1].Event != "update" || events[1].RecordIDs[0] != "r2" {
		t.Errorf("Unexpected second event: %+v", events[1])
	}
	// Verify no stream errors
	if streamErr := <-sub.Err; streamErr != nil {
		t.Errorf("Unexpected stream error: %v", streamErr)
	}
}

func TestSubscribeSSEWithFilter(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{
		"GET /api/subscribe/orders": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("filter_field") != "status" {
				t.Errorf("Expected filter_field=status, got %s", r.URL.Query().Get("filter_field"))
			}
			if r.URL.Query().Get("filter_value") != "active" {
				t.Errorf("Expected filter_value=active, got %s", r.URL.Query().Get("filter_value"))
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "event: mutation\ndata: %s\n\n",
				`{"collection":"orders","event":"insert","record_ids":["r1"],"timestamp":"t"}`)
		},
	})
	defer server.Close()

	client := createTestClient(t, server)
	sub, err := client.SubscribeSSE(context.Background(), "orders", &SubscribeSSEOptions{
		FilterField: "status",
		FilterValue: "active",
	})
	if err != nil {
		t.Fatalf("SubscribeSSE failed: %v", err)
	}

	var events []MutationNotification
	for n := range sub.Events {
		events = append(events, n)
	}
	if len(events) != 1 {
		t.Fatalf("Expected 1 event, got %d", len(events))
	}
}

func TestSubscribeSSEAuthFailure(t *testing.T) {
	server := createTestServer(t, map[string]http.HandlerFunc{})
	defer server.Close()

	// Create a client with a bad token that will fail auth
	client, err := NewClientWithConfig(ClientConfig{
		BaseURL:     server.URL,
		APIKey:      "bad-key",
		ShouldRetry: false,
		Format:      JSON,
	})
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	// Override token to bypass token refresh
	client.tokenMu.Lock()
	client.token = "bad-token"
	client.tokenMu.Unlock()

	_, sseErr := client.SubscribeSSE(context.Background(), "orders", nil)
	if sseErr == nil {
		t.Fatal("Expected error for unauthorized SSE")
	}
	if !strings.Contains(sseErr.Error(), "401") && !strings.Contains(sseErr.Error(), "Unauthorized") {
		t.Errorf("Expected auth error, got: %v", sseErr)
	}
}

func TestSubscribeSSEOptionsStruct(t *testing.T) {
	opts := SubscribeSSEOptions{
		FilterField: "type",
		FilterValue: "order",
	}
	if opts.FilterField != "type" {
		t.Errorf("Expected FilterField=type, got %s", opts.FilterField)
	}
	if opts.FilterValue != "order" {
		t.Errorf("Expected FilterValue=order, got %s", opts.FilterValue)
	}
}

// sseBackpressureBody delivers exactly 257 mutations. The final read signals
// that the parser has reached the send beyond the subscription's 256 slots.
// Close is deliberately independent of request cancellation, so only parser
// cleanup can satisfy the test.
type sseBackpressureBody struct {
	remaining  int
	pendingEOF bool
	reached    chan struct{}
	closed     chan struct{}
}

func (b *sseBackpressureBody) Read(p []byte) (int, error) {
	const event = "event: mutation\ndata: {\"collection\":\"orders\",\"event\":\"insert\"}\n"
	if b.remaining == 0 {
		if b.pendingEOF {
			close(b.reached)
			b.pendingEOF = false
		}
		return 0, io.EOF
	}
	b.remaining--
	block := event + "\n"
	if b.remaining == 0 {
		if b.pendingEOF {
			block = event
		} else {
			close(b.reached)
		}
	}
	return copy(p, block), nil
}

func (b *sseBackpressureBody) Close() error {
	close(b.closed)
	return nil
}

func TestSubscribeSSECancellationBackpressure(t *testing.T) {
	for _, pendingEOF := range []bool{false, true} {
		t.Run(fmt.Sprintf("pendingEOF=%t", pendingEOF), func(t *testing.T) {
			body := &sseBackpressureBody{remaining: 257, pendingEOF: pendingEOF, reached: make(chan struct{}), closed: make(chan struct{})}
			client, err := NewClientWithConfig(ClientConfig{BaseURL: "http://sse.invalid", TokenSource: func() (string, error) { return "synthetic-token", nil }})
			if err != nil {
				t.Fatal(err)
			}
			client.streamClient.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, Request: r}, nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sub, err := client.SubscribeSSE(ctx, "orders", nil)
			if err != nil {
				t.Fatal(err)
			}
			// Release even the broken implementation after a failed assertion.
			defer func() {
				cancel()
				for range sub.Events {
				}
			}()
			select {
			case <-body.reached:
			case <-time.After(2 * time.Second):
				t.Fatal("parser did not reach overflowing event")
			}
			if len(sub.Events) != 256 {
				t.Fatalf("buffer has %d events, want 256", len(sub.Events))
			}
			cancel()
			// Do not drain Events until cleanup has finished: draining would hide the bug.
			select {
			case <-body.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("parser did not close response under backpressure")
			}
			streamErr, ok := <-sub.Err
			if !ok || !errors.Is(streamErr, context.Canceled) {
				t.Fatalf("cancellation error = %v, open = %t", streamErr, ok)
			}
			if _, ok := <-sub.Err; ok {
				t.Fatal("error channel remains open")
			}
			count := 0
			for range sub.Events {
				count++
			}
			if count != 256 {
				t.Fatalf("buffered events = %d, want 256", count)
			}
		})
	}
}

func TestSubscribeSSECancellationHTTP(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("partial=%t", partial), func(t *testing.T) {
			released := make(chan struct{})
			server := createTestServer(t, map[string]http.HandlerFunc{
				"GET /api/subscribe/orders": func(w http.ResponseWriter, r *http.Request) {
					defer close(released)
					w.Header().Set("Content-Type", "text/event-stream")
					if partial {
						_, _ = fmt.Fprint(w, "event: mutation\ndata: {")
					}
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				},
			})
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sub, err := createTestClient(t, server).SubscribeSSE(ctx, "orders", nil)
			if err != nil {
				t.Fatal(err)
			}
			cancel()
			select {
			case streamErr := <-sub.Err:
				if !errors.Is(streamErr, context.Canceled) {
					t.Fatalf("error = %v", streamErr)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("idle/in-flight read did not cancel")
			}
			if _, ok := <-sub.Err; ok {
				t.Fatal("error channel remains open")
			}
			if _, ok := <-sub.Events; ok {
				t.Fatal("unexpected mutation after cancellation")
			}
			select {
			case <-released:
			case <-time.After(2 * time.Second):
				t.Fatal("server did not observe disconnect")
			}
		})
	}
}
