package ekodb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// MutationNotification represents a subscription event from collection changes.
type MutationNotification struct {
	Collection string          `json:"collection"`
	Event      string          `json:"event"`
	RecordIDs  []string        `json:"record_ids"`
	Records    json.RawMessage `json:"records,omitempty"`
	Timestamp  string          `json:"timestamp"`
}

// ChatStreamEvent represents an event from a streaming chat response.
type ChatStreamEvent struct {
	Type            string          `json:"type"` // "chunk", "end", "toolCall", "error"
	Content         string          `json:"content,omitempty"`
	MessageID       string          `json:"message_id,omitempty"`
	TokenUsage      json.RawMessage `json:"token_usage,omitempty"`
	ToolCallHistory json.RawMessage `json:"tool_call_history,omitempty"`
	ExecutionTimeMs uint64          `json:"execution_time_ms,omitempty"`
	ContextWindow   uint32          `json:"context_window,omitempty"` // Model's context window size in tokens
	ChatID          string          `json:"chat_id,omitempty"`
	CallID          string          `json:"call_id,omitempty"`
	ToolName        string          `json:"tool_name,omitempty"`
	Arguments       json.RawMessage `json:"arguments,omitempty"`
	Error           string          `json:"error,omitempty"`
	// ErrorKind is the provider-failure classification ("provider_auth_failed",
	// "provider_permission_denied", "provider_billing", "provider_rate_limited",
	// "provider_unavailable", "provider_unreachable", "provider_not_configured",
	// "provider_request_error") when the failure was the LLM provider's answer.
	// Empty when the server did not send one — a transport failure or a plain
	// server error. The server never sends an empty kind, so like the other
	// optional strings on this event (Content, ChatID, Error) the empty string
	// is the absence marker; only the numeric fields below need a pointer,
	// because 0 is a value there.
	ErrorKind string `json:"error_kind,omitempty"`
	// Provider names the provider that answered ("openai", "anthropic",
	// "perplexity", "gemini"); empty whenever ErrorKind is.
	Provider string `json:"provider,omitempty"`
	// ProviderStatus is the provider's own HTTP status, when it answered.
	ProviderStatus *int `json:"provider_status,omitempty"`
	// RetryAfterSecs is the provider's wait on a rate limit, when it gave one.
	RetryAfterSecs *int64 `json:"retry_after_secs,omitempty"`
}

// IsProviderFailure reports whether an error event carries the server's
// provider-failure classification — the case a caller can act on (fix the key,
// wait, add credit).
func (e ChatStreamEvent) IsProviderFailure() bool {
	return e.Type == "error" && e.ErrorKind != ""
}

// chatStreamErrorEvent builds the error event for an SSE frame, carrying the
// provider-failure classification when the frame has it. A payload that says
// `message` instead of `error` is still the error, as on the WebSocket route.
func chatStreamErrorEvent(eventData map[string]interface{}) ChatStreamEvent {
	ev := ChatStreamEvent{Type: "error"}
	if e, ok := eventData["error"].(string); ok && e != "" {
		ev.Error = e
	} else if m, ok := eventData["message"].(string); ok && m != "" {
		ev.Error = m
	} else {
		ev.Error = "unknown error"
	}
	// The classification travels as one unit: without an error_kind there
	// is no provider failure, and the other fields stay empty even if the
	// frame happened to carry them, so the struct matches its contract.
	k, ok := eventData["error_kind"].(string)
	if !ok || k == "" {
		return ev
	}
	ev.ErrorKind = k
	if p, ok := eventData["provider"].(string); ok {
		ev.Provider = p
	}
	if s, ok := eventData["provider_status"].(float64); ok {
		status := int(s)
		ev.ProviderStatus = &status
	}
	if r, ok := eventData["retry_after_secs"].(float64); ok {
		secs := int64(r)
		ev.RetryAfterSecs = &secs
	}
	return ev
}

// ClientToolDefinition defines a client-side tool the LLM can call.
type ClientToolDefinition struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Parameters  interface{} `json:"parameters"`
}

// ChatSendOptions are optional parameters for ChatSend.
type ChatSendOptions struct {
	BypassRipple  *bool                  `json:"bypass_ripple,omitempty"`
	ClientTools   []ClientToolDefinition `json:"client_tools,omitempty"`
	MaxIterations *uint32                `json:"max_iterations,omitempty"`
	ConfirmTools  []string               `json:"confirm_tools,omitempty"`
	ExcludeTools  []string               `json:"exclude_tools,omitempty"`
}

// SubscribeOptions are optional parameters for Subscribe.
type SubscribeOptions struct {
	FilterField string `json:"filter_field,omitempty"`
	FilterValue string `json:"filter_value,omitempty"`
}

// WebSocketClient represents a WebSocket connection to ekoDB with full dispatcher.
type WebSocketClient struct {
	wsURL string
	conn  *websocket.Conn

	// tokenProvider returns a fresh auth token on every (re)connect, or the
	// refusal of a redirected refresh of it. It is read on each dial so a
	// since-expired JWT can be refreshed transparently.
	tokenProvider func() (string, error)

	// replaceToken returns a token to dial with in place of one the server
	// answered with a 401. It is asked at most once per dial. It is nil unless
	// the parent client has a token source, and a refused upgrade is then not
	// sent again.
	replaceToken func(rejected string) (string, error)

	writeMu         sync.Mutex // serializes all writes to ws.conn
	mu              sync.Mutex // protects maps + closing/reconnecting flags
	pendingRequests map[string]chan wsResponse
	subscriptions   map[string]chan MutationNotification
	// subParams records the parameters used for each active subscription so
	// the subscribe request can be replayed after an automatic reconnect.
	subParams      map[string]SubscribeOptions
	chatStreams    map[string]chan ChatStreamEvent
	dispatcherDone chan struct{}
	ctx            context.Context
	cancel         context.CancelFunc
	messageCounter atomic.Int64
	schemaCache    *SchemaCache // optional, for auto-invalidation on SchemaChanged

	// binary is set per-connection by negotiateFormat() during connect: true
	// once the server has Welcomed msgpack, so writes go out as binary msgpack
	// frames and incoming binary frames are decoded as msgpack. Defaults false
	// (JSON text), and an older server that never Welcomes leaves it false, so
	// the connection stays fully back-compatible. Read/written across the
	// dispatcher and writer goroutines, hence atomic.
	binary atomic.Bool

	// closing is set by Close() so the reconnect loop exits cleanly and an
	// intentional shutdown is never mistaken for a transient drop.
	closing bool
	// reconnecting indicates a reconnect loop is currently running (set when a
	// drop is handed off to reconnect(), cleared once a new dispatcher is up).
	// Close() reads it to skip waiting on dispatcherDone when no dispatcher
	// goroutine is active (e.g. the reconnect loop is mid-backoff).
	reconnecting bool
}

type wsResponse struct {
	Payload json.RawMessage
	Err     error
}

