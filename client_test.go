package ekodb

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

// ============================================================================
// Test Helpers
// ============================================================================

// mockTokenHandler returns a handler that responds with a valid token
func mockTokenHandler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("Expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/api/auth/token" {
			t.Errorf("Expected /api/auth/token, got %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "test-jwt-token"})
	}
}

// createTestServer creates a test server with token auth and custom handlers
func createTestServer(t *testing.T, handlers map[string]http.HandlerFunc) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Handle token endpoint
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}

		// Check for auth header on non-token requests
		auth := r.Header.Get("Authorization")
		if auth != "Bearer test-jwt-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Unauthorized"))
			return
		}

		// Find matching handler
		key := r.Method + " " + r.URL.Path
		if handler, ok := handlers[key]; ok {
			handler(w, r)
			return
		}

		// Check for path prefix handlers (for dynamic paths)
		for pattern, handler := range handlers {
			if matchesPattern(pattern, r.Method+" "+r.URL.Path) {
				handler(w, r)
				return
			}
		}

		t.Errorf("Unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
}

// matchesPattern checks if a path matches a pattern with wildcards
func matchesPattern(pattern, path string) bool {
	// Simple prefix matching for now
	if len(pattern) > 0 && pattern[len(pattern)-1] == '*' {
		return len(path) >= len(pattern)-1 && path[:len(pattern)-1] == pattern[:len(pattern)-1]
	}
	return pattern == path
}

// createTestClient creates a test client pointing to the test server
func createTestClient(t *testing.T, server *httptest.Server) *Client {
	client, err := NewClientWithConfig(ClientConfig{
		BaseURL:     server.URL,
		APIKey:      "test-api-key",
		ShouldRetry: false, // Disable retries for predictable tests
		Timeout:     5 * time.Second,
		Format:      JSON, // Use JSON for test compatibility
	})
	if err != nil {
		t.Fatalf("Failed to create test client: %v", err)
	}
	return client
}

// ============================================================================
// Client Configuration Tests
// ============================================================================

func TestNewClient(t *testing.T) {
	server := createTestServer(t, nil)
	defer server.Close()

	client, err := NewClient(server.URL, "test-api-key")
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	if client == nil {
		t.Fatal("Expected non-nil client")
	}
}

func TestNewClientWithConfig(t *testing.T) {
	server := createTestServer(t, nil)
	defer server.Close()

	client, err := NewClientWithConfig(ClientConfig{
		BaseURL:     server.URL,
		APIKey:      "test-api-key",
		ShouldRetry: true,
		MaxRetries:  5,
		Timeout:     60 * time.Second,
		Format:      MessagePack,
	})
	if err != nil {
		t.Fatalf("NewClientWithConfig failed: %v", err)
	}
	if client == nil {
		t.Fatal("Expected non-nil client")
	}
}

func TestNewClientWithDefaults(t *testing.T) {
	server := createTestServer(t, nil)
	defer server.Close()

	client, err := NewClientWithConfig(ClientConfig{
		BaseURL: server.URL,
		APIKey:  "test-api-key",
		// All other fields use defaults
	})
	if err != nil {
		t.Fatalf("NewClientWithConfig with defaults failed: %v", err)
	}
	if client == nil {
		t.Fatal("Expected non-nil client")
	}
}

func TestClientAuthFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("Invalid API key"))
	}))
	defer server.Close()

	_, err := NewClient(server.URL, "invalid-key")
	if err == nil {
		t.Fatal("Expected error for invalid API key")
	}
}

// ============================================================================
// RateLimitInfo Tests
// ============================================================================

func TestRateLimitInfoIsNearLimit(t *testing.T) {
	tests := []struct {
		limit     int
		remaining int
		expected  bool
	}{
		{1000, 50, true},   // 5% remaining - near limit
		{1000, 100, true},  // 10% remaining - at threshold
		{1000, 500, false}, // 50% remaining - not near
		{1000, 0, true},    // 0% remaining - definitely near
	}

	for _, tt := range tests {
		info := &RateLimitInfo{Limit: tt.limit, Remaining: tt.remaining}
		result := info.IsNearLimit()
		if result != tt.expected {
			t.Errorf("IsNearLimit(%d/%d) = %v, want %v", tt.remaining, tt.limit, result, tt.expected)
		}
	}
}

func TestRateLimitInfoIsExceeded(t *testing.T) {
	tests := []struct {
		remaining int
		expected  bool
	}{
		{0, true},
		{1, false},
		{100, false},
	}

	for _, tt := range tests {
		info := &RateLimitInfo{Limit: 1000, Remaining: tt.remaining}
		result := info.IsExceeded()
		if result != tt.expected {
			t.Errorf("IsExceeded(%d) = %v, want %v", tt.remaining, result, tt.expected)
		}
	}
}

func TestRateLimitInfoRemainingPercentage(t *testing.T) {
	tests := []struct {
		limit     int
		remaining int
		expected  float64
	}{
		{1000, 250, 25.0},
		{1000, 0, 0.0},
		{1000, 1000, 100.0},
		{100, 50, 50.0},
	}

	for _, tt := range tests {
		info := &RateLimitInfo{Limit: tt.limit, Remaining: tt.remaining}
		result := info.RemainingPercentage()
		if result != tt.expected {
			t.Errorf("RemainingPercentage(%d/%d) = %v, want %v", tt.remaining, tt.limit, result, tt.expected)
		}
	}
}

// ============================================================================
// Error Type Tests
// ============================================================================

func TestRateLimitError(t *testing.T) {
	err := &RateLimitError{RetryAfterSecs: 60}
	expected := "rate limit exceeded, retry after 60 seconds"
	if err.Error() != expected {
		t.Errorf("RateLimitError.Error() = %q, want %q", err.Error(), expected)
	}

	err2 := &RateLimitError{RetryAfterSecs: 30, Message: "Custom message"}
	if err2.Error() != "Custom message" {
		t.Errorf("RateLimitError with message = %q, want %q", err2.Error(), "Custom message")
	}
}

func TestHTTPError(t *testing.T) {
	err := &HTTPError{StatusCode: 500, Message: "Internal Server Error"}
	expected := "request failed with status 500: Internal Server Error"
	if err.Error() != expected {
		t.Errorf("HTTPError.Error() = %q, want %q", err.Error(), expected)
	}
}

func TestHTTPErrorIsNotFound(t *testing.T) {
	tests := []struct {
		statusCode int
		expected   bool
	}{
		{404, true},
		{200, false},
		{500, false},
		{401, false},
	}

	for _, tt := range tests {
		err := &HTTPError{StatusCode: tt.statusCode}
		if err.IsNotFound() != tt.expected {
			t.Errorf("IsNotFound(%d) = %v, want %v", tt.statusCode, err.IsNotFound(), tt.expected)
		}
	}
}

// ============================================================================
// Health Check Tests
// ============================================================================

func TestHealthSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/health": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.Health()
	if err != nil {
		t.Errorf("Health() failed: %v", err)
	}
}

// Health() reports reachability, not readiness. A reachable server never errors,
// even when it reports a non-ok status (use HealthStatus for the ok/degraded
// distinction). Health() errors only when the server is unreachable.
func TestHealthFailure(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/health": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "degraded"})
		},
	}
	server := createTestServer(t, handlers)

	client := createTestClient(t, server)

	// Reachable but degraded -> tolerated, no error.
	if err := client.Health(); err != nil {
		t.Errorf("Health() must tolerate a reachable degraded server, got: %v", err)
	}

	// Unreachable -> error.
	server.Close()
	if err := client.Health(); err == nil {
		t.Error("Expected Health() to fail when the server is unreachable")
	}
}

// ============================================================================
// Insert Tests
// ============================================================================

func TestUpsertPreservesRequestedIDOnMissAndUpdatesOnHit(t *testing.T) {
	var stored Record
	inserts := 0
	updates := 0
	handlers := map[string]http.HandlerFunc{
		"GET /api/find/users/requested": func(w http.ResponseWriter, r *http.Request) {
			if stored == nil {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(stored)
		},
		"POST /api/insert/users": func(w http.ResponseWriter, r *http.Request) {
			inserts++
			if err := json.NewDecoder(r.Body).Decode(&stored); err != nil {
				t.Fatalf("decode insert: %v", err)
			}
			if stored["id"] != "requested" {
				t.Errorf("inserted id = %v, want requested", stored["id"])
			}
			_ = json.NewEncoder(w).Encode(stored)
		},
		"PUT /api/update/users/requested": func(w http.ResponseWriter, r *http.Request) {
			updates++
			var body Record
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode update: %v", err)
			}
			stored["name"] = body["name"]
			_ = json.NewEncoder(w).Encode(stored)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()
	client := createTestClient(t, server)
	record := Record{"id": "different-id", "name": "first"}

	first, err := client.Upsert("users", "requested", record)
	if err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	if first["id"] != "requested" || record["id"] != "different-id" {
		t.Fatalf("first result = %v, caller record = %v", first, record)
	}
	second, err := client.Upsert("users", "requested", Record{"name": "second"})
	if err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if second["id"] != "requested" || second["name"] != "second" || inserts != 1 || updates != 1 {
		t.Fatalf("second result = %v, inserts = %d, updates = %d", second, inserts, updates)
	}
}

func TestInsertSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/insert/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{
				"id":   "user_123",
				"name": "John Doe",
				"age":  30,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	record := Record{"name": "John Doe", "age": 30}
	result, err := client.Insert("users", record)
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	if result["id"] != "user_123" {
		t.Errorf("Insert result id = %v, want user_123", result["id"])
	}
}

func TestInsertWithTTL(t *testing.T) {
	var receivedRecord Record
	handlers := map[string]http.HandlerFunc{
		"POST /api/insert/users": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&receivedRecord)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{"id": "user_123"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	record := Record{"name": "John"}
	_, err := client.Insert("users", record, InsertOptions{TTL: "1h"})
	if err != nil {
		t.Fatalf("Insert with TTL failed: %v", err)
	}
	if receivedRecord["ttl"] != "1h" {
		t.Errorf("TTL not set correctly, got %v", receivedRecord["ttl"])
	}
}

// ============================================================================
// Find Tests
// ============================================================================

func TestFindSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/find/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]Record{
				{"id": "user_1", "name": "Alice"},
				{"id": "user_2", "name": "Bob"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	query := map[string]interface{}{"limit": 10}
	results, err := client.Find("users", query)
	if err != nil {
		t.Fatalf("Find failed: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("Find returned %d records, want 2", len(results))
	}
}

func TestFindEmptyResult(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/find/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]Record{})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	results, err := client.Find("users", nil)
	if err != nil {
		t.Fatalf("Find failed: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("Find returned %d records, want 0", len(results))
	}
}

func TestFindByIDSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/find/users/user_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{"id": "user_123", "name": "Alice"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.FindByID("users", "user_123")
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}
	if result["id"] != "user_123" {
		t.Errorf("FindByID result id = %v, want user_123", result["id"])
	}
}

// ============================================================================
// Update Tests
// ============================================================================

func TestUpdateSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/update/users/user_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{
				"id":   "user_123",
				"name": "Alice Updated",
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	record := Record{"name": "Alice Updated"}
	result, err := client.Update("users", "user_123", record)
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if result["name"] != "Alice Updated" {
		t.Errorf("Update result name = %v, want Alice Updated", result["name"])
	}
}

// ============================================================================
// Delete Tests
// ============================================================================

func TestDeleteSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/delete/users/user_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]bool{"deleted": true})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.Delete("users", "user_123")
	if err != nil {
		t.Errorf("Delete failed: %v", err)
	}
}

// ============================================================================
// Atomic Field Action Tests
// ============================================================================

func TestUpdateWithActionIncrement(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/update/counters/rec_1/action/increment": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
			}
			if body["field"] != "views" {
				t.Errorf("Expected field=views, got %v", body["field"])
			}
			if body["value"] != float64(1) {
				t.Errorf("Expected value=1, got %v", body["value"])
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{"id": "rec_1", "views": float64(42)})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.UpdateWithAction("counters", "rec_1", "increment", "views", 1)
	if err != nil {
		t.Fatalf("UpdateWithAction failed: %v", err)
	}
	if result["id"] != "rec_1" {
		t.Errorf("Expected id=rec_1, got %v", result["id"])
	}
}

func TestUpdateWithActionPush(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/update/lists/rec_2/action/push": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{"id": "rec_2", "tags": []string{"rust", "new-tag"}})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.UpdateWithAction("lists", "rec_2", "push", "tags", "new-tag")
	if err != nil {
		t.Fatalf("UpdateWithAction push failed: %v", err)
	}
	if result["id"] != "rec_2" {
		t.Errorf("Expected id=rec_2, got %v", result["id"])
	}
}

func TestUpdateWithActionClear(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/update/data/rec_3/action/clear": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{"id": "rec_3", "temp": float64(0)})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.UpdateWithAction("data", "rec_3", "clear", "temp", nil)
	if err != nil {
		t.Fatalf("UpdateWithAction clear failed: %v", err)
	}
	if result["id"] != "rec_3" {
		t.Errorf("Expected id=rec_3, got %v", result["id"])
	}
}

