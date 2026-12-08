package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	gtypes "github.com/onsi/gomega/types"
	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

// httpSchemaFile is the committed contract, read from the package directory
// as server_test.go reads schemas/cli.json.
const httpSchemaFile = "../../schemas/http.json"

// httpSchemaURL names the keyed document as one compiler resource, so each
// key compiles by fragment.
const httpSchemaURL = "schemas/http.json"

// probeID replaces {id} in a row's pattern.
const probeID = "01a1f000-0000-4000-8000-000000000001"

// unauthorizedBody is the withToken answer, pinned by the Serve S1 specs.
const unauthorizedBody = `{"code":"usage","message":"unauthorized"}`

// probeTimeout bounds one probe so a stream that never ends fails the spec
// instead of hanging the suite; the stream route polls on the request context.
const probeTimeout = 5 * time.Second

// probeBodies are the request bodies the probe sends a row that reads one.
var probeBodies = map[string]string{
	"POST /sessions":              `{"provider":"z.ai","model":"glm-5.3","task":"probe"}`,
	"POST /sessions/{id}/run":     `{"max_turns":3}`,
	"POST /sessions/{id}/cancel":  `{"job_id":"probe-job"}`,
	"POST /sessions/{id}/budget":  `{"pool":100}`,
	"POST /sessions/{id}/message": `{"from":"probe","body":"hello"}`,
	"POST /sessions/{id}/jobs":    `{"command_id":"probe.1"}`,
	"POST /swarm/validate":        `{"path":"demo.swarm"}`,
	"POST /swarm/run":             `{"parent":"` + probeID + `","path":"demo.swarm","budget":100}`,
	"POST /receipt/validate":      `{"path":"receipt.json"}`,
}

// readHTTPSchema reads and decodes the committed schemas/http.json.
func readHTTPSchema() map[string]any {
	raw, err := os.ReadFile(httpSchemaFile)
	must(err)
	doc, err := schemaDocument(raw)
	must(err)
	return doc
}

// scratchSchema returns a deep copy of doc for a negative spec to mutate.
func scratchSchema(doc map[string]any) map[string]any {
	raw, err := json.Marshal(doc)
	must(err)
	var out map[string]any
	must(json.Unmarshal(raw, &out))
	return out
}

// enumOf returns the api-error code enum of doc.
func enumOf(doc map[string]any) []any {
	return doc[apiErrorKey].(map[string]any)["properties"].(map[string]any)["code"].(map[string]any)["enum"].([]any)
}

// setEnum replaces the api-error code enum of doc.
func setEnum(doc map[string]any, enum []any) {
	doc[apiErrorKey].(map[string]any)["properties"].(map[string]any)["code"].(map[string]any)["enum"] = enum
}

// schemaValidator compiles a keyed schema document as JSON Schema 2020-12,
// the draft the Go validator defaults to when a key names none, and
// validates a value against one key; keys compile on first use.
func schemaValidator(doc map[string]any) func(key string, v any) error {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	must(compiler.AddResource(httpSchemaURL, doc))
	compiled := map[string]*jsonschema.Schema{}
	return func(key string, v any) error {
		schema, ok := compiled[key]
		if !ok {
			var err error
			if schema, err = compiler.Compile(httpSchemaURL + "#/" + key); err != nil {
				return err
			}
			compiled[key] = schema
		}
		return schema.Validate(v)
	}
}

// serveLive answers a request the way Handler() does, through a recorder.
func serveLive(s *Server) func(*http.Request) (int, http.Header, string) {
	return func(req *http.Request) (int, http.Header, string) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Header(), rec.Body.String()
	}
}

// rowKey names a row for the probe body table.
func rowKey(row Route) string { return row.Method + " " + row.Pattern }

