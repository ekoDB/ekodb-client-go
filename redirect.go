package ekodb

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// redirectReason is why a redirect is refused.
const redirectReason = "redirects are not followed; use an address the server answers without a redirect"

// isRedirect reports whether a status sends a request on to another address.
func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// shownTarget is the address a redirect of a request for from points at, as an
// error may show it: no user information, query or fragment, and no path when
// originOnly is set. location is the answer's Location header.
func shownTarget(from *url.URL, location string, originOnly bool) string {
	if location == "" {
		return "no address"
	}
	target, err := from.Parse(location)
	if err != nil {
		return "an unreadable address"
	}
	if target.Host == "" {
		return fmt.Sprintf("a %s: address", target.Scheme)
	}
	shown := url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path, RawPath: target.RawPath}
	if originOnly {
		shown.Path, shown.RawPath = "", ""
	}
	return shown.String()
}

// refusedRedirect is the error of a redirect answering a request for from.
func refusedRedirect(status int, from *url.URL, location string, originOnly bool) *HTTPError {
	return &HTTPError{
		StatusCode: status,
		Message:    fmt.Sprintf("refused to follow a redirect (HTTP %d) to %s: %s", status, shownTarget(from, location, originOnly), redirectReason),
	}
}

// roundTripperFunc is a function used as an http.RoundTripper.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// refuseRedirects is the transport of both HTTP clients. It turns a redirect
// answered through next into its refusal, so net/http never sees one: it
// follows none, and quotes no Location in an error of its own. An admin path
// can hold a key, so the refusal of a client that redacts errors names the
// target's origin only.
func (c *Client) refuseRedirects(next http.RoundTripper) http.RoundTripper {
	return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		resp, err := next.RoundTrip(req)
		if err != nil || !isRedirect(resp.StatusCode) {
			return resp, err
		}
		_ = resp.Body.Close()
		return nil, refusedRedirect(resp.StatusCode, req.URL, resp.Header.Get("Location"), c.redactErrors)
	})
}

// isRefusedRedirect reports whether err is, or wraps, the refusal of a
// redirect.
func isRefusedRedirect(err error) bool {
	var refused *HTTPError
	return errors.As(err, &refused) && isRedirect(refused.StatusCode)
}

// do sends a request through client. A refused redirect is returned on its own,
// without the *url.Error net/http wraps it in, which quotes the request URL.
func do(client *http.Client, req *http.Request) (*http.Response, error) {
	resp, err := client.Do(req)
	var refused *HTTPError
	if errors.As(err, &refused) {
		return nil, refused
	}
	return resp, err
}
