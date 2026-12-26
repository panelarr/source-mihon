// SPDX-License-Identifier: GPL-3.0-or-later

package mihon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/panelarr/source-api/sdk/client"
	"github.com/panelarr/source-api/sdk/plugin"

	"github.com/panelarr/source-mihon/gen/panelarr/mihon/v1/mihonv1connect"
)

// headerTimeout is how long to wait for mihon-source to start answering. It
// gives up on a call itself after 2 minutes and says why, so this is a little
// longer: its answer should arrive before we stop listening.
const headerTimeout = 150 * time.Second

// upstream is one mihon-source: its source API, its store and extension
// admin APIs, and plain HTTP for icons. All calls speak gRPC with the API
// key, so any mihon-source version with the same protos works.
type upstream struct {
	url        string
	key        string
	http       *http.Client
	source     client.Client
	stores     mihonv1connect.MihonStoresServiceClient
	extensions mihonv1connect.MihonAdminServiceClient
	jobs       mihonv1connect.MihonJobsServiceClient
}

func newUpstream(s Settings) *upstream {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
	tr.Protocols.SetHTTP2(true)
	tr.Protocols.SetUnencryptedHTTP2(true)
	tr.ResponseHeaderTimeout = headerTimeout
	hc := &http.Client{Transport: tr}
	opts := []connect.ClientOption{
		connect.WithGRPC(),
		connect.WithReadMaxBytes(plugin.MaxMessageSize),
		connect.WithSendMaxBytes(plugin.MaxMessageSize),
	}
	if s.APIKey != "" {
		opts = append(opts, connect.WithInterceptors(bearer(s.APIKey)))
	}
	return &upstream{
		url:        s.URL,
		key:        s.APIKey,
		http:       hc,
		source:     client.Remote(s.URL, client.RemoteOptions{APIKey: s.APIKey, HTTPClient: hc}),
		stores:     mihonv1connect.NewMihonStoresServiceClient(hc, s.URL, opts...),
		extensions: mihonv1connect.NewMihonAdminServiceClient(hc, s.URL, opts...),
		jobs:       mihonv1connect.NewMihonJobsServiceClient(hc, s.URL, opts...),
	}
}

func (u *upstream) close() {
	_ = u.source.Close()
	u.http.CloseIdleConnections()
}

// bearer sends the API key on every call.
type bearer string

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", "Bearer "+string(b))
		return next(ctx, req)
	}
}

func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		conn.RequestHeader().Set("Authorization", "Bearer "+string(b))
		return conn
	}
}

func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// retries is how often a call is retried when mihon-source can't be reached.
var retryDelays = []time.Duration{200 * time.Millisecond, 800 * time.Millisecond}

// isAnswer reports whether mihon-source answered with err, as opposed to the
// client failing on its own. It was reachable then, so the failure is about the
// request (e.g. a store it couldn't fetch), not about mihon-source. It holds for
// the admin clients' Connect errors and for the source client's *plugin.Error,
// which keeps the Connect error as its cause.
func isAnswer(err error) bool { return connect.IsWireError(err) }

// dialFailed reports whether no connection to mihon-source could be made
// (refused, DNS, dial timeout), so the request was never sent and any call can
// be repeated.
func dialFailed(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// headerTimedOut reports whether the request was sent and nothing came back
// within headerTimeout. net/http has no exported value for this, and only its
// HTTP/1 error matches context.DeadlineExceeded; the message is common to both.
func headerTimedOut(err error) bool {
	return err != nil && !isAnswer(err) && strings.Contains(err.Error(), "timeout awaiting response headers")
}

// unreachable reports whether err means mihon-source itself couldn't be
// reached (as opposed to a source failing behind it, which carries a reason,
// or anything mihon-source answered).
func unreachable(err error) bool {
	if isAnswer(err) {
		return false
	}
	code := plugin.ErrorCode(err)
	return (code == plugin.CodeUnavailable || code == connect.CodeUnknown) && plugin.ErrorReason(err) == ""
}

// mapError explains failures that are about mihon-source rather than a
// source: unreachable, or a key it doesn't accept. Errors of sources pass
// through with their code, reason and retry hint.
func (u *upstream) mapError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	switch {
	case unreachable(err):
		return plugin.ErrSourceDown("mihon-source at %s can't be reached: %v", u.url, err)
	case plugin.ErrorCode(err) == plugin.CodeUnauthenticated && plugin.ErrorReason(err) == "":
		return plugin.Errorf(plugin.CodeFailedPrecondition, "mihon-source rejected the API key; check the plugin's api_key")
	case plugin.ErrorCode(err) == plugin.CodePermissionDenied && plugin.ErrorReason(err) == "":
		return plugin.Errorf(plugin.CodeFailedPrecondition, "the API key lacks a scope mihon-source needs for this call: %v", err)
	}
	return err
}

// call runs f against mihon-source, retrying while mihon-source can't be
// reached. A call mihon-source didn't answer in time isn't repeated: it may
// still be working on it.
func call[T any](ctx context.Context, u *upstream, f func() (T, error)) (T, error) {
	try := func() (T, error) {
		res, err := f()
		// The HTTP client's own timeouts can look like an expired context. While
		// the caller still has time, they are about mihon-source.
		if ctx.Err() == nil {
			switch {
			case dialFailed(err):
				return res, plugin.Errorf(plugin.CodeUnavailable, "%v", err)
			case headerTimedOut(err):
				return res, plugin.Errorf(connect.CodeDeadlineExceeded, "mihon-source at %s didn't answer in time: %v", u.url, err)
			}
		}
		return res, plugin.FromConnectError(err)
	}
	res, err := try()
	for _, d := range retryDelays {
		if err == nil || !unreachable(err) {
			break
		}
		select {
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		case <-time.After(d):
		}
		res, err = try()
	}
	if err != nil {
		var zero T
		return zero, u.mapError(err)
	}
	return res, nil
}
