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
	hang := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	t.Cleanup(silent.Close)
	t.Cleanup(func() { close(hang) })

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
		{name: "no answer in time", url: silent.URL, setup: func(tr *http.Transport) {
			tr.ResponseHeaderTimeout = 20 * time.Millisecond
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
			_, err := call(context.Background(), u, func() (*sourcev1.ListSourcesResponse, error) {
				attempts++
				return u.source.ListSources(context.Background(), &sourcev1.ListSourcesRequest{})
			})
			check("source", attempts, err)
			attempts = 0
			_, err = call(context.Background(), u, func() (*connect.Response[mihonv1.ListStoresResponse], error) {
				attempts++
				return u.stores.ListStores(context.Background(), connect.NewRequest(&mihonv1.ListStoresRequest{}))
			})
			check("admin", attempts, err)
		})
	}
}

// The caller running out of time says nothing about mihon-source.
func TestCallerDeadlineIsNotUnreachable(t *testing.T) {
	hang := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	t.Cleanup(silent.Close)
	t.Cleanup(func() { close(hang) })
	u := newUpstream(Settings{URL: silent.URL})
	t.Cleanup(u.close)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var attempts atomic.Int32
	_, err := call(ctx, u, func() (*sourcev1.ListSourcesResponse, error) {
		attempts.Add(1)
		return u.source.ListSources(ctx, &sourcev1.ListSourcesRequest{})
	})
	if attempts.Load() != 1 || plugin.ErrorCode(err) != connect.CodeDeadlineExceeded || strings.Contains(err.Error(), "can't be reached") {
		t.Fatalf("%d attempts: %v", attempts.Load(), err)
	}
}
