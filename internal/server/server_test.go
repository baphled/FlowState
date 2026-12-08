package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

var errFakeUsage = errors.New("usage: unknown status")
var errFakeMissing = errors.New("unknown session 01a1f000-0000-4000-8000-000000000002")
var errFakeTerminal = errors.New("session 01a1f000-0000-4000-8000-000000000001 is cancelled")
var errFakeUnmapped = errors.New("boom: disk detached")
var errFakeScope = errors.New("usage: steering sender is outside the delegation chain")
var errFakeProvider = errors.New("provider: upstream refused")
var errFakeBudget = errors.New("budget of 5 exceeded after 6 tokens; session paused")
var errFakeManifest = errors.New("usage: manifest name is required")
var errFakeBudgetStop = errors.New("budget exceeded: grant 200 exceeds available 100")
var errFakeGate = errors.New("app: run swarm demo.swarm not accepted: failed gates [no], admitted 1 of 1 packets")
var errFakeConfig = errors.New("config_invalid: failover chain holds a subscription route")
var errFakeReceipt = errors.New(`receipt_invalid: "receipt.json": gate_outcome inconsistent with review verdict`)
var errFakeCursor = errors.New("usage: after cursor: unknown session nope")

// The job ports' failures. Each text carries what its code must never let a client read: the two job_not_found
// texts differ (a foreign job and an unknown one), the conflict names both digests and the stored payload, and
// the busy and cap texts name a host, a pid and the unlock command.
var (
	errFakeJobUnknown = errors.New("job_not_found: no job 03c1f000-0000-4000-8000-00000000000b in the log of session 01a1f000-0000-4000-8000-000000000001")
	errFakeJobForeign = errors.New("job_not_found: job 02b1f000-0000-4000-8000-00000000000b belongs to session 02b1f000-0000-4000-8000-000000000001")
	errFakeConflict   = errors.New(`command_conflict: command_id c1 was accepted with payload digest 9f2a7c31, not 5bd0ee11; stored payload {"message":"the first task"}`)
	errFakeBusy       = errors.New("session busy: exec:01a1f000-0000-4000-8000-000000000001 is held by another process: owner agent, host workstation-42, pid 4242; if it is gone, run `flowstate session unlock 01a1f000-0000-4000-8000-000000000001`")
	errFakeCap        = errors.New("job_cap_reached: 4 jobs are running on workstation-42, pids 11, 12, 13 and 14")
)
var fakeCodes = map[error]string{
	errFakeUsage: "usage", errFakeCursor: "usage", errFakeMissing: "session_not_found", errFakeTerminal: "session_terminal",
	errFakeScope: "usage", errFakeManifest: "usage", errFakeBudgetStop: "budget_exceeded",
	errFakeGate: "receipt_invalid", errFakeReceipt: "receipt_invalid",
	errFakeProvider: "provider_error", errFakeBudget: "budget_exceeded", errFakeConfig: "config_invalid",
	errFakeJobUnknown: "job_not_found", errFakeJobForeign: "job_not_found", errFakeConflict: "command_conflict",
	errFakeBusy: "session_busy", errFakeCap: "job_cap_reached",
}

