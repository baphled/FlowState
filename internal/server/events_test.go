package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const streamID = "01a1f000-0000-4000-8000-000000000001"

// streamHeartbeatLine is the SSE comment line a quiet stream sends as its
// keep-alive; a client that reads only data: lines discards it.
const streamHeartbeatLine = ": keep-alive"

// seededStreamEvents is the follow fake's two-event log; streamServer copies
// it so a spec may replace or extend its own fake's log.
var seededStreamEvents = []Event{
	{SessionID: streamID, Seq: 1, CreatedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), Actor: "user", Type: "turn.start",
		Payload: json.RawMessage(`{"task":"demo"}`), PayloadSHA: "9c2a"},
	{SessionID: streamID, Seq: 2, CreatedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), Actor: "engine", Type: "turn.end",
		Payload: json.RawMessage(`{"status":"completed"}`), PayloadSHA: "8d2b"},
}

// streamServer seeds the follow fake: a two-event log and a polled status.
func streamServer() (*Server, *fakePorts) {
	f := &fakePorts{streamEvents: slices.Clone(seededStreamEvents), streamStatus: "active"}
	return New(f.ports()), f
}

// setStatus mutates the polled stream status under the fake's lock.
func (f *fakePorts) setStatus(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streamStatus = status
}

// shrinkPoll drops the SSE poll cadence for one spec and restores it after.
func shrinkPoll() {
	old := streamPollInterval
	streamPollInterval = time.Millisecond
	DeferCleanup(func() { streamPollInterval = old })
}

// startStream serves the stream request on its own goroutine and reports
// when the handler has returned, so a spec can prove it did.
func startStream(s *Server, req *http.Request) (<-chan struct{}, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Handler().ServeHTTP(rec, req)
	}()
	return done, rec
}

// awaitClosed waits for a started handler or signal to close and panics
// after 2s: a stream that ignores a cancellation or hangs fails its spec
// at once instead of at the suite timeout.
func awaitClosed(ch <-chan struct{}, what string) {
	guard := time.NewTimer(2 * time.Second)
	defer guard.Stop()
	select {
	case <-ch:
	case <-guard.C:
		panic(what)
	}
}

// doRequestWithLastEventID issues a request carrying the given Last-Event-ID
// header values the way a client's wire request arrives (canonical key);
// nil sends none.
func doRequestWithLastEventID(s *Server, target string, ids []string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for _, id := range ids {
		req.Header.Add("Last-Event-ID", id) // Add stores the canonical key, as the wire parser does
	}
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// readLinesUntil returns the stream's next non-blank lines until stop holds
// for one of them or the body ends.
func readLinesUntil(reader *bufio.Reader, stop func(string) bool) []string {
	var lines []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			return lines
		}
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			lines = append(lines, line)
		}
		if err != nil || stop(line) {
			return lines
		}
	}
}

// streamEvent1JSON/streamEvent2JSON pin the seeded events' wire bodies. An
// event frame is its id: line, naming the seq a client resumes from, then
// its data: line; the terminal status frame carries no id.
var (
	streamEvent1JSON   = `{"session_id":"01a1f000-0000-4000-8000-000000000001","seq":1,"created_at_utc":"2026-11-20T12:00:00Z","actor":"user","type":"turn.start","payload":{"task":"demo"},"payload_sha256":"9c2a"}`
	streamEvent2JSON   = `{"session_id":"01a1f000-0000-4000-8000-000000000001","seq":2,"created_at_utc":"2026-11-20T12:00:00Z","actor":"engine","type":"turn.end","payload":{"status":"completed"},"payload_sha256":"8d2b"}`
	streamStatusJSON   = `{"session_id":"` + streamID + `","status":"completed"}`
	streamEvent1Frame  = "id: 1\ndata: " + streamEvent1JSON + "\n\n"
	streamEvent2Frame  = "id: 2\ndata: " + streamEvent2JSON + "\n\n"
	streamTerminalJSON = "data: " + streamStatusJSON + "\n\n"
)

