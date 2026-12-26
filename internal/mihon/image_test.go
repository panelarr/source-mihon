// SPDX-License-Identifier: GPL-3.0-or-later

package mihon_test

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/panelarr/source-api/gen/panelarr/source/v1"
	"github.com/panelarr/source-api/sdk/plugin"
)

// mihon-source going away partway through a message of an image is a lost
// connection, not a fault in the request. The caller cancelling stays that.
func TestImageCutOff(t *testing.T) {
	first, err := proto.Marshal(&sourcev1.FetchImageResponse{Part: &sourcev1.FetchImageResponse_Metadata{Metadata: &sourcev1.ImageMetadata{ContentType: "image/png"}}})
	if err != nil {
		t.Fatal(err)
	}
	// frame announces size bytes of gRPC message and carries body.
	frame := func(size int, body []byte) []byte {
		return append(binary.BigEndian.AppendUint32([]byte{0}, uint32(size)), body...) //nolint:gosec // tiny test messages
	}
	// The answer either just ends, as when mihon-source shuts down, or the
	// connection is torn down under it.
	var abort atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/FetchImage") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/grpc")
		_, _ = w.Write(frame(len(first), first))
		_, _ = w.Write(frame(100, []byte("half")))
		_ = http.NewResponseController(w).Flush()
		if abort.Load() {
			panic(http.ErrAbortHandler)
		}
	}))
	t.Cleanup(srv.Close)
	p := newPlugin(t, &upstream{url: srv.URL}, nil, false)
	req := &sourcev1.FetchImageRequest{SourceId: "1001", Ref: "page:/x/1"}

	for _, a := range []bool{false, true} {
		abort.Store(a)
		err = p.FetchImage(context.Background(), req, func(*sourcev1.FetchImageResponse) error { return nil })
		if plugin.ErrorCode(err) != plugin.CodeUnavailable || plugin.ErrorReason(err) != plugin.ReasonSourceDown {
			t.Errorf("cut off (aborted: %t): %v", a, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = p.FetchImage(ctx, req, func(*sourcev1.FetchImageResponse) error {
		cancel()
		return nil
	})
	if plugin.ErrorReason(err) == plugin.ReasonSourceDown || err == nil {
		t.Errorf("cancelled: %v", err)
	}
}
