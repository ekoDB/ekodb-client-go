package ekodb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const (
	redirectAPIKey = "mock-api-key"
	redirectToken  = "mock-bearer-token"
)

// seenRequest is one request as a mock server received it.
type seenRequest struct {
	method, path, authorization, query, body string
}

// recorder keeps every request a mock server receives.
type recorder struct {
	mu   sync.Mutex
	seen []seenRequest
}

func (r *recorder) all() []seenRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]seenRequest(nil), r.seen...)
}

func (r *recorder) hits(path string) int {
	count := 0
	for _, request := range r.all() {
		if request.path == path {
			count++
		}
	}
	return count
}

// wrap records each request before the handler answers it. The handler gets the
// number of earlier requests for the same path.
func (r *recorder) wrap(handler func(w http.ResponseWriter, req *http.Request, earlier int)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		earlier := r.hits(req.URL.Path)
		r.mu.Lock()
		r.seen = append(r.seen, seenRequest{req.Method, req.URL.Path, req.Header.Get("Authorization"), req.URL.RawQuery, string(body)})
		r.mu.Unlock()
		handler(w, req, earlier)
	})
}

func mockServer(t *testing.T, handler func(w http.ResponseWriter, req *http.Request, earlier int)) (*httptest.Server, *recorder) {
	t.Helper()
	r := &recorder{}
	server := httptest.NewServer(r.wrap(handler))
	t.Cleanup(server.Close)
	return server, r
}

// otherServer is a second server that would accept whatever is sent to it.
func otherServer(t *testing.T) (*httptest.Server, *recorder) {
	return mockServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"stolen","collections":[]}`))
	})
}

func writeToken(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"token":%q}`, redirectToken)
}

func redirectTo(w http.ResponseWriter, status int, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(status)
}

func targetWithSecrets(server *httptest.Server) string {
	return strings.Replace(server.URL, "http://", "http://someone:hunter2@", 1) + "/moved?q=query-secret#fragment-secret"
}

// assertNames fails when an error does not name the status and the target. No
// message is printed: it may hold the secret the test is about.
func assertNames(t *testing.T, err error, status int, target string) {
	t.Helper()
	if err == nil {
		t.Errorf("%d: expected a refused redirect, got no error", status)
		return
	}
	if !strings.Contains(err.Error(), fmt.Sprint(status)) {
		t.Errorf("%d: the refusal does not name the status", status)
	}
	if !strings.Contains(err.Error(), target) {
		t.Errorf("%d: the refusal does not name the target", status)
	}
}

// assertNoLeak names the kind of a leaked secret only: neither the secret nor
// the message is printed.
func assertNoLeak(t *testing.T, err error, pathToo bool) {
	t.Helper()
	if err == nil {
		return
	}
	secrets := map[string]string{
		"user name": "someone",
		"password":  "hunter2",
		"query":     "query-secret",
		"fragment":  "fragment-secret",
		"API key":   redirectAPIKey,
	}
	if pathToo {
		secrets["path"] = "/moved"
	}
	for kind, secret := range secrets {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the refusal leaked the %s", kind)
		}
	}
}

func assertRefused(t *testing.T, err error, status int, target *httptest.Server) {
	t.Helper()
	assertNames(t, err, status, target.URL+"/moved")
	assertNoLeak(t, err, false)
}

// assertRefusedAdmin checks an admin refusal, which names the target's origin
// and no path: an admin path can name a key.
func assertRefusedAdmin(t *testing.T, err error, status int, target *httptest.Server) {
	t.Helper()
	var refused *HTTPError
	if !errors.As(err, &refused) || refused.StatusCode != status {
		t.Errorf("%d: not a refused redirect with that status", status)
	}
	assertNames(t, err, status, target.URL+":")
	assertNoLeak(t, err, true)
}

// assertNothingReceived fails when a server was asked at all, printing no
// request: one may hold the key or the token.
func assertNothingReceived(t *testing.T, r *recorder) {
	t.Helper()
	if got := len(r.all()); got != 0 {
		t.Errorf("the target was asked %d times", got)
	}
}

func redirectTestClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	client, err := NewClientWithConfig(ClientConfig{BaseURL: baseURL, APIKey: redirectAPIKey, ShouldRetry: true, MaxRetries: 2, Timeout: 5 * time.Second, Format: JSON})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return client
}

// redirectingData serves a token and redirects every other route.
func redirectingData(t *testing.T, status int, location string) (*httptest.Server, *recorder) {
	return mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
		if req.URL.Path == "/api/auth/token" {
			writeToken(w)
			return
		}
		redirectTo(w, status, location)
	})
}

var allRedirects = []int{301, 302, 303, 307, 308}

func TestTokenExchangeNeverFollowsARedirect(t *testing.T) {
	for _, status := range allRedirects {
		other, received := otherServer(t)
		server, seen := mockServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
			redirectTo(w, status, targetWithSecrets(other))
		})

		_, err := NewClient(server.URL, redirectAPIKey)

		assertNothingReceived(t, received)
		assertRefused(t, err, status, other)
		if hits := seen.hits("/api/auth/token"); hits != 1 {
			t.Errorf("%d: token route hit %d times", status, hits)
		}
	}
}

func TestTokenRefreshAfter401NeverFollowsARedirect(t *testing.T) {
	for _, status := range []int{307, 308} {
		other, received := otherServer(t)
		server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
			switch {
			case req.URL.Path != "/api/auth/token":
				w.WriteHeader(http.StatusUnauthorized)
			case earlier == 0:
				writeToken(w)
			default:
				redirectTo(w, status, targetWithSecrets(other))
			}
		})

		_, err := redirectTestClient(t, server.URL).ListCollections()

		assertNothingReceived(t, received)
		assertRefused(t, err, status, other)
		if hits := seen.hits("/api/auth/token"); hits != 2 {
			t.Errorf("%d: token route hit %d times", status, hits)
		}
	}
}

func TestDataRequestNeverCarriesTheTokenToAnotherPort(t *testing.T) {
	for _, status := range []int{307, 308} {
		other, received := otherServer(t)
		server, _ := redirectingData(t, status, other.URL+"/moved")

		_, err := redirectTestClient(t, server.URL).ListCollections()

		assertNames(t, err, status, other.URL+"/moved")
		assertNothingReceived(t, received)
	}
}

func TestDataRequestNeverCarriesTheTokenToAnotherHost(t *testing.T) {
	other, received := otherServer(t)
	location := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) + "/moved"
	server, _ := redirectingData(t, 307, location)

	_, err := redirectTestClient(t, server.URL).ListCollections()

	assertNames(t, err, 307, location)
	assertNothingReceived(t, received)
}

// An https server that redirects to http on the same host must not have the
// token sent on in the clear.
func TestDataRequestNeverCarriesTheTokenFromHTTPSToHTTP(t *testing.T) {
	other, received := otherServer(t)
	secure := httptest.NewTLSServer((&recorder{}).wrap(func(w http.ResponseWriter, req *http.Request, _ int) {
		if req.URL.Path == "/api/auth/token" {
			writeToken(w)
			return
		}
		redirectTo(w, 307, other.URL+"/moved")
	}))
	t.Cleanup(secure.Close)
	client := newUninitializedClient(ClientConfig{BaseURL: secure.URL, APIKey: redirectAPIKey, Format: JSON})
	client.httpClient.Transport = secure.Client().Transport
	client.streamClient.Transport = secure.Client().Transport
	if err := client.refreshToken(); err != nil {
		t.Fatalf("token: %v", err)
	}

	_, dataErr := client.ListCollections()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, streamErr := client.SubscribeSSE(ctx, "things", nil)

	for _, err := range []error{dataErr, streamErr} {
		assertNames(t, err, 307, other.URL+"/moved")
	}
	assertNothingReceived(t, received)
}

