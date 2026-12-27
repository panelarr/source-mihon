// SPDX-License-Identifier: GPL-3.0-or-later

package e2e

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	mihonv1 "github.com/panelarr/source-mihon/gen/panelarr/mihon/v1"
	"github.com/panelarr/source-mihon/gen/panelarr/mihon/v1/mihonv1connect"
	"github.com/panelarr/source-mihon/internal/mihon"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestEndToEndWebView applies webview_url to a real mihon-source. No browser
// runs: mihon-source stores an address without connecting to it.
func TestEndToEndWebView(t *testing.T) {
	bin := os.Getenv("SOURCE_MIHON_E2E_MIHON_SOURCE")
	if bin == "" {
		t.Skip("run with make e2e (needs a mihon-source build)")
	}
	web := site()
	defer web.Close()
	mihonURL := startMihonSource(t, bin, web.URL)
	ctx := context.Background()

	tr := &http.Transport{Protocols: new(http.Protocols)}
	tr.Protocols.SetUnencryptedHTTP2(true)
	admin := mihonv1connect.NewMihonIntegrationsServiceClient(&http.Client{Transport: tr}, mihonURL, connect.WithGRPC())
	browser := func() *mihonv1.Browser {
		t.Helper()
		req := connect.NewRequest(&mihonv1.GetBrowserRequest{})
		req.Header().Set("Authorization", "Bearer "+adminToken)
		res, err := admin.GetBrowser(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetBrowser()
	}

	logs := &lockedBuffer{}
	p, err := mihon.New(ctx, mihon.Options{
		Initial: map[string]any{"mihon_source_url": mihonURL, "api_key": adminToken},
		Log:     slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	configure := func(webViewURL string) string {
		t.Helper()
		before := time.Now()
		if err := p.Set(ctx, map[string]any{"mihon_source_url": mihonURL, "api_key": adminToken, "webview_url": webViewURL}); err != nil {
			t.Fatal(err)
		}
		syncCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := p.Synced(syncCtx, before); err != nil {
			t.Fatal(err)
		}
		return p.StoreProblem()
	}
	sets := func() int { return strings.Count(logs.String(), "browser address set in mihon-source") }

	stored := mihonv1.BrowserAddressSource_BROWSER_ADDRESS_SOURCE_STORED
	calls := 0
	for _, c := range []struct{ url, shown string }{
		{"http://127.0.0.1:9", "http://127.0.0.1:9"},
		{"HTTP://LocalHost:80/", "http://localhost"},
		{"ws://localhost:9/a/../devtools", "ws://localhost:9/devtools"},
		{"off", ""},
	} {
		// Twice: the second time finds it in place.
		for range 2 {
			if problem := configure(c.url); problem != "" {
				t.Fatalf("%s: %s", c.url, problem)
			}
		}
		calls++
		if b := browser(); b.GetAddressSource() != stored || b.GetUrl() != c.shown || b.GetConfigured() != (c.shown != "") {
			t.Errorf("%s: %v", c.url, b)
		}
		if got := sets(); got != calls {
			t.Errorf("%s: %d calls, want %d", c.url, got, calls)
		}
	}

	for range 2 {
		if problem := configure("default"); problem != "" {
			t.Fatal(problem)
		}
	}
	if b := browser(); b.GetAddressSource() == stored || sets() != calls+1 {
		t.Errorf("default: %v after %d calls", b, sets())
	}

	problem := configure("http://user:s3cret@localhost:9")
	if !strings.HasPrefix(problem, "browser: mihon-source refused webview_url: ") || strings.Contains(problem, "s3cret") {
		t.Errorf("refused: %q", problem)
	}
	if strings.Contains(logs.String(), "s3cret") {
		t.Errorf("logs:\n%s", logs.String())
	}
}
