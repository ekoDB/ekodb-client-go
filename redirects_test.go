package ekodb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const (
	redirectAPIKey = "mock-api-key"
	redirectToken  = "mock-bearer-token"
	// The reason every refused redirect gives, word for word.
	refusalReason = "redirects are not followed; use an address the server answers without a redirect"
	doomedKey     = "a-key-to-revoke"
)

var redirectStatuses = []int{301, 302, 303, 307, 308}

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

// assertNoLeak names the kind of a leaked secret only: neither the secret nor
// the message is printed.
func assertNoLeak(t *testing.T, name string, err error, pathToo bool) {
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
		secrets["key in the request path"] = doomedKey
	}
	for kind, secret := range secrets {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the refusal leaked the %s", name, kind)
		}
	}
}

// assertRefusal checks that an error is, or wraps, the refusal of a redirect
// with this status to the target as shown. No message is printed: it may hold
// the secret a test is about.
func assertRefusal(t *testing.T, name string, err error, status int, shown string) {
	t.Helper()
	var refused *HTTPError
	if !errors.As(err, &refused) || refused.StatusCode != status {
		t.Errorf("%s: not a refused redirect with that status", name)
		return
	}
	want := fmt.Sprintf("refused to follow a redirect (HTTP %d) to %s: %s", status, shown, refusalReason)
	if refused.Message != want || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: the refusal does not name the status, the target and the reason", name)
	}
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

func redirectTestAdmin(t *testing.T, baseURL string) *AdminClient {
	t.Helper()
	admin, err := NewAdminClient(baseURL, redirectAPIKey)
	if err != nil {
		t.Fatalf("admin: %v", err)
	}
	return admin
}

// requestPath is one public way to a request that a server redirects.
type requestPath struct {
	name string
	// route is the path whose request is redirected, once it has given the
	// answers in before.
	route  string
	before []int
	admin  bool
	call   func(t *testing.T, baseURL string) error
}

func onClient(use func(c *Client) error) func(*testing.T, string) error {
	return func(t *testing.T, baseURL string) error {
		return use(redirectTestClient(t, baseURL))
	}
}

func onAdmin(use func(a *AdminClient) error) func(*testing.T, string) error {
	return func(t *testing.T, baseURL string) error {
		return use(redirectTestAdmin(t, baseURL))
	}
}

func subscribeSSE(c *Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := c.SubscribeSSE(ctx, "things", nil)
	return err
}

func rawStream(c *Client) error {
	_, err := c.RawCompletionStream(RawCompletionRequest{Message: "hi"})
	return err
}

func progressStream(c *Client) error {
	_, err := c.RawCompletionStreamWithProgress(RawCompletionRequest{Message: "hi"}, func(string) {})
	return err
}

func chatStream(c *Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := c.ChatMessageStream(ctx, "chat", ChatMessageRequest{Message: "hi"})
	return err
}

func listCollections(c *Client) error {
	_, err := c.ListCollections()
	return err
}

func listKeys(a *AdminClient) error {
	_, err := a.ListAPIKeys()
	return err
}

// withoutToken runs a stream on a client that has to fetch a token first.
func withoutToken(stream func(c *Client) error) func(*testing.T, string) error {
	return onClient(func(c *Client) error {
		c.ClearTokenCache()
		return stream(c)
	})
}

const tokenRoute = "/api/auth/token"