// WebSocket creates a new WebSocket client with dispatcher.
func (c *Client) WebSocket(wsURL string) (*WebSocketClient, error) {
	ctx, cancel := context.WithCancel(context.Background())
	ws := &WebSocketClient{
		wsURL:           wsURL,
		tokenProvider:   c.getToken,
		pendingRequests: make(map[string]chan wsResponse),
		subscriptions:   make(map[string]chan MutationNotification),
		subParams:       make(map[string]SubscribeOptions),
		chatStreams:     make(map[string]chan ChatStreamEvent),
		ctx:             ctx,
		cancel:          cancel,
	}

	if c.tokenSource != nil {
		ws.replaceToken = c.replaceRejectedToken
	}

	if err := ws.connect(); err != nil {
		cancel()
		return nil, err
	}

	// Attach schema cache before starting readLoop to avoid a race
	// where a SchemaChanged message arrives before the cache is set.
	if c.schemaCache != nil {
		ws.schemaCache = c.schemaCache
	}

	// Format negotiation already happened inside connect() (before ws.conn was
	// published), so the dispatcher can start straight away.
	ws.dispatcherDone = make(chan struct{})
	go ws.readLoop(ws.conn)

	return ws, nil
}

// ConnectWS creates a WebSocket client by deriving the WS URL from the base URL.
// Converts http→ws, https→wss (path /api/ws is appended during connect).
func (c *Client) ConnectWS() (*WebSocketClient, error) {
	wsURL := strings.Replace(c.baseURL, "https://", "wss://", 1)
	wsURL = strings.Replace(wsURL, "http://", "ws://", 1)
	return c.WebSocket(wsURL)
}

// EnableSchemaCache enables the in-memory schema cache on this client.
func (c *Client) EnableSchemaCache(ttl time.Duration, maxEntries int) {
	c.schemaCache = NewSchemaCache(SchemaCacheConfig{
		Enabled:    true,
		MaxEntries: maxEntries,
		TTL:        ttl,
	})
}

// GetSchemaCache returns the client's schema cache (may be nil if not enabled).
func (c *Client) GetSchemaCache() *SchemaCache {
	return c.schemaCache
}

// ExtractRecordID extracts the record ID from a record map using the
// schema cache's primary_key_alias for the collection.
func (c *Client) ExtractRecordID(collection string, record map[string]interface{}) string {
	if c.schemaCache != nil {
		return c.schemaCache.ExtractRecordID(collection, record)
	}
	// No cache — try defaults
	for _, key := range []string{"id", "_id"} {
		if id, ok := record[key]; ok {
			if s, ok := id.(string); ok {
				return s
			}
			// Handle typed wrapper {"type": "String", "value": "..."}
			if m, ok := id.(map[string]interface{}); ok {
				if v, ok := m["value"]; ok {
					if s, ok := v.(string); ok {
						return s
					}
				}
			}
		}
	}
	return ""
}

// connect establishes a WebSocket connection. A FRESH token is fetched from
// tokenProvider on every call so a since-expired JWT is refreshed (via the
// parent client's proactive-refresh mechanism) before each (re)connect.
func (ws *WebSocketClient) connect() error {
	u, err := url.Parse(ws.wsURL)
	if err != nil {
		return fmt.Errorf("invalid websocket URL: %w", err)
	}

	if u.Path == "" || u.Path == "/" {
		u.Path = "/api/ws"
	} else if !strings.HasSuffix(u.Path, "/api/ws") {
		u.Path = strings.TrimRight(u.Path, "/") + "/api/ws"
	}

	var token string
	if ws.tokenProvider != nil {
		// A redirected refresh refuses the dial: the upgrade is not sent.
		if token, err = ws.tokenProvider(); err != nil {
			return fmt.Errorf("websocket connection failed: %w", err)
		}
	}

	// The token travels in this header only: a URL is written to proxy and
	// server logs.
	dial := func(ctx context.Context) (*websocket.Conn, *http.Response, error) {
		header := http.Header{"Authorization": []string{"Bearer " + token}}
		return websocket.DefaultDialer.DialContext(ctx, u.String(), header)
	}

	// DialContext(ws.ctx) so Close()/cancel() can abort an in-flight dial
	// (DefaultDialer.HandshakeTimeout still bounds a hung handshake). This keeps
	// a reconnect-loop dial from blocking a clean shutdown. If ws.ctx is unset
	// (a manually constructed client), initialize a cancelable context now —
	// DialContext panics on a nil context, and ws.ctx/ws.cancel are also used by
	// Close(), reconnect(), and sendRequest(), which would otherwise panic.
	dialCtx := ws.ctx
	if dialCtx == nil {
		dialCtx = context.Background()
	}
	// Derive a cancelable context whenever EITHER ctx or cancel is unset — this
	// covers every manual-construction combination: nil ctx, ctx-without-cancel,
	// and cancel-without-ctx. Close()/reconnect() call ws.cancel(), and
	// sendRequest()/the subscribe loops deref ws.ctx (context.WithTimeout,
	// ws.ctx.Done()), so a nil in either field would panic.
	if ws.ctx == nil || ws.cancel == nil {
		dialCtx, ws.cancel = context.WithCancel(dialCtx)
		ws.ctx = dialCtx
	}
	conn, resp, err := dial(dialCtx)
	if err != nil && resp != nil && resp.StatusCode == http.StatusUnauthorized && ws.replaceToken != nil {
		// The server refused the token: it is replaced once and the upgrade is
		// sent once more.
		if token, err = ws.replaceToken(token); err != nil {
			return fmt.Errorf("websocket connection failed: %w", err)
		}
		conn, resp, err = dial(dialCtx)
	}
	if err != nil {
		// The dialer follows no redirect and reports any answer but the
		// upgrade as a bad handshake. A 3xx is returned with its status.
		switch {
		case resp == nil:
		case isRedirect(resp.StatusCode):
			err = refusedRedirect(resp.StatusCode, u, resp.Header.Get("Location"), false)
		case resp.StatusCode/100 == 3:
			err = &HTTPError{StatusCode: resp.StatusCode, Message: "the server did not accept the WebSocket upgrade"}
		}
		return fmt.Errorf("websocket connection failed: %w", err)
	}

	// Negotiate the wire format on the freshly-dialed conn BEFORE it is published
	// to ws.conn, so the Hello is guaranteed to be the very first frame. Once
	// ws.conn is visible, another goroutine (a concurrent Find/Subscribe/etc.
	// during a reconnect) could acquire writeMu and send an application frame that
	// races ahead of the handshake — and its response could then be swallowed by
	// the Welcome read. Doing this here, before the store, closes that window for
	// both the initial connect and every reconnect. No lock is held during the
	// handshake, so a concurrent Close() is still handled by the closing check
	// below (the conn is simply discarded).
	ws.negotiateFormat(conn)

	// A dial that completes in the instant before Close() runs still needs this
	// guard: don't store a connection Close() has already moved past, or it
	// leaks an open socket. Holding ws.mu across the closing check and the store
	// keeps it atomic vs Close(), which sets ws.closing under ws.mu before
	// nil'ing ws.conn.
	ws.mu.Lock()
	if ws.closing {
		ws.mu.Unlock()
		_ = conn.Close()
		return fmt.Errorf("websocket client closed during connect")
	}
	ws.writeMu.Lock()
	ws.conn = conn
	ws.writeMu.Unlock()
	ws.mu.Unlock()
	return nil
}