var _ = Describe("Events snapshot", func() {
	It("answers the ordered events past the cursor as the session-events array", func() {
		s, _ := streamServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events", "")
		must(schemaError("session-events", rec.Body.String()))
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK,
			`[` + streamEvent1JSON + `,` + streamEvent2JSON + `]`}))
	})

	It("returns only events after the after cursor", func() {
		s, _ := streamServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=1", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, `[` + streamEvent2JSON + `]`}))
	})

	It("answers 200 with the whole log for after=-1, since the log starts at seq 1", func() {
		s, _ := streamServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=-1", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK,
			`[` + streamEvent1JSON + `,` + streamEvent2JSON + `]`}))
	})

	It("answers 404 session_not_found for an unknown session", func() {
		s, f := streamServer()
		f.streamErr = errFakeMissing
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound,
			`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`}))
	})

	It("rejects a malformed after cursor with usage", func() {
		s, _ := streamServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=soon", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"after must be an integer"}`}))
	})

	It("ignores Last-Event-ID, which only the stream route reads", func() {
		s, _ := streamServer()
		rec := doRequestWithLastEventID(s, "/sessions/"+streamID+"/events", []string{"1"})
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK,
			`[` + streamEvent1JSON + `,` + streamEvent2JSON + `]`}))
	})
})

// allSeqs is the paging specs' log, 11 events seq 0-10: limit=5 leaves a
// second full page and a last short one.
var allSeqs = []int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

// pagedEvents is that log as events, one per seq of allSeqs.
func pagedEvents() []Event {
	stamp := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	events := make([]Event, 0, len(allSeqs))
	for _, seq := range allSeqs {
		events = append(events, Event{SessionID: streamID, Seq: seq, CreatedAt: stamp, Actor: "engine", Type: "turn.start",
			Payload: json.RawMessage(`{"n":` + strconv.FormatInt(seq, 10) + `}`), PayloadSHA: "9c2a"})
	}
	return events
}

// eventCalls counts the reads of a paging fake's two event ports.
type eventCalls struct{ after, page int }

// pagingServer wires the 11-event log to a paging EventsPage that serves the
// rows past the cursor up to limit, and counts the reads of both event ports,
// so a spec can tell which port answered and prove a refused limit reached
// neither.
func pagingServer() (*Server, *fakePorts, *eventCalls) {
	f := &fakePorts{streamEvents: pagedEvents()}
	p, calls := f.ports(), &eventCalls{}
	after := p.EventsAfter
	p.EventsAfter = func(ctx context.Context, id string, seq int64) ([]Event, error) {
		calls.after++
		return after(ctx, id, seq)
	}
	p.EventsPage = func(_ context.Context, _ string, seq int64, limit int) ([]Event, error) {
		calls.page++
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.streamErr != nil {
			return nil, f.streamErr
		}
		out := make([]Event, 0, limit)
		for _, e := range f.streamEvents {
			if e.Seq > seq {
				if out = append(out, e); len(out) == limit {
					break
				}
			}
		}
		return out, nil
	}
	return New(p), f, calls
}

// seqsOf decodes a session-events array and lists its seqs in wire order.
func seqsOf(body string) []int64 {
	var items []struct {
		Seq int64 `json:"seq"`
	}
	must(json.Unmarshal([]byte(body), &items))
	seqs := make([]int64, len(items))
	for i, item := range items {
		seqs[i] = item.Seq
	}
	return seqs
}

// The page port answers at most limit events past the cursor, each seq once
// and in order, so a client walks the log a page at a time. after is
// unchanged: absent means cursor 0, so seq 0 needs after=-1.
var _ = DescribeTable("Events snapshot pages",
	func(query string, want []int64) {
		s, _, _ := pagingServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events"+query, "")
		Expect(seqsOf(rec.Body.String())).To(Equal(want))
	},
	Entry("limit=5 after=-1 answers seq 0-4", "?after=-1&limit=5", allSeqs[:5]),
	Entry("limit=5 with after absent answers seq 1-5, the cursor 0 excluding seq 0", "?limit=5", allSeqs[1:6]),
	Entry("limit=5 after=4 answers seq 5-9", "?after=4&limit=5", allSeqs[5:10]),
	Entry("limit=5 after=9 answers the last event alone", "?after=9&limit=5", allSeqs[10:]),
	Entry("limit=1 after=-1 answers seq 0 alone", "?after=-1&limit=1", allSeqs[:1]),
	Entry("limit=1000 over 11 events answers all of them", "?after=-1&limit=1000", allSeqs),
)