var requestPaths = []requestPath{
	// The token exchange, at construction and on every refresh.
	{name: "NewClient", route: tokenRoute, call: func(_ *testing.T, baseURL string) error {
		_, err := NewClient(baseURL, redirectAPIKey)
		return err
	}},
	{name: "NewAdminClient", route: tokenRoute, admin: true, call: func(_ *testing.T, baseURL string) error {
		_, err := NewAdminClient(baseURL, redirectAPIKey)
		return err
	}},
	{name: "RefreshToken", route: tokenRoute, before: []int{200}, call: onClient(func(c *Client) error {
		_, err := c.RefreshToken()
		return err
	})},
	{name: "refresh after a 401", route: tokenRoute, before: []int{200}, call: onClient(listCollections)},
	{name: "admin refresh after a 401", route: tokenRoute, before: []int{200}, admin: true, call: onAdmin(listKeys)},
	{name: "token for SubscribeSSE", route: tokenRoute, before: []int{200}, call: withoutToken(subscribeSSE)},
	{name: "token for RawCompletionStream", route: tokenRoute, before: []int{200}, call: withoutToken(rawStream)},
	{name: "token for RawCompletionStreamWithProgress", route: tokenRoute, before: []int{200}, call: withoutToken(progressStream)},
	{name: "token for ChatMessageStream", route: tokenRoute, before: []int{200}, call: withoutToken(chatStream)},

	// Data requests.
	{name: "ListCollections", route: "/api/collections", call: onClient(listCollections)},
	{name: "Insert", route: "/api/insert/things", call: onClient(func(c *Client) error {
		_, err := c.Insert("things", Record{"name": "a"})
		return err
	})},
	{name: "Find", route: "/api/find/things", call: onClient(func(c *Client) error {
		_, err := c.Find("things", NewQueryBuilder().Eq("name", "a").Limit(1).Build())
		return err
	})},
	{name: "Update", route: "/api/update/things/a", call: onClient(func(c *Client) error {
		_, err := c.Update("things", "a", Record{"name": "b"})
		return err
	})},
	{name: "ToggleForgottenMessage", route: "/api/chat/chat/messages/m/forgotten", call: onClient(func(c *Client) error {
		return c.ToggleForgottenMessage("chat", "m", true)
	})},
	{name: "Delete", route: "/api/delete/things/a", call: onClient(func(c *Client) error {
		return c.Delete("things", "a")
	})},
	{name: "CommitTransaction", route: "/api/transactions/tx/commit", call: onClient(func(c *Client) error {
		return c.CommitTransaction("tx")
	})},

	// Calls that read some failures as an answer: a redirect is not one.
	{name: "Upsert", route: "/api/find/things/a", call: onClient(func(c *Client) error {
		_, err := c.Upsert("things", "a", Record{"name": "a"})
		return err
	})},
	{name: "Exists", route: "/api/find/things/a", call: onClient(func(c *Client) error {
		_, err := c.Exists("things", "a")
		return err
	})},
	{name: "ExecuteTool", route: "/api/chat/tools/execute", call: onClient(func(c *Client) error {
		_, err := c.ExecuteTool("tool", nil, "chat")
		return err
	})},
	{name: "Health", route: "/api/health", call: onClient(func(c *Client) error {
		return c.Health()
	})},

	// Requests sent again.
	{name: "retry after a 401", route: "/api/collections", before: []int{401}, call: onClient(listCollections)},
	{name: "retry after a 429", route: "/api/collections", before: []int{429}, call: onClient(listCollections)},

	// Streams.
	{name: "SubscribeSSE", route: "/api/subscribe/things", call: onClient(subscribeSSE)},
	{name: "RawCompletionStream", route: "/api/chat/complete/stream", call: onClient(rawStream)},
	{name: "RawCompletionStreamWithProgress", route: "/api/chat/complete/stream", call: onClient(progressStream)},
	{name: "ChatMessageStream", route: "/api/chat/chat/messages/stream", call: onClient(chatStream)},

	// Admin requests.
	{name: "ListAPIKeys", route: "/api/auth/keys", admin: true, call: onAdmin(listKeys)},
	{name: "admin retry after a 401", route: "/api/auth/keys", before: []int{401}, admin: true, call: onAdmin(listKeys)},
	{name: "CreateAPIKey", route: "/api/auth/register", admin: true, call: onAdmin(func(a *AdminClient) error {
		_, err := a.CreateAPIKey(CreateAPIKeyRequest{})
		return err
	})},
	{name: "RevokeAPIKey", route: "/api/auth/keys/" + doomedKey, admin: true, call: onAdmin(func(a *AdminClient) error {
		return a.RevokeAPIKey(doomedKey)
	})},
	{name: "permission route probe", route: "/api/auth/keys/me/permissions", admin: true, call: onAdmin(func(a *AdminClient) error {
		_, err := a.UsesKeyPermissionRoutes()
		return err
	})},
	{name: "legacy permission update", route: "/api/auth/permissions", admin: true, call: onAdmin(func(a *AdminClient) error {
		_, err := a.LegacyUpdateAPIKeyCollectionPermissions(LegacyUpdateAPIKeyCollectionPermissionsRequest{APIKey: "key", Collection: "things", Read: true})
		return err
	})},

	// The WebSocket upgrade.
	{name: "ConnectWS", route: "/api/ws", call: onClient(func(c *Client) error {
		socket, err := c.ConnectWS()
		if err == nil {
			_ = socket.Close()
		}
		return err
	})},
}