// probeRequest builds the request that drives row through Handler(): the
// pattern with {id} replaced by probeID and the row's probe body, which must
// validate against the row's request key, when the row reads one, sent as
// application/json the way a client sends a JSON body.
func probeRequest(row Route, validate func(key string, v any) error) (*http.Request, error) {
	body := ""
	if row.Request != "" {
		var ok bool
		if body, ok = probeBodies[rowKey(row)]; !ok {
			return nil, fmt.Errorf("%s: no probe body for a row that reads %s", rowKey(row), row.Request)
		}
		if err := validateJSON(row.Request, body, validate); err != nil {
			return nil, err
		}
	}
	target := strings.ReplaceAll(row.Pattern, "{id}", probeID)
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	DeferCleanup(cancel)
	req := httptest.NewRequest(row.Method, target, strings.NewReader(body)).WithContext(ctx)
	if row.Request != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// consolePattern is the /ui/ row's pattern: the one document route, which
// the live probe answers only while a console is embedded.
const consolePattern = "/ui/"

// servedRows is the table Handler() serves in this test binary: while no
// console is embedded the /ui/ row fails closed (the /ui/ specs in
// server_test.go) and is not served.
func servedRows() []Route {
	if consoleEmbedded() {
		return routes
	}
	return slices.DeleteFunc(slices.Clone(routes), func(row Route) bool { return row.Pattern == consolePattern })
}

// consoleRowAnswer is what the live probe answers for the /ui/ row: success
// while a console is embedded, and the fail-closed status otherwise.
func consoleRowAnswer() gtypes.GomegaMatcher {
	if consoleEmbedded() {
		return Succeed()
	}
	return MatchError("GET /ui/: live status 404 is outside the row's statuses [200]")
}

// probeAll drives every row of table through the live handler and joins the
// failures.
func probeAll(table []Route, serve func(*http.Request) (int, http.Header, string),
	validate func(key string, v any) error) error {
	var errs []error
	for _, row := range table {
		req, err := probeRequest(row, validate)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := probeRoute(row, req, serve, validate); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

var _ = Describe("The HTTP route table against schemas/http.json", func() {
	var (
		doc      map[string]any
		validate func(key string, v any) error
		s        *Server
		f        *fakePorts
	)

	BeforeEach(func() {
		doc = readHTTPSchema()
		validate = schemaValidator(doc)
		s, f = sampleServer()
		f.created = f.sessions[0]
		f.streamStatus = "completed"
		f.streamEvents = f.events
		shrinkPoll()
	})

	Describe("matching the schema keys one to one", func() {
		It("names every non-planned schema key and no key without a row", func() {
			Expect(checkRouteTable(doc, routes)).NotTo(HaveOccurred())
		})

		It("fails a table row with no schema key", func() {
			ghost := route(http.MethodGet, "/sessions/{id}/ghost", "", "ghost-route")
			Expect(checkRouteTable(doc, append(slices.Clone(routes), ghost))).
				To(MatchError(`GET /sessions/{id}/ghost: table row has no schema key "ghost-route"`))
		})

		It("fails a non-planned schema key with no table row", func() {
			doc["ghost-route"] = map[string]any{"type": "object"}
			Expect(checkRouteTable(doc, routes)).To(MatchError(`schema key "ghost-route" has no route table row`))
		})

		It("passes an x-planned key absent from the table", func() {
			doc["future-route"] = map[string]any{plannedMarker: true, "type": "object"}
			Expect(checkRouteTable(doc, routes)).NotTo(HaveOccurred())
		})

		It("fails the same x-planned key present in the table", func() {
			doc["future-route"] = map[string]any{plannedMarker: true, "type": "object"}
			planned := route(http.MethodGet, "/future", "", "future-route")
			Expect(checkRouteTable(doc, append(slices.Clone(routes), planned))).
				To(MatchError(`GET /future: schema key "future-route" is marked x-planned and must not have a table row`))
		})
	})

	Describe("driving each row through Handler()", func() {
		It("answers every row with a listed status and a body validating against its key", func() {
			Expect(probeAll(servedRows(), serveLive(s), validate)).NotTo(HaveOccurred())
		})

		It("fails a row whose route the live handler answers with the unknown-route shape", func() {
			ghost := route(http.MethodGet, "/sessions/{id}/ghost", "", "session-inspect")
			Expect(probeAll([]Route{ghost}, serveLive(s), validate)).
				To(MatchError("GET /sessions/{id}/ghost: the live handler answers the unknown-route shape"))
		})

		It("fails a row whose method the live handler answers with the method-not-allowed shape", func() {
			wrong := route(http.MethodPut, "/sessions", "", "session-list")
			Expect(probeAll([]Route{wrong}, serveLive(s), validate)).
				To(MatchError("PUT /sessions: the live handler answers the method-not-allowed shape"))
		})

		It("fails a row the live handler answers outside its statuses", func() {
			created := route(http.MethodPost, "/sessions", "session-create-request", "session-new")
			created.Statuses = []int{http.StatusCreated}
			Expect(probeAll([]Route{created}, serveLive(s), validate)).
				To(MatchError("POST /sessions: live status 200 is outside the row's statuses [201]"))
		})

		It("validates each SSE event frame of the stream row against session-events and its closing status frame", func() {
			stream := route(http.MethodGet, "/sessions/{id}/events/stream", "", "session-events")
			Expect(probeAll([]Route{stream}, serveLive(s), validate)).NotTo(HaveOccurred())
		})

		It("fails an SSE answer without a data frame", func() {
			header := http.Header{"Content-Type": []string{"text/event-stream"}}
			Expect(validateAnswer("session-events", header, "", validate)).
				To(MatchError("session-events: the SSE answer holds no data frame"))
		})

		It("fails a closing SSE frame that lacks the status", func() {
			Expect(checkStatusFrame(`{"session_id":"` + probeID + `"}`)).To(MatchError(ContainSubstring("lacks status")))
		})
	})

	Describe("holding the api-error code enum equal to statusByCode", func() {
		It("lists the statusByCode keys and unavailable", func() {
			Expect(checkErrorCodes(doc, statusByCode)).NotTo(HaveOccurred())
		})

		It("fails when statusByCode and the schema disagree on one code", func() {
			scratch := maps.Clone(statusByCode)
			scratch["usage_renamed"] = scratch["usage"]
			delete(scratch, "usage")
			Expect(checkErrorCodes(doc, scratch)).
				To(MatchError(And(ContainSubstring("missing [usage_renamed]"), ContainSubstring("unexpected [usage]"))))
		})

		It("fails an enum missing config_invalid", func() {
			scratch := scratchSchema(doc)
			setEnum(scratch, slices.DeleteFunc(enumOf(scratch), func(v any) bool { return v == "config_invalid" }))
			Expect(checkErrorCodes(scratch, statusByCode)).To(MatchError(ContainSubstring("missing [config_invalid]")))
		})

		It("fails an enum listing a code outside statusByCode and unavailable", func() {
			scratch := scratchSchema(doc)
			setEnum(scratch, append(enumOf(scratch), "bogus"))
			Expect(checkErrorCodes(scratch, statusByCode)).To(MatchError(ContainSubstring("unexpected [bogus]")))
		})

		It("fails an enum repeating a code", func() {
			scratch := scratchSchema(doc)
			setEnum(scratch, append(enumOf(scratch), "usage"))
			Expect(checkErrorCodes(scratch, statusByCode)).To(MatchError(ContainSubstring("repeated [usage]")))
		})
	})

	Describe("the observed auth, HEAD and unknown-route answers", func() {
		DescribeTable("answers as recorded when W1a froze the contract",
			func(method, target, bearer, token string, want reply) {
				must(os.Setenv(TokenEnv, token))
				DeferCleanup(os.Unsetenv, TokenEnv)
				live, _ := sampleServer()
				rec := doRequest(live, method, target, bearer)
				Expect(reply{rec.Code, rec.Body.String()}).To(Equal(want))
			},
			Entry("GET /health without a header is 401 when a token is configured",
				http.MethodGet, "/health", "", "s3cret", reply{http.StatusUnauthorized, unauthorizedBody}),
			Entry("GET /health with Authorization: Bearer <token> is 200 when a token is configured",
				http.MethodGet, "/health", "s3cret", "s3cret", reply{http.StatusOK, `{"status":"ok"}`}),
			Entry("HEAD /health is 405 usage with no token configured",
				http.MethodHead, "/health", "", "", reply{http.StatusMethodNotAllowed, methodNotAllowedBody}),
			Entry("HEAD /sessions is 405 usage with no token configured",
				http.MethodHead, "/sessions", "", "", reply{http.StatusMethodNotAllowed, methodNotAllowedBody}),
			Entry("GET / is 404 usage with no token configured",
				http.MethodGet, "/", "", "", reply{http.StatusNotFound, unknownRouteBody}),
			Entry("GET /nope is 404 usage with no token configured",
				http.MethodGet, "/nope", "", "", reply{http.StatusNotFound, unknownRouteBody}),
			Entry("GET /session-view is 404 usage with no token configured, never a shell",
				http.MethodGet, "/session-view", "", "", reply{http.StatusNotFound, unknownRouteBody}),
		)

		DescribeTable("shapes validate against api-error",
			func(body string) {
				Expect(validateJSON("api-error", body, validate)).NotTo(HaveOccurred())
			},
			Entry("unauthorized", unauthorizedBody),
			Entry("unknown route", unknownRouteBody),
			Entry("method not allowed", methodNotAllowedBody),
			Entry("unavailable on shutdown", `{"code":"unavailable","message":"server is shutting down"}`),
			Entry("reservation_unsettled with the session state",
				`{"code":"reservation_unsettled","message":"boom","session":{"id":"x","status":"cancelled"}}`),
		)
	})

	// The /ui/ row probes like every other row: its answer is the console
	// shell, a document validateAnswer checks as the web-console key.
	Describe("the /ui/ row", func() {
		It("is served with the shell while a console is embedded, and fails closed when not", func() {
			Expect(probeAll([]Route{route(http.MethodGet, consolePattern, "", "web-console")}, serveLive(s), validate)).
				To(consoleRowAnswer())
		})

		It("fails when the live handler answers the unknown-route shape for /ui/", func() {
			err := probeAll([]Route{route(http.MethodGet, consolePattern, "", "web-console")},
				func(*http.Request) (int, http.Header, string) {
					return http.StatusNotFound, http.Header{}, unknownRouteBody
				}, validate)
			Expect(err).To(MatchError("GET /ui/: the live handler answers the unknown-route shape"))
		})

		It("fails when /ui/ answers session data under text/html", func() {
			err := probeAll([]Route{route(http.MethodGet, consolePattern, "", "web-console")}, func(*http.Request) (int, http.Header, string) {
				return http.StatusOK, http.Header{"Content-Type": {"text/html"}}, closedJSON
			}, validate)
			Expect(err).To(MatchError(ContainSubstring("web-console")))
		})

		It("accepts the shell under text/html as the web-console key", func() {
			Expect(validateAnswer("web-console", http.Header{"Content-Type": {"text/html; charset=utf-8"}},
				"<!doctype html><html></html>", validate)).NotTo(HaveOccurred())
		})
	})

	Describe("the POST /sessions request and response", func() {
		It("answers a body validating against session-new", func() {
			rec := doBody(s, http.MethodPost, "/sessions", `{"provider":"z.ai","model":"glm-5.3","task":"greet"}`)
			Expect(validateJSON("session-new", rec.Body.String(), validate)).NotTo(HaveOccurred())
		})

		It("rejects a full session row against session-new", func() {
			Expect(validateJSON("session-new", closedJSON, validate)).To(HaveOccurred())
		})

		It("rejects a missing required field against session-new", func() {
			Expect(validateJSON("session-new", `{"id":"x","status":"active"}`, validate)).To(HaveOccurred())
		})

		It("rejects an unknown field against session-create-request", func() {
			Expect(validateJSON("session-create-request", `{"task":"greet","tsak":"x"}`, validate)).To(HaveOccurred())
		})
	})
})
