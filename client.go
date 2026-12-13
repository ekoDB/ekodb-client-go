// Package ekodb provides a Go client for ekoDB
package ekodb

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

// SerializationFormat represents the serialization format for client-server communication
type SerializationFormat int

const (
	// MessagePack format (binary, 2-3x faster) - DEFAULT for best performance
	MessagePack SerializationFormat = iota
	// JSON format (human-readable, opt-in for debugging)
	JSON
)

// RateLimitInfo contains rate limit information from the server
type RateLimitInfo struct {
	Limit     int   // Maximum requests allowed per window
	Remaining int   // Requests remaining in current window
	Reset     int64 // Unix timestamp when the rate limit resets
}

// IsNearLimit checks if approaching rate limit (less than 10% remaining)
func (r *RateLimitInfo) IsNearLimit() bool {
	threshold := float64(r.Limit) * 0.1
	return float64(r.Remaining) <= threshold
}

// IsExceeded checks if the rate limit has been exceeded
func (r *RateLimitInfo) IsExceeded() bool {
	return r.Remaining == 0
}

// RemainingPercentage returns the percentage of requests remaining
func (r *RateLimitInfo) RemainingPercentage() float64 {
	return (float64(r.Remaining) / float64(r.Limit)) * 100.0
}

// RateLimitError represents a rate limit error
type RateLimitError struct {
	RetryAfterSecs int
	Message        string
}

func (e *RateLimitError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("rate limit exceeded, retry after %d seconds", e.RetryAfterSecs)
}

// HTTPError represents an HTTP error with status code.
//
// No redirect is followed. A call whose request, or a token exchange made for
// it, is answered with a 301, 302, 303, 307 or 308 fails with an HTTPError of
// that status, or an error wrapping one, and does not send what was redirected
// again. Message names the target without user information, query or fragment
// (its origin only on the client behind an AdminClient), or says that no address
// could be read. A request refused for its own redirect reached the server, so a
// refused write may already have been applied.
//
// For a failed call on an existing transaction (CommitTransaction,
// RollbackTransaction, CreateSavepoint, RollbackToSavepoint and
// ReleaseSavepoint) that is not a refused redirect, Message is the server's
// error text (the raw body when the body is not the JSON error) and Retryable
// is the server's retryable flag:
// true means begin a new transaction and run the work again, since the client
// never re-sends those calls itself. On a client that redacts errors (the one
// behind an AdminClient), Message is "admin request failed" instead of the
// server's text, and Retryable still carries the flag. Retryable is false for
// every other call (BeginTransaction and GetTransactionStatus included) and
// whenever the flag is absent or not a boolean.
type HTTPError struct {
	StatusCode int
	Message    string
	Retryable  bool
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("request failed with status %d: %s", e.StatusCode, e.Message)
}

// IsNotFound checks if the error is a 404 Not Found error
func (e *HTTPError) IsNotFound() bool {
	return e.StatusCode == 404
}

// TokenSource returns a bearer token the server accepts. A client configured
// with one authenticates with the tokens it returns in place of an API key: it
// never requests /api/auth/token and holds no API key.
//
// The client calls it when it holds no token, when the cached token expires
// within 60 seconds (a token that carries no readable exp claim is kept for an
// hour), and once when the server answers a request with a 401. Calls are not
// concurrent. An error, or a token that is empty or only whitespace, fails the
// call that needed the token; nothing is sent and there is no fallback.
//
// A TokenSource must not call the client it was given to.
type TokenSource func() (string, error)

// ClientConfig contains configuration options for the client. Exactly one of
// APIKey and TokenSource must be set.
type ClientConfig struct {
	BaseURL     string              // Base URL of the ekoDB server
	APIKey      string              // API key for authentication
	TokenSource TokenSource         // Source of bearer tokens, in place of an API key
	ShouldRetry bool                // Enable automatic retries (default: true)
	MaxRetries  int                 // Maximum number of retry attempts (default: 3)
	Timeout     time.Duration       // Request timeout (default: 30s)
	Format      SerializationFormat // Serialization format (default: MessagePack for best performance, use JSON for debugging)
}

// Client represents an ekoDB client
type Client struct {
	// Secret-bearing admin requests never expose remote errors or request URLs.
	// A refused redirect names the origin the server pointed to.
	redactErrors  bool
	baseURL       string
	apiKey        string
	tokenSource   TokenSource
	token         string
	tokenExpiry   int64        // Unix timestamp (seconds) when the cached token expires
	tokenMu       sync.RWMutex // Held across a token exchange
	cachedMu      sync.RWMutex // Guards writes of token for CachedToken; never held across a request
	httpClient    *http.Client // Normal requests (has Timeout)
	streamClient  *http.Client // SSE streaming (no Timeout, only dial timeout)
	shouldRetry   bool
	maxRetries    int
	format        SerializationFormat
	rateLimitInfo *RateLimitInfo
	rateLimitMu   sync.RWMutex // Guards rateLimitInfo (written per response, read by callers)
	schemaCache   *SchemaCache // Optional schema cache for primary_key_alias resolution
}

// Record represents a document in ekoDB
type Record map[string]interface{}

// Query represents a query for finding records
type Query struct {
	Limit  *int                   `json:"limit,omitempty"`
	Offset *int                   `json:"offset,omitempty"`
	Filter map[string]interface{} `json:"filter,omitempty"`
}

// NewClient creates a new ekoDB client (legacy signature for backward compatibility)
func NewClient(baseURL, apiKey string) (*Client, error) {
	return NewClientWithConfig(ClientConfig{
		BaseURL:     baseURL,
		APIKey:      apiKey,
		ShouldRetry: true,
		MaxRetries:  3,
		Timeout:     30 * time.Second,
	})
}

// NewClientWithConfig creates a new ekoDB client with configuration. The
// configuration names exactly one credential, an APIKey or a TokenSource, and
// the client obtains its first token from it before it is returned.
func NewClientWithConfig(config ClientConfig) (*Client, error) {
	switch {
	case config.APIKey != "" && config.TokenSource != nil:
		return nil, errors.New("APIKey and TokenSource are both set: configure exactly one")
	case config.APIKey == "" && config.TokenSource == nil:
		return nil, errors.New("APIKey or TokenSource is required")
	}
	client := newUninitializedClient(config)
	if err := client.refreshToken(); err != nil {
		return nil, fmt.Errorf("failed to get auth token: %w", err)
	}
	return client, nil
}

func newUninitializedClient(config ClientConfig) *Client {
	// Set defaults
	if config.Timeout == 0 {
		config.Timeout = 30 * time.Second
	}
	if config.MaxRetries == 0 {
		config.MaxRetries = 3
	}

	// Create HTTP client with automatic gzip compression support
	// The default transport handles Accept-Encoding and decompression automatically
	client := &Client{
		baseURL:     config.BaseURL,
		apiKey:      config.APIKey,
		tokenSource: config.TokenSource,
		shouldRetry: config.ShouldRetry,
		maxRetries:  config.MaxRetries,
		format:      config.Format, // Default is MessagePack (0 value = MessagePack)
	}
	client.httpClient = &http.Client{
		Timeout: config.Timeout,
		// http.DefaultTransport is read when a request is sent.
		Transport: client.refuseRedirects(roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return http.DefaultTransport.RoundTrip(req)
		})),
	}
	// streamClient has no request Timeout so SSE streams aren't killed
	// mid-flight. Only the TCP dial phase is bounded.
	client.streamClient = &http.Client{
		Transport: client.refuseRedirects(&http.Transport{
			DialContext: (&net.Dialer{
				Timeout: config.Timeout,
			}).DialContext,
		}),
	}

	return client
}

// GetRateLimitInfo returns the current rate limit information
func (c *Client) GetRateLimitInfo() *RateLimitInfo {
	c.rateLimitMu.RLock()
	defer c.rateLimitMu.RUnlock()
	return c.rateLimitInfo
}

// IsNearRateLimit checks if approaching rate limit
func (c *Client) IsNearRateLimit() bool {
	c.rateLimitMu.RLock()
	defer c.rateLimitMu.RUnlock()
	if c.rateLimitInfo == nil {
		return false
	}
	return c.rateLimitInfo.IsNearLimit()
}

// getToken returns the current token (thread-safe).
// If the cached token is about to expire (within 60 seconds), it proactively
// refreshes to avoid returning a token that will expire mid-request. A refresh
// that fails is logged and the cached token returned, except one refused for a
// redirect: that refusal is returned, with no token.
//
// A client with a token source asks the source instead, also when it holds no
// token, and returns the source's failure: it has no fallback.
func (c *Client) getToken() (string, error) {
	if c.tokenSource != nil {
		return c.sourceToken()
	}
	c.tokenMu.RLock()
	token := c.token
	expiry := c.tokenExpiry
	c.tokenMu.RUnlock()

	// If we have an expiry and it's within 60 seconds, proactively refresh
	if token != "" && expiry > 0 {
		now := time.Now().Unix()
		if now+60 >= expiry {
			log.Printf("Token expiring soon (%ds left), refreshing proactively", expiry-now)
			if err := c.refreshToken(); err != nil {
				if isRefusedRedirect(err) {
					return "", err
				}
				log.Printf("Proactive token refresh failed: %v (returning existing token)", err)
				return token, nil // Return existing token as fallback
			}
			c.tokenMu.RLock()
			token = c.token
			c.tokenMu.RUnlock()
		}
	}

	return token, nil
}

