package ekodb

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The client sets no TLS curve preferences: every connection takes the Go
// toolchain's defaults. These tests read the ClientHello each transport sends,
// so a TLS configuration that drops the hybrid post-quantum group fails them.

// helloServer is a TLS server with a certificate nobody trusts. It hands over
// the key exchange groups of each ClientHello and counts the requests that get
// past the handshake.
type helloServer struct {
	url      string
	groups   chan []tls.CurveID
	requests atomic.Int32
}

func newHelloServer(t *testing.T) *helloServer {
	t.Helper()
	hello := &helloServer{groups: make(chan []tls.CurveID, 8)}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hello.requests.Add(1)
	}))
	server.TLS = &tls.Config{
		GetConfigForClient: func(info *tls.ClientHelloInfo) (*tls.Config, error) {
			select {
			case hello.groups <- slices.Clone(info.SupportedCurves):
			default:
			}
			return nil, nil
		},
	}
	// The refused handshake is the point of the test, not a log line.
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	hello.url = server.URL
	return hello
}

func TestDefaultConnectionsOfferHybridPostQuantumFirst(t *testing.T) {
	tokenSourceClient := func(baseURL string) (*Client, error) {
		return NewClientWithConfig(ClientConfig{
			BaseURL:     baseURL,
			TokenSource: func() (string, error) { return farJWT("pq"), nil },
			Timeout:     10 * time.Second,
		})
	}
	connections := []struct {
		name    string
		connect func(baseURL string) error
	}{
		{"REST", func(baseURL string) error {
			// The API key client exchanges its key over the request transport.
			_, err := NewClientWithConfig(ClientConfig{
				BaseURL: baseURL,
				APIKey:  "test-key",
				Timeout: 10 * time.Second,
			})
			return err
		}},
		{"stream", func(baseURL string) error {
			client, err := tokenSourceClient(baseURL)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err = client.SubscribeSSE(ctx, "events", nil)
			return err
		}},
		{"WebSocket", func(baseURL string) error {
			client, err := tokenSourceClient(baseURL)
			if err != nil {
				return err
			}
			ws, err := client.WebSocket(strings.Replace(baseURL, "https://", "wss://", 1))
			if err == nil {
				_ = ws.Close()
			}
			return err
		}},
	}

	for _, connection := range connections {
		t.Run(connection.name, func(t *testing.T) {
			server := newHelloServer(t)

			err := connection.connect(server.url)

			var refused *tls.CertificateVerificationError
			if !errors.As(err, &refused) {
				t.Errorf("untrusted certificate: got error %v, want a certificate verification failure", err)
			}
			if n := server.requests.Load(); n != 0 {
				t.Errorf("%d requests reached the untrusted server", n)
			}
			select {
			case groups := <-server.groups:
				if len(groups) == 0 || groups[0] != tls.X25519MLKEM768 {
					t.Errorf("key exchange groups %v, want X25519MLKEM768 first", groups)
				}
				if !slices.Contains(groups, tls.X25519) {
					t.Errorf("key exchange groups %v, want X25519 still offered", groups)
				}
			default:
				t.Fatal("the server saw no ClientHello")
			}
		})
	}
}