func TestUpdateWithActionSequence(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/update/sequence/game/player_1": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Record{
				"id":    "player_1",
				"score": float64(110),
				"lives": float64(2),
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	actions := [][3]interface{}{
		{"increment", "score", 10},
		{"decrement", "lives", 1},
		{"push", "log", "hit"},
	}
	result, err := client.UpdateWithActionSequence("game", "player_1", actions)
	if err != nil {
		t.Fatalf("UpdateWithActionSequence failed: %v", err)
	}
	if result["id"] != "player_1" {
		t.Errorf("Expected id=player_1, got %v", result["id"])
	}
}

func TestUpdateWithActionNotFound(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/update/counters/missing/action/increment": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Record not found"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.UpdateWithAction("counters", "missing", "increment", "views", 1)
	if err == nil {
		t.Error("Expected error for missing record, got nil")
	}
}

func TestUpdateWithActionUsesLowercaseMessagePackFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}

		if got := r.Header.Get("Content-Type"); got != "application/msgpack" {
			t.Fatalf("Content-Type = %q, want application/msgpack", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		var decoded map[string]interface{}
		if err := msgpack.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("decode MessagePack request: %v", err)
		}
		if decoded["field"] != "views" {
			t.Fatalf("field = %v, want views; body keys: %v", decoded["field"], decoded)
		}
		if _, ok := decoded["Field"]; ok {
			t.Fatalf("request used Go field name instead of wire name: %v", decoded)
		}

		w.Header().Set("Content-Type", "application/msgpack")
		response, _ := msgpack.Marshal(Record{"id": "rec_1"})
		_, _ = w.Write(response)
	}))
	defer server.Close()

	client, err := NewClientWithConfig(ClientConfig{
		BaseURL:     server.URL,
		APIKey:      "test-api-key",
		ShouldRetry: false,
		Timeout:     5 * time.Second,
		Format:      MessagePack,
	})
	if err != nil {
		t.Fatalf("NewClientWithConfig failed: %v", err)
	}
	if _, err := client.UpdateWithAction("counters", "rec_1", "increment", "views", 1); err != nil {
		t.Fatalf("UpdateWithAction failed: %v", err)
	}
}

func TestUpdateWithActionSequenceUsesJSONForMessagePackClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}

		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", got)
		}
		var actions [][3]interface{}
		if err := json.NewDecoder(r.Body).Decode(&actions); err != nil {
			t.Fatalf("decode JSON request: %v", err)
		}
		if len(actions) != 1 || actions[0][0] != "increment" {
			t.Fatalf("actions = %v, want one increment action", actions)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Record{"id": "rec_1"})
	}))
	defer server.Close()

	client, err := NewClientWithConfig(ClientConfig{
		BaseURL:     server.URL,
		APIKey:      "test-api-key",
		ShouldRetry: false,
		Timeout:     5 * time.Second,
		Format:      MessagePack,
	})
	if err != nil {
		t.Fatalf("NewClientWithConfig failed: %v", err)
	}
	actions := [][3]interface{}{{"increment", "views", 1}}
	if _, err := client.UpdateWithActionSequence("counters", "rec_1", actions); err != nil {
		t.Fatalf("UpdateWithActionSequence failed: %v", err)
	}
}

func TestUpdateCollectionNamedSequenceUsesMessagePack(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}

		if r.URL.Path != "/api/update/sequence/rec_1" {
			t.Fatalf("path = %q, want /api/update/sequence/rec_1", r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/msgpack" {
			t.Fatalf("Content-Type = %q, want application/msgpack", got)
		}
		var record Record
		if err := msgpack.NewDecoder(r.Body).Decode(&record); err != nil {
			t.Fatalf("decode MessagePack request: %v", err)
		}
		if record["name"] != "updated" {
			t.Fatalf("record name = %v, want updated", record["name"])
		}

		w.Header().Set("Content-Type", "application/msgpack")
		response, _ := msgpack.Marshal(Record{"id": "rec_1", "name": "updated"})
		_, _ = w.Write(response)
	}))
	defer server.Close()

	client, err := NewClientWithConfig(ClientConfig{
		BaseURL:     server.URL,
		APIKey:      "test-api-key",
		ShouldRetry: false,
		Timeout:     5 * time.Second,
		Format:      MessagePack,
	})
	if err != nil {
		t.Fatalf("NewClientWithConfig failed: %v", err)
	}
	if _, err := client.Update("sequence", "rec_1", Record{"name": "updated"}); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
}

// ============================================================================
// Batch Operation Tests
// ============================================================================

func TestBatchInsertSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/batch/insert/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"successful": []string{"id_1", "id_2", "id_3"},
				"failed":     []interface{}{},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	records := []Record{
		{"name": "User 1"},
		{"name": "User 2"},
		{"name": "User 3"},
	}
	result, err := client.BatchInsert("users", records)
	if err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}
	if len(result.Successful) != 3 {
		t.Errorf("BatchInsert returned %d successful IDs, want 3", len(result.Successful))
	}
	if len(result.Failed) != 0 {
		t.Errorf("BatchInsert returned %d failed rows, want 0", len(result.Failed))
	}
}

func TestBatchDeleteSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/batch/delete/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"successful": []string{"id_1", "id_2"},
				"failed":     []interface{}{},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	ids := []string{"id_1", "id_2"}
	result, err := client.BatchDelete("users", ids)
	if err != nil {
		t.Fatalf("BatchDelete failed: %v", err)
	}
	if len(result.Successful) != 2 {
		t.Errorf("BatchDelete returned %d successful IDs, want 2", len(result.Successful))
	}
}

func TestBatchUpdateSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/batch/update/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"successful": []string{"id_1", "id_2"},
				"failed":     []interface{}{},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	updates := map[string]Record{
		"id_1": {"name": "Updated 1"},
		"id_2": {"name": "Updated 2"},
	}
	result, err := client.BatchUpdate("users", updates)
	if err != nil {
		t.Fatalf("BatchUpdate failed: %v", err)
	}
	if len(result.Successful) != 2 {
		t.Errorf("BatchUpdate returned %d successful IDs, want 2", len(result.Successful))
	}
}

// ============================================================================
// KV Store Tests
// ============================================================================

func TestKVSetSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/kv/set/my_key": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.KVSet("my_key", map[string]string{"data": "value"})
	if err != nil {
		t.Errorf("KVSet failed: %v", err)
	}
}

func TestKVGetSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/kv/get/my_key": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"value": map[string]string{"data": "stored_value"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	value, err := client.KVGet("my_key")
	if err != nil {
		t.Fatalf("KVGet failed: %v", err)
	}
	if value == nil {
		t.Error("KVGet returned nil value")
	}
}

func TestKVDeleteSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/kv/delete/my_key": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]bool{"deleted": true})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.KVDelete("my_key")
	if err != nil {
		t.Errorf("KVDelete failed: %v", err)
	}
}

func TestKVClearSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/kv/clear": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "success"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	if err := client.KVClear(); err != nil {
		t.Errorf("KVClear failed: %v", err)
	}
}

func TestKVExistsSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/kv/get/existing_key": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"value": "data"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	exists, err := client.KVExists("existing_key")
	if err != nil {
		t.Fatalf("KVExists failed: %v", err)
	}
	if !exists {
		t.Error("KVExists returned false, want true")
	}
}

func TestKVExistsNotFound(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/kv/get/missing_key": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	exists, err := client.KVExists("missing_key")
	if err != nil {
		t.Fatalf("KVExists failed: %v", err)
	}
	if exists {
		t.Error("KVExists returned true, want false")
	}
}

// ============================================================================
// Transaction Tests
// ============================================================================

func TestBeginTransactionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/transactions": func(w http.ResponseWriter, r *http.Request) {
			var request map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			if request["isolation_level"] != "ReadCommitted" {
				t.Errorf("Expected ReadCommitted isolation, got %v", request["isolation_level"])
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"transaction_id": "tx_123456"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	txID, err := client.BeginTransaction("READ_COMMITTED")
	if err != nil {
		t.Fatalf("BeginTransaction failed: %v", err)
	}
	if txID != "tx_123456" {
		t.Errorf("BeginTransaction returned %q, want tx_123456", txID)
	}
}

func TestBeginTransactionUsesServerDefaultWhenIsolationOmitted(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/transactions": func(w http.ResponseWriter, r *http.Request) {
			var request map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			if len(request) != 0 {
				t.Errorf("Expected empty request for server default isolation, got %v", request)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"transaction_id": "tx_default"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	txID, err := client.BeginTransaction()
	if err != nil {
		t.Fatalf("BeginTransaction failed: %v", err)
	}
	if txID != "tx_default" {
		t.Errorf("BeginTransaction returned %q, want tx_default", txID)
	}
}

func TestBeginTransactionInvalidIsolation(t *testing.T) {
	server := createTestServer(t, nil)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.BeginTransaction("INVALID_LEVEL")
	if err == nil {
		t.Error("Expected error for invalid isolation level")
	}
}

func TestBeginTransactionRejectsMultipleIsolationLevels(t *testing.T) {
	server := createTestServer(t, nil)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.BeginTransaction("READ_COMMITTED", "SERIALIZABLE")
	if err == nil {
		t.Error("Expected error for multiple isolation levels")
	}
}

func TestBeginTransactionAllIsolationLevels(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/transactions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"transaction_id": "tx_123"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)

	levels := []string{"READ_UNCOMMITTED", "READ_COMMITTED", "REPEATABLE_READ", "SERIALIZABLE"}
	for _, level := range levels {
		_, err := client.BeginTransaction(level)
		if err != nil {
			t.Errorf("BeginTransaction(%s) failed: %v", level, err)
		}
	}
}

func TestCommitTransactionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/transactions/tx_123/commit": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.CommitTransaction("tx_123")
	if err != nil {
		t.Errorf("CommitTransaction failed: %v", err)
	}
}

func TestRollbackTransactionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/transactions/tx_123/rollback": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.RollbackTransaction("tx_123")
	if err != nil {
		t.Errorf("RollbackTransaction failed: %v", err)
	}
}

// ============================================================================
// Collection Tests
// ============================================================================

func TestListCollectionsSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/collections": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string][]string{
				"collections": {"users", "posts", "comments"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	collections, err := client.ListCollections()
	if err != nil {
		t.Fatalf("ListCollections failed: %v", err)
	}
	if len(collections) != 3 {
		t.Errorf("ListCollections returned %d collections, want 3", len(collections))
	}
}

func TestListUserCollectionsSuccess(t *testing.T) {
	var gotExcludeInternal string
	handlers := map[string]http.HandlerFunc{
		"GET /api/collections": func(w http.ResponseWriter, r *http.Request) {
			gotExcludeInternal = r.URL.Query().Get("exclude_internal")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string][]string{
				"collections": {"users", "posts"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	collections, err := client.ListUserCollections()
	if err != nil {
		t.Fatalf("ListUserCollections failed: %v", err)
	}
	// Must pass the server-side exclude_internal filter.
	if gotExcludeInternal != "true" {
		t.Errorf("ListUserCollections sent exclude_internal=%q, want \"true\"", gotExcludeInternal)
	}
	if len(collections) != 2 {
		t.Errorf("ListUserCollections returned %d collections, want 2", len(collections))
	}
}

func TestDeleteCollectionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/collections/test_collection": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.DeleteCollection("test_collection")
	if err != nil {
		t.Errorf("DeleteCollection failed: %v", err)
	}
}

// TestDeleteCollectionEscapesTheName pins that the collection name is sent as one escaped path
// segment, so a "/", "?", "#" or "%" in it cannot change the request target, and that a name that
// needs no escaping is sent as it is (ekoDB/ekodb-client-go#121). The wire path is asserted
// (EscapedPath), not the decoded one.
func TestDeleteCollectionEscapesTheName(t *testing.T) {
	var escaped string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}
		escaped = r.URL.EscapedPath()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client := createTestClient(t, server)

	for _, tc := range []struct{ name, want string }{
		{"team/a b", "/api/collections/team%2Fa%20b"},
		{"a?b#c%d", "/api/collections/a%3Fb%23c%25d"},
		{"a.b", "/api/collections/a.b"},
	} {
		escaped = ""
		if err := client.DeleteCollection(tc.name); err != nil {
			t.Fatalf("DeleteCollection(%q) failed: %v", tc.name, err)
		}
		if escaped != tc.want {
			t.Errorf("DeleteCollection(%q) sent %q, want %q", tc.name, escaped, tc.want)
		}
	}
}

// An empty name, "." and ".." are refused with an error and no request is sent: the escape
// leaves dots alone, so a dot segment would otherwise address another route. A name that only
// contains dots is a name, and is sent.
func TestDeleteCollectionRefusesDotSegmentsAndEmptyNames(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client := createTestClient(t, server)

	for _, name := range []string{"", ".", ".."} {
		if err := client.DeleteCollection(name); err == nil {
			t.Errorf("DeleteCollection(%q) was accepted", name)
		}
	}
	if requests != 0 {
		t.Fatalf("%d request(s) were sent for refused names", requests)
	}
	if err := client.DeleteCollection("a.b"); err != nil {
		t.Fatalf("DeleteCollection(\"a.b\") = %v, want it sent", err)
	}
	if requests != 1 {
		t.Fatalf("%d request(s) for the control name, want 1", requests)
	}
}

func TestCollectionExistsTrue(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/collections": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string][]string{
				"collections": {"users", "posts", "comments"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	exists, err := client.CollectionExists("users")
	if err != nil {
		t.Fatalf("CollectionExists failed: %v", err)
	}
	if !exists {
		t.Error("CollectionExists returned false, want true")
	}
}

func TestCollectionExistsFalse(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/collections": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string][]string{
				"collections": {"users", "posts", "comments"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	exists, err := client.CollectionExists("nonexistent")
	if err != nil {
		t.Fatalf("CollectionExists failed: %v", err)
	}
	if exists {
		t.Error("CollectionExists returned true, want false")
	}
}

// countHandler answers POST /api/count/{collection} with status and body,
// recording each request's escaped path and decoded JSON body. Any other
// request (a find in particular) fails the test through createTestServer.
func countHandler(t *testing.T, status int, body string, paths *[]string, bodies *[]map[string]interface{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("Accept = %q, want application/json", got)
		}
		var sent map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Errorf("count request body is not JSON: %v", err)
		}
		*paths = append(*paths, r.URL.EscapedPath())
		*bodies = append(*bodies, sent)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestCountDocumentsReturnsACountAboveOnePageExactly(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": countHandler(t, http.StatusOK, `{"count":2029}`, &paths, &bodies),
	})
	defer server.Close()

	client := createTestClient(t, server)
	count, err := client.CountDocuments("users")
	if err != nil {
		t.Fatalf("CountDocuments failed: %v", err)
	}
	if count != 2029 {
		t.Errorf("CountDocuments returned %d, want 2029", count)
	}
	if len(paths) != 1 || paths[0] != "/api/count/users" {
		t.Errorf("count requests = %v, want one to /api/count/users", paths)
	}
	if len(bodies) != 1 || len(bodies[0]) != 0 {
		t.Errorf("count bodies = %v, want one empty object", bodies)
	}
}

func TestCountDocumentsWhereSendsTheFilter(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": countHandler(t, http.StatusOK, `{"count":1500}`, &paths, &bodies),
	})
	defer server.Close()

	filter := NewQueryBuilder().Eq("status", "active").Build()["filter"]
	client := createTestClient(t, server)
	count, err := client.CountDocumentsWhere("users", filter)
	if err != nil {
		t.Fatalf("CountDocumentsWhere failed: %v", err)
	}
	if count != 1500 {
		t.Errorf("CountDocumentsWhere returned %d, want 1500", count)
	}

	want, err := json.Marshal(map[string]interface{}{"filter": filter})
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(bodies)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "["+string(want)+"]" {
		t.Errorf("count bodies = %s, want [%s]", got, want)
	}
}

