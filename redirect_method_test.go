package ekodb

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// sentCall is a public method that sends a request other than a GET, and an
// answer it accepts.
type sentCall struct {
	name, method, answer string
	send                 func(client *Client) error
}

var sentCalls = []sentCall{
	{"Insert", http.MethodPost, `{"id":"a"}`, func(c *Client) error {
		_, err := c.Insert("things", Record{"name": "a"})
		return err
	}},
	{"Find", http.MethodPost, `[]`, func(c *Client) error {
		_, err := c.Find("things", NewQueryBuilder().Eq("name", "a").Limit(1).Build())
		return err
	}},
	{"Update", http.MethodPut, `{"id":"a"}`, func(c *Client) error {
		_, err := c.Update("things", "a", Record{"name": "b"})
		return err
	}},
	{"Delete", http.MethodDelete, `{}`, func(c *Client) error {
		return c.Delete("things", "a")
	}},
	{"RawCompletionStream", http.MethodPost, "data: {\"content\":\"done\"}\n\n", func(c *Client) error {
		_, err := c.RawCompletionStream(RawCompletionRequest{Message: "hi"})
		return err
	}},
	{"RawCompletionStreamWithProgress", http.MethodPost, "data: {\"content\":\"done\"}\n\n", func(c *Client) error {
		_, err := c.RawCompletionStreamWithProgress(RawCompletionRequest{Message: "hi"}, nil)
		return err
	}},
	{"ChatMessageStream", http.MethodPost, "data: {\"content\":\"done\"}\n\n", func(c *Client) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		events, err := c.ChatMessageStream(ctx, "chat", ChatMessageRequest{Message: "hi"})
		if err != nil {
			return err
		}
		for range events {
		}
		return nil
	}},
}

var rewritingRedirects = []int{301, 302, 303}

// assertRefusedAsChanged checks the refusal of a redirect that would have sent
// a different request.
func assertRefusedAsChanged(t *testing.T, name string, err error, status int, target string) {
	t.Helper()
	var refused *HTTPError
	if !errors.As(err, &refused) || refused.StatusCode != status {
		t.Errorf("%s %d: not a refused redirect with that status", name, status)
		return
	}
	assertNames(t, err, status, target)
	assertNoLeak(t, err, false)
	if !strings.Contains(err.Error(), "would change the request") {
		t.Errorf("%s %d: the refusal does not say why", name, status)
	}
}

func TestARedirectThatWouldChangeTheRequestIsRefused(t *testing.T) {
	for _, call := range sentCalls {
		for _, status := range rewritingRedirects {
			var location string
			server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
				switch req.URL.Path {
				case "/api/auth/token":
					writeToken(w)
				case "/moved":
					_, _ = w.Write([]byte(call.answer))
				default:
					redirectTo(w, status, location)
				}
			})
			// The same origin, written with everything an error must not show.
			location = targetWithSecrets(server)

			err := call.send(redirectTestClient(t, server.URL))

			if got := seen.hits("/moved"); got != 0 {
				t.Errorf("%s %d: the target was asked %d times", call.name, status, got)
			}
			assertRefusedAsChanged(t, call.name, err, status, server.URL+"/moved")
			if got := len(seen.all()); got != 2 {
				t.Errorf("%s %d: %d requests, want the token exchange and one send", call.name, status, got)
			}
		}
	}
}

// A hop that keeps the request is followed; the one after it that would change
// the request is refused.
func TestALaterRedirectThatWouldChangeTheRequestIsRefused(t *testing.T) {
	for _, status := range rewritingRedirects {
		server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
			switch req.URL.Path {
			case "/api/auth/token":
				writeToken(w)
			case "/api/insert/things":
				redirectTo(w, 307, "/second")
			case "/second":
				redirectTo(w, status, "/moved")
			default:
				_, _ = w.Write([]byte(`{"id":"a"}`))
			}
		})

		_, err := redirectTestClient(t, server.URL).Insert("things", Record{"name": "a"})

		if got := seen.hits("/moved"); got != 0 {
			t.Errorf("%d: the target was asked %d times", status, got)
		}
		if got := seen.hits("/second"); got != 1 {
			t.Errorf("%d: the first redirect was followed %d times", status, got)
		}
		assertRefusedAsChanged(t, "Insert", err, status, server.URL+"/moved")
	}
}