// jobStart is what the start port was last asked for: the path session and the command.
type jobStart struct {
	id  string
	cmd JobCommand
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

type fakePorts struct {
	sessions        []Session
	events          []Event
	err             error
	writeErr        error
	closed          Session
	diagnosis       Diagnosis
	budget          Budget
	anchored        Budget
	message         Message
	swarmValidation SwarmValidation
	swarmRun        SwarmRun
	swarmErr        error
	receipt         ReceiptVerdict
	receiptErr      error
	mu              sync.Mutex
	streamEvents    []Event
	streamStatus    string
	onEvents        func() // one-shot commit landing right after an events read
	streamErr       error
	deferEvents     int  // polls that answer empty before the log arrives
	logLanded       bool // true once a poll answered the real (non-deferred) log
	runEvents       []Event
	runErr          error
	runOpts         RunOptions
	created         Session
	createErr       error
	createdReq      CreateRequest
	page            SessionPage // the last page the paging fake's SessionsPage was asked for
	job             Job         // the start port's accepted job
	jobs            []Job       // the list port's jobs, oldest first
	jobCancel       Session     // the row the job cancel port returns
	jobErr          error       // the failure of every job port
	started         jobStart    // what the start port was last asked for
	portCalls       []string    // every session-cancel and job port call in order
}

func (f *fakePorts) ports() Ports {
	return Ports{
		ListSessions: func(_ context.Context, _ string) ([]Session, error) {
			if f.err != nil {
				return nil, f.err
			}
			return f.sessions, nil
		},
		SessionsPage: func(_ context.Context, _ SessionPage) ([]Session, error) {
			if f.err != nil {
				return nil, f.err
			}
			return f.sessions, nil
		},
		InspectSession: func(_ context.Context, _ string) (Session, []Event, error) {
			if f.err != nil {
				return Session{}, nil, f.err
			}
			return f.sessions[0], f.events, nil
		},
		CloseSession: func(_ context.Context, _ string) (Session, error) {
			if f.writeErr != nil {
				return Session{}, f.writeErr
			}
			return f.closed, nil
		},
		CancelSession: func(_ context.Context, id string) (Session, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.portCalls = append(f.portCalls, "cancel session "+id)
			if f.writeErr != nil {
				return Session{}, f.writeErr
			}
			return f.closed, nil
		},
		DiagnoseSession: func(_ context.Context, _ string) (Diagnosis, error) {
			if f.err != nil {
				return Diagnosis{}, f.err
			}
			return f.diagnosis, nil
		},
		BudgetOverview: func(_ context.Context, _ string) (Budget, error) {
			if f.err != nil {
				return Budget{}, f.err
			}
			return f.budget, nil
		},
		SetBudgetPool: func(_ context.Context, _ string, _ int64) (Budget, error) {
			if f.writeErr != nil {
				return Budget{}, f.writeErr
			}
			return f.anchored, nil
		},
		SendSteeringMessage: func(_ context.Context, _, _, _ string) (Message, error) {
			if f.writeErr != nil {
				return Message{}, f.writeErr
			}
			return f.message, nil
		},
		ValidateSwarm: func(_ context.Context, _ string) (SwarmValidation, error) {
			if f.swarmErr != nil {
				return SwarmValidation{}, f.swarmErr
			}
			return f.swarmValidation, nil
		},
		RunSwarm: func(_ context.Context, _, _ string, _ int64) (SwarmRun, error) {
			if f.swarmErr != nil {
				return SwarmRun{}, f.swarmErr
			}
			return f.swarmRun, nil
		},
		ValidateReceipt: func(_ context.Context, _ string) (ReceiptVerdict, error) {
			if f.receiptErr != nil {
				return ReceiptVerdict{}, f.receiptErr
			}
			return f.receipt, nil
		},
		EventsAfter: func(_ context.Context, _ string, afterSeq int64) ([]Event, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.streamErr != nil {
				return nil, f.streamErr
			}
			if f.deferEvents > 0 {
				f.deferEvents--
				return nil, nil
			}
			f.logLanded = true
			if f.onEvents != nil {
				defer f.onEvents() // runs before the unlock above
			}
			out := make([]Event, 0, len(f.streamEvents))
			for _, e := range f.streamEvents {
				if e.Seq > afterSeq {
					out = append(out, e)
				}
			}
			return out, nil
		},
		SessionStatus: func(_ context.Context, _ string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			// While the deferred log has not landed the session stays
			// active, so the stream polls on instead of ending early.
			if !f.logLanded {
				return "active", nil
			}
			return f.streamStatus, nil
		},
		RunSession: func(_ context.Context, _ string, opts RunOptions) ([]Event, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.runOpts = opts
			return f.runEvents, f.runErr
		},
		CreateSession: func(_ context.Context, req CreateRequest) (Session, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.createdReq = req
			return f.created, f.createErr
		},
		ErrCode: func(err error) string { return fakeCodes[err] },
		StartJob: func(_ context.Context, id string, cmd JobCommand) (Job, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.started = jobStart{id: id, cmd: cmd}
			f.portCalls = append(f.portCalls, "start job "+id)
			if f.jobErr != nil {
				return Job{}, f.jobErr
			}
			return f.job, nil
		},
		SessionJobs: func(_ context.Context, id string) ([]Job, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.portCalls = append(f.portCalls, "list jobs "+id)
			if f.jobErr != nil {
				return nil, f.jobErr
			}
			return f.jobs, nil
		},
		CancelJob: func(_ context.Context, id, jobID string) (Session, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.portCalls = append(f.portCalls, "cancel job "+id+" "+jobID)
			if f.jobErr != nil {
				return Session{}, f.jobErr
			}
			return f.jobCancel, nil
		},
	}
}
func sampleServer() (*Server, *fakePorts) {
	stamp := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	f := &fakePorts{
		sessions: []Session{{ID: "01a1f000-0000-4000-8000-000000000001", CreatedAt: stamp, UpdatedAt: stamp,
			Status: "active", Provider: "z.ai", ModelID: "glm-5.3", Harness: "pi", ConfigSHA: "3f7a"}},
		events: []Event{{SessionID: "01a1f000-0000-4000-8000-000000000001", Seq: 1, CreatedAt: stamp,
			Actor: "user", Type: "turn.start", Payload: json.RawMessage(`{"task":"demo"}`), PayloadSHA: "9c2a"}},
	}
	closed := f.sessions[0]
	closed.Status = "cancelled"
	f.closed = closed
	f.job = Job{JobID: "01a1f000-0000-4000-8000-00000000000b", SessionID: closed.ID, CommandID: "c1",
		State: "accepted", Cursor: 2}
	settled := closed // the row the cancel port answers once the job's end is recorded: updated a second later
	settled.UpdatedAt = stamp.Add(time.Second)
	f.jobs, f.jobCancel = []Job{f.job}, settled
	pool, available := int64(120000), int64(90000)
	f.diagnosis = Diagnosis{SessionID: closed.ID, Status: "active", Crashed: true, RunActivity: true,
		PendingMessages: 2, Reserved: 10000, Pool: &pool, Available: &available,
		ContextWindow: DiagnosisWindow{Source: "unknown"}}
	f.budget = Budget{SessionID: closed.ID, Reserved: 10000}
	anchoredPool, anchoredAvailable := int64(120000), int64(110000)
	f.anchored = Budget{SessionID: closed.ID, Reserved: 10000,
		Pool: &anchoredPool, Available: &anchoredAvailable}
	f.message = Message{ID: "01a1f000-0000-4000-8000-00000000000a", SessionID: closed.ID,
		Sender: "01a1f000-0000-4000-8000-000000000002"}
	f.swarmValidation = SwarmValidation{Name: "demo.swarm", Valid: true}
	f.swarmRun = SwarmRun{Manifest: "demo.swarm", Admitted: []string{"p1"}, Accepted: true,
		Children: []SwarmChild{{Packet: "p1", Session: "01a1f000-0000-4000-8000-000000000003",
			Status: "active", ParentID: closed.ID}}}
	f.receipt = ReceiptVerdict{Path: "receipt.json", Verdict: "valid"}
	return New(f.ports()), f
}

type reply struct {
	status int
	body   string
}

func doRequest(s *Server, method, target, bearer string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// doBody issues a request carrying a JSON string body.
func doBody(s *Server, method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func schemaError(key, data string) error {
	raw, err := os.ReadFile("../../schemas/cli.json")
	must(err)
	var combined map[string]any
	must(json.Unmarshal(raw, &combined))
	compiler := jsonschema.NewCompiler()
	must(compiler.AddResource(key, combined[key]))
	compiled, err := compiler.Compile(key)
	must(err)
	var decoded any
	must(json.Unmarshal([]byte(data), &decoded))
	return compiled.Validate(decoded)
}

var inspectJSON = `{"id":"01a1f000-0000-4000-8000-000000000001","created_at_utc":"2026-11-20T12:00:00Z","updated_at_utc":"2026-11-20T12:00:00Z",` +
	`"status":"active","provider":"z.ai","model_id":"glm-5.3","harness":"pi","config_sha256":"3f7a","parent_id":"","events":[` +
	`{"session_id":"01a1f000-0000-4000-8000-000000000001","seq":1,"created_at_utc":"2026-11-20T12:00:00Z","actor":"user",` +
	`"type":"turn.start","payload":{"task":"demo"},"payload_sha256":"9c2a"}]}`

var closedJSON = `{"id":"01a1f000-0000-4000-8000-000000000001","created_at_utc":"2026-11-20T12:00:00Z","updated_at_utc":"2026-11-20T12:00:00Z",` +
	`"status":"cancelled","provider":"z.ai","model_id":"glm-5.3","harness":"pi","config_sha256":"3f7a","parent_id":""}`

var _ = Describe("Serve S1 transport", func() {
	It("maps the closed code table onto HTTP statuses", func() {
		want := map[string]int{"usage": 400, "session_not_found": 404, "session_terminal": 409, "session_cancelled": 409, "budget_exceeded": 409,
			"max_turns": 409, "receipt_invalid": 422, "provider_error": 502, "replay_mismatch": 500, "config_invalid": 400, "internal": 500, "reservation_unsettled": 500,
			"session_busy": 409, "output_truncated": 409, "skill_required": 409, "hook_stop": 409, "hook_refused": 422}
		got := map[string]int{}
		for code := range want {
			got[code] = statusFor(code)
		}
		Expect(got).To(Equal(want))
	})

	DescribeTable("answers request envelopes",
		func(method, target, bearer, token string, portErr error, wantStatus int, wantBody string) {
			must(os.Setenv(TokenEnv, token))
			DeferCleanup(os.Unsetenv, TokenEnv)
			s, f := sampleServer()
			f.err = portErr
			rec := doRequest(s, method, target, bearer)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{wantStatus, wantBody}))
		},
		Entry("invalid status filter is 400 usage", http.MethodGet, "/sessions?status=bogus", "", "", errFakeUsage, http.StatusBadRequest, `{"code":"usage","message":"usage: unknown status"}`),
		Entry("PUT /sessions is 405 usage", http.MethodPut, "/sessions", "", "", nil, http.StatusMethodNotAllowed, `{"code":"usage","message":"method not allowed"}`),
		Entry("unknown session is 404 session_not_found", http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000002", "", "", errFakeMissing, http.StatusNotFound, `{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`),
		Entry("a refused configuration is 400 config_invalid", http.MethodGet, "/sessions", "", "", errFakeConfig, http.StatusBadRequest, `{"code":"config_invalid","message":"config_invalid: failover chain holds a subscription route"}`),
		Entry("unknown route is 404 usage", http.MethodGet, "/nope", "", "", nil, http.StatusNotFound, `{"code":"usage","message":"unknown route"}`),
		Entry("wrong bearer is 401", http.MethodGet, "/health", "wrong", "s3cret", nil, http.StatusUnauthorized, `{"code":"usage","message":"unauthorized"}`),
		Entry("correct bearer with token set is 200", http.MethodGet, "/health", "s3cret", "s3cret", nil, http.StatusOK, `{"status":"ok"}`),
		Entry("health is 200 without a token", http.MethodGet, "/health", "", "", nil, http.StatusOK, `{"status":"ok"}`),
		Entry("inspect returns the session with its events", http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001", "", "", nil, http.StatusOK, inspectJSON),
	)

	It("returns the session-list shape validated against schemas/cli.json", func() {
		s, _ := sampleServer()
		Expect(schemaError("session-list", doRequest(s, http.MethodGet, "/sessions", "").Body.String())).To(Succeed())
	})

	Describe("session writes", func() {
		It("closes an active session with 200 and the closed session body", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/close", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, closedJSON}))
		})

		It("maps a terminal close onto 409 session_terminal", func() {
			s, f := sampleServer()
			f.writeErr = errFakeTerminal
			rec := doRequest(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/close", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusConflict,
				`{"code":"session_terminal","message":"session 01a1f000-0000-4000-8000-000000000001 is cancelled"}`}))
		})

		It("cancels an active session with 200 and the cancelled session body", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/cancel", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, closedJSON}))
		})

		It("maps a terminal cancel onto 409 session_terminal", func() {
			s, f := sampleServer()
			f.writeErr = errFakeTerminal
			rec := doRequest(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/cancel", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusConflict,
				`{"code":"session_terminal","message":"session 01a1f000-0000-4000-8000-000000000001 is cancelled"}`}))
		})

		It("rejects a GET on the close route with 405 usage", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/close", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusMethodNotAllowed, `{"code":"usage","message":"method not allowed"}`}))
		})
	})

	Describe("session doctor", func() {
		// doctorField returns the named field of the doctor body for the fake diagnosis.
		doctorField := func(key string) any {
			s, _ := sampleServer()
			var body map[string]any
			must(json.Unmarshal(doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.Bytes(), &body))
			return body[key]
		}

		It("renders the compactions of the log as the CLI does", func() {
			s, f := sampleServer()
			lastAfter := int64(300)
			f.diagnosis.Compactions = DiagnosisCompactions{Count: 2, Invalid: 1, LastTokensAfter: &lastAfter,
				SummariesReported: 1, SummaryInputTokens: 100, SummaryOutputTokens: 10}
			var body map[string]any
			must(json.Unmarshal(doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.Bytes(), &body))
			Expect(body["compactions"]).To(Equal(map[string]any{"count": float64(2), "invalid": float64(1),
				"last_tokens_after": float64(300), "summaries_reported": float64(1),
				"summary_input_tokens": float64(100), "summary_output_tokens": float64(10)}))
		})

		It("renders null last tokens and summary totals when no compaction reported usage", func() {
			Expect(doctorField("compactions")).To(Equal(map[string]any{"count": float64(0), "invalid": float64(0),
				"last_tokens_after": nil, "summaries_reported": float64(0),
				"summary_input_tokens": nil, "summary_output_tokens": nil}))
		})

		It("renders an unknown window as null tokens, never 0", func() {
			Expect(doctorField("context_window")).To(Equal(map[string]any{"tokens": nil, "source": "unknown"}))
		})

		It("renders a known window with its source", func() {
			s, f := sampleServer()
			f.diagnosis.ContextWindow = DiagnosisWindow{Tokens: 50000, Source: "config"}
			var body map[string]any
			must(json.Unmarshal(doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.Bytes(), &body))
			Expect(body["context_window"]).To(Equal(map[string]any{"tokens": float64(50000), "source": "config"}))
		})

		It("omits the warnings when there are none", func() {
			Expect(doctorField("warnings")).To(BeNil())
		})

		It("carries the warnings of the diagnosis", func() {
			s, f := sampleServer()
			f.diagnosis.Warnings = []string{"no context window is known"}
			var body map[string]any
			must(json.Unmarshal(doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.Bytes(), &body))
			Expect(body["warnings"]).To(ConsistOf("no context window is known"))
		})

		It("requires compactions and context_window in the session-doctor schema", func() {
			raw, err := os.ReadFile("../../schemas/cli.json")
			must(err)
			var combined struct {
				Doctor struct {
					Required []string `json:"required"`
				} `json:"session-doctor"`
			}
			must(json.Unmarshal(raw, &combined))
			Expect(combined.Doctor.Required).To(ContainElements("compactions", "context_window"))
		})

		It("keeps the warnings optional in the session-doctor schema", func() {
			raw, err := os.ReadFile("../../schemas/cli.json")
			must(err)
			var combined struct {
				Doctor struct {
					Required []string `json:"required"`
				} `json:"session-doctor"`
			}
			must(json.Unmarshal(raw, &combined))
			Expect(combined.Doctor.Required).NotTo(ContainElement("warnings"))
		})

		// hooksDiagnosis is a diagnosis whose log held hook events: an unmatched invocation, a
		// denial, a failure and a refusal, with no hooks.loaded (a child's log).
		hooksDiagnosis := func() Diagnosis {
			_, f := sampleServer()
			d := f.diagnosis
			d.Hooks = &DiagnosisHooks{Unmatched: []DiagnosisHookInvocation{{Point: "tool.before", ID: "guard", Seq: 7}},
				Denials: []DiagnosisHookDenial{{Point: "user.prompt", ID: "guard", Count: 1, Reason: "blocked"}}, Failed: 2,
				Outcome: &DiagnosisHookOutcome{Code: "hook_refused", ID: "guard", Reason: "blocked"}}
			return d
		}

		doctorBodyOf := func(d Diagnosis) map[string]any {
			s, f := sampleServer()
			f.diagnosis = d
			var body map[string]any
			must(json.Unmarshal(doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.Bytes(), &body))
			return body
		}

		It("renders the hooks of the diagnosis as the CLI does", func() {
			Expect(doctorBodyOf(hooksDiagnosis())["hooks"]).To(Equal(map[string]any{"loaded": nil,
				"unmatched": []any{map[string]any{"point": "tool.before", "id": "guard", "seq": float64(7)}},
				"denials":   []any{map[string]any{"point": "user.prompt", "id": "guard", "count": float64(1), "reason": "blocked"}},
				"failed":    float64(2),
				"outcome":   map[string]any{"code": "hook_refused", "id": "guard", "reason": "blocked"}}))
		})

		It("renders the last hooks.loaded with ids by source, skipped and inert", func() {
			s, f := sampleServer()
			f.diagnosis.Hooks = &DiagnosisHooks{Unmatched: []DiagnosisHookInvocation{}, Denials: []DiagnosisHookDenial{},
				Loaded: &DiagnosisHookLoaded{Scope: "both", SetSHA256: "abc123", IDs: map[string][]string{"user": {"guard"}},
					Skipped: []DiagnosisHookSkipped{{ID: "prof", Reason: "scope"}}, Inert: []string{"late"}}}
			var body map[string]any
			must(json.Unmarshal(doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.Bytes(), &body))
			Expect(body["hooks"].(map[string]any)["loaded"]).To(Equal(map[string]any{"scope": "both", "set_sha256": "abc123",
				"ids": map[string]any{"user": []any{"guard"}}, "skipped": []any{map[string]any{"id": "prof", "reason": "scope"}},
				"inert": []any{"late"}}))
		})

		It("omits the outcome when no hook stopped or refused the run", func() {
			d := hooksDiagnosis()
			d.Hooks.Outcome = nil
			Expect(doctorBodyOf(d)["hooks"].(map[string]any)).NotTo(HaveKey("outcome"))
		})

		It("omits the hooks object when the log held no hook event", func() {
			Expect(doctorBodyOf(Diagnosis{SessionID: "01a1f000-0000-4000-8000-000000000001", Status: "active"})).NotTo(
				HaveKey("hooks"))
		})

		It("validates a diagnosis with hooks against schemas/cli.json session-doctor", func() {
			s, f := sampleServer()
			f.diagnosis = hooksDiagnosis()
			Expect(schemaError("session-doctor", doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.String())).To(Succeed())
		})

		It("keeps hooks optional in the session-doctor schema", func() {
			raw, err := os.ReadFile("../../schemas/cli.json")
			must(err)
			var combined struct {
				Doctor struct {
					Required []string `json:"required"`
				} `json:"session-doctor"`
			}
			must(json.Unmarshal(raw, &combined))
			Expect(combined.Doctor.Required).NotTo(ContainElement("hooks"))
		})

		It("returns the diagnosis shape validated against schemas/cli.json session-doctor", func() {
			s, _ := sampleServer()
			Expect(schemaError("session-doctor", doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.String())).To(Succeed())
		})

		It("renders the totals of a reported usage and validates against schemas/cli.json", func() {
			s, f := sampleServer()
			f.diagnosis.Usage = DiagnosisUsage{InputTokens: 7, OutputTokens: 3, TurnsReported: 1, TurnsTotal: 2,
				LastContextTokens: 10}
			body := doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.String()
			Expect(schemaError("session-doctor", body)).To(Succeed())
		})

		DescribeTable("carries the usage in the body",
			func(usage DiagnosisUsage, want string) {
				s, f := sampleServer()
				f.diagnosis.Usage = usage
				Expect(doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").
					Body.String()).To(ContainSubstring(want))
			},
			Entry("the totals when reported",
				DiagnosisUsage{InputTokens: 7, TurnsReported: 1, TurnsTotal: 2}, `"input_tokens":7`),
			Entry("a null total when no turn reported",
				DiagnosisUsage{TurnsTotal: 2}, `"input_tokens":null`),
			Entry("a null last context when no turn reported",
				DiagnosisUsage{TurnsTotal: 2}, `"last_context_tokens":null`),
			Entry("the turns total", DiagnosisUsage{TurnsTotal: 2}, `"turns_total":2`),
		)

		DescribeTable("carries a truncated diagnosis in the body",
			func(want string) {
				s, f := sampleServer()
				f.diagnosis.FinishReason, f.diagnosis.Truncated = "length", true
				Expect(doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").
					Body.String()).To(ContainSubstring(want))
			},
			Entry("the finish reason", `"finish_reason":"length"`),
			Entry("the truncated flag", `"truncated":true`),
		)

		It("validates a truncated diagnosis against schemas/cli.json session-doctor", func() {
			s, f := sampleServer()
			f.diagnosis.FinishReason, f.diagnosis.Truncated = "length", true
			Expect(schemaError("session-doctor", doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.String())).To(Succeed())
		})

		It("omits finish_reason and truncated when none was recorded", func() {
			s, _ := sampleServer()
			body := doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "").Body.String()
			Expect(body).NotTo(Or(ContainSubstring("finish_reason"), ContainSubstring("truncated")))
		})

		It("maps an unknown session onto 404 session_not_found", func() {
			s, f := sampleServer()
			f.err = errFakeMissing
			rec := doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000002/doctor", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound,
				`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`}))
		})
	})

	Describe("session budget", func() {
		It("answers GET with the overview body including null pool", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/budget", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK,
				`{"session_id":"01a1f000-0000-4000-8000-000000000001","reserved":10000,"budget_pool":null,"available":null}`}))
		})

		It("returns the GET overview shape validated against schemas/cli.json session-budget", func() {
			s, _ := sampleServer()
			Expect(schemaError("session-budget", doRequest(s, http.MethodGet,
				"/sessions/01a1f000-0000-4000-8000-000000000001/budget", "").Body.String())).To(Succeed())
		})

		It("answers POST with the anchored overview body", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/budget", `{"pool":120000}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK,
				`{"session_id":"01a1f000-0000-4000-8000-000000000001","reserved":10000,"budget_pool":120000,"available":110000}`}))
		})

		It("returns the POST overview shape validated against schemas/cli.json session-budget", func() {
			s, _ := sampleServer()
			Expect(schemaError("session-budget", doBody(s, http.MethodPost,
				"/sessions/01a1f000-0000-4000-8000-000000000001/budget", `{"pool":120000}`).Body.String())).To(Succeed())
		})

		It("rejects a malformed budget body with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/budget", `not json`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"invalid budget body"}`}))
		})

		It("rejects a missing pool with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/budget", `{}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"pool is required"}`}))
		})

		It("rejects a negative pool with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/budget", `{"pool":-5}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"pool must be positive"}`}))
		})

		It("maps an unknown session onto 404 session_not_found", func() {
			s, f := sampleServer()
			f.err = errFakeMissing
			rec := doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000002/budget", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound,
				`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`}))
		})

		It("rejects an unsupported budget method with 405 usage", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodPut, "/sessions/01a1f000-0000-4000-8000-000000000001/budget", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusMethodNotAllowed, `{"code":"usage","message":"method not allowed"}`}))
		})
	})

	Describe("steering message", func() {
		It("answers POST with the recorded message body", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/message",
				`{"from":"01a1f000-0000-4000-8000-000000000002","body":"steer left"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK,
				`{"id":"01a1f000-0000-4000-8000-00000000000a","session_id":"01a1f000-0000-4000-8000-000000000001","sender":"01a1f000-0000-4000-8000-000000000002"}`}))
		})

		It("returns the message shape validated against schemas/cli.json session-message", func() {
			s, _ := sampleServer()
			Expect(schemaError("session-message", doBody(s, http.MethodPost,
				"/sessions/01a1f000-0000-4000-8000-000000000001/message",
				`{"from":"01a1f000-0000-4000-8000-000000000002","body":"steer left"}`).Body.String())).To(Succeed())
		})

		It("rejects a missing field with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/message", `{"from":"root"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"from and body are required"}`}))
		})

		// Real behaviour: app.SendSteeringMessage wraps unknown-session
		// and delegation-scope failures into ErrUsage, so the shared code
		// table answers usage/400 — a 404 is unreachable here.
		It("maps a delegation-scope rejection onto 400 usage, not 404", func() {
			s, f := sampleServer()
			f.writeErr = errFakeScope
			rec := doBody(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/message",
				`{"from":"outsider","body":"steer left"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"usage: steering sender is outside the delegation chain"}`}))
		})

		It("rejects a GET on the message route with 405 usage", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/message", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusMethodNotAllowed, `{"code":"usage","message":"method not allowed"}`}))
		})
	})

	Describe("swarm validate", func() {
		It("answers POST with the manifest verdict body", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/validate", `{"path":"swarm.yaml"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, `{"name":"demo.swarm","valid":true}`}))
		})

		It("returns the verdict shape validated against schemas/cli.json swarm-validate", func() {
			s, _ := sampleServer()
			Expect(schemaError("swarm-validate", doBody(s, http.MethodPost, "/swarm/validate",
				`{"path":"swarm.yaml"}`).Body.String())).To(Succeed())
		})

		It("rejects a malformed body with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/validate", `not json`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"invalid swarm validate body"}`}))
		})

		It("rejects a missing path with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/validate", `{}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"path is required"}`}))
		})

		It("maps a manifest validation failure onto 400 usage with the selector message", func() {
			s, f := sampleServer()
			f.swarmErr = errFakeManifest
			rec := doBody(s, http.MethodPost, "/swarm/validate", `{"path":"swarm.yaml"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"usage: manifest name is required"}`}))
		})

		It("rejects a GET on the route with 405 usage", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodGet, "/swarm/validate", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusMethodNotAllowed, `{"code":"usage","message":"method not allowed"}`}))
		})
	})

	Describe("swarm run", func() {
		var runOK, runBody string
		BeforeEach(func() {
			runOK = `{"parent":"01a1f000-0000-4000-8000-000000000001","path":"swarm.yaml","budget":100}`
			runBody = `{"manifest":"demo.swarm","admitted":["p1"],"accepted":true,` +
				`"children":[{"packet":"p1","session":"01a1f000-0000-4000-8000-000000000003",` +
				`"status":"active","parent_id":"01a1f000-0000-4000-8000-000000000001"}]}`
		})

		It("answers POST with the run result body", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/run", runOK)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, runBody}))
		})

		It("returns the run shape validated against schemas/cli.json swarm-run", func() {
			s, _ := sampleServer()
			Expect(schemaError("swarm-run", doBody(s, http.MethodPost, "/swarm/run", runOK).Body.String())).To(Succeed())
		})

		It("rejects a malformed body with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/run", `not json`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"invalid swarm run body"}`}))
		})

		It("rejects a missing parent with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/run", `{"path":"swarm.yaml","budget":100}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"parent is required"}`}))
		})

		It("rejects a missing path with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/run", `{"parent":"01a1f000-0000-4000-8000-000000000001","budget":100}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"path is required"}`}))
		})

		It("rejects a missing budget with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/run", `{"parent":"01a1f000-0000-4000-8000-000000000001","path":"swarm.yaml"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"budget is required"}`}))
		})

		It("rejects a non-positive budget with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/swarm/run",
				`{"parent":"01a1f000-0000-4000-8000-000000000001","path":"swarm.yaml","budget":0}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"budget must be positive"}`}))
		})

		It("maps an unknown parent onto 404 session_not_found", func() {
			s, f := sampleServer()
			f.swarmErr = errFakeMissing
			rec := doBody(s, http.MethodPost, "/swarm/run", runOK)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound,
				`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`}))
		})

		It("maps a budget stop onto 409 budget_exceeded", func() {
			s, f := sampleServer()
			f.swarmErr = errFakeBudgetStop
			rec := doBody(s, http.MethodPost, "/swarm/run", runOK)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusConflict,
				`{"code":"budget_exceeded","message":"budget exceeded: grant 200 exceeds available 100"}`}))
		})

		// The app's not-accepted error maps onto receipt_invalid; the
		// shared table renders 422 — the CLI exits 8 for the same class.
		// Only the {code,message} error body is written; no run result.
		It("maps a gate-not-accepted run onto 422 receipt_invalid", func() {
			s, f := sampleServer()
			f.swarmErr = errFakeGate
			rec := doBody(s, http.MethodPost, "/swarm/run", runOK)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusUnprocessableEntity,
				`{"code":"receipt_invalid","message":"app: run swarm demo.swarm not accepted: failed gates [no], admitted 1 of 1 packets"}`}))
		})

		It("rejects a GET on the route with 405 usage", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodGet, "/swarm/run", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusMethodNotAllowed, `{"code":"usage","message":"method not allowed"}`}))
		})
	})

	Describe("receipt validate", func() {
		It("answers POST with the valid verdict body", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/receipt/validate", `{"path":"receipt.json"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, `{"path":"receipt.json","verdict":"valid"}`}))
		})

		It("answers POST with the invalid verdict body", func() {
			s, f := sampleServer()
			f.receipt.Verdict = "invalid"
			rec := doBody(s, http.MethodPost, "/receipt/validate", `{"path":"receipt.json"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, `{"path":"receipt.json","verdict":"invalid"}`}))
		})

		// The receipt-validate key covers the CLI's array of per-file
		// verdict lines; this single-path endpoint returns one item, so
		// the spec validates the wrapped one-element array.
		It("returns the verdict shape validated against schemas/cli.json receipt-validate", func() {
			s, _ := sampleServer()
			Expect(schemaError("receipt-validate", "["+doBody(s, http.MethodPost, "/receipt/validate",
				`{"path":"receipt.json"}`).Body.String()+"]")).To(Succeed())
		})

		It("rejects a malformed body with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/receipt/validate", `not json`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"invalid receipt body"}`}))
		})

		It("rejects a missing path with 400 usage", func() {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, "/receipt/validate", `{}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"path is required"}`}))
		})

		It("maps a receipt_invalid port error onto 422", func() {
			s, f := sampleServer()
			f.receiptErr = errFakeReceipt
			rec := doBody(s, http.MethodPost, "/receipt/validate", `{"path":"receipt.json"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusUnprocessableEntity,
				`{"code":"receipt_invalid","message":"receipt_invalid: \"receipt.json\": gate_outcome inconsistent with review verdict"}`}))
		})

		It("rejects a GET on the route with 405 usage", func() {
			s, _ := sampleServer()
			rec := doRequest(s, http.MethodGet, "/receipt/validate", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusMethodNotAllowed, `{"code":"usage","message":"method not allowed"}`}))
		})
	})

	It("maps an empty ErrCode onto 500 internal", func() {
		s, f := sampleServer()
		f.err = errFakeUnmapped
		rec := doRequest(s, http.MethodGet, "/sessions", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusInternalServerError,
			`{"code":"internal","message":"boom: disk detached"}`}))
	})

	It("configures a 30s write timeout on the http server construction", func() {
		s, _ := sampleServer()
		Expect(s.httpServer().WriteTimeout).To(Equal(30 * time.Second))
	})

	It("shuts down gracefully on context cancellation", func() {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		must(err)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- New((&fakePorts{}).ports()).Serve(ctx, l) }()
		cancel()
		Eventually(done).WithTimeout(2 * time.Second).WithPolling(10 * time.Millisecond).
			To(Receive(Succeed()))
	})

	It("cancels an in-flight read on shutdown instead of waiting it out", func() {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		must(err)
		entered := make(chan struct{})
		p := (&fakePorts{}).ports()
		p.ListSessions = func(ctx context.Context, _ string) ([]Session, error) {
			close(entered)
			<-ctx.Done() // a read that only its request context can end
			return nil, ctx.Err()
		}
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		// The client keeps its own context: were it tied to the serve
		// context, the disconnect alone would end the handler.
		clientCtx, hangUp := context.WithCancel(context.Background())
		DeferCleanup(hangUp)
		req, err := http.NewRequestWithContext(clientCtx, http.MethodGet,
			"http://"+l.Addr().String()+"/sessions", http.NoBody)
		must(err)
		done := make(chan error, 1)
		go func() { done <- New(p).Serve(ctx, l) }()
		go func() {
			if res, derr := http.DefaultClient.Do(req); derr == nil {
				_ = res.Body.Close()
			}
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			panic("the request never reached its handler")
		}
		cancel()
		Eventually(done).WithTimeout(2 * time.Second).WithPolling(10 * time.Millisecond).
			To(Receive(Succeed()))
	})

	It("lets a read observe its request's cancellation", func() {
		var seen error
		p := (&fakePorts{}).ports()
		p.ListSessions = func(ctx context.Context, _ string) ([]Session, error) {
			seen = ctx.Err()
			return nil, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		New(p).Handler().ServeHTTP(httptest.NewRecorder(),
			httptest.NewRequest(http.MethodGet, "/sessions", nil).WithContext(ctx))
		Expect(seen).To(MatchError(context.Canceled))
	})

	// A read whose client has gone has nobody to answer: the error writer
	// stays silent instead of reporting the cancellation as 500 internal.
	DescribeTable("writes nothing for a read cancelled by a client disconnect",
		func(method, target, body string) {
			s, f := sampleServer()
			f.err, f.streamErr = context.Canceled, context.Canceled
			f.swarmErr, f.receiptErr = context.Canceled, context.Canceled
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec,
				httptest.NewRequest(method, target, strings.NewReader(body)).WithContext(ctx))
			Expect(rec.Body.String()).To(BeEmpty())
		},
		Entry("session list", http.MethodGet, "/sessions", ""),
		Entry("session get", http.MethodGet, "/sessions/s1", ""),
		Entry("doctor", http.MethodGet, "/sessions/s1/doctor", ""),
		Entry("budget", http.MethodGet, "/sessions/s1/budget", ""),
		Entry("events", http.MethodGet, "/sessions/s1/events", ""),
		Entry("swarm validate", http.MethodPost, "/swarm/validate", `{"path":"m.yaml"}`),
		Entry("receipt validate", http.MethodPost, "/receipt/validate", `{"path":"r.json"}`),
	)

	It("still renders a read's own failure after the client has gone", func() {
		s, f := sampleServer()
		f.err = errFakeMissing
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/s1", nil).WithContext(ctx))
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})

	It("keeps answering 500 for a cancellation error on a live request", func() {
		s, f := sampleServer()
		f.err = context.Canceled
		Expect(doRequest(s, http.MethodGet, "/sessions", "").Code).To(Equal(http.StatusInternalServerError))
	})

	// ErrServeClosing is what a job port returns once its registry is shutting down (R1c.2's adapter); any
	// route renders it as 503 unavailable, with the sentinel's text and never the wrapper's.
	DescribeTable("answers 503 unavailable to a port closing with the serve sentinel",
		func(portErr error) {
			s, f := sampleServer()
			f.writeErr = portErr
			rec := doRequest(s, http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/close", "")
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusServiceUnavailable, unavailableBody}))
		},
		Entry("the sentinel itself", ErrServeClosing),
		Entry("the sentinel wrapped with the port's detail", fmt.Errorf("%w: job registry is closed", ErrServeClosing)),
	)

	It("answers 503 unavailable to a read cancelled by shutdown", func() {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		must(err)
		entered := make(chan struct{})
		p := (&fakePorts{}).ports()
		p.ListSessions = func(ctx context.Context, _ string) ([]Session, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		done := make(chan error, 1)
		go func() { done <- New(p).Serve(ctx, l) }()
		got := make(chan reply, 1)
		go func() {
			req, rerr := http.NewRequestWithContext(context.Background(), http.MethodGet,
				"http://"+l.Addr().String()+"/sessions", http.NoBody)
			must(rerr)
			res, derr := http.DefaultClient.Do(req)
			if derr != nil {
				got <- reply{}
				return
			}
			defer func() { _ = res.Body.Close() }()
			raw, _ := io.ReadAll(res.Body)
			got <- reply{res.StatusCode, string(raw)}
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			panic("the request never reached its handler")
		}
		cancel()
		Eventually(got).WithTimeout(3 * time.Second).WithPolling(10 * time.Millisecond).
			Should(Receive(Equal(reply{http.StatusServiceUnavailable,
				`{"code":"unavailable","message":"server is shutting down"}`})))
	})

	// A write is detached from cancellation, so its own failure keeps its
	// class even when the request context is done.
	It("keeps a cancelled write's error as 500 internal", func() {
		s, f := sampleServer()
		f.writeErr = context.Canceled
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec,
			httptest.NewRequest(http.MethodPost, "/sessions/s1/close", nil).WithContext(ctx))
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})

	// A write must finish once started: its port never sees the request's
	// cancellation, whether that comes from shutdown or a client disconnect.
	DescribeTable("detaches writes from request cancellation",
		func(target, body string) {
			var seen []error
			note := func(ctx context.Context) { seen = append(seen, ctx.Err()) }
			p := (&fakePorts{}).ports()
			p.CloseSession = func(ctx context.Context, _ string) (Session, error) {
				note(ctx)
				return Session{}, nil
			}
			p.CancelSession = func(ctx context.Context, _ string) (Session, error) {
				note(ctx)
				return Session{}, nil
			}
			p.SetBudgetPool = func(ctx context.Context, _ string, _ int64) (Budget, error) {
				note(ctx)
				return Budget{}, nil
			}
			p.SendSteeringMessage = func(ctx context.Context, _, _, _ string) (Message, error) {
				note(ctx)
				return Message{}, nil
			}
			p.RunSwarm = func(ctx context.Context, _, _ string, _ int64) (SwarmRun, error) {
				note(ctx)
				return SwarmRun{}, nil
			}
			p.CreateSession = func(ctx context.Context, _ CreateRequest) (Session, error) {
				note(ctx)
				return Session{}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			New(p).Handler().ServeHTTP(httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)).WithContext(ctx))
			Expect(seen).To(Equal([]error{nil}))
		},
		Entry("close", "/sessions/s1/close", ""),
		Entry("cancel", "/sessions/s1/cancel", ""),
		Entry("budget anchor", "/sessions/s1/budget", `{"pool":100}`),
		Entry("steering message", "/sessions/s1/message", `{"from":"s2","body":"go"}`),
		Entry("create", "/sessions", `{"task":"greet"}`),
		Entry("swarm run", "/swarm/run", `{"parent":"s1","path":"m.yaml","budget":100}`),
	)
	DescribeTable("rejects an over-limit body as usage naming the limit",
		func(target string, prefix string) {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, target, prefix+strings.Repeat("a", 2<<20)+`"}`)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"request body exceeds the 1048576 byte limit"}`}))
		},
		Entry("create", "/sessions", `{"task":"`),
		Entry("run", "/sessions/s1/run", `{"budget":1,"x":"`),
		Entry("budget anchor", "/sessions/s1/budget", `{"x":"`),
		Entry("steering message", "/sessions/s1/message", `{"from":"s2","body":"`),
		Entry("swarm validate", "/swarm/validate", `{"path":"`),
		Entry("swarm run", "/swarm/run", `{"parent":"s1","path":"`),
		Entry("receipt validate", "/receipt/validate", `{"path":"`),
	)

	// The limit is inclusive: a body of exactly the limit reaches its port.
	DescribeTable("applies the body limit at exactly one mebibyte",
		func(size, want int) {
			s, _ := sampleServer()
			body := `{"path":"` + strings.Repeat("a", size-len(`{"path":""}`)) + `"}`
			Expect(doBody(s, http.MethodPost, "/swarm/validate", body).Code).To(Equal(want))
		},
		Entry("a body of exactly the limit is accepted", 1<<20, http.StatusOK),
		Entry("one byte more is refused", 1<<20+1, http.StatusBadRequest),
	)

	It("limits a body sent without a content length", func() {
		s, _ := sampleServer()
		rec := httptest.NewRecorder()
		chunked := io.MultiReader(strings.NewReader(`{"path":"` + strings.Repeat("a", 2<<20) + `"}`))
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/swarm/validate", chunked))
		Expect(rec.Body.String()).To(ContainSubstring("exceeds the 1048576 byte limit"))
	})

	It("answers an unauthenticated over-limit body as unauthorized", func() {
		s, _ := sampleServer()
		guarded := *New(s.ports)
		guarded.token = "s3cret"
		rec := doBody(&guarded, http.MethodPost, "/swarm/validate", `{"path":"`+strings.Repeat("a", 2<<20)+`"}`)
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
	})

	It("treats a request built without a body as an empty run body", func() {
		s, _ := sampleServer()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/sessions/s1/run", nil)
		req.Body = nil
		s.Handler().ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
	})

	It("answers a create request built without a body as an invalid body", func() {
		s, _ := sampleServer()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/sessions", nil)
		req.Body = nil
		s.Handler().ServeHTTP(rec, req)
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"invalid create body"}`}))
	})

	DescribeTable("rejects unknown fields and trailing data as usage",
		func(target, body, message string) {
			s, _ := sampleServer()
			rec := doBody(s, http.MethodPost, target, body)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
				`{"code":"usage","message":"` + message + `"}`}))
		},
		Entry("create unknown field", "/sessions", `{"task":"t","tsak":"x"}`, "invalid create body"),
		Entry("create trailing data", "/sessions", `{"task":"t"} {}`, "invalid create body"),
		// A secret-looking key before trailing data must not reach the secret
		// scan: only a strict whole-body parse reports the trailing data first.
		Entry("create trailing data after a secret-looking key", "/sessions", `{"task":"t","api_key":"x"} {}`, "invalid create body"),
		Entry("run unknown field", "/sessions/s1/run", `{"budgt":100}`, "invalid run body"),
		Entry("run trailing data", "/sessions/s1/run", `{"budget":1} trailing`, "invalid run body"),
		Entry("budget unknown field", "/sessions/s1/budget", `{"pool":5,"pol":1}`, "invalid budget body"),
		Entry("budget trailing data", "/sessions/s1/budget", `{"pool":5}{"pool":6}`, "invalid budget body"),
		Entry("message unknown field", "/sessions/s1/message", `{"from":"a","body":"b","bdy":"c"}`, "invalid message body"),
		Entry("message trailing data", "/sessions/s1/message", `{"from":"a","body":"b"} x`, "invalid message body"),
		Entry("swarm validate unknown field", "/swarm/validate", `{"path":"m","pth":"x"}`, "invalid swarm validate body"),
		Entry("swarm validate trailing data", "/swarm/validate", `{"path":"m"} []`, "invalid swarm validate body"),
		Entry("swarm run unknown field", "/swarm/run", `{"parent":"p","path":"m","budget":1,"bugdet":2}`, "invalid swarm run body"),
		Entry("swarm run trailing data", "/swarm/run", `{"parent":"p","path":"m","budget":1} 1`, "invalid swarm run body"),
		Entry("receipt unknown field", "/receipt/validate", `{"path":"r","pth":"x"}`, "invalid receipt body"),
		Entry("receipt trailing data", "/receipt/validate", `{"path":"r"} {`, "invalid receipt body"),
	)
})

// listIDs is the session-list paging specs' list in order: 11 session ids, s01 to s11.
var listIDs = []string{"s01", "s02", "s03", "s04", "s05", "s06", "s07", "s08", "s09", "s10", "s11"}

// pagedSessions is listIDs as session rows: s02, s05 and s09 are children of
// parent p, s04 and s08 are closed and the rest are active roots. limit=5
// leaves a second full page and a last short one, and the parent's three
// children cross a limit=2 boundary.
func pagedSessions() []Session {
	stamp := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	rows := make([]Session, 0, len(listIDs))
	for _, id := range listIDs {
		row := Session{ID: id, CreatedAt: stamp, UpdatedAt: stamp, Status: "active", Provider: "z.ai",
			ModelID: "glm-5.3", Harness: "pi", ConfigSHA: "3f7a"}
		switch id {
		case "s02", "s05", "s09":
			row.ParentID = "p"
		case "s04", "s08":
			row.Status = "closed"
		}
		rows = append(rows, row)
	}
	return rows
}

// sessionCalls counts the reads of a paging fake's two session ports.
type sessionCalls struct{ list, page int }

// pagingSessionsServer wires the 11-session list to a paging SessionsPage that
// serves the rows past the after cursor, filtered by status and parent, up to
// limit (0 = unbounded), and counts the reads of both session ports, so a
// spec can tell which port answered and prove a refused parameter reached
// neither. An after id outside the list is a usage error, as the app port
// answers an unknown cursor.
func pagingSessionsServer() (*Server, *fakePorts, *sessionCalls) {
	rows := pagedSessions()
	f := &fakePorts{sessions: rows}
	p, calls := f.ports(), &sessionCalls{}
	list := p.ListSessions
	p.ListSessions = func(ctx context.Context, status string) ([]Session, error) {
		calls.list++
		return list(ctx, status)
	}
	p.SessionsPage = func(_ context.Context, page SessionPage) ([]Session, error) {
		calls.page++
		f.page = page
		if f.err != nil {
			return nil, f.err
		}
		after := -1
		if page.AfterID != "" {
			after = slices.Index(listIDs, page.AfterID)
			if after < 0 {
				return nil, errFakeCursor
			}
		}
		out := []Session{}
		for i, row := range rows {
			if i <= after || (page.Status != "" && row.Status != page.Status) ||
				(page.ParentID != "" && row.ParentID != page.ParentID) {
				continue
			}
			out = append(out, row)
			if page.Limit > 0 && len(out) == page.Limit {
				break
			}
		}
		return out, nil
	}
	return New(p), f, calls
}

// sessionIDsOf decodes a session-list array and lists its ids in wire order.
func sessionIDsOf(body string) []string {
	var items []struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal([]byte(body), &items))
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	return ids
}

// The page port answers at most limit sessions past the cursor in list order,
// each id once, so a client walks the list a page at a time: the next cursor
// is the last id sent, and a full final page is followed by one empty page.
var _ = DescribeTable("Session list pages",
	func(query string, want []string) {
		s, _, _ := pagingSessionsServer()
		rec := doRequest(s, http.MethodGet, "/sessions"+query, "")
		Expect(sessionIDsOf(rec.Body.String())).To(Equal(want))
	},
	Entry("limit=5 answers the first five", "?limit=5", listIDs[:5]),
	Entry("limit=5 after the fifth answers the next five", "?limit=5&after=s05", listIDs[5:10]),
	Entry("limit=5 after the tenth answers the last one", "?limit=5&after=s10", listIDs[10:]),
	Entry("limit=5 after the last answers a bare empty array", "?limit=5&after=s11", []string{}),
	Entry("limit=500 over 11 sessions answers all of them", "?limit=500", listIDs),
	Entry("after without limit is unbounded", "?after=s08", listIDs[8:]),
	Entry("status filters and combines with limit", "?status=closed&limit=1", listIDs[3:4]),
	Entry("status combines with the cursor", "?status=closed&limit=1&after=s04", listIDs[7:8]),
	Entry("status keeps its first value", "?status=closed&status=active&limit=1", listIDs[3:4]),
)

// The parent filter is an exact match that combines with paging: exactly the
// parent's children come back across a page boundary, and none of the rest.
var _ = DescribeTable("Session list parent filter",
	func(query string, want []string) {
		s, _, _ := pagingSessionsServer()
		rec := doRequest(s, http.MethodGet, "/sessions"+query, "")
		Expect(sessionIDsOf(rec.Body.String())).To(Equal(want))
	},
	Entry("parent_id with limit=2 answers the first two children", "?parent_id=p&limit=2", []string{"s02", "s05"}),
	Entry("parent_id with limit=2 after the second child answers the third", "?parent_id=p&limit=2&after=s05", []string{"s09"}),
	Entry("parent_id without limit is unbounded", "?parent_id=p", []string{"s02", "s05", "s09"}),
)

var _ = Describe("Session list paging", func() {
	It("validates a page against the session-list schema", func() {
		s, _, _ := pagingSessionsServer()
		Expect(schemaError("session-list", doRequest(s, http.MethodGet, "/sessions?limit=5", "").Body.String())).To(Succeed())
	})

	It("reads a page through the page port alone", func() {
		s, _, calls := pagingSessionsServer()
		doRequest(s, http.MethodGet, "/sessions?limit=5", "")
		Expect(*calls).To(Equal(sessionCalls{page: 1}))
	})

	// No limit leaves Limit 0, the port's unbounded page: the route adds no
	// server-side default and passes status and cursor through unchanged.
	It("passes an unbounded page with its status and cursor to the page port", func() {
		s, f, _ := pagingSessionsServer()
		doRequest(s, http.MethodGet, "/sessions?status=closed&after=s04", "")
		Expect(f.page).To(Equal(SessionPage{Status: "closed", AfterID: "s04", Limit: 0}))
	})

	// Unreachable through servePorts, which always wires SessionsPage: the
	// route still answers a clear page instead of a nil-func panic or an
	// unbounded read that would ignore the parent filter.
	It("answers 500 internal when the page port is not wired, without panicking", func() {
		p := (&fakePorts{}).ports()
		p.SessionsPage = nil
		rec := doRequest(New(p), http.MethodGet, "/sessions?parent_id=p", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusInternalServerError,
			`{"code":"internal","message":"sessions page port not wired"}`}))
	})

	// The route never decides an unknown cursor itself: the port's usage error
	// is the answer, never an empty page.
	It("answers 400 usage for an unknown after cursor through the port, never an empty page", func() {
		s, _, _ := pagingSessionsServer()
		rec := doRequest(s, http.MethodGet, "/sessions?limit=5&after=nope", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"usage: after cursor: unknown session nope"}`}))
	})

	It("answers 400 usage for an unknown status through the page port", func() {
		s, f, _ := pagingSessionsServer()
		f.err = errFakeUsage
		rec := doRequest(s, http.MethodGet, "/sessions?status=bogus&limit=5", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"usage: unknown status"}`}))
	})

	It("maps a page port error through writeError", func() {
		s, f, _ := pagingSessionsServer()
		f.err = errFakeMissing
		rec := doRequest(s, http.MethodGet, "/sessions?limit=5", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusNotFound,
			`{"code":"session_not_found","message":"unknown session 01a1f000-0000-4000-8000-000000000002"}`}))
	})

	// The filter is an exact match with no existence check: a parent nobody
	// belongs to is an empty page, not an error.
	It("answers an unknown parent as a bare empty array", func() {
		s, _, _ := pagingSessionsServer()
		rec := doRequest(s, http.MethodGet, "/sessions?parent_id=none", "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusOK, "[]"}))
	})

	// A read whose client has gone has nobody to answer: the page port's
	// context error is classified as a disconnect, not rendered as 500.
	It("writes nothing for a page read cancelled by a client disconnect", func() {
		s, f, _ := pagingSessionsServer()
		f.err = context.Canceled
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions?limit=5", nil).WithContext(ctx))
		Expect(rec.Body.String()).To(BeEmpty())
	})
})

// No limit, after or parent_id keeps today's read exactly: the unbounded
// port is called and the page port is not, whatever status says.
var _ = DescribeTable("Session list legacy read",
	func(query string) {
		s, _, calls := pagingSessionsServer()
		doRequest(s, http.MethodGet, "/sessions"+query, "")
		Expect(*calls).To(Equal(sessionCalls{list: 1}))
	},
	Entry("no query", ""),
	Entry("status alone", "?status=active"),
	Entry("empty status", "?status="),
)

// A bad limit is rejected, never clamped: each is 400 usage naming the rule,
// the events route's rules with the sessions cap.
var _ = DescribeTable("Session list refuses a bad limit",
	func(query, message string) {
		s, _, _ := pagingSessionsServer()
		rec := doRequest(s, http.MethodGet, "/sessions?"+query, "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"` + message + `"}`}))
	},
	Entry("limit-zero", "limit=0", "limit must be between 1 and 500"),
	Entry("limit-negative", "limit=-1", "limit must be between 1 and 500"),
	Entry("limit-non-numeric", "limit=abc", "limit must be an integer"),
	Entry("limit-empty", "limit=", "limit must be an integer"),
	Entry("limit-over-cap", "limit=501", "limit must be between 1 and 500"),
	Entry("limit-overflow", "limit=9223372036854775808", "limit must be an integer"),
	Entry("limit-repeated", "limit=5&limit=6", "limit must be given once"),
)

