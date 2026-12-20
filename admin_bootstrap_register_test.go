package ekodb

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// bootstrapTestKey is a synthetic bootstrap credential. No test prints it
// deliberately; the assertions check that it never reaches an error.
const bootstrapTestKey = "bootstrap-test-key-0001"

type bootstrapCall struct {
	method, path, body, contentType string
	hasAuthorization                bool
}

// bootstrapRecorder records every request a test server receives. The handler
// runs on the server goroutine, so access is locked.
type bootstrapRecorder struct {
	mu    sync.Mutex
	calls []bootstrapCall
}

func (r *bootstrapRecorder) add(call bootstrapCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *bootstrapRecorder) snapshot() []bootstrapCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bootstrapCall(nil), r.calls...)
}

func (r *bootstrapRecorder) count(path string) int {
	n := 0
	for _, call := range r.snapshot() {
		if call.path == path {
			n++
		}
	}
	return n
}

// newBootstrapServer serves the token and health routes that an AdminClient
// may use, and sends /api/auth/register to register.
func newBootstrapServer(t *testing.T, register http.HandlerFunc) (*httptest.Server, *bootstrapRecorder) {
	t.Helper()
	rec := &bootstrapRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		_, hasAuth := r.Header["Authorization"]
		rec.add(bootstrapCall{method: r.Method, path: r.URL.Path, body: string(data), contentType: r.Header.Get("Content-Type"), hasAuthorization: hasAuth})
		switch r.URL.Path {
		case "/api/auth/token":
			_, _ = io.WriteString(w, `{"token":"jwt-test-0001"}`)
		case "/api/health":
			_, _ = io.WriteString(w, `{"version":"0.80.0"}`)
		case "/api/auth/register":
			register(w, r)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server, rec
}

func respondRegisteredKey(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, adminKeyJSON)
}

func TestRegisterBootstrapAPIKeyWire(t *testing.T) {
	server, rec := newBootstrapServer(t, respondRegisteredKey)
	request := CreateAPIKeyRequest{
		Label:                 "disposable",
		CollectionPermissions: map[string][]APIKeyAction{"users": {APIKeyRead, APIKeyWrite}},
		FunctionPermissions:   map[string][]FunctionAction{"reports*": {FunctionCall}},
	}
	key, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL + "/", APIKey: bootstrapTestKey}, request)
	if err != nil {
		t.Fatal(err)
	}
	if key.Key != "new-secret" {
		t.Fatal("registered key was not decoded")
	}
	calls := rec.snapshot()
	if len(calls) != 1 {
		t.Fatalf("want exactly one request (no token exchange, no retry), got %d", len(calls))
	}
	call := calls[0]
	if call.method != http.MethodPost || call.path != "/api/auth/register" {
		t.Fatalf("unexpected request %s %s", call.method, call.path)
	}
	if call.hasAuthorization {
		t.Error("bootstrap registration sent an Authorization header")
	}
	if call.contentType != "application/json" {
		t.Errorf("unexpected content type %q", call.contentType)
	}
	want := `{"label":"disposable","is_admin":false,"collection_permissions":{"users":["read","write"]},"function_permissions":{"reports*":["call"]},"api_key":"` + bootstrapTestKey + `"}`
	if call.body != want {
		t.Errorf("body mismatch: got %s", call.body)
	}
}

func TestRegisterBootstrapAPIKeyBodyMatchesCreateAPIKey(t *testing.T) {
	server, rec := newBootstrapServer(t, respondRegisteredKey)
	request := CreateAPIKeyRequest{IsAdmin: true, Label: "disposable", Description: "test", CollectionPermissions: map[string][]APIKeyAction{"users": {APIKeyRead}}}
	admin, err := NewAdminClient(server.URL, bootstrapTestKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CreateAPIKey(request); err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL, APIKey: bootstrapTestKey}, request); err != nil {
		t.Fatal(err)
	}
	var registers []bootstrapCall
	for _, call := range rec.snapshot() {
		if call.path == "/api/auth/register" {
			registers = append(registers, call)
		}
	}
	if len(registers) != 2 {
		t.Fatalf("want two registrations, got %d", len(registers))
	}
	if registers[0].body != registers[1].body {
		t.Fatalf("bootstrap body differs from CreateAPIKey body:\n%s\n%s", registers[0].body, registers[1].body)
	}
	if !registers[0].hasAuthorization || registers[1].hasAuthorization {
		t.Error("CreateAPIKey must authenticate and the bootstrap call must not")
	}
	if n := rec.count("/api/auth/token"); n != 1 {
		t.Errorf("want one token exchange (from NewAdminClient only), got %d", n)
	}
}

