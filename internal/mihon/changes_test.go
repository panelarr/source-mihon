// SPDX-License-Identifier: GPL-3.0-or-later

package mihon_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sourcev1 "github.com/panelarr/source-api/gen/panelarr/source/v1"
	"github.com/panelarr/source-api/gen/panelarr/source/v1/sourcev1connect"
	"github.com/panelarr/source-api/sdk/plugin"
	"github.com/panelarr/source-api/sdk/plugintest"

	mihonv1 "github.com/panelarr/source-mihon/gen/panelarr/mihon/v1"
	"github.com/panelarr/source-mihon/gen/panelarr/mihon/v1/mihonv1connect"
	"github.com/panelarr/source-mihon/internal/mihon"
)

// faults makes the fake mihon-source misbehave for one call, after it has
// received the whole request.
type faults struct {
	mu    sync.Mutex
	path  string
	mode  string // "drop", "cut" or "slow"
	delay time.Duration
	seen  atomic.Int32
}

func (f *faults) set(path, mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.path, f.mode, f.delay = path, mode, time.Second
	f.seen.Store(0)
}

func (f *faults) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		path, mode, delay := f.path, f.mode, f.delay
		f.mu.Unlock()
		if r.URL.Path != path {
			next.ServeHTTP(w, r)
			return
		}
		f.seen.Add(1)
		switch mode {
		case "slow":
			time.Sleep(delay)
			next.ServeHTTP(w, r)
			return
		case "cut":
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/grpc")
			_, _ = w.Write([]byte{0, 0})
			_ = http.NewResponseController(w).Flush()
		default:
			_, _ = io.Copy(io.Discard, r.Body)
		}
		panic(http.ErrAbortHandler) // closes the connection
	})
}

// changingCall is one call that changes something in mihon-source.
type changingCall struct {
	name, path string
	// run makes the call and returns what the user is told about its failure.
	run func(*testing.T, *upstream, *mihon.Plugin) string
	// config is the plugin configuration it needs.
	config map[string]any
}

func told(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// synced runs plugin.sync again, after undo has given it something to do.
func synced(undo func(*upstream)) func(*testing.T, *upstream, *mihon.Plugin) string {
	return func(t *testing.T, up *upstream, p *mihon.Plugin) string {
		t.Helper()
		undo(up)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		started := time.Now()
		if _, err := p.RunJob(ctx, &sourcev1.RunJobRequest{JobId: "plugin.sync"}); err != nil {
			t.Fatal(err)
		}
		if err := p.Synced(ctx, started); err != nil {
			t.Fatal(err)
		}
		return p.StoreProblem()
	}
}

func changingCalls() []changingCall {
	ctx := context.Background()
	return []changingCall{
		{name: "source settings", path: sourcev1connect.SourcePluginServiceSetSettingsProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.SetSettings(ctx, &sourcev1.SetSettingsRequest{SourceId: "1001"})
			return told(err)
		}},
		{name: "network profile", path: sourcev1connect.SourcePluginServiceSetNetworkProfileProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.SetNetworkProfile(ctx, &sourcev1.SetNetworkProfileRequest{SourceId: "1001"})
			return told(err)
		}},
		{name: "install", path: mihonv1connect.MihonStoresServiceInstallFromStoreProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.InstallPackage(ctx, &sourcev1.InstallPackageRequest{PackageId: "multi.comics"})
			return told(err)
		}},
		{name: "update", path: mihonv1connect.MihonStoresServiceInstallFromStoreProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.UpdatePackage(ctx, &sourcev1.UpdatePackageRequest{PackageId: "example.comics"})
			return told(err)
		}},
		{name: "uninstall", path: mihonv1connect.MihonAdminServiceUninstallExtensionProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.UninstallPackage(ctx, &sourcev1.UninstallPackageRequest{PackageId: "example.comics"})
			return told(err)
		}},
		{name: "extension languages", path: mihonv1connect.MihonAdminServiceSetExtensionLanguagesProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.SetPackageSettings(ctx, &sourcev1.SetPackageSettingsRequest{PackageId: "example.comics"})
			return told(err)
		}},
		{name: "reload", path: mihonv1connect.MihonAdminServiceReloadExtensionProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.ReloadPackage(ctx, &sourcev1.ReloadPackageRequest{PackageId: "example.comics"})
			return told(err)
		}},
		{name: "refresh store", path: mihonv1connect.MihonStoresServiceRefreshStoreProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.RefreshOrigin(ctx, &sourcev1.RefreshOriginRequest{OriginId: "s0"})
			return told(err)
		}},
		{name: "source health check", path: mihonv1connect.MihonAdminServiceSetHealthCheckProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.SetSourceHealthCheck(ctx, &sourcev1.SetSourceHealthCheckRequest{SourceId: "1001"})
			return told(err)
		}},
		{name: "run job", path: mihonv1connect.MihonJobsServiceRunJobProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.RunJob(ctx, &sourcev1.RunJobRequest{JobId: "store-refresh"})
			return told(err)
		}},
		{name: "cancel job run", path: mihonv1connect.MihonJobsServiceCancelJobRunProcedure, run: func(_ *testing.T, _ *upstream, p *mihon.Plugin) string {
			_, err := p.CancelJobRun(ctx, &sourcev1.CancelJobRunRequest{RunId: "r1"})
			return told(err)
		}},
		{
			name: "add store", path: mihonv1connect.MihonStoresServiceAddStoreProcedure,
			config: map[string]any{"stores": []any{map[string]any{"url": "https://other.example/repo.json"}}},
			run: synced(func(up *upstream) {
				up.stores.mu.Lock()
				defer up.stores.mu.Unlock()
				up.stores.stores = up.stores.stores[:1]
			}),
		},
		{
			name: "configured extension", path: mihonv1connect.MihonStoresServiceInstallFromStoreProcedure,
			config: map[string]any{"extensions": []any{"multi.comics"}},
			run: synced(func(up *upstream) {
				up.stores.mu.Lock()
				defer up.stores.mu.Unlock()
				for _, e := range up.stores.available {
					if e.GetPkgName() == "multi.comics" {
						e.Installed = false
					}
				}
			}),
		},
		{
			name: "browser address", path: mihonv1connect.MihonIntegrationsServiceSetBrowserProcedure,
			config: map[string]any{"webview_url": "off"},
			run:    synced(func(up *upstream) { up.browser.byHand(nil) }),
		},
		{
			name: "health-check schedule", path: mihonv1connect.MihonAdminServiceSetHealthCheckScheduleProcedure,
			config: map[string]any{"health_checks": map[string]any{"interval": "1d"}},
			run: synced(func(up *upstream) {
				up.admin.mu.Lock()
				defer up.admin.mu.Unlock()
				up.admin.schedule = &mihonv1.HealthCheckSchedule{Source: "ENV"}
			}),
		},
	}
}