// An empty or repeated cursor or parent is refused before the port: an empty
// after would mean no cursor at the store, and a repeated value has no
// single meaning.
var _ = DescribeTable("Session list refuses a bad cursor or parent",
	func(query, message string) {
		s, _, _ := pagingSessionsServer()
		rec := doRequest(s, http.MethodGet, "/sessions?"+query, "")
		Expect(reply{rec.Code, rec.Body.String()}).To(Equal(reply{http.StatusBadRequest,
			`{"code":"usage","message":"` + message + `"}`}))
	},
	Entry("after-empty", "after=", "after must be a session id"),
	Entry("after-repeated", "after=s01&after=s02", "after must be given once"),
	Entry("parent-empty", "parent_id=", "parent_id must be a session id"),
	Entry("parent-repeated", "parent_id=p&parent_id=q", "parent_id must be given once"),
	Entry("invalid-query-string", "%zz", "invalid query string"),
	Entry("invalid-query-string beside a valid limit", "limit=5&x=%zz", "invalid query string"),
)

// Every refused parameter reaches neither port: the validation runs before
// any read.
var _ = DescribeTable("Session list refuses a bad parameter before any port call",
	func(query string) {
		s, _, calls := pagingSessionsServer()
		doRequest(s, http.MethodGet, "/sessions?"+query, "")
		Expect(*calls).To(Equal(sessionCalls{}))
	},
	Entry("limit-zero", "limit=0"),
	Entry("limit-negative", "limit=-1"),
	Entry("limit-non-numeric", "limit=abc"),
	Entry("limit-empty", "limit="),
	Entry("limit-over-cap", "limit=501"),
	Entry("limit-overflow", "limit=9223372036854775808"),
	Entry("limit-repeated", "limit=5&limit=6"),
	Entry("after-empty", "after="),
	Entry("after-repeated", "after=s01&after=s02"),
	Entry("parent-empty", "parent_id="),
	Entry("parent-repeated", "parent_id=p&parent_id=q"),
	Entry("invalid-query-string", "%zz"),
	Entry("invalid-query-string beside a valid limit", "limit=5&x=%zz"),
)

