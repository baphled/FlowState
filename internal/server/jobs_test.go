// The durable job routes of PLAN-RUN-001 R1c.1 through Handler() against the fake ports: the start and list
// routes of jobs.go, the job body of the cancel route (writes.go) and the transport conditions of the RUN-D7
// security review (conditions 2, 3, 4 and 7).

package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// jobID is the sample fake's job, which the server generated (it differs from the session id); jobPath and
// jobCancelPath are its session's job and cancel routes.
const (
	jobID         = "01a1f000-0000-4000-8000-00000000000b"
	jobPath       = "/sessions/" + streamID + "/jobs"
	jobCancelPath = "/sessions/" + streamID + "/cancel"
)

// jobCancelJSON is the session row the cancel port answers once the job's end is recorded: closedJSON a second
// later, so a spec can tell a job cancel from a whole-session cancel.
var jobCancelJSON = strings.Replace(closedJSON, `"updated_at_utc":"2026-11-20T12:00:00Z"`, `"updated_at_utc":"2026-11-20T12:00:01Z"`, 1)

// jobJSON is the accepted job in the session-job wire shape and jobsJSON the one-item session-jobs array.
const (
	jobJSON  = `{"job_id":"` + jobID + `","session_id":"` + streamID + `","command_id":"c1","state":"accepted","cursor":2}`
	jobsJSON = `[` + jobJSON + `]`
)

// The constant bodies of the durable job codes (RUN-D7 conditions 2 to 4), pinned as literals rather than read
// from the transport's table, so a changed text fails the specs that expect one.
const (
	jobNotFoundBody = `{"code":"job_not_found","message":"job_not_found: no job of this session has that id"}`
	conflictBody    = `{"code":"command_conflict","message":"command_conflict: command_id already accepted with a different payload"}`
	busyBody        = `{"code":"session_busy","message":"session_busy: a run or job already holds this session"}`
	capBody         = `{"code":"job_cap_reached","message":"job_cap_reached: too many jobs are running; retry when one has finished"}`
)

// unavailableBody is the 503 of a port closing with ErrServeClosing, and unwiredBody the 500 of an unwired job port.
const (
	unavailableBody = `{"code":"unavailable","message":"server is shutting down"}`
	unwiredBody     = `{"code":"internal","message":"job port not wired"}`
)

// jsonType is the Content-Type a client sends a job body with, and formType a form POST's.
var (
	jsonType = map[string]string{"Content-Type": "application/json"}
	formType = map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
)

// jobRequest builds a request carrying body and headers, as a client sends a job route its JSON.
func jobRequest(method, target, body string, headers map[string]string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	return req
}

// doWith serves the request through Handler() and records the answer.
func doWith(s *Server, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, jobRequest(method, target, body, headers))
	return rec
}

// unwired builds the sample server through New() with the named job port left nil.
func unwired(drop func(*Ports)) *Server {
	_, f := sampleServer()
	p := f.ports()
	drop(&p)
	return New(p)
}

// siteType is jsonType under the given Sec-Fetch-Site, the header a browser sends with a request.
func siteType(site string) map[string]string {
	return map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": site}
}

