// SPDX-License-Identifier: GPL-3.0-or-later

package mihon

import (
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// FailDials makes the current connection fail to send requests for path, as
// if no connection could be made, and counts the attempts.
func (p *Plugin) FailDials(path string, attempts *atomic.Int32) {
	u := p.up.Load()
	for _, hc := range []*http.Client{u.http, u.downloadHTTP} {
		hc.Transport = failDial{next: hc.Transport, path: path, attempts: attempts}
	}
}

type failDial struct {
	next     http.RoundTripper
	path     string
	attempts *atomic.Int32
}

func (f failDial) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != f.path {
		return f.next.RoundTrip(r)
	}
	f.attempts.Add(1)
	if r.Body != nil {
		_ = r.Body.Close()
	}
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
}

// SetTimeLimits shortens how long the current connection waits for an answer:
// to most calls, and to the ones that download.
func (p *Plugin) SetTimeLimits(answer, download time.Duration) {
	u := p.up.Load()
	u.http.Transport.(*http.Transport).ResponseHeaderTimeout = answer
	u.downloadHTTP.Transport.(*http.Transport).ResponseHeaderTimeout = download
}

// FastRetries makes retries immediate for the length of a test.
func FastRetries(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { retryDelays = old })
}
