package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

// SSE follow tuning: streamPollInterval is the poll cadence and
// streamHeartbeatInterval how long a stream goes without a write before
// the keep-alive comment goes out (vars so specs can shrink them);
// streamWriteWindow is how far ahead each write resets its deadline, so the
// 30s WriteTimeout cannot end a long follow; streamNewTimer builds the
// loop's wait timer (a var so a spec can hold it and prove it was stopped).
var (
	streamPollInterval      = 200 * time.Millisecond
	streamHeartbeatInterval = 15 * time.Second
	streamWriteWindow       = 15 * time.Second
	streamNewTimer          = time.NewTimer
)

// streamTerminalStatuses are the CLI follow surface's end states.
var streamTerminalStatuses = map[string]bool{
	"completed": true, "cancelled": true, "failed": true,
}

// eventsLimitCap is the largest page the snapshot route answers; a limit
// above it is refused, never clamped.
const eventsLimitCap = 1000

// eventsHandler answers GET /sessions/{id}/events?after=N&limit=N with
// committed events past the strictly-greater cursor as the session-events
// array, ordered by seq. The cursor defaults to 0; seqs are 0-based, so seq 0
// needs cursor -1. Last-Event-ID is read by the stream route only.
//
// Without limit the log past the cursor is read through EventsAfter exactly
// as before (no server-side default). With a limit EventsPage answers at most
// that many events, shorter only on the last page; the next cursor is the
// last seq sent. A limit that is not a base-10 integer 1..eventsLimitCap is
// 400 usage before any port call, never clamped. An unwired EventsPage
// (unreachable: servePorts always sets it) falls back to EventsAfter instead
// of a nil-func panic.
//
// With tail=N (1..eventsLimitCap) the route answers the session's last N events
// in seq order through EventsTail, optionally only those of type=<event type>;
// tail is exclusive with after and limit, type needs tail, and every invalid
// combination is 400 usage before any port call (parseTailQuery).
func (s *Server) eventsHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tail, kind, tailGiven, problem := parseTailQuery(r)
		if problem != "" {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", problem)
			return
		}
		if tailGiven {
			s.writeTail(w, r, id, kind, tail)
			return
		}
		after, problem := parseAfterCursor(r)
		if problem != "" {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", problem)
			return
		}
		limit, given, problem := parseLimitQuery(r, eventsLimitCap)
		if problem != "" {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", problem)
			return
		}
		var events []Event
		var err error
		if given && s.ports.EventsPage != nil {
			events, err = s.ports.EventsPage(r.Context(), id, after, limit)
		} else {
			events, err = s.ports.EventsAfter(r.Context(), id, after)
		}
		if err != nil {
			s.writeError(w, err)
			return
		}
		items := make([]eventItem, len(events))
		for i, e := range events {
			items[i] = eventWire(e)
		}
		s.writeJSON(w, http.StatusOK, items)
	}
}

// writeTail answers the tail query: the last n events (of kind when set) in
// seq order from EventsTail. An unwired port is 400 usage, never a panic.
func (s *Server) writeTail(w http.ResponseWriter, r *http.Request, id, kind string, n int) {
	if s.ports.EventsTail == nil {
		s.writeErrorStatus(w, http.StatusBadRequest, "usage", "tail is not available")
		return
	}
	events, err := s.ports.EventsTail(r.Context(), id, kind, n)
	if err != nil {
		s.writeError(w, err)
		return
	}
	items := make([]eventItem, len(events))
	for i, e := range events {
		items[i] = eventWire(e)
	}
	s.writeJSON(w, http.StatusOK, items)
}

// streamHandler answers GET /sessions/{id}/events/stream?after=N, or with
// Last-Event-ID naming the resume position, with an SSE follow stream: one
// id-framed data frame per new committed event, then a terminal status
// frame. Each poll reads status before events: every terminal path appends
// its final event before it sets the status, so the events read that
// follows cannot miss a frame. A failed poll before the header keeps
// unknown ids on 404; after it, the stream ends with one error frame.
func (s *Server) streamHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		after, problem := parseStreamCursor(r)
		if problem != "" {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", problem)
			return
		}
		if _, err := s.ports.SessionStatus(r.Context(), id); err != nil {
			s.writeError(w, err)
			return
		}
		rc := http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_ = rc.Flush()
		s.follow(rc, w, r.Context(), id, after)
	}
}

