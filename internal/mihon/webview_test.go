// SPDX-License-Identifier: GPL-3.0-or-later

package mihon_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	sourcev1 "github.com/panelarr/source-api/gen/panelarr/source/v1"
	"github.com/panelarr/source-api/sdk/plugin"
	"github.com/panelarr/source-api/sdk/plugintest"

	mihonv1 "github.com/panelarr/source-mihon/gen/panelarr/mihon/v1"
	"github.com/panelarr/source-mihon/gen/panelarr/mihon/v1/mihonv1connect"
	"github.com/panelarr/source-mihon/internal/mihon"
)

// fakeBrowser is mihon-source's browser setting: what SetBrowser stored over
// what the environment names, shown the way mihon-source shows it.
type fakeBrowser struct {
	mihonv1connect.UnimplementedMihonIntegrationsServiceHandler
	mu     sync.Mutex
	env    string
	stored *string // nil: nothing stored; "": no browser
	gets   int
	sets   int
	// noSetting acts as a mihon-source from before SetBrowser; absent as one
	// without GetBrowser either.
	noSetting, absent bool
	// setUnimplemented is a mihon-source that reports its browser setting but
	// has no SetBrowser; quoteRefusal makes it quote the address it refuses.
	setUnimplemented, quoteRefusal bool
}

func (f *fakeBrowser) byHand(address *string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stored = address
}

func (f *fakeBrowser) state() (stored *string, gets, sets int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stored, f.gets, f.sets
}

// show writes a stored address as mihon-source does: scheme and host in lower
// case, without a default port, with dot segments resolved.
func show(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	u.Host = strings.TrimSuffix(strings.ToLower(u.Host), ":80")
	if u.Path != "" {
		u.Path = path.Clean(u.Path)
	}
	return strings.TrimRight(u.String(), "/")
}

func (f *fakeBrowser) shown() *mihonv1.Browser {
	b := &mihonv1.Browser{}
	switch {
	case f.stored != nil:
		b.AddressSource = mihonv1.BrowserAddressSource_BROWSER_ADDRESS_SOURCE_STORED
		b.Url, b.Configured = show(*f.stored), *f.stored != ""
	case f.env != "":
		b.AddressSource = mihonv1.BrowserAddressSource_BROWSER_ADDRESS_SOURCE_ENVIRONMENT
		u, _ := url.Parse(f.env)
		b.Url, b.Configured = u.Scheme+"://"+u.Host, true
		if u.Path != "" {
			b.Url += "/…"
		}
	default:
		b.AddressSource = mihonv1.BrowserAddressSource_BROWSER_ADDRESS_SOURCE_NONE
	}
	if f.noSetting {
		return &mihonv1.Browser{Configured: b.Configured}
	}
	return b
}

func (f *fakeBrowser) GetBrowser(context.Context, *connect.Request[mihonv1.GetBrowserRequest]) (*connect.Response[mihonv1.GetBrowserResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	if f.absent {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("unknown method"))
	}
	return connect.NewResponse(&mihonv1.GetBrowserResponse{Browser: f.shown()}), nil
}

func (f *fakeBrowser) SetBrowser(_ context.Context, r *connect.Request[mihonv1.SetBrowserRequest]) (*connect.Response[mihonv1.SetBrowserResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.absent || f.noSetting || f.setUnimplemented {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("unknown method"))
	}
	f.sets++
	if r.Msg.GetSetting() == nil {
		f.stored = nil
	} else {
		address := r.Msg.GetSetting().GetUrl()
		// Like mihon-source, without quoting the address.
		u, err := url.Parse(address)
		if address != "" && (err != nil || u.Host == "" || strings.ContainsAny(address, "@?#")) {
			refusal := "the browser address must not contain credentials or a query"
			if f.quoteRefusal {
				refusal = fmt.Sprintf("the browser address %q must not contain credentials or a query", address)
			}
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(refusal))
		}
		f.stored = &address
	}
	return connect.NewResponse(&mihonv1.SetBrowserResponse{Browser: f.shown()}), nil
}