func TestCountDocumentsOnAServerWithoutTheRouteIsUnsupported(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": countHandler(t, http.StatusNotFound, `Not Found`, &paths, &bodies),
	})
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.CountDocuments("users")

	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("CountDocuments error = %v, want *HTTPError", err)
	}
	if httpErr.StatusCode != http.StatusNotFound {
		t.Errorf("StatusCode = %d, want 404", httpErr.StatusCode)
	}
	want := "count requires ekoDB server 0.84.0 or later (POST /api/count is not available on this server)"
	if httpErr.Message != want || httpErr.Message != countUnsupportedMessage {
		t.Errorf("Message = %q, want %q", httpErr.Message, want)
	}
	// One count request, and no find after it (a find would fail the test as
	// an unexpected request).
	if len(paths) != 1 {
		t.Errorf("count requests = %v, want exactly one", paths)
	}
}

func TestCountDocumentsWhereReturnsA403AsHTTPError(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	body := `{"error":"No read permission for field salary"}`
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": countHandler(t, http.StatusForbidden, body, &paths, &bodies),
	})
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.CountDocumentsWhere("users", NewQueryBuilder().Gt("salary", 100).Build()["filter"])

	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("CountDocumentsWhere error = %v, want *HTTPError", err)
	}
	if httpErr.StatusCode != http.StatusForbidden {
		t.Errorf("StatusCode = %d, want 403", httpErr.StatusCode)
	}
	if !strings.Contains(httpErr.Message, "No read permission for field salary") {
		t.Errorf("Message = %q, want the server's error text", httpErr.Message)
	}
	if len(paths) != 1 {
		t.Errorf("count requests = %v, want exactly one", paths)
	}
}

func TestCountDocumentsEscapesTheCollectionName(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/team/a b": countHandler(t, http.StatusOK, `{"count":3}`, &paths, &bodies),
	})
	defer server.Close()

	client := createTestClient(t, server)
	count, err := client.CountDocuments("team/a b")
	if err != nil {
		t.Fatalf("CountDocuments failed: %v", err)
	}
	if count != 3 {
		t.Errorf("CountDocuments returned %d, want 3", count)
	}
	if len(paths) != 1 || paths[0] != "/api/count/team%2Fa%20b" {
		t.Errorf("count requests = %v, want one to /api/count/team%%2Fa%%20b", paths)
	}
}