// serveRequestPath answers path.route with the answers in path.before, then with
// status and the Location. Any other route answers what the way there needs.
func serveRequestPath(t *testing.T, path requestPath, status int, location *string) (*httptest.Server, *recorder) {
	return mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
		switch {
		case req.URL.Path == path.route && earlier >= len(path.before):
			redirectTo(w, status, *location)
		case req.URL.Path == path.route && path.before[earlier] != http.StatusOK:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(path.before[earlier])
		case req.URL.Path == tokenRoute:
			writeToken(w)
		// A server without the key-addressed permission routes.
		case req.URL.Path == "/api/auth/keys/me/permissions":
			w.WriteHeader(http.StatusNotFound)
		case req.URL.Path == "/api/health":
			_, _ = w.Write([]byte(`{"version":"0.79.2"}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
}

func TestNoRequestFollowsARedirect(t *testing.T) {
	for _, path := range requestPaths {
		for _, status := range redirectStatuses {
			for _, origin := range []string{"same origin", "other origin"} {
				name := fmt.Sprintf("%s %d %s", path.name, status, origin)
				var location string
				server, seen := serveRequestPath(t, path, status, &location)
				target, received := server, seen
				if origin == "other origin" {
					target, received = otherServer(t)
				}
				location = targetWithSecrets(target)

				err := path.call(t, server.URL)

				if got := received.hits("/moved"); got != 0 {
					t.Errorf("%s: the target was asked %d times", name, got)
				}
				if origin == "other origin" {
					assertNothingReceived(t, received)
				}
				shown := target.URL + "/moved"
				if path.admin {
					shown = target.URL
				}
				assertRefusal(t, name, err, status, shown)
				assertNoLeak(t, name, err, path.admin)
				if got, want := seen.hits(path.route), len(path.before)+1; got != want {
					t.Errorf("%s: the route was asked %d times, want %d", name, got, want)
				}
			}
		}
	}
}

// A redirect that names no address, one that cannot be read or one without a
// host is refused with its status all the same.
func TestARedirectWithoutAReadableTargetIsRefused(t *testing.T) {
	targets := map[string]string{
		"":                            "no address",
		"http://someone:hunter2@[::1": "an unreadable address",
		"mailto:someone@example.com":  "a mailto: address",
	}
	for _, path := range requestPaths {
		for _, status := range redirectStatuses {
			for location, shown := range targets {
				name := fmt.Sprintf("%s %d %s", path.name, status, shown)
				server, seen := serveRequestPath(t, path, status, &location)

				err := path.call(t, server.URL)

				assertRefusal(t, name, err, status, shown)
				assertNoLeak(t, name, err, path.admin)
				if got, want := seen.hits(path.route), len(path.before)+1; got != want {
					t.Errorf("%s: the route was asked %d times, want %d", name, got, want)
				}
			}
		}
	}
}

// No other 3xx status is followed either: each is a failure that the call does
// not send again.
func TestNoOther3xxAnswerIsASuccessOrSentAgain(t *testing.T) {
	for _, path := range requestPaths {
		for _, status := range []int{300, 304, 305, 306} {
			name := fmt.Sprintf("%s %d", path.name, status)
			other, received := otherServer(t)
			location := other.URL + "/moved"
			server, seen := serveRequestPath(t, path, status, &location)

			err := path.call(t, server.URL)

			if err == nil {
				t.Errorf("%s: reported as success", name)
			}
			assertNothingReceived(t, received)
			if got, want := seen.hits(path.route), len(path.before)+1; got != want {
				t.Errorf("%s: the route was asked %d times, want %d", name, got, want)
			}
		}
	}
}

func TestAWebSocketUpgradeAnsweredWithAny3xxHasItsStatus(t *testing.T) {
	for _, status := range []int{300, 304, 305, 306} {
		server, _ := mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
			if req.URL.Path == tokenRoute {
				writeToken(w)
				return
			}
			w.WriteHeader(status)
		})

		_, err := redirectTestClient(t, server.URL).ConnectWS()

		var refused *HTTPError
		if !errors.As(err, &refused) || refused.StatusCode != status {
			t.Errorf("%d: no status to branch on", status)
		}
	}
}

// refreshPath is one public way to a request whose token is refreshed ahead of
// expiry.
type refreshPath struct {
	name string
	// route is the request the call is for. It is sent sends times, answered
	// with answer, before the refresh that is redirected.
	route  string
	sends  int
	answer int
	// exchanges is how many token exchanges succeed before that one.
	exchanges int
	admin     bool
	call      func(t *testing.T, baseURL string) error
}

func insert(c *Client) error {
	_, err := c.Insert("things", Record{"name": "a"})
	return err
}

func connectWS(c *Client) error {
	socket, err := c.ConnectWS()
	if err == nil {
		_ = socket.Close()
	}
	return err
}

var refreshPaths = []refreshPath{
	{name: "ListCollections", route: "/api/collections", exchanges: 1, call: onClient(listCollections)},
	{name: "Insert", route: "/api/insert/things", exchanges: 1, call: onClient(insert)},
	{name: "SubscribeSSE", route: "/api/subscribe/things", exchanges: 1, call: onClient(subscribeSSE)},
	{name: "RawCompletionStream", route: "/api/chat/complete/stream", exchanges: 1, call: onClient(rawStream)},
	{name: "RawCompletionStreamWithProgress", route: "/api/chat/complete/stream", exchanges: 1, call: onClient(progressStream)},
	{name: "ChatMessageStream", route: "/api/chat/chat/messages/stream", exchanges: 1, call: onClient(chatStream)},
	// A stream that first has to fetch a token, and gets one about to expire.
	{name: "SubscribeSSE without a token", route: "/api/subscribe/things", exchanges: 2, call: withoutToken(subscribeSSE)},
	{name: "RawCompletionStream without a token", route: "/api/chat/complete/stream", exchanges: 2, call: withoutToken(rawStream)},
	{name: "RawCompletionStreamWithProgress without a token", route: "/api/chat/complete/stream", exchanges: 2, call: withoutToken(progressStream)},
	{name: "ChatMessageStream without a token", route: "/api/chat/chat/messages/stream", exchanges: 2, call: withoutToken(chatStream)},
	{name: "ConnectWS", route: "/api/ws", exchanges: 1, call: onClient(connectWS)},
	{name: "retry after a 429", route: "/api/collections", sends: 1, answer: 429, exchanges: 2, call: onClient(listCollections)},
	{name: "retry after a 401", route: "/api/collections", sends: 1, answer: 401, exchanges: 3, call: onClient(listCollections)},
	{name: "ListAPIKeys", route: "/api/auth/keys", exchanges: 1, admin: true, call: onAdmin(listKeys)},
	{name: "admin retry after a 401", route: "/api/auth/keys", sends: 1, answer: 401, exchanges: 3, admin: true, call: onAdmin(listKeys)},
}

// expiringToken is a token a request refreshes before it is sent. Each serial
// gives another token.
func expiringToken(serial int) string {
	return makeTestJWT(map[string]interface{}{"exp": time.Now().Add(30 * time.Second).Unix(), "serial": serial})
}

func writeTokenValue(w http.ResponseWriter, token string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"token":%q}`, token)
}

func TestARedirectedRefreshAheadOfExpiryReturnsTheRefusal(t *testing.T) {
	for _, path := range refreshPaths {
		for _, status := range redirectStatuses {
			name := fmt.Sprintf("%s %d", path.name, status)
			other, received := otherServer(t)
			server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
				switch {
				case req.URL.Path != tokenRoute:
					if path.answer != 0 {
						w.Header().Set("Retry-After", "0")
						w.WriteHeader(path.answer)
					}
				case earlier < path.exchanges:
					writeTokenValue(w, expiringToken(earlier))
				default:
					redirectTo(w, status, targetWithSecrets(other))
				}
			})

			err := path.call(t, server.URL)

			shown := other.URL + "/moved"
			if path.admin {
				shown = other.URL
			}
			assertRefusal(t, name, err, status, shown)
			assertNoLeak(t, name, err, path.admin)
			assertNothingReceived(t, received)
			if got := seen.hits(path.route); got != path.sends {
				t.Errorf("%s: the request was sent %d times, want %d", name, got, path.sends)
			}
			if got, want := seen.hits(tokenRoute), path.exchanges+1; got != want {
				t.Errorf("%s: %d token exchanges, want %d", name, got, want)
			}
		}
	}
}

