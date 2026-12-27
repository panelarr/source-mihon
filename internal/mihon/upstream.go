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

// How long to wait for mihon-source to start answering. It gives up on a call
// itself and says why, so each limit is a little longer than its own: its
// answer should arrive before we stop listening.
const (
	// headerTimeout is for everything but downloads: mihon-source gives a call
	// to a source 2 minutes.
	headerTimeout = 150 * time.Second
	// downloadTimeout is for the store calls that download (adding and
	// refreshing a store, installing an extension), which mihon-source gives 5
	// minutes.
	downloadTimeout = 330 * time.Second
)

// upstream is one mihon-source: its source API, its store and extension
// admin APIs, and plain HTTP for icons. All calls speak gRPC with the API
// key, so any mihon-source version with the same protos works.
type upstream struct {
	url    string
	key    string
	http   *http.Client
	source client.Client
	stores mihonv1connect.MihonStoresServiceClient
	// downloads is stores with downloadTimeout, for the calls that download.
	downloadHTTP *http.Client
	downloads    mihonv1connect.MihonStoresServiceClient
	extensions   mihonv1connect.MihonAdminServiceClient
	jobs         mihonv1connect.MihonJobsServiceClient
	integrations mihonv1connect.MihonIntegrationsServiceClient
}

func newUpstream(s Settings) *upstream {
	hc := httpClient(headerTimeout)
	dhc := httpClient(downloadTimeout)
	opts := []connect.ClientOption{
		connect.WithGRPC(),
		connect.WithReadMaxBytes(plugin.MaxMessageSize),
		connect.WithSendMaxBytes(plugin.MaxMessageSize),
	}
	if s.APIKey != "" {
		opts = append(opts, connect.WithInterceptors(bearer(s.APIKey)))
	}
	return &upstream{
		url:          s.URL,
		key:          s.APIKey,
		http:         hc,
		source:       client.Remote(s.URL, client.RemoteOptions{APIKey: s.APIKey, HTTPClient: hc}),
		stores:       mihonv1connect.NewMihonStoresServiceClient(hc, s.URL, opts...),
		downloadHTTP: dhc,
		downloads:    mihonv1connect.NewMihonStoresServiceClient(dhc, s.URL, opts...),
		extensions:   mihonv1connect.NewMihonAdminServiceClient(hc, s.URL, opts...),
		jobs:         mihonv1connect.NewMihonJobsServiceClient(hc, s.URL, opts...),
		integrations: mihonv1connect.NewMihonIntegrationsServiceClient(hc, s.URL, opts...),
	}
}

// httpClient speaks HTTP/1 and HTTP/2 and waits up to answerWithin for a
// response to start.
func httpClient(answerWithin time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
	tr.Protocols.SetHTTP2(true)
	tr.Protocols.SetUnencryptedHTTP2(true)
	tr.ResponseHeaderTimeout = answerWithin
	return &http.Client{Transport: tr}
}

func (u *upstream) close() {
	_ = u.source.Close()
	u.http.CloseIdleConnections()
	u.downloadHTTP.CloseIdleConnections()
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
// within the client's time limit. net/http has no exported value for this, and
// only its HTTP/1 error matches context.DeadlineExceeded; the message is common
// to both.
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

// Every call to mihon-source goes through read or change. A new call that
// changes something must use change, never read: read repeats a request that
// may already have arrived.
//
// read runs f, which only reads from mihon-source, retrying while
// mihon-source can't be reached. A call mihon-source didn't answer in time
// isn't repeated: it may still be working on it.
func read[T any](ctx context.Context, u *upstream, f func() (T, error)) (T, error) {
	return send(ctx, u, false, f)
}

// change runs f, which changes something in mihon-source. It is repeated only
// when no connection could be made: once a request may have arrived, repeating
// it could do the work twice, or answer "not found" for something the first
// attempt removed. Without an answer, the error says the outcome is unknown.
//
// Below this, net/http may resend a request too, but only one mihon-source
// can't have processed (nothing written on a reused connection, or a stream
// HTTP/2 says was refused).
func change[T any](ctx context.Context, u *upstream, f func() (T, error)) (T, error) {
	return send(ctx, u, true, f)
}

// unanswered reports whether err leaves open what mihon-source did with a
// request: it didn't answer, and the failure isn't one that means the request
// was turned away (a key, or a URL with no such call, rejected over HTTP). A
// cut answer can have almost any code.
func unanswered(err error) bool {
	if err == nil || isAnswer(err) || errors.Is(err, context.Canceled) {
		return false
	}
	switch plugin.ErrorCode(plugin.FromConnectError(err)) {
	case plugin.CodeUnauthenticated, plugin.CodePermissionDenied, plugin.CodeUnimplemented:
		return false
	}
	return true
}

func send[T any](ctx context.Context, u *upstream, changes bool, f func() (T, error)) (T, error) {
	// try makes one attempt and says whether to make another.
	try := func() (T, bool, error) {
		res, err := f()
		// The HTTP client's own timeouts can look like an expired context. While
		// the caller still has time, they are about mihon-source.
		if ctx.Err() == nil {
			switch {
			case dialFailed(err):
				return res, true, plugin.Errorf(plugin.CodeUnavailable, "%v", err)
			case headerTimedOut(err):
				unknown := ""
				if changes {
					unknown = ", so whether the change was made is unknown"
				}
				return res, false, plugin.Errorf(connect.CodeDeadlineExceeded, "mihon-source at %s didn't answer in time%s: %v", u.url, unknown, err)
			case changes && unanswered(err):
				return res, false, plugin.ErrSourceDown("no answer from mihon-source at %s, so whether the change was made is unknown: %v", u.url, err)
			}
		}
		err = plugin.FromConnectError(err)
		return res, !changes && err != nil && unreachable(err), err
	}
	res, again, err := try()
	for _, d := range retryDelays {
		if !again {
			break
		}
		select {
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		case <-time.After(d):
		}
		res, again, err = try()
	}
	if err != nil {
		var zero T
		return zero, u.mapError(err)
	}
	return res, nil
}