func TestGetChatModels(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat_models": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ChatModels{
				OpenAI:     []string{"gpt-4", "gpt-3.5-turbo"},
				Anthropic:  []string{"claude-3-opus", "claude-3-sonnet"},
				Perplexity: []string{"llama-3.1-sonar-small"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	models, err := client.GetChatModels()
	if err != nil {
		t.Fatalf("GetChatModels failed: %v", err)
	}
	if len(models.OpenAI) != 2 {
		t.Errorf("Expected 2 OpenAI models, got %d", len(models.OpenAI))
	}
	if len(models.Anthropic) != 2 {
		t.Errorf("Expected 2 Anthropic models, got %d", len(models.Anthropic))
	}
	if models.Providers != nil {
		t.Errorf("a server without a providers map must leave Providers nil, got %v", models.Providers)
	}
}

// GET /api/chat_models carries a gemini list and a per-provider status map
// beside the three original lists, so a rejected key is distinguishable from
// a missing one. The raw JSON below is the server's actual shape; encoding a
// ChatModels literal would only prove the struct round-trips with itself.
func TestGetChatModelsCarriesGeminiAndProviderStatus(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat_models": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"openai": [],
				"anthropic": ["claude-sonnet-4-5"],
				"perplexity": ["sonar"],
				"gemini": ["gemini-2.5-flash"],
				"providers": {
					"anthropic": {"status": "ok", "verified": true, "model_count": 1},
					"openai": {"status": "auth_failed", "verified": true, "http_status": 401,
					           "message": "Failed to fetch OpenAI models: 401 Unauthorized"},
					"perplexity": {"status": "ok", "verified": false,
					               "message": "static model list; key not verified"}
				}
			}`))
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	models, err := client.GetChatModels()
	if err != nil {
		t.Fatalf("GetChatModels failed: %v", err)
	}
	if len(models.Gemini) != 1 || models.Gemini[0] != "gemini-2.5-flash" {
		t.Errorf("Gemini = %v, want [gemini-2.5-flash]", models.Gemini)
	}
	openai, ok := models.Providers["openai"]
	if !ok {
		t.Fatalf("no openai row in Providers: %v", models.Providers)
	}
	if openai.Status != ChatProviderAuthFailed {
		t.Errorf("openai.Status = %q, want %q", openai.Status, ChatProviderAuthFailed)
	}
	if !openai.Verified {
		t.Errorf("a 401 is the provider's answer about this key: Verified must be true")
	}
	if openai.HTTPStatus == nil || *openai.HTTPStatus != 401 {
		t.Errorf("openai.HTTPStatus = %v, want 401", openai.HTTPStatus)
	}
	if openai.Message == nil || *openai.Message != "Failed to fetch OpenAI models: 401 Unauthorized" {
		t.Errorf("openai.Message = %v", openai.Message)
	}
	if openai.ModelCount != nil {
		t.Errorf("openai.ModelCount = %v, want nil on a failure", openai.ModelCount)
	}
	if openai.IsUsable() {
		t.Errorf("a rejected key is not usable")
	}
	anthropic := models.Providers["anthropic"]
	if anthropic.Status != ChatProviderOK || anthropic.ModelCount == nil || *anthropic.ModelCount != 1 {
		t.Errorf("anthropic = %+v, want ok with model_count 1", anthropic)
	}
	if !anthropic.IsUsable() {
		t.Errorf("an ok provider is usable")
	}
	if models.Providers["perplexity"].Verified {
		t.Errorf("perplexity is presence-checked only: Verified must be false")
	}
}

func TestGetChatTools(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat/tools": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]interface{}{
				{"name": "web_search", "description": "Search the web"},
				{"name": "http_fetch", "description": "Fetch a URL"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	tools, err := client.GetChatTools()
	if err != nil {
		t.Fatalf("GetChatTools failed: %v", err)
	}
	if len(tools) != 2 {
		t.Errorf("Expected 2 tools, got %d", len(tools))
	}
	if tools[0]["name"] != "web_search" {
		t.Errorf("Expected web_search, got %v", tools[0]["name"])
	}
}

func TestGetChatToolsError(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat/tools": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("internal server error"))
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.GetChatTools()
	if err == nil {
		t.Fatal("Expected error, got nil")
	}
}

func TestGetChatModel(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat_models/openai": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]string{"gpt-4", "gpt-3.5-turbo", "gpt-4-turbo"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	models, err := client.GetChatModel("openai")
	if err != nil {
		t.Fatalf("GetChatModel failed: %v", err)
	}
	if len(models) != 3 {
		t.Errorf("Expected 3 models, got %d", len(models))
	}
}

// ============================================================================
// Error Handling Tests
// ============================================================================

func TestServerError(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/insert/users": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("Internal Server Error"))
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.Insert("users", Record{"name": "Test"})
	if err == nil {
		t.Error("Expected error for server error response")
	}
	httpErr, ok := err.(*HTTPError)
	if !ok {
		t.Errorf("Expected HTTPError, got %T", err)
	} else if httpErr.StatusCode != 500 {
		t.Errorf("Expected status 500, got %d", httpErr.StatusCode)
	}
}

func TestNotFoundError(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/find/users/nonexistent": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.FindByID("users", "nonexistent")
	if err == nil {
		t.Error("Expected error for not found response")
	}
	httpErr, ok := err.(*HTTPError)
	if !ok {
		t.Errorf("Expected HTTPError, got %T", err)
	} else if !httpErr.IsNotFound() {
		t.Error("Expected IsNotFound() to return true")
	}
}

func TestRateLimitErrorResponse(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/insert/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("Rate limit exceeded"))
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.Insert("users", Record{"name": "Test"})
	if err == nil {
		t.Error("Expected error for rate limit response")
	}
	rateErr, ok := err.(*RateLimitError)
	if !ok {
		t.Errorf("Expected RateLimitError, got %T: %v", err, err)
	} else if rateErr.RetryAfterSecs != 60 {
		t.Errorf("Expected RetryAfterSecs 60, got %d", rateErr.RetryAfterSecs)
	}
}

// ============================================================================
// Rate Limit Info Extraction Tests
// ============================================================================

func TestRateLimitInfoExtraction(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/health": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-RateLimit-Limit", "1000")
			w.Header().Set("X-RateLimit-Remaining", "999")
			w.Header().Set("X-RateLimit-Reset", "1234567890")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)

	// Initially nil
	if client.GetRateLimitInfo() != nil {
		t.Error("Expected nil rate limit info before any request")
	}

	// Make a request
	err := client.Health()
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}

	// Check rate limit info
	info := client.GetRateLimitInfo()
	if info == nil {
		t.Fatal("Expected non-nil rate limit info after request")
	}
	if info.Limit != 1000 {
		t.Errorf("Limit = %d, want 1000", info.Limit)
	}
	if info.Remaining != 999 {
		t.Errorf("Remaining = %d, want 999", info.Remaining)
	}
	if info.Reset != 1234567890 {
		t.Errorf("Reset = %d, want 1234567890", info.Reset)
	}
}

func TestIsNearRateLimit(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/health": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-RateLimit-Limit", "100")
			w.Header().Set("X-RateLimit-Remaining", "5") // 5% remaining
			w.Header().Set("X-RateLimit-Reset", "1234567890")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)

	// Initially false
	if client.IsNearRateLimit() {
		t.Error("Expected IsNearRateLimit() = false before any request")
	}

	// Make a request
	_ = client.Health()

	// Check near limit
	if !client.IsNearRateLimit() {
		t.Error("Expected IsNearRateLimit() = true with 5% remaining")
	}
}

// ============================================================================
// Restore Operations Tests
// ============================================================================

func TestRestoreRecordSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/trash/users/record_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status":   "success",
				"restored": true,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.RestoreRecord("users", "record_123")
	if err != nil {
		t.Errorf("RestoreRecord failed: %v", err)
	}
}

func TestRestoreRecordPreservesLegacyEmptyResponseCompatibility(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/trash/users/record_123": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	if err := client.RestoreRecord("users", "record_123"); err != nil {
		t.Errorf("RestoreRecord failed for a successful empty response: %v", err)
	}
}

func TestRestoreRecordStatusReportsUnrecoverableData(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/trash/users/record_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status":   "success",
				"restored": false,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	restored, err := client.RestoreRecordStatus("users", "record_123")
	if err != nil {
		t.Fatalf("RestoreRecordStatus failed: %v", err)
	}
	if restored {
		t.Error("RestoreRecordStatus = true, want false")
	}
}

func TestRestoreCollectionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/trash/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status":        "success",
				"collection":    "users",
				"cleared_count": 5,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	count, err := client.RestoreCollection("users")
	if err != nil {
		t.Fatalf("RestoreCollection failed: %v", err)
	}
	if count != 5 {
		t.Errorf("RestoreCollection returned count %d, want 5", count)
	}
}

// TestRestoreCollectionCountsReportsBothCounts proves each count comes from
// its own server field: a tombstone can be cleared while its record's data is
// gone, so cleared_count and records_restored differ.
func TestRestoreCollectionCountsReportsBothCounts(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/trash/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status":           "success",
				"cleared_count":    5,
				"records_restored": 3,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.RestoreCollectionCounts("users")
	if err != nil {
		t.Fatalf("RestoreCollectionCounts failed: %v", err)
	}
	if result.ClearedCount != 5 {
		t.Errorf("ClearedCount = %d, want 5", result.ClearedCount)
	}
	if result.RecordsRestored == nil || *result.RecordsRestored != 3 {
		t.Errorf("RecordsRestored = %v, want 3", result.RecordsRestored)
	}
	// The plain method still returns the cleared count, not the recovered one.
	count, err := client.RestoreCollection("users")
	if err != nil {
		t.Fatalf("RestoreCollection failed: %v", err)
	}
	if count != 5 {
		t.Errorf("RestoreCollection = %d, want 5", count)
	}
}

// TestRestoreCollectionCountsAbsentRecordsRestoredIsNil proves a server that
// sends only cleared_count (before 0.72.7) leaves RecordsRestored nil rather
// than guessing it.
func TestRestoreCollectionCountsAbsentRecordsRestoredIsNil(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/trash/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status":        "success",
				"cleared_count": 5,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.RestoreCollectionCounts("users")
	if err != nil {
		t.Fatalf("RestoreCollectionCounts failed: %v", err)
	}
	if result.ClearedCount != 5 {
		t.Errorf("ClearedCount = %d, want 5", result.ClearedCount)
	}
	if result.RecordsRestored != nil {
		t.Errorf("RecordsRestored = %d, want nil", *result.RecordsRestored)
	}
}

// ============================================================================
// Collection Management Tests
// ============================================================================

func TestCreateCollectionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/collections/new_collection": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "created"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	schema := NewSchemaBuilder().
		AddField("name", NewFieldTypeSchemaBuilder("String").Build()).
		AddField("age", NewFieldTypeSchemaBuilder("Integer").Build()).
		Build()
	err := client.CreateCollection("new_collection", schema)
	if err != nil {
		t.Errorf("CreateCollection failed: %v", err)
	}
}

func TestGetCollectionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/collections/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"collection": map[string]interface{}{
					"fields": map[string]interface{}{
						"name": map[string]string{"field_type": "String"},
					},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	info, err := client.GetCollection("users")
	if err != nil {
		t.Fatalf("GetCollection failed: %v", err)
	}
	if info == nil {
		t.Error("GetCollection returned nil")
	}
}

func TestGetSchemaSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/collections/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"collection": map[string]interface{}{
					"fields": map[string]interface{}{
						"name":  map[string]string{"field_type": "String"},
						"email": map[string]string{"field_type": "String"},
					},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	schema, err := client.GetSchema("users")
	if err != nil {
		t.Fatalf("GetSchema failed: %v", err)
	}
	if schema == nil {
		t.Error("GetSchema returned nil")
	}
}

// ============================================================================
// Search Tests
// ============================================================================

func TestSearchEfSearchWire(t *testing.T) {
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/search/documents": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode search: %v", err)
			}
			bodies = append(bodies, body)
			_ = json.NewEncoder(w).Encode(SearchResponse{Results: []SearchResult{}, Total: 0})
		},
	})
	defer server.Close()
	client := createTestClient(t, server)

	if _, err := client.Search("documents", NewSearchQueryBuilder("").Vector([]float64{1, 0}).EfSearch(128).Build()); err != nil {
		t.Fatalf("search with ef_search: %v", err)
	}
	if _, err := client.Search("documents", NewSearchQueryBuilder("").Vector([]float64{1, 0}).Build()); err != nil {
		t.Fatalf("search without ef_search: %v", err)
	}
	if len(bodies) != 2 || bodies[0]["ef_search"] != float64(128) {
		t.Fatalf("search bodies = %v", bodies)
	}
	if _, present := bodies[1]["ef_search"]; present {
		t.Fatalf("unset ef_search was sent: %v", bodies[1])
	}
}

func TestSearchSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/search/documents": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"results": []map[string]interface{}{
					{"id": "doc_1", "score": 0.95, "title": "Result 1"},
					{"id": "doc_2", "score": 0.85, "title": "Result 2"},
				},
				"total":             2,
				"execution_time_ms": 12,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	query := NewSearchQueryBuilder("search terms").Limit(10).Build()
	result, err := client.Search("documents", query)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(result.Results) != 2 {
		t.Errorf("Search returned %d results, want 2", len(result.Results))
	}
	if result.ExecutionTimeMs == nil || *result.ExecutionTimeMs != 12 {
		t.Fatalf("Search execution time = %v, want 12ms", result.ExecutionTimeMs)
	}
}

func TestSearchExecutionPath(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{"reported", `{"results":[],"total":0,"execution_path":"index_filtered"}`, "index_filtered"},
		{"absent", `{"results":[],"total":0}`, ""},
		{"future value", `{"results":[],"total":0,"execution_path":"future_path"}`, "future_path"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var response SearchResponse
			if err := json.Unmarshal([]byte(test.body), &response); err != nil {
				t.Fatalf("decode search response: %v", err)
			}
			if test.want == "" {
				if response.ExecutionPath != nil {
					t.Fatalf("ExecutionPath = %q, want absent", *response.ExecutionPath)
				}
			} else if response.ExecutionPath == nil || *response.ExecutionPath != test.want {
				t.Fatalf("ExecutionPath = %v, want %q", response.ExecutionPath, test.want)
			}
		})
	}
}

func TestTextSearchSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/search/documents": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"results": []map[string]interface{}{
					{"record": map[string]interface{}{"id": "doc_1", "title": "Matching document"}, "score": 0.85, "matched_fields": []string{"title"}},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	results, err := client.TextSearch("documents", "matching text", 10)
	if err != nil {
		t.Fatalf("TextSearch failed: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("TextSearch returned %d results, want 1", len(results))
	}
	// Verify _score is injected into the record
	score, ok := results[0]["_score"].(float64)
	if !ok || score != 0.85 {
		t.Errorf("TextSearch _score = %v, want 0.85", results[0]["_score"])
	}
}

func TestHybridSearchSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/search/documents": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"results": []map[string]interface{}{
					{"record": map[string]interface{}{"id": "doc_1"}, "score": 0.9, "matched_fields": []string{}},
					{"record": map[string]interface{}{"id": "doc_2"}, "score": 0.7, "matched_fields": []string{}},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	vector := []float64{0.1, 0.2, 0.3, 0.4}
	results, err := client.HybridSearch("documents", "query text", vector, 10)
	if err != nil {
		t.Fatalf("HybridSearch failed: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("HybridSearch returned %d results, want 2", len(results))
	}
	// Verify _score is injected into each record
	score0, ok := results[0]["_score"].(float64)
	if !ok || score0 != 0.9 {
		t.Errorf("HybridSearch results[0]._score = %v, want 0.9", results[0]["_score"])
	}
	score1, ok := results[1]["_score"].(float64)
	if !ok || score1 != 0.7 {
		t.Errorf("HybridSearch results[1]._score = %v, want 0.7", results[1]["_score"])
	}
}

func TestSearchQueryBuilderSelectFields(t *testing.T) {
	fields := []string{"title", "content"}
	query := NewSearchQueryBuilder("test query").
		SelectFields(fields).
		Build()

	if query.SelectFields == nil {
		t.Fatal("SelectFields not set")
	}
	if len(query.SelectFields) != 2 {
		t.Errorf("SelectFields length = %d, want 2", len(query.SelectFields))
	}
	if query.SelectFields[0] != "title" {
		t.Errorf("SelectFields[0] = %s, want title", query.SelectFields[0])
	}
	if query.SelectFields[1] != "content" {
		t.Errorf("SelectFields[1] = %s, want content", query.SelectFields[1])
	}
}

func TestSearchQueryBuilderExcludeFields(t *testing.T) {
	fields := []string{"metadata", "internal_id"}
	query := NewSearchQueryBuilder("test query").
		ExcludeFields(fields).
		Build()

	if query.ExcludeFields == nil {
		t.Fatal("ExcludeFields not set")
	}
	if len(query.ExcludeFields) != 2 {
		t.Errorf("ExcludeFields length = %d, want 2", len(query.ExcludeFields))
	}
	if query.ExcludeFields[0] != "metadata" {
		t.Errorf("ExcludeFields[0] = %s, want metadata", query.ExcludeFields[0])
	}
	if query.ExcludeFields[1] != "internal_id" {
		t.Errorf("ExcludeFields[1] = %s, want internal_id", query.ExcludeFields[1])
	}
}

func TestSearchQueryBuilderFilters(t *testing.T) {
	filter := map[string]interface{}{
		"type": "Condition",
		"content": map[string]interface{}{
			"field":    "category",
			"operator": "Eq",
			"value":    "ml",
		},
	}
	query := NewSearchQueryBuilder("test query").
		Vector([]float64{0.1, 0.2, 0.3}).
		Filters(filter).
		Build()

	if query.Filters == nil {
		t.Fatal("Filters not set")
	}

	// Filters must serialize under the "filters" key as the canonical shape.
	encoded, err := json.Marshal(query)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	filtersOut, ok := decoded["filters"].(map[string]interface{})
	if !ok {
		t.Fatalf("filters not present as object, got: %v", decoded["filters"])
	}
	if filtersOut["type"] != "Condition" {
		t.Errorf("filters.type = %v, want Condition", filtersOut["type"])
	}
}

func TestSearchQueryBuilderFiltersOmittedWhenUnset(t *testing.T) {
	query := NewSearchQueryBuilder("test query").Build()
	encoded, err := json.Marshal(query)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	// Unmarshal and assert the key is absent rather than scanning the raw JSON
	// string, which would false-positive if another field's value contained
	// the substring "filters".
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, present := decoded["filters"]; present {
		t.Errorf("filters should be omitted when unset, got: %s", encoded)
	}
}

// ============================================================================
// KV Find/Query Tests
// ============================================================================

func TestKVFindSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/kv/find": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]interface{}{
				{"key": "user:1", "value": map[string]string{"name": "Alice"}},
				{"key": "user:2", "value": map[string]string{"name": "Bob"}},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	results, err := client.KVFind("user:*", false)
	if err != nil {
		t.Fatalf("KVFind failed: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("KVFind returned %d results, want 2", len(results))
	}
}

// ============================================================================
// Embed Tests
// ============================================================================

func TestEmbed(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/embed": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"embeddings": [][]float64{{0.1, 0.2, 0.3}},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	embedding, err := client.Embed("Hello world", "test-model")
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	expected := []float64{0.1, 0.2, 0.3}
	if len(embedding) != len(expected) {
		t.Fatalf("Embed returned %d dimensions, want %d", len(embedding), len(expected))
	}
	for i, v := range expected {
		if embedding[i] != v {
			t.Errorf("embedding[%d] = %f, want %f", i, embedding[i], v)
		}
	}
}

func TestEmbedBatch(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/embed": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"embeddings": [][]float64{{0.1, 0.2}, {0.3, 0.4}},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	embeddings, err := client.EmbedBatch([]string{"Hello", "World"}, "test-model")
	if err != nil {
		t.Fatalf("EmbedBatch failed: %v", err)
	}
	if len(embeddings) != 2 {
		t.Fatalf("EmbedBatch returned %d embeddings, want 2", len(embeddings))
	}
	if embeddings[0][0] != 0.1 || embeddings[0][1] != 0.2 {
		t.Errorf("embeddings[0] = %v, want [0.1, 0.2]", embeddings[0])
	}
	if embeddings[1][0] != 0.3 || embeddings[1][1] != 0.4 {
		t.Errorf("embeddings[1] = %v, want [0.3, 0.4]", embeddings[1])
	}
}

func TestEmbedBatchEmpty(t *testing.T) {
	// No server needed - should fail before making request
	handlers := map[string]http.HandlerFunc{}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.EmbedBatch([]string{}, "test-model")
	if err == nil {
		t.Fatal("Expected error for empty texts, got nil")
	}
	if !contains(err.Error(), "texts must not be empty") {
		t.Errorf("Expected error containing 'texts must not be empty', got: %v", err)
	}
}

func TestEmbedBatchMismatch(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/embed": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			// Return 1 embedding for 2 input texts
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"embeddings": [][]float64{{0.1, 0.2}},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.EmbedBatch([]string{"Hello", "World"}, "test-model")
	if err == nil {
		t.Fatal("Expected error for mismatched embedding count, got nil")
	}
	if !contains(err.Error(), "does not match") {
		t.Errorf("Expected error containing 'does not match', got: %v", err)
	}
}

// contains checks if s contains substr (helper for error message assertions)
func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchString(s, substr)
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// ============================================================================
// Functions Tests
// ============================================================================

func TestSaveFunctionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/functions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":    "func_123",
				"label": "my_function",
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	fn_ := UserFunction{
		Label: "my_function",
		Name:  "my_function",
		Functions: []FunctionStageConfig{
			StageFindAll("users"),
		},
	}
	result, err := client.SaveFunction(fn_)
	if err != nil {
		t.Fatalf("SaveFunction failed: %v", err)
	}
	if result == "" {
		t.Error("SaveFunction returned empty result")
	}
}

func TestCallFunctionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/functions/my_function": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"results": []map[string]interface{}{
					{"id": "user_1", "name": "Alice"},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	params := map[string]interface{}{"limit": 10}
	result, err := client.CallFunction("my_function", params)
	if err != nil {
		t.Fatalf("CallFunction failed: %v", err)
	}
	if result == nil {
		t.Error("Expected non-nil result from CallFunction")
	}
}

func TestGetFunctionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/functions/func_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":    "func_123",
				"label": "my_function",
				"name":  "my_function",
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.GetFunction("func_123")
	if err != nil {
		t.Fatalf("GetFunction failed: %v", err)
	}
	if result == nil {
		t.Error("GetFunction returned nil")
	}
}

func TestListFunctionsSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/functions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]interface{}{
				{"id": "func_1", "label": "function_1", "name": "function_1"},
				{"id": "func_2", "label": "function_2", "name": "function_2"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	results, err := client.ListFunctions(nil)
	if err != nil {
		t.Fatalf("ListFunctions failed: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("ListFunctions returned %d functions, want 2", len(results))
	}
}

func TestDeleteFunctionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/functions/func_123": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.DeleteFunction("func_123")
	if err != nil {
		t.Errorf("DeleteFunction failed: %v", err)
	}
}

// ============================================================================
// Chat Tests
// ============================================================================

func TestCreateChatSessionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"chat_id":    "chat_123",
				"message_id": "msg_001",
				"responses":  []string{"Hello! How can I help you?"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	request := CreateChatSessionRequest{
		LLMProvider: "openai",
		LLMModel:    strPtr("gpt-4"),
	}
	result, err := client.CreateChatSession(request)
	if err != nil {
		t.Fatalf("CreateChatSession failed: %v", err)
	}
	if result == nil {
		t.Error("CreateChatSession returned nil")
	}
}

func TestChatMessageSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/chat_123/messages": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"chat_id":    "chat_123",
				"message_id": "msg_002",
				"responses":  []string{"Here's my response to your question."},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	request := ChatMessageRequest{Message: "What is the answer?"}
	result, err := client.ChatMessage("chat_123", request)
	if err != nil {
		t.Fatalf("ChatMessage failed: %v", err)
	}
	if result == nil {
		t.Error("ChatMessage returned nil")
	}
}

func TestListChatSessionsSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"sessions": []map[string]interface{}{
					{"id": "chat_1", "created_at": "2024-01-01T00:00:00Z"},
					{"id": "chat_2", "created_at": "2024-01-02T00:00:00Z"},
				},
				"total": 2,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.ListChatSessions(nil)
	if err != nil {
		t.Fatalf("ListChatSessions failed: %v", err)
	}
	if result == nil {
		t.Error("ListChatSessions returned nil")
	}
}

func TestGetChatSessionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat/chat_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":         "chat_123",
				"created_at": "2024-01-01T00:00:00Z",
				"messages":   []interface{}{},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.GetChatSession("chat_123")
	if err != nil {
		t.Fatalf("GetChatSession failed: %v", err)
	}
	if result == nil {
		t.Error("GetChatSession returned nil")
	}
}

func TestDeleteChatSessionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/chat/chat_123": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.DeleteChatSession("chat_123")
	if err != nil {
		t.Errorf("DeleteChatSession failed: %v", err)
	}
}

// Helper function for string pointers in tests
func strPtr(s string) *string {
	return &s
}

// ============================================================================
// Missing Method Tests - Added Jan 4, 2026
// ============================================================================

func TestFindAllSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/find/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]interface{}{
				{"id": "user_1", "name": "Alice"},
				{"id": "user_2", "name": "Bob"},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	results, err := client.FindAll("users", 100)
	if err != nil {
		t.Fatalf("FindAll failed: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("FindAll returned %d results, want 2", len(results))
	}
}

func TestKVQuerySuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/kv/find": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]interface{}{
				{"key": "config:app", "value": map[string]string{"setting": "value1"}},
				{"key": "config:db", "value": map[string]string{"setting": "value2"}},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	results, err := client.KVQuery("config:*", false)
	if err != nil {
		t.Fatalf("KVQuery failed: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("KVQuery returned %d results, want 2", len(results))
	}
}

func TestGetTransactionStatusSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/transactions/tx_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"state":            "Active",
				"operations_count": 2,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	status, err := client.GetTransactionStatus("tx_123")
	if err != nil {
		t.Fatalf("GetTransactionStatus failed: %v", err)
	}
	if status["state"] != "Active" {
		t.Errorf("GetTransactionStatus state = %v, want Active", status["state"])
	}
	if status["operations_count"] != float64(2) {
		t.Errorf("GetTransactionStatus operations_count = %v, want 2", status["operations_count"])
	}
}

func TestUpdateFunctionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/functions/func_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":    "func_123",
				"label": "updated_function",
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	fn_ := UserFunction{
		Label: "updated_function",
		Name:  "updated_function",
		Functions: []FunctionStageConfig{
			StageFindAll("users"),
		},
	}
	err := client.UpdateFunction("func_123", fn_)
	if err != nil {
		t.Errorf("UpdateFunction failed: %v", err)
	}
}

func TestBranchChatSessionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/branch": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"chat_id":       "chat_456",
				"branched_from": "chat_123",
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	request := CreateChatSessionRequest{
		LLMProvider: "openai",
	}
	result, err := client.BranchChatSession(request)
	if err != nil {
		t.Fatalf("BranchChatSession failed: %v", err)
	}
	if result == nil {
		t.Error("BranchChatSession returned nil")
	}
}

func TestMergeChatSessionsSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/merge": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"chat_id": "chat_123",
				"merged":  true,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	request := MergeSessionsRequest{
		SourceChatIDs: []string{"chat_456"},
		TargetChatID:  "chat_123",
	}
	result, err := client.MergeChatSessions(request)
	if err != nil {
		t.Fatalf("MergeChatSessions failed: %v", err)
	}
	if result == nil {
		t.Error("MergeChatSessions returned nil")
	}
}

func TestUpdateChatSessionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/chat/chat_123": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"chat_id": "chat_123",
				"updated": true,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	title := "New Title"
	request := UpdateSessionRequest{Title: &title}
	result, err := client.UpdateChatSession("chat_123", request)
	if err != nil {
		t.Fatalf("UpdateChatSession failed: %v", err)
	}
	if result == nil {
		t.Error("UpdateChatSession returned nil")
	}
}

func TestGetChatSessionMessagesSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/chat/chat_123/messages": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"messages": []map[string]interface{}{
					{"id": "msg_1", "role": "user", "content": "Hello"},
					{"id": "msg_2", "role": "assistant", "content": "Hi there"},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.GetChatSessionMessages("chat_123", nil)
	if err != nil {
		t.Fatalf("GetChatSessionMessages failed: %v", err)
	}
	if result == nil {
		t.Error("GetChatSessionMessages returned nil")
	}
}

func TestDeleteChatMessageSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/chat/chat_123/messages/msg_001": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.DeleteChatMessage("chat_123", "msg_001")
	if err != nil {
		t.Errorf("DeleteChatMessage failed: %v", err)
	}
}

func TestUpdateChatMessageSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/chat/chat_123/messages/msg_001": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.UpdateChatMessage("chat_123", "msg_001", "Updated content")
	if err != nil {
		t.Errorf("UpdateChatMessage failed: %v", err)
	}
}

func TestRegenerateChatMessageSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/chat_123/messages/msg_001/regenerate": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"message_id": "msg_002",
				"content":    "Regenerated response",
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.RegenerateChatMessage("chat_123", "msg_001")
	if err != nil {
		t.Fatalf("RegenerateChatMessage failed: %v", err)
	}
	if result == nil {
		t.Error("RegenerateChatMessage returned nil")
	}
}

func TestToggleForgottenMessageSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PATCH /api/chat/chat_123/messages/msg_001/forgotten": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	err := client.ToggleForgottenMessage("chat_123", "msg_001", true)
	if err != nil {
		t.Errorf("ToggleForgottenMessage failed: %v", err)
	}
}

// ============================================================================
// Distinct Values Tests
// ============================================================================

func TestDistinctValuesSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/distinct/products/category": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(DistinctValuesResponse{
				Collection: "products",
				Field:      "category",
				Values:     []interface{}{"books", "electronics", "food"},
				Count:      3,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	resp, err := client.DistinctValues("products", "category", DistinctValuesQuery{})
	if err != nil {
		t.Fatalf("DistinctValues failed: %v", err)
	}
	if resp.Count != 3 {
		t.Errorf("DistinctValues count = %d, want 3", resp.Count)
	}
	if len(resp.Values) != 3 {
		t.Errorf("DistinctValues values len = %d, want 3", len(resp.Values))
	}
	if resp.Collection != "products" {
		t.Errorf("DistinctValues collection = %q, want %q", resp.Collection, "products")
	}
	if resp.Field != "category" {
		t.Errorf("DistinctValues field = %q, want %q", resp.Field, "category")
	}
}

func TestDistinctValuesEmpty(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/distinct/empty/tag": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(DistinctValuesResponse{
				Collection: "empty",
				Field:      "tag",
				Values:     []interface{}{},
				Count:      0,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	resp, err := client.DistinctValues("empty", "tag", DistinctValuesQuery{})
	if err != nil {
		t.Fatalf("DistinctValues failed: %v", err)
	}
	if resp.Count != 0 {
		t.Errorf("DistinctValues count = %d, want 0", resp.Count)
	}
}

func TestDistinctValuesWithFilter(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/distinct/orders/status": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("Failed to decode request body: %v", err)
			}
			if body["filter"] == nil {
				t.Errorf("Expected filter in request body, got nil")
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(DistinctValuesResponse{
				Collection: "orders",
				Field:      "status",
				Values:     []interface{}{"active", "pending"},
				Count:      2,
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	query := DistinctValuesQuery{
		Filter: map[string]interface{}{
			"type": "Condition",
			"content": map[string]interface{}{
				"field": "region", "operator": "Eq", "value": "us",
			},
		},
	}
	resp, err := client.DistinctValues("orders", "status", query)
	if err != nil {
		t.Fatalf("DistinctValues failed: %v", err)
	}
	if resp.Count != 2 {
		t.Errorf("DistinctValues count = %d, want 2", resp.Count)
	}
}

func TestDistinctValuesServerError(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/distinct/bad/field": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"internal error"}`))
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.DistinctValues("bad", "field", DistinctValuesQuery{})
	if err == nil {
		t.Error("Expected error from server error, got nil")
	}
}