// sourceToken returns the cached token of a client with a token source, asking
// the source when none is cached or the cached one expires within 60 seconds.
func (c *Client) sourceToken() (string, error) {
	c.tokenMu.RLock()
	token, fresh := c.token, c.tokenIsFresh()
	c.tokenMu.RUnlock()
	if fresh {
		return token, nil
	}

	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	// Another goroutine may have asked the source while this one waited.
	if c.tokenIsFresh() {
		return c.token, nil
	}
	return c.askTokenSource()
}

// tokenIsFresh reports whether a token is cached with more than 60 seconds
// left. The caller holds tokenMu.
func (c *Client) tokenIsFresh() bool {
	return c.token != "" && time.Now().Unix()+60 < c.tokenExpiry
}

// askTokenSource caches and returns a new token from the source. The caller
// holds tokenMu.
func (c *Client) askTokenSource() (string, error) {
	token, err := c.tokenSource()
	if err != nil {
		return "", fmt.Errorf("token source failed: %w", err)
	}
	if strings.TrimSpace(token) == "" {
		return "", errors.New("token source returned an empty token")
	}
	c.cacheToken(token)
	return token, nil
}

// cacheToken caches token with the expiry its exp claim names, or one hour
// when it carries none that can be read. The caller holds tokenMu.
func (c *Client) cacheToken(token string) {
	c.setToken(token)
	if exp, ok := extractJWTExpiry(token); ok {
		c.tokenExpiry = exp
	} else {
		c.tokenExpiry = time.Now().Unix() + 3600
	}
}

// replaceRejectedToken returns a token to send in place of rejected, which the
// server answered with a 401. When the cached token already differs from
// rejected, another request has replaced it and that one is returned; otherwise
// the source is asked. So requests rejected with the same token share one
// replacement when the source gives a different token, and a source that
// repeats the rejected token is asked once by each of them.
func (c *Client) replaceRejectedToken(rejected string) (string, error) {
	if err := c.refreshTokenIfStale(rejected); err != nil {
		return "", err
	}
	return c.getToken()
}

// streamToken returns the token a stream request is sent with, fetching one when
// none is cached.
func (c *Client) streamToken() (string, error) {
	token, err := c.getToken()
	if err == nil && token == "" {
		if err = c.refreshToken(); err == nil {
			token, err = c.getToken()
		}
	}
	if err != nil {
		return "", fmt.Errorf("failed to get auth token: %w", err)
	}
	return token, nil
}

// openStream sends the stream request that build returns, with the client's
// token. When the server answers a client with a token source with a 401, the
// token is replaced once and the request is sent once more; the answer to that
// second request is returned whatever its status. A client with an API key gets
// the 401 back. A request that could not be sent fails with failure and its
// cause.
func (c *Client) openStream(failure string, build func() (*http.Request, error)) (*http.Response, error) {
	token, err := c.streamToken()
	if err != nil {
		return nil, err
	}
	send := func() (*http.Response, error) {
		req, err := build()
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := do(c.streamClient, req)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", failure, err)
		}
		return resp, nil
	}

	resp, err := send()
	if err != nil || resp.StatusCode != http.StatusUnauthorized || c.tokenSource == nil {
		return resp, err
	}
	_ = resp.Body.Close()
	if token, err = c.replaceRejectedToken(token); err != nil {
		return nil, fmt.Errorf("failed to refresh token: %w", err)
	}
	return send()
}

// refreshToken gets a new authentication token (thread-safe, no stale token check - used at init)
func (c *Client) refreshToken() error {
	return c.refreshTokenIfStale("")
}

// refreshTokenIfStale refreshes the token only if it hasn't already been refreshed by another goroutine.
// Pass the stale token that caused the 401; if another goroutine already refreshed, this is a no-op.
// Pass "" to force a refresh (used at init).
func (c *Client) refreshTokenIfStale(staleToken string) error {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()

	// Double-check: if another goroutine already refreshed the token, skip the HTTP call
	if staleToken != "" && c.token != staleToken {
		return nil
	}

	if c.tokenSource != nil {
		if staleToken != "" {
			// The server refused the cached token: it is not kept, even when
			// the source cannot replace it.
			c.setToken("")
			c.tokenExpiry = 0
		}
		_, err := c.askTokenSource()
		return err
	}

	authReq := map[string]string{"api_key": c.apiKey}
	body, err := json.Marshal(authReq)
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, c.baseURL+"/api/auth/token", bytes.NewReader(body))
	var resp *http.Response
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		resp, err = do(c.httpClient, req)
	}
	if err != nil {
		// A refused redirect carries no server text beyond its target.
		var refused *HTTPError
		if c.redactErrors && !errors.As(err, &refused) {
			return fmt.Errorf("admin authentication failed")
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		if c.redactErrors {
			return &HTTPError{StatusCode: resp.StatusCode, Message: "admin authentication failed"}
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("auth failed with status: %d, body: %s", resp.StatusCode, string(bodyBytes))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		if c.redactErrors {
			return fmt.Errorf("invalid admin authentication response")
		}
		return err
	}

	token, ok := result["token"].(string)
	if !ok || token == "" {
		return fmt.Errorf("invalid token response")
	}

	c.cacheToken(token)

	return nil
}

// extractJWTExpiry decodes the JWT payload (middle segment, URL-safe base64 no-pad)
// and extracts the "exp" claim. Returns (expiry, true) on success, (0, false) on failure.
func extractJWTExpiry(token string) (int64, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0, false
	}

	// JWT uses URL-safe base64 without padding
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, false
	}

	var claims map[string]interface{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return 0, false
	}

	exp, ok := claims["exp"]
	if !ok {
		return 0, false
	}

	// JSON numbers decode as float64
	switch v := exp.(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	default:
		return 0, false
	}
}

// ClearTokenCache clears the cached authentication token, forcing a fresh
// token to be fetched on the next request.
func (c *Client) ClearTokenCache() {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	c.setToken("")
	c.tokenExpiry = 0
}

// setToken replaces the cached token. The caller holds tokenMu.
func (c *Client) setToken(token string) {
	c.cachedMu.Lock()
	defer c.cachedMu.Unlock()
	c.token = token
}

// CachedToken returns the token the client holds, and false when it holds none.
// It never contacts the server and does not wait for a token exchange in
// flight, unlike a request, which refreshes a token about to expire.
//
// The token is returned as it is cached: it may be near or past its expiry, or
// already refused by the server. A refresh that fails leaves the cache as it
// was, so the earlier token is still returned afterwards, and none is returned
// when ClearTokenCache had emptied the cache. A client with a token source
// drops a token the server answered with a 401 before it asks the source, so
// none is returned after a source that failed to replace one.
func (c *Client) CachedToken() (string, bool) {
	c.cachedMu.RLock()
	defer c.cachedMu.RUnlock()
	return c.token, c.token != ""
}

// RefreshToken forces a fresh authentication token to be fetched immediately
// (bypassing any cached token) and returns it. Parity with the other clients'
// refresh_token; unlike ClearTokenCache, which defers the fetch to the next
// request, this fetches eagerly.
func (c *Client) RefreshToken() (string, error) {
	if err := c.refreshToken(); err != nil {
		return "", err
	}
	c.tokenMu.RLock()
	defer c.tokenMu.RUnlock()
	return c.token, nil
}

// retryBackoffBase returns the deterministic, capped exponential backoff for a
// (0-indexed) retry attempt: 200ms, 400ms, 800ms, ... clamped to 5s. It never
// overflows regardless of attempt count.
func retryBackoffBase(attempt int) time.Duration {
	const base = 200 * time.Millisecond
	const maxDelay = 5 * time.Second
	if attempt < 0 {
		attempt = 0
	}
	d := base
	for i := 0; i < attempt; i++ {
		d *= 2
		if d >= maxDelay {
			return maxDelay
		}
	}
	return d
}