// The /ui/ prefix: D9 reserves it for the console and D10 exempts GET and
// HEAD under it from the token through an outer mux. The specs hold with and
// without a built console: make web-embed copies web/dist over
// internal/webui/assets and go:embed compiles that tree into the test binary,
// so consoleFiles() reads what the binary was built with, and each answer
// below is the console's while a shell is embedded and the fail-closed 404
// otherwise.

const (
	uiToken          = "tok-secret-1"
	notBuiltBody     = `{"code":"usage","message":"web console not built"}`
	unknownAssetBody = `{"code":"usage","message":"unknown asset"}`
	uiAssets         = "../../internal/webui/assets"
)

// uiAnswer is one /ui/ answer: its status and body, and the three headers
// the D10 conditions name.
type uiAnswer struct {
	status      int
	body        string
	contentType string
	nosniff     string
	policy      string
	cache       string
}

// redirect is a redirect answer: status and target.
type redirect struct {
	status   int
	location string
}

// uiRequest answers one request through Handler(), with an optional bearer.
func uiRequest(s *Server, method, target, bearer string) uiAnswer {
	rec := doRequest(s, method, target, bearer)
	return uiAnswer{rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"),
		rec.Header().Get("X-Content-Type-Options"), rec.Header().Get("Content-Security-Policy"),
		rec.Header().Get("Cache-Control")}
}

