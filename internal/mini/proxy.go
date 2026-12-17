package mini

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"familyhub/internal/actor"
)

// The installed app (internal/app) uses this API too, as /app/api/*: the same
// handlers, with the person signed in by the forward-auth proxy instead of by
// Telegram.
//
// The prefix decides which credential counts, and that is the security
// boundary. Traefik routes /mini past the login and forwards client headers
// untouched there, so an identity header on /mini/api is whatever the caller
// typed and must never be read. Only /app sits behind the proxy that
// overwrites those headers.

type proxyUserKey struct{}

// proxyUser is the person handleProxied signed in, if it did.
func proxyUser(r *http.Request) (launcher, bool) {
	who, ok := r.Context().Value(proxyUserKey{}).(launcher)
	return who, ok
}

// handleProxied serves /app/api/* with the /mini/api/* handlers. A request the
// proxy did not name goes on without an identity and is refused there like any
// other unsigned one (or accepted by the dev fixture).
func (rt *Router) handleProxied(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The proxy's session is a cookie, so unlike /mini/api there is an
		// ambient credential here for another site to ride.
		if !sameOriginWrite(r) {
			rt.log.Warn("app: cross-site write rejected", "path", r.URL.Path,
				"origin", r.Header.Get("Origin"), "sec_fetch_site", r.Header.Get("Sec-Fetch-Site"))
			rt.fail(w, errForbidden)
			return
		}

		ctx := r.Context()
		if name := rt.webUser(r); name != "" && name != actor.Unknown {
			ctx = context.WithValue(ctx, proxyUserKey{}, launcher{Name: name})
		}
		inner := r.Clone(ctx)
		inner.URL.Path = "/mini/api/" + strings.TrimPrefix(r.URL.Path, "/app/api/")
		inner.URL.RawPath = ""
		next.ServeHTTP(w, inner)
	})
}

// sameOriginWrite passes reads, and writes sent by this app's own pages.
// Browsers put Origin on every non-GET fetch, so a write with neither header
// did not come from the app.
func sameOriginWrite(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && u.Host == r.Host
}
