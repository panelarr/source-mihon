// SPDX-License-Identifier: GPL-3.0-or-later

package mihon

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	sourcev1 "github.com/panelarr/source-api/gen/panelarr/source/v1"
	"github.com/panelarr/source-api/sdk/plugin"

	mihonv1 "github.com/panelarr/source-mihon/gen/panelarr/mihon/v1"
)

func TestTransportFailuresAreUnreachableAndRetried(t *testing.T) {
	refused := httptest.NewServer(nil)
	refused.Close()
	silent := newSilentServer(t, false)

	cases := []struct {
		name  string
		url   string
		setup func(*http.Transport)
	}{
		{name: "connection refused", url: refused.URL},
		{name: "DNS failure", url: "http://mihon-source.invalid", setup: func(tr *http.Transport) {
			tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "mihon-source.invalid", IsNotFound: true}}
			}
		}},
		{name: "dial timeout", url: silent.URL, setup: func(tr *http.Transport) {
			tr.DialContext = (&net.Dialer{Timeout: time.Nanosecond}).DialContext
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := newUpstream(Settings{URL: c.url})
			t.Cleanup(u.close)
			if c.setup != nil {
				c.setup(u.http.Transport.(*http.Transport))
			}
			check := func(client string, attempts int, err error) {
				t.Helper()
				if attempts != 1+len(retryDelays) {
					t.Errorf("%s client: %d attempts", client, attempts)
				}
				if plugin.ErrorReason(err) != plugin.ReasonSourceDown || !strings.Contains(err.Error(), "can't be reached") {
					t.Errorf("%s client: %v", client, err)
				}
			}
			var attempts int
			_, err := read(context.Background(), u, func() (*sourcev1.ListSourcesResponse, error) {
				attempts++
				return u.source.ListSources(context.Background(), &sourcev1.ListSourcesRequest{})
			})
			check("source", attempts, err)
			attempts = 0
			_, err = read(context.Background(), u, func() (*connect.Response[mihonv1.ListStoresResponse], error) {
				attempts++
				return u.stores.ListStores(context.Background(), connect.NewRequest(&mihonv1.ListStoresRequest{}))
			})
			check("admin", attempts, err)
		})
	}
}

// A request mihon-source got and hasn't answered may still be running, so it
// isn't sent again. Over TLS the client speaks HTTP/2, which words the timeout
// its own way.
func TestNoAnswerInTimeIsNotRetried(t *testing.T) {
	for _, c := range []struct {
		name string
		tls  bool
	}{{name: "HTTP"}, {name: "HTTPS", tls: true}} {
		t.Run(c.name, func(t *testing.T) {
			silent := newSilentServer(t, c.tls)
			u := newUpstream(Settings{URL: silent.URL})
			t.Cleanup(u.close)
			tr := u.http.Transport.(*http.Transport)
			tr.ResponseHeaderTimeout = 50 * time.Millisecond
			if c.tls {
				tr.TLSClientConfig = silent.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			}
			check := func(client string, attempts int, err error) {
				t.Helper()
				if attempts != 1 {
					t.Errorf("%s client: %d attempts", client, attempts)
				}
				if plugin.ErrorCode(err) != connect.CodeDeadlineExceeded || plugin.ErrorReason(err) != "" ||
					!strings.Contains(err.Error(), "didn't answer in time") || strings.Contains(err.Error(), "can't be reached") {
					t.Errorf("%s client: %v", client, err)
				}
				if c.tls && !strings.Contains(err.Error(), "http2:") {
					t.Errorf("%s client didn't use HTTP/2: %v", client, err)
				}
			}
			var attempts int
			_, err := read(context.Background(), u, func() (*sourcev1.ListSourcesResponse, error) {
				attempts++
				return u.source.ListSources(context.Background(), &sourcev1.ListSourcesRequest{})
			})
			check("source", attempts, err)
			attempts = 0
			_, err = read(context.Background(), u, func() (*connect.Response[mihonv1.ListStoresResponse], error) {
				attempts++
				return u.stores.ListStores(context.Background(), connect.NewRequest(&mihonv1.ListStoresRequest{}))
			})
			check("admin", attempts, err)
		})
	}
}

// The caller running out of time says nothing about mihon-source.
func TestCallerDeadlineIsNotUnreachable(t *testing.T) {
	silent := newSilentServer(t, false)
	u := newUpstream(Settings{URL: silent.URL})
	t.Cleanup(u.close)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var attempts atomic.Int32
	_, err := read(ctx, u, func() (*sourcev1.ListSourcesResponse, error) {
		attempts.Add(1)
		return u.source.ListSources(ctx, &sourcev1.ListSourcesRequest{})
	})
	if attempts.Load() != 1 || plugin.ErrorCode(err) != connect.CodeDeadlineExceeded || strings.Contains(err.Error(), "can't be reached") {
		t.Fatalf("%d attempts: %v", attempts.Load(), err)
	}
}

func TestTimeLimits(t *testing.T) {
	u := newUpstream(Settings{URL: DefaultURL})
	t.Cleanup(u.close)
	limit := func(hc *http.Client) time.Duration { return hc.Transport.(*http.Transport).ResponseHeaderTimeout }
	if got := limit(u.http); got != 150*time.Second {
		t.Errorf("most calls wait %s", got)
	}
	// Longer than the 5 minutes mihon-source gives a download, and within the
	// 10 the server gives a package task.
	if got := limit(u.downloadHTTP); got <= 5*time.Minute || got >= 10*time.Minute {
		t.Errorf("downloads wait %s", got)
	}
}

// newSilentServer accepts requests and never answers them.
func newSilentServer(t *testing.T, tls bool) *httptest.Server {
	t.Helper()
	hang := make(chan struct{})
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	if tls {
		s.EnableHTTP2 = true
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(hang) })
	return s
}
