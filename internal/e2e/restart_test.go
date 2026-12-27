// SPDX-License-Identifier: GPL-3.0-or-later

package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	sourcev1 "github.com/panelarr/source-api/gen/panelarr/source/v1"
	"github.com/panelarr/source-api/sdk/client"
	"github.com/panelarr/source-api/sdk/plugin"
)

const pluginKey = "plugin-key"

// runSourceMihon runs the built plugin on addr, in front of the mihon-source
// at mihonURL, until stop is called or the test ends. It is a process of its
// own because a plugin's instance ID lasts as long as its process.
func runSourceMihon(t *testing.T, bin, addr, mihonURL string) (stop func()) {
	t.Helper()
	cmd := exec.Command(bin, "--listen", addr)
	cmd.Env = append(os.Environ(), "PLUGIN_API_KEY="+pluginKey, "MIHON_SOURCE_URL="+mihonURL, "MIHON_SOURCE_API_KEY="+adminToken)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	t.Cleanup(stop)
	deadline := time.Now().Add(30 * time.Second)
	for {
		res, err := http.Get("http://" + addr + "/healthz") //nolint:noctx // test
		if err == nil {
			_ = res.Body.Close()
			return stop
		}
		if time.Now().After(deadline) {
			t.Fatalf("source-mihon didn't start: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestEndToEndRestarts restarts source-mihon and then mihon-source. Each time
// calls naming the instance from before are refused, and once the host has
// asked Health and pushed the source's profile again, its requests go through
// the profile's proxy.
func TestEndToEndRestarts(t *testing.T) {
	bin, jar := os.Getenv("SOURCE_MIHON_E2E_MIHON_SOURCE"), os.Getenv("SOURCE_MIHON_E2E_EXTENSION")
	if bin == "" || jar == "" {
		t.Skip("run with make e2e (needs a mihon-source build and its test extension)")
	}
	plugBin := filepath.Join(t.TempDir(), "source-mihon")
	if out, err := exec.Command("go", "build", "-o", plugBin, "../../cmd/source-mihon").CombinedOutput(); err != nil { //nolint:gosec // test
		t.Fatalf("build: %v\n%s", err, out)
	}
	base := site()
	defer base.Close()
	var requests atomic.Int32
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		base.Config.Handler.ServeHTTP(w, r)
	}))
	defer web.Close()
	dataDir, port := filepath.Join(t.TempDir(), "data"), freePort(t)
	mihonURL, stopMihon := runMihonSource(t, bin, web.URL, dataDir, port)
	install(t, mihonURL, jar)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	addr := "127.0.0.1:" + strconv.Itoa(freePort(t))
	stopPlugin := runSourceMihon(t, plugBin, addr, mihonURL)
	c := client.Remote("http://"+addr, client.RemoteOptions{APIKey: pluginKey})
	instance := func() string {
		t.Helper()
		h, err := c.Health(ctx)
		if err != nil || h.GetInstanceId() == "" || h.GetStatus() != sourcev1.HealthStatus_HEALTH_STATUS_SERVING {
			t.Fatalf("health: %v %v", h, err)
		}
		return h.GetInstanceId()
	}
	list, err := c.ListSources(ctx, &sourcev1.ListSourcesRequest{Lang: "en"})
	if err != nil || len(list.GetSources()) != 1 {
		t.Fatalf("sources: %v %v", list, err)
	}
	source := list.GetSources()[0].GetId()

	proxy := newProxy(t)
	profile := &sourcev1.NetworkProfile{Name: "via-proxy", Proxy: &sourcev1.Proxy{Url: proxy.srv.URL}}
	push := func(ctx context.Context) error { return c.SetNetworkProfile(ctx, source, profile) }
	// A new page each time, so mihon-source can't answer from its cache.
	var page uint32
	popular := func(ctx context.Context) error {
		page++
		_, err := c.Popular(ctx, &sourcev1.PopularRequest{SourceId: source, Page: page})
		return err
	}
	// The icon route is plain HTTP, outside the gRPC calls.
	icon := func(id string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/sources/"+url.PathEscape(source)+"/icon", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+pluginKey)
		req.Header.Set(plugin.ExpectInstanceHeader, id)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	allProxied := func(when string) {
		t.Helper()
		if got, want := proxy.seen.Load(), requests.Load(); got != want {
			t.Fatalf("%s: the proxy carried %d of %d requests", when, got, want)
		}
	}
	// works sets the instance up and makes one request to the source.
	works := func(id, when string) {
		t.Helper()
		ictx := client.ExpectInstance(ctx, id)
		if err := push(ictx); err != nil {
			t.Fatalf("%s: push: %v", when, err)
		}
		before := requests.Load()
		if err := popular(ictx); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if requests.Load() == before {
			t.Fatalf("%s: the call didn't reach the site", when)
		}
		allProxied(when)
		if code := icon(id); code == http.StatusPreconditionFailed {
			t.Fatalf("%s: icon naming the current instance: %d", when, code)
		}
	}
	refused := func(old, when string) {
		t.Helper()
		ictx := client.ExpectInstance(ctx, old)
		before := requests.Load()
		if err := popular(ictx); !plugin.IsInstanceChanged(err) {
			t.Fatalf("%s: call naming the old instance: %v", when, err)
		}
		if err := push(ictx); !plugin.IsInstanceChanged(err) {
			t.Fatalf("%s: push naming the old instance: %v", when, err)
		}
		if code := icon(old); code != http.StatusPreconditionFailed {
			t.Fatalf("%s: icon naming the old instance: %d", when, code)
		}
		if requests.Load() != before {
			t.Fatalf("%s: refused calls reached the site", when)
		}
	}
	// stillProxied checks that the profile is in force even before the push.
	stillProxied := func(id, when string) {
		t.Helper()
		if err := popular(client.ExpectInstance(ctx, id)); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		allProxied(when)
	}

	first := instance()
	works(first, "before any restart")

	stopPlugin()
	runSourceMihon(t, plugBin, addr, mihonURL)
	// Refused already before the new process has been asked for its Health.
	refused(first, "after source-mihon's restart, before Health")
	second := instance()
	if second == first {
		t.Fatalf("the instance ID stayed %q across source-mihon's restart", first)
	}
	refused(first, "after source-mihon's restart")
	stillProxied(second, "after source-mihon's restart")
	works(second, "after source-mihon's restart and a new push")

	stopMihon()
	runMihonSource(t, bin, web.URL, dataDir, port)
	// source-mihon learns of mihon-source's restart from Health.
	third := instance()
	if third == second {
		t.Fatalf("the instance ID stayed %q across mihon-source's restart", second)
	}
	refused(second, "after mihon-source's restart")
	stillProxied(third, "after mihon-source's restart")
	works(third, "after mihon-source's restart and a new push")
	t.Logf("requests to the site %d, all proxied; instance %s → %s → %s", requests.Load(), first, second, third)
}