// ============================================================================
// RawCompletion Tests
// ============================================================================

func TestRawCompletionSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/complete": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(RawCompletionResponse{
				Content: "The answer is 42.",
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	resp, err := client.RawCompletion(RawCompletionRequest{
		SystemPrompt: "You are a helpful assistant.",
		Message:      "What is the answer?",
	})
	if err != nil {
		t.Fatalf("RawCompletion failed: %v", err)
	}
	if resp.Content != "The answer is 42." {
		t.Errorf("RawCompletion content = %q, want %q", resp.Content, "The answer is 42.")
	}
}

func TestRawCompletionWithOptionalFields(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/complete": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["provider"] != "openai" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["model"] != "gpt-4o" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(RawCompletionResponse{Content: "Response."})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	provider := "openai"
	model := "gpt-4o"
	maxTokens := 512
	client := createTestClient(t, server)
	resp, err := client.RawCompletion(RawCompletionRequest{
		SystemPrompt: "System.",
		Message:      "User.",
		Provider:     &provider,
		Model:        &model,
		MaxTokens:    &maxTokens,
	})
	if err != nil {
		t.Fatalf("RawCompletion failed: %v", err)
	}
	if resp.Content != "Response." {
		t.Errorf("RawCompletion content = %q, want %q", resp.Content, "Response.")
	}
}

func TestRawCompletionServerError(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/complete": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"llm unavailable"}`))
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.RawCompletion(RawCompletionRequest{
		SystemPrompt: "S.",
		Message:      "M.",
	})
	if err == nil {
		t.Error("Expected error from server error, got nil")
	}
}

func TestRawCompletionStreamSuccess(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/complete/stream": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Accept") != "text/event-stream" {
				t.Errorf("Expected Accept: text/event-stream, got: %s", r.Header.Get("Accept"))
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintln(w, `data: {"token":"Hello"}`)
			fmt.Fprintln(w, `data: {"token":" world"}`)
			fmt.Fprintln(w, `data: {"content":"Hello world","done":true}`)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.RawCompletionStream(RawCompletionRequest{
		SystemPrompt: "System.",
		Message:      "User.",
	})
	if err != nil {
		t.Fatalf("RawCompletionStream failed: %v", err)
	}
	if result.Content != "Hello world" {
		t.Errorf("Expected 'Hello world', got '%s'", result.Content)
	}
}

func TestRawCompletionStreamTokenAccumulation(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/complete/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintln(w, `data: {"token":"chunk1"}`)
			fmt.Fprintln(w, `data: {"token":"chunk2"}`)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.RawCompletionStream(RawCompletionRequest{
		SystemPrompt: "S.",
		Message:      "M.",
	})
	if err != nil {
		t.Fatalf("RawCompletionStream failed: %v", err)
	}
	if result.Content != "chunk1chunk2" {
		t.Errorf("Expected 'chunk1chunk2', got '%s'", result.Content)
	}
}

func TestRawCompletionStreamError(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/complete/stream": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintln(w, `data: {"error":"LLM timeout"}`)
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.RawCompletionStream(RawCompletionRequest{
		SystemPrompt: "S.",
		Message:      "M.",
	})
	if err == nil {
		t.Error("Expected error from SSE error event, got nil")
	}
	if !strings.Contains(err.Error(), "LLM timeout") {
		t.Errorf("Expected error to contain 'LLM timeout', got: %s", err.Error())
	}
}