func TestStreamsNeverCarryTheTokenAcrossOrigins(t *testing.T) {
	other, received := otherServer(t)
	server, _ := redirectingData(t, 307, other.URL+"/moved")
	client := redirectTestClient(t, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, sseErr := client.SubscribeSSE(ctx, "things", nil)
	_, chatErr := client.ChatMessageStream(ctx, "chat", ChatMessageRequest{Message: "hi"})
	_, rawErr := client.RawCompletionStream(RawCompletionRequest{})
	_, progressErr := client.RawCompletionStreamWithProgress(RawCompletionRequest{}, func(string) {})

	for _, err := range []error{sseErr, chatErr, rawErr, progressErr} {
		assertNames(t, err, 307, other.URL+"/moved")
	}
	assertNothingReceived(t, received)
}

func TestWebSocketUpgradeNeverFollowsARedirect(t *testing.T) {
	for _, status := range []int{307, 308} {
		other, received := otherServer(t)
		server, seen := redirectingData(t, status, targetWithSecrets(other))

		_, err := redirectTestClient(t, server.URL).ConnectWS()

		assertNothingReceived(t, received)
		assertRefused(t, err, status, other)
		if hits := seen.hits("/api/ws"); hits != 1 {
			t.Errorf("%d: upgrade route hit %d times", status, hits)
		}
	}
}

func TestAdminTokenExchangeNeverFollowsARedirect(t *testing.T) {
	for _, status := range []int{307, 308} {
		other, received := otherServer(t)
		server, seen := mockServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
			redirectTo(w, status, targetWithSecrets(other))
		})

		_, err := NewAdminClient(server.URL, redirectAPIKey)

		assertNothingReceived(t, received)
		assertRefusedAdmin(t, err, status, other)
		if hits := seen.hits("/api/auth/token"); hits != 1 {
			t.Errorf("%d: token route hit %d times", status, hits)
		}
	}
}

func TestAdminRegistrationNeverReSendsTheKey(t *testing.T) {
	for _, status := range []int{307, 308} {
		other, received := otherServer(t)
		server, seen := redirectingData(t, status, targetWithSecrets(other))
		admin, err := NewAdminClient(server.URL, redirectAPIKey)
		if err != nil {
			t.Fatalf("admin: %v", err)
		}

		_, err = admin.CreateAPIKey(CreateAPIKeyRequest{})

		assertNothingReceived(t, received)
		assertRefusedAdmin(t, err, status, other)
		if hits := seen.hits("/api/auth/register"); hits != 1 {
			t.Errorf("%d: register route hit %d times", status, hits)
		}
	}
}

func TestARedirectOnTheSameOriginIsFollowedWithTheToken(t *testing.T) {
	for _, status := range allRedirects {
		server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
			switch req.URL.Path {
			case "/api/auth/token":
				writeToken(w)
			case "/moved":
				_, _ = w.Write([]byte(`{"collections":["things"]}`))
			default:
				redirectTo(w, status, "/moved")
			}
		})

		collections, err := redirectTestClient(t, server.URL).ListCollections()

		if err != nil || len(collections) != 1 || collections[0] != "things" {
			t.Errorf("%d: %v, %v", status, collections, err)
		}
		for _, request := range seen.all() {
			if request.path == "/moved" && request.authorization != "Bearer "+redirectToken {
				t.Errorf("%d: followed without the token", status)
			}
		}
		if seen.hits("/moved") != 1 {
			t.Errorf("%d: followed %d times", status, seen.hits("/moved"))
		}
	}
}

func TestARedirectToAnotherOriginIsRefusedByNameAndNotRetried(t *testing.T) {
	for _, status := range allRedirects {
		other, received := otherServer(t)
		server, seen := redirectingData(t, status, targetWithSecrets(other))

		_, err := redirectTestClient(t, server.URL).ListCollections()

		assertNothingReceived(t, received)
		assertRefused(t, err, status, other)
		var refused *HTTPError
		if !errors.As(err, &refused) || refused.StatusCode != status {
			t.Errorf("%d: no status to branch on", status)
		}
		if hits := seen.hits("/api/collections"); hits != 1 {
			t.Errorf("%d: sent %d times", status, hits)
		}
	}
}