// Reconnect backoff bounds for the automatic reconnect loop.
const (
	reconnectBaseDelay = 200 * time.Millisecond
	reconnectMaxDelay  = 5 * time.Second

	// welcomeHandshakeTimeout bounds how long negotiateFormat waits for the
	// Welcome reply. The read returns as soon as the Welcome arrives, so this
	// only caps the wait when NO Welcome comes (a silent/old server) — keeping
	// it modest avoids adding that stall to such (re)connects. 2s comfortably
	// exceeds the handshake round-trip even on high-latency/cross-region links
	// (the server replies to the first frame immediately), so a real msgpack
	// Welcome is never missed.
	welcomeHandshakeTimeout = 2 * time.Second
)

// reconnect runs the automatic reconnect loop after an unexpected disconnect.
// It dials again with a FRESH token using capped exponential backoff + jitter,
// re-sends the subscribe request for every tracked subscription, then resumes
// the dispatcher. It exits cleanly if Close() is called while it is running.
func (ws *WebSocketClient) reconnect() {
	defer func() {
		ws.mu.Lock()
		ws.reconnecting = false
		ws.mu.Unlock()
	}()

	delay := reconnectBaseDelay
	for {
		// Bail out if the caller intentionally closed (or context cancelled).
		ws.mu.Lock()
		closing := ws.closing
		ws.mu.Unlock()
		if closing {
			return
		}
		select {
		case <-ws.ctx.Done():
			return
		default:
		}

		// Sleep the backoff window with jitter, but wake immediately on close.
		jitter := time.Duration(rand.Int64N(int64(delay)/2 + 1))
		wait := delay + jitter
		select {
		case <-ws.ctx.Done():
			return
		case <-time.After(wait):
		}

		ws.mu.Lock()
		closing = ws.closing
		hasSubs := len(ws.subscriptions) > 0
		ws.mu.Unlock()
		// Bail if closed, or if every subscription was removed while we were
		// backing off (e.g. an in-flight Subscribe failed and deleted its sub
		// after the drop had already spawned this loop). Reviving a connection
		// with nothing to replay would leak a zombie socket + readLoop. After
		// this exit a later Subscribe won't auto-redial, which is already true
		// today since Subscribe never calls connect().
		if closing || !hasSubs {
			return
		}

		if err := ws.connect(); err != nil {
			// A 3xx to the upgrade, or a redirected token refresh ahead of it, is
			// the server's answer: the reconnect ends.
			var refused *HTTPError
			if errors.As(err, &refused) {
				ws.abandonSubscriptions(err)
				return
			}
			// Dial failed — grow the backoff (capped) and retry.
			delay *= 2
			if delay > reconnectMaxDelay {
				delay = reconnectMaxDelay
			}
			continue
		}

		// Re-check after the dial: the last subscription may have been removed
		// while connect() was in flight (the pre-dial check only covers the
		// backoff window). If so, the just-opened socket has nothing to replay —
		// tear it down (mirroring Close()'s conn teardown) and stop rather than
		// leak a zombie connection + readLoop.
		ws.mu.Lock()
		shuttingDown := ws.closing
		stillHasSubs := len(ws.subscriptions) > 0
		ws.mu.Unlock()
		if shuttingDown || !stillHasSubs {
			ws.writeMu.Lock()
			conn := ws.conn
			ws.conn = nil
			ws.writeMu.Unlock()
			if conn != nil {
				_ = conn.Close()
			}
			return
		}

		// ws.conn is written by connect(), cleared by Close(), and read by
		// writeJSON() all under writeMu — read it under the same lock here. A
		// concurrent Close() may have nil'd it, in which case there is nothing
		// to resume.
		ws.writeMu.Lock()
		conn := ws.conn
		ws.writeMu.Unlock()
		if conn == nil {
			return
		}

		// Format negotiation already happened inside connect() on the freshly
		// dialed conn, before ws.conn was published — so the Hello was the first
		// frame and the negotiated format is set before any resubscribe write.
		// Re-send every tracked subscription so the server resumes pushing
		// notifications onto the still-open channels.
		ws.resubscribeAll()

		// Install a fresh dispatcherDone for the new readLoop and resume.
		ws.mu.Lock()
		if ws.closing {
			ws.mu.Unlock()
			return
		}
		ws.dispatcherDone = make(chan struct{})
		ws.mu.Unlock()

		go ws.readLoop(conn)
		return
	}
}

// abandonSubscriptions ends every subscription when a reconnect cannot
// succeed, closing its channel so the consumer stops waiting.
func (ws *WebSocketClient) abandonSubscriptions(cause error) {
	log.Printf("WebSocket reconnect stopped: %v", cause)
	ws.mu.Lock()
	defer ws.mu.Unlock()
	for collection, ch := range ws.subscriptions {
		delete(ws.subscriptions, collection)
		delete(ws.subParams, collection)
		close(ch)
	}
}

// resubscribeAll replays the subscribe request for every tracked subscription
// after a reconnect. It reads the tracked params under the lock, then sends
// each request with the lock released (writeJSON does its own locking).
func (ws *WebSocketClient) resubscribeAll() {
	ws.mu.Lock()
	params := make(map[string]SubscribeOptions, len(ws.subParams))
	for collection, opts := range ws.subParams {
		params[collection] = opts
	}
	ws.mu.Unlock()

	for collection, opts := range params {
		payload := map[string]interface{}{
			"collection": collection,
		}
		if opts.FilterField != "" {
			payload["filter_field"] = opts.FilterField
		}
		if opts.FilterValue != "" {
			payload["filter_value"] = opts.FilterValue
		}
		request := map[string]interface{}{
			"type":      "Subscribe",
			"messageId": ws.genMessageID(),
			"payload":   payload,
		}
		// Fire-and-forget: the subscribe ack is not awaited here. A write
		// failure means the connection dropped again; the next readLoop error
		// will retrigger the reconnect loop.
		_ = ws.writeJSON(request)
	}
}

func (ws *WebSocketClient) genMessageID() string {
	counter := ws.messageCounter.Add(1)
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), counter)
}

// writeJSON serializes all writes to the WebSocket connection.
func (ws *WebSocketClient) writeJSON(v interface{}) error {
	ws.writeMu.Lock()
	defer ws.writeMu.Unlock()
	if ws.conn == nil {
		return fmt.Errorf("websocket connection closed")
	}
	if ws.binary.Load() {
		data, err := msgpack.Marshal(v)
		if err != nil {
			return fmt.Errorf("websocket msgpack encode failed: %w", err)
		}
		return ws.conn.WriteMessage(websocket.BinaryMessage, data)
	}
	return ws.conn.WriteJSON(v)
}