func TestRawCompletionStreamHTTPError(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/chat/complete/stream": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Unauthorized"))
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	_, err := client.RawCompletionStream(RawCompletionRequest{
		SystemPrompt: "S.",
		Message:      "M.",
	})
	if err == nil {
		t.Error("Expected error from 401 response, got nil")
	}
}

// ============================================================================
// Transaction Savepoint + Transactional Read Request-Shape Tests
// ============================================================================
//
// These tests assert the HTTP method, path (including url.PathEscape of the
// savepoint name), and query-param construction the client emits — not server
// behavior. They spin up a capturing server that records the exact escaped path
// and raw query string of the request so escaping/encoding can be verified.

// capturedRequest records the parts of an inbound request we assert on.
type capturedRequest struct {
	method      string
	escapedPath string // r.URL.EscapedPath() — reserved chars stay percent-encoded
	rawQuery    string // r.URL.RawQuery — undecoded query string
	queryValues url.Values
	body        []byte // raw request body bytes
}

// newCapturingServer returns a test server that handles the token exchange and
// records the first non-token request into *got, replying 200 with an empty
// JSON object so client unmarshalling succeeds.
func newCapturingServer(t *testing.T, got *capturedRequest) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-jwt-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Unauthorized"))
			return
		}
		got.method = r.Method
		got.escapedPath = r.URL.EscapedPath()
		got.rawQuery = r.URL.RawQuery
		got.queryValues = r.URL.Query()
		got.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		// Find (POST /api/find/<collection>) unmarshals into []Record, so reply
		// with an empty array there; every other path unmarshals into a single
		// object/map, so reply with an empty object.
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/find/") {
			_, _ = w.Write([]byte("[]"))
		} else {
			_, _ = w.Write([]byte("{}"))
		}
	}))
}

func TestCreateSavepointRequestShape(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	if err := client.CreateSavepoint("tx_123", "sp1"); err != nil {
		t.Fatalf("CreateSavepoint failed: %v", err)
	}

	// CreateSavepoint POSTs to .../savepoints with the name in the JSON body,
	// NOT in the path — so the path has no per-name escaping concern here.
	if got.method != "POST" {
		t.Errorf("CreateSavepoint method = %q, want POST", got.method)
	}
	wantPath := "/api/transactions/tx_123/savepoints"
	if got.escapedPath != wantPath {
		t.Errorf("CreateSavepoint path = %q, want %q", got.escapedPath, wantPath)
	}
}

func TestListUserFunctionsEncodesReservedCharsInTags(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	// A tag containing query-reserved characters must be percent-encoded, not
	// sent as separate repeated `tag` values. The capturing server's "{}" body won't unmarshal into
	// []UserFunction, so we ignore the result and assert only on the captured
	// query — which is recorded before the response is written.
	_, _ = client.ListUserFunctions([]string{"a&injected=1", "b"})

	if got.escapedPath != "/api/functions" {
		t.Errorf("path = %q, want /api/functions", got.escapedPath)
	}
	if v := got.queryValues["tag"]; strings.Join(v, "|") != "a&injected=1|b" {
		t.Errorf("tag values = %q, want %q", v, []string{"a&injected=1", "b"})
	}
	if got.queryValues.Has("injected") {
		t.Errorf("reserved chars leaked a smuggled query param: injected=%q", got.queryValues.Get("injected"))
	}
}

func TestListFunctionsEncodesReservedCharsInTags(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	// ListFunctions applies the same repeated tag encoding as ListUserFunctions, so
	// tags containing query-reserved characters must round-trip intact and not
	// smuggle an extra query param. The capturing server's "{}" body won't
	// unmarshal into []UserFunction, so we ignore the result and assert only on
	// the captured query.
	_, _ = client.ListFunctions([]string{"a&injected=1", "b"})

	if got.escapedPath != "/api/functions" {
		t.Errorf("path = %q, want /api/functions", got.escapedPath)
	}
	if v := got.queryValues["tag"]; strings.Join(v, "|") != "a&injected=1|b" {
		t.Errorf("tag values = %q, want %q", v, []string{"a&injected=1", "b"})
	}
	if got.queryValues.Has("injected") {
		t.Errorf("reserved chars leaked a smuggled query param: injected=%q", got.queryValues.Get("injected"))
	}
}

func TestRollbackToSavepointRequestShape(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	if err := client.RollbackToSavepoint("tx_123", "sp1"); err != nil {
		t.Fatalf("RollbackToSavepoint failed: %v", err)
	}

	if got.method != "POST" {
		t.Errorf("RollbackToSavepoint method = %q, want POST", got.method)
	}
	wantPath := "/api/transactions/tx_123/savepoints/sp1/rollback"
	if got.escapedPath != wantPath {
		t.Errorf("RollbackToSavepoint path = %q, want %q", got.escapedPath, wantPath)
	}
}

// TestRollbackToSavepointEscapesName proves a savepoint name containing reserved
// characters (slash + space) is url.PathEscape'd into the path so it can't break
// out of the .../savepoints/<name>/rollback segment.
func TestRollbackToSavepointEscapesName(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	name := "a/b c"
	if err := client.RollbackToSavepoint("tx_123", name); err != nil {
		t.Fatalf("RollbackToSavepoint failed: %v", err)
	}

	if got.method != "POST" {
		t.Errorf("method = %q, want POST", got.method)
	}
	// url.PathEscape("a/b c") == "a%2Fb%20c". The escaped path must carry the
	// percent-encoded form so the slash is NOT a path separator.
	wantEscaped := "/api/transactions/tx_123/savepoints/" + url.PathEscape(name) + "/rollback"
	if got.escapedPath != wantEscaped {
		t.Errorf("escaped path = %q, want %q", got.escapedPath, wantEscaped)
	}
	if !strings.Contains(got.escapedPath, "a%2Fb%20c") {
		t.Errorf("escaped path %q does not contain percent-encoded name a%%2Fb%%20c", got.escapedPath)
	}
	// The server's decoded path segment must round-trip back to the raw name.
	wantDecodedPath := "/api/transactions/tx_123/savepoints/" + name + "/rollback"
	if decoded, err := url.PathUnescape(got.escapedPath); err != nil {
		t.Errorf("path unescape failed: %v", err)
	} else if decoded != wantDecodedPath {
		t.Errorf("decoded path = %q, want %q", decoded, wantDecodedPath)
	}
}

// TestSavepointEscapesTransactionID proves the transactionID path segment is
// url.PathEscape'd in every savepoint method, so a transaction ID containing
// reserved characters cannot break out of its path segment (defense-in-depth:
// server-issued IDs are UUIDs today, but the client must not assume that).
func TestSavepointEscapesTransactionID(t *testing.T) {
	txID := "tx/a b"
	escTx := url.PathEscape(txID) // "tx%2Fa%20b"

	cases := []struct {
		name       string
		call       func(c *Client) error
		wantPath   string
		wantMethod string
	}{
		{
			name:       "CreateSavepoint",
			call:       func(c *Client) error { return c.CreateSavepoint(txID, "sp1") },
			wantPath:   "/api/transactions/" + escTx + "/savepoints",
			wantMethod: "POST",
		},
		{
			name:       "RollbackToSavepoint",
			call:       func(c *Client) error { return c.RollbackToSavepoint(txID, "sp1") },
			wantPath:   "/api/transactions/" + escTx + "/savepoints/sp1/rollback",
			wantMethod: "POST",
		},
		{
			name:       "ReleaseSavepoint",
			call:       func(c *Client) error { return c.ReleaseSavepoint(txID, "sp1") },
			wantPath:   "/api/transactions/" + escTx + "/savepoints/sp1",
			wantMethod: "DELETE",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			server := newCapturingServer(t, &got)
			defer server.Close()

			client := createTestClient(t, server)
			if err := tc.call(client); err != nil {
				t.Fatalf("%s failed: %v", tc.name, err)
			}
			if got.method != tc.wantMethod {
				t.Errorf("%s method = %q, want %q", tc.name, got.method, tc.wantMethod)
			}
			if got.escapedPath != tc.wantPath {
				t.Errorf("%s path = %q, want %q", tc.name, got.escapedPath, tc.wantPath)
			}
			if !strings.Contains(got.escapedPath, "tx%2Fa%20b") {
				t.Errorf("%s path %q does not contain percent-encoded tx id tx%%2Fa%%20b", tc.name, got.escapedPath)
			}
		})
	}
}

// TestTransactionLifecycleEscapesTransactionID proves the transaction-lifecycle
// methods (status / commit / rollback) also url.PathEscape the transactionID,
// matching the savepoint methods above, so a reserved character can't break out
// of its path segment.
func TestTransactionLifecycleEscapesTransactionID(t *testing.T) {
	txID := "tx/a b"
	escTx := url.PathEscape(txID) // "tx%2Fa%20b"

	cases := []struct {
		name       string
		call       func(c *Client) error
		wantPath   string
		wantMethod string
	}{
		{
			name:       "GetTransactionStatus",
			call:       func(c *Client) error { _, err := c.GetTransactionStatus(txID); return err },
			wantPath:   "/api/transactions/" + escTx,
			wantMethod: "GET",
		},
		{
			name:       "CommitTransaction",
			call:       func(c *Client) error { return c.CommitTransaction(txID) },
			wantPath:   "/api/transactions/" + escTx + "/commit",
			wantMethod: "POST",
		},
		{
			name:       "RollbackTransaction",
			call:       func(c *Client) error { return c.RollbackTransaction(txID) },
			wantPath:   "/api/transactions/" + escTx + "/rollback",
			wantMethod: "POST",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedRequest
			server := newCapturingServer(t, &got)
			defer server.Close()

			client := createTestClient(t, server)
			if err := tc.call(client); err != nil {
				t.Fatalf("%s failed: %v", tc.name, err)
			}
			if got.method != tc.wantMethod {
				t.Errorf("%s method = %q, want %q", tc.name, got.method, tc.wantMethod)
			}
			if got.escapedPath != tc.wantPath {
				t.Errorf("%s path = %q, want %q", tc.name, got.escapedPath, tc.wantPath)
			}
			if !strings.Contains(got.escapedPath, "tx%2Fa%20b") {
				t.Errorf("%s path %q does not contain percent-encoded tx id tx%%2Fa%%20b", tc.name, got.escapedPath)
			}
		})
	}
}

func TestReleaseSavepointRequestShape(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	if err := client.ReleaseSavepoint("tx_123", "sp1"); err != nil {
		t.Fatalf("ReleaseSavepoint failed: %v", err)
	}

	if got.method != "DELETE" {
		t.Errorf("ReleaseSavepoint method = %q, want DELETE", got.method)
	}
	wantPath := "/api/transactions/tx_123/savepoints/sp1"
	if got.escapedPath != wantPath {
		t.Errorf("ReleaseSavepoint path = %q, want %q", got.escapedPath, wantPath)
	}
}

// TestReleaseSavepointEscapesName proves ReleaseSavepoint url.PathEscape's a
// reserved-char savepoint name into the DELETE path.
func TestReleaseSavepointEscapesName(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	name := "a/b c"
	if err := client.ReleaseSavepoint("tx_123", name); err != nil {
		t.Fatalf("ReleaseSavepoint failed: %v", err)
	}

	if got.method != "DELETE" {
		t.Errorf("method = %q, want DELETE", got.method)
	}
	wantEscaped := "/api/transactions/tx_123/savepoints/" + url.PathEscape(name)
	if got.escapedPath != wantEscaped {
		t.Errorf("escaped path = %q, want %q", got.escapedPath, wantEscaped)
	}
	if !strings.Contains(got.escapedPath, "a%2Fb%20c") {
		t.Errorf("escaped path %q does not contain percent-encoded name a%%2Fb%%20c", got.escapedPath)
	}
}

func TestFindWithTransactionIDQueryParam(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	txID := "tx_abc"
	_, err := client.Find("users", map[string]interface{}{"limit": 10}, FindOptions{
		TransactionId: &txID,
	})
	if err != nil {
		t.Fatalf("Find failed: %v", err)
	}

	if got.method != "POST" {
		t.Errorf("Find method = %q, want POST", got.method)
	}
	if got.escapedPath != "/api/find/users" {
		t.Errorf("Find path = %q, want /api/find/users", got.escapedPath)
	}
	if v := got.queryValues.Get("transaction_id"); v != txID {
		t.Errorf("transaction_id query param = %q, want %q", v, txID)
	}
	if !strings.Contains(got.rawQuery, "transaction_id="+txID) {
		t.Errorf("raw query %q missing transaction_id=%s", got.rawQuery, txID)
	}
}