// ready is a plugin that has finished its first reconcile, with offers to
// install from.
func ready(t *testing.T, config map[string]any) (*upstream, *mihon.Plugin) {
	t.Helper()
	up := newUpstream(t, plugintest.New())
	withOffers(up)
	started := time.Now()
	p := newPlugin(t, up, config, false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Synced(ctx, started); err != nil {
		t.Fatal(err)
	}
	if problem := p.StoreProblem(); problem != "" {
		t.Fatal(problem)
	}
	return up, p
}

func TestChangingCallsAreSentOnceWhenTheConnectionDrops(t *testing.T) {
	mihon.FastRetries(t)
	for _, c := range changingCalls() {
		for _, mode := range []string{"drop", "cut"} {
			t.Run(c.name+"/"+mode, func(t *testing.T) {
				up, p := ready(t, c.config)
				up.faults.set(c.path, mode)
				got := c.run(t, up, p)
				if n := up.faults.seen.Load(); n != 1 {
					t.Errorf("sent %d times", n)
				}
				if !strings.Contains(got, "whether the change was made is unknown") || strings.Contains(got, "can't be reached") {
					t.Errorf("told: %q", got)
				}
			})
		}
	}
}

func TestChangingCallsAreRetriedWhenDiallingFails(t *testing.T) {
	mihon.FastRetries(t)
	for _, c := range changingCalls() {
		t.Run(c.name, func(t *testing.T) {
			up, p := ready(t, c.config)
			var attempts atomic.Int32
			p.FailDials(c.path, &attempts)
			got := c.run(t, up, p)
			if n := attempts.Load(); n != 3 {
				t.Errorf("tried %d times", n)
			}
			if !strings.Contains(got, "can't be reached") || strings.Contains(got, "unknown") {
				t.Errorf("told: %q", got)
			}
		})
	}
}

func TestReadsAreRetriedWhenTheConnectionDrops(t *testing.T) {
	mihon.FastRetries(t)
	ctx := context.Background()
	for path, read := range map[string]func(*mihon.Plugin) error{
		sourcev1connect.SourcePluginServicePopularProcedure: func(p *mihon.Plugin) error {
			_, err := p.Popular(ctx, &sourcev1.PopularRequest{SourceId: "1001", Page: 1})
			return err
		},
		mihonv1connect.MihonStoresServiceListStoresProcedure: func(p *mihon.Plugin) error {
			_, err := p.ListOrigins(ctx, &sourcev1.ListOriginsRequest{})
			return err
		},
		mihonv1connect.MihonJobsServiceGetJobProcedure: func(p *mihon.Plugin) error {
			_, err := p.GetJob(ctx, &sourcev1.GetJobRequest{JobId: "store-refresh"})
			return err
		},
	} {
		up, p := ready(t, nil)
		up.faults.set(path, "drop")
		err := read(p)
		if n := up.faults.seen.Load(); n != 3 {
			t.Errorf("%s: sent %d times", path, n)
		}
		if plugin.ErrorReason(err) != plugin.ReasonSourceDown || !strings.Contains(err.Error(), "can't be reached") {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// Calls that download get the longer time limit; everything else keeps the
// short one.
func TestDownloadsGetLongerToAnswer(t *testing.T) {
	downloads := map[string]bool{"install": true, "update": true, "refresh store": true, "add store": true, "configured extension": true}
	for _, c := range changingCalls() {
		t.Run(c.name, func(t *testing.T) {
			up, p := ready(t, c.config)
			p.SetTimeLimits(250*time.Millisecond, 10*time.Second)
			up.faults.set(c.path, "slow")
			got := c.run(t, up, p)
			if n := up.faults.seen.Load(); n != 1 {
				t.Errorf("sent %d times", n)
			}
			timedOut := strings.Contains(got, "didn't answer in time, so whether the change was made is unknown")
			if downloads[c.name] && got != "" || !downloads[c.name] && !timedOut {
				t.Errorf("told: %q", got)
			}
		})
	}
	t.Run("source call", func(t *testing.T) {
		up, p := ready(t, nil)
		p.SetTimeLimits(250*time.Millisecond, 10*time.Second)
		up.faults.set(sourcev1connect.SourcePluginServicePopularProcedure, "slow")
		_, err := p.Popular(context.Background(), &sourcev1.PopularRequest{SourceId: "1001", Page: 1})
		if err == nil || !strings.Contains(err.Error(), "didn't answer in time") || strings.Contains(err.Error(), "unknown") {
			t.Errorf("told: %v", err)
		}
	})
}