// follow polls status then events past cursor until a terminal status frame
// closes the stream, a poll fails (one final error frame), a write fails or
// the request is cancelled; the wait timer is stopped on every exit path.
// A quiet stream sends the keep-alive comment whenever
// streamHeartbeatInterval has passed without a write; the comment never
// moves the cursor.
func (s *Server) follow(rc *http.ResponseController, w http.ResponseWriter, ctx context.Context, id string, cursor int64) {
	timer := streamNewTimer(streamPollInterval)
	defer func() { timer.Stop() }()
	lastWrite := time.Now()
	for {
		status, serr := s.ports.SessionStatus(ctx, id)
		if serr != nil {
			s.endWithErrorFrame(rc, w, serr)
			return
		}
		events, err := s.ports.EventsAfter(ctx, id, cursor)
		if err != nil {
			s.endWithErrorFrame(rc, w, err)
			return
		}
		for _, e := range events {
			if !s.writeEventFrame(rc, w, e) {
				return
			}
			cursor, lastWrite = e.Seq, time.Now()
		}
		if streamTerminalStatuses[status] {
			s.writeFrame(rc, w, streamStatusBody{SessionID: id, Status: status})
			return
		}
		if !waitNext(ctx, timer, time.Since(lastWrite)) {
			return
		}
		if time.Since(lastWrite) < streamHeartbeatInterval {
			continue // the heartbeat window has not elapsed
		}
		if !s.writeHeartbeat(rc, w) {
			return
		}
		lastWrite = time.Now()
	}
}

