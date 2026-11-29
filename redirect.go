package ekodb

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// RedirectPolicy is what the client does when a server answers a request with
// a redirect. Set it with ClientConfig.RedirectPolicy.
//
// Whatever the policy, the token exchange and the AdminClient never follow a
// redirect, and a WebSocket upgrade is never redirected. A refused redirect is
// an *HTTPError carrying the redirect status, whose message names the target
// without its user information, query or fragment. It is never retried.
type RedirectPolicy int

const (
	// RedirectSameOrigin follows up to 10 redirects that stay on the origin
	// (scheme, host and port) of the request. A redirect that leaves the origin
	// is refused, and so is a 301, 302 or 303 answering a method other than GET
	// or HEAD: following it would send a GET without the body. It is the zero
	// value and the default.
	RedirectSameOrigin RedirectPolicy = iota
	// RedirectNever follows no redirect.
	RedirectNever
)

// maxRedirects is the most redirects one request follows.
const maxRedirects = 10

const (
	tokenRedirectReason     = "the token exchange is never redirected; set the base URL to the address the server answers on"
	adminRedirectReason     = "admin requests are never redirected; set the base URL to the address the server answers on"
	websocketRedirectReason = "a WebSocket upgrade is never redirected; use the address the server answers on"
	neverRedirectReason     = "the redirect policy follows no redirect"
	originRedirectReason    = "the redirect leaves the origin of the request; set the base URL to the address the server answers on"
	methodRedirectReason    = "the redirect would change the request to a GET without its body; the server or a proxy in front of it must answer this address without that redirect"
	countRedirectReason     = "too many redirects"
)

// changesRequest reports whether following a redirect with this status would
// send a different request: a 301, 302 or 303 answering any method but GET or
// HEAD is followed by net/http as a GET without the body.
func changesRequest(status int, method string) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
		return method != http.MethodGet && method != http.MethodHead
	}
	return false
}

// sameOrigin reports whether two URLs have the same scheme, host and port.
func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		port(a) == port(b)
}

// checkRedirect is the http.Client.CheckRedirect of a data request. Go itself
// keeps the Authorization header for the same host name on any port or scheme,
// so a redirect is followed only on the origin of the first request, and only
// when the next request keeps the method that was sent.
func (p RedirectPolicy) checkRedirect(req *http.Request, via []*http.Request) error {
	if p == RedirectSameOrigin && len(via) <= maxRedirects && sameOrigin(via[0].URL, req.URL) &&
		!changesRequest(req.Response.StatusCode, via[len(via)-1].Method) {
		return nil
	}
	return http.ErrUseLastResponse
}

// refuseRedirect is the http.Client.CheckRedirect of a request that is never
// redirected.
func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// shownTarget is a redirect target as an error may show it: no user
// information, query or fragment, and no path when originOnly is set.
func shownTarget(target *url.URL, originOnly bool) string {
	if target.Host == "" {
		return fmt.Sprintf("a %s: address", target.Scheme)
	}
	shown := url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path, RawPath: target.RawPath}
	if originOnly {
		shown.Path, shown.RawPath = "", ""
	}
	return shown.String()
}

// unfollowedRedirect returns the target of a response that is a redirect the
// HTTP client left unfollowed.
func unfollowedRedirect(resp *http.Response) (*url.URL, bool) {
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return nil, false
	}
	target, err := resp.Location()
	return target, err == nil
}

func refusedRedirect(status int, target, reason string) *HTTPError {
	return &HTTPError{
		StatusCode: status,
		Message:    fmt.Sprintf("refused to follow a redirect (HTTP %d) to %s: %s", status, target, reason),
	}
}

// do sends a request through client. An answer that is a redirect the client
// did not follow is returned as the error refusal builds from it.
func do(client *http.Client, req *http.Request, refusal func(resp *http.Response, target *url.URL) *HTTPError) (*http.Response, error) {
	resp, err := client.Do(req)
	if err != nil {
		// net/http quotes a Location it cannot parse, user information included.
		if strings.Contains(err.Error(), "failed to parse Location header") {
			return nil, &HTTPError{Message: "refused to follow a redirect to an unreadable address"}
		}
		return nil, err
	}
	if target, ok := unfollowedRedirect(resp); ok {
		_ = resp.Body.Close()
		return nil, refusal(resp, target)
	}
	return resp, nil
}

// doData sends a request that carries the bearer token.
func (c *Client) doData(client *http.Client, req *http.Request) (*http.Response, error) {
	return do(client, req, func(resp *http.Response, target *url.URL) *HTTPError {
		// The admin client redacts, and an admin path can name a key.
		if c.redactErrors {
			return refusedRedirect(resp.StatusCode, shownTarget(target, true), adminRedirectReason)
		}
		reason := countRedirectReason
		switch {
		case c.redirectPolicy == RedirectNever:
			reason = neverRedirectReason
		case !sameOrigin(resp.Request.URL, target):
			reason = originRedirectReason
		case changesRequest(resp.StatusCode, resp.Request.Method):
			reason = methodRedirectReason
		}
		return refusedRedirect(resp.StatusCode, shownTarget(target, false), reason)
	})
}

// doTokenExchange sends the request that carries the API key. It follows no
// redirect, whatever the client's policy. The admin client's refusal names the
// target's origin only, like every other admin refusal.
func (c *Client) doTokenExchange(req *http.Request) (*http.Response, error) {
	exchange := *c.httpClient
	exchange.CheckRedirect = refuseRedirect
	return do(&exchange, req, func(resp *http.Response, target *url.URL) *HTTPError {
		return refusedRedirect(resp.StatusCode, shownTarget(target, c.redactErrors), tokenRedirectReason)
	})
}
