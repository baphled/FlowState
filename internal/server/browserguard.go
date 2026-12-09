package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// The browser guard for a serve with no bearer token (PLAN-WEB-001 W1h). A
// page in the operator's browser is then the one client a stranger controls:
// a cross-site form or fetch can drive a state-changing route blind, and a
// DNS-rebound hostname makes a hostile page same-origin with the loopback
// socket. Two checks close both. withCrossSiteGuard refuses state-changing
// requests a browser marks, or labels with an Origin, as foreign; withHostGuard
// refuses any request whose Host is not a loopback name. Neither is installed
// when a token is set: a page cannot attach the bearer to such a request
// without a CORS preflight this server never approves. Requests with neither
// header (the CLI, curl, Node fetch) pass.

// refuseCrossSite reports why r must be refused as a browser's foreign-site
// request: its Sec-Fetch-Site is cross-site or same-site, or it carries an
// Origin that is not http or whose host is not a loopback name (an unparseable or opaque "null"
// Origin included). A request with neither header is not refused.
func refuseCrossSite(r *http.Request) (reason string, refused bool) {
	site := r.Header.Get("Sec-Fetch-Site")
	if strings.EqualFold(site, "cross-site") || strings.EqualFold(site, "same-site") {
		return "cross-site and same-site requests are refused without a bearer token", true
	}
	origins, present := r.Header["Origin"]
	if !present {
		return "", false
	}
	for _, origin := range origins {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" || !isLoopbackName(u.Hostname()) {
			return "a request from a non-loopback origin is refused without a bearer token", true
		}
	}
	return "", false
}

// isLoopbackName reports whether host, without port or brackets, is one of
// the names the console is served under.
func isLoopbackName(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// hostName returns the host of a Host header value with its port and any IPv6
// brackets removed; a value without a port is returned as given.
func hostName(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	return strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
}

// withCrossSiteGuard answers 400 usage, and never calls next, for a request
// whose method is not GET, HEAD or OPTIONS and which refuseCrossSite refuses.
func (s *Server) withCrossSiteGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if reason, refused := refuseCrossSite(r); refused {
				s.writeErrorStatus(w, http.StatusBadRequest, "usage", reason)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// withHostGuard answers 400 usage "host not allowed", for every path and
// method, unless the request's Host is localhost, 127.0.0.1 or [::1]; this
// is what stops a DNS-rebound hostname from reaching the loopback socket.
func (s *Server) withHostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackName(hostName(r.Host)) {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", "host not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackListener reports whether l is bound to a loopback IP address.
func isLoopbackListener(l net.Listener) bool {
	addr, ok := l.Addr().(*net.TCPAddr)
	return ok && addr.IP.IsLoopback()
}