// waitNext blocks until the next poll or the end of the heartbeat window,
// whichever comes first, and reports false once the request is cancelled.
// The timer is stopped and drained before it is rearmed, so a slow poll or
// write cannot leave a stale wake-up behind.
func waitNext(ctx context.Context, timer *time.Timer, quiet time.Duration) bool {
	wait := streamHeartbeatInterval - quiet
	if wait > streamPollInterval {
		wait = streamPollInterval
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(wait)
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// writeEventFrame emits one event as an id: line naming its seq, which a
// reconnecting client sends back as Last-Event-ID, followed by its data:
// line.
func (s *Server) writeEventFrame(rc *http.ResponseController, w http.ResponseWriter, e Event) bool {
	body, err := json.Marshal(eventWire(e))
	if err != nil {
		return false
	}
	return s.writeSSE(rc, w, fmt.Sprintf("id: %d\ndata: %s\n\n", e.Seq, body))
}

// writeFrame emits one SSE data frame without an id line: the terminal
// status frame and the final error frame, which no client resumes from.
// Each closes its stream either way, so the write outcome is not reported.
func (s *Server) writeFrame(rc *http.ResponseController, w http.ResponseWriter, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.writeSSE(rc, w, "data: "+string(body)+"\n\n")
}

// writeHeartbeat emits the keep-alive comment, which a client discards per
// the SSE specification, so a quiet stream keeps its connection and cursor.
func (s *Server) writeHeartbeat(rc *http.ResponseController, w http.ResponseWriter) bool {
	return s.writeSSE(rc, w, ": keep-alive\n\n")
}

// writeSSE writes one frame, first resetting the write deadline; deadline
// errors are ignored (test recorders have none). It reports whether the
// frame was written.
func (s *Server) writeSSE(rc *http.ResponseController, w http.ResponseWriter, frame string) bool {
	_ = rc.SetWriteDeadline(time.Now().Add(streamWriteWindow))
	if _, err := fmt.Fprint(w, frame); err != nil {
		return false
	}
	_ = rc.Flush()
	return true
}

// endWithErrorFrame closes a stream whose poll failed after its 200 header
// was written: one final data frame holding the {code,message} body the
// plain routes render for the error, so the client learns why the stream
// ended instead of seeing it close silently. Nothing is written when nobody
// is left to read it.
func (s *Server) endWithErrorFrame(rc *http.ResponseController, w http.ResponseWriter, err error) {
	if body, ok := s.streamErrorBody(err); ok {
		s.writeFrame(rc, w, body)
	}
}

// streamErrorBody mirrors writeError's mapping onto the {code,message}
// body, which writeError itself cannot render here because the status line
// is already gone: a client disconnect writes nothing, a shutdown
// cancellation is unavailable and an unknown code is internal. The stream
// specs pin the frame to the plain route's own body for the same error,
// except that a durable job code carries its constant message
// (jobErrorBody), as the job routes answer it: no host name or pid can
// end a stream (RUN-D7 condition 4).
func (s *Server) streamErrorBody(err error) (apiError, bool) {
	switch {
	case errors.Is(err, errClientGone):
		return apiError{}, false
	case errors.Is(err, errShuttingDown):
		return apiError{Code: "unavailable", Message: err.Error()}, true
	}
	return s.jobErrorBody(err), true
}

// parseAfterCursor parses the optional cursor: only an absent key is 0. It
// returns a usage message for a query string that does not parse (whichever
// key is at fault), a cursor given more than once, an empty value and a
// non-integer; "" means the cursor is valid.
func parseAfterCursor(r *http.Request) (after int64, problem string) {
	after, _, problem = parseCursorQuery(r)
	return after, problem
}

// parseStreamCursor resolves the stream's resume position from after
// (query) and Last-Event-ID (header), which mean the same position: either
// alone is used, both must name the same position (400 usage "conflicting
// cursors") and neither is cursor 0. A Last-Event-ID that is empty,
// non-numeric, negative, given more than once or overflows int64 is 400
// usage, reported before any header is written; after=-1 stays valid. ""
// means the cursor is valid.
func parseStreamCursor(r *http.Request) (after int64, problem string) {
	after, given, problem := parseCursorQuery(r)
	if problem != "" {
		return 0, problem
	}
	ids := r.Header.Values("Last-Event-ID")
	if len(ids) == 0 {
		return after, ""
	}
	last, problem := parseLastEventID(ids)
	if problem != "" {
		return 0, problem
	}
	if given && last != after {
		return 0, "conflicting cursors"
	}
	return last, ""
}

// parseCursorQuery is parseAfterCursor that also reports whether after was
// given at all, so the stream route can tell it apart from Last-Event-ID.
func parseCursorQuery(r *http.Request) (after int64, given bool, problem string) {
	vals, qerr := url.ParseQuery(r.URL.RawQuery) // not URL.Query: sql-guard selector scan
	if qerr != nil {
		return 0, false, "invalid query string"
	}
	values := vals["after"]
	if len(values) == 0 {
		return 0, false, ""
	}
	if len(values) > 1 {
		return 0, false, "after must be given once"
	}
	n, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil {
		return 0, false, "after must be an integer"
	}
	return n, true, ""
}

// parseLimitQuery parses the optional page size against the cap maxLimit: only
// an absent key is unbounded. A limit given more than once, not a base-10 int64 (non-numeric,
// empty or overflow) or outside 1..max is refused with a usage message
// naming the rule, never clamped; "" means the limit is valid.
func parseLimitQuery(r *http.Request, maxLimit int) (limit int, given bool, problem string) {
	vals, qerr := url.ParseQuery(r.URL.RawQuery) // not URL.Query: sql-guard selector scan
	if qerr != nil {
		return 0, false, "invalid query string"
	}
	values := vals["limit"]
	if len(values) == 0 {
		return 0, false, ""
	}
	if len(values) > 1 {
		return 0, false, "limit must be given once"
	}
	n, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil {
		return 0, false, "limit must be an integer"
	}
	if n < 1 || n > int64(maxLimit) {
		return 0, false, fmt.Sprintf("limit must be between 1 and %d", maxLimit)
	}
	return int(n), true, ""
}

// eventTypeName is the event type a tail may filter on: 1 to 64 characters
// from a-z, 0-9, "." and "_" (the names the engine records, e.g. tool.call).
var eventTypeName = regexp.MustCompile(`^[a-z0-9._]{1,64}$`)

// parseTailQuery parses the optional tail=N (a base-10 integer 1..eventsLimitCap)
// and type=<event type>. type is valid only with tail, and tail is exclusive
// with after and limit; any other shape, a repeated or malformed value, is a
// usage message naming the rule, never clamped. given reports whether tail
// was present; "" means the query is valid.
func parseTailQuery(r *http.Request) (n int, kind string, given bool, problem string) {
	vals, qerr := url.ParseQuery(r.URL.RawQuery) // not URL.Query: sql-guard selector scan
	if qerr != nil {
		return 0, "", false, "invalid query string"
	}
	tails, types := vals["tail"], vals["type"]
	if len(tails) == 0 {
		if len(types) > 0 {
			return 0, "", false, "type requires tail"
		}
		return 0, "", false, ""
	}
	if len(tails) > 1 {
		return 0, "", false, "tail must be given once"
	}
	if _, has := vals["after"]; has {
		return 0, "", false, "tail cannot be combined with after"
	}
	if _, has := vals["limit"]; has {
		return 0, "", false, "tail cannot be combined with limit"
	}
	v, err := strconv.ParseInt(tails[0], 10, 64)
	if err != nil {
		return 0, "", false, "tail must be an integer"
	}
	if v < 1 || v > eventsLimitCap {
		return 0, "", false, fmt.Sprintf("tail must be between 1 and %d", eventsLimitCap)
	}
	if len(types) > 1 {
		return 0, "", false, "type must be given once"
	}
	if len(types) == 1 {
		if !eventTypeName.MatchString(types[0]) {
			return 0, "", false, "type must be 1 to 64 characters of a-z, 0-9, . and _"
		}
		kind = types[0]
	}
	return int(v), kind, true, ""
}

// parseLastEventID validates the Last-Event-ID header values: exactly one,
// holding a non-negative int64.
func parseLastEventID(ids []string) (last int64, problem string) {
	if len(ids) != 1 {
		return 0, "Last-Event-ID must be given once"
	}
	last, err := strconv.ParseInt(ids[0], 10, 64)
	if err != nil || last < 0 {
		return 0, "Last-Event-ID must be a non-negative integer"
	}
	return last, ""
}
