package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// The HTTP route table is the Go side of the contract schemas/http.json
// freezes (PLAN-WEB-001 W1a, REQ-WEB-02). Handler() does not consume it, so
// a route added to the mux or dispatched inside handleSessions without a row
// here is not detected by the drift spec (routes_test.go); every PR that adds
// a route compares the mux against this table in review. GET / is the
// catch-all (404 usage "unknown route"), the unknown-route shape the probe
// compares against, and is not a row.

// apiErrorKey is the schemas/http.json key every route's error answer
// shares; it is bound to all rows and so has no row of its own.
const apiErrorKey = "api-error"

// plannedMarker marks a schemas/http.json key whose route a later packet
// adds (for example a PLAN-RUN-001 route ahead of its table row). A marked
// key is exempt from the table and the live probe and must not have a row;
// the writer that adds the route removes the marker in the same PR.
const plannedMarker = "x-planned"

// unavailableCode is written outside statusByCode (503, during shutdown),
// so the schema's api-error enum holds it beside the map's keys.
const unavailableCode = "unavailable"

// unknownRouteBody and methodNotAllowedBody are the catch-all answers: the
// first for a path Handler() does not serve, the second for a method a
// route does not serve (server.go and sessions.go; the Serve S1 transport
// specs pin them). A row whose route answers either is not served live.
const (
	unknownRouteBody     = `{"code":"usage","message":"unknown route"}`
	methodNotAllowedBody = `{"code":"usage","message":"method not allowed"}`
)

// routes is the HTTP route table: the routes Handler() served when W1a
// froze schemas/http.json, each with its keys.
var routes = []Route{
	route(http.MethodGet, "/health", "", "serve-health"),
	route(http.MethodGet, "/sessions", "", "session-list"),
	route(http.MethodPost, "/sessions", "session-create-request", "session-new"),
	route(http.MethodGet, "/sessions/{id}", "", "session-inspect"),
	route(http.MethodGet, "/sessions/{id}/events", "", "session-events"),
	route(http.MethodGet, "/sessions/{id}/events/stream", "", "session-events"),
	route(http.MethodPost, "/sessions/{id}/run", "session-run-request", "session-events"),
	route(http.MethodPost, "/sessions/{id}/close", "", "session"),
	route(http.MethodPost, "/sessions/{id}/cancel", "session-cancel-request", "session"),
	route(http.MethodGet, "/sessions/{id}/jobs", "", "session-jobs"),
	routeAccepted(http.MethodPost, "/sessions/{id}/jobs", "session-job-request", "session-job"),
	route(http.MethodGet, "/sessions/{id}/budget", "", "session-budget"),
	route(http.MethodPost, "/sessions/{id}/budget", "session-budget-request", "session-budget"),
	route(http.MethodPost, "/sessions/{id}/message", "session-message-request", "session-message"),
	route(http.MethodGet, "/sessions/{id}/doctor", "", "session-doctor"),
	route(http.MethodPost, "/swarm/validate", "swarm-validate-request", "swarm-validate"),
	route(http.MethodPost, "/swarm/run", "swarm-run-request", "swarm-run"),
	route(http.MethodPost, "/receipt/validate", "receipt-validate-request", "receipt-validate"),
	// The console is the one document route: GET /ui/ answers the shell (404
	// usage "web console not built" while none is embedded) and HEAD is served.
	route(http.MethodGet, "/ui/", "", "web-console"),
}

// route builds a row whose only success status is 200, as every route's
// is but the started job's.
func route(method, pattern, request, response string) Route {
	return Route{Method: method, Pattern: pattern, Statuses: []int{http.StatusOK},
		Request: request, Response: response}
}

// routeAccepted builds the row of the one route whose success is not 200:
// a started job answers 202.
func routeAccepted(method, pattern, request, response string) Route {
	row := route(method, pattern, request, response)
	row.Statuses = []int{http.StatusAccepted}
	return row
}

