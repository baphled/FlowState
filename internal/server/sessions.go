package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// wireTimeFormat is the CLI RFC3339Nano UTC wire format.
const wireTimeFormat = "2006-01-02T15:04:05.999999999Z07:00"

// sessionWire translates the DTO into its wire object.
func sessionWire(s Session) sessionItem {
	return sessionItem{
		ID: s.ID, CreatedAtUTC: s.CreatedAt.UTC().Format(wireTimeFormat),
		UpdatedAtUTC: s.UpdatedAt.UTC().Format(wireTimeFormat), Status: s.Status,
		Provider: s.Provider, ModelID: s.ModelID, Harness: s.Harness,
		ConfigSHA: s.ConfigSHA, ParentID: s.ParentID,
	}
}

// eventWire translates the DTO into its wire object.
func eventWire(e Event) eventItem {
	return eventItem{
		SessionID: e.SessionID, Seq: e.Seq, CreatedAtUTC: e.CreatedAt.UTC().Format(wireTimeFormat),
		Actor: e.Actor, Type: e.Type, Payload: e.Payload, PayloadSHA: e.PayloadSHA,
	}
}

// sessionsLimitCap is the largest page the list route answers; a limit above
// it is refused, never clamped.
const sessionsLimitCap = 500

// handleList answers GET /sessions as the session-list array. With none of
// limit, after or parent_id the list is read through ListSessions exactly as
// before the parameters existed, status filtering as it always did. With any
// of them the page port answers: limit is a base-10 integer 1..sessionsLimitCap
// (absent = unbounded), after continues the list past that session and
// parent_id filters to that parent's children by exact match, each combining
// with status. A bad value is 400 usage before any port call, never clamped,
// and a query string that does not parse is refused instead of being silently
// ignored. An unwired SessionsPage (unreachable: servePorts always sets it) is
// 500 internal, never an unbounded read that would ignore the filter.
func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	page, paged, problem := parseListQuery(r)
	if problem != "" {
		s.writeErrorStatus(w, http.StatusBadRequest, "usage", problem)
		return
	}
	var rows []Session
	var err error
	if paged {
		if s.ports.SessionsPage == nil {
			s.writeErrorStatus(w, http.StatusInternalServerError, "internal", "sessions page port not wired")
			return
		}
		rows, err = s.ports.SessionsPage(r.Context(), page)
	} else {
		rows, err = s.ports.ListSessions(r.Context(), page.Status)
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	items := make([]sessionItem, len(rows))
	for i, row := range rows {
		items[i] = sessionWire(row)
	}
	s.writeJSON(w, http.StatusOK, items)
}

// parseListQuery reads the whole query once for every parameter, so a query
// string that does not parse is a usage error whichever key is at fault.
// status keeps its first value; the request is paged when any of limit, after
// or parent_id is given, and each given one is validated: limit as a base-10
// integer 1..sessionsLimitCap given once, after and parent_id non-empty and
// given once. A valid page without limit carries Limit 0, the port's
// unbounded page. "" means the page is valid.
func parseListQuery(r *http.Request) (page SessionPage, paged bool, problem string) {
	vals, qerr := url.ParseQuery(r.URL.RawQuery) // not URL.Query: sql-guard selector scan
	if qerr != nil {
		return SessionPage{}, false, "invalid query string"
	}
	page.Status = vals.Get("status")
	limits, afters, parents := vals["limit"], vals["after"], vals["parent_id"]
	paged = len(limits) > 0 || len(afters) > 0 || len(parents) > 0
	if page.Limit, problem = limitValue(limits, sessionsLimitCap); problem != "" {
		return SessionPage{}, false, problem
	}
	if page.AfterID, problem = idValue(afters, "after"); problem != "" {
		return SessionPage{}, false, problem
	}
	if page.ParentID, problem = idValue(parents, "parent_id"); problem != "" {
		return SessionPage{}, false, problem
	}
	return page, paged, ""
}