// negotiateFormat runs the additive capability handshake on a freshly-dialed
// conn, before readLoop starts so the Welcome (or an older server's Error) is
// consumed here and never leaks into the response stream. It offers msgpack;
// if the server Welcomes msgpack this connection flips to binary frames,
// otherwise it stays on JSON text. Fully back-compatible: an older server that
// doesn't understand Hello replies with an Error (not a Welcome), or stays
// silent until the deadline, and the connection remains JSON. The handshake is
// best-effort — any failure leaves ws.binary false (JSON), never an error,
// because JSON always works.
func (ws *WebSocketClient) negotiateFormat(conn *websocket.Conn) {
	ws.binary.Store(false)
	hello := []byte(`{"type":"Hello","payload":{"formats":["msgpack","json"]}}`)
	ws.writeMu.Lock()
	werr := conn.WriteMessage(websocket.TextMessage, hello)
	ws.writeMu.Unlock()
	if werr != nil {
		return
	}
	// Bound the Welcome read so a silent/old server can't stall connect, then
	// clear the deadline so readLoop's blocking reads are unaffected.
	_ = conn.SetReadDeadline(time.Now().Add(welcomeHandshakeTimeout))
	_, data, err := conn.ReadMessage()
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return
	}
	var welcome struct {
		Type    string `json:"type"`
		Payload struct {
			Format string `json:"format"`
		} `json:"payload"`
	}
	if json.Unmarshal(data, &welcome) == nil &&
		welcome.Type == "Welcome" && welcome.Payload.Format == "msgpack" {
		ws.binary.Store(true)
	}
}

// msgpackToJSON transcodes one binary (msgpack) WS frame into JSON so the
// existing JSON-based dispatch (map[string]json.RawMessage + routeMessage)
// processes it unchanged. The transcode is value-identical to a JSON frame:
// any []byte (a msgpack bin, e.g. a Binary field) is rewritten as a number
// array, matching the exact wire shape the server uses for binary fields over
// JSON, so decoded data is the same regardless of negotiated transport.
func msgpackToJSON(data []byte) ([]byte, error) {
	var v interface{}
	if err := msgpack.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return json.Marshal(normalizeForJSON(v))
}

// normalizeForJSON makes a msgpack-decoded value json.Marshal-safe and
// wire-identical to the JSON transport: []byte becomes a number array (not
// base64), and any non-string map keys are coerced to strings (JSON object
// keys must be strings). Recurses through maps and slices.
func normalizeForJSON(v interface{}) interface{} {
	switch t := v.(type) {
	case []byte:
		nums := make([]interface{}, len(t))
		for i, b := range t {
			nums[i] = int(b)
		}
		return nums
	case map[string]interface{}:
		for k, val := range t {
			t[k] = normalizeForJSON(val)
		}
		return t
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			out[fmt.Sprintf("%v", k)] = normalizeForJSON(val)
		}
		return out
	case []interface{}:
		for i, val := range t {
			t[i] = normalizeForJSON(val)
		}
		return t
	default:
		return v
	}
}

// readLoop is the dispatcher goroutine that routes incoming messages.
// conn is passed as a parameter to avoid a data race with Close() which nils ws.conn.
func (ws *WebSocketClient) readLoop(conn *websocket.Conn) {
	// done is captured at loop start; reconnect() installs a fresh
	// dispatcherDone before spawning each new readLoop, so closing the
	// captured channel always signals the right Close() waiter.
	ws.mu.Lock()
	done := ws.dispatcherDone
	ws.mu.Unlock()

	for {
		messageType, data, err := conn.ReadMessage()
		if err != nil {
			// Connection dropped. Fail in-flight request/chat callers so they
			// don't hang, but KEEP subscription channels alive — a transient
			// drop must not permanently kill subscriptions. If this was an
			// intentional Close(), tear down for good; otherwise hand off to
			// the reconnect loop.
			ws.mu.Lock()
			pendingChans := make(map[string]chan wsResponse)
			for id, ch := range ws.pendingRequests {
				pendingChans[id] = ch
				delete(ws.pendingRequests, id)
			}
			chatChans := make(map[string]chan ChatStreamEvent)
			for id, ch := range ws.chatStreams {
				chatChans[id] = ch
				delete(ws.chatStreams, id)
			}
			closing := ws.closing
			// Reconnect exists solely to keep ACTIVE subscriptions alive across a
			// transient drop. With nothing to replay (a one-shot request or a
			// finished chat stream), an unexpected drop is terminal — tear down
			// instead of spinning a background reconnect loop.
			reconnect := !closing && len(ws.subscriptions) > 0
			// Collect subscription channels to close unless we're reconnecting
			// (in which case they stay open and get re-subscribed).
			var subChans map[string]chan MutationNotification
			if reconnect {
				ws.reconnecting = true
			} else {
				subChans = make(map[string]chan MutationNotification)
				for id, ch := range ws.subscriptions {
					subChans[id] = ch
					delete(ws.subscriptions, id)
				}
			}
			ws.mu.Unlock()

			// Send/close outside the lock to avoid deadlock
			for _, ch := range pendingChans {
				select {
				case ch <- wsResponse{Err: fmt.Errorf("connection closed: %w", err)}:
				default:
				}
			}
			for _, ch := range chatChans {
				select {
				case ch <- ChatStreamEvent{Type: "error", Error: "connection closed"}:
				default:
				}
				close(ch)
			}
			for _, ch := range subChans {
				close(ch)
			}

			// Mark connection as closed so subsequent writes fail fast
			ws.writeMu.Lock()
			ws.conn = nil
			ws.writeMu.Unlock()

			if !reconnect {
				// Terminal: either an intentional Close() or an unexpected drop
				// with no subscriptions to replay. End the dispatcher. Only an
				// intentional Close() cancels the context (so a still-usable
				// client isn't invalidated by a transient drop).
				if closing {
					ws.cancel()
				}
				close(done)
				return
			}

			// Unexpected drop WITH active subscriptions: spawn the reconnect loop
			// and end this dispatcher. reconnect() re-arms a fresh readLoop (and a
			// fresh dispatcherDone) on success. Signal this waiter, then hand off.
			close(done)
			go ws.reconnect()
			return
		}

		// A binary frame is msgpack: transcode it to JSON so the dispatch below
		// (and routeMessage's re-parses) run unchanged and value-identically to
		// the text transport. A non-transcodable frame is dropped, same as a
		// malformed JSON frame below.
		if messageType == websocket.BinaryMessage {
			jsonData, terr := msgpackToJSON(data)
			if terr != nil {
				continue
			}
			data = jsonData
		}

		var msg map[string]json.RawMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}

		var msgType string
		if t, ok := msg["type"]; ok {
			_ = json.Unmarshal(t, &msgType)
		}

		ws.routeMessage(msgType, msg, data)
	}
}

func (ws *WebSocketClient) routeMessage(msgType string, msg map[string]json.RawMessage, raw []byte) {
	switch msgType {
	case "Success", "Error":
		ws.routeRequestResponse(msgType, msg)

	case "MutationNotification":
		ws.routeMutationNotification(msg)

	case "ChatStreamChunk":
		ws.routeChatStreamChunk(msg)

	case "ChatStreamEnd":
		ws.routeChatStreamEnd(msg)

	case "ChatStreamError":
		ws.routeChatStreamError(msg)

	case "ClientToolCall":
		ws.routeClientToolCall(msg)

	case "SchemaChanged":
		ws.routeSchemaChanged(msg)
	}
}

