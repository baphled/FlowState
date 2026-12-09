// The browser guard of PLAN-WEB-001 W1h: with no serve token a state-changing route refuses a cross-site request
// before any port, and a served loopback socket refuses a Host that is not a loopback name.

package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// guardRoute is one state-changing route with a body that reaches its port when the request is let through.
type guardRoute struct {
	name, target, body string
}

var guardRoutes = []guardRoute{
	{"create", "/sessions", `{"task":"demo"}`},
	{"run", "/sessions/" + streamID + "/run", `{}`},
	{"close", "/sessions/" + streamID + "/close", ``},
	{"cancel without a body", jobCancelPath, ``},
	{"cancel with a body", jobCancelPath, `{"job_id":"` + jobID + `"}`},
	{"budget", "/sessions/" + streamID + "/budget", `{"pool":120000}`},
	{"message", "/sessions/" + streamID + "/message", `{"from":"01a1f000-0000-4000-8000-000000000002","body":"steer"}`},
	{"jobs", jobPath, `{"command_id":"c1"}`},
	{"swarm validate", "/swarm/validate", `{"path":"demo.swarm"}`},
	{"swarm run", "/swarm/run", `{"parent":"` + streamID + `","path":"demo.swarm","budget":1000}`},
	{"receipt validate", "/receipt/validate", `{"path":"receipt.json"}`},
}

// countingServer is the sample server through New() with every port counted, so a spec can tell a request that
// reached a port from one refused before it.
func countingServer() (*Server, *atomic.Int64) {
	_, f := sampleServer()
	p := f.ports()
	var calls atomic.Int64
	v := reflect.ValueOf(&p).Elem()
	for i := range v.NumField() {
		field := v.Field(i)
		if field.IsNil() || v.Type().Field(i).Name == "ErrCode" {
			continue
		}
		orig := field.Interface()
		origV := reflect.ValueOf(orig)
		field.Set(reflect.MakeFunc(field.Type(), func(args []reflect.Value) []reflect.Value {
			calls.Add(1)
			return origV.Call(args)
		}))
	}
	return New(p), &calls
}