// consoleFiles is what the test binary embeds when a console is embedded:
// the shell, and the name under /ui/ and the bytes of one hashed script.
// All are empty while the committed placeholder is the whole tree.
func consoleFiles() (index, asset string, assetBody []byte) {
	shell, err := os.ReadFile(uiAssets + "/index.html")
	if err != nil {
		return "", "", nil
	}
	entries, err := os.ReadDir(uiAssets + "/assets")
	must(err)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".js") {
			assetBody, err = os.ReadFile(uiAssets + "/assets/" + entry.Name())
			must(err)
			return string(shell), "/ui/assets/" + entry.Name(), assetBody
		}
	}
	return string(shell), "", nil
}

// consoleEmbedded reports whether the test binary embeds a built console.
func consoleEmbedded() bool {
	index, _, _ := consoleFiles()
	return index != ""
}

// notBuiltAnswer is the fail-closed answer under /ui/.
func notBuiltAnswer() uiAnswer {
	return uiAnswer{http.StatusNotFound, notBuiltBody, "application/json", "nosniff", "", ""}
}

// shellOrNotBuilt is the answer of the shell at target while a console is
// embedded, and the fail-closed answer otherwise.
func shellOrNotBuilt() uiAnswer {
	if !consoleEmbedded() {
		return notBuiltAnswer()
	}
	index, _, _ := consoleFiles()
	return uiAnswer{http.StatusOK, index, "text/html; charset=utf-8", "nosniff", "default-src 'self'", "no-cache"}
}