// Any other failure of a refresh ahead of expiry leaves the request to go on
// with the cached token.
func TestAnyOtherFailedRefreshAheadOfExpirySendsTheCachedToken(t *testing.T) {
	cached := expiringToken(0)
	upgrader := websocket.Upgrader{}
	for _, path := range []refreshPath{
		{name: "ListCollections", route: "/api/collections", call: onClient(listCollections)},
		{name: "SubscribeSSE", route: "/api/subscribe/things", call: onClient(subscribeSSE)},
		{name: "RawCompletionStream", route: "/api/chat/complete/stream", call: onClient(rawStream)},
		{name: "ConnectWS", route: "/api/ws", call: onClient(connectWS)},
		{name: "ListAPIKeys", route: "/api/auth/keys", call: onAdmin(listKeys)},
	} {
		// 0 drops the connection of the exchange.
		for _, status := range []int{0, 300, 304, 401, 500, 503} {
			name := fmt.Sprintf("%s %d", path.name, status)
			server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
				switch {
				case req.URL.Path == tokenRoute && earlier == 0:
					writeTokenValue(w, cached)
				case req.URL.Path == tokenRoute && status == 0:
					panic(http.ErrAbortHandler)
				case req.URL.Path == tokenRoute:
					w.WriteHeader(status)
				case req.URL.Path == "/api/ws":
					conn, err := upgrader.Upgrade(w, req, nil)
					if err != nil {
						return
					}
					defer func() { _ = conn.Close() }()
					welcome(conn)
					// Held until the client closes.
					_, _, _ = conn.ReadMessage()
				case req.URL.Path == "/api/collections":
					_, _ = w.Write([]byte(`{"collections":[]}`))
				case req.URL.Path == "/api/auth/keys":
					_, _ = w.Write([]byte(`[]`))
				default:
					_, _ = w.Write([]byte("data: {\"content\":\"done\"}\n\n"))
				}
			})

			if err := path.call(t, server.URL); err != nil {
				t.Errorf("%s: %v", name, err)
			}

			if got := seen.hits(path.route); got != 1 {
				t.Errorf("%s: the request was sent %d times", name, got)
			}
			for _, request := range seen.all() {
				if request.path == path.route && request.authorization != "Bearer "+cached {
					t.Errorf("%s: not sent with the cached token", name)
				}
			}
		}
	}
}