func (ws *WebSocketClient) routeRequestResponse(msgType string, msg map[string]json.RawMessage) {
	ws.mu.Lock()

	// Extract the messageId from the top level, then from the payload. The
	// server echoes it top-level for Success/Error, but some message shapes
	// carry it in the payload, so check both before giving up.
	//
	// idFieldPresent tracks whether a message-id field was present ANYWHERE with
	// a usable (non-null, non-empty) value, even if it failed to parse into a
	// string (e.g. a malformed numeric/object id). This mirrors the TypeScript
	// client's truthiness check (`msg.messageId || msg.payload?.message_id`):
	// a present-but-unparseable id must still suppress the single-pending
	// fallback so a stray ack can't be misrouted to an unrelated request.
	var messageID string
	idFieldPresent := false
	extractID := func(m map[string]json.RawMessage) {
		for _, key := range []string{"messageId", "message_id"} {
			midRaw, ok := m[key]
			if !ok {
				continue
			}
			// JSON null or "" is not a usable id (and is falsy in the TS client).
			if trimmed := strings.TrimSpace(string(midRaw)); trimmed == "null" || trimmed == `""` {
				continue
			}
			idFieldPresent = true
			if messageID == "" {
				_ = json.Unmarshal(midRaw, &messageID)
			}
		}
	}
	extractID(msg)
	// Only fall through to the payload when the top level didn't yield a usable
	// id — a valid top-level messageId already sets idFieldPresent, so this skips
	// an avoidable unmarshal (and shortens the lock hold) on the hot path.
	if messageID == "" {
		if payloadRaw, ok := msg["payload"]; ok {
			var payload map[string]json.RawMessage
			if json.Unmarshal(payloadRaw, &payload) == nil {
				extractID(payload)
			}
		}
	}

	var target chan wsResponse

	if messageID != "" {
		if ch, ok := ws.pendingRequests[messageID]; ok {
			target = ch
			delete(ws.pendingRequests, messageID)
		}
	}

	// Fallback: the server didn't echo a usable messageId ANYWHERE — if exactly
	// one request is pending, deliver to it (sequential request/response). Gate
	// on `!idFieldPresent`, not "no top-level id field" nor just "messageID == ''":
	// a present id (e.g. a best-effort Unsubscribe ack, a late response for an
	// already-settled request, or even a malformed/unparseable id) must NOT be
	// misrouted to an unrelated in-flight request. (Matches the TypeScript
	// client's routing.)
	if target == nil && !idFieldPresent && len(ws.pendingRequests) == 1 {
		for id, ch := range ws.pendingRequests {
			target = ch
			delete(ws.pendingRequests, id)
			break
		}
	}

	ws.mu.Unlock()

	if target != nil {
		var resp wsResponse
		if msgType == "Error" {
			var errMsg string
			if raw, ok := msg["message"]; ok {
				_ = json.Unmarshal(raw, &errMsg)
			}
			if errMsg == "" {
				errMsg = "unknown error"
			}
			resp = wsResponse{Err: fmt.Errorf("websocket error: %s", errMsg)}
		} else {
			resp = wsResponse{Payload: msg["payload"]}
		}
		select {
		case target <- resp:
		default:
		}
	}
}

func (ws *WebSocketClient) routeMutationNotification(msg map[string]json.RawMessage) {
	payloadRaw, ok := msg["payload"]
	if !ok {
		return
	}

	var notification MutationNotification
	if err := json.Unmarshal(payloadRaw, &notification); err != nil {
		return
	}

	// Hold ws.mu across the lookup AND the send. The send is non-blocking
	// (select/default), so holding the lock cannot deadlock. Close() and
	// Unsubscribe() remove the channel from the map (and Close() closes it)
	// under this same lock, so a delivery here can never race a close() and
	// panic with "send on closed channel".
	ws.mu.Lock()
	if ch, ok := ws.subscriptions[notification.Collection]; ok {
		select {
		case ch <- notification:
		default:
			// Drop if the consumer is not keeping up.
		}
	}
	ws.mu.Unlock()
}