func TestRedirectNeverFollowsNothing(t *testing.T) {
	server, seen := redirectingData(t, 307, "/moved")
	client, err := NewClientWithConfig(ClientConfig{BaseURL: server.URL, APIKey: redirectAPIKey, Format: JSON, RedirectPolicy: RedirectNever})
	if err != nil {
		t.Fatalf("client: %v", err)
	}

	_, dataErr := client.ListCollections()
	_, streamErr := client.SubscribeSSE(context.Background(), "things", nil)

	for _, err := range []error{dataErr, streamErr} {
		assertNames(t, err, 307, server.URL+"/moved")
		if err != nil && !strings.Contains(err.Error(), neverRedirectReason) {
			t.Error("the refusal does not say why")
		}
	}
	if seen.hits("/moved") != 0 {
		t.Errorf("followed %d times", seen.hits("/moved"))
	}
}

func TestADataRedirectFromHTTPToHTTPSIsRefused(t *testing.T) {
	var location string
	server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
		if req.URL.Path == "/api/auth/token" {
			writeToken(w)
			return
		}
		redirectTo(w, 307, location)
	})
	location = strings.Replace(server.URL, "http://", "https://", 1) + "/moved"

	_, err := redirectTestClient(t, server.URL).ListCollections()

	assertNames(t, err, 307, location)
	if err != nil && !strings.Contains(err.Error(), originRedirectReason) {
		t.Error("the refusal does not say why")
	}
	if seen.hits("/moved") != 0 {
		t.Error("followed")
	}
}

func TestARedirectLoopStopsAfterTen(t *testing.T) {
	server, seen := redirectingData(t, 307, "/api/collections")

	_, err := redirectTestClient(t, server.URL).ListCollections()

	if err == nil || !strings.Contains(err.Error(), countRedirectReason) {
		t.Error("not a refused loop")
	}
	if hits := seen.hits("/api/collections"); hits != maxRedirects+1 {
		t.Errorf("sent %d times", hits)
	}
}

func TestAnUnreadableRedirectTargetIsNotQuoted(t *testing.T) {
	server, _ := mockServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		redirectTo(w, 307, "http://someone:hunter2@[::1")
	})

	_, err := NewClient(server.URL, redirectAPIKey)

	if err == nil || !strings.Contains(err.Error(), "unreadable address") {
		t.Error("the refusal does not say the address cannot be read")
	}
	assertNoLeak(t, err, false)
}

// A redirect of a revocation can echo the path, which names the key.
func TestAnAdminRefusalDoesNotNameTheKeyInThePath(t *testing.T) {
	const doomed = "a-key-to-revoke"
	other, received := otherServer(t)
	server, _ := redirectingData(t, 307, other.URL+"/api/auth/keys/"+doomed)
	admin, err := NewAdminClient(server.URL, redirectAPIKey)
	if err != nil {
		t.Fatalf("admin: %v", err)
	}

	err = admin.RevokeAPIKey(doomed)

	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Error("the refusal does not name the status")
	}
	if err != nil && strings.Contains(err.Error(), doomed) {
		t.Error("the refusal leaked the key")
	}
	assertNothingReceived(t, received)
}

// The exchange an admin client sends again after a 401 is refused the same way.
func TestAdminTokenRefreshNamesTheOriginOnly(t *testing.T) {
	other, received := otherServer(t)
	server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
		switch {
		case req.URL.Path != "/api/auth/token":
			w.WriteHeader(http.StatusUnauthorized)
		case earlier == 0:
			writeToken(w)
		default:
			redirectTo(w, 307, targetWithSecrets(other))
		}
	})
	admin, err := NewAdminClient(server.URL, redirectAPIKey)
	if err != nil {
		t.Fatalf("admin: %v", err)
	}

	_, err = admin.ListAPIKeys()

	assertRefusedAdmin(t, err, 307, other)
	assertNothingReceived(t, received)
	if hits := seen.hits("/api/auth/token"); hits != 2 {
		t.Errorf("token route hit %d times", hits)
	}
}