// assetTarget is the embedded script's path under /ui/, or a missing asset's
// while none is embedded: both answer the console's own 404 then.
func assetTarget(asset string) string {
	if asset == "" {
		return "/ui/assets/missing-abc12345.js"
	}
	return asset
}

var _ = Describe("The /ui/ prefix", func() {
	BeforeEach(func() {
		must(os.Setenv(TokenEnv, uiToken))
		DeferCleanup(os.Unsetenv, TokenEnv)
	})

	DescribeTable("keeps every API route behind the token, byte for byte (api-still-401, outer-mux-leaves-api)",
		func(method, target, bearer string, want reply) {
			s, _ := sampleServer()
			rec := doRequest(s, method, target, bearer)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(want))
		},
		Entry("GET /sessions without a header", http.MethodGet, "/sessions", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("GET /sessions with the bearer", http.MethodGet, "/sessions", uiToken,
			reply{http.StatusOK, "[" + strings.Replace(closedJSON, `"status":"cancelled"`, `"status":"active"`, 1) + "]"}),
		Entry("GET /health without a header", http.MethodGet, "/health", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("GET /health with the bearer", http.MethodGet, "/health", uiToken, reply{http.StatusOK, `{"status":"ok"}`}),
		Entry("GET / without a header", http.MethodGet, "/", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("GET / with the bearer", http.MethodGet, "/", uiToken, reply{http.StatusNotFound, unknownRouteBody}),
		Entry("GET /sessions/{id} without a header", http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("GET /sessions/{id}/events without a header", http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/events", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("GET /sessions/{id}/budget without a header", http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/budget", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("GET /sessions/{id}/doctor without a header", http.MethodGet, "/sessions/01a1f000-0000-4000-8000-000000000001/doctor", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("POST /sessions without a header", http.MethodPost, "/sessions", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("POST /sessions/{id}/close without a header", http.MethodPost, "/sessions/01a1f000-0000-4000-8000-000000000001/close", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("POST /swarm/validate without a header", http.MethodPost, "/swarm/validate", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("POST /swarm/run without a header", http.MethodPost, "/swarm/run", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("POST /receipt/validate without a header", http.MethodPost, "/receipt/validate", "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("HEAD /sessions stays 405 for the bearer", http.MethodHead, "/sessions", uiToken, reply{http.StatusMethodNotAllowed, methodNotAllowedBody}),
	)

	DescribeTable("answers a write under /ui/ through the token branch, never the console (post-ui)",
		func(token, method, bearer string, want reply) {
			must(os.Setenv(TokenEnv, token))
			DeferCleanup(os.Unsetenv, TokenEnv)
			s, _ := sampleServer()
			rec := doRequest(s, method, "/ui/x", bearer)
			Expect(reply{rec.Code, rec.Body.String()}).To(Equal(want))
		},
		Entry("a token configured and no header is 401", uiToken, http.MethodPost, "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("a token configured and a valid bearer is 405 usage", uiToken, http.MethodPost, uiToken, reply{http.StatusMethodNotAllowed, methodNotAllowedBody}),
		Entry("no token configured is 405 usage", "", http.MethodPost, "", reply{http.StatusMethodNotAllowed, methodNotAllowedBody}),
		Entry("PUT without a header is 401", uiToken, http.MethodPut, "", reply{http.StatusUnauthorized, unauthorizedBody}),
		Entry("DELETE with a valid bearer is 405 usage", uiToken, http.MethodDelete, uiToken, reply{http.StatusMethodNotAllowed, methodNotAllowedBody}),
	)

	It("redirects /ui to /ui/ with the 307 ServeMux gives a subtree root", func() {
		s, _ := sampleServer()
		rec := doRequest(s, http.MethodGet, "/ui", "")
		Expect(redirect{rec.Code, rec.Header().Get("Location")}).To(Equal(redirect{http.StatusTemporaryRedirect, "/ui/"}))
	})

	It("redirects /ui/../sessions to /sessions before any handler runs (traversal)", func() {
		s, _ := sampleServer()
		rec := doRequest(s, http.MethodGet, "/ui/../sessions", "")
		Expect(redirect{rec.Code, rec.Header().Get("Location")}).To(Equal(redirect{http.StatusTemporaryRedirect, "/sessions"}))
	})

	It("answers that redirect's target with 401 without a header (traversal)", func() {
		s, _ := sampleServer()
		rec := doRequest(s, http.MethodGet, "/ui/../sessions", "")
		followed := doRequest(s, http.MethodGet, rec.Header().Get("Location"), "")
		Expect(reply{followed.Code, followed.Body.String()}).To(Equal(reply{http.StatusUnauthorized, unauthorizedBody}))
	})

	DescribeTable("answers encoded traversal and a miss under assets with the console's own 404, never the API (traversal, assets-miss-is-404)",
		func(target string) {
			s, _ := sampleServer()
			want := notBuiltAnswer()
			if consoleEmbedded() {
				want = uiAnswer{http.StatusNotFound, unknownAssetBody, "application/json", "nosniff", "", ""}
			}
			Expect(uiRequest(s, http.MethodGet, target, "")).To(Equal(want))
		},
		Entry("encoded dot segments", "/ui/%2e%2e/sessions"),
		Entry("an encoded slash in a dot segment", "/ui/..%2fsessions"),
		Entry("encoded traversal under assets", "/ui/assets/..%2f..%2fsessions"),
		Entry("a missing asset", "/ui/assets/missing-abc12345.js"),
		Entry("the assets directory", "/ui/assets/"),
		Entry("the assets directory without its slash", "/ui/assets"),
	)

	It("never serves the placeholder: 404 usage \"web console not built\" while no shell is embedded, the shell otherwise (no-index)", func() {
		s, _ := sampleServer()
		Expect(uiRequest(s, http.MethodGet, "/ui/.keep", "")).To(Equal(shellOrNotBuilt()))
	})

	It("puts the token in no /ui/ answer, body or header (token-not-leaked)", func() {
		s, _ := sampleServer()
		_, asset, _ := consoleFiles()
		var seen strings.Builder
		for _, target := range []string{"/ui/", assetTarget(asset), "/ui/sessions?token=" + uiToken, "/ui/assets/missing-abc12345.js"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				rec := doRequest(s, method, target, "")
				for name, values := range rec.Header() {
					seen.WriteString(name + strings.Join(values, ""))
				}
				seen.WriteString(rec.Body.String())
			}
		}
		Expect(seen.String()).NotTo(ContainSubstring(uiToken))
	})

	Describe("with a console embedded", Label("embedded"), func() {
		DescribeTable("answers every /ui/ path with the shell as embedded, never data (no-data-under-ui)",
			func(target string) {
				s, _ := sampleServer()
				Expect(uiRequest(s, http.MethodGet, target, "")).To(Equal(shellOrNotBuilt()))
			},
			Entry("the API's list route", "/ui/sessions"),
			Entry("the API's health route", "/ui/health"),
			Entry("the API's events route", "/ui/sessions/01a1f000-0000-4000-8000-000000000001/events"),
			Entry("the API's swarm run route", "/ui/swarm/run"),
			Entry("a session route", "/ui/sessions/01a1f000-0000-4000-8000-000000000001"),
			Entry("a query string", "/ui/?token=abc"),
		)

		It("serves a hashed asset without a header (asset-no-header)", func() {
			s, _ := sampleServer()
			_, asset, body := consoleFiles()
			want := notBuiltAnswer()
			if asset != "" {
				want = uiAnswer{http.StatusOK, string(body), "text/javascript; charset=utf-8", "nosniff", "", "public, max-age=31536000, immutable"}
			}
			Expect(uiRequest(s, http.MethodGet, assetTarget(asset), "")).To(Equal(want))
		})

		It("answers HEAD /ui/ with the shell's headers and no body, without a header (asset-no-header)", func() {
			s, _ := sampleServer()
			want := notBuiltAnswer()
			want.body = ""
			if consoleEmbedded() {
				want = uiAnswer{http.StatusOK, "", "text/html; charset=utf-8", "nosniff", "default-src 'self'", "no-cache"}
			}
			Expect(uiRequest(s, http.MethodHead, "/ui/", "")).To(Equal(want))
		})

		DescribeTable("carries nosniff on every answer under /ui/ (headers)",
			func(target string) {
				s, _ := sampleServer()
				Expect(uiRequest(s, http.MethodGet, target, "").nosniff).To(Equal("nosniff"))
			},
			Entry("the shell", "/ui/"),
			Entry("a client route", "/ui/sessions/01a1f000-0000-4000-8000-000000000001"),
			Entry("a missing asset", "/ui/assets/missing-abc12345.js"),
			Entry("the assets directory", "/ui/assets/"),
		)

		It("caches a hashed asset immutably and the shell not at all, the CSP on the shell alone (headers)", func() {
			s, _ := sampleServer()
			_, asset, _ := consoleFiles()
			shell, script := uiRequest(s, http.MethodGet, "/ui/", ""), uiRequest(s, http.MethodGet, assetTarget(asset), "")
			want := [4]string{}
			if asset != "" {
				want = [4]string{"default-src 'self'", "no-cache", "", "public, max-age=31536000, immutable"}
			}
			Expect([4]string{shell.policy, shell.cache, script.policy, script.cache}).To(Equal(want))
		})
	})
})