var _ = Describe("Job start route", func() {
	var (
		s *Server
		f *fakePorts
	)

	BeforeEach(func() {
		s, f = sampleServer()
	})

	DescribeTable("answers 202 with the accepted job",
		func(contentType string) {
			rec := doWith(s, http.MethodPost, jobPath, `{"command_id":"c1"}`, map[string]string{"Content-Type": contentType})
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusAccepted, jobJSON}))
		},
		Entry("for application/json", "application/json"),
		Entry("for application/json with a charset", "application/json; charset=utf-8"),
	)

	It("returns the body validating against schemas/http.json session-job", func() {
		rec := doWith(s, http.MethodPost, jobPath, `{"command_id":"c1"}`, jsonType)
		Expect(validateJSON("session-job", rec.Body.String(), schemaValidator(readHTTPSchema()))).NotTo(HaveOccurred())
	})

	DescribeTable("passes the strictly decoded body to the start port as the typed command",
		func(body string, want JobCommand) {
			doWith(s, http.MethodPost, jobPath, body, jsonType)
			Expect(f.started).To(Equal(jobStart{id: streamID, cmd: want}))
		},
		Entry("with every member", `{"command_id":"c1","message":"hi","budget":5,"max_tokens":9,"max_turns":3}`,
			JobCommand{CommandID: "c1", Message: "hi", Budget: 5, MaxTokens: 9, MaxTurns: 3}),
		Entry("with a missing optional member as the zero value", `{"command_id":"c1"}`, JobCommand{CommandID: "c1"}),
		Entry("with a swarm", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":9}}`,
			JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: "/w/m.yaml", Budget: 9}}),
		Entry("with a swarm missing its budget as the zero value", `{"command_id":"c1","swarm":{"path":"/w/m.yaml"}}`,
			JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: "/w/m.yaml"}}),
	)

	DescribeTable("refuses a body that is not application/json",
		func(contentType string) {
			rec := doWith(s, http.MethodPost, jobPath, `{"command_id":"c1"}`, map[string]string{"Content-Type": contentType})
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"Content-Type must be application/json"}`}))
		},
		Entry("text/plain", "text/plain"),
		Entry("a form body", "application/x-www-form-urlencoded"),
		Entry("a missing content type", ""),
	)

	DescribeTable("refuses a cross-site or same-site request while no token is configured",
		func(site string) {
			rec := doWith(s, http.MethodPost, jobPath, `{"command_id":"c1"}`, siteType(site))
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"cross-site and same-site requests are refused without a bearer token"}`}))
		},
		Entry("cross-site", "cross-site"),
		Entry("same-site", "same-site"),
	)

	DescribeTable("accepts a request whose site a browser may send unsolicited",
		func(site string) {
			headers := jsonType
			if site != "" {
				headers = siteType(site)
			}
			rec := doWith(s, http.MethodPost, jobPath, `{"command_id":"c1"}`, headers)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusAccepted, jobJSON}))
		},
		Entry("same-origin", "same-origin"),
		Entry("none, a typed URL", "none"),
		Entry("with no site header, a non-browser client", ""),
	)

	DescribeTable("accepts a cross-site or same-site request when a token is configured",
		func(site string) {
			must(os.Setenv(TokenEnv, "s3cret"))
			DeferCleanup(os.Unsetenv, TokenEnv)
			live, _ := sampleServer() // New reads the token at construction
			headers := siteType(site)
			headers["Authorization"] = "Bearer s3cret"
			rec := doWith(live, http.MethodPost, jobPath, `{"command_id":"c1"}`, headers)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusAccepted, jobJSON}))
		},
		Entry("cross-site", "cross-site"),
		Entry("same-site", "same-site"),
	)

	DescribeTable("answers 400 usage for a body the schema refuses",
		func(body string) {
			rec := doWith(s, http.MethodPost, jobPath, body, jsonType)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"invalid job body"}`}))
		},
		Entry("a null command_id", `{"command_id":null}`),
		Entry("a null optional member", `{"command_id":"c1","budget":null}`),
		Entry("a wrong-case member", `{"Command_ID":"c1"}`),
		Entry("a repeated member", `{"command_id":"c1","command_id":"c2"}`),
		Entry("a client-chosen job_id", `{"command_id":"c1","job_id":"`+jobID+`"}`),
		Entry("a member of the wrong type", `{"command_id":1}`),
		Entry("a body that is not an object", `["c1"]`),
		Entry("a malformed body", `{"command_id":`),
		Entry("data after the object", `{"command_id":"c1"} {}`),
		Entry("no body", ``),
		Entry("a swarm with a message", `{"command_id":"c1","message":"hi","swarm":{"path":"/w/m.yaml","budget":9}}`),
		Entry("a swarm with an empty message", `{"command_id":"c1","message":"","swarm":{"path":"/w/m.yaml","budget":9}}`),
		Entry("a null swarm", `{"command_id":"c1","swarm":null}`),
		Entry("a swarm that is not an object", `{"command_id":"c1","swarm":"/w/m.yaml"}`),
		Entry("a swarm with an unknown member", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":9,"gates":[]}}`),
		Entry("a swarm with a wrong-case member", `{"command_id":"c1","swarm":{"Path":"/w/m.yaml","budget":9}}`),
		Entry("a swarm with a repeated member", `{"command_id":"c1","swarm":{"path":"/a","path":"/b","budget":9}}`),
		Entry("a swarm with a null member", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":null}}`),
		Entry("a swarm with a member of the wrong type", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":"9"}}`),
	)

	DescribeTable("starts no job for a request it refuses",
		func(body string, headers map[string]string) {
			doWith(s, http.MethodPost, jobPath, body, headers)
			Expect(f.portCalls).To(BeEmpty())
		},
		Entry("a null member", `{"command_id":null}`, jsonType),
		Entry("a wrong-case member", `{"Command_ID":"c1"}`, jsonType),
		Entry("a repeated member", `{"command_id":"c1","command_id":"c2"}`, jsonType),
		Entry("a swarm with a message", `{"command_id":"c1","message":"hi","swarm":{"path":"/w/m.yaml","budget":9}}`, jsonType),
		Entry("a swarm with an unknown member", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":9,"x":1}}`, jsonType),
		Entry("a text/plain body", `{"command_id":"c1"}`, formType),
		Entry("a cross-site request", `{"command_id":"c1"}`, siteType("cross-site")),
	)

	DescribeTable("answers a job port's refusal with its constant body",
		func(portErr error, status int, body string) {
			f.jobErr = portErr
			rec := doWith(s, http.MethodPost, jobPath, `{"command_id":"c1"}`, jsonType)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{status, body}))
		},
		Entry("command_conflict, whatever the port's text carries", errFakeConflict, http.StatusConflict, conflictBody),
		Entry("session_busy, whatever the port's text carries", errFakeBusy, http.StatusConflict, busyBody),
		Entry("job_cap_reached as 429", errFakeCap, http.StatusTooManyRequests, capBody),
		Entry("an unknown session with the port's own text", errFakeMissing, http.StatusNotFound,
			`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`),
		Entry("an invalid command as 400 usage", errFakeUsage, http.StatusBadRequest, `{"code":"usage","message":"usage: unknown status"}`),
	)

	DescribeTable("carries nothing the port's text may hold for a job code",
		func(portErr error, leak string) {
			f.jobErr = portErr
			rec := doWith(s, http.MethodPost, jobPath, `{"command_id":"c1"}`, jsonType)
			Expect(rec.Body.String()).NotTo(ContainSubstring(leak))
		},
		Entry("the busy holder's host name", errFakeBusy, "workstation-42"),
		Entry("the busy holder's pid", errFakeBusy, "4242"),
		Entry("the busy holder's unlock command", errFakeBusy, "session unlock"),
		Entry("the busy holder's owner", errFakeBusy, "owner agent"),
		Entry("the cap's host name", errFakeCap, "workstation-42"),
		Entry("the cap's pids", errFakeCap, "pids 11"),
		Entry("the conflict's stored payload", errFakeConflict, "the first task"),
		Entry("the conflict's stored digest", errFakeConflict, "9f2a7c31"),
		Entry("the conflict's request digest", errFakeConflict, "5bd0ee11"),
	)

	DescribeTable("answers an over-limit body as usage naming the limit",
		func(method, target, prefix string) {
			rec := doWith(s, method, target, prefix+strings.Repeat("a", 2<<20)+`"}`, jsonType)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"request body exceeds the 1048576 byte limit"}`}))
		},
		Entry("starting a job", http.MethodPost, jobPath, `{"message":"`),
		Entry("cancelling a job", http.MethodPost, jobCancelPath, `{"job_id":"`),
	)
})