// Batch ops must forward transaction_id as a query param so a caller can stage
// batch writes into an MVCC transaction (server batch handlers read
// query_params.transaction_id). Previously the field was declared on the
// Batch*Options structs but never sent — a silent no-op.
func TestBatchOpsWithTransactionIDQueryParam(t *testing.T) {
	txID := "tx_batch"

	t.Run("BatchInsert", func(t *testing.T) {
		var got capturedRequest
		server := newCapturingServer(t, &got)
		defer server.Close()
		client := createTestClient(t, server)
		if _, err := client.BatchInsert("users", []Record{{"name": "a"}},
			BatchInsertOptions{TransactionId: &txID}); err != nil {
			t.Fatalf("BatchInsert failed: %v", err)
		}
		if got.escapedPath != "/api/batch/insert/users" {
			t.Errorf("path = %q", got.escapedPath)
		}
		if v := got.queryValues.Get("transaction_id"); v != txID {
			t.Errorf("transaction_id = %q, want %q", v, txID)
		}
	})

	t.Run("BatchUpdate", func(t *testing.T) {
		var got capturedRequest
		server := newCapturingServer(t, &got)
		defer server.Close()
		client := createTestClient(t, server)
		if _, err := client.BatchUpdate("users", map[string]Record{"id1": {"name": "b"}},
			BatchUpdateOptions{TransactionId: &txID}); err != nil {
			t.Fatalf("BatchUpdate failed: %v", err)
		}
		if got.escapedPath != "/api/batch/update/users" {
			t.Errorf("path = %q", got.escapedPath)
		}
		if v := got.queryValues.Get("transaction_id"); v != txID {
			t.Errorf("transaction_id = %q, want %q", v, txID)
		}
	})

	t.Run("BatchDelete", func(t *testing.T) {
		var got capturedRequest
		server := newCapturingServer(t, &got)
		defer server.Close()
		client := createTestClient(t, server)
		if _, err := client.BatchDelete("users", []string{"id1"},
			BatchDeleteOptions{TransactionId: &txID}); err != nil {
			t.Fatalf("BatchDelete failed: %v", err)
		}
		if got.escapedPath != "/api/batch/delete/users" {
			t.Errorf("path = %q", got.escapedPath)
		}
		if v := got.queryValues.Get("transaction_id"); v != txID {
			t.Errorf("transaction_id = %q, want %q", v, txID)
		}
	})
}

func TestFindWithoutTransactionIDHasNoQueryParam(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	if _, err := client.Find("users", map[string]interface{}{"limit": 10}); err != nil {
		t.Fatalf("Find failed: %v", err)
	}

	if got.rawQuery != "" {
		t.Errorf("Find without transaction emitted query %q, want empty", got.rawQuery)
	}
}

// TestFindHonorsAllFindOptions verifies every FindOptions field reaches the
// request: the body fields land in the FindBody (overriding the query argument),
// and TransactionId is sent as a query parameter rather than in the body.
func TestFindHonorsAllFindOptions(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)

	limit := 25
	skip := 5
	bypassCache := true
	bypassRipple := false
	txID := "tx_opts"
	filter := map[string]interface{}{
		"type":    "Condition",
		"content": map[string]interface{}{"field": "age", "operator": "Gt", "value": 18},
	}
	sort := map[string]interface{}{"name": "asc"}
	join := map[string]interface{}{"collection": "orders"}

	// The query argument carries a limit that FindOptions must override.
	_, err := client.Find("users", map[string]interface{}{"limit": 999}, FindOptions{
		Filter:        filter,
		Sort:          sort,
		Limit:         &limit,
		Skip:          &skip,
		Join:          join,
		BypassCache:   &bypassCache,
		BypassRipple:  &bypassRipple,
		SelectFields:  []string{"name", "email"},
		ExcludeFields: []string{"secret"},
		TransactionId: &txID,
	})
	if err != nil {
		t.Fatalf("Find failed: %v", err)
	}

	if got.method != "POST" {
		t.Errorf("method = %q, want POST", got.method)
	}
	if got.escapedPath != "/api/find/users" {
		t.Errorf("path = %q, want /api/find/users", got.escapedPath)
	}
	// transaction_id is a query param.
	if v := got.queryValues.Get("transaction_id"); v != txID {
		t.Errorf("transaction_id query param = %q, want %q", v, txID)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(got.body, &body); err != nil {
		t.Fatalf("request body is not JSON: %v (body=%s)", err, got.body)
	}

	// FindOptions.Limit must override the query argument's limit (999 -> 25).
	if body["limit"] != float64(limit) {
		t.Errorf("body limit = %v, want %d (FindOptions must override the query arg)", body["limit"], limit)
	}
	if body["skip"] != float64(skip) {
		t.Errorf("body skip = %v, want %d", body["skip"], skip)
	}
	if body["bypass_cache"] != true {
		t.Errorf("body bypass_cache = %v, want true", body["bypass_cache"])
	}
	// bypass_ripple is a query param now (like every other method), not the body.
	if _, present := body["bypass_ripple"]; present {
		t.Error("bypass_ripple must be a query param, not in the FindBody")
	}
	if v := got.queryValues.Get("bypass_ripple"); v != "false" {
		t.Errorf("bypass_ripple query param = %q, want \"false\"", v)
	}
	for _, key := range []string{"filter", "sort", "join"} {
		if _, ok := body[key]; !ok {
			t.Errorf("body missing %q", key)
		}
	}
	assertStringSlice(t, body, "select_fields", []string{"name", "email"})
	assertStringSlice(t, body, "exclude_fields", []string{"secret"})

	// transaction_id must NOT be in the body — it is a query param only.
	if _, ok := body["transaction_id"]; ok {
		t.Error("transaction_id must be a query param, not in the request body")
	}
}

// TestFindHoistsBypassRippleFromQueryObject verifies that bypass_ripple carried
// on the query object (as QueryBuilder.BypassRipple() builds) is hoisted out of
// the body and sent as a query param — never in the FindBody.
func TestFindHoistsBypassRippleFromQueryObject(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()
	client := createTestClient(t, server)

	if _, err := client.Find("users", map[string]interface{}{"limit": 5, "bypass_ripple": true}); err != nil {
		t.Fatalf("Find failed: %v", err)
	}

	if v := got.queryValues.Get("bypass_ripple"); v != "true" {
		t.Errorf("bypass_ripple query param = %q, want \"true\"", v)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(got.body, &body); err != nil {
		t.Fatalf("body not JSON: %v (body=%s)", err, got.body)
	}
	if _, present := body["bypass_ripple"]; present {
		t.Error("bypass_ripple must be hoisted out of the FindBody")
	}
	if body["limit"] != float64(5) {
		t.Errorf("body limit = %v, want 5", body["limit"])
	}
}

func assertStringSlice(t *testing.T, body map[string]interface{}, key string, want []string) {
	t.Helper()
	raw, ok := body[key].([]interface{})
	if !ok {
		t.Errorf("body[%q] = %v, want a string array", key, body[key])
		return
	}
	if len(raw) != len(want) {
		t.Errorf("body[%q] len = %d, want %d", key, len(raw), len(want))
		return
	}
	for i, w := range want {
		if raw[i] != w {
			t.Errorf("body[%q][%d] = %v, want %q", key, i, raw[i], w)
		}
	}
}

// TestFindNonMapQueryPassThrough verifies Find sends the caller's query
// unchanged when no FindOptions body field needs to override it — so a non-map
// (struct) query is not forced through a map, and a TransactionId-only call
// (TransactionId is a query param, not a body field) still passes the query
// through verbatim.
func TestFindNonMapQueryPassThrough(t *testing.T) {
	type structQuery struct {
		Limit int `json:"limit"`
	}

	t.Run("no options", func(t *testing.T) {
		var got capturedRequest
		server := newCapturingServer(t, &got)
		defer server.Close()
		client := createTestClient(t, server)

		if _, err := client.Find("users", structQuery{Limit: 7}); err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		var body map[string]interface{}
		if err := json.Unmarshal(got.body, &body); err != nil {
			t.Fatalf("body not JSON: %v (body=%s)", err, got.body)
		}
		if body["limit"] != float64(7) {
			t.Errorf("body limit = %v, want 7", body["limit"])
		}
		if got.rawQuery != "" {
			t.Errorf("unexpected query string %q", got.rawQuery)
		}
	})

	t.Run("transaction id only still passes query through", func(t *testing.T) {
		var got capturedRequest
		server := newCapturingServer(t, &got)
		defer server.Close()
		client := createTestClient(t, server)

		txID := "tx_1"
		if _, err := client.Find("users", structQuery{Limit: 7}, FindOptions{TransactionId: &txID}); err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if v := got.queryValues.Get("transaction_id"); v != txID {
			t.Errorf("transaction_id query param = %q, want %q", v, txID)
		}
		var body map[string]interface{}
		if err := json.Unmarshal(got.body, &body); err != nil {
			t.Fatalf("body not JSON: %v (body=%s)", err, got.body)
		}
		if body["limit"] != float64(7) {
			t.Errorf("body limit = %v, want 7 (query must pass through)", body["limit"])
		}
		if _, ok := body["transaction_id"]; ok {
			t.Error("transaction_id must be a query param, not in the body")
		}
	})
}

// TestFindStructQueryUsesMsgpackTagsInMessagePackMode verifies that when a
// FindOptions body field forces a non-map (struct) query to be materialized into
// a map, the conversion uses the SAME codec as the request body. On a MessagePack
// find the struct's msgpack tags must be honored, not silently replaced by its
// json tags (which would send wrong field names to the server).
func TestFindStructQueryUsesMsgpackTagsInMessagePackMode(t *testing.T) {
	// Distinct msgpack vs json tags so the captured body reveals which codec ran.
	type structQuery struct {
		Marker int `msgpack:"mp_marker" json:"json_marker"`
	}

	var captured []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			mockTokenHandler(t)(w, r)
			return
		}
		captured, _ = io.ReadAll(r.Body)
		// The MessagePack client decodes the /api/find response via msgpack, so
		// reply with a MessagePack-encoded empty record array.
		w.Header().Set("Content-Type", "application/msgpack")
		resp, _ := msgpack.Marshal([]Record{})
		_, _ = w.Write(resp)
	}))
	defer server.Close()

	client, err := NewClientWithConfig(ClientConfig{
		BaseURL: server.URL,
		APIKey:  "test-api-key",
		Timeout: 60 * time.Second,
		Format:  MessagePack,
	})
	if err != nil {
		t.Fatalf("NewClientWithConfig failed: %v", err)
	}

	// A FindOptions body field forces the struct→map merge path.
	limit := 25
	if _, err := client.Find("users", structQuery{Marker: 7}, FindOptions{Limit: &limit}); err != nil {
		t.Fatalf("Find failed: %v", err)
	}

	var body map[string]interface{}
	if err := msgpack.Unmarshal(captured, &body); err != nil {
		t.Fatalf("request body is not MessagePack: %v (body=%x)", err, captured)
	}
	if _, ok := body["mp_marker"]; !ok {
		t.Errorf("struct query must convert via msgpack tags: want key \"mp_marker\", got %v", body)
	}
	if _, ok := body["json_marker"]; ok {
		t.Error("json tag \"json_marker\" must not appear — the wrong codec was used for struct→map")
	}
}

func TestFindByIDWithTransactionIDQueryParam(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	txID := "tx_xyz"
	_, err := client.FindByID("users", "user_1", FindByIDOptions{
		TransactionId: &txID,
	})
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}

	if got.method != "GET" {
		t.Errorf("FindByID method = %q, want GET", got.method)
	}
	if got.escapedPath != "/api/find/users/user_1" {
		t.Errorf("FindByID path = %q, want /api/find/users/user_1", got.escapedPath)
	}
	if v := got.queryValues.Get("transaction_id"); v != txID {
		t.Errorf("transaction_id query param = %q, want %q", v, txID)
	}
}

// TestFindByIDBypassRippleWithTransactionID asserts bypass_ripple is sent as a
// GET query param and rides alongside transaction_id when both are set on the
// transactional read path. Mirrors how the non-transactional read carries
// bypass_ripple (a GET query param). Previously FindByIDOptions had no
// BypassRipple field, so a Go caller could not express it at all.
func TestFindByIDBypassRippleWithTransactionID(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	txID := "tx_br"
	bypass := true
	_, err := client.FindByID("users", "user_1", FindByIDOptions{
		BypassRipple:  &bypass,
		TransactionId: &txID,
	})
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}

	if got.method != "GET" {
		t.Errorf("method = %q, want GET", got.method)
	}
	if got.escapedPath != "/api/find/users/user_1" {
		t.Errorf("path = %q, want /api/find/users/user_1", got.escapedPath)
	}
	if v := got.queryValues.Get("bypass_ripple"); v != "true" {
		t.Errorf("bypass_ripple query param = %q, want %q", v, "true")
	}
	if v := got.queryValues.Get("transaction_id"); v != txID {
		t.Errorf("transaction_id query param = %q, want %q", v, txID)
	}
}

// TestFindByIDBypassRippleFalse asserts an explicit BypassRipple:false is sent
// as bypass_ripple=false (not omitted), since the field is a *bool.
func TestFindByIDBypassRippleFalse(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	bypass := false
	_, err := client.FindByID("users", "user_1", FindByIDOptions{
		BypassRipple: &bypass,
	})
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}

	if v := got.queryValues.Get("bypass_ripple"); v != "false" {
		t.Errorf("bypass_ripple query param = %q, want %q", v, "false")
	}
}