// schemaDocument decodes schemas/http.json into its keyed schemas.
func schemaDocument(raw []byte) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode schemas/http.json: %w", err)
	}
	if len(doc) == 0 {
		return nil, errors.New("schemas/http.json holds no schema key")
	}
	return doc, nil
}

// isPlanned reports whether a schema key carries the x-planned marker.
func isPlanned(key string, doc map[string]any) bool {
	schema, ok := doc[key].(map[string]any)
	return ok && schema[plannedMarker] == true
}

// checkRouteTable requires the table rows and the non-planned schema keys
// to match one to one: every key a row names exists and is not planned,
// and every non-planned key is named by a row, except the shared api-error
// key, which must exist.
func checkRouteTable(doc map[string]any, table []Route) error {
	named := make(map[string]bool, len(table))
	for _, row := range table {
		if err := checkRowKeys(row, doc, named); err != nil {
			return err
		}
	}
	return checkOrphanKeys(doc, named)
}

// checkRowKeys requires row's method, pattern, statuses and schema keys to
// be complete, present in doc and not planned, and records its keys in named.
func checkRowKeys(row Route, doc map[string]any, named map[string]bool) error {
	if row.Method == "" || !strings.HasPrefix(row.Pattern, "/") || len(row.Statuses) == 0 {
		return fmt.Errorf("table row %+v needs a method, a /pattern and a status", row)
	}
	if row.Response == "" {
		return fmt.Errorf("%s %s: a table row needs a response schema key", row.Method, row.Pattern)
	}
	for _, key := range []string{row.Request, row.Response} {
		if key == "" { // only Request may be empty; Response is checked above
			continue
		}
		if key == apiErrorKey {
			return fmt.Errorf("%s %s: %s is shared by every row and named by none", row.Method, row.Pattern, apiErrorKey)
		}
		named[key] = true
		if _, ok := doc[key]; !ok {
			return fmt.Errorf("%s %s: table row has no schema key %q", row.Method, row.Pattern, key)
		}
		if isPlanned(key, doc) {
			return fmt.Errorf("%s %s: schema key %q is marked %s and must not have a table row",
				row.Method, row.Pattern, key, plannedMarker)
		}
	}
	return nil
}

// checkOrphanKeys fails every non-planned key no row names, api-error aside.
func checkOrphanKeys(doc map[string]any, named map[string]bool) error {
	if _, ok := doc[apiErrorKey]; !ok {
		return fmt.Errorf("schema has no %s key", apiErrorKey)
	}
	keys := make([]string, 0, len(doc))
	for key := range doc {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if key != apiErrorKey && !named[key] && !isPlanned(key, doc) {
			return fmt.Errorf("schema key %q has no route table row", key)
		}
	}
	return nil
}

// checkErrorCodes requires the api-error code enum to equal the keys of
// codes (statusByCode) plus unavailable, as a set: no code missing, none
// outside the set and none repeated.
func checkErrorCodes(doc map[string]any, codes map[string]int) error {
	enum, err := schemaErrorCodes(doc)
	if err != nil {
		return err
	}
	want := make([]string, 0, len(codes)+1)
	for code := range codes {
		want = append(want, code)
	}
	if _, ok := codes[unavailableCode]; !ok {
		want = append(want, unavailableCode)
	}
	slices.Sort(want)
	slices.Sort(enum)
	if slices.Equal(enum, want) {
		return nil
	}
	return fmt.Errorf("%s code enum disagrees with statusByCode: missing %s, unexpected %s, repeated %s",
		apiErrorKey, difference(want, enum), difference(enum, want), repeated(enum))
}

// schemaErrorCodes returns the code enum of the api-error key.
func schemaErrorCodes(doc map[string]any) ([]string, error) {
	apiError, ok := doc[apiErrorKey].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be a schema object", apiErrorKey)
	}
	properties, _ := apiError["properties"].(map[string]any)
	code, _ := properties["code"].(map[string]any)
	raw, _ := code["enum"].([]any)
	if len(raw) == 0 {
		return nil, fmt.Errorf("%s: code must carry a string enum", apiErrorKey)
	}
	codes := make([]string, 0, len(raw))
	for _, v := range raw {
		text, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s: code enum holds the non-string %v", apiErrorKey, v)
		}
		codes = append(codes, text)
	}
	return codes, nil
}