func (ws *WebSocketClient) extractChatID(msg map[string]json.RawMessage) string {
	payloadRaw, ok := msg["payload"]
	if !ok {
		return ""
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(payloadRaw, &payload) != nil {
		return ""
	}
	var chatID string
	if raw, ok := payload["chat_id"]; ok {
		_ = json.Unmarshal(raw, &chatID)
	}
	return chatID
}

func (ws *WebSocketClient) routeChatStreamChunk(msg map[string]json.RawMessage) {
	chatID := ws.extractChatID(msg)
	if chatID == "" {
		return
	}

	var payload struct {
		Content string `json:"content"`
	}
	if raw, ok := msg["payload"]; ok {
		if err := json.Unmarshal(raw, &payload); err != nil {
			return
		}
	}

	ws.mu.Lock()
	ch, ok := ws.chatStreams[chatID]
	ws.mu.Unlock()

	if ok {
		select {
		case ch <- ChatStreamEvent{Type: "chunk", Content: payload.Content}:
		default:
			// Drop if channel full — consumer is too slow
		}
	}
}

func (ws *WebSocketClient) routeChatStreamEnd(msg map[string]json.RawMessage) {
	chatID := ws.extractChatID(msg)
	if chatID == "" {
		return
	}

	var payload struct {
		MessageID       string          `json:"message_id"`
		TokenUsage      json.RawMessage `json:"token_usage"`
		ToolCallHistory json.RawMessage `json:"tool_call_history"`
		ExecutionTimeMs uint64          `json:"execution_time_ms"`
		ContextWindow   uint32          `json:"context_window"`
	}
	var unmarshalErr error
	if raw, ok := msg["payload"]; ok {
		unmarshalErr = json.Unmarshal(raw, &payload)
	}

	ws.mu.Lock()
	ch, ok := ws.chatStreams[chatID]
	if ok {
		delete(ws.chatStreams, chatID)
	}
	ws.mu.Unlock()

	if ok {
		if unmarshalErr != nil {
			// Send error event so consumer isn't left hanging
			select {
			case ch <- ChatStreamEvent{Type: "error", Error: "malformed end payload: " + unmarshalErr.Error()}:
			default:
			}
		} else {
			select {
			case ch <- ChatStreamEvent{
				Type:            "end",
				MessageID:       payload.MessageID,
				TokenUsage:      payload.TokenUsage,
				ToolCallHistory: payload.ToolCallHistory,
				ExecutionTimeMs: payload.ExecutionTimeMs,
				ContextWindow:   payload.ContextWindow,
			}:
			default:
			}
		}
		close(ch)
	}
}

func (ws *WebSocketClient) routeChatStreamError(msg map[string]json.RawMessage) {
	chatID := ws.extractChatID(msg)
	if chatID == "" {
		return
	}

	var payload struct {
		Error          string `json:"error"`
		Message        string `json:"message"`
		ErrorKind      string `json:"error_kind"`
		Provider       string `json:"provider"`
		ProviderStatus *int   `json:"provider_status"`
		RetryAfterSecs *int64 `json:"retry_after_secs"`
	}
	if raw, ok := msg["payload"]; ok {
		if err := json.Unmarshal(raw, &payload); err != nil {
			// Payload is malformed — still need to close the stream
			payload.Error = "malformed error payload: " + err.Error()
		}
	}

	errMsg := payload.Error
	if errMsg == "" {
		errMsg = payload.Message
	}
	if errMsg == "" {
		errMsg = "unknown error"
	}

	ws.mu.Lock()
	ch, ok := ws.chatStreams[chatID]
	if ok {
		delete(ws.chatStreams, chatID)
	}
	ws.mu.Unlock()

	if ok {
		event := ChatStreamEvent{Type: "error", Error: errMsg}
		// As on the SSE route: the classification travels as one unit, and
		// without an error_kind none of it is carried.
		if payload.ErrorKind != "" {
			event.ErrorKind = payload.ErrorKind
			event.Provider = payload.Provider
			event.ProviderStatus = payload.ProviderStatus
			event.RetryAfterSecs = payload.RetryAfterSecs
		}
		select {
		case ch <- event:
		default:
		}
		close(ch)
	}
}

func (ws *WebSocketClient) routeClientToolCall(msg map[string]json.RawMessage) {
	chatID := ws.extractChatID(msg)
	if chatID == "" {
		return
	}

	var payload struct {
		CallID    string          `json:"call_id"`
		ToolName  string          `json:"tool_name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if raw, ok := msg["payload"]; ok {
		if err := json.Unmarshal(raw, &payload); err != nil {
			return
		}
	}

	ws.mu.Lock()
	ch, ok := ws.chatStreams[chatID]
	ws.mu.Unlock()

	if ok {
		select {
		case ch <- ChatStreamEvent{
			Type:      "toolCall",
			ChatID:    chatID,
			CallID:    payload.CallID,
			ToolName:  payload.ToolName,
			Arguments: payload.Arguments,
		}:
		default:
			// Drop if channel full — consumer is too slow
		}
	}
}

func (ws *WebSocketClient) sendRequest(request interface{}, messageID string) (json.RawMessage, error) {
	ch := make(chan wsResponse, 1)

	ctx, cancel := context.WithTimeout(ws.ctx, 30*time.Second)
	defer cancel()

	ws.mu.Lock()
	ws.pendingRequests[messageID] = ch
	ws.mu.Unlock()

	if err := ws.writeJSON(request); err != nil {
		ws.mu.Lock()
		delete(ws.pendingRequests, messageID)
		ws.mu.Unlock()
		return nil, fmt.Errorf("failed to send request: %w", err)
	}

	select {
	case resp := <-ch:
		if resp.Err != nil {
			return nil, resp.Err
		}
		return resp.Payload, nil
	case <-ctx.Done():
		ws.mu.Lock()
		delete(ws.pendingRequests, messageID)
		ws.mu.Unlock()
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("request timeout")
		}
		return nil, fmt.Errorf("context cancelled")
	}
}

// FindAll finds all records in a collection via WebSocket.
func (ws *WebSocketClient) FindAll(collection string) ([]Record, error) {
	messageID := ws.genMessageID()
	request := map[string]interface{}{
		"type":      "FindAll",
		"messageId": messageID,
		"payload": map[string]string{
			"collection": collection,
		},
	}

	payloadRaw, err := ws.sendRequest(request, messageID)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Data []Record `json:"data"`
	}
	if err := json.Unmarshal(payloadRaw, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal FindAll response: %w", err)
	}

	return payload.Data, nil
}

// Subscribe subscribes to mutation notifications on a collection.
// Returns a channel that receives MutationNotification events.
func (ws *WebSocketClient) Subscribe(collection string, opts ...SubscribeOptions) (<-chan MutationNotification, error) {
	messageID := ws.genMessageID()

	payload := map[string]interface{}{
		"collection": collection,
	}
	if len(opts) > 0 {
		if opts[0].FilterField != "" {
			payload["filter_field"] = opts[0].FilterField
		}
		if opts[0].FilterValue != "" {
			payload["filter_value"] = opts[0].FilterValue
		}
	}

	request := map[string]interface{}{
		"type":      "Subscribe",
		"messageId": messageID,
		"payload":   payload,
	}

	// Capture the params for replay after an automatic reconnect.
	var subOpts SubscribeOptions
	if len(opts) > 0 {
		subOpts = opts[0]
	}

	// Register subscription channel before sending
	ch := make(chan MutationNotification, 64)
	ws.mu.Lock()
	if _, exists := ws.subscriptions[collection]; exists {
		ws.mu.Unlock()
		return nil, fmt.Errorf("already subscribed to collection %q", collection)
	}
	ws.subscriptions[collection] = ch
	ws.subParams[collection] = subOpts
	ws.mu.Unlock()

	_, err := ws.sendRequest(request, messageID)
	if err != nil {
		ws.mu.Lock()
		delete(ws.subscriptions, collection)
		delete(ws.subParams, collection)
		ws.mu.Unlock()
		return nil, err
	}

	return ch, nil
}

// Unsubscribe stops delivery for a collection: it sends a best-effort
// Unsubscribe frame to the server (so the server stops streaming mutations for
// this collection on this connection), removes the local subscription so it is
// no longer replayed on reconnect, and closes its notification channel.
// It is safe to call for a collection that is not currently subscribed (no-op).
//
// The server frame is best-effort: if the socket is already gone the local
// teardown is sufficient, since the server drops all subscriptions when the
// connection closes. A unique messageId is attached purely so the server can
// echo it on its ack: Unsubscribe registers no pending request, so the
// dispatcher finds no match and silently discards the ack. The id stops that
// unmatched ack from falling through to the single-pending-request heuristic
// and being misrouted to an unrelated in-flight request.
func (ws *WebSocketClient) Unsubscribe(collection string) {
	ws.mu.Lock()
	ch, ok := ws.subscriptions[collection]
	delete(ws.subscriptions, collection)
	delete(ws.subParams, collection)
	ws.mu.Unlock()
	if !ok {
		return
	}
	close(ch)

	_ = ws.writeJSON(map[string]interface{}{
		"type":      "Unsubscribe",
		"messageId": ws.genMessageID(),
		"payload":   map[string]interface{}{"collection": collection},
	})
}

// ChatSend sends a chat message and returns a channel of streaming events.
// The channel is closed when the stream ends or errors.
func (ws *WebSocketClient) ChatSend(chatID, message string, opts ...ChatSendOptions) (<-chan ChatStreamEvent, error) {
	payload := map[string]interface{}{
		"chat_id": chatID,
		"message": message,
	}

	if len(opts) > 0 {
		o := opts[0]
		if o.BypassRipple != nil {
			payload["bypass_ripple"] = *o.BypassRipple
		}
		if o.ClientTools != nil {
			payload["client_tools"] = o.ClientTools
		}
		if o.MaxIterations != nil {
			payload["max_iterations"] = *o.MaxIterations
		}
		if o.ConfirmTools != nil {
			payload["confirm_tools"] = o.ConfirmTools
		}
		if o.ExcludeTools != nil {
			payload["exclude_tools"] = o.ExcludeTools
		}
	}

	request := map[string]interface{}{
		"type":    "ChatSend",
		"payload": payload,
	}

	ch := make(chan ChatStreamEvent, 64)
	ws.mu.Lock()
	if _, exists := ws.chatStreams[chatID]; exists {
		ws.mu.Unlock()
		return nil, fmt.Errorf("chat stream already active for chatID %q", chatID)
	}
	ws.chatStreams[chatID] = ch
	ws.mu.Unlock()

	if err := ws.writeJSON(request); err != nil {
		ws.mu.Lock()
		delete(ws.chatStreams, chatID)
		ws.mu.Unlock()
		return nil, fmt.Errorf("failed to send chat request: %w", err)
	}

	return ch, nil
}

// RegisterClientTools registers client-side tool definitions for a chat session.
func (ws *WebSocketClient) RegisterClientTools(chatID string, tools []ClientToolDefinition) error {
	messageID := ws.genMessageID()
	request := map[string]interface{}{
		"type":      "RegisterClientTools",
		"messageId": messageID,
		"payload": map[string]interface{}{
			"chat_id": chatID,
			"tools":   tools,
		},
	}

	_, err := ws.sendRequest(request, messageID)
	return err
}

// CancelChat aborts an in-flight chat stream by chat_id. The server
// fires the matching CancellationToken, drops the LLM HTTP call, and
// skips persisting the assistant message. Pre-fix on the Rust client
// side, dropping the stream channel only halted local chunk delivery —
// the LLM kept generating server-side and the "cancelled" turn still
// landed in /history. The Go client never had that bug because there
// was no cancel API at all; this method closes the gap.
//
// Connection: requires an active WS (caller must have already called
// ChatSend or another method that establishes the connection). The
// cancel itself is idempotent on the server — sending it for a
// chat_id with no in-flight stream is a no-op and does not error.
func (ws *WebSocketClient) CancelChat(chatID string) error {
	request := map[string]interface{}{
		"type": "CancelChat",
		"payload": map[string]interface{}{
			"chat_id": chatID,
		},
	}
	return ws.writeJSON(request)
}

// SendToolResult sends a tool result back to the server during a chat stream.
func (ws *WebSocketClient) SendToolResult(chatID, callID string, success bool, result interface{}, errMsg string) error {
	payload := map[string]interface{}{
		"chat_id": chatID,
		"call_id": callID,
		"success": success,
	}
	if result != nil {
		payload["result"] = result
	}
	if errMsg != "" {
		payload["error"] = errMsg
	}

	request := map[string]interface{}{
		"type":    "ClientToolResult",
		"payload": payload,
	}

	return ws.writeJSON(request)
}

// RawCompletion performs a stateless raw LLM completion via WebSocket.
//
// Sends a RawComplete message and waits for the Success response.
// Preferred over HTTP for deployed instances: the persistent WSS
// connection is already authenticated and won't be killed by reverse
// proxy timeouts.
func (ws *WebSocketClient) RawCompletion(request RawCompletionRequest) (*RawCompletionResponse, error) {
	messageID := ws.genMessageID()

	payload := map[string]interface{}{
		"system_prompt": request.SystemPrompt,
		"message":       request.Message,
	}
	if request.Provider != nil {
		payload["provider"] = *request.Provider
	}
	if request.Model != nil {
		payload["model"] = *request.Model
	}
	if request.MaxTokens != nil {
		payload["max_tokens"] = *request.MaxTokens
	}

	req := map[string]interface{}{
		"type":      "RawComplete",
		"messageId": messageID,
		"payload":   payload,
	}

	payloadRaw, err := ws.sendRequest(req, messageID)
	if err != nil {
		return nil, err
	}

	var result struct {
		Data struct {
			Content string `json:"content"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payloadRaw, &result); err != nil {
		return nil, fmt.Errorf("failed to unmarshal RawCompletion response: %w", err)
	}

	return &RawCompletionResponse{Content: result.Data.Content}, nil
}

// SetSchemaCache attaches a schema cache for automatic invalidation on SchemaChanged events.
func (ws *WebSocketClient) SetSchemaCache(cache *SchemaCache) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.schemaCache = cache
}