var _ = Describe("Job list route", func() {
	var (
		s *Server
		f *fakePorts
	)

	BeforeEach(func() {
		s, f = sampleServer()
	})

	It("answers 200 with the session's jobs in the session-jobs shape", func() {
		rec := doWith(s, http.MethodGet, jobPath, "", nil)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, jobsJSON}))
	})

	It("returns the body validating against schemas/http.json session-jobs", func() {
		rec := doWith(s, http.MethodGet, jobPath, "", nil)
		Expect(validateJSON("session-jobs", rec.Body.String(), schemaValidator(readHTTPSchema()))).NotTo(HaveOccurred())
	})

	It("answers the jobs in the port's order, oldest first", func() {
		f.jobs = append(f.jobs, Job{JobID: "01a1f000-0000-4000-8000-00000000000c", SessionID: streamID, CommandID: "c2",
			State: "completed", Cursor: 9})
		rec := doWith(s, http.MethodGet, jobPath, "", nil)
		Expect(rec.Body.String()).To(Equal(`[` + jobJSON + `,{"job_id":"01a1f000-0000-4000-8000-00000000000c",` +
			`"session_id":"` + streamID + `","command_id":"c2","state":"completed","cursor":9}]`))
	})

	It("answers an empty array, never null, for a session without jobs", func() {
		f.jobs = nil
		rec := doWith(s, http.MethodGet, jobPath, "", nil)
		Expect(rec.Body.String()).To(Equal(`[]`))
	})

	It("answers an unknown session with 404 session_not_found and the port's own text", func() {
		f.jobErr = errFakeMissing
		rec := doWith(s, http.MethodGet, jobPath, "", nil)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound,
			`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`}))
	})

	It("rejects a method the route does not serve with 405 usage", func() {
		rec := doWith(s, http.MethodPut, jobPath, "", nil)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusMethodNotAllowed, methodNotAllowedBody}))
	})
})