func TestRegisterBootstrapAPIKeyStatusErrorIsRedacted(t *testing.T) {
	const marker = "server-body-marker-0001"
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server, rec := newBootstrapServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"`+marker+` `+bootstrapTestKey+`"}`)
			})
			_, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL, APIKey: bootstrapTestKey}, CreateAPIKeyRequest{})
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
				t.Fatalf("want HTTPError with status %d, got %v", status, err)
			}
			if httpErr.Message != "admin request failed" {
				t.Errorf("message not redacted: %q", httpErr.Message)
			}
			if strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), bootstrapTestKey) {
				t.Error("error text leaked the response body or the bootstrap key")
			}
			if n := rec.count("/api/auth/register"); n != 1 {
				t.Errorf("want exactly one registration request (no retry), got %d", n)
			}
		})
	}
}

func TestRegisterBootstrapAPIKeyValidatesLikeCreateAPIKey(t *testing.T) {
	tests := []struct {
		name    string
		request CreateAPIKeyRequest
		want    string
	}{
		{"collection-action", CreateAPIKeyRequest{CollectionPermissions: map[string][]APIKeyAction{"users": {"delete"}}}, "registration requires read/write action arrays"},
		{"collection-nil", CreateAPIKeyRequest{CollectionPermissions: map[string][]APIKeyAction{"users": nil}}, "registration requires read/write action arrays"},
		{"function-right", CreateAPIKeyRequest{FunctionPermissions: map[string][]FunctionAction{"reports": {"execute"}}}, "registration requires call action arrays"},
		{"function-nil", CreateAPIKeyRequest{FunctionPermissions: map[string][]FunctionAction{"reports": nil}}, "registration requires call action arrays"},
		{"function-pattern", CreateAPIKeyRequest{FunctionPermissions: map[string][]FunctionAction{"bad*pattern": {FunctionCall}}}, "a valid function pattern is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, rec := newBootstrapServer(t, respondRegisteredKey)
			_, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL, APIKey: bootstrapTestKey}, tt.request)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("want %q, got %v", tt.want, err)
			}
			admin, err := NewAdminClient(server.URL, bootstrapTestKey)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := admin.CreateAPIKey(tt.request); err == nil || err.Error() != tt.want {
				t.Fatalf("CreateAPIKey error differs: want %q, got %v", tt.want, err)
			}
			if n := rec.count("/api/auth/register"); n != 0 {
				t.Errorf("invalid request reached the server %d times", n)
			}
		})
	}
}

func TestRegisterBootstrapAPIKeyTransportErrorIsRedacted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	baseURL := server.URL
	server.Close()
	_, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: baseURL, APIKey: bootstrapTestKey, Timeout: 2 * time.Second}, CreateAPIKeyRequest{})
	if err == nil || err.Error() != "admin request failed" {
		t.Fatalf("want redacted transport error, got %v", err)
	}
	if strings.Contains(err.Error(), bootstrapTestKey) {
		t.Error("transport error leaked the bootstrap key")
	}
}

func TestRegisterBootstrapAPIKeyRefusesRedirect(t *testing.T) {
	server, rec := newBootstrapServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://elsewhere.test/moved/secret-path?k=1")
		w.WriteHeader(http.StatusFound)
	})
	_, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL, APIKey: bootstrapTestKey}, CreateAPIKeyRequest{})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusFound {
		t.Fatalf("want refused redirect, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-path") || strings.Contains(err.Error(), bootstrapTestKey) {
		t.Error("refusal named the redirect path or the bootstrap key")
	}
	if n := rec.count("/api/auth/register"); n != 1 {
		t.Errorf("redirect was followed or retried: %d requests", n)
	}
}

func TestRegisterBootstrapAPIKeyRejectsUnreadableKey(t *testing.T) {
	server, rec := newBootstrapServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	})
	_, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL, APIKey: bootstrapTestKey}, CreateAPIKeyRequest{})
	if err == nil || err.Error() != "invalid admin response" {
		t.Fatalf("want invalid admin response, got %v", err)
	}
	if n := rec.count("/api/auth/register"); n != 1 {
		t.Errorf("want one request, got %d", n)
	}
}

func TestRegisterBootstrapAPIKeyRejectsBlankCredentialsBeforeAnyRequest(t *testing.T) {
	server, rec := newBootstrapServer(t, respondRegisteredKey)
	tests := []struct {
		name   string
		config AdminClientConfig
		want   string
	}{
		{"blank-key", AdminClientConfig{BaseURL: server.URL, APIKey: "   "}, "bootstrap API key is required"},
		{"empty-key", AdminClientConfig{BaseURL: server.URL}, "bootstrap API key is required"},
		{"blank-url", AdminClientConfig{BaseURL: " ", APIKey: bootstrapTestKey}, "base URL is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := RegisterBootstrapAPIKey(tt.config, CreateAPIKeyRequest{})
			if err == nil || err.Error() != tt.want {
				t.Fatalf("want %q, got %v", tt.want, err)
			}
		})
	}
	if n := rec.count("/api/auth/register"); n != 0 {
		t.Errorf("blank credentials reached the server %d times", n)
	}
}

func TestRegisterBootstrapAPIKeyRefusesOversizedSuccessBody(t *testing.T) {
	server, rec := newBootstrapServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", maxAdminResponseBytes+1))
	})
	_, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL, APIKey: bootstrapTestKey}, CreateAPIKeyRequest{})
	if err == nil || err.Error() != "admin response could not be read" {
		t.Fatalf("want unreadable response for an oversized body, got %v", err)
	}
	if n := rec.count("/api/auth/register"); n != 1 {
		t.Errorf("want one request, got %d", n)
	}
}

func TestRegisterBootstrapClientConfiguration(t *testing.T) {
	client := newRedactingAdminClient(AdminClientConfig{BaseURL: "https://example.test/", APIKey: bootstrapTestKey})
	if client.httpClient.Timeout != 30*time.Second {
		t.Errorf("default timeout: got %v", client.httpClient.Timeout)
	}
	if !client.redactErrors || client.token != "" || client.baseURL != "https://example.test" {
		t.Error("admin client must redact, hold no token and trim the base URL")
	}
	client = newRedactingAdminClient(AdminClientConfig{BaseURL: "https://example.test", APIKey: bootstrapTestKey, Timeout: 7 * time.Second})
	if client.httpClient.Timeout != 7*time.Second {
		t.Errorf("configured timeout: got %v", client.httpClient.Timeout)
	}
}

// ExampleRegisterBootstrapAPIKey registers an admin-capable key with the
// bootstrap key against a local fixture. Only the label is printed.
func ExampleRegisterBootstrapAPIKey() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Replace(adminKeyJSON, `"label":"disposable"`, `"label":"worker-replacement"`, 1))
	}))
	defer server.Close()

	key, err := RegisterBootstrapAPIKey(AdminClientConfig{BaseURL: server.URL, APIKey: bootstrapTestKey}, CreateAPIKeyRequest{
		Label:                 "worker-replacement",
		CollectionPermissions: map[string][]APIKeyAction{"jobs": {APIKeyRead, APIKeyWrite}},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	if key.Label == nil {
		fmt.Println("no label")
		return
	}
	fmt.Println(*key.Label)
	// Output: worker-replacement
}