// welcome reads the client's Hello and answers it, so the client does not wait
// for a Welcome.
func welcome(conn *websocket.Conn) {
	if _, _, err := conn.ReadMessage(); err == nil {
		_ = conn.WriteJSON(map[string]any{"type": "Welcome", "payload": map[string]any{"format": "json"}})
	}
}

// acknowledgeThenDrop upgrades a request, acknowledges one subscription and
// drops the connection.
func acknowledgeThenDrop(w http.ResponseWriter, req *http.Request) {
	conn, err := (&websocket.Upgrader{}).Upgrade(w, req, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	welcome(conn)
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

// assertSubscriptionEnds subscribes on a new socket and fails unless the
// channel closes, after dials upgrade requests in all.
func assertSubscriptionEnds(t *testing.T, name string, baseURL string, seen *recorder, dials int) {
	t.Helper()
	socket, err := redirectTestClient(t, baseURL).ConnectWS()
	if err != nil {
		t.Fatalf("%s: connect: %v", name, err)
	}
	defer func() { _ = socket.Close() }()
	notifications, err := socket.Subscribe("things")
	if err != nil {
		t.Fatalf("%s: subscribe: %v", name, err)
	}

	select {
	case _, open := <-notifications:
		if open {
			t.Errorf("%s: unexpected notification", name)
		}
	case <-time.After(2 * time.Second):
		t.Errorf("%s: the subscription was left waiting", name)
	}
	time.Sleep(500 * time.Millisecond)
	if hits := seen.hits("/api/ws"); hits != dials {
		t.Errorf("%s: dialed %d times, want %d", name, hits, dials)
	}
}

// A subscription whose reconnect is refused for a redirected refresh ends: the
// upgrade is not sent.
func TestAWebSocketReconnectStopsAtARedirectedRefresh(t *testing.T) {
	for _, status := range redirectStatuses {
		name := fmt.Sprint(status)
		other, received := otherServer(t)
		server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
			switch {
			case req.URL.Path != tokenRoute:
				acknowledgeThenDrop(w, req)
			// The exchange of the client, then the refresh ahead of the first dial.
			case earlier < 2:
				writeTokenValue(w, expiringToken(earlier))
			default:
				redirectTo(w, status, targetWithSecrets(other))
			}
		})

		assertSubscriptionEnds(t, name, server.URL, seen, 1)

		assertNothingReceived(t, received)
		if got := seen.hits(tokenRoute); got != 3 {
			t.Errorf("%s: %d token exchanges", name, got)
		}
	}
}

// A subscription whose reconnect is answered with a 3xx ends: it is not dialed
// again.
func TestAWebSocketReconnectStopsAtA3xx(t *testing.T) {
	type answer struct {
		status   int
		location bool
	}
	answers := []answer{{300, false}, {304, false}}
	for _, status := range redirectStatuses {
		answers = append(answers, answer{status, true}, answer{status, false})
	}
	for _, next := range answers {
		name := fmt.Sprintf("%d location=%v", next.status, next.location)
		other, received := otherServer(t)
		server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
			switch {
			case req.URL.Path == tokenRoute:
				writeToken(w)
			case earlier > 0:
				if next.location {
					w.Header().Set("Location", other.URL+"/moved")
				}
				w.WriteHeader(next.status)
			default:
				acknowledgeThenDrop(w, req)
			}
		})

		assertSubscriptionEnds(t, name, server.URL, seen, 2)

		assertNothingReceived(t, received)
	}
}