func TestA307Or308OnTheSameOriginDeliversTheMethodAndBody(t *testing.T) {
	for _, call := range sentCalls {
		for _, status := range []int{307, 308} {
			server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, _ int) {
				switch req.URL.Path {
				case "/api/auth/token":
					writeToken(w)
				case "/moved":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(call.answer))
				default:
					redirectTo(w, status, "/moved")
				}
			})

			if err := call.send(redirectTestClient(t, server.URL)); err != nil {
				t.Errorf("%s %d: %v", call.name, status, err)
			}

			requests := seen.all()
			if len(requests) != 3 || requests[2].path != "/moved" {
				t.Errorf("%s %d: %d requests, want the redirect followed once", call.name, status, len(requests))
				continue
			}
			sent, moved := requests[1], requests[2]
			if sent.method != call.method || moved.method != call.method {
				t.Errorf("%s %d: sent %s, followed as %s", call.name, status, sent.method, moved.method)
			}
			if call.method != http.MethodDelete && sent.body == "" {
				t.Errorf("%s %d: no body was sent", call.name, status)
			}
			if moved.body != sent.body {
				t.Errorf("%s %d: the body was not delivered", call.name, status)
			}
			if moved.authorization != "Bearer "+redirectToken {
				t.Errorf("%s %d: followed without the token", call.name, status)
			}
		}
	}
}

// The reasons that held before still come first: the policy that follows
// nothing, then a redirect that leaves the origin.
func TestARefusedWriteKeepsTheEarlierReasons(t *testing.T) {
	for _, status := range rewritingRedirects {
		server, seen := redirectingData(t, status, "/moved")
		client, err := NewClientWithConfig(ClientConfig{BaseURL: server.URL, APIKey: redirectAPIKey, Format: JSON, RedirectPolicy: RedirectNever})
		if err != nil {
			t.Fatalf("client: %v", err)
		}
		_, neverErr := client.Insert("things", Record{"name": "a"})
		assertNames(t, neverErr, status, server.URL+"/moved")
		if neverErr != nil && !strings.Contains(neverErr.Error(), neverRedirectReason) {
			t.Errorf("%d: the refusal does not name the policy", status)
		}
		if seen.hits("/moved") != 0 {
			t.Errorf("%d: followed under RedirectNever", status)
		}

		other, received := otherServer(t)
		crossing, _ := redirectingData(t, status, other.URL+"/moved")
		_, originErr := redirectTestClient(t, crossing.URL).Insert("things", Record{"name": "a"})
		assertNames(t, originErr, status, other.URL+"/moved")
		if originErr != nil && !strings.Contains(originErr.Error(), originRedirectReason) {
			t.Errorf("%d: the refusal does not name the origin", status)
		}
		assertNothingReceived(t, received)
	}
}

// No public method sends a HEAD, so the policy is asked directly.
func TestARedirectIsJudgedByTheMethodThatWasSent(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		for _, status := range allRedirects {
			sent, err := http.NewRequest(method, "http://db.example/api", nil)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			next, err := http.NewRequest(http.MethodGet, "http://db.example/moved", nil)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			next.Response = &http.Response{StatusCode: status}

			got := RedirectSameOrigin.checkRedirect(next, []*http.Request{sent})

			followed := method == http.MethodGet || method == http.MethodHead || status == 307 || status == 308
			if followed != (got == nil) {
				t.Errorf("%s %d: followed = %v", method, status, got == nil)
			}
		}
	}
}