// configure sets webview_url and waits for the reconcile that follows.
func configure(t *testing.T, up *upstream, p *mihon.Plugin, webViewURL string) {
	t.Helper()
	st, err := structpb.NewStruct(map[string]any{"mihon_source_url": up.url, "api_key": "", "webview_url": webViewURL})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	at := time.Now()
	if _, err := p.SetConfig(ctx, &sourcev1.SetConfigRequest{Values: st}); err != nil {
		t.Fatal(err)
	}
	if err := p.Synced(ctx, at); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserAddressFromTheConfiguration(t *testing.T) {
	up := newUpstream(t, plugintest.New())
	up.browser.env = "http://env.example:9222/token-in-path"
	p := newPlugin(t, up, nil, false)

	// want is what mihon-source should have stored (nil: nothing) after
	// webview_url, and sets how often SetBrowser was called so far.
	check := func(webViewURL string, want *string, sets int) {
		t.Helper()
		configure(t, up, p, webViewURL)
		stored, _, got := up.browser.state()
		if (stored == nil) != (want == nil) || stored != nil && *stored != *want || got != sets || p.StoreProblem() != "" {
			t.Fatalf("%q: stored %v after %d sets, problem %q", webViewURL, stored, got, p.StoreProblem())
		}
	}
	address := func(s string) *string { return &s }

	// Empty doesn't even look.
	check("", nil, 0)
	if _, gets, _ := up.browser.state(); gets != 0 {
		t.Fatalf("empty: %d reads", gets)
	}
	// Nothing stored: already mihon-source's own.
	check("default", nil, 0)
	// The environment's address is shown shortened, so it is stored to know it's right.
	check("http://env.example:9222/token-in-path", address("http://env.example:9222/token-in-path"), 1)
	check("http://env.example:9222/token-in-path", address("http://env.example:9222/token-in-path"), 1)
	check("off", address(""), 2)
	check("off", address(""), 2)
	// Written differently by mihon-source.
	const written = "HTTP://Browser.Example:80/"
	check(written, address(written), 3)
	check(written, address(written), 3)
	// Differently in a way only the answer to SetBrowser tells.
	const dotted = "ws://browser.example:9222/a/../devtools"
	check(dotted, address(dotted), 4)
	check(dotted, address(dotted), 4)
	check("default", nil, 5)
	check("default", nil, 5)

	// Set by hand: left alone while the key is empty, replaced when it isn't.
	up.browser.byHand(address("http://hand.example:9222"))
	check("", address("http://hand.example:9222"), 5)
	check("http://browser.example:9222", address("http://browser.example:9222"), 6)
	up.browser.byHand(address("http://hand.example:9222"))
	check("http://browser.example:9222", address("http://browser.example:9222"), 7)
	up.browser.byHand(address(""))
	check("http://browser.example:9222", address("http://browser.example:9222"), 8)
	up.browser.byHand(address("http://hand.example:9222"))
	check("off", address(""), 9)

	// A restarted plugin finds an address it set before in place.
	check("http://browser.example:9222", address("http://browser.example:9222"), 10)
	again := newPlugin(t, up, map[string]any{"webview_url": "http://browser.example:9222/"}, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := again.Synced(ctx, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, _, sets := up.browser.state(); sets != 10 {
		t.Fatalf("restart: %d sets", sets)
	}
}

// lockedBuffer collects a plugin's logs, written from several goroutines.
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

func TestBrowserAddressProblemsAndSecrets(t *testing.T) {
	up := newUpstream(t, plugintest.New())
	logs := &lockedBuffer{}
	p, err := mihon.New(context.Background(), mihon.Options{
		Initial: map[string]any{"mihon_source_url": up.url, "api_key": key},
		Log:     slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	for _, address := range []string{
		"http://user:s3cret@browser.example:9222",
		"http://browser.example:9222?token=s3cret",
		"ws://browser.example:9222/devtools#s3cret",
		"browser.example:9222/s3cret",
		"user:s3cret@browser.example",
	} {
		configure(t, up, p, address)
		const refused = "browser: mihon-source refused webview_url: "
		if got := p.StoreProblem(); !strings.HasPrefix(got, refused) || strings.Contains(got, "s3cret") {
			t.Errorf("%s: problem %q", address, got)
		}
		h, err := p.Health(context.Background(), &sourcev1.HealthRequest{})
		if err != nil || h.GetStatus() != sourcev1.HealthStatus_HEALTH_STATUS_DEGRADED || !strings.Contains(h.GetMessage(), refused) {
			t.Errorf("%s: health %v, %v", address, h, err)
		}
	}
	configure(t, up, p, "http://browser.example:9222/s3cret")
	if p.StoreProblem() != "" {
		t.Fatal(p.StoreProblem())
	}
	if got := logs.String(); strings.Contains(got, "s3cret") || !strings.Contains(got, "webview_url=http://browser.example:9222/…") {
		t.Errorf("logs:\n%s", got)
	}

	// Only a mistyped word is refused by the schema, which quotes it.
	for _, bad := range []string{"of", "Default", "none"} {
		st, _ := structpb.NewStruct(map[string]any{"mihon_source_url": up.url, "webview_url": bad})
		if _, err := p.SetConfig(context.Background(), &sourcev1.SetConfigRequest{Values: st}); plugin.ErrorCode(err) != plugin.CodeInvalidArgument {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestBrowserAddressWithAnOlderMihonSource(t *testing.T) {
	for name, older := range map[string]func(*fakeBrowser){
		"without SetBrowser": func(f *fakeBrowser) { f.noSetting = true },
		"without GetBrowser": func(f *fakeBrowser) { f.absent = true },
	} {
		t.Run(name, func(t *testing.T) {
			up := newUpstream(t, plugintest.New())
			older(up.browser)
			p := newPlugin(t, up, nil, false)
			for _, webViewURL := range []string{"off", "default", "http://browser.example:9222"} {
				configure(t, up, p, webViewURL)
				if got := p.StoreProblem(); got != "browser: this mihon-source can't take an address; update it, or leave webview_url empty" {
					t.Errorf("%s: %q", webViewURL, got)
				}
			}
			configure(t, up, p, "")
			if got := p.StoreProblem(); got != "" {
				t.Errorf("empty: %q", got)
			}
		})
	}
}

// TestBrowserRefusalDoesNotShowTheAddress: a mihon-source that quotes the
// address it refuses must not get it into the problem or into Health.
func TestBrowserRefusalDoesNotShowTheAddress(t *testing.T) {
	up := newUpstream(t, plugintest.New())
	up.browser.quoteRefusal = true
	p := newPlugin(t, up, nil, false)
	for _, address := range []string{
		"http://user:s3cret@browser.example:9222",
		"http://browser.example:9222/s3cret?token=s3cret",
	} {
		configure(t, up, p, address)
		if got := p.StoreProblem(); !strings.HasPrefix(got, "browser: mihon-source refused webview_url: ") || strings.Contains(got, "s3cret") {
			t.Errorf("%s: problem %q", address, got)
		}
		h, err := p.Health(context.Background(), &sourcev1.HealthRequest{})
		if err != nil || strings.Contains(h.GetMessage(), "s3cret") {
			t.Errorf("%s: health %v, %v", address, h, err)
		}
	}
}

// TestBrowserAddressFromTheEnvironmentIsStored: the environment's address is
// shown without its path, so it can't be taken as set: it is stored anyway.
func TestBrowserAddressFromTheEnvironmentIsStored(t *testing.T) {
	up := newUpstream(t, plugintest.New())
	up.browser.env = "http://env.example:9222"
	p := newPlugin(t, up, nil, false)
	configure(t, up, p, "http://env.example:9222")
	if stored, _, sets := up.browser.state(); sets != 1 || stored == nil || *stored != "http://env.example:9222" || p.StoreProblem() != "" {
		t.Fatalf("stored %v after %d sets, problem %q", stored, sets, p.StoreProblem())
	}
}

// TestBrowserAddressDefaultHTTPSPort: https://host:443 is written as
// https://host, so a mihon-source already showing that is left alone.
func TestBrowserAddressDefaultHTTPSPort(t *testing.T) {
	up := newUpstream(t, plugintest.New())
	stored := "https://browser.example"
	up.browser.byHand(&stored)
	p := newPlugin(t, up, nil, false)
	configure(t, up, p, "https://browser.example:443")
	if got, _, sets := up.browser.state(); sets != 0 || got == nil || *got != stored || p.StoreProblem() != "" {
		t.Fatalf("stored %v after %d sets, problem %q", got, sets, p.StoreProblem())
	}
}

// TestBrowserMemoryBelongsToOneMihonSource: an address that one mihon-source
// showed back is not taken as shown by another one.
func TestBrowserMemoryBelongsToOneMihonSource(t *testing.T) {
	const webViewURL = "ws://browser.example:9222/a/../devtools" // shown as ws://browser.example:9222/devtools
	first := newUpstream(t, plugintest.New())
	p := newPlugin(t, first, nil, false)
	configure(t, first, p, webViewURL)
	if _, _, sets := first.browser.state(); sets != 1 {
		t.Fatalf("first: %d sets", sets)
	}

	// The second mihon-source shows the same address, but was never given webview_url.
	second := newUpstream(t, plugintest.New())
	shown := "ws://browser.example:9222/devtools"
	second.browser.byHand(&shown)
	configure(t, second, p, webViewURL)
	if stored, _, sets := second.browser.state(); sets != 1 || stored == nil || *stored != webViewURL || p.StoreProblem() != "" {
		t.Fatalf("second: stored %v after %d sets, problem %q", stored, sets, p.StoreProblem())
	}
}

// TestBrowserAddressSetIsUnimplemented: a mihon-source that reports its browser
// setting but can't set it is too old for webview_url.
func TestBrowserAddressSetIsUnimplemented(t *testing.T) {
	up := newUpstream(t, plugintest.New())
	up.browser.setUnimplemented = true
	p := newPlugin(t, up, nil, false)
	for _, webViewURL := range []string{"off", "http://browser.example:9222"} {
		configure(t, up, p, webViewURL)
		if got := p.StoreProblem(); got != "browser: this mihon-source can't take an address; update it, or leave webview_url empty" {
			t.Errorf("%s: %q", webViewURL, got)
		}
	}
}