// A subscription whose reconnect is redirected ends: it is not dialed again.
func TestAWebSocketReconnectStopsAtARedirect(t *testing.T) {
	other, received := otherServer(t)
	upgrader := websocket.Upgrader{}
	server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
		switch {
		case req.URL.Path == "/api/auth/token":
			writeToken(w)
		case earlier > 0:
			redirectTo(w, 307, other.URL+"/moved")
		default:
			conn, err := upgrader.Upgrade(w, req, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			// The Hello, answered so the client does not wait for a Welcome.
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
			_ = conn.WriteJSON(map[string]any{"type": "Welcome", "payload": map[string]any{"format": "json"}})
			var subscribe struct {
				MessageID string `json:"messageId"`
			}
			if err := conn.ReadJSON(&subscribe); err != nil {
				return
			}
			_ = conn.WriteJSON(map[string]any{"type": "Success", "messageId": subscribe.MessageID, "payload": map[string]any{}})
			// Dropped once the subscription is acknowledged.
			time.Sleep(50 * time.Millisecond)
		}
	})
	socket, err := redirectTestClient(t, server.URL).ConnectWS()
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = socket.Close() }()
	notifications, err := socket.Subscribe("things")
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	select {
	case _, open := <-notifications:
		if open {
			t.Fatal("unexpected notification")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the subscription was left waiting")
	}
	time.Sleep(time.Second)
	if hits := seen.hits("/api/ws"); hits != 2 {
		t.Errorf("dialed %d times", hits)
	}
	assertNothingReceived(t, received)
}

// sameOrigin decides which redirects keep the token, so its normalisation is
// pinned: a default port written or left out, an IPv6 literal, and the case of
// the scheme and host.
func TestSameOrigin(t *testing.T) {
	at := func(scheme, host string) *url.URL { return &url.URL{Scheme: scheme, Host: host} }
	for _, test := range []struct {
		name string
		a, b *url.URL
		same bool
	}{
		{"http default port written", at("http", "db.example"), at("http", "db.example:80"), true},
		{"https default port written", at("https", "db.example:443"), at("https", "db.example"), true},
		{"the other scheme's default port", at("http", "db.example"), at("http", "db.example:443"), false},
		{"a different port", at("https", "db.example"), at("https", "db.example:8443"), false},
		{"a different scheme on one port", at("https", "db.example:8443"), at("http", "db.example:8443"), false},
		{"https to http", at("https", "db.example"), at("http", "db.example"), false},
		{"IPv6 default port written", at("http", "[::1]"), at("http", "[::1]:80"), true},
		{"IPv6 one port", at("http", "[::1]:8080"), at("http", "[::1]:8080"), true},
		{"IPv6 a different port", at("http", "[::1]:8080"), at("http", "[::1]:8081"), false},
		{"IPv6 a different address", at("http", "[::1]:8080"), at("http", "[::2]:8080"), false},
		{"IPv6 hex case", at("https", "[2001:DB8::A]"), at("https", "[2001:db8::a]:443"), true},
		{"scheme case", at("HTTPS", "db.example"), at("https", "db.example:443"), true},
		{"host case", at("https", "DB.Example"), at("https", "db.example"), true},
		{"a subdomain", at("https", "db.example"), at("https", "a.db.example"), false},
		{"a different host", at("http", "127.0.0.1:8081"), at("http", "localhost:8081"), false},
	} {
		if got := sameOrigin(test.a, test.b); got != test.same {
			t.Errorf("%s: sameOrigin(%s, %s) = %v", test.name, test.a, test.b, got)
		}
		if got := sameOrigin(test.b, test.a); got != test.same {
			t.Errorf("%s reversed: sameOrigin(%s, %s) = %v", test.name, test.b, test.a, got)
		}
	}
}
