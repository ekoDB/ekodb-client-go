package ekodb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A client that takes its tokens from a caller's source, not an API key. Every
// test goes through the client's real HTTP boundary: a server records each
// request's path and Authorization header and answers as the test says.

const (
	exchangePath    = "/api/auth/token"
	collectionsPath = "/api/collections"
	collectionsBody = `{"collections":[]}`
	completionBody  = "data: {\"token\": \"Hel\"}\n\ndata: {\"token\": \"lo\"}\n\n"
)

var errIssuerDown = errors.New("the issuer is down")

// sourceJWT is a token shaped like a JWT whose exp is expiresIn away.
func sourceJWT(label string, expiresIn time.Duration) string {
	return makeTestJWT(map[string]interface{}{"exp": time.Now().Add(expiresIn).Unix(), "label": label})
}

// farJWT is a token an hour from its expiry.
func farJWT(label string) string {
	return sourceJWT(label, time.Hour)
}

func bearer(token string) string {
	return "Bearer " + token
}

// countingSource hands out its answers in order, repeating the last, and
// counts how often it was asked. An answer is a token or an error.
type countingSource struct {
	mu      sync.Mutex
	answers []interface{}
	asked   int
}

func sourceOf(answers ...interface{}) *countingSource {
	return &countingSource{answers: answers}
}

func (s *countingSource) token() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	answer := s.answers[min(s.asked, len(s.answers)-1)]
	s.asked++
	if err, failed := answer.(error); failed {
		return "", err
	}
	return answer.(string), nil
}

func (s *countingSource) timesAsked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