var _ = Describe("Browser guard on the routes", func() {
	DescribeTable("refuses a foreign-site state-changing request with no token and calls no port",
		func(route guardRoute, header, value string) {
			s, calls := countingServer()
			headers := map[string]string{"Content-Type": "application/json", header: value}
			rec := doWith(s, http.MethodPost, route.target, route.body, headers)
			refusedUsage := rec.Code == http.StatusBadRequest && strings.Contains(rec.Body.String(), `"code":"usage"`)
			Expect(refusedUsage && calls.Load() == 0).To(BeTrue())
		},
		guardEntries("cross-site", "Sec-Fetch-Site", "cross-site"),
		guardEntries("same-site", "Sec-Fetch-Site", "same-site"),
		guardEntries("Cross-Site in capitals", "Sec-Fetch-Site", "CROSS-SITE"),
		guardEntries("a foreign Origin", "Origin", "https://evil.example"),
		guardEntries("a loopback lookalike Origin", "Origin", "http://127.0.0.1.evil.example"),
		guardEntries("a userinfo Origin", "Origin", "http://127.0.0.1@evil.example"),
		guardEntries("a loopback Origin over https", "Origin", "https://127.0.0.1:7600"),
		guardEntries("an opaque null Origin", "Origin", "null"),
	)

	DescribeTable("lets a same-origin or header-less request through to the port",
		func(route guardRoute, headers map[string]string) {
			s, calls := countingServer()
			all := map[string]string{"Content-Type": "application/json"}
			for k, v := range headers {
				all[k] = v
			}
			rec := doWith(s, http.MethodPost, route.target, route.body, all)
			Expect(reachedPort(rec.Code, calls)).To(BeTrue())
		},
		passEntries("a same-origin request with a loopback Origin",
			map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:7600"}),
		passEntries("a localhost Origin", map[string]string{"Origin": "http://localhost:7600"}),
		passEntries("an IPv6 loopback Origin", map[string]string{"Origin": "http://[::1]:7600"}),
		passEntries("a request with neither header", nil),
	)

	DescribeTable("does not guard a read or a preflight",
		func(method string) {
			s, _ := countingServer()
			rec := doWith(s, method, "/health", "", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
			Expect(rec.Code).NotTo(Equal(http.StatusBadRequest))
		},
		Entry("GET", http.MethodGet),
		Entry("HEAD", http.MethodHead),
	)

	DescribeTable("installs no guard when a token is set",
		func(route guardRoute) {
			must(os.Setenv(TokenEnv, "s3cret"))
			DeferCleanup(os.Unsetenv, TokenEnv)
			s, calls := countingServer() // New reads the token at construction
			headers := map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site",
				"Origin": "https://evil.example", "Authorization": "Bearer s3cret"}
			rec := doWith(s, http.MethodPost, route.target, route.body, headers)
			Expect(reachedPort(rec.Code, calls)).To(BeTrue())
		},
		routeEntries(),
	)
})

// reachedPort reports an accepted answer with at least one port call behind it.
func reachedPort(code int, calls *atomic.Int64) bool {
	return (code == http.StatusOK || code == http.StatusAccepted) && calls.Load() > 0
}

func guardEntries(label, header, value string) []TableEntry {
	var entries []TableEntry
	for _, route := range guardRoutes {
		entries = append(entries, Entry(route.name+" with "+label, route, header, value))
	}
	return entries
}

func passEntries(label string, headers map[string]string) []TableEntry {
	var entries []TableEntry
	for _, route := range guardRoutes {
		entries = append(entries, Entry(route.name+" with "+label, route, headers))
	}
	return entries
}

func routeEntries() []TableEntry {
	var entries []TableEntry
	for _, route := range guardRoutes {
		entries = append(entries, Entry(route.name, route))
	}
	return entries
}

// serveOn serves a Server built with the current environment on l until the spec ends.
func serveOn(l net.Listener) {
	s, _ := sampleServer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	DeferCleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
}

// servedStatus sends one request to addr with the given Host (the URL's own when empty) and returns its status.
func servedStatus(addr, method, path, host, body string, headers map[string]string) int {
	req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
	must(err)
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	must(err)
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode
}

var _ = Describe("Host guard on a served loopback socket", func() {
	var addr, port string

	listen := func(network, address string) {
		l, err := net.Listen(network, address)
		must(err)
		_, port, err = net.SplitHostPort(l.Addr().String())
		must(err)
		addr = l.Addr().String()
		serveOn(l)
	}

	Context("with no token", func() {
		BeforeEach(func() { listen("tcp", "127.0.0.1:0") })

		DescribeTable("refuses a Host that is not a loopback name",
			func(method, path, body string) {
				Expect(servedStatus(addr, method, path, "evil.example:"+port, body, jsonType)).To(Equal(http.StatusBadRequest))
			},
			Entry("on GET /sessions", http.MethodGet, "/sessions", ""),
			Entry("on POST /sessions", http.MethodPost, "/sessions", `{"task":"demo"}`),
			Entry("on GET /ui/", http.MethodGet, "/ui/", ""),
			Entry("on GET /health", http.MethodGet, "/health", ""),
		)

		DescribeTable("serves a loopback Host as before",
			func(host string) {
				h := strings.Replace(host, "PORT", port, 1)
				got := []int{
					servedStatus(addr, http.MethodGet, "/sessions", h, "", nil),
					servedStatus(addr, http.MethodPost, "/sessions", h, `{"task":"demo"}`, jsonType),
				}
				Expect(got).To(Equal([]int{http.StatusOK, http.StatusOK}))
			},
			Entry("127.0.0.1", "127.0.0.1:PORT"),
			Entry("localhost", "localhost:PORT"),
			Entry("[::1]", "[::1]:PORT"),
			Entry("LOCALHOST in capitals", "LOCALHOST:PORT"),
		)
	})

	// Registered only where [::1] can be bound; the probe runs once at tree construction.
	if probe, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		_ = probe.Close()
		Context("with no token on an IPv6 loopback listener", func() {
			BeforeEach(func() { listen("tcp6", "[::1]:0") })

			It("refuses an evil Host and serves [::1]", func() {
				got := []int{
					servedStatus(addr, http.MethodGet, "/sessions", "evil.example:"+port, "", nil),
					servedStatus(addr, http.MethodGet, "/sessions", "[::1]:"+port, "", nil),
				}
				Expect(got).To(Equal([]int{http.StatusBadRequest, http.StatusOK}))
			})
		})
	}

	Context("with a token set", func() {
		BeforeEach(func() {
			must(os.Setenv(TokenEnv, "s3cret"))
			DeferCleanup(os.Unsetenv, TokenEnv)
			listen("tcp", "127.0.0.1:0")
		})

		It("does not refuse an evil Host on the guard: the bearer check answers 401", func() {
			Expect(servedStatus(addr, http.MethodGet, "/sessions", "evil.example:"+port, "", nil)).To(Equal(http.StatusUnauthorized))
		})

		It("serves an evil Host that carries the bearer", func() {
			Expect(servedStatus(addr, http.MethodGet, "/sessions", "evil.example:"+port, "",
				map[string]string{"Authorization": "Bearer s3cret"})).To(Equal(http.StatusOK))
		})
	})
})

var _ = Describe("hostName", func() {
	DescribeTable("strips the port and the IPv6 brackets",
		func(in, want string) { Expect(hostName(in)).To(Equal(want)) },
		Entry("host and port", "localhost:7600", "localhost"),
		Entry("bare host", "127.0.0.1", "127.0.0.1"),
		Entry("bracketed IPv6 with a port", "[::1]:7600", "::1"),
		Entry("bracketed IPv6 with no port", "[::1]", "::1"),
		Entry("empty", "", ""),
	)
})