var _ = Describe("Job cancel body", func() {
	var (
		s *Server
		f *fakePorts
	)

	BeforeEach(func() {
		s, f = sampleServer()
	})

	It("cancels the named job of the path session and answers the session row", func() {
		rec := doWith(s, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`, jsonType)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, jobCancelJSON}))
	})

	It("asks only the cancel port, naming the path session and the job", func() {
		doWith(s, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`, jsonType)
		Expect(f.portCalls).To(Equal([]string{"cancel job " + streamID + " " + jobID}))
	})

	It("answers a foreign job and an unknown job byte for byte alike", func() {
		f.jobErr = errFakeJobForeign
		foreign := doWith(s, http.MethodPost, jobCancelPath, `{"job_id":"02b1f000-0000-4000-8000-00000000000b"}`, jsonType)
		f.jobErr = errFakeJobUnknown
		unknown := doWith(s, http.MethodPost, jobCancelPath, `{"job_id":"03c1f000-0000-4000-8000-00000000000b"}`, jsonType)
		Expect([2]reply{{foreign.Code, foreign.Body.String()}, {unknown.Code, unknown.Body.String()}}).
			To(Equal([2]reply{{http.StatusNotFound, jobNotFoundBody}, {http.StatusNotFound, jobNotFoundBody}}))
	})

	DescribeTable("answers a job the path session does not hold with the constant 404",
		func(portErr error) {
			f.jobErr = portErr
			rec := doWith(s, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`, jsonType)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound, jobNotFoundBody}))
		},
		Entry("a job of another session, whatever the port's text says", errFakeJobForeign),
		Entry("an unknown job", errFakeJobUnknown),
	)

	It("makes no further port call for a denied cancel", func() {
		f.jobErr = errFakeJobForeign
		doWith(s, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`, jsonType)
		Expect(f.portCalls).To(Equal([]string{"cancel job " + streamID + " " + jobID}))
	})

	DescribeTable("refuses a present job_id that is no job id",
		func(body, message string) {
			rec := doWith(s, http.MethodPost, jobCancelPath, body, jsonType)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest, `{"code":"usage","message":"` + message + `"}`}))
		},
		Entry("an empty string", `{"job_id":""}`, "job_id must be a non-empty string"),
		Entry("null", `{"job_id":null}`, "invalid cancel body"),
		Entry("a number", `{"job_id":7}`, "job_id must be a non-empty string"),
	)

	DescribeTable("refuses a cancel body that is not one exactly named job_id",
		func(body string) {
			rec := doWith(s, http.MethodPost, jobCancelPath, body, jsonType)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"invalid cancel body"}`}))
		},
		Entry("a wrong-case member", `{"Job_ID":"`+jobID+`"}`),
		Entry("a repeated member", `{"job_id":"a","job_id":"b"}`),
		Entry("an unknown member", `{"job":"`+jobID+`"}`),
		Entry("a body that is not an object", `"`+jobID+`"`),
		Entry("a malformed body", `{"job_id":`),
		Entry("data after the object", `{"job_id":"`+jobID+`"} {}`),
	)

	DescribeTable("cancels nothing for a body it refuses",
		func(body string, headers map[string]string) {
			doWith(s, http.MethodPost, jobCancelPath, body, headers)
			Expect(f.portCalls).To(BeEmpty())
		},
		Entry("an empty job_id", `{"job_id":""}`, jsonType),
		Entry("a wrong-case member", `{"Job_ID":"`+jobID+`"}`, jsonType),
		Entry("a repeated member", `{"job_id":"a","job_id":""}`, jsonType),
		Entry("a non-JSON body", `job_id=`+jobID, formType),
		Entry("a text/plain body naming a job", `{"job_id":"`+jobID+`"}`, map[string]string{"Content-Type": "text/plain"}),
		Entry("a cross-site request", `{"job_id":"`+jobID+`"}`, siteType("cross-site")),
	)

	DescribeTable("answers 400 usage for a body that is not the JSON job body",
		func(body string, headers map[string]string, message string) {
			rec := doWith(s, http.MethodPost, jobCancelPath, body, headers)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest, `{"code":"usage","message":"` + message + `"}`}))
		},
		Entry("text/plain naming a job", `{"job_id":"`+jobID+`"}`, map[string]string{"Content-Type": "text/plain"},
			"Content-Type must be application/json"),
		Entry("a non-JSON body under the JSON content type", `job_id=`+jobID, jsonType, "invalid cancel body"),
		Entry("a cross-site request", `{"job_id":"`+jobID+`"}`, siteType("cross-site"),
			"cross-site and same-site requests are refused without a bearer token"),
		Entry("a same-site request", `{"job_id":"`+jobID+`"}`, siteType("same-site"),
			"cross-site and same-site requests are refused without a bearer token"),
	)

	It("accepts a cross-site job cancel when a token is configured", func() {
		must(os.Setenv(TokenEnv, "s3cret"))
		DeferCleanup(os.Unsetenv, TokenEnv)
		live, _ := sampleServer() // New reads the token at construction
		headers := siteType("cross-site")
		headers["Authorization"] = "Bearer s3cret"
		rec := doWith(live, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`, headers)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, jobCancelJSON}))
	})

	It("refuses a cross-site cancel with no body as 400 usage and calls no port", func() {
		rec := doWith(s, http.MethodPost, jobCancelPath, "", map[string]string{"Sec-Fetch-Site": "cross-site"})
		Expect(reply{rec.Code, strings.Join(f.portCalls, ";")}).To(Equal(reply{http.StatusBadRequest, ""}))
	})

	DescribeTable("cancels the whole session, as before the job body, when no job is named",
		func(body string, headers map[string]string) {
			doWith(s, http.MethodPost, jobCancelPath, body, headers)
			Expect(f.portCalls).To(Equal([]string{"cancel session " + streamID}))
		},
		Entry("no body", "", nil),
		Entry("no body under a form content type", "", formType),
		Entry("an empty JSON object", `{}`, jsonType),
	)

	It("cancels the whole session as before while the cancel port is nil", func() {
		rec := doWith(unwired(func(p *Ports) { p.CancelJob = nil }), http.MethodPost, jobCancelPath, "", nil)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, closedJSON}))
	})

	DescribeTable("answers 503 unavailable when the cancel port is closing",
		func(portErr error) {
			f.jobErr = portErr
			rec := doWith(s, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`, jsonType)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusServiceUnavailable, unavailableBody}))
		},
		Entry("the sentinel itself", ErrServeClosing),
		Entry("the sentinel wrapped with the port's detail", fmt.Errorf("%w: job registry is closed", ErrServeClosing)),
	)
})

var _ = DescribeTable("answers 500 job port not wired, without panicking, for a job port left nil through New()",
	func(drop func(*Ports), method, target, body string) {
		rec := doWith(unwired(drop), method, target, body, jsonType)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusInternalServerError, unwiredBody}))
	},
	Entry("start", func(p *Ports) { p.StartJob = nil }, http.MethodPost, jobPath, `{"command_id":"c1"}`),
	Entry("list", func(p *Ports) { p.SessionJobs = nil }, http.MethodGet, jobPath, ""),
	Entry("cancel", func(p *Ports) { p.CancelJob = nil }, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`),
)

// The request contract comes before the wiring, as the list route's query check does before its own unwired
// port: until serve binds the job ports, a refused request is still 400 usage, not the 500 of a valid one.
var _ = DescribeTable("refuses an invalid request with 400 usage while its job port is nil",
	func(drop func(*Ports), method, target, body string, headers map[string]string) {
		rec := doWith(unwired(drop), method, target, body, headers)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	},
	Entry("a text/plain start body", func(p *Ports) { p.StartJob = nil }, http.MethodPost, jobPath, `{"command_id":"c1"}`, formType),
	Entry("a wrong-case start body", func(p *Ports) { p.StartJob = nil }, http.MethodPost, jobPath, `{"Command_ID":"c1"}`, jsonType),
	Entry("an empty job_id", func(p *Ports) { p.CancelJob = nil }, http.MethodPost, jobCancelPath, `{"job_id":""}`, jsonType),
)

// A job outlives its request (REQ-RUN-01): the job routes hand their port writeContext, never runContext, so a
// client that cancels after the port is entered cannot end the call. A port that blocks until its context ends
// is still blocked 100 ms after the cancellation.
var _ = DescribeTable("keeps a job port's context live when the client cancels mid-call",
	func(wire func(*Ports, func(context.Context) error), method, target, body string) {
		entered, release := make(chan struct{}), make(chan struct{})
		reqCtx, cancelReq := context.WithCancel(context.Background())
		DeferCleanup(cancelReq)
		_, f := sampleServer()
		p := f.ports()
		wire(&p, func(ctx context.Context) error {
			close(entered)
			select {
			case <-ctx.Done(): // the request's cancellation reached the port
				return ctx.Err()
			case <-release:
				return nil
			}
		})
		done, _ := startStream(New(p), jobRequest(method, target, body, jsonType).WithContext(reqCtx))
		awaitClosed(entered, "the request never reached its port")
		cancelReq()
		DeferCleanup(func() {
			close(release)
			awaitClosed(done, "the port ignored its release")
		})
		Consistently(done).WithTimeout(100 * time.Millisecond).WithPolling(10 * time.Millisecond).ShouldNot(BeClosed())
	},
	Entry("start", func(p *Ports, block func(context.Context) error) {
		p.StartJob = func(ctx context.Context, _ string, _ JobCommand) (Job, error) { return Job{}, block(ctx) }
	}, http.MethodPost, jobPath, `{"command_id":"c1"}`),
	Entry("list", func(p *Ports, block func(context.Context) error) {
		p.SessionJobs = func(ctx context.Context, _ string) ([]Job, error) { return nil, block(ctx) }
	}, http.MethodGet, jobPath, ""),
	Entry("cancel", func(p *Ports, block func(context.Context) error) {
		p.CancelJob = func(ctx context.Context, _, _ string) (Session, error) { return Session{}, block(ctx) }
	}, http.MethodPost, jobCancelPath, `{"job_id":"`+jobID+`"}`),
)

var _ = Describe("The swarm job request against schemas/http.json", func() {
	var validate func(key string, v any) error
	BeforeEach(func() { validate = schemaValidator(readHTTPSchema()) })

	DescribeTable("validates",
		func(body string) { Expect(validateJSON("session-job-request", body, validate)).NotTo(HaveOccurred()) },
		Entry("a swarm request", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":9}}`),
		Entry("a plain request", `{"command_id":"c1","message":"hi","budget":5}`),
	)

	DescribeTable("rejects",
		func(body string) { Expect(validateJSON("session-job-request", body, validate)).To(HaveOccurred()) },
		Entry("a swarm with a message", `{"command_id":"c1","message":"hi","swarm":{"path":"/w/m.yaml","budget":9}}`),
		Entry("a swarm with an empty message", `{"command_id":"c1","message":"","swarm":{"path":"/w/m.yaml","budget":9}}`),
		Entry("a swarm with an unknown member", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":9,"x":1}}`),
		Entry("a swarm without a path", `{"command_id":"c1","swarm":{"budget":9}}`),
		Entry("a swarm without a budget", `{"command_id":"c1","swarm":{"path":"/w/m.yaml"}}`),
		Entry("a swarm with a zero budget", `{"command_id":"c1","swarm":{"path":"/w/m.yaml","budget":0}}`),
		Entry("a swarm with an empty path", `{"command_id":"c1","swarm":{"path":"","budget":9}}`),
		Entry("a swarm with a path over 4096 characters", `{"command_id":"c1","swarm":{"path":"/`+strings.Repeat("p", 4096)+`","budget":9}}`),
	)
})
