// SPDX-License-Identifier: GPL-3.0-or-later

package mihon_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	sourcev1 "github.com/panelarr/source-api/gen/panelarr/source/v1"
	"github.com/panelarr/source-api/sdk/plugin"
	"github.com/panelarr/source-api/sdk/plugintest"
)

// failing answers with an error that has no reason.
type failing struct {
	*plugintest.Fake
	code  plugin.Code
	calls *atomic.Int32
}

func (f failing) answer() error {
	f.calls.Add(1)
	return plugin.Errorf(f.code, "something broke")
}

func (f failing) Popular(context.Context, *sourcev1.PopularRequest) (*sourcev1.PopularResponse, error) {
	return nil, f.answer()
}

// FetchImage fails after the first part of the image.
func (f failing) FetchImage(_ context.Context, _ *sourcev1.FetchImageRequest, send plugin.ImageSendFunc) error {
	if err := send(&sourcev1.FetchImageResponse{Part: &sourcev1.FetchImageResponse_Metadata{Metadata: &sourcev1.ImageMetadata{ContentType: "image/png"}}}); err != nil {
		return err
	}
	return f.answer()
}

func (f failing) Health(context.Context, *sourcev1.HealthRequest) (*sourcev1.HealthResponse, error) {
	return nil, f.answer()
}

func TestAnsweredErrorsAreNotUnreachable(t *testing.T) {
	ctx := context.Background()
	for _, code := range []plugin.Code{plugin.CodeUnavailable, connect.CodeUnknown} {
		t.Run(code.String(), func(t *testing.T) {
			f := failing{Fake: plugintest.New(), code: code, calls: &atomic.Int32{}}
			up := newUpstream(t, f)
			p := newPlugin(t, up, nil, false)
			check := func(call string, err error) {
				t.Helper()
				var pe *plugin.Error
				if !errors.As(err, &pe) || pe.Code != code || pe.Reason != "" || pe.Message != "something broke" {
					t.Errorf("%s: %v", call, err)
				}
				if n := f.calls.Swap(0); n != 1 {
					t.Errorf("%s: %d attempts", call, n)
				}
			}

			_, err := p.Popular(ctx, &sourcev1.PopularRequest{SourceId: "1001", Page: 1})
			check("Popular", err)

			err = p.FetchImage(ctx, &sourcev1.FetchImageRequest{SourceId: "1001", Ref: "page:/x/1"},
				func(*sourcev1.FetchImageResponse) error { return nil })
			check("FetchImage, mid-stream", err)

			h, _ := p.Health(ctx, &sourcev1.HealthRequest{})
			if h.GetStatus() != sourcev1.HealthStatus_HEALTH_STATUS_NOT_SERVING || strings.Contains(h.GetMessage(), "can't be reached") ||
				!strings.Contains(h.GetMessage(), "something broke") {
				t.Errorf("health: %v", h)
			}
		})
	}
}
