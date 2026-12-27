// SPDX-License-Identifier: GPL-3.0-or-later

package mihon

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	"github.com/panelarr/source-api/sdk/plugin"

	mihonv1 "github.com/panelarr/source-mihon/gen/panelarr/mihon/v1"
)

// browserApplied is the last address given to a mihon-source and how it showed
// it back. mihon-source may write an address differently from how it was
// configured, and this keeps that from looking like a change on every run.
type browserApplied struct{ mihon, want, shown string }

const browserTooOld = "browser: this mihon-source can't take an address; update it, or leave webview_url empty"

// syncBrowser applies webview_url to mihon-source: an address, "off" for no
// browser, or "default" to go back to mihon-source's own. An empty value leaves
// mihon-source alone. It returns a problem, or "".
func (s *storeSync) syncBrowser(ctx context.Context, u *upstream, set *Settings) string {
	want := set.WebViewURL
	if want == "" {
		return ""
	}
	got, err := read(ctx, u, func() (*connect.Response[mihonv1.GetBrowserResponse], error) {
		return u.integrations.GetBrowser(ctx, connect.NewRequest(&mihonv1.GetBrowserRequest{}))
	})
	if plugin.ErrorCode(err) == plugin.CodeUnimplemented {
		return browserTooOld
	}
	if err != nil {
		return fmt.Sprintf("browser: %v", u.mapError(err))
	}
	have := got.Msg.GetBrowser()
	// A mihon-source that doesn't say where its address comes from has no
	// SetBrowser either.
	if have.GetAddressSource() == mihonv1.BrowserAddressSource_BROWSER_ADDRESS_SOURCE_UNSPECIFIED {
		return browserTooOld
	}
	stored := have.GetAddressSource() == mihonv1.BrowserAddressSource_BROWSER_ADDRESS_SOURCE_STORED

	req := &mihonv1.SetBrowserRequest{}
	switch want {
	case "default":
		if !stored {
			return ""
		}
	case "off":
		if stored && !have.GetConfigured() && have.GetUrl() == "" {
			return ""
		}
		req.Setting = &mihonv1.BrowserSetting{}
	default:
		// Only a stored address is shown whole; the environment's loses its path.
		if stored && have.GetUrl() != "" && (have.GetUrl() == canonicalAddress(want) ||
			s.browser == browserApplied{u.url, want, have.GetUrl()}) {
			return ""
		}
		req.Setting = &mihonv1.BrowserSetting{Url: want}
	}
	after, err := change(ctx, u, func() (*connect.Response[mihonv1.SetBrowserResponse], error) {
		return u.integrations.SetBrowser(ctx, connect.NewRequest(req))
	})
	switch {
	case plugin.ErrorCode(err) == plugin.CodeUnimplemented:
		return browserTooOld
	case plugin.ErrorCode(err) == plugin.CodeInvalidArgument:
		return "browser: mihon-source refused webview_url: " + withoutAddress(plugin.FromConnectError(err).Error(), want)
	case err != nil:
		return "browser: " + withoutAddress(u.mapError(err).Error(), want)
	}
	s.browser = browserApplied{u.url, want, after.Msg.GetBrowser().GetUrl()}
	s.p.log.Info("browser address set in mihon-source", "webview_url", shortAddress(want))
	return ""
}

// canonicalAddress writes an address the way mihon-source shows a stored one,
// for the usual differences: the case of the scheme and host, a default port
// and trailing slashes.
func canonicalAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return address
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	switch u.Scheme {
	case "http", "ws":
		u.Host = strings.TrimSuffix(u.Host, ":80")
	case "https", "wss":
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	return strings.TrimRight(u.String(), "/")
}

// shortAddress is an address as it may be logged: its scheme, host and port.
// Anything else in it may be a secret.
func shortAddress(address string) string {
	if address == "off" || address == "default" {
		return address
	}
	u, err := url.Parse(address)
	// After an '@', the host may not be where the parser thinks it is.
	if err != nil || u.Scheme == "" || u.Host == "" || strings.Contains(address, "@") {
		return "(an address)"
	}
	short := u.Scheme + "://" + u.Host
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		short += "/…"
	}
	return short
}

// withoutAddress shortens the address in a message, should it be quoted there.
func withoutAddress(message, address string) string {
	if address == "off" || address == "default" {
		return message
	}
	return strings.ReplaceAll(message, address, shortAddress(address))
}