func (ws *WebSocketClient) routeSchemaChanged(msg map[string]json.RawMessage) {
	payloadRaw, ok := msg["payload"]
	if !ok {
		return
	}
	var payload struct {
		Collection      string `json:"collection"`
		Version         uint64 `json:"version"`
		PrimaryKeyAlias string `json:"primary_key_alias"`
	}
	if json.Unmarshal(payloadRaw, &payload) != nil {
		return
	}
	ws.mu.Lock()
	cache := ws.schemaCache
	ws.mu.Unlock()
	if cache != nil {
		cache.HandleSchemaChanged(payload.Collection, payload.Version, payload.PrimaryKeyAlias)
	}
}

// sendCRUD is a helper for all CRUD operations: build request, send, extract data from response.
func (ws *WebSocketClient) sendCRUD(msgType string, payload map[string]interface{}) (json.RawMessage, error) {
	messageID := ws.genMessageID()
	request := map[string]interface{}{
		"type":      msgType,
		"messageId": messageID,
		"payload":   payload,
	}
	return ws.sendRequest(request, messageID)
}

// sendUnitCRUD sends a message the server defines as taking no arguments. Its
// frame carries no payload key: a unit message is rejected when it arrives with
// an empty object as its payload.
func (ws *WebSocketClient) sendUnitCRUD(msgType string) (json.RawMessage, error) {
	messageID := ws.genMessageID()
	request := map[string]interface{}{
		"type":      msgType,
		"messageId": messageID,
	}
	return ws.sendRequest(request, messageID)
}

// extractData pulls the "data" field from a response payload.
func extractData(payloadRaw json.RawMessage) (json.RawMessage, error) {
	var wrapper struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payloadRaw, &wrapper); err != nil {
		return payloadRaw, nil // Return raw if no "data" wrapper
	}
	if wrapper.Data != nil {
		return wrapper.Data, nil
	}
	return payloadRaw, nil
}

// =========================================================================
// WS CRUD Methods — Full Parity with Server
// =========================================================================