// TestFindByIDProjectionCommaJoined asserts select_fields/exclude_fields are
// encoded as a single comma-joined value (FindByID joins them with strings.Join),
// not as repeated params, and that the transaction_id rides alongside them.
func TestFindByIDProjectionCommaJoined(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	txID := "tx_proj"
	_, err := client.FindByID("users", "user_1", FindByIDOptions{
		SelectFields:  []string{"name", "email"},
		ExcludeFields: []string{"secret", "internal"},
		TransactionId: &txID,
	})
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}

	if got.method != "GET" {
		t.Errorf("method = %q, want GET", got.method)
	}
	if got.escapedPath != "/api/find/users/user_1" {
		t.Errorf("path = %q, want /api/find/users/user_1", got.escapedPath)
	}
	// strings.Join with "," — a single value, not repeated query keys.
	if sel := got.queryValues["select_fields"]; len(sel) != 1 || sel[0] != "name,email" {
		t.Errorf("select_fields = %v, want exactly [\"name,email\"]", sel)
	}
	if exc := got.queryValues["exclude_fields"]; len(exc) != 1 || exc[0] != "secret,internal" {
		t.Errorf("exclude_fields = %v, want exactly [\"secret,internal\"]", exc)
	}
	if v := got.queryValues.Get("transaction_id"); v != txID {
		t.Errorf("transaction_id = %q, want %q", v, txID)
	}
	// The comma must be percent-encoded in the raw query (url.Values.Encode).
	if !strings.Contains(got.rawQuery, "select_fields=name%2Cemail") {
		t.Errorf("raw query %q missing select_fields=name%%2Cemail", got.rawQuery)
	}
}

// TestFindEscapesCollectionPathSegment verifies Find percent-encodes the
// collection in the path, so reserved characters can't break routing or inject
// into the URL.
func TestFindEscapesCollectionPathSegment(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()
	client := createTestClient(t, server)

	if _, err := client.Find("odd coll/name", map[string]interface{}{"limit": 1}); err != nil {
		t.Fatalf("Find failed: %v", err)
	}
	if want := "/api/find/odd%20coll%2Fname"; got.escapedPath != want {
		t.Errorf("Find path = %q, want %q", got.escapedPath, want)
	}
}

// TestFindByIDEscapesPathSegments verifies FindByID percent-encodes BOTH the
// collection and id path segments.
func TestFindByIDEscapesPathSegments(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()
	client := createTestClient(t, server)

	if _, err := client.FindByID("odd coll", "id/with space"); err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}
	if want := "/api/find/odd%20coll/id%2Fwith%20space"; got.escapedPath != want {
		t.Errorf("FindByID path = %q, want %q", got.escapedPath, want)
	}
}

func TestFindByIDNoOptionsHasNoQueryParam(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)
	if _, err := client.FindByID("users", "user_1"); err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}

	if got.rawQuery != "" {
		t.Errorf("FindByID without options emitted query %q, want empty", got.rawQuery)
	}
}

// TestCountDocumentsRefusesAResponseWithoutAnIntegerCount pins that a count
// response whose count is missing, null, a string or a fraction is an error,
// never a count of 0. Control: an integer count is returned.
func TestCountDocumentsRefusesAResponseWithoutAnIntegerCount(t *testing.T) {
	for _, body := range []string{`{}`, `{"count":null}`, `{"count":"5"}`, `{"count":2.5}`} {
		t.Run(body, func(t *testing.T) {
			var paths []string
			var bodies []map[string]interface{}
			server := createTestServer(t, map[string]http.HandlerFunc{
				"POST /api/count/users": countHandler(t, http.StatusOK, body, &paths, &bodies),
			})
			defer server.Close()
			client := createTestClient(t, server)
			count, err := client.CountDocuments("users")
			if err == nil {
				t.Fatalf("a response of %s returned a count of %d", body, count)
			}
		})
	}

	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": countHandler(t, http.StatusOK, `{"count":7}`, &paths, &bodies),
	})
	defer server.Close()
	client := createTestClient(t, server)
	if count, err := client.CountDocuments("users"); err != nil || count != 7 {
		t.Fatalf("control: got %d, %v; want 7", count, err)
	}
}

// TestCountDocumentsInRedactionModeCarriesNoServerText pins that a count
// response without a count is reported without the server's text when errors
// are redacted.
func TestCountDocumentsInRedactionModeCarriesNoServerText(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": countHandler(t, http.StatusOK, `{"secret_marker":1}`, &paths, &bodies),
	})
	defer server.Close()
	client := createTestClient(t, server)
	client.redactErrors = true
	_, err := client.CountDocuments("users")
	if err == nil {
		t.Fatal("a response without a count was accepted")
	}
	if strings.Contains(err.Error(), "secret_marker") {
		t.Fatalf("the redacted error carries server text: %v", err)
	}
}

// TestCountDocumentsUsesJSONForAMessagePackClient pins that the count route is
// always sent and read as JSON, even by a client whose format is MessagePack.
func TestCountDocumentsUsesJSONForAMessagePackClient(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			countHandler(t, http.StatusOK, `{"count":3}`, &paths, &bodies)(w, r)
		},
	})
	defer server.Close()
	client, err := NewClientWithConfig(ClientConfig{
		BaseURL:     server.URL,
		APIKey:      "test-api-key",
		ShouldRetry: false,
		Timeout:     5 * time.Second,
		Format:      MessagePack,
	})
	if err != nil {
		t.Fatal(err)
	}
	if count, err := client.CountDocuments("users"); err != nil || count != 3 {
		t.Fatalf("got %d, %v; want 3", count, err)
	}
}

// TestCountDocumentsInRedactionModeHidesAnUndecodableBody pins that a count answer that is not
// JSON is reported without the decoder's message, which quotes the offending byte, when errors
// are redacted. Control: an unredacted client still returns the decoding error.
func TestCountDocumentsInRedactionModeHidesAnUndecodableBody(t *testing.T) {
	var paths []string
	var bodies []map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/count/users": countHandler(t, http.StatusOK, `<secret_marker>`, &paths, &bodies),
	})
	defer server.Close()
	client := createTestClient(t, server)

	_, err := client.CountDocuments("users")
	if err == nil || !strings.Contains(err.Error(), "invalid character") {
		t.Fatalf("control: an unredacted client returned %v, want the decoding error", err)
	}

	client.redactErrors = true
	_, err = client.CountDocuments("users")
	if err == nil {
		t.Fatal("a response that is not JSON was accepted")
	}
	if got := err.Error(); got != "count response could not be decoded" {
		t.Fatalf("the redacted error is %q, want the fixed message", got)
	}
}

// TestMessagePackErrorBodyIsDecoded pins the error a MessagePack error body
// yields: the server's message as JSON text, not undecodable bytes
// (ekoDB/ekodb-client-go#122). Control: a JSON error body is kept as it is.
func TestMessagePackErrorBodyIsDecoded(t *testing.T) {
	packed, err := msgpack.Marshal(map[string]interface{}{"error": "Field 'age' must be an Integer"})
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	notAMap, err := msgpack.Marshal("just a string")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	for _, tc := range []struct {
		name        string
		contentType string
		body        []byte
		want        string
	}{
		{"MessagePack", "application/msgpack", packed, `{"error":"Field 'age' must be an Integer"}`},
		{"MessagePack with a charset", "application/msgpack; charset=binary", packed, `{"error":"Field 'age' must be an Integer"}`},
		{"MessagePack in another letter case", "Application/X-MsgPack", packed, `{"error":"Field 'age' must be an Integer"}`},
		{"JSON", "application/json", []byte(`{"error":"bad filter"}`), `{"error":"bad filter"}`},
		{"malformed MessagePack", "application/msgpack", []byte{0xc1, 0xff}, "\xc1\xff"},
		{"MessagePack that is not a map", "application/msgpack", notAMap, string(notAMap)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := createTestServer(t, map[string]http.HandlerFunc{
				"POST /api/insert/users": func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", tc.contentType)
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write(tc.body)
				},
			})
			defer server.Close()
			client := createTestClient(t, server)

			_, err := client.Insert("users", Record{"name": "Alice"})
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("expected an *HTTPError, got %T: %v", err, err)
			}
			if httpErr.StatusCode != http.StatusBadRequest || httpErr.Message != tc.want {
				t.Fatalf("got %d %q, want 400 %q", httpErr.StatusCode, httpErr.Message, tc.want)
			}
		})
	}
}

// A client that redacts remote errors still answers with its fixed message when the failed
// response is MessagePack: the body is decoded first, and nothing of it reaches the error.
func TestMessagePackErrorBodyIsRedactedInRedactedMode(t *testing.T) {
	packed, err := msgpack.Marshal(map[string]interface{}{"error": "secret detail"})
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/insert/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/msgpack")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(packed)
		},
	})
	defer server.Close()
	client := createTestClient(t, server)
	client.redactErrors = true

	_, err = client.Insert("users", Record{"name": "Alice"})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected an *HTTPError, got %T: %v", err, err)
	}
	if httpErr.Message != "admin request failed" {
		t.Fatalf("Message = %q, want the redacted message", httpErr.Message)
	}
}

func TestKVSetSendsTTLInBodyWhenGiven(t *testing.T) {
	var body map[string]interface{}
	handlers := map[string]http.HandlerFunc{
		"POST /api/kv/set/session": func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"value": "token-1"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	if err := client.KVSet("session", "token-1", KVSetOptions{TTL: "1h"}); err != nil {
		t.Fatalf("KVSet with TTL failed: %v", err)
	}
	if body["value"] != "token-1" {
		t.Errorf("value = %v, want token-1", body["value"])
	}
	if body["ttl"] != "1h" {
		t.Errorf("ttl = %v, want 1h", body["ttl"])
	}
}

func TestKVSetBodyUnchangedWithoutTTL(t *testing.T) {
	var body map[string]interface{}
	handlers := map[string]http.HandlerFunc{
		"POST /api/kv/set/session": func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"value": "token-1"})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	if err := client.KVSet("session", "token-1"); err != nil {
		t.Fatalf("KVSet failed: %v", err)
	}
	if len(body) != 1 || body["value"] != "token-1" {
		t.Errorf("body = %v, want only {value: token-1}", body)
	}
	if _, present := body["ttl"]; present {
		t.Errorf("ttl sent without a TTL option: %v", body)
	}
}

// A batch that refuses one row reports it in Failed with the server's reason,
// and the rows it wrote in Successful. The refused row is never dropped.
func TestBatchInsertReturnsRefusedRowsWithReasons(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"POST /api/batch/insert/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"successful": []string{"id_1", "id_3"},
				"failed": []map[string]interface{}{
					{"id": "id_2", "error": "unique index violated on email"},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.BatchInsert("users", []Record{{"name": "a"}, {"name": "b"}, {"name": "c"}})
	if err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}
	assertBatchResult(t, result, []string{"id_1", "id_3"}, []BatchOperationFailure{
		{ID: "id_2", Error: "unique index violated on email"},
	})
}

func TestBatchUpdateReturnsRefusedRowsWithReasons(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"PUT /api/batch/update/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"successful": []string{"id_1"},
				"failed": []map[string]interface{}{
					{"id": "id_2", "error": "record not found"},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.BatchUpdate("users", map[string]Record{
		"id_1": {"name": "x"},
		"id_2": {"name": "y"},
	})
	if err != nil {
		t.Fatalf("BatchUpdate failed: %v", err)
	}
	assertBatchResult(t, result, []string{"id_1"}, []BatchOperationFailure{
		{ID: "id_2", Error: "record not found"},
	})
}

func TestBatchDeleteReturnsRefusedRowsWithReasons(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"DELETE /api/batch/delete/users": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"successful": []string{"id_1"},
				"failed": []map[string]interface{}{
					{"id": nil, "error": "record is referenced by a live link"},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	result, err := client.BatchDelete("users", []string{"id_1", "id_2"})
	if err != nil {
		t.Fatalf("BatchDelete failed: %v", err)
	}
	// A null id from the server is an unknown ID, not an empty-string ID.
	assertBatchResult(t, result, []string{"id_1"}, []BatchOperationFailure{
		{ID: "", Error: "record is referenced by a live link"},
	})
}

// The transaction variant keeps its query parameter and still returns the
// refused rows.
func TestBatchInsertWithTransactionReturnsRefusedRows(t *testing.T) {
	var gotTx string
	handlers := map[string]http.HandlerFunc{
		"POST /api/batch/insert/users": func(w http.ResponseWriter, r *http.Request) {
			gotTx = r.URL.Query().Get("transaction_id")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"successful": []string{},
				"failed": []map[string]interface{}{
					{"id": "id_1", "error": "transaction aborted"},
				},
			})
		},
	}
	server := createTestServer(t, handlers)
	defer server.Close()

	client := createTestClient(t, server)
	tx := "tx-42"
	result, err := client.BatchInsert("users", []Record{{"name": "a"}}, BatchInsertOptions{TransactionId: &tx})
	if err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}
	if gotTx != "tx-42" {
		t.Fatalf("transaction_id = %q, want tx-42", gotTx)
	}
	assertBatchResult(t, result, []string{}, []BatchOperationFailure{
		{ID: "id_1", Error: "transaction aborted"},
	})
}

// assertBatchResult compares a batch result with the expected successful IDs
// and refused rows, in order.
func assertBatchResult(t *testing.T, got BatchOperationResult, successful []string, failed []BatchOperationFailure) {
	t.Helper()
	if len(got.Successful) != len(successful) {
		t.Fatalf("Successful = %v, want %v", got.Successful, successful)
	}
	for i := range successful {
		if got.Successful[i] != successful[i] {
			t.Fatalf("Successful = %v, want %v", got.Successful, successful)
		}
	}
	if len(got.Failed) != len(failed) {
		t.Fatalf("Failed = %+v, want %+v", got.Failed, failed)
	}
	for i := range failed {
		if got.Failed[i] != failed[i] {
			t.Fatalf("Failed[%d] = %+v, want %+v", i, got.Failed[i], failed[i])
		}
	}
}