// limitValue validates a limit that was given against the cap maxLimit with
// the events route's parseLimitQuery rules (events.go, outside this route's
// paths, so the two are kept alike by their specs): given more than once, not
// a base-10 int64 (non-numeric, empty or overflow) or outside 1..max is
// refused naming the rule, never clamped; only an absent key is 0.
func limitValue(values []string, maxLimit int) (limit int, problem string) {
	if len(values) == 0 {
		return 0, ""
	}
	if len(values) > 1 {
		return 0, "limit must be given once"
	}
	n, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil {
		return 0, "limit must be an integer"
	}
	if n < 1 || n > int64(maxLimit) {
		return 0, fmt.Sprintf("limit must be between 1 and %d", maxLimit)
	}
	return int(n), ""
}

// idValue reads a session-id parameter that must be given once and non-empty:
// only an absent key is unset.
func idValue(values []string, name string) (id, problem string) {
	switch {
	case len(values) == 0:
		return "", ""
	case len(values) > 1:
		return "", name + " must be given once"
	case values[0] == "":
		return "", name + " must be a session id"
	}
	return values[0], ""
}

// handleSessions routes the /sessions/ subtree: /{id} and /{id}/doctor
// are GET reads, /{id}/close, /{id}/cancel and /{id}/run are POST
// writes, /{id}/events serves the GET snapshot and /{id}/events/stream
// the SSE follow, /{id}/budget GET+POST, /{id}/jobs GET+POST,
// /{id}/message POST; any other shape stays the S1 404 usage unknown
// route.
func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	id, action, ok := splitSessionPath(r.URL.Path)
	if !ok {
		s.writeErrorStatus(w, http.StatusNotFound, "usage", "unknown route")
		return
	}
	switch action {
	case "":
		s.methodOnly(http.MethodGet, s.inspectHandler(id))(w, r)
	case "doctor":
		s.methodOnly(http.MethodGet, s.doctorHandler(id))(w, r)
	case "close":
		s.methodOnly(http.MethodPost, s.closeHandler(id))(w, r)
	case "cancel":
		s.methodOnly(http.MethodPost, s.cancelHandler(id))(w, r)
	case "budget":
		s.budgetRoute(id)(w, r)
	case "jobs":
		s.jobsRoute(id)(w, r)
	case "message":
		s.methodOnly(http.MethodPost, s.messageHandler(id))(w, r)
	case "events":
		s.methodOnly(http.MethodGet, s.eventsHandler(id))(w, r)
	case "events/stream":
		s.methodOnly(http.MethodGet, s.streamHandler(id))(w, r)
	case "run":
		s.methodOnly(http.MethodPost, s.runHandler(id))(w, r)
	default:
		s.writeErrorStatus(w, http.StatusNotFound, "usage", "unknown route")
	}
}

// handleSessionsRoot routes the collection: GET lists sessions and
// POST creates one (S5); other methods stay 405 usage.
func (s *Server) handleSessionsRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleList(w, r)
	case http.MethodPost:
		s.createHandler(w, r)
	default:
		s.writeErrorStatus(w, http.StatusMethodNotAllowed, "usage", "method not allowed")
	}
}

// splitSessionPath splits "/sessions/{id}[/action[/sub]]" into the
// session id and action path; the only three-segment shape is the
// events follow stream. Ok is false for any other path shape.
func splitSessionPath(path string) (id, action string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(path, "/sessions/"), "/")
	switch len(parts) {
	case 1:
		return parts[0], "", parts[0] != ""
	case 2:
		if parts[0] != "" && parts[1] != "" {
			return parts[0], parts[1], true
		}
	case 3:
		if parts[0] != "" && parts[1] == "events" && parts[2] == "stream" {
			return parts[0], "events/stream", true
		}
	}
	return "", "", false
}

// methodOnly answers 405 usage unless the request carries the route's
// single allowed method.
func (s *Server) methodOnly(method string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			s.writeErrorStatus(w, http.StatusMethodNotAllowed, "usage", "method not allowed")
			return
		}
		h(w, r)
	}
}

// inspectHandler answers GET /sessions/{id} with the session and its
// ordered event log.
func (s *Server) inspectHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, events, err := s.ports.InspectSession(r.Context(), id)
		if err != nil {
			s.writeError(w, err)
			return
		}
		items := make([]eventItem, len(events))
		for i, e := range events {
			items[i] = eventWire(e)
		}
		s.writeJSON(w, http.StatusOK, inspectBody{sessionItem: sessionWire(sess), Events: items})
	}
}