// A limit is the client's choice, never a server default: no limit reads the
// whole log through the unbounded port exactly as before the limit existed.
var _ = Describe("Events snapshot limit", func() {
	It("validates a page against the session-events schema", func() {
		s, _, _ := pagingServer()
		Expect(schemaError("session-events", doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?limit=5", "").Body.String())).To(Succeed())
	})

	It("answers a page past the last seq as a bare empty array", func() {
		s, _, _ := pagingServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=10&limit=5", "")
		Expect(rec.Body.String()).To(Equal("[]"))
	})

	It("reads a page through the page port alone", func() {
		s, _, calls := pagingServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?limit=5", "")
		Expect(*calls).To(Equal(eventCalls{page: 1}))
	})

	It("answers a request without limit with the whole log", func() {
		s, _, _ := pagingServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=-1", "")
		Expect(seqsOf(rec.Body.String())).To(Equal(allSeqs))
	})

	It("reads a request without limit through the unbounded port, so no server-side default applies", func() {
		s, _, calls := pagingServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events", "")
		Expect(*calls).To(Equal(eventCalls{after: 1}))
	})

	// Unreachable through servePorts, which always wires EventsPage: the
	// route still answers a clear page instead of a nil-func panic.
	It("falls back to the unbounded port when EventsPage is not wired, without panicking", func() {
		s, f := streamServer()
		f.streamEvents = pagedEvents()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=-1&limit=5", "")
		Expect(seqsOf(rec.Body.String())).To(Equal(allSeqs))
	})

	It("maps a page port error for an unknown session onto 404 session_not_found", func() {
		s, f, _ := pagingServer()
		f.streamErr = errFakeMissing
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?limit=5", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound,
			`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`}))
	})

	It("writes nothing for a page read cancelled by a client disconnect", func() {
		s, f, _ := pagingServer()
		f.streamErr = context.Canceled
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+streamID+"/events?limit=5", nil).WithContext(ctx))
		Expect(rec.Body.String()).To(BeEmpty())
	})
})

// tailCall records one EventsTail call.
type tailCall struct {
	kind string
	n    int
}

// tailServer wires a fake EventsTail over the 11-event log that serves the
// last n events (of kind when set; every fake event is turn.start) and records
// each call, plus counts of the two other event ports.
func tailServer() (*Server, *[]tailCall, *eventCalls) {
	f := &fakePorts{streamEvents: pagedEvents()}
	p, calls, others := f.ports(), &[]tailCall{}, &eventCalls{}
	after := p.EventsAfter
	p.EventsAfter = func(ctx context.Context, id string, seq int64) ([]Event, error) {
		others.after++
		return after(ctx, id, seq)
	}
	p.EventsPage = func(context.Context, string, int64, int) ([]Event, error) {
		others.page++
		return nil, nil
	}
	p.EventsTail = func(_ context.Context, _, kind string, n int) ([]Event, error) {
		*calls = append(*calls, tailCall{kind, n})
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.streamErr != nil {
			return nil, f.streamErr
		}
		return slices.Clone(f.streamEvents[max(len(f.streamEvents)-n, 0):]), nil
	}
	return New(p), calls, others
}