// retryBackoff applies full jitter to the capped exponential base, returning a
// delay in [base/2, base] so concurrent clients don't retry in lockstep.
func retryBackoff(attempt int) time.Duration {
	d := retryBackoffBase(attempt)
	half := d / 2
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// extractRateLimitInfo extracts rate limit information from response headers
func (c *Client) extractRateLimitInfo(resp *http.Response) {
	limitStr := resp.Header.Get("X-RateLimit-Limit")
	remainingStr := resp.Header.Get("X-RateLimit-Remaining")
	resetStr := resp.Header.Get("X-RateLimit-Reset")

	if limitStr != "" && remainingStr != "" && resetStr != "" {
		limit, _ := strconv.Atoi(limitStr)
		remaining, _ := strconv.Atoi(remainingStr)
		reset, _ := strconv.ParseInt(resetStr, 10, 64)

		info := &RateLimitInfo{
			Limit:     limit,
			Remaining: remaining,
			Reset:     reset,
		}

		c.rateLimitMu.Lock()
		c.rateLimitInfo = info
		c.rateLimitMu.Unlock()

		// Log warning if approaching rate limit
		if info.IsNearLimit() {
			log.Printf("Warning: Approaching rate limit: %d/%d remaining (%.1f%%)",
				info.Remaining, info.Limit, info.RemainingPercentage())
		}
	}
}

// makeRequest makes an HTTP request to the ekoDB API with retry logic
func (c *Client) makeRequest(method, path string, data interface{}) ([]byte, error) {
	return c.makeRequestWithRetry(method, path, data, 0)
}

// makeRequestWithRetry makes an HTTP request with retry logic
func (c *Client) makeRequestWithRetry(method, path string, data interface{}, attempt int) ([]byte, error) {
	var body io.Reader
	var contentType string

	// Check if this path should always use JSON (metadata endpoints)
	forceJSON := shouldUseJSON(path)

	// Set content type based on client format (unless forced to JSON)
	if !forceJSON && c.format == MessagePack {
		contentType = "application/msgpack"
	} else {
		contentType = "application/json"
	}

	if data != nil {
		var serializedData []byte
		var err error

		if !forceJSON && c.format == MessagePack {
			// Serialize to MessagePack
			serializedData, err = msgpack.Marshal(data)
		} else {
			// Serialize to JSON (default)
			serializedData, err = json.Marshal(data)
		}

		if err != nil {
			return nil, err
		}
		body = bytes.NewBuffer(serializedData)
	}

	req, err := http.NewRequest(method, c.baseURL+path, body)
	if err != nil {
		if c.redactErrors {
			return nil, fmt.Errorf("invalid admin request")
		}
		return nil, err
	}

	// Capture the token used for this request so we can pass it to refreshTokenIfStale
	usedToken, err := c.getToken()
	if err != nil {
		return nil, fmt.Errorf("failed to refresh token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+usedToken)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", contentType)

	resp, err := do(c.httpClient, req)
	if err != nil {
		// A refused redirect is the server's answer: it is not sent again.
		var refused *HTTPError
		if errors.As(err, &refused) {
			return nil, err
		}
		if c.redactErrors {
			return nil, fmt.Errorf("admin request failed")
		}
		// Handle network errors with retry, using exponential backoff with full
		// jitter (instead of a fixed delay) so concurrent clients don't retry in
		// lockstep and a flapping server isn't hammered. A call on an existing
		// transaction is not re-sent: the failed attempt may have reached the
		// server.
		if c.shouldRetry && attempt < c.maxRetries && !actsOnExistingTransaction(method, path) {
			retryDelay := retryBackoff(attempt)
			log.Printf("Network error, retrying after %v...", retryDelay)
			time.Sleep(retryDelay)
			return c.makeRequestWithRetry(method, path, data, attempt+1)
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		if c.redactErrors {
			return nil, fmt.Errorf("admin response could not be read")
		}
		return nil, err
	}
	// Extract rate limit info from successful responses
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		c.extractRateLimitInfo(resp)
		return responseBody, nil
	}

	// On a MessagePack route the error body is MessagePack: it is read as JSON
	// text, so the error carries the server's message (ekoDB/ekodb-client-go#122).
	responseBody = errorBodyText(resp.Header.Get("Content-Type"), responseBody)
	// Keep status codes useful without retaining any server-provided text.
	errorMessage := string(responseBody)
	if c.redactErrors {
		errorMessage = "admin request failed"
	}

	// A call on an existing transaction is never re-sent, whatever the status
	// or flag: a failed commit has already discarded its transaction when the
	// server answers, so a re-sent call could only come back 404 and hide the
	// real cause. The error carries the server's retryable flag for the caller,
	// who begins a new transaction. A 401 still goes to the token refresh
	// below: the request never reached the transaction. Begin and status are
	// not covered and keep the retry policy below.
	if actsOnExistingTransaction(method, path) && resp.StatusCode != http.StatusUnauthorized {
		txErr := transactionHTTPError(resp.StatusCode, responseBody)
		if c.redactErrors {
			txErr.Message = errorMessage
		}
		return nil, txErr
	}

	// Handle rate limiting (429)
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfterStr := resp.Header.Get("Retry-After")
		retryAfter := 60 // default
		if retryAfterStr != "" {
			if val, err := strconv.Atoi(retryAfterStr); err == nil {
				retryAfter = val
			}
		}

		if c.shouldRetry && attempt < c.maxRetries {
			retryDelay := time.Duration(retryAfter) * time.Second
			log.Printf("Rate limited, retrying after %v...", retryDelay)
			time.Sleep(retryDelay)
			return c.makeRequestWithRetry(method, path, data, attempt+1)
		}

		return nil, &RateLimitError{
			RetryAfterSecs: retryAfter,
			Message:        errorMessage,
		}
	}

	// Handle unauthorized (401) or token errors - try refreshing token
	if resp.StatusCode == http.StatusUnauthorized ||
		(!c.redactErrors && resp.StatusCode == http.StatusInternalServerError && bytes.Contains(responseBody, []byte("Invalid token"))) {
		if attempt == 0 { // Only try token refresh once
			log.Printf("Authentication failed, refreshing token...")
			if err := c.refreshTokenIfStale(usedToken); err != nil {
				return nil, fmt.Errorf("failed to refresh token: %w", err)
			}
			// Retry with new token
			return c.makeRequestWithRetry(method, path, data, attempt+1)
		}
		// Authentication is still failing after a token refresh attempt; return a clear auth error.
		return nil, fmt.Errorf("authentication failed after token refresh (status %d): %s", resp.StatusCode, errorMessage)
	}

	// Handle service unavailable (503)
	if resp.StatusCode == http.StatusServiceUnavailable && c.shouldRetry && attempt < c.maxRetries {
		retryDelay := 10 * time.Second
		log.Printf("Service unavailable, retrying after %v...", retryDelay)
		time.Sleep(retryDelay)
		return c.makeRequestWithRetry(method, path, data, attempt+1)
	}

	// Handle other errors
	return nil, &HTTPError{
		StatusCode: resp.StatusCode,
		Message:    errorMessage,
	}
}

// errorBodyText returns a failed response's body as text. The server encodes an
// error in the format the request's Accept asks for, so on a MessagePack route
// the body is MessagePack. A body whose Content-Type names MessagePack (in any
// letter case) and that decodes as a map is rendered as JSON, so it reads like
// the JSON answer for the same failure; any other body, including a MessagePack
// one that is not a map, is returned as it is. An error body is an object with
// string keys, so a map that does not decode is not an error body
// (ekoDB/ekodb-client-go#122).
func errorBodyText(contentType string, body []byte) []byte {
	if !strings.Contains(strings.ToLower(contentType), "msgpack") {
		return body
	}
	var decoded map[string]interface{}
	if err := msgpack.Unmarshal(body, &decoded); err != nil || decoded == nil {
		return body
	}
	rendered, err := json.Marshal(decoded)
	if err != nil {
		return body
	}
	return rendered
}

// transactionRoutePrefix is the prefix of the routes that name an existing
// transaction.
const transactionRoutePrefix = "/api/transactions/"

// actsOnExistingTransaction reports whether a request acts on an existing
// transaction: commit (POST /api/transactions/{id}/commit), rollback
// (POST /api/transactions/{id}/rollback), create savepoint
// (POST /api/transactions/{id}/savepoints), rollback to savepoint
// (POST /api/transactions/{id}/savepoints/{name}/rollback) and release
// savepoint (DELETE /api/transactions/{id}/savepoints/{name}). Those calls are
// never re-sent. Begin (POST /api/transactions) and status
// (GET /api/transactions/{id}) are not among them: they keep the normal retry
// policy and error types. The id and name are path-escaped, so "/" always
// separates segments.
func actsOnExistingTransaction(method, path string) bool {
	rest, ok := strings.CutPrefix(path, transactionRoutePrefix)
	if !ok {
		return false
	}
	// An empty id or name is still an existing-transaction call: the position of the segments
	// decides, so a call that names nothing is sent once like any other and never re-sent.
	segments := strings.Split(rest, "/")
	switch len(segments) {
	case 2:
		action := segments[1]
		return method == http.MethodPost && (action == "commit" || action == "rollback" || action == "savepoints")
	case 3:
		return method == http.MethodDelete && segments[1] == "savepoints"
	case 4:
		return method == http.MethodPost && segments[1] == "savepoints" && segments[3] == "rollback"
	default:
		return false
	}
}

// transactionHTTPError builds the HTTPError for a failed call on an existing
// transaction. The server answers {"error", "transaction_id", "retryable"}; a
// body that is not that JSON keeps its raw text as the message (the status
// when it is blank), and an absent or non-boolean flag is false.
func transactionHTTPError(statusCode int, body []byte) *HTTPError {
	var answer struct {
		Error     any `json:"error"`
		Retryable any `json:"retryable"`
	}
	message := strings.TrimSpace(string(body))
	retryable := false
	if err := json.Unmarshal(body, &answer); err == nil {
		if serverMessage, ok := answer.Error.(string); ok {
			message = serverMessage
		}
		flag, ok := answer.Retryable.(bool)
		retryable = ok && flag
	}
	if strings.TrimSpace(message) == "" {
		message = fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode))
	}
	return &HTTPError{StatusCode: statusCode, Message: message, Retryable: retryable}
}

