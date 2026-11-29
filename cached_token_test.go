package ekodb

import (
	"net/http"
	"testing"
	"time"
)

// assertCached checks what CachedToken returns, and that asking sent nothing.
// No token is printed.
func assertCached(t *testing.T, when string, client *Client, seen *recorder, want string) {
	t.Helper()
	before := len(seen.all())
	token, ok := client.CachedToken()
	if token != want || ok != (want != "") {
		t.Errorf("%s: wrong cached token (holds one: %v)", when, ok)
	}
	if after := len(seen.all()); after != before {
		t.Errorf("%s: CachedToken sent %d requests", when, after-before)
	}
}

// exchanging serves the token exchange: the first one answers with token, every
// later one fails. Every other route answers 401.
func exchanging(t *testing.T, token string) (string, *recorder) {
	server, seen := mockServer(t, func(w http.ResponseWriter, req *http.Request, earlier int) {
		switch {
		case req.URL.Path != "/api/auth/token":
			w.WriteHeader(http.StatusUnauthorized)
		case earlier == 0:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"` + token + `"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	return server.URL, seen
}

func TestCachedTokenBeforeAnyExchangeIsNone(t *testing.T) {
	url, seen := exchanging(t, redirectToken)
	client := newUninitializedClient(ClientConfig{BaseURL: url, APIKey: redirectAPIKey})

	assertCached(t, "before any exchange", client, seen, "")

	if got := len(seen.all()); got != 0 {
		t.Errorf("%d requests before any exchange", got)
	}
}

func TestCachedTokenReturnsTheTokenOfTheExchange(t *testing.T) {
	url, seen := exchanging(t, redirectToken)
	client := redirectTestClient(t, url)

	assertCached(t, "after one exchange", client, seen, redirectToken)

	client.ClearTokenCache()
	assertCached(t, "after clearing", client, seen, "")
	if got := seen.hits("/api/auth/token"); got != 1 {
		t.Errorf("%d token exchanges", got)
	}
}

// A token near or past its expiry is returned as it is cached.
func TestCachedTokenDoesNotRefreshAnExpiredToken(t *testing.T) {
	for _, left := range []time.Duration{30 * time.Second, -time.Hour} {
		expiring := makeTestJWT(map[string]interface{}{"exp": time.Now().Add(left).Unix()})
		url, seen := exchanging(t, expiring)
		client := redirectTestClient(t, url)

		assertCached(t, left.String(), client, seen, expiring)

		if got := seen.hits("/api/auth/token"); got != 1 {
			t.Errorf("%s: %d token exchanges", left, got)
		}
	}
}

// A refresh that fails leaves the cache as it was.
func TestCachedTokenAfterAFailedRefreshKeepsTheEarlierToken(t *testing.T) {
	url, seen := exchanging(t, redirectToken)
	client := redirectTestClient(t, url)

	if _, err := client.RefreshToken(); err == nil {
		t.Fatal("the forced refresh did not fail")
	}
	assertCached(t, "after a failed forced refresh", client, seen, redirectToken)

	if _, err := client.ListCollections(); err == nil {
		t.Fatal("the refresh after a 401 did not fail")
	}
	assertCached(t, "after a failed refresh on a 401", client, seen, redirectToken)

	if got := seen.hits("/api/auth/token"); got != 3 {
		t.Errorf("%d token exchanges", got)
	}
}

func TestCachedTokenAfterAFailedRefreshOfAClearedCacheIsNone(t *testing.T) {
	url, seen := exchanging(t, redirectToken)
	client := redirectTestClient(t, url)
	client.ClearTokenCache()

	if _, err := client.RefreshToken(); err == nil {
		t.Fatal("the refresh did not fail")
	}

	assertCached(t, "after a failed refresh", client, seen, "")
	if got := seen.hits("/api/auth/token"); got != 2 {
		t.Errorf("%d token exchanges", got)
	}
}

// An exchange in flight is not waited for.
func TestCachedTokenDoesNotWaitForAnExchangeInFlight(t *testing.T) {
	arrived := make(chan struct{})
	release := make(chan struct{})
	server, seen := mockServer(t, func(w http.ResponseWriter, _ *http.Request, earlier int) {
		if earlier > 0 {
			close(arrived)
			<-release
		}
		writeToken(w)
	})
	client := redirectTestClient(t, server.URL)
	refreshed := make(chan error, 1)
	go func() {
		_, err := client.RefreshToken()
		refreshed <- err
	}()
	<-arrived

	asked := make(chan string, 1)
	go func() {
		token, _ := client.CachedToken()
		asked <- token
	}()

	select {
	case token := <-asked:
		if token != redirectToken {
			t.Error("not the token cached before the exchange")
		}
	case <-time.After(time.Second):
		t.Error("CachedToken waited for the exchange")
	}
	close(release)
	if err := <-refreshed; err != nil {
		t.Errorf("refresh: %v", err)
	}
	if got := len(seen.all()); got != 2 {
		t.Errorf("%d requests", got)
	}
}