var _ = Describe("Events tail", func() {
	It("answers the last events in order", func() {
		s, _, _ := tailServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=3", "")
		Expect(seqsOf(rec.Body.String())).To(Equal(allSeqs[8:]))
	})

	It("calls EventsTail with the count and an empty type", func() {
		s, calls, _ := tailServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=3", "")
		Expect(*calls).To(Equal([]tailCall{{"", 3}}))
	})

	It("passes the type filter", func() {
		s, calls, _ := tailServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=1&type=tool.call", "")
		Expect(*calls).To(Equal([]tailCall{{"tool.call", 1}}))
	})

	It("accepts the cap", func() {
		s, calls, _ := tailServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=1000", "")
		Expect(*calls).To(Equal([]tailCall{{"", 1000}}))
	})

	It("validates the answer against the session-events schema", func() {
		s, _, _ := tailServer()
		Expect(schemaError("session-events", doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=3", "").Body.String())).To(Succeed())
	})

	It("reads through the tail port alone", func() {
		s, _, others := tailServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=3", "")
		Expect(*others).To(Equal(eventCalls{}))
	})

	DescribeTable("refuses an invalid query with 400 usage",
		func(query string) {
			s, _, _ := tailServer()
			rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events"+query, "")
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
		},
		Entry("tail=0", "?tail=0"),
		Entry("tail=-1", "?tail=-1"),
		Entry("tail=x", "?tail=x"),
		Entry("tail empty", "?tail="),
		Entry("tail=1001", "?tail=1001"),
		Entry("tail given twice", "?tail=1&tail=2"),
		Entry("tail with after", "?tail=3&after=1"),
		Entry("tail with limit", "?tail=3&limit=2"),
		Entry("type without tail", "?type=tool.call"),
		Entry("a type with a space", "?tail=1&type=Bad%20Type"),
		Entry("an empty type", "?tail=1&type="),
		Entry("a 65 character type", "?tail=1&type="+strings.Repeat("a", 65)),
		Entry("type given twice", "?tail=1&type=a&type=b"),
	)

	DescribeTable("makes no port call for an invalid query",
		func(query string) {
			s, calls, others := tailServer()
			doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events"+query, "")
			Expect([]int{len(*calls), others.after, others.page}).To(Equal([]int{0, 0, 0}))
		},
		Entry("tail=0", "?tail=0"),
		Entry("tail=-1", "?tail=-1"),
		Entry("tail=x", "?tail=x"),
		Entry("tail=1001", "?tail=1001"),
		Entry("tail with after", "?tail=3&after=1"),
		Entry("tail with limit", "?tail=3&limit=2"),
		Entry("type without tail", "?type=tool.call"),
		Entry("a type with a space", "?tail=1&type=Bad%20Type"),
	)

	It("accepts a 64 character type", func() {
		s, calls, _ := tailServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=1&type="+strings.Repeat("a", 64), "")
		Expect(*calls).To(HaveLen(1))
	})

	It("answers 400 usage when EventsTail is not wired, without panicking", func() {
		s, f := streamServer()
		f.streamEvents = pagedEvents()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=3", "")
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("maps an EventsTail error onto the plain route's answer", func() {
		s, _, _ := tailServer()
		s.ports.EventsTail = func(context.Context, string, string, int) ([]Event, error) { return nil, errFakeMissing }
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?tail=3", "")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})

	It("leaves a request without tail on the unbounded port", func() {
		s, _, others := tailServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=-1", "")
		Expect(*others).To(Equal(eventCalls{after: 1}))
	})

	It("leaves a request with limit on the page port", func() {
		s, _, others := tailServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?limit=5", "")
		Expect(*others).To(Equal(eventCalls{page: 1}))
	})
})

var _ = Describe("Events SSE stream", func() {
	It("emits the seeded events in order as id-framed SSE frames", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream", "")
		Expect([]string{rec.Header().Get("Content-Type"), rec.Body.String()}).To(Equal([]string{"text/event-stream",
			streamEvent1Frame + streamEvent2Frame + streamTerminalJSON}))
	})

	It("streams the whole log for after=-1, since the log starts at seq 1", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream?after=-1", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK,
			streamEvent1Frame + streamEvent2Frame + streamTerminalJSON}))
	})

	It("ends the stream with a terminal status frame", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream?after=2", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, streamTerminalJSON}))
	})

	It("resumes after the after cursor, repeating or skipping no event", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream?after=1", "")
		Expect(rec.Body.String()).To(Equal(streamEvent2Frame + streamTerminalJSON))
	})

	// The stream follows the log, so it must stay unbounded: with 11 events
	// and after=0 it frames all ten past the cursor, not the five limit names.
	It("ignores limit, streaming every frame as before", func() {
		s, f := streamServer()
		f.streamEvents = pagedEvents()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream?after=0&limit=5", "")
		Expect(strings.Count(rec.Body.String(), "id: ")).To(Equal(len(allSeqs)-1), "the stream applied the limit")
	})

	It("resumes from Last-Event-ID when no after cursor is given", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequestWithLastEventID(s, "/sessions/"+streamID+"/events/stream", []string{"1"})
		Expect(rec.Body.String()).To(Equal(streamEvent2Frame + streamTerminalJSON))
	})

	It("accepts Last-Event-ID and after naming the same position", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequestWithLastEventID(s, "/sessions/"+streamID+"/events/stream?after=1", []string{"1"})
		Expect(rec.Body.String()).To(Equal(streamEvent2Frame + streamTerminalJSON))
	})

	It("rejects Last-Event-ID naming another position than after with conflicting cursors", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequestWithLastEventID(s, "/sessions/"+streamID+"/events/stream?after=2", []string{"1"})
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"conflicting cursors"}`}))
	})

	It("serves a client that reads only data: lines the same frames in the same order", func() {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream", "")
		Expect(dataFrames(rec.Body.String())).To(Equal([]string{streamEvent1JSON, streamEvent2JSON, streamStatusJSON}))
	})

	It("resumes from a Last-Event-ID sent over the wire", func() {
		s, f := streamServer()
		f.setStatus("completed") // the stream ends by itself once the frames went out
		ts := httptest.NewServer(s.Handler())
		DeferCleanup(ts.Close)
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/sessions/"+streamID+"/events/stream", nil)
		must(err)
		req.Header.Set("Last-Event-ID", "1")
		resp, err := http.DefaultClient.Do(req)
		must(err)
		DeferCleanup(func() { _ = resp.Body.Close() })
		body, err := io.ReadAll(resp.Body)
		must(err)
		Expect(string(body)).To(Equal(streamEvent2Frame + streamTerminalJSON))
	})

	It("keeps streaming a reopened (active) session: no status frame before the client leaves", func() {
		shrinkPoll()
		s, _ := streamServer()
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+streamID+"/events/stream", nil).WithContext(ctx))
		Expect(dataFrames(rec.Body.String())).To(Equal([]string{streamEvent1JSON, streamEvent2JSON}))
	})

	It("streams events that arrive across polls before terminal", func() {
		shrinkPoll()
		s, f := streamServer()
		f.mu.Lock()
		f.deferEvents = 1 // first poll answers empty: the event lands across polls
		f.streamEvents = []Event{{SessionID: streamID, Seq: 1, CreatedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), Actor: "user",
			Type: "turn.start", Payload: json.RawMessage(`{"task":"demo"}`), PayloadSHA: "9c2a"}}
		f.streamStatus = "completed"
		f.mu.Unlock()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream", "")
		Expect(rec.Body.String()).To(SatisfyAll(
			ContainSubstring(`"seq":1`),
			MatchRegexp(`(?s)"seq":1.*"status":"completed"`)))
	})

	It("frames events committed with the terminal status between two reads", func() {
		shrinkPoll()
		s, f := streamServer()
		f.onEvents = func() {
			f.onEvents = nil
			f.streamEvents = append(f.streamEvents, Event{SessionID: streamID, Seq: 3, Actor: "engine",
				Type: "session.cancelled", Payload: json.RawMessage(`{}`), PayloadSHA: "7e1c"})
			f.streamStatus = "cancelled"
		}
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream", "")
		Expect(rec.Body.String()).To(MatchRegexp(`(?s)"seq":3.*"status":"cancelled"`))
	})

	It("applies the token middleware", func() {
		s, _ := streamServer()
		unauth := *New(s.ports)
		unauth.token = "s3cret"
		rec := doRequest(&unauth, http.MethodGet, "/sessions/"+streamID+"/events/stream", "wrong")
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
	})

	It("returns and stops its wait timer when the request is cancelled mid-stream", func() {
		oldPoll, oldBeat, oldNew := streamPollInterval, streamHeartbeatInterval, streamNewTimer
		streamPollInterval, streamHeartbeatInterval = time.Hour, time.Hour // a timer left running would outlive the spec
		var timer *time.Timer
		streamNewTimer = func(d time.Duration) *time.Timer { // the spec holds the handler's timer
			timer = time.NewTimer(d)
			return timer
		}
		DeferCleanup(func() { streamPollInterval, streamHeartbeatInterval, streamNewTimer = oldPoll, oldBeat, oldNew })
		s, f := streamServer()
		inLoop := make(chan struct{})
		f.onEvents = func() { // runs under the fake's lock after the first poll read
			f.onEvents = nil
			close(inLoop)
		}
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		req := httptest.NewRequest(http.MethodGet, "/sessions/"+streamID+"/events/stream", nil).WithContext(ctx)
		done, _ := startStream(s, req)
		awaitClosed(inLoop, "stream handler never reached its poll loop")
		cancel()
		awaitClosed(done, "stream handler ignored the request cancellation")
		Expect(timer.Stop()).To(BeFalse(), "the cancelled stream left its wait timer running")
	})

	It("writes the keep-alive comment on a quiet stream without advancing the cursor", func() {
		resp, f, _ := openQuietStream(5 * time.Millisecond)
		reader := bufio.NewReader(resp.Body)
		read := readLinesUntil(reader, func(line string) bool { return line == streamHeartbeatLine })
		f.mu.Lock() // the event lands after the heartbeat, as a real commit would
		f.streamEvents = slices.Clone(seededStreamEvents)
		f.mu.Unlock()
		read = append(read, readLinesUntil(reader, func(line string) bool { return strings.HasPrefix(line, "data: ") })...)
		Expect(strings.Join(read, "\n")).To(MatchRegexp(`^(: keep-alive\n)+id: 1\ndata: ` + regexp.QuoteMeta(streamEvent1JSON) + `$`))
	})

	It("sends no keep-alive before the heartbeat window has nearly elapsed", func() {
		resp, _, cancel := openQuietStream(100 * time.Millisecond) // polled every millisecond, yet nothing may go out early
		lines, readerDone := make(chan string, 16), make(chan struct{})
		go func() { // forwards whatever the stream writes; never blocks on a full channel
			defer close(readerDone)
			reader := bufio.NewReader(resp.Body)
			for {
				line, err := reader.ReadString('\n')
				if line = strings.TrimRight(line, "\r\n"); line != "" {
					select {
					case lines <- line:
					default:
					}
				}
				if err != nil {
					return
				}
			}
		}()
		Consistently(lines).WithTimeout(60 * time.Millisecond).WithPolling(5 * time.Millisecond).ShouldNot(Receive())
		cancel()
		awaitClosed(readerDone, "the stream reader ignored the request cancellation")
	})
})

// A failed poll after the header ends the stream with one error frame, never
// a hang: the frame holds the {code,message} body the snapshot route renders
// for the same error through writeError, and a disconnect adds nothing.
var _ = DescribeTable("Events stream poll failure after frames",
	func(err error) {
		shrinkPoll()
		s, f := streamServer()
		f.streamErr = err
		plain := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events", "")
		f.streamErr = nil
		f.onEvents = func() { // runs under the fake's lock after the first events read
			f.onEvents = nil
			f.streamErr = err
		}
		done, rec := startStream(s, httptest.NewRequest(http.MethodGet, "/sessions/"+streamID+"/events/stream", nil))
		awaitClosed(done, "the failed poll left the stream hanging")
		want := streamEvent1Frame + streamEvent2Frame
		if plain.Body.Len() > 0 {
			want += "data: " + plain.Body.String() + "\n\n"
		}
		Expect(rec.Body.String()).To(Equal(want))
	},
	Entry("an unmapped error is internal", errFakeUnmapped),
	Entry("an unknown session is session_not_found", errFakeMissing),
	Entry("a shutdown cancellation is unavailable", errShuttingDown),
	Entry("a client disconnect writes nothing", errClientGone),
)

// The mandatory pin of RUN-D7 condition 4: a poll that fails with a durable job code ends the stream with the
// constant message the job routes answer (jobs.go), never the port error's text, which here carries a host name,
// a pid and the unlock command. The frame need not equal the snapshot route's body for the same error: the
// existing routes answer a port's text as before (REQ-RUN-05).
var _ = DescribeTable("Events stream poll failure with a job code",
	func(portErr error, body string) {
		shrinkPoll()
		s, f := streamServer()
		f.streamErr = portErr
		done, rec := startStream(s, httptest.NewRequest(http.MethodGet, "/sessions/"+streamID+"/events/stream", nil))
		awaitClosed(done, "the failed poll left the stream hanging")
		Expect(rec.Body.String()).To(Equal("data: " + body + "\n\n"))
	},
	Entry("a session_busy holder carrying a host and a pid is the constant message", errFakeBusy, busyBody),
	Entry("a cap refusal is the constant message", errFakeCap, capBody),
)

// openQuietStream starts the follow handler over a real listener with a log
// that never produces a frame and the heartbeat interval shrunk to beat, so
// a returned response proves the headers were flushed before any frame and
// a quiet stream shows its heartbeat; cancel ends the request and the stream
// is closed on cleanup.
func openQuietStream(beat time.Duration) (*http.Response, *fakePorts, context.CancelFunc) {
	shrinkPoll()
	old := streamHeartbeatInterval
	streamHeartbeatInterval = beat
	DeferCleanup(func() { streamHeartbeatInterval = old })
	s, f := streamServer()
	f.streamEvents = nil
	handler := s.Handler()
	returned := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(returned)
		handler.ServeHTTP(w, r)
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	DeferCleanup(func() {
		cancel()
		// Close waits for the handler, so a handler that ignores the cancel
		// would hang the suite: require it returned, and only then close (a
		// failure skips Close, leaking the handler but not hanging).
		select {
		case <-returned:
			ts.Close()
		case <-time.After(2 * time.Second):
			panic("stream handler ignored the request cancellation")
		}
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/sessions/"+streamID+"/events/stream", nil)
	if err != nil {
		panic(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	DeferCleanup(func() { _ = resp.Body.Close() })
	return resp, f, cancel
}

var _ = Describe("Events SSE headers", func() {
	It("sets the event-stream content type before any frame", func() {
		resp, _, _ := openQuietStream(15 * time.Second)
		Expect(resp.Header.Get("Content-Type")).To(Equal("text/event-stream"))
	})

	It("disables caching before any frame", func() {
		resp, _, _ := openQuietStream(15 * time.Second)
		Expect(resp.Header.Get("Cache-Control")).To(Equal("no-cache"))
	})
})

// The session is completed, so a stream that wrongly accepted the cursor would
// end and fail the assertion at once instead of polling until the suite timeout.
var _ = DescribeTable("Events after cursor",
	func(path, message string) {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+path, "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"` + message + `"}`}))
	},
	Entry("events unparseable cursor", "/events?after=%zz", "invalid query string"),
	Entry("events unparseable other key", "/events?after=1&x=%zz", "invalid query string"),
	Entry("events empty value", "/events?after=", "after must be an integer"),
	Entry("events non-integer", "/events?after=abc", "after must be an integer"),
	Entry("events repeated cursor", "/events?after=1&after=2", "after must be given once"),
	Entry("stream unparseable cursor", "/events/stream?after=%zz", "invalid query string"),
	Entry("stream empty value", "/events/stream?after=", "after must be an integer"),
	Entry("stream repeated cursor", "/events/stream?after=1&after=2", "after must be given once"),
)