// unmarshal deserializes data based on the client's format and path
func (c *Client) unmarshal(path string, data []byte, v interface{}) error {
	// Use JSON if the path requires it or if client is set to JSON
	if shouldUseJSON(path) || c.format == JSON {
		return json.Unmarshal(data, v)
	}
	return msgpack.Unmarshal(data, v)
}

// shouldUseJSON determines if a path should use JSON
// Only CRUD operations (insert/update/delete/find/batch) use MessagePack
// Everything else uses JSON for compatibility
func shouldUseJSON(path string) bool {
	// The action-sequence endpoint accepts JSON even though it lives under the
	// otherwise MessagePack-capable /api/update namespace. Match its full route
	// shape so a normal update to a collection named "sequence" remains
	// MessagePack-capable.
	routePath := path
	if queryStart := strings.IndexByte(routePath, '?'); queryStart >= 0 {
		routePath = routePath[:queryStart]
	}
	segments := strings.Split(strings.Trim(routePath, "/"), "/")
	if len(segments) == 5 && segments[0] == "api" && segments[1] == "update" && segments[2] == "sequence" {
		return true
	}

	// ONLY these operations support MessagePack
	msgpackPaths := []string{
		"/api/insert/",
		"/api/batch_insert/",
		"/api/update/",
		"/api/batch_update/",
		"/api/delete/",
		"/api/batch_delete/",
		"/api/find/",
	}

	// Check if path starts with any MessagePack-supported operation
	for _, prefix := range msgpackPaths {
		if len(path) >= len(prefix) && path[:len(prefix)] == prefix {
			return false // Use MessagePack
		}
	}

	// Everything else uses JSON
	return true
}

// InsertOptions contains optional parameters for Insert
type InsertOptions struct {
	TTL           string
	BypassRipple  *bool
	TransactionId *string
	BypassCache   *bool
}