// difference lists, in a's order, the strings of a that b lacks.
func difference(a, b []string) []string {
	out := make([]string, 0, len(a))
	for _, s := range a {
		if !slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}

// repeated lists the strings that occur more than once in the sorted enum.
func repeated(sorted []string) []string {
	out := make([]string, 0, len(sorted))
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] && !slices.Contains(out, sorted[i]) {
			out = append(out, sorted[i])
		}
	}
	return out
}

// probeRoute drives req, the request built for row, through the live
// handler (serve) and fails when the answer is the unknown-route or the
// method-not-allowed shape (then the mux does not serve the row), a status
// outside the row's statuses, or a body that does not validate against the
// row's response key.
func probeRoute(row Route, req *http.Request, serve func(*http.Request) (int, http.Header, string),
	validate func(key string, v any) error) error {
	status, header, body := serve(req)
	switch {
	case status == http.StatusNotFound && body == unknownRouteBody:
		return fmt.Errorf("%s %s: the live handler answers the unknown-route shape", row.Method, row.Pattern)
	case status == http.StatusMethodNotAllowed && body == methodNotAllowedBody:
		return fmt.Errorf("%s %s: the live handler answers the method-not-allowed shape", row.Method, row.Pattern)
	case !slices.Contains(row.Statuses, status):
		return fmt.Errorf("%s %s: live status %d is outside the row's statuses %v",
			row.Method, row.Pattern, status, row.Statuses)
	}
	return validateAnswer(row.Response, header, body, validate)
}

// validateAnswer validates a JSON body against key. A document answer (the
// text/html console shell) validates as the JSON string of its body, so its
// key pins the shell and rules out JSON data. An SSE body (the
// text/event-stream answer of a stream route) validates every data: frame
// but the last as one item of the array schema; the closing frame names
// the session and its terminal status.
func validateAnswer(key string, header http.Header, body string, validate func(key string, v any) error) error {
	if strings.HasPrefix(header.Get("Content-Type"), "text/html") {
		document, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s: quote the document: %w", key, err)
		}
		return validateJSON(key, string(document), validate)
	}
	if !strings.HasPrefix(header.Get("Content-Type"), "text/event-stream") {
		return validateJSON(key, body, validate)
	}
	frames := dataFrames(body)
	if len(frames) == 0 {
		return fmt.Errorf("%s: the SSE answer holds no data frame", key)
	}
	for _, frame := range frames[:len(frames)-1] {
		if err := validateJSON(key, "["+frame+"]", validate); err != nil {
			return fmt.Errorf("%s: SSE frame: %w", key, err)
		}
	}
	return checkStatusFrame(frames[len(frames)-1])
}

// dataFrames returns the payload of every "data: " line of an SSE body.
func dataFrames(body string) []string {
	lines := strings.Split(body, "\n")
	frames := make([]string, 0, len(lines))
	for _, line := range lines {
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			frames = append(frames, payload)
		}
	}
	return frames
}

// checkStatusFrame requires the closing SSE frame to name the session and
// its status.
func checkStatusFrame(frame string) error {
	var status map[string]any
	if err := json.Unmarshal([]byte(frame), &status); err != nil {
		return fmt.Errorf("SSE status frame %q: %w", frame, err)
	}
	for _, field := range []string{"session_id", "status"} {
		if _, ok := status[field]; !ok {
			return fmt.Errorf("SSE status frame %q lacks %s", frame, field)
		}
	}
	return nil
}

// validateJSON decodes body and validates it against key.
func validateJSON(key, body string, validate func(key string, v any) error) error {
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return fmt.Errorf("%s: decode %q: %w", key, body, err)
	}
	if err := validate(key, v); err != nil {
		return fmt.Errorf("%s: %q: %w", key, body, err)
	}
	return nil
}