// A bad limit is rejected, never clamped: each is 400 usage naming the rule,
// and it reaches no port. Each refusal is one spec per facet.
var _ = DescribeTable("Events snapshot refuses a bad limit",
	func(query, message string) {
		s, _, _ := pagingServer()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?"+query, "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"` + message + `"}`}))
	},
	Entry("limit-zero", "limit=0", "limit must be between 1 and 1000"),
	Entry("limit-negative", "limit=-1", "limit must be between 1 and 1000"),
	Entry("limit-non-numeric", "limit=abc", "limit must be an integer"),
	Entry("limit-empty", "limit=", "limit must be an integer"),
	Entry("limit-over-cap", "limit=1001", "limit must be between 1 and 1000"),
	Entry("limit-overflow", "limit=9223372036854775808", "limit must be an integer"),
	Entry("limit-repeated", "limit=5&limit=6", "limit must be given once"),
)

var _ = DescribeTable("Events snapshot refuses a bad limit before any port call",
	func(query string) {
		s, _, calls := pagingServer()
		doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?"+query, "")
		Expect(*calls).To(Equal(eventCalls{}))
	},
	Entry("limit-zero", "limit=0"),
	Entry("limit-negative", "limit=-1"),
	Entry("limit-non-numeric", "limit=abc"),
	Entry("limit-empty", "limit="),
	Entry("limit-over-cap", "limit=1001"),
	Entry("limit-overflow", "limit=9223372036854775808"),
	Entry("limit-repeated", "limit=5&limit=6"),
)

// A malformed Last-Event-ID is refused as a plain JSON usage error: the
// stream's own headers were never written.
var _ = DescribeTable("Events stream malformed Last-Event-ID",
	func(ids []string, message string) {
		s, f := streamServer()
		f.setStatus("completed")
		rec := doRequestWithLastEventID(s, "/sessions/"+streamID+"/events/stream", ids)
		Expect([]string{strconv.Itoa(rec.Code), rec.Result().Header.Get("Content-Type"), rec.Body.String()}).
			To(Equal([]string{strconv.Itoa(http.StatusBadRequest), "application/json",
				`{"code":"usage","message":"` + message + `"}`}))
	},
	Entry("negative", []string{"-1"}, "Last-Event-ID must be a non-negative integer"),
	Entry("non-numeric", []string{"soon"}, "Last-Event-ID must be a non-negative integer"),
	Entry("empty", []string{""}, "Last-Event-ID must be a non-negative integer"),
	Entry("int64 overflow", []string{"9223372036854775808"}, "Last-Event-ID must be a non-negative integer"),
	Entry("given more than once", []string{"1", "2"}, "Last-Event-ID must be given once"),
)

var _ = Describe("Events carrying a context.compacted event", func() {
	const compactedJSON = `{"session_id":"` + streamID + `","seq":3,"created_at_utc":"2026-11-20T12:00:00Z","actor":"engine",` +
		`"type":"context.compacted","payload":{"first_kept_seq":2,"model":"m","reason":"auto","summary":"SUM",` +
		`"tokens_after":300,"tokens_before":900},"payload_sha256":"5d3e"}`
	seed := func() (*Server, *fakePorts) {
		s, f := streamServer()
		f.streamEvents = append(f.streamEvents, Event{SessionID: streamID, Seq: 3,
			CreatedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), Actor: "engine", Type: "context.compacted",
			Payload: json.RawMessage(`{"first_kept_seq":2,"model":"m","reason":"auto","summary":"SUM",` +
				`"tokens_after":300,"tokens_before":900}`), PayloadSHA: "5d3e"})
		return s, f
	}

	It("lists it in the snapshot like any other type", func() {
		s, _ := seed()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events?after=2", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, `[` + compactedJSON + `]`}))
	})

	It("validates the snapshot against the session-events schema", func() {
		s, _ := seed()
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events", "")
		Expect(schemaError("session-events", rec.Body.String())).To(Succeed())
	})

	It("carries it in the follow stream as an id-framed data frame", func() {
		s, f := seed()
		f.setStatus("completed")
		rec := doRequest(s, http.MethodGet, "/sessions/"+streamID+"/events/stream?after=2", "")
		Expect(rec.Body.String()).To(Equal("id: 3\ndata: " + compactedJSON + "\n\n" + streamTerminalJSON))
	})
})