// Insert inserts a document into a collection
// Usage:
//
//	Insert(collection, record)                                    // basic insert
//	Insert(collection, record, InsertOptions{TTL: "1h"})          // with TTL
//	Insert(collection, record, InsertOptions{BypassRipple: &t})   // bypass ripple
func (c *Client) Insert(collection string, record Record, opts ...InsertOptions) (Record, error) {
	// Add TTL if provided
	if len(opts) > 0 && opts[0].TTL != "" {
		record["ttl"] = opts[0].TTL
	}

	// Build query parameters
	path := "/api/insert/" + url.PathEscape(collection)
	if len(opts) > 0 {
		params := url.Values{}
		if opts[0].BypassRipple != nil {
			params.Add("bypass_ripple", fmt.Sprintf("%t", *opts[0].BypassRipple))
		}
		if opts[0].TransactionId != nil {
			params.Add("transaction_id", *opts[0].TransactionId)
		}
		if opts[0].BypassCache != nil {
			params.Add("bypass_cache", fmt.Sprintf("%t", *opts[0].BypassCache))
		}
		if len(params) > 0 {
			path = fmt.Sprintf("%s?%s", path, params.Encode())
		}
	}
	respBody, err := c.makeRequest("POST", path, record)
	if err != nil {
		return nil, err
	}

	var result Record
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// FindOptions carries optional shaping for Find. Filter, Sort, Limit, Skip,
// Join, BypassCache, SelectFields, and ExcludeFields are merged into the request
// body (the server's FindBody); when one is set here it overrides the same field
// carried in the query argument. TransactionId and BypassRipple are sent as
// query parameters instead, not in the FindBody — TransactionId because the read
// runs in the transaction's read-your-writes view, and BypassRipple to match how
// every other method (Insert/Update/FindByID) carries it.
type FindOptions struct {
	Filter        interface{}
	Sort          interface{}
	Limit         *int
	Skip          *int
	Join          interface{}
	BypassCache   *bool
	BypassRipple  *bool
	SelectFields  []string
	ExcludeFields []string
	// TransactionId reads within a transaction (read-your-writes): the read is
	// served from the transaction's own view — its uncommitted staged writes,
	// else the committed store — and recorded in its read set for commit-time
	// conflict detection. Nil for an ordinary committed read.
	TransactionId *string
}

// Find finds documents in a collection
func (c *Client) Find(collection string, query interface{}, opts ...FindOptions) ([]Record, error) {
	path := "/api/find/" + url.PathEscape(collection)

	// Default: send the caller's query unchanged, so a non-map query (e.g. a
	// struct relying on msgpack tags — /api/find is MessagePack by default) keeps
	// its serialization and we avoid a needless marshal/unmarshal round-trip. Only
	// materialize a mutable body map when a FindOptions body field has to override
	// the query.
	body := query
	if findOptionsHaveBodyFields(opts) {
		merged, err := c.mergeFindOptions(path, query, opts)
		if err != nil {
			return nil, err
		}
		body = merged
	}

	// transaction_id and bypass_ripple are query parameters — the same way every
	// other method (Insert/Update/FindByID) carries bypass_ripple — not part of
	// the FindBody. When the query is a map (e.g. QueryBuilder.BypassRipple()
	// output), hoist any bypass_ripple it carries out of the body so it is sent
	// as a query param instead; an explicit FindOptions.BypassRipple wins.
	var bypassRipple *bool
	if len(opts) > 0 {
		bypassRipple = opts[0].BypassRipple
	}
	if m, ok := body.(map[string]interface{}); ok {
		if v, present := m["bypass_ripple"]; present {
			stripped := make(map[string]interface{}, len(m))
			for k, val := range m {
				if k != "bypass_ripple" {
					stripped[k] = val
				}
			}
			body = stripped
			if bypassRipple == nil {
				if b, ok := v.(bool); ok {
					bypassRipple = &b
				}
			}
		}
	}

	params := url.Values{}
	if len(opts) > 0 && opts[0].TransactionId != nil {
		params.Add("transaction_id", *opts[0].TransactionId)
	}
	if bypassRipple != nil {
		params.Add("bypass_ripple", fmt.Sprintf("%t", *bypassRipple))
	}
	if encoded := params.Encode(); encoded != "" {
		path += "?" + encoded
	}

	respBody, err := c.makeRequest("POST", path, body)
	if err != nil {
		return nil, err
	}

	var results []Record
	if err := c.unmarshal(path, respBody, &results); err != nil {
		return nil, err
	}

	return results, nil
}

// findOptionsHaveBodyFields reports whether opts sets any field that Find merges
// into the request body (the server's FindBody). TransactionId is excluded — it
// is a query parameter, not a body field — so a Find that only sets TransactionId
// still passes its query through unchanged.
func findOptionsHaveBodyFields(opts []FindOptions) bool {
	if len(opts) == 0 {
		return false
	}
	o := opts[0]
	// BypassRipple is intentionally excluded — like TransactionId, it is sent as a
	// query parameter by Find, not merged into the FindBody.
	return o.Filter != nil || o.Sort != nil || o.Limit != nil || o.Skip != nil ||
		o.Join != nil || o.BypassCache != nil ||
		len(o.SelectFields) > 0 || len(o.ExcludeFields) > 0
}

// mergeFindOptions builds the POST /api/find request body (the server's
// FindBody) from the caller's query object overlaid with any explicitly-set
// FindOptions fields. A field set on FindOptions overrides the same field
// carried in query. TransactionId and BypassRipple are intentionally excluded
// here — they are query parameters, applied by the caller. path selects the codec
// used to materialize a non-map query into a map, so it matches the request's
// wire format.
func (c *Client) mergeFindOptions(path string, query interface{}, opts []FindOptions) (map[string]interface{}, error) {
	body, err := c.queryToBodyMap(path, query)
	if err != nil {
		return nil, err
	}
	if len(opts) == 0 {
		return body, nil
	}
	o := opts[0]
	if o.Filter != nil {
		body["filter"] = o.Filter
	}
	if o.Sort != nil {
		body["sort"] = o.Sort
	}
	if o.Limit != nil {
		body["limit"] = *o.Limit
	}
	if o.Skip != nil {
		body["skip"] = *o.Skip
	}
	if o.Join != nil {
		body["join"] = o.Join
	}
	if o.BypassCache != nil {
		body["bypass_cache"] = *o.BypassCache
	}
	// BypassRipple is not merged into the body — Find sends it as a query param.
	if len(o.SelectFields) > 0 {
		body["select_fields"] = o.SelectFields
	}
	if len(o.ExcludeFields) > 0 {
		body["exclude_fields"] = o.ExcludeFields
	}
	return body, nil
}

// queryToBodyMap converts a find query object into a mutable FindBody-shaped map.
// A nil query yields an empty body. A query that is already a map is copied so
// the caller's map is not mutated; anything else is round-tripped into a map
// using the SAME codec the request body will use (MessagePack vs JSON, decided by
// path and the client format), so a struct's field names match the wire format —
// e.g. its msgpack tags are honored on a MessagePack find rather than silently
// replaced by its json tags.
func (c *Client) queryToBodyMap(path string, query interface{}) (map[string]interface{}, error) {
	if query == nil {
		return map[string]interface{}{}, nil
	}
	if m, ok := query.(map[string]interface{}); ok {
		out := make(map[string]interface{}, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out, nil
	}
	out := map[string]interface{}{}
	if !shouldUseJSON(path) && c.format == MessagePack {
		raw, err := msgpack.Marshal(query)
		if err != nil {
			return nil, fmt.Errorf("invalid find query: %w", err)
		}
		if err := msgpack.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("find query must encode as a MessagePack map: %w", err)
		}
		return out, nil
	}
	raw, err := json.Marshal(query)
	if err != nil {
		return nil, fmt.Errorf("invalid find query: %w", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("find query must encode as a JSON object: %w", err)
	}
	return out, nil
}

// FindByIDOptions contains optional parameters for FindByID, including
// read-your-writes within a transaction (see FindOptions.TransactionId).
type FindByIDOptions struct {
	SelectFields  []string
	ExcludeFields []string
	// BypassRipple skips ripple propagation for this read. Sent as the
	// bypass_ripple GET query param (the same way the non-transactional read
	// carries it) and rides alongside transaction_id when both are set. Nil
	// leaves it off.
	BypassRipple  *bool
	BypassCache   *bool
	TransactionId *string
}

// FindByID finds a document by ID. Pass FindByIDOptions to project fields or to
// read within a transaction (read-your-writes).
func (c *Client) FindByID(collection, id string, opts ...FindByIDOptions) (Record, error) {
	path := fmt.Sprintf("/api/find/%s/%s", url.PathEscape(collection), url.PathEscape(id))
	if len(opts) > 0 {
		params := url.Values{}
		if len(opts[0].SelectFields) > 0 {
			params.Add("select_fields", strings.Join(opts[0].SelectFields, ","))
		}
		if len(opts[0].ExcludeFields) > 0 {
			params.Add("exclude_fields", strings.Join(opts[0].ExcludeFields, ","))
		}
		if opts[0].BypassRipple != nil {
			params.Add("bypass_ripple", fmt.Sprintf("%t", *opts[0].BypassRipple))
		}
		if opts[0].BypassCache != nil {
			params.Add("bypass_cache", fmt.Sprintf("%t", *opts[0].BypassCache))
		}
		if opts[0].TransactionId != nil {
			params.Add("transaction_id", *opts[0].TransactionId)
		}
		if len(params) > 0 {
			path += "?" + params.Encode()
		}
	}
	respBody, err := c.makeRequest("GET", path, nil)
	if err != nil {
		return nil, err
	}

	var result Record
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// FindByIDWithProjection finds a document by ID with field projection
// selectFields: only return these fields (plus 'id')
// excludeFields: exclude these fields from results
func (c *Client) FindByIDWithProjection(collection, id string, selectFields, excludeFields []string) (Record, error) {
	// Build query with projection using Find endpoint
	query := NewQueryBuilder().Eq("id", id).Limit(1)

	if len(selectFields) > 0 {
		query.SelectFields(selectFields...)
	}

	if len(excludeFields) > 0 {
		query.ExcludeFields(excludeFields...)
	}

	results, err := c.Find(collection, query.Build())
	if err != nil {
		return nil, err
	}

	if len(results) == 0 {
		return nil, &HTTPError{
			StatusCode: http.StatusNotFound,
			Message:    "document not found",
		}
	}

	return results[0], nil
}

// UpdateOptions contains optional parameters for Update
type UpdateOptions struct {
	BypassRipple  *bool
	TransactionId *string
	BypassCache   *bool
	SelectFields  []string
	ExcludeFields []string
}

// Update updates a document
func (c *Client) Update(collection, id string, record Record, opts ...UpdateOptions) (Record, error) {
	// Build query parameters
	path := fmt.Sprintf("/api/update/%s/%s", url.PathEscape(collection), url.PathEscape(id))
	if len(opts) > 0 {
		params := url.Values{}
		if opts[0].BypassRipple != nil {
			params.Add("bypass_ripple", fmt.Sprintf("%t", *opts[0].BypassRipple))
		}
		if opts[0].TransactionId != nil {
			params.Add("transaction_id", *opts[0].TransactionId)
		}
		if opts[0].BypassCache != nil {
			params.Add("bypass_cache", fmt.Sprintf("%t", *opts[0].BypassCache))
		}
		if len(opts[0].SelectFields) > 0 {
			for _, field := range opts[0].SelectFields {
				params.Add("select_fields", field)
			}
		}
		if len(opts[0].ExcludeFields) > 0 {
			for _, field := range opts[0].ExcludeFields {
				params.Add("exclude_fields", field)
			}
		}
		if len(params) > 0 {
			path = fmt.Sprintf("%s?%s", path, params.Encode())
		}
	}
	respBody, err := c.makeRequest("PUT", path, record)
	if err != nil {
		return nil, err
	}

	var result Record
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// UpdateWithActionBody is the request body for a single atomic field action.
type UpdateWithActionBody struct {
	Field string      `json:"field" msgpack:"field"`
	Value interface{} `json:"value" msgpack:"value"`
}

// UpdateWithAction applies an atomic field action to a single field of a record.
//
// Use this instead of Update() for safe concurrent modifications like
// incrementing counters, pushing to arrays, or arithmetic operations.
//
// Supported actions: increment, decrement, multiply, divide, modulo,
// push, pop, shift, unshift, remove, append, clear.
func (c *Client) UpdateWithAction(collection, id, action, field string, value interface{}) (Record, error) {
	path := fmt.Sprintf("/api/update/%s/%s/action/%s", url.PathEscape(collection), url.PathEscape(id), url.PathEscape(action))
	body := UpdateWithActionBody{Field: field, Value: value}
	respBody, err := c.makeRequest("PUT", path, body)
	if err != nil {
		return nil, err
	}

	var result Record
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// UpdateWithActionSequence applies a sequence of atomic field actions to a
// record in a single request. All actions are applied atomically — the record
// is fetched once, all actions run in order, and the result is persisted in a
// single update.
//
// Each action is a 3-element slice: [action, field, value].
func (c *Client) UpdateWithActionSequence(collection, id string, actions [][3]interface{}) (Record, error) {
	path := fmt.Sprintf("/api/update/sequence/%s/%s", url.PathEscape(collection), url.PathEscape(id))
	respBody, err := c.makeRequest("PUT", path, actions)
	if err != nil {
		return nil, err
	}

	var result Record
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// DeleteOptions contains optional parameters for Delete
type DeleteOptions struct {
	BypassRipple  *bool
	TransactionId *string
}

// Delete deletes a document
func (c *Client) Delete(collection, id string, opts ...DeleteOptions) error {
	// Build query parameters
	path := fmt.Sprintf("/api/delete/%s/%s", url.PathEscape(collection), url.PathEscape(id))
	if len(opts) > 0 {
		params := url.Values{}
		if opts[0].BypassRipple != nil {
			params.Add("bypass_ripple", fmt.Sprintf("%t", *opts[0].BypassRipple))
		}
		if opts[0].TransactionId != nil {
			params.Add("transaction_id", *opts[0].TransactionId)
		}
		if len(params) > 0 {
			path = fmt.Sprintf("%s?%s", path, params.Encode())
		}
	}
	respBody, err := c.makeRequest("DELETE", path, nil)
	if err != nil {
		return err
	}

	var result map[string]interface{}
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return err
	}

	return nil
}

// BatchOperationFailure is one row the server refused in a batch write.
type BatchOperationFailure struct {
	// ID is the refused record's ID when the server could name it; empty when unknown.
	ID string `json:"id,omitempty" msgpack:"id,omitempty"`
	// Error is the server's reason for refusing the row.
	Error string `json:"error" msgpack:"error"`
}

// BatchOperationResult reports every row of a batch write: the IDs the server
// wrote and the rows it refused, each with the server's reason. A batch can
// partly succeed, so check Failed as well as the returned error.
type BatchOperationResult struct {
	Successful []string                `json:"successful" msgpack:"successful"`
	Failed     []BatchOperationFailure `json:"failed" msgpack:"failed"`
}

// BatchInsertOptions contains optional parameters for BatchInsert
type BatchInsertOptions struct {
	BypassRipple  *bool
	TransactionId *string
}

// BatchInsert inserts multiple documents
func (c *Client) BatchInsert(collection string, records []Record, opts ...BatchInsertOptions) (BatchOperationResult, error) {
	var bypassRipple *bool
	if len(opts) > 0 {
		bypassRipple = opts[0].BypassRipple
	}
	// Convert to server format
	type batchInsertItem struct {
		Data         Record `json:"data" msgpack:"data"`
		BypassRipple *bool  `json:"bypass_ripple,omitempty" msgpack:"bypass_ripple,omitempty"`
	}
	type batchInsertQuery struct {
		Inserts []batchInsertItem `json:"inserts" msgpack:"inserts"`
	}

	inserts := make([]batchInsertItem, len(records))
	for i, r := range records {
		inserts[i] = batchInsertItem{Data: r, BypassRipple: bypassRipple}
	}

	query := batchInsertQuery{Inserts: inserts}

	path := "/api/batch/insert/" + url.PathEscape(collection)
	if len(opts) > 0 && opts[0].TransactionId != nil {
		params := url.Values{}
		params.Add("transaction_id", *opts[0].TransactionId)
		path = fmt.Sprintf("%s?%s", path, params.Encode())
	}
	respBody, err := c.makeRequest("POST", path, query)
	if err != nil {
		return BatchOperationResult{}, err
	}

	var result BatchOperationResult
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return BatchOperationResult{}, err
	}

	return result, nil
}

// BatchUpdateOptions contains optional parameters for BatchUpdate
type BatchUpdateOptions struct {
	BypassRipple  *bool
	TransactionId *string
}

// BatchUpdate updates multiple documents
func (c *Client) BatchUpdate(collection string, updates map[string]Record, opts ...BatchUpdateOptions) (BatchOperationResult, error) {
	var bypassRipple *bool
	if len(opts) > 0 {
		bypassRipple = opts[0].BypassRipple
	}
	// Convert to server format
	type batchUpdateItem struct {
		ID           string `json:"id" msgpack:"id"`
		Data         Record `json:"data" msgpack:"data"`
		BypassRipple *bool  `json:"bypass_ripple,omitempty" msgpack:"bypass_ripple,omitempty"`
	}
	type batchUpdateQuery struct {
		Updates []batchUpdateItem `json:"updates" msgpack:"updates"`
	}

	items := make([]batchUpdateItem, 0, len(updates))
	for id, data := range updates {
		items = append(items, batchUpdateItem{ID: id, Data: data, BypassRipple: bypassRipple})
	}

	query := batchUpdateQuery{Updates: items}

	path := "/api/batch/update/" + url.PathEscape(collection)
	if len(opts) > 0 && opts[0].TransactionId != nil {
		params := url.Values{}
		params.Add("transaction_id", *opts[0].TransactionId)
		path = fmt.Sprintf("%s?%s", path, params.Encode())
	}
	respBody, err := c.makeRequest("PUT", path, query)
	if err != nil {
		return BatchOperationResult{}, err
	}

	var result BatchOperationResult
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return BatchOperationResult{}, err
	}

	return result, nil
}

// BatchDeleteOptions contains optional parameters for BatchDelete
type BatchDeleteOptions struct {
	BypassRipple  *bool
	TransactionId *string
}

// BatchDelete deletes multiple documents
func (c *Client) BatchDelete(collection string, ids []string, opts ...BatchDeleteOptions) (BatchOperationResult, error) {
	var bypassRipple *bool
	if len(opts) > 0 {
		bypassRipple = opts[0].BypassRipple
	}
	// Convert to server format
	type batchDeleteItem struct {
		ID           string `json:"id" msgpack:"id"`
		BypassRipple *bool  `json:"bypass_ripple,omitempty" msgpack:"bypass_ripple,omitempty"`
	}
	type batchDeleteQuery struct {
		Deletes []batchDeleteItem `json:"deletes" msgpack:"deletes"`
	}

	deletes := make([]batchDeleteItem, len(ids))
	for i, id := range ids {
		deletes[i] = batchDeleteItem{ID: id, BypassRipple: bypassRipple}
	}

	query := batchDeleteQuery{Deletes: deletes}

	path := "/api/batch/delete/" + url.PathEscape(collection)
	if len(opts) > 0 && opts[0].TransactionId != nil {
		params := url.Values{}
		params.Add("transaction_id", *opts[0].TransactionId)
		path = fmt.Sprintf("%s?%s", path, params.Encode())
	}
	respBody, err := c.makeRequest("DELETE", path, query)
	if err != nil {
		return BatchOperationResult{}, err
	}

	var result BatchOperationResult
	if err := c.unmarshal(path, respBody, &result); err != nil {
		return BatchOperationResult{}, err
	}

	return result, nil
}

// ========== Convenience Methods ==========

// UpsertOptions contains optional parameters for Upsert
type UpsertOptions struct {
	TTL           string
	BypassRipple  *bool
	TransactionId *string
	BypassCache   *bool
}

// Upsert inserts or updates a document.
// It checks whether the record exists first because some servers return a
// successful-looking response when updating a missing caller-supplied ID.
// This is a read followed by a write, not an atomic operation. On insert,
// the id argument overrides any id in record.
func (c *Client) Upsert(collection, id string, record Record, opts ...UpsertOptions) (Record, error) {
	var bypassRipple *bool
	var transactionId *string
	var bypassCache *bool
	var ttl string
	if len(opts) > 0 {
		bypassRipple = opts[0].BypassRipple
		transactionId = opts[0].TransactionId
		bypassCache = opts[0].BypassCache
		ttl = opts[0].TTL
	}

	findOpts := FindByIDOptions{
		BypassRipple:  bypassRipple,
		BypassCache:   bypassCache,
		TransactionId: transactionId,
	}
	_, err := c.FindByID(collection, id, findOpts)
	if err != nil {
		if httpErr, ok := err.(*HTTPError); ok && httpErr.IsNotFound() {
			insertOpts := InsertOptions{
				TTL:           ttl,
				BypassRipple:  bypassRipple,
				TransactionId: transactionId,
				BypassCache:   bypassCache,
			}
			insertRecord := make(Record, len(record)+1)
			for key, value := range record {
				insertRecord[key] = value
			}
			insertRecord["id"] = id
			return c.Insert(collection, insertRecord, insertOpts)
		}
		return nil, err
	}

	updateOpts := UpdateOptions{
		BypassRipple:  bypassRipple,
		TransactionId: transactionId,
		BypassCache:   bypassCache,
	}
	return c.Update(collection, id, record, updateOpts)
}

// FindOne finds a single record by field value
// Returns nil if no record matches, or the first matching record.
func (c *Client) FindOne(collection, field string, value interface{}) (Record, error) {
	query := NewQueryBuilder().Eq(field, value).Limit(1).Build()

	results, err := c.Find(collection, query)
	if err != nil {
		return nil, err
	}

	if len(results) == 0 {
		return nil, nil
	}

	return results[0], nil
}

// Exists checks if a record exists by ID
// Returns true if the record exists, false if it doesn't.
func (c *Client) Exists(collection, id string) (bool, error) {
	_, err := c.FindByID(collection, id)
	if err != nil {
		// Check if it's a 404 Not Found error
		if httpErr, ok := err.(*HTTPError); ok && httpErr.IsNotFound() {
			return false, nil
		}
		// Other error, propagate it
		return false, err
	}
	return true, nil
}

// Paginate retrieves records with pagination (1-indexed page numbers)
// Page 1 = first page, Page 2 = second page, etc.
// Returns an error if page < 1 or pageSize < 1.
func (c *Client) Paginate(collection string, page, pageSize int) ([]Record, error) {
	// Validate input parameters
	if page < 1 {
		return nil, fmt.Errorf("page must be >= 1, got %d", page)
	}
	if pageSize < 1 {
		return nil, fmt.Errorf("pageSize must be >= 1, got %d", pageSize)
	}

	// Page 1 = offset 0, Page 2 = offset pageSize, etc.
	offset := (page - 1) * pageSize

	query := NewQueryBuilder().Limit(pageSize).Skip(offset).Build()

	return c.Find(collection, query)
}

// KVSetOptions contains optional parameters for KVSet.
type KVSetOptions struct {
	// TTL is the lifetime of the entry: a duration such as "30s" or "1h", or an
	// RFC 3339 timestamp. Empty keeps the server's default expiry.
	TTL string
}

// KVSet sets a key-value pair. Pass KVSetOptions{TTL: "1h"} to expire the entry.
func (c *Client) KVSet(key string, value interface{}, opts ...KVSetOptions) error {
	data := map[string]interface{}{"value": value}
	if len(opts) > 0 && opts[0].TTL != "" {
		data["ttl"] = opts[0].TTL
	}
	_, err := c.makeRequest("POST", "/api/kv/set/"+url.PathEscape(key), data)
	return err
}

// KVGet gets a value by key
func (c *Client) KVGet(key string) (interface{}, error) {
	respBody, err := c.makeRequest("GET", "/api/kv/get/"+url.PathEscape(key), nil)
	if err != nil {
		return nil, err
	}

	var result map[string]interface{}
	if err := c.unmarshal("/api/kv/get/"+url.PathEscape(key), respBody, &result); err != nil {
		return nil, err
	}

	return result["value"], nil
}

// KVDelete deletes a key
func (c *Client) KVDelete(key string) error {
	_, err := c.makeRequest("DELETE", "/api/kv/delete/"+url.PathEscape(key), nil)
	return err
}

// KVClear removes every key-value entry from the store (clears the KV namespace).
func (c *Client) KVClear() error {
	_, err := c.makeRequest("DELETE", "/api/kv/clear", nil)
	return err
}

// KVBatchGet retrieves multiple keys in a single request
func (c *Client) KVBatchGet(keys []string) ([]map[string]interface{}, error) {
	data := map[string]interface{}{
		"keys": keys,
	}

	respBody, err := c.makeRequest("POST", "/api/kv/batch/get", data)
	if err != nil {
		return nil, err
	}

	var result []map[string]interface{}
	if err := c.unmarshal("/api/kv/batch/get", respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// KVBatchSet sets multiple key-value pairs in a single request.
// TTL from the first entry with a valid TTL is applied to all entries (server limitation).
func (c *Client) KVBatchSet(entries []map[string]interface{}) ([][]interface{}, error) {
	keys := make([]string, len(entries))
	values := make([]map[string]interface{}, len(entries))
	var ttl *int64

	for i, entry := range entries {
		// Safe type assertion for key
		key, ok := entry["key"].(string)
		if !ok {
			return nil, fmt.Errorf("KVBatchSet: entry %d has non-string or missing key", i)
		}
		keys[i] = key
		value, ok := entry["value"].(map[string]interface{})
		if !ok || value == nil {
			return nil, fmt.Errorf("KVBatchSet: entry %d has non-map, nil, or missing value", i)
		}
		values[i] = value
		// Use TTL from first entry if provided (supports both int and int64)
		if ttl == nil {
			if entryTTL, ok := entry["ttl"].(int64); ok {
				ttl = &entryTTL
			} else if entryTTLInt, ok := entry["ttl"].(int); ok {
				ttlVal := int64(entryTTLInt)
				ttl = &ttlVal
			}
		}
	}

	data := map[string]interface{}{
		"keys":   keys,
		"values": values,
	}
	if ttl != nil {
		data["ttl"] = *ttl
	}

	respBody, err := c.makeRequest("POST", "/api/kv/batch/set", data)
	if err != nil {
		return nil, err
	}

	var result [][]interface{}
	if err := c.unmarshal("/api/kv/batch/set", respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// KVBatchDelete deletes multiple keys in a single request
func (c *Client) KVBatchDelete(keys []string) ([][]interface{}, error) {
	data := map[string]interface{}{
		"keys": keys,
	}

	respBody, err := c.makeRequest("DELETE", "/api/kv/batch/delete", data)
	if err != nil {
		return nil, err
	}

	var result [][]interface{}
	if err := c.unmarshal("/api/kv/batch/delete", respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// KVExists checks if a key exists
func (c *Client) KVExists(key string) (bool, error) {
	_, err := c.KVGet(key)
	if err != nil {
		// Check if it's a "not found" error using structured error type
		if httpErr, ok := err.(*HTTPError); ok && httpErr.IsNotFound() {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// KVFind queries/finds KV entries with pattern matching. The pattern supports
// simple wildcards where '*' matches any sequence of characters in a key.
// If includeExpired is true, results will also include entries that are past
// their configured TTL but may still be present in the store.
func (c *Client) KVFind(pattern string, includeExpired bool) ([]map[string]interface{}, error) {
	data := map[string]interface{}{
		"include_expired": includeExpired,
	}
	if pattern != "" {
		data["pattern"] = pattern
	}

	respBody, err := c.makeRequest("POST", "/api/kv/find", data)
	if err != nil {
		return nil, err
	}

	var result []map[string]interface{}
	if err := c.unmarshal("/api/kv/find", respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// KVQuery is an alias for KVFind - queries KV store with pattern
func (c *Client) KVQuery(pattern string, includeExpired bool) ([]map[string]interface{}, error) {
	return c.KVFind(pattern, includeExpired)
}

// ============================================================================
// Transaction Operations
// ============================================================================

// BeginTransaction starts a new transaction on the server. When supplied, the
// isolation level must be one of: "READ_UNCOMMITTED", "READ_COMMITTED",
// "REPEATABLE_READ", or "SERIALIZABLE". Omitting it uses the server default.
// It returns the server-assigned transaction ID or an error.
func (c *Client) BeginTransaction(isolationLevel ...string) (string, error) {
	if len(isolationLevel) > 1 {
		return "", fmt.Errorf("expected at most one isolation level, got %d", len(isolationLevel))
	}

	// Map user-friendly uppercase format to server's PascalCase format
	isolationMap := map[string]string{
		"READ_UNCOMMITTED": "ReadUncommitted",
		"READ_COMMITTED":   "ReadCommitted",
		"REPEATABLE_READ":  "RepeatableRead",
		"SERIALIZABLE":     "Serializable",
	}

	data := map[string]interface{}{}
	if len(isolationLevel) == 1 {
		serverIsolation, valid := isolationMap[isolationLevel[0]]
		if !valid {
			return "", fmt.Errorf("invalid isolation level: %s (must be one of: READ_UNCOMMITTED, READ_COMMITTED, REPEATABLE_READ, SERIALIZABLE)", isolationLevel[0])
		}
		data["isolation_level"] = serverIsolation
	}

	respBody, err := c.makeRequest("POST", "/api/transactions", data)
	if err != nil {
		return "", err
	}

	var result struct {
		TransactionID string `json:"transaction_id"`
	}
	if err := c.unmarshal("/api/transactions", respBody, &result); err != nil {
		return "", err
	}

	return result.TransactionID, nil
}

// GetTransactionStatus gets the status of a transaction
func (c *Client) GetTransactionStatus(transactionID string) (map[string]interface{}, error) {
	respBody, err := c.makeRequest("GET", "/api/transactions/"+url.PathEscape(transactionID), nil)
	if err != nil {
		return nil, err
	}

	var result map[string]interface{}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// CommitTransaction commits a transaction.
//
// Transactions are buffered: statements issued with this transaction ID (via
// the TransactionId option on Insert/Update/Delete/Find/FindByID/…) are staged
// and applied atomically here. They are invisible to others until commit, and
// visible to this transaction's own reads (read-your-writes) only when those
// reads also carry the transaction ID. Commit may fail with an HTTP 409 conflict
// if a record this transaction read or wrote was changed by another committed
// transaction — retry the transaction in that case.
func (c *Client) CommitTransaction(transactionID string) error {
	_, err := c.makeRequest("POST", "/api/transactions/"+url.PathEscape(transactionID)+"/commit", nil)
	return err
}

// RollbackTransaction rolls back a transaction, discarding all staged writes
// (nothing was applied).
func (c *Client) RollbackTransaction(transactionID string) error {
	_, err := c.makeRequest("POST", "/api/transactions/"+url.PathEscape(transactionID)+"/rollback", nil)
	return err
}

// CreateSavepoint creates a named savepoint within a transaction. A later
// RollbackToSavepoint discards everything staged after it.
func (c *Client) CreateSavepoint(transactionID, name string) error {
	data := map[string]interface{}{"name": name}
	_, err := c.makeRequest("POST", "/api/transactions/"+url.PathEscape(transactionID)+"/savepoints", data)
	return err
}

// RollbackToSavepoint rolls the transaction back to a savepoint, discarding
// writes staged after it.
func (c *Client) RollbackToSavepoint(transactionID, name string) error {
	_, err := c.makeRequest("POST", "/api/transactions/"+url.PathEscape(transactionID)+"/savepoints/"+url.PathEscape(name)+"/rollback", nil)
	return err
}

// ReleaseSavepoint releases (forgets) a savepoint. Staged work is unaffected.
func (c *Client) ReleaseSavepoint(transactionID, name string) error {
	_, err := c.makeRequest("DELETE", "/api/transactions/"+url.PathEscape(transactionID)+"/savepoints/"+url.PathEscape(name), nil)
	return err
}

// ListCollections lists all collections
func (c *Client) ListCollections() ([]string, error) {
	respBody, err := c.makeRequest("GET", "/api/collections", nil)
	if err != nil {
		return nil, err
	}

	var result struct {
		Collections []string `json:"collections"`
	}
	// Always use JSON for metadata endpoints
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}

	return result.Collections, nil
}

// ListUserCollections lists only user-created collections, excluding internal
// chat/system collections the server maintains. It mirrors the other clients'
// list_user_collections by passing the server's exclude_internal=true filter.
func (c *Client) ListUserCollections() ([]string, error) {
	respBody, err := c.makeRequest("GET", "/api/collections?exclude_internal=true", nil)
	if err != nil {
		return nil, err
	}

	var result struct {
		Collections []string `json:"collections"`
	}
	// Always use JSON for metadata endpoints
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}

	return result.Collections, nil
}

// DeleteCollection deletes a collection. The name is one path segment: it is
// escaped, so a "/" in it cannot reach another route, and an empty name, "." or
// ".." is refused before any request is sent, because url.PathEscape leaves
// dots alone and a dot segment would resolve to another route
// (ekoDB/ekodb-client-go#121).
func (c *Client) DeleteCollection(collection string) error {
	if collection == "" || collection == "." || collection == ".." {
		return fmt.Errorf("collection name %q is not a usable path segment", collection)
	}
	_, err := c.makeRequest("DELETE", "/api/collections/"+url.PathEscape(collection), nil)
	return err
}

// CollectionExists checks if a collection exists
func (c *Client) CollectionExists(collection string) (bool, error) {
	collections, err := c.ListCollections()
	if err != nil {
		return false, err
	}

	for _, col := range collections {
		if col == collection {
			return true, nil
		}
	}

	return false, nil
}

// countUnsupportedMessage is the Message of the HTTPError CountDocuments and
// CountDocumentsWhere return when the server has no POST /api/count route: an
// ekoDB server older than 0.84.0.
const countUnsupportedMessage = "count requires ekoDB server 0.84.0 or later (POST /api/count is not available on this server)"

// CountDocuments counts every document in a collection, exactly.
//
// It sends POST /api/count/{collection}, so the server counts every record
// however many there are. It requires ekoDB server 0.84.0 or later: an older
// server has no count route, and the call returns an *HTTPError with
// StatusCode 404 and a Message naming the required version. Any other failure
// is returned as the usual *HTTPError carrying the server's status and text.
func (c *Client) CountDocuments(collection string) (int, error) {
	return c.countMatching(collection, nil)
}

// CountDocumentsWhere counts the documents in a collection that match filter,
// exactly. filter is a query expression in the same shape as the "filter" of
// a Find query (for example NewQueryBuilder().Eq("status", "active").Build()["filter"]);
// a nil filter counts every document. It sends POST /api/count/{collection}
// with {"filter": filter} and returns errors as CountDocuments does, including
// 400 for a malformed filter and 403 for a filter on a field the key cannot
// read.
func (c *Client) CountDocumentsWhere(collection string, filter interface{}) (int, error) {
	return c.countMatching(collection, filter)
}

// countMatching sends POST /api/count/{collection}, with {"filter": filter}
// when filter is set and {} otherwise, and returns the server's count.
func (c *Client) countMatching(collection string, filter interface{}) (int, error) {
	body := struct {
		Filter interface{} `json:"filter,omitempty"`
	}{Filter: filter}
	respBody, err := c.makeRequest("POST", "/api/count/"+url.PathEscape(collection), body)
	if err != nil {
		// The count route has no 404 answer of its own, so a 404 means the
		// server predates it.
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && httpErr.IsNotFound() {
			return 0, &HTTPError{StatusCode: http.StatusNotFound, Message: countUnsupportedMessage}
		}
		return 0, err
	}

	var result struct {
		Count *int `json:"count"`
	}
	// Always use JSON for metadata endpoints
	if err := json.Unmarshal(respBody, &result); err != nil {
		// In redaction mode an error carries no server text, and a syntax error quotes it.
		if c.redactErrors {
			return 0, fmt.Errorf("count response could not be decoded")
		}
		return 0, err
	}
	if result.Count == nil {
		// In redaction mode an error carries no server text.
		if c.redactErrors {
			return 0, fmt.Errorf("count response has no count field")
		}
		return 0, fmt.Errorf("count response has no count field: %s", respBody)
	}
	return *result.Count, nil
}

// RestoreRecordStatus restores a deleted record from trash and reports whether
// the record data was recoverable. A successful request can still return false
// after clearing a tombstone whose original data is unavailable.
func (c *Client) RestoreRecordStatus(collection, id string) (bool, error) {
	path := fmt.Sprintf("/api/trash/%s/%s", url.PathEscape(collection), url.PathEscape(id))
	respBody, err := c.makeRequest("POST", path, nil)
	if err != nil {
		return false, err
	}

	var result struct {
		Status   string `json:"status"`
		Restored bool   `json:"restored"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return false, err
	}
	return result.Status == "success" && result.Restored, nil
}

// RestoreRecord restores a deleted record from trash.
//
// Deprecated: use RestoreRecordStatus when the restore outcome matters.
func (c *Client) RestoreRecord(collection, id string) error {
	path := fmt.Sprintf("/api/trash/%s/%s", url.PathEscape(collection), url.PathEscape(id))
	_, err := c.makeRequest("POST", path, nil)
	return err
}

// RestoreCollection restores all deleted records in a collection from trash.
// Records remain in trash for 30 days before permanent deletion.
//
// It returns the number of tombstones cleared (the server's cleared_count).
// That is not the number of records recovered: a tombstone can be cleared
// while the record's data is gone. Use RestoreCollectionCounts for both counts.
func (c *Client) RestoreCollection(collection string) (int, error) {
	result, err := c.RestoreCollectionCounts(collection)
	if err != nil {
		return 0, err
	}
	return result.ClearedCount, nil
}

// RestoreCollectionResult is what restoring a whole collection from trash
// reported. The two counts differ: a tombstone can be cleared while the
// record's data is no longer recoverable, so RecordsRestored can be lower than
// ClearedCount.
type RestoreCollectionResult struct {
	// ClearedCount is the number of tombstones removed (cleared_count).
	ClearedCount int `json:"cleared_count"`
	// RecordsRestored is the number of records whose data was recovered
	// (records_restored). It is nil when the server does not send it, as
	// servers before 0.72.7 do not.
	RecordsRestored *int `json:"records_restored"`
}

// RestoreCollectionCounts restores all deleted records in a collection from
// trash and returns both counts the server reports.
func (c *Client) RestoreCollectionCounts(collection string) (*RestoreCollectionResult, error) {
	path := fmt.Sprintf("/api/trash/%s", url.PathEscape(collection))
	respBody, err := c.makeRequest("POST", path, nil)
	if err != nil {
		return nil, err
	}

	var result RestoreCollectionResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// HealthState is a health status value reported by ekoDB's /api/health.
type HealthState string

// HealthOK and HealthDegraded are the possible HealthStatus.Status values.
// Consumers should compare against these constants rather than bare literals.
const (
	HealthOK       HealthState = "ok"
	HealthDegraded HealthState = "degraded"
	// HealthUnknown is the Status of a snapshot returned when the server is
	// unreachable or its response is unparseable (always paired with a non-nil
	// error), so the serialized snapshot carries a meaningful status rather than
	// an empty string.
	HealthUnknown HealthState = "unknown"
)

// HealthStatus is a snapshot of an ekoDB /api/health probe. Its JSON form is a
// safe summary (reachable/status/integrity_ok); Detail is excluded (json:"-")
// so a consumer can surface the snapshot without leaking the internal body.
//
// It is degraded-tolerant: a reachable server that reports degraded is a
// successful result (err == nil) with Status == HealthDegraded, NOT an error.
// When the server is unreachable (connection refused, timeout, non-2xx, or an
// unparseable body) a non-nil snapshot with Reachable == false and
// Status == HealthUnknown is returned alongside the error.
//
// Consumers MUST base connection/liveness decisions on Reachable (or err == nil)
// and treat degraded as a warning, never as a fatal or reconnect trigger. The
// ekoDB server intentionally returns HTTP 200 while degraded so that liveness
// probes do not restart a degraded-but-recoverable instance.
type HealthStatus struct {
	Reachable   bool        `json:"reachable"`    // a valid /api/health response came back
	Status      HealthState `json:"status"`       // HealthOK | HealthDegraded | HealthUnknown; a missing/odd status on a reachable body -> HealthDegraded
	IntegrityOK bool        `json:"integrity_ok"` // body integrity_ok (public) or integrity.healthy (admin)
	// Detail is the full parsed body (admin responses include internal metrics
	// and collection names). It is NOT serialized (json:"-") so surfacing the
	// snapshot can't leak internals; read it in-process when you need the raw
	// body.
	Detail map[string]interface{} `json:"-"`
}

// ParseHealthStatus interprets a raw /api/health response body per the health
// contract. It is the single source of truth for that interpretation, reused by
// Client.HealthStatus and by non-client probes (e.g. a service that GETs
// /api/health with its own HTTP client for circuit-breaking) so every consumer
// reads health identically.
//
// A parseable body yields a non-nil, Reachable HealthStatus with its reported
// Status (a missing/odd status fails safe to HealthDegraded). An unparseable
// body yields a non-nil snapshot with Reachable == false plus an error.
func ParseHealthStatus(body []byte) (*HealthStatus, error) {
	var result map[string]interface{}
	// Always use JSON for the health endpoint.
	if err := json.Unmarshal(body, &result); err != nil {
		return &HealthStatus{Reachable: false, Status: HealthUnknown}, fmt.Errorf("health check: unparseable response: %w", err)
	}

	// Reachable. Default Status to degraded so a missing/odd status field fails
	// safe (readiness withheld) rather than falsely reading as ok.
	hs := &HealthStatus{Reachable: true, Status: HealthDegraded, Detail: result}
	if s, ok := result["status"].(string); ok && s != "" {
		hs.Status = HealthState(s)
	}
	// Integrity is reported two ways: the public response uses a top-level
	// integrity_ok bool; the admin response nests it as integrity.healthy (and
	// omits integrity_ok). Read whichever is present so IntegrityOK is correct
	// for both.
	if b, ok := result["integrity_ok"].(bool); ok {
		hs.IntegrityOK = b
	} else if integ, ok := result["integrity"].(map[string]interface{}); ok {
		if healthy, ok := integ["healthy"].(bool); ok {
			hs.IntegrityOK = healthy
		}
	}
	return hs, nil
}

// HealthStatus probes /api/health and returns structured, degraded-tolerant
// state. See the HealthStatus type for the contract.
func (c *Client) HealthStatus() (*HealthStatus, error) {
	respBody, err := c.makeRequest("GET", "/api/health", nil)
	if err != nil {
		return &HealthStatus{Reachable: false, Status: HealthUnknown}, err
	}
	return ParseHealthStatus(respBody)
}

// Health reports whether the ekoDB server is reachable.
//
// It returns nil whenever the server answers /api/health — including when the
// server reports "degraded" — and returns an error only when the server is
// unreachable. Use HealthStatus for the "ok" vs "degraded" distinction. This
// is intentionally reachable-only: gating a connection on "status == ok"
// conflates readiness with liveness and blocks startup against a
// degraded-but-serving instance.
func (c *Client) Health() error {
	_, err := c.HealthStatus()
	return err
}