// accepting serves body with a 200 to a request that carries one of tokens,
// and a 401 to any other.
func accepting(t *testing.T, body string, tokens ...string) (*httptest.Server, *recorder) {
	t.Helper()
	return mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
		for _, token := range tokens {
			if req.Header.Get("Authorization") == bearer(token) {
				if body == completionBody {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				_, _ = w.Write([]byte(body))
				return
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
}

func sourceConfig(url string, source *countingSource) ClientConfig {
	return ClientConfig{BaseURL: url, TokenSource: source.token, Timeout: 5 * time.Second, Format: JSON}
}

func sourceClient(t *testing.T, url string, source *countingSource) *Client {
	t.Helper()
	client, err := NewClientWithConfig(sourceConfig(url, source))
	if err != nil {
		t.Fatalf("a client with a token source was not created: %v", err)
	}
	return client
}

// sent returns the Authorization header of each request a server received.
func sent(seen *recorder) []string {
	var headers []string
	for _, request := range seen.all() {
		headers = append(headers, request.authorization)
	}
	return headers
}

func assertSent(t *testing.T, seen *recorder, want ...string) {
	t.Helper()
	got := sent(seen)
	if len(got) != len(want) {
		t.Fatalf("the server received %d requests, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != bearer(want[i]) {
			t.Errorf("request %d did not carry the expected token", i+1)
		}
	}
}

func assertAsked(t *testing.T, source *countingSource, want int) {
	t.Helper()
	if got := source.timesAsked(); got != want {
		t.Errorf("the source was asked %d times, want %d", got, want)
	}
}

// assertNoToken fails when text holds one of tokens. It prints neither.
func assertNoToken(t *testing.T, where, text string, tokens ...string) {
	t.Helper()
	for i, token := range tokens {
		if strings.Contains(text, token) {
			t.Errorf("%s holds token %d", where, i+1)
		}
	}
}

// captureLogs returns what the standard logger writes until the test ends.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &logs
}

func TestTokenSourceTokenIsSentAndTheExchangeIsNeverRequested(t *testing.T) {
	token := farJWT("only")
	source := sourceOf(token)
	server, seen := accepting(t, collectionsBody, token)
	client := sourceClient(t, server.URL, source)

	for range 2 {
		if _, err := client.ListCollections(); err != nil {
			t.Fatalf("the request failed: %v", err)
		}
	}

	assertSent(t, seen, token, token)
	if seen.hits(exchangePath) != 0 || seen.hits(collectionsPath) != 2 {
		t.Error("the client requested something other than the two calls")
	}
	// One token serves the construction and both requests.
	assertAsked(t, source, 1)
	if cached, ok := client.CachedToken(); !ok || cached != token {
		t.Error("the client does not hold the source's token")
	}
	if client.apiKey != "" {
		t.Error("a client with a token source holds an API key")
	}
}

func TestTokenSourceA401AsksTheSourceOnceAndSendsTheRequestOnceMore(t *testing.T) {
	first, second := farJWT("first"), farJWT("second")
	source := sourceOf(first, second)
	server, seen := accepting(t, collectionsBody, second)
	client := sourceClient(t, server.URL, source)

	if _, err := client.ListCollections(); err != nil {
		t.Fatalf("the request failed: %v", err)
	}

	assertSent(t, seen, first, second)
	assertAsked(t, source, 2)
}

func TestTokenSourceASecond401IsReturnedAfterExactlyTwoSends(t *testing.T) {
	// redactErrors is what the admin facade sets. Neither token is in the error
	// or the log with it or without it.
	for _, redact := range []bool{false, true} {
		t.Run(fmt.Sprintf("redactErrors=%t", redact), func(t *testing.T) {
			first, second := farJWT("first"), farJWT("second")
			source := sourceOf(first, second, farJWT("third"))
			server, seen := accepting(t, collectionsBody)
			logs := captureLogs(t)
			client := sourceClient(t, server.URL, source)
			client.redactErrors = redact

			_, err := client.ListCollections()

			if err == nil || !strings.Contains(err.Error(), "status 401") {
				t.Fatal("the second 401 was not returned")
			}
			assertSent(t, seen, first, second)
			assertAsked(t, source, 2)
			assertNoToken(t, "the error", err.Error(), first, second)
			assertNoToken(t, "the log", logs.String(), first, second)
		})
	}
}

func TestTokenSourceAnExpiringTokenIsReplacedBeforeTheNextRequest(t *testing.T) {
	// Thirty seconds left is inside the 60-second margin.
	expiring, renewed := sourceJWT("expiring", 30*time.Second), farJWT("renewed")
	source := sourceOf(expiring, renewed)
	server, seen := accepting(t, collectionsBody, expiring, renewed)
	client := sourceClient(t, server.URL, source)

	if _, err := client.ListCollections(); err != nil {
		t.Fatalf("the request failed: %v", err)
	}

	// The token of the construction is never sent: it expires too soon.
	assertSent(t, seen, renewed)
	assertAsked(t, source, 2)
}

func TestTokenSourceATokenWithMoreThanTheMarginIsKept(t *testing.T) {
	token := sourceJWT("two minutes", 2*time.Minute)
	source := sourceOf(token, farJWT("unused"))
	server, seen := accepting(t, collectionsBody, token)
	client := sourceClient(t, server.URL, source)

	if _, err := client.ListCollections(); err != nil {
		t.Fatalf("the request failed: %v", err)
	}

	assertSent(t, seen, token)
	assertAsked(t, source, 1)
}

// noToken is each answer of a source that gives no usable token.
var noToken = map[string]interface{}{
	"an error":        errIssuerDown,
	"an empty token":  "",
	"a blank token":   " \t\n",
	"a wrapped error": fmt.Errorf("renewal: %w", errIssuerDown),
}

func TestTokenSourceThatGivesNoTokenFailsTheConstructionAndSendsNothing(t *testing.T) {
	for name, answer := range noToken {
		t.Run(name, func(t *testing.T) {
			source := sourceOf(answer)
			server, seen := accepting(t, collectionsBody)

			client, err := NewClientWithConfig(sourceConfig(server.URL, source))

			if err == nil || client != nil {
				t.Fatal("a client was created without a token")
			}
			if _, failed := answer.(error); failed && !errors.Is(err, errIssuerDown) {
				t.Error("the source's error is not the cause")
			}
			assertSent(t, seen)
			assertAsked(t, source, 1)
		})
	}
}

func TestTokenSourceThatGivesNoTokenAfterA401FailsTheCall(t *testing.T) {
	for name, answer := range noToken {
		t.Run(name, func(t *testing.T) {
			first := farJWT("first")
			source := sourceOf(first, answer)
			server, seen := accepting(t, collectionsBody)
			client := sourceClient(t, server.URL, source)

			_, err := client.ListCollections()

			if err == nil {
				t.Fatal("the call succeeded without a token")
			}
			if _, failed := answer.(error); failed && !errors.Is(err, errIssuerDown) {
				t.Error("the source's error is not the cause")
			}
			// The refused token is sent once and is not kept.
			assertSent(t, seen, first)
			assertAsked(t, source, 2)
			assertNoToken(t, "the error", err.Error(), first)
			if _, ok := client.CachedToken(); ok {
				t.Error("the refused token is still cached")
			}
		})
	}
}

func TestTokenSourceThatFailsBeforeExpiryFailsTheCallWithNoFallback(t *testing.T) {
	for name, answer := range noToken {
		t.Run(name, func(t *testing.T) {
			// The expiring token is still valid, and is not sent in place of
			// the one the source could not give.
			expiring := sourceJWT("expiring", 30*time.Second)
			source := sourceOf(expiring, answer)
			server, seen := accepting(t, collectionsBody, expiring)
			client := sourceClient(t, server.URL, source)

			_, err := client.ListCollections()

			if err == nil {
				t.Fatal("the call succeeded without a new token")
			}
			assertSent(t, seen)
			assertAsked(t, source, 2)
		})
	}
}

func TestClientTakesExactlyOneCredential(t *testing.T) {
	source := sourceOf(farJWT("unused"))
	server, seen := accepting(t, collectionsBody)

	_, both := NewClientWithConfig(ClientConfig{BaseURL: server.URL, APIKey: "an-api-key", TokenSource: source.token})
	if both == nil || both.Error() != "APIKey and TokenSource are both set: configure exactly one" {
		t.Errorf("both credentials: %v", both)
	}
	_, neither := NewClientWithConfig(ClientConfig{BaseURL: server.URL})
	if neither == nil || neither.Error() != "APIKey or TokenSource is required" {
		t.Errorf("no credential: %v", neither)
	}
	_, noKey := NewClient(server.URL, "")
	if noKey == nil || noKey.Error() != "APIKey or TokenSource is required" {
		t.Errorf("an empty API key: %v", noKey)
	}

	assertSent(t, seen)
	assertAsked(t, source, 0)
}

func TestTokenSourceConcurrent401sShareOneReplacement(t *testing.T) {
	const callers = 8
	first, second := farJWT("first"), farJWT("second")
	source := sourceOf(first, second, farJWT("third"))

	// A request with the first token is answered only once every caller has
	// sent one, so each is refused for the same token.
	var arrived sync.WaitGroup
	arrived.Add(callers)
	server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
		switch req.Header.Get("Authorization") {
		case bearer(first):
			arrived.Done()
			arrived.Wait()
			w.WriteHeader(http.StatusUnauthorized)
		case bearer(second):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(collectionsBody))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	client := sourceClient(t, server.URL, source)

	failures := make(chan error, callers)
	var done sync.WaitGroup
	for range callers {
		done.Add(1)
		go func() {
			defer done.Done()
			if _, err := client.ListCollections(); err != nil {
				failures <- err
			}
		}()
	}
	done.Wait()
	close(failures)

	for err := range failures {
		t.Errorf("a caller failed: %v", err)
	}
	// The construction's token, then one replacement for all eight refusals.
	assertAsked(t, source, 2)
	counts := map[string]int{}
	for _, header := range sent(seen) {
		counts[header]++
	}
	if counts[bearer(first)] != callers || counts[bearer(second)] != callers || len(counts) != 2 {
		t.Errorf("each caller should send the first token once and the second once, got %d and %d over %d tokens",
			counts[bearer(first)], counts[bearer(second)], len(counts))
	}
}

func TestTokenSourceThatRepeatsARefusedTokenIsAskedOnceByEachRefusedRequest(t *testing.T) {
	const callers = 8
	only := farJWT("only")
	source := sourceOf(only)
	server, seen := accepting(t, collectionsBody)
	client := sourceClient(t, server.URL, source)

	var failed atomic.Int32
	var done sync.WaitGroup
	for range callers {
		done.Add(1)
		go func() {
			defer done.Done()
			if _, err := client.ListCollections(); err != nil {
				failed.Add(1)
			}
		}()
	}
	done.Wait()

	if failed.Load() != callers {
		t.Errorf("%d of %d callers failed, want all: the server refuses the only token", failed.Load(), callers)
	}
	// The cached token never differs from the refused one, so no caller can
	// take a replacement from the cache: the construction's token, then one
	// ask and one more send for each refused request, and no more.
	assertAsked(t, source, 1+callers)
	if got := len(sent(seen)); got != 2*callers {
		t.Errorf("the server received %d requests, want %d", got, 2*callers)
	}
}

func TestTokenSourceIsAskedAgainAfterTheCacheIsCleared(t *testing.T) {
	first, second := farJWT("first"), farJWT("second")
	source := sourceOf(first, second)
	server, seen := accepting(t, collectionsBody, first, second)
	client := sourceClient(t, server.URL, source)

	client.ClearTokenCache()
	if _, err := client.ListCollections(); err != nil {
		t.Fatalf("the request failed: %v", err)
	}

	// No request goes out without a token to learn that one is needed.
	assertSent(t, seen, second)
	assertAsked(t, source, 2)
}

func TestRefreshTokenAsksTheSourceAndKeepsTheTokenWhenItFails(t *testing.T) {
	first, second := farJWT("first"), farJWT("second")
	source := sourceOf(first, second, errIssuerDown)
	server, seen := accepting(t, collectionsBody)
	client := sourceClient(t, server.URL, source)

	if token, err := client.RefreshToken(); err != nil || token != second {
		t.Fatalf("RefreshToken did not return the source's next token (error: %v)", err)
	}
	if _, err := client.RefreshToken(); !errors.Is(err, errIssuerDown) {
		t.Fatalf("RefreshToken did not return the source's error: %v", err)
	}

	// Nothing refused the cached token, so a failed refresh leaves it.
	if cached, ok := client.CachedToken(); !ok || cached != second {
		t.Error("the cached token changed after a failed refresh")
	}
	assertSent(t, seen)
	assertAsked(t, source, 3)
}

// streamOpens is every call that opens a stream, by name. Each returns once
// the stream is open or the open has failed.
var streamOpens = map[string]struct {
	path string
	open func(*Client) error
}{
	"RawCompletionStream": {"/api/chat/complete/stream", func(client *Client) error {
		reply, err := client.RawCompletionStream(RawCompletionRequest{SystemPrompt: "system", Message: "hi"})
		if err == nil && reply.Content != "Hello" {
			return fmt.Errorf("the stream carried %q", reply.Content)
		}
		return err
	}},
	"RawCompletionStreamWithProgress": {"/api/chat/complete/stream", func(client *Client) error {
		var pieces []string
		reply, err := client.RawCompletionStreamWithProgress(
			RawCompletionRequest{SystemPrompt: "system", Message: "hi"},
			func(piece string) { pieces = append(pieces, piece) },
		)
		if err == nil && (reply.Content != "Hello" || len(pieces) != 2) {
			return fmt.Errorf("the stream carried %q in %d pieces", reply.Content, len(pieces))
		}
		return err
	}},
	"ChatMessageStream": {"/api/chat/a-session/messages/stream", func(client *Client) error {
		events, err := client.ChatMessageStream(context.Background(), "a-session", ChatMessageRequest{Message: "hi"})
		if err != nil {
			return err
		}
		var content string
		for event := range events {
			content += event.Content
		}
		if content != "Hello" {
			return fmt.Errorf("the stream carried %q", content)
		}
		return nil
	}},
	"SubscribeSSE": {"/api/subscribe/things", func(client *Client) error {
		subscription, err := client.SubscribeSSE(context.Background(), "things", nil)
		if err != nil {
			return err
		}
		for range subscription.Events {
		}
		return <-subscription.Err
	}},
}

func TestTokenSourceStreamOpenRetriesA401Once(t *testing.T) {
	for name, stream := range streamOpens {
		t.Run(name, func(t *testing.T) {
			first, second := farJWT("first"), farJWT("second")
			source := sourceOf(first, second)
			server, seen := accepting(t, completionBody, second)
			client := sourceClient(t, server.URL, source)

			if err := stream.open(client); err != nil {
				t.Fatalf("the stream did not open: %v", err)
			}

			assertSent(t, seen, first, second)
			if seen.hits(stream.path) != 2 {
				t.Errorf("the stream route was requested %d times, want 2", seen.hits(stream.path))
			}
			assertAsked(t, source, 2)
		})
	}
}

func TestTokenSourceStreamOpenReturnsASecond401AfterExactlyTwoSends(t *testing.T) {
	for name, stream := range streamOpens {
		t.Run(name, func(t *testing.T) {
			first, second := farJWT("first"), farJWT("second")
			source := sourceOf(first, second, farJWT("third"))
			server, seen := accepting(t, completionBody)
			client := sourceClient(t, server.URL, source)

			err := stream.open(client)

			if err == nil || !strings.Contains(err.Error(), "401") {
				t.Fatal("the second 401 was not returned")
			}
			assertSent(t, seen, first, second)
			assertAsked(t, source, 2)
			assertNoToken(t, "the error", err.Error(), first, second)
		})
	}
}

func TestTokenSourceThatFailsAfterARefusedStreamOpenFailsTheCall(t *testing.T) {
	for name, stream := range streamOpens {
		t.Run(name, func(t *testing.T) {
			first := farJWT("first")
			source := sourceOf(first, errIssuerDown)
			server, seen := accepting(t, completionBody)
			client := sourceClient(t, server.URL, source)

			err := stream.open(client)

			if !errors.Is(err, errIssuerDown) {
				t.Fatalf("the source's error is not the cause: %v", err)
			}
			assertSent(t, seen, first)
			assertNoToken(t, "the error", err.Error(), first)
		})
	}
}

// exchangingInTurn answers each token exchange with the next of tokens, and
// any other request as accepting does for the last of them.
func exchangingInTurn(t *testing.T, body string, tokens ...string) (*httptest.Server, *recorder) {
	t.Helper()
	last := tokens[len(tokens)-1]
	return mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
		switch {
		case req.URL.Path == exchangePath:
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"token":%q}`, tokens[min(earlier, len(tokens)-1)])
		case req.Header.Get("Authorization") == bearer(last):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
}

func apiKeyClient(t *testing.T, url string) *Client {
	t.Helper()
	client, err := NewClientWithConfig(ClientConfig{BaseURL: url, APIKey: "an-api-key", Timeout: 5 * time.Second, Format: JSON})
	if err != nil {
		t.Fatalf("a client with an API key was not created: %v", err)
	}
	return client
}

// A client with an API key is not changed by the token source: a 401 to a
// stream open is returned at once, though a second exchange would be accepted.
func TestAPIKeyStreamOpenStillReturnsA401AtOnce(t *testing.T) {
	for name, stream := range streamOpens {
		t.Run(name, func(t *testing.T) {
			first, second := farJWT("first"), farJWT("second")
			server, seen := exchangingInTurn(t, completionBody, first, second)
			client := apiKeyClient(t, server.URL)

			err := stream.open(client)

			if err == nil || !strings.Contains(err.Error(), "401") {
				t.Fatal("the 401 was not returned")
			}
			if seen.hits(exchangePath) != 1 || seen.hits(stream.path) != 1 {
				t.Errorf("want one exchange and one open, got %d and %d", seen.hits(exchangePath), seen.hits(stream.path))
			}
		})
	}
}

// upgrades is a server of WebSocket upgrade requests: it answers 401 to the
// first refusals of them and upgrades every later one.
type upgrades struct {
	url   string
	mu    sync.Mutex
	seen  []string
	conns chan *websocket.Conn
}

func (u *upgrades) sent() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.seen...)
}

func (u *upgrades) assertSent(t *testing.T, want ...string) {
	t.Helper()
	got := u.sent()
	if len(got) != len(want) {
		t.Fatalf("the server received %d upgrade requests, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != bearer(want[i]) {
			t.Errorf("upgrade request %d did not carry the expected token", i+1)
		}
	}
}

func upgradeServer(t *testing.T, refusals int) *upgrades {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	u := &upgrades{conns: make(chan *websocket.Conn, 8)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		u.mu.Lock()
		u.seen = append(u.seen, req.Header.Get("Authorization"))
		refused := len(u.seen) <= refusals
		u.mu.Unlock()
		if refused {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, req, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		performServerHandshake(t, conn, "json")
		u.conns <- conn
	}))
	t.Cleanup(server.Close)
	u.url = "ws" + strings.TrimPrefix(server.URL, "http")
	return u
}

func TestTokenSourceWebSocketHandshakeCarriesTheSourcesToken(t *testing.T) {
	token := farJWT("only")
	source := sourceOf(token)
	server, seen := accepting(t, collectionsBody)
	ws := upgradeServer(t, 0)

	socket, err := sourceClient(t, server.URL, source).WebSocket(ws.url)
	if err != nil {
		t.Fatalf("the WebSocket did not connect: %v", err)
	}
	defer func() { _ = socket.Close() }()

	ws.assertSent(t, token)
	assertAsked(t, source, 1)
	// Nothing was exchanged or sent over HTTP to connect.
	assertSent(t, seen)
}

func TestTokenSourceWebSocketHandshakeReplacesARefusedTokenOnce(t *testing.T) {
	first, second := farJWT("first"), farJWT("second")
	source := sourceOf(first, second)
	server, _ := accepting(t, collectionsBody)
	ws := upgradeServer(t, 1)

	socket, err := sourceClient(t, server.URL, source).WebSocket(ws.url)
	if err != nil {
		t.Fatalf("the WebSocket did not connect: %v", err)
	}
	defer func() { _ = socket.Close() }()

	ws.assertSent(t, first, second)
	assertAsked(t, source, 2)
}

func TestTokenSourceWebSocketHandshakeFailsAfterASecond401(t *testing.T) {
	first, second := farJWT("first"), farJWT("second")
	source := sourceOf(first, second, farJWT("third"))
	server, _ := accepting(t, collectionsBody)
	ws := upgradeServer(t, 2)

	_, err := sourceClient(t, server.URL, source).WebSocket(ws.url)

	if err == nil {
		t.Fatal("the WebSocket connected with a refused token")
	}
	// The first token, then the one replacement: never a third handshake.
	ws.assertSent(t, first, second)
	assertAsked(t, source, 2)
	assertNoToken(t, "the error", err.Error(), first, second)
}

func TestTokenSourceThatFailsAfterARefusedHandshakeFailsTheConnect(t *testing.T) {
	first := farJWT("first")
	source := sourceOf(first, errIssuerDown)
	server, _ := accepting(t, collectionsBody)
	ws := upgradeServer(t, 1)

	_, err := sourceClient(t, server.URL, source).WebSocket(ws.url)

	if !errors.Is(err, errIssuerDown) {
		t.Fatalf("the source's error is not the cause: %v", err)
	}
	ws.assertSent(t, first)
	assertNoToken(t, "the error", err.Error(), first)
}

func TestTokenSourceWebSocketReconnectAsksTheSourceForAnExpiringToken(t *testing.T) {
	expiring, renewed := farJWT("expiring"), farJWT("renewed")
	source := sourceOf(expiring, renewed)
	server, _ := accepting(t, collectionsBody)
	ws := upgradeServer(t, 0)
	client := sourceClient(t, server.URL, source)

	socket, err := client.WebSocket(ws.url)
	if err != nil {
		t.Fatalf("the WebSocket did not connect: %v", err)
	}
	defer func() { _ = socket.Close() }()
	conn := <-ws.conns

	// A subscription gives the reconnect something to resume.
	subscribed := make(chan error, 1)
	go func() {
		_, err := socket.Subscribe("orders")
		subscribed <- err
	}()
	request := readMessage(t, conn)
	mustWriteJSON(t, conn, map[string]interface{}{
		"type":    "Success",
		"payload": map[string]interface{}{"message_id": request["messageId"]},
	})
	if err := <-subscribed; err != nil {
		t.Fatalf("the subscription failed: %v", err)
	}

	// When the connection drops, the first token is inside the margin.
	client.tokenMu.Lock()
	client.tokenExpiry = time.Now().Unix() + 30
	client.tokenMu.Unlock()
	_ = conn.Close()

	select {
	case <-ws.conns:
	case <-time.After(10 * time.Second):
		t.Fatal("the client did not reconnect")
	}
	ws.assertSent(t, expiring, renewed)
	assertAsked(t, source, 2)
}

// A client with an API key is not changed either at the WebSocket upgrade: a
// refused upgrade is not sent again.
func TestAPIKeyWebSocketHandshakeStillFailsOnA401(t *testing.T) {
	first, second := farJWT("first"), farJWT("second")
	server, seen := exchangingInTurn(t, collectionsBody, first, second)
	ws := upgradeServer(t, 1)

	_, err := apiKeyClient(t, server.URL).WebSocket(ws.url)

	if err == nil {
		t.Fatal("the WebSocket connected after a refused upgrade")
	}
	ws.assertSent(t, first)
	if seen.hits(exchangePath) != 1 {
		t.Errorf("the key was exchanged %d times, want 1", seen.hits(exchangePath))
	}
}