// Insert inserts a single record into a collection via WebSocket.
func (ws *WebSocketClient) Insert(collection string, record map[string]interface{}, bypassRipple ...bool) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
		"record":     record,
	}
	if len(bypassRipple) > 0 {
		payload["bypass_ripple"] = bypassRipple[0]
	}
	resp, err := ws.sendCRUD("Insert", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// Query queries records from a collection via WebSocket.
func (ws *WebSocketClient) Query(collection string, opts ...QueryOptions) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.Filter != nil {
			payload["filter"] = o.Filter
		}
		if o.Sort != nil {
			payload["sort"] = o.Sort
		}
		if o.Limit > 0 {
			payload["limit"] = o.Limit
		}
		if o.Skip > 0 {
			payload["skip"] = o.Skip
		}
	}
	resp, err := ws.sendCRUD("Query", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// QueryOptions are optional parameters for WS Query.
type QueryOptions struct {
	Filter interface{} `json:"filter,omitempty"`
	Sort   interface{} `json:"sort,omitempty"`
	Limit  int         `json:"limit,omitempty"`
	Skip   int         `json:"skip,omitempty"`
}

// FindByID finds a single record by ID via WebSocket.
func (ws *WebSocketClient) FindByID(collection, id string) (json.RawMessage, error) {
	resp, err := ws.sendCRUD("FindById", map[string]interface{}{
		"collection": collection,
		"id":         id,
	})
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// Update updates a record by ID via WebSocket.
func (ws *WebSocketClient) Update(collection, id string, record map[string]interface{}, bypassRipple ...bool) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
		"id":         id,
		"record":     record,
	}
	if len(bypassRipple) > 0 {
		payload["bypass_ripple"] = bypassRipple[0]
	}
	resp, err := ws.sendCRUD("Update", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// Delete deletes a record by ID via WebSocket.
func (ws *WebSocketClient) Delete(collection, id string, bypassRipple ...bool) error {
	payload := map[string]interface{}{
		"collection": collection,
		"id":         id,
	}
	if len(bypassRipple) > 0 {
		payload["bypass_ripple"] = bypassRipple[0]
	}
	_, err := ws.sendCRUD("Delete", payload)
	return err
}

// BatchInsert inserts multiple records at once via WebSocket.
func (ws *WebSocketClient) BatchInsert(collection string, records []map[string]interface{}, bypassRipple ...bool) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
		"records":    records,
	}
	if len(bypassRipple) > 0 {
		payload["bypass_ripple"] = bypassRipple[0]
	}
	resp, err := ws.sendCRUD("BatchInsert", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// BatchUpdate updates multiple records at once via WebSocket.
// Each update is a [id, data] pair.
func (ws *WebSocketClient) BatchUpdate(collection string, updates [][2]interface{}, bypassRipple ...bool) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
		"updates":    updates,
	}
	if len(bypassRipple) > 0 {
		payload["bypass_ripple"] = bypassRipple[0]
	}
	resp, err := ws.sendCRUD("BatchUpdate", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// BatchDelete deletes multiple records by IDs via WebSocket.
func (ws *WebSocketClient) BatchDelete(collection string, ids []string, bypassRipple ...bool) error {
	payload := map[string]interface{}{
		"collection": collection,
		"ids":        ids,
	}
	if len(bypassRipple) > 0 {
		payload["bypass_ripple"] = bypassRipple[0]
	}
	_, err := ws.sendCRUD("BatchDelete", payload)
	return err
}

// textSearchLanguage is the language a WebSocket TextSearch sends with its
// options. The server requires the field in the options, so a search that
// sends options always names one, and english is the server's default
// language. The caller cannot choose another yet (ekoDB/ekodb-client-go#130).
const textSearchLanguage = "english"

// TextSearch performs full-text search via WebSocket.
func (ws *WebSocketClient) TextSearch(collection, query string, fields []string, limit int) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
		"query":      query,
	}
	// The server names the field list search_fields, and its options require
	// language, so they carry the server's own default (ekoDB/ekodb-client-go#125).
	opts := map[string]interface{}{}
	if len(fields) > 0 {
		opts["search_fields"] = fields
	}
	if limit > 0 {
		opts["limit"] = limit
	}
	if len(opts) > 0 {
		opts["language"] = textSearchLanguage
		payload["options"] = opts
	}
	resp, err := ws.sendCRUD("TextSearch", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// DistinctValues returns distinct values for a field via WebSocket.
func (ws *WebSocketClient) DistinctValues(collection, field string, filter ...interface{}) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
		"field":      field,
	}
	if len(filter) > 0 && filter[0] != nil {
		payload["filter"] = filter[0]
	}
	resp, err := ws.sendCRUD("DistinctValues", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// UpdateWithAction applies an atomic field action to a record via WebSocket.
func (ws *WebSocketClient) UpdateWithAction(collection, id, action, field string, value ...interface{}) (json.RawMessage, error) {
	payload := map[string]interface{}{
		"collection": collection,
		"id":         id,
		"action":     action,
		"field":      field,
	}
	if len(value) > 0 && value[0] != nil {
		payload["value"] = value[0]
	}
	resp, err := ws.sendCRUD("UpdateWithAction", payload)
	if err != nil {
		return nil, err
	}
	return extractData(resp)
}

// CreateCollection creates a new collection with optional schema via WebSocket.
func (ws *WebSocketClient) CreateCollection(name string, schema ...interface{}) error {
	payload := map[string]interface{}{
		"name": name,
	}
	if len(schema) > 0 && schema[0] != nil {
		payload["schema"] = schema[0]
	} else {
		// With no schema, an empty one: a schema always has a fields object
		// (ekoDB/ekodb-client-go#125).
		payload["schema"] = map[string]interface{}{"fields": map[string]interface{}{}}
	}
	_, err := ws.sendCRUD("CreateCollection", payload)
	return err
}

// ListCollections lists all collections via WebSocket.
func (ws *WebSocketClient) ListCollections() ([]string, error) {
	resp, err := ws.sendUnitCRUD("GetCollections")
	if err != nil {
		return nil, err
	}
	data, err := extractData(resp)
	if err != nil {
		return nil, err
	}
	var collections []string
	if err := json.Unmarshal(data, &collections); err != nil {
		return nil, fmt.Errorf("failed to unmarshal collections: %w", err)
	}
	return collections, nil
}

// DeleteCollection deletes a collection via WebSocket.
func (ws *WebSocketClient) DeleteCollection(name string) error {
	_, err := ws.sendCRUD("DeleteCollection", map[string]interface{}{
		"name": name,
	})
	return err
}

// Close closes the WebSocket connection and cleans up resources. It marks the
// client as closing FIRST so any in-flight reconnect loop exits cleanly and the
// dispatcher does not treat the resulting read error as a transient drop.
func (ws *WebSocketClient) Close() error {
	ws.mu.Lock()
	if ws.closing {
		// Already closing/closed — idempotent.
		ws.mu.Unlock()
		return nil
	}
	ws.closing = true
	reconnecting := ws.reconnecting
	done := ws.dispatcherDone
	// Close subscription channels so callers ranging over them unblock. The
	// reconnect loop is gated on ws.closing, so it will not replay these.
	for collection, ch := range ws.subscriptions {
		delete(ws.subscriptions, collection)
		delete(ws.subParams, collection)
		close(ch)
	}
	ws.mu.Unlock()

	// Cancel context first so the reconnect loop's sleep/dial wakes and exits.
	ws.cancel()

	ws.writeMu.Lock()
	conn := ws.conn
	ws.conn = nil
	ws.writeMu.Unlock()

	var err error
	if conn != nil {
		err = conn.Close()
	}

	// Only wait on the dispatcher if a readLoop is actually running. When a
	// reconnect loop is mid-backoff there is no live dispatcher to drain (its
	// previous done was already closed), so waiting would block forever.
	if conn != nil && !reconnecting && done != nil {
		<-done
	}
	return err
}
