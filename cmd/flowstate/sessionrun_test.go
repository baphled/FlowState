package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/app"
	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/provider/zai"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/swarm"
)

// fakeZaiServer serves an SSE stream of the given chunks.
func fakeZaiServer(chunks ...string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for _, c := range chunks {
			_, _ = w.Write([]byte("data: " + c + "\n\n"))
			fl.Flush()
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		fl.Flush()
	}))
	DeferCleanup(srv.Close)
	return srv
}

// withFakeZai swaps the CLI provider resolver for an httptest-backed
// zai adapter and restores it afterwards.
func withFakeZai(srv *httptest.Server) {
	old := providerResolver
	providerResolver = func(name string) (provider.Provider, error) {
		return zai.New("test-key", zai.WithBaseURL(srv.URL), zai.WithCoding()), nil
	}
	DeferCleanup(func() { providerResolver = old })
}

// scriptedStreamer is a fake streaming provider that emits its events
// in order.
type scriptedStreamer struct {
	events []provider.StreamEvent
}

func (s *scriptedStreamer) Name() string     { return "scripted" }
func (s *scriptedStreamer) Models() []string { return []string{"scripted-model"} }
func (s *scriptedStreamer) Chat(context.Context, *provider.ChatRequest) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (s *scriptedStreamer) Stream(context.Context, *provider.ChatRequest) <-chan provider.StreamEvent {
	out := make(chan provider.StreamEvent, len(s.events))
	for _, e := range s.events {
		out <- e
	}
	close(out)
	return out
}

// plainProvider satisfies provider.Provider without streaming support.
type plainProvider struct{}

func (plainProvider) Name() string     { return "plain" }
func (plainProvider) Models() []string { return nil }
func (plainProvider) Chat(context.Context, *provider.ChatRequest) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

// withProvider swaps the resolver for one fixed provider.
func withProvider(p provider.Provider) {
	old := providerResolver
	providerResolver = func(string) (provider.Provider, error) { return p, nil }
	DeferCleanup(func() { providerResolver = old })
}

// failDeltaAppends injects a storage fault without a production seam:
// a trigger on a second connection makes SQLite reject every
// assistant.delta row, as a full disk would, while other rows still
// insert. The streamer then drives the turn into that failed append.
func failDeltaAppends(db string) *scriptedStreamer {
	conn, err := sql.Open("sqlite", db)
	if err != nil {
		panic(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`CREATE TRIGGER fail_delta BEFORE INSERT ON events WHEN NEW.type = 'assistant.delta' ` +
		`BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		panic(err)
	}
	return &scriptedStreamer{events: []provider.StreamEvent{{Content: "hello"}}}
}

// unsettledSwarmChild runs a swarm that is cancelled in its first gate
// while a trigger blocks every reservation update, and returns the first
// child's id with the error the real producer returned.
func unsettledSwarmChildren(db string, n int) ([]string, error) {
	ctx := context.Background()
	st, err := app.OpenStore(db)
	must(err)
	defer func() { must(st.Close()) }()
	parent, err := app.CreateSession(ctx, st, "zai", "glm-5.3", app.DefaultHarness, "sha", "parent")
	must(err)
	must(st.SetBudgetPool(ctx, parent.ID, 100))
	m := swarm.Manifest{Name: "demo", Scope: "demo", Gates: []swarm.Gate{{Name: "one", Command: "one"}, {Name: "two", Command: "two"}}}
	for i := 1; i <= n; i++ {
		m.Packets = append(m.Packets, swarm.Packet{ID: fmt.Sprintf("p%d", i), Scope: fmt.Sprintf("demo.p%d", i),
			Task: "plan", SourceSHA256: swarm.SHA256HexForTest([]byte("plan"))})
	}
	cctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	gates := swarm.NewGateRunnerWith(func(context.Context, string, []string) error {
		raw, oerr := sql.Open("sqlite", "file:"+db)
		must(oerr)
		defer func() { must(raw.Close()) }()
		_, oerr = raw.Exec(`CREATE TRIGGER no_settle BEFORE UPDATE ON budget_reservations ` +
			`BEGIN SELECT RAISE(ABORT, 'settle blocked'); END`)
		must(oerr)
		cancel(&app.CancelCause{Reason: "sigint"})
		return nil
	})
	res, rerr := app.RunSwarm(cctx, st, parent, m, 10, allowAll{}, gates)
	if len(res.Children) != n {
		panic("the swarm run did not create every child")
	}
	ids := []string{}
	for _, c := range res.Children {
		ids = append(ids, c.Session.ID)
	}
	return ids, rerr
}

// allowAll admits every packet.
type allowAll struct{}

// Admit accepts the packet.
func (allowAll) Admit(swarm.Packet, []byte) error { return nil }

// stderrMessage decodes the first stderr line's error message.
func stderrMessage(out string) string {
	var ec struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(firstLine(out)), &ec); err != nil {
		panic(err)
	}
	return ec.Message
}

// isolatedProviderConfig clears every ambient provider setting, so no live
// provider or credential is reachable, then applies env (name=value pairs).
func isolatedProviderConfig(env ...string) {
	for _, name := range ambientProviderVars {
		GinkgoT().Setenv(name, "")
	}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		GinkgoT().Setenv(name, value)
	}
}

// finishRunOutcome runs finishRun on err and returns its exit status
// and the stderr JSON line.
func finishRunOutcome(err error) (int, string) {
	f, ferr := os.Create(filepath.Join(GinkgoT().TempDir(), "stderr"))
	if ferr != nil {
		panic(ferr)
	}
	defer func() { _ = f.Close() }()
	exit := finishRun(err, nil, &flags{}, f)
	data, rerr := os.ReadFile(f.Name())
	if rerr != nil {
		panic(rerr)
	}
	return exit, string(data)
}

// runCLIRun runs `session run` with the given id args against the
// per-spec temp DB.
func runCLIRun(ids ...string) result {
	return runArgv(append([]string{"session", "run", "--db", dbFor()}, ids...))
}

// runCLILoop runs `session run <id>` carrying tool-surface loop flags.
func runCLILoop(id string, loopFlags ...string) result {
	argv := []string{"session", "run", "--db", dbFor()}
	argv = append(argv, loopFlags...)
	return runArgv(append(argv, id))
}

// newLoopSession creates a session for loop specs via the CLI.
func newLoopSession() string {
	created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
	if created.exit != 0 {
		panic("session new failed")
	}
	return decodeNew(created.stdout).ID
}

// stderrCode decodes the first stderr line's contract error code.
func stderrCode(out string) string {
	var ec struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(firstLine(out)), &ec); err != nil {
		panic(err)
	}
	return ec.Code
}

// stdoutEventTypes decodes the projected stdout event types in order.
func stdoutEventTypes(out string) []string {
	types := []string{}
	for _, l := range lines(out) {
		var e struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			panic(err)
		}
		types = append(types, e.Type)
	}
	return types
}

// sessionStatusViaList reads one session's status via `session list`.
func sessionStatusViaList(id string) string {
	list := runArgv([]string{"session", "list", "--db", dbFor(), "--json"})
	status := ""
	for _, l := range lines(list.stdout) {
		var s struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal([]byte(l), &s); err != nil {
			panic(err)
		}
		if s.ID == id {
			status = s.Status
		}
	}
	return status
}

// nonEmpty drops empty split fragments.
func nonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

var _ = Describe("Session run", func() {
	Context("streams events and completes for a new session", func() {
		var observedExit int
		var observedResultCount int
		var observedLastType string
		var observedLastActor string
		var observedCompleted bool
		BeforeEach(func() {
			srv := fakeZaiServer(
				`{"choices":[{"delta":{"content":"he"}}]}`,
				`{"choices":[{"delta":{"content":"y"}}]}`,
			)
			withFakeZai(srv)

			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			rec := decodeNew(created.stdout)

			run := runCLIRun(rec.ID)
			got := nonEmpty(strings.Split(run.stdout, "\n"))
			var last struct {
				Type    string          `json:"type"`
				Actor   string          `json:"actor"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal([]byte(got[len(got)-1]), &last); err != nil {
				panic(err)
			}
			observedExit = run.exit
			observedResultCount = len(got)
			observedLastType = last.Type
			observedLastActor = last.Actor
			observedCompleted = strings.Contains(string(last.Payload), `"status":"completed"`)
		})
		It("returns the expected exit status", func() { Expect(observedExit).To(Equal(0)) })
		It("returns one matching session", func() { Expect(observedResultCount).To(Equal(7)) })
		It("emits the expected final event type", func() { Expect(observedLastType).To(Equal("turn.end")) })
		It("attributes the final event to the engine", func() { Expect(observedLastActor).To(Equal("engine")) })
		It("records completed status in the final payload", func() { Expect(observedCompleted).To(BeTrue()) })
	})

	Context("persists the streamed events in order", func() {
		var observedExit int
		var observedEventOrder string
		var observedExpectedOrder string
		BeforeEach(func() {
			srv := fakeZaiServer(
				`{"choices":[{"delta":{"content":"he"}}]}`,
				`{"choices":[{"delta":{"content":"y"}}]}`,
			)
			withFakeZai(srv)

			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			rec := decodeNew(created.stdout)
			run := runCLIRun(rec.ID)
			if run.exit != 0 {
				panic("session run failed")
			}

			evts := runCLIEvents(rec.ID)
			wantOrder := "turn.start,hooks.loaded,user.message,assistant.delta,assistant.delta,assistant.message,turn.end"
			gotTypes := []string{}
			for _, l := range nonEmpty(strings.Split(evts.stdout, "\n")) {
				var e struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal([]byte(l), &e); err != nil {
					panic(err)
				}
				gotTypes = append(gotTypes, e.Type)
			}
			observedExit = evts.exit
			observedEventOrder = strings.Join(gotTypes, ",")
			observedExpectedOrder = wantOrder
		})
		It("lists events successfully", func() { Expect(observedExit).To(Equal(0)) })
		It("persists the complete event sequence in order", func() { Expect(observedEventOrder).To(Equal(observedExpectedOrder)) })
	})

	Context("exits 3 and emits a provider.error event on provider failure", func() {
		var observedExit int
		var observedLastType string
		BeforeEach(func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":{"code":"502","message":"down"}}`))
			}))
			DeferCleanup(srv.Close)
			withFakeZai(srv)

			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			var rec struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(created.stdout, "\n", 2)[0]), &rec); err != nil {
				panic(err)
			}

			run := runCLIRun(rec.ID)
			got := nonEmpty(strings.Split(run.stdout, "\n"))
			lastType := ""
			for _, l := range got {
				var e struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal([]byte(l), &e); err != nil || e.Type == "" {
					continue
				}
				lastType = e.Type
			}
			observedExit = run.exit
			observedLastType = lastType
		})
		It("returns the expected exit status", func() { Expect(observedExit).To(Equal(3)) })
		It("emits provider.error last", func() { Expect(observedLastType).To(Equal("provider.error")) })
	})

	It("exits 2 with usage when the session id is missing", func() {
		Expect(runCLIRun().exit).To(Equal(2))
	})

	Context("exits 5 and pauses the session when the budget is exceeded", func() {
		var observedExit int
		var observedCode string
		var observedLastType string
		var observedPausedPayload bool
		var observedStatus string
		BeforeEach(func() {
			srv := fakeZaiServer(
				`{"choices":[{"delta":{"content":"hello world"}}]}`,
				`{"choices":[{"delta":{"content":" again"}}]}`,
			)
			withFakeZai(srv)

			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			rec := decodeNew(created.stdout)

			run := runArgv([]string{"session", "run", "--db", dbFor(), "--budget", "5", rec.ID})
			var ec struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(run.stderr, "\n", 2)[0]), &ec); err != nil {
				panic(err)
			}
			got := nonEmpty(strings.Split(run.stdout, "\n"))
			var last struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal([]byte(got[len(got)-1]), &last); err != nil {
				panic(err)
			}
			observedExit = run.exit
			observedCode = ec.Code
			observedLastType = last.Type
			observedPausedPayload = strings.Contains(string(last.Payload), "budget_exceeded")

			list := runArgv([]string{"session", "list", "--db", dbFor(), "--json"})
			for _, l := range nonEmpty(strings.Split(list.stdout, "\n")) {
				var s struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				}
				if err := json.Unmarshal([]byte(l), &s); err != nil {
					panic(err)
				}
				if s.ID == rec.ID {
					observedStatus = s.Status
				}
			}
		})
		It("returns the budget exit status", func() { Expect(observedExit).To(Equal(5)) })
		It("emits budget_exceeded on stderr", func() { Expect(observedCode).To(Equal("budget_exceeded")) })
		It("emits session.paused as the final stdout event", func() { Expect(observedLastType).To(Equal("session.paused")) })
		It("records reason budget_exceeded in the paused payload", func() { Expect(observedPausedPayload).To(BeTrue()) })
		It("marks the session paused", func() { Expect(observedStatus).To(Equal("paused")) })
	})

	Context("completes normally when the budget is not reached", func() {
		var observedExit int
		var observedLastType string
		BeforeEach(func() {
			srv := fakeZaiServer(
				`{"choices":[{"delta":{"content":"he"}}]}`,
				`{"choices":[{"delta":{"content":"y"}}]}`,
			)
			withFakeZai(srv)

			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			rec := decodeNew(created.stdout)
			run := runArgv([]string{"session", "run", "--db", dbFor(), "--budget", "1000", rec.ID})
			got := nonEmpty(strings.Split(run.stdout, "\n"))
			var last struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal([]byte(got[len(got)-1]), &last); err != nil {
				panic(err)
			}
			observedExit = run.exit
			observedLastType = last.Type
		})
		It("returns the expected exit status", func() { Expect(observedExit).To(Equal(0)) })
		It("completes the turn", func() { Expect(observedLastType).To(Equal("turn.end")) })
	})

	Context("passes --max-tokens through to the provider request", func() {
		var observedMaxTokens float64
		BeforeEach(func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					panic(err)
				}
				var req struct {
					MaxTokens float64 `json:"max_tokens"`
				}
				if err := json.Unmarshal(body, &req); err != nil {
					panic(err)
				}
				observedMaxTokens = req.MaxTokens
				w.Header().Set("Content-Type", "text/event-stream")
				fl := w.(http.Flusher)
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				fl.Flush()
			}))
			DeferCleanup(srv.Close)
			withFakeZai(srv)

			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			rec := decodeNew(created.stdout)
			// 9000 sits above the coding-route ClampMaxTokens floor
			// (8192) so the configured value reaches the wire intact.
			run := runArgv([]string{"session", "run", "--db", dbFor(), "--max-tokens", "9000", rec.ID})
			if run.exit != 0 {
				panic("session run failed")
			}
		})
		It("sends max_tokens in the request body", func() { Expect(observedMaxTokens).To(Equal(9000.0)) })
	})

	Context("rejects a negative budget with usage", func() {
		var observedExit int
		var observedCode string
		BeforeEach(func() {
			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			rec := decodeNew(created.stdout)
			run := runArgv([]string{"session", "run", "--db", dbFor(), "--budget", "-3", rec.ID})
			var ec struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(run.stderr, "\n", 2)[0]), &ec); err != nil {
				panic(err)
			}
			observedExit = run.exit
			observedCode = ec.Code
		})
		It("rejects with the usage exit status", func() { Expect(observedExit).To(Equal(2)) })
		It("rejects with the usage code", func() { Expect(observedCode).To(Equal("usage")) })
	})

	Context("rejects a non-numeric budget with usage", func() {
		var observedExit int
		var observedCode string
		BeforeEach(func() {
			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			rec := decodeNew(created.stdout)
			run := runArgv([]string{"session", "run", "--db", dbFor(), "--budget", "abc", rec.ID})
			var ec struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(run.stderr, "\n", 2)[0]), &ec); err != nil {
				panic(err)
			}
			observedExit = run.exit
			observedCode = ec.Code
		})
		It("rejects with the usage exit status", func() { Expect(observedExit).To(Equal(2)) })
		It("rejects with the usage code", func() { Expect(observedCode).To(Equal("usage")) })
	})

	It("exits 1 for an unknown session", func() {
		Expect(runCLIRun("nope").exit).To(Equal(1))
	})

	Context("exits 6 when running an already-terminal session", func() {
		var observedFirstExit int
		var observedSecondExit int
		BeforeEach(func() {
			srv := fakeZaiServer(`{"choices":[{"delta":{"content":"x"}}]}`)
			withFakeZai(srv)
			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			var rec struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(created.stdout, "\n", 2)[0]), &rec); err != nil {
				panic(err)
			}
			first := runCLIRun(rec.ID)
			second := runCLIRun(rec.ID)
			observedFirstExit = first.exit
			observedSecondExit = second.exit
		})
		It("completes the initial run", func() { Expect(observedFirstExit).To(Equal(0)) })
		It("rejects rerunning the terminal session", func() { Expect(observedSecondExit).To(Equal(6)) })
	})
})

// firstIndexOf returns the first index of want in list, or -1.
func firstIndexOf(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}

// lastIndexOf returns the last index of want in list, or -1.
func lastIndexOf(list []string, want string) int {
	idx := -1
	for i, s := range list {
		if s == want {
			idx = i
		}
	}
	return idx
}

// newPausedSession creates a session and pauses it via a budget-5
// run, failing the spec when the pause setup itself breaks.
func newPausedSession() string {
	srv := fakeZaiServer(
		`{"choices":[{"delta":{"content":"hello world"}}]}`,
		`{"choices":[{"delta":{"content":" again"}}]}`,
	)
	withFakeZai(srv)
	created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
	if created.exit != 0 {
		panic("session new failed")
	}
	id := decodeNew(created.stdout).ID
	if pause := runArgv([]string{"session", "run", "--db", dbFor(), "--budget", "5", id}); pause.exit != 5 {
		panic("session pause setup failed")
	}
	return id
}

var _ = Describe("Session run explicit resume", func() {
	Context("rerunning a budget-paused session", func() {
		var observedExit int
		var observedResumedBeforeWork bool
		var observedLastType string
		var observedStatus string
		BeforeEach(func() {
			id := newPausedSession()
			// 20 exceeds the 17 the resumed stream consumes, so a
			// fresh limit completes while a carried-over pre-pause
			// budget would stop the run again.
			run := runArgv([]string{"session", "run", "--db", dbFor(), "--budget", "20", id})
			types := stdoutEventTypes(run.stdout)
			resumed, work := firstIndexOf(types, "session.resumed"), lastIndexOf(types, "user.message")
			observedExit = run.exit
			observedResumedBeforeWork = resumed >= 0 && work >= 0 && resumed < work
			observedLastType = types[len(types)-1]
			observedStatus = sessionStatusViaList(id)
		})
		It("exits 0 on the resumed run", func() { Expect(observedExit).To(Equal(0)) })
		It("emits session.resumed before the resumed turn work", func() {
			Expect(observedResumedBeforeWork).To(BeTrue())
		})
		It("completes the resumed run under the fresh budget", func() {
			Expect(observedLastType).To(Equal("turn.end"))
		})
		It("marks the resumed session completed", func() {
			Expect(observedStatus).To(Equal("completed"))
		})
	})

	Context("the resumed run gets a fresh bounded limit", func() {
		var observedExit int
		var observedCode string
		var observedStatus string
		var observedResumedCount int
		BeforeEach(func() {
			id := newPausedSession()
			run := runArgv([]string{"session", "run", "--db", dbFor(), "--budget", "5", id})
			observedExit = run.exit
			observedCode = stderrCode(run.stderr)
			observedStatus = sessionStatusViaList(id)
			resumed := 0
			for _, t := range stdoutEventTypes(runCLIEvents(id).stdout) {
				if t == "session.resumed" {
					resumed++
				}
			}
			observedResumedCount = resumed
		})
		It("stops the resumed run at the fresh budget", func() { Expect(observedExit).To(Equal(5)) })
		It("reports budget_exceeded again", func() { Expect(observedCode).To(Equal("budget_exceeded")) })
		It("re-pauses the session", func() { Expect(observedStatus).To(Equal("paused")) })
		It("resumes exactly once before the second stop", func() { Expect(observedResumedCount).To(Equal(1)) })
	})

	Context("rerunning a cancelled session", func() {
		var observedExit int
		var observedCode string
		BeforeEach(func() {
			srv := fakeZaiServer(`{"choices":[{"delta":{"content":"x"}}]}`)
			withFakeZai(srv)
			created := runCLINew("--provider", "z.ai", "--model", "glm-5.3", "--task", "greet")
			if created.exit != 0 {
				panic("session new failed")
			}
			id := decodeNew(created.stdout).ID
			if cancel := runArgv([]string{"session", "cancel", "--db", dbFor(), id}); cancel.exit != 0 {
				panic("session cancel setup failed")
			}
			run := runCLIRun(id)
			observedExit = run.exit
			observedCode = stderrCode(run.stderr)
		})
		It("rejects the rerun with the terminal exit status", func() { Expect(observedExit).To(Equal(6)) })
		It("reports session_terminal", func() { Expect(observedCode).To(Equal("session_terminal")) })
	})

	Context("a resume append failure blocks the rerun", func() {
		var observedExit int
		var observedCode string
		var observedStdoutLines int
		var observedStatus string
		var observedTypes []string
		BeforeEach(func() {
			id := newPausedSession()
			// Hold the session's single event-writer slot in this
			// process so the CLI's resume append is fenced off.
			st, err := store.Open(dbFor())
			if err != nil {
				panic(err)
			}
			DeferCleanup(func() { _ = st.Close() })
			held, err := st.NewEventWriter(context.Background(), id)
			if err != nil {
				panic(err)
			}
			DeferCleanup(func() { _ = held.Close() })
			run := runCLIRun(id)
			observedExit = run.exit
			observedCode = stderrCode(run.stderr)
			observedStdoutLines = len(lines(run.stdout))
			observedStatus = sessionStatusViaList(id)
			observedTypes = stdoutEventTypes(runCLIEvents(id).stdout)
		})
		It("exits with the internal failure status", func() { Expect(observedExit).To(Equal(1)) })
		It("surfaces the internal error code", func() { Expect(observedCode).To(Equal("internal")) })
		It("runs no turn work after the failed resume", func() {
			Expect(observedStdoutLines).To(Equal(0))
		})
		It("leaves the session paused and unresolved", func() {
			Expect(observedStatus).To(Equal("paused"))
		})
		It("persists no session.resumed event", func() {
			Expect(observedTypes).NotTo(ContainElement("session.resumed"))
		})
	})
})

var _ = Describe("Session run tool-surface loop", func() {
	Context("completes a loop run over an allowlisted tool", func() {
		var observedExit int
		var observedLastType string
		var observedCompleted bool
		var observedStatus string
		BeforeEach(func() {
			srv := fakeZaiServer(`{"choices":[{"delta":{"content":"loop done"},"finish_reason":"stop"}]}`)
			withFakeZai(srv)
			id := newLoopSession()
			run := runCLILoop(id, "--allow", "echo")
			got := lines(run.stdout)
			var last struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal([]byte(got[len(got)-1]), &last); err != nil {
				panic(err)
			}
			observedExit = run.exit
			observedLastType = last.Type
			observedCompleted = strings.Contains(string(last.Payload), `"status":"completed"`)
			observedStatus = sessionStatusViaList(id)
		})
		It("returns the expected exit status", func() { Expect(observedExit).To(Equal(0)) })
		It("emits turn.end as the final event", func() { Expect(observedLastType).To(Equal("turn.end")) })
		It("records completed status in the final payload", func() { Expect(observedCompleted).To(BeTrue()) })
		It("marks the session completed", func() { Expect(observedStatus).To(Equal("completed")) })
	})

	Context("stops at the loop budget with exit 5 and a paused session", func() {
		var observedExit int
		var observedCode string
		var observedFinalTypes []string
		var observedStatus string
		BeforeEach(func() {
			srv := fakeZaiServer(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"echo","arguments":"{}"}}]}}]}`,
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			)
			withFakeZai(srv)
			id := newLoopSession()
			run := runCLILoop(id, "--allow", "echo", "--budget", "1")
			types := stdoutEventTypes(run.stdout)
			observedExit = run.exit
			observedCode = stderrCode(run.stderr)
			observedFinalTypes = types[len(types)-2:]
			observedStatus = sessionStatusViaList(id)
		})
		It("returns the budget exit status", func() { Expect(observedExit).To(Equal(5)) })
		It("emits budget_exceeded on stderr", func() { Expect(observedCode).To(Equal("budget_exceeded")) })
		It("persists turn.end then session.paused as the final events", func() {
			Expect(observedFinalTypes).To(Equal([]string{"turn.end", "session.paused"}))
		})
		It("leaves the session paused", func() { Expect(observedStatus).To(Equal("paused")) })
	})

	Context("exits 3 with provider_error on a loop provider failure", func() {
		var observedExit int
		var observedCode string
		var observedStatus string
		BeforeEach(func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":{"code":"502","message":"down"}}`))
			}))
			DeferCleanup(srv.Close)
			withFakeZai(srv)
			id := newLoopSession()
			run := runCLILoop(id, "--allow", "echo")
			observedExit = run.exit
			observedCode = stderrCode(run.stderr)
			observedStatus = sessionStatusViaList(id)
		})
		It("returns the provider exit status", func() { Expect(observedExit).To(Equal(3)) })
		It("emits provider_error on stderr", func() { Expect(observedCode).To(Equal("provider_error")) })
		It("marks the session failed", func() { Expect(observedStatus).To(Equal("failed")) })
	})

	Context("routes --workdir onto the loop surface", func() {
		var observedExit int
		var observedLastType string
		var observedHasUserMessage bool
		BeforeEach(func() {
			srv := fakeZaiServer(`{"choices":[{"delta":{"content":"wired"},"finish_reason":"stop"}]}`)
			withFakeZai(srv)
			id := newLoopSession()
			run := runCLILoop(id, "--workdir", GinkgoT().TempDir(), "--allow", "echo")
			types := stdoutEventTypes(run.stdout)
			observedExit = run.exit
			observedLastType = types[len(types)-1]
			for _, t := range types {
				if t == "user.message" {
					observedHasUserMessage = true
				}
			}
		})
		It("returns the expected exit status", func() { Expect(observedExit).To(Equal(0)) })
		It("emits turn.end as the final event", func() { Expect(observedLastType).To(Equal("turn.end")) })
		It("drives the loop surface without a user.message projection", func() { Expect(observedHasUserMessage).To(BeFalse()) })
	})

	Context("passes --max-tokens through on the loop surface", func() {
		var observedMaxTokens float64
		BeforeEach(func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					panic(err)
				}
				var req struct {
					MaxTokens float64 `json:"max_tokens"`
				}
				if err := json.Unmarshal(body, &req); err != nil {
					panic(err)
				}
				observedMaxTokens = req.MaxTokens
				w.Header().Set("Content-Type", "text/event-stream")
				fl := w.(http.Flusher)
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				fl.Flush()
			}))
			DeferCleanup(srv.Close)
			withFakeZai(srv)
			id := newLoopSession()
			// 9000 sits above the coding-route ClampMaxTokens floor
			// (8192) so the configured value reaches the wire intact.
			run := runCLILoop(id, "--allow", "echo", "--max-tokens", "9000")
			if run.exit != 0 {
				panic("session run failed")
			}
		})
		It("sends max_tokens in the loop request body", func() { Expect(observedMaxTokens).To(Equal(9000.0)) })
	})

	Context("rejects rerunning a terminal session via loop flags", func() {
		var observedSecondExit int
		BeforeEach(func() {
			srv := fakeZaiServer(`{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`)
			withFakeZai(srv)
			id := newLoopSession()
			if first := runCLILoop(id, "--allow", "echo"); first.exit != 0 {
				panic("initial loop run failed")
			}
			observedSecondExit = runCLILoop(id, "--allow", "echo").exit
		})
		It("rejects the rerun with the terminal exit status", func() { Expect(observedSecondExit).To(Equal(6)) })
	})
})

var _ = Describe("Session run failure classification", func() {
	newSession := func(providerName string) string {
		created := runCLINew("--provider", providerName, "--model", "glm-5.3", "--task", "greet")
		if created.exit != 0 {
			panic("session new failed")
		}
		return decodeNew(created.stdout).ID
	}

	Context("an unclassified error", func() {
		It("exits 1", func() { Expect(exitCodeFor(errors.New("boom"))).To(Equal(1)) })
		It("reports the internal code", func() {
			Expect(asCliError(errors.New("boom")).Code).To(Equal("internal"))
		})
	})

	Context("a storage failure while recording the turn", func() {
		var run result
		BeforeEach(func() {
			id := newSession("z.ai")
			withProvider(failDeltaAppends(dbFor()))
			run = runCLIRun(id)
		})
		It("exits with the internal failure status", func() { Expect(run.exit).To(Equal(1)) })
		It("reports the internal code", func() { Expect(stderrCode(run.stderr)).To(Equal("internal")) })
		It("does not blame the provider", func() {
			Expect(stderrMessage(run.stderr)).NotTo(ContainSubstring("provider_error"))
		})
		It("reports the storage cause", func() {
			Expect(stderrMessage(run.stderr)).To(ContainSubstring("disk full"))
		})
	})

	Context("a provider HTTP failure", func() {
		var run result
		BeforeEach(func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"code":"429","message":"slow down"}}`))
			}))
			DeferCleanup(srv.Close)
			withFakeZai(srv)
			run = runCLIRun(newSession("z.ai"))
		})
		It("exits 3", func() { Expect(run.exit).To(Equal(3)) })
		It("reports provider_error", func() { Expect(stderrCode(run.stderr)).To(Equal("provider_error")) })
		It("names provider_error once in the message", func() {
			Expect(strings.Count(stderrMessage(run.stderr), "provider_error")).To(Equal(1))
		})
	})

	Context("a provider tool-protocol failure", func() {
		var run result
		BeforeEach(func() {
			withProvider(&scriptedStreamer{events: []provider.StreamEvent{
				{Err: &zai.ToolProtocolError{Reason: "duplicate tool ID"}}}})
			run = runCLIRun(newSession("z.ai"))
		})
		It("exits 3", func() { Expect(run.exit).To(Equal(3)) })
		It("reports provider_error", func() { Expect(stderrCode(run.stderr)).To(Equal("provider_error")) })
	})

	Context("a provider without streaming support", func() {
		var run result
		BeforeEach(func() {
			withProvider(plainProvider{})
			run = runCLIRun(newSession("z.ai"))
		})
		It("exits 3", func() { Expect(run.exit).To(Equal(3)) })
		It("reports provider_error", func() { Expect(stderrCode(run.stderr)).To(Equal("provider_error")) })
	})

	Context("a missing provider key", func() {
		var run result
		BeforeEach(func() {
			id := newSession("z.ai")
			isolatedProviderConfig()
			run = runCLIRun(id)
		})
		It("exits 3", func() { Expect(run.exit).To(Equal(3)) })
		It("reports provider_error", func() { Expect(stderrCode(run.stderr)).To(Equal("provider_error")) })
		It("names provider_error once in the message", func() {
			Expect(strings.Count(stderrMessage(run.stderr), "provider_error")).To(Equal(1))
		})
	})

	Context("an unknown FLOWSTATE_ANTHROPIC_AUTH on the anthropic route", func() {
		var run result
		BeforeEach(func() {
			id := newSession("anthropic")
			isolatedProviderConfig("FLOWSTATE_ANTHROPIC_AUTH=magic")
			run = runCLIRun(id)
		})
		It("exits 3", func() { Expect(run.exit).To(Equal(3)) })
		It("reports provider_error", func() { Expect(stderrCode(run.stderr)).To(Equal("provider_error")) })
	})

	DescribeTable("finishRun exit status",
		func(err error, want int) {
			exit, _ := finishRunOutcome(err)
			Expect(exit).To(Equal(want))
		},
		Entry("persistence failure", errors.New("append event seq 3: disk full"), 1),
		Entry("lease fence", app.ErrExecLoopFenced, 1),
		Entry("lease taken mid-run", fmt.Errorf("%w: %v", app.ErrExecLoopFenced, store.ErrLeaseFenced), 1),
		Entry("lease refused at acquire", &store.SessionBusyError{Item: "exec:s"}, 9),
		Entry("wrapped provider failure", fmt.Errorf("%w: %w", app.ErrProvider, errors.New("zai: api error 429")), 3),
		Entry("budget", app.ErrBudgetExceeded, 5),
		Entry("usage", app.ErrUsage, 2),
		Entry("cancellation", app.ErrSessionCancelled, 130),
	)

	DescribeTable("finishRun error code",
		func(err error, want string) {
			_, stderr := finishRunOutcome(err)
			Expect(stderrCode(stderr)).To(Equal(want))
		},
		Entry("persistence failure", errors.New("append event seq 3: disk full"), "internal"),
		Entry("lease fence", app.ErrExecLoopFenced, "internal"),
		Entry("lease taken mid-run", fmt.Errorf("%w: %v", app.ErrExecLoopFenced, store.ErrLeaseFenced), "internal"),
		Entry("lease refused at acquire", &store.SessionBusyError{Item: "exec:s"}, "session_busy"),
		Entry("wrapped provider failure", fmt.Errorf("%w: %w", app.ErrProvider, errors.New("zai: api error 429")),
			"provider_error"),
	)

	Context("a cancelled run whose reservation could not be settled", func() {
		var (
			exit   int
			stderr string
		)

		BeforeEach(func() {
			exit, stderr = finishRunOutcome(fmt.Errorf("%w: %w", app.ErrSessionCancelled,
				&app.SettleError{SessionID: "s1", Cause: errors.New("settle blocked"), Cancelled: app.ErrSessionCancelled}))
		})

		It("keeps exit 130", func() { Expect(exit).To(Equal(130)) })
		It("keeps the cancelled message", func() {
			Expect(stderr).To(ContainSubstring("interrupted; session cancelled"))
		})
		It("prints the settle failure naming the session", func() {
			Expect(stderr).To(ContainSubstring("reservation_settle_failed: session s1 is cancelled: settle blocked"))
		})
		It("prints one line more than a plain cancellation", func() {
			Expect(strings.Count(stderr, "\n")).To(Equal(2))
		})
	})

	Context("a swarm run cancelled while a child's reservation cannot be settled", func() {
		var (
			ids     []string
			childID string
			stderr  string
		)

		BeforeEach(func() {
			var err error
			ids, err = unsettledSwarmChildren(filepath.Join(GinkgoT().TempDir(), "swarm.db"), 1)
			childID = ids[0]
			if err == nil {
				panic("the swarm run did not report a failed settle")
			}
			_, stderr = finishRunOutcome(err)
		})

		It("prints the settle line from the producer's error", func() {
			Expect(stderr).To(ContainSubstring("reservation_settle_failed: session " + childID + ": "))
		})
		It("names the settle cause on that line", func() {
			Expect(stderr).To(ContainSubstring("settle blocked"))
		})
	})

	Context("a swarm run cancelled while two children's reservations cannot be settled", func() {
		var (
			ids    []string
			stderr string
		)

		BeforeEach(func() {
			var err error
			ids, err = unsettledSwarmChildren(filepath.Join(GinkgoT().TempDir(), "swarm.db"), 2)
			if err == nil {
				panic("the swarm run did not report a failed settle")
			}
			_, stderr = finishRunOutcome(err)
		})

		It("prints one settle line per child", func() {
			Expect(strings.Count(stderr, "reservation_settle_failed")).To(Equal(2))
		})
		It("names the first child before the second", func() {
			first := strings.Index(stderr, "session "+ids[0]+": ")
			second := strings.Index(stderr, "session "+ids[1]+": ")
			Expect(first >= 0 && first < second).To(BeTrue())
		})
	})

	It("prints no settle line for a plain cancellation", func() {
		_, stderr := finishRunOutcome(app.ErrSessionCancelled)
		Expect(stderr).NotTo(ContainSubstring("reservation_settle_failed"))
	})

	It("does not wrap a provider failure a second time", func() {
		_, stderr := finishRunOutcome(fmt.Errorf("%w: %w", app.ErrProvider, errors.New("zai: api error 429")))
		Expect(stderrMessage(stderr)).To(Equal("provider_error: zai: api error 429"))
	})
})

var _ = Describe("Session run truncation notice", func() {
	const noticeText = "cut off at the token limit"
	// runID creates a session and runs it against a scripted provider
	// whose stream ends with the given finish reason (none when empty),
	// on the single-turn path, or the loop path when loopFlags are given.
	// The real adapter emits no finish event on the tool-less path.
	runID := func(finish string, loopFlags ...string) (result, string) {
		events := []provider.StreamEvent{{Content: "partial"}}
		if finish != "" {
			events = append(events, provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: finish})
		}
		withProvider(&scriptedStreamer{events: events})
		id := newLoopSession()
		if len(loopFlags) == 0 {
			return runCLIRun(id), id
		}
		return runCLILoop(id, loopFlags...), id
	}
	run := func(finish string, loopFlags ...string) result {
		r, _ := runID(finish, loopFlags...)
		return r
	}

	DescribeTable("names the cut-off on stderr when the final turn ended at the limit",
		func(loopFlags ...string) {
			Expect(run("length", loopFlags...).stderr).To(ContainSubstring(noticeText))
		},
		Entry("single-turn path"),
	)

	DescribeTable("points at session doctor for the session",
		func(loopFlags ...string) {
			r, id := runID("length", loopFlags...)
			Expect(r.stderr).To(ContainSubstring("session doctor " + id))
		},
		Entry("single-turn path"),
	)

	DescribeTable("points at --max-tokens",
		func(loopFlags ...string) {
			Expect(run("length", loopFlags...).stderr).To(ContainSubstring("--max-tokens"))
		},
		Entry("single-turn path"),
	)

	DescribeTable("keeps exit 0 for a truncated answer",
		func(loopFlags ...string) {
			Expect(run("length", loopFlags...).exit).To(Equal(0))
		},
		Entry("single-turn path"),
	)

	DescribeTable("keeps the event stream ending in turn.end for a truncated answer",
		func(loopFlags ...string) {
			types := stdoutEventTypes(run("length", loopFlags...).stdout)
			Expect(types[len(types)-1]).To(Equal("turn.end"))
		},
		Entry("single-turn path"),
	)

	It("fails the loop path with exit 5 when the answer is cut off twice", func() {
		Expect(run("length", "--allow", "echo").exit).To(Equal(5))
	})

	DescribeTable("stays silent for a stop finish",
		func(loopFlags ...string) {
			Expect(run("stop", loopFlags...).stderr).To(BeEmpty())
		},
		Entry("single-turn path"),
		Entry("loop path", "--allow", "echo"),
	)

	DescribeTable("stays silent when the provider reports no finish reason",
		func(loopFlags ...string) {
			Expect(run("", loopFlags...).stderr).To(BeEmpty())
		},
		Entry("single-turn path"),
		Entry("loop path", "--allow", "echo"),
	)

	It("copies a loop result's finish reason onto the turn result", func() {
		res := toTurnResult(&app.Session{ID: "s1"}, &app.ExecLoopResult{FinishReason: "length"})
		Expect(res.FinishReason).To(Equal("length"))
	})

	It("keeps an empty loop finish reason empty on the turn result", func() {
		res := toTurnResult(&app.Session{ID: "s1"}, &app.ExecLoopResult{})
		Expect(res.FinishReason).To(BeEmpty())
	})
})

// writeManifestFixture writes an --allow-file manifest and returns its path.
func writeManifestFixture(body string) string {
	path := filepath.Join(GinkgoT().TempDir(), "allow.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		panic(err)
	}
	return path
}

var _ = Describe("Session run --workdir and the config allowlist", func() {
	Context("with --workdir alone and a config tool_allowlist", func() {
		var observedExit int
		var observedAdvertisesEcho bool
		BeforeEach(func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					panic(err)
				}
				observedAdvertisesEcho = strings.Contains(string(body), `"name":"echo"`)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			}))
			DeferCleanup(srv.Close)
			withFakeZai(srv)
			cfg := writeConfigFixture(`{"tool_allowlist":["echo"]}`)
			run := runCLILoop(newLoopSession(), "--config", cfg, "--workdir", GinkgoT().TempDir())
			observedExit = run.exit
		})
		It("runs the loop", func() { Expect(observedExit).To(Equal(0)) })
		It("advertises the configured tool to the provider", func() { Expect(observedAdvertisesEcho).To(BeTrue()) })
	})

	Context("with --allow-file and a config tool_allowlist", func() {
		var observedAdvertisesEcho bool
		var observedAdvertisesRead bool
		BeforeEach(func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					panic(err)
				}
				observedAdvertisesEcho = strings.Contains(string(body), `"name":"echo"`)
				observedAdvertisesRead = strings.Contains(string(body), `"name":"fs.read"`)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			}))
			DeferCleanup(srv.Close)
			withFakeZai(srv)
			cfg := writeConfigFixture(`{"tool_allowlist":["echo"]}`)
			manifest := writeManifestFixture(`["fs.read"]`)
			_ = runCLILoop(newLoopSession(), "--config", cfg, "--allow-file", manifest)
		})
		It("advertises the manifest tool", func() { Expect(observedAdvertisesRead).To(BeTrue()) })
		It("does not merge the config tool", func() { Expect(observedAdvertisesEcho).To(BeFalse()) })
	})

	for _, tc := range []struct {
		name       string
		withConfig bool
		extra      func() []string
	}{
		{"--workdir alone, no config", false, func() []string { return []string{"--workdir", GinkgoT().TempDir()} }},
		{"--workdir with a config that has no allowlist", true, func() []string { return []string{"--workdir", GinkgoT().TempDir()} }},
		{"--allow-file with an empty manifest", false, func() []string { return []string{"--allow-file", writeManifestFixture(`[]`)} }},
	} {
		Context("refuses to run with no tools: "+tc.name, func() {
			var run result
			var id string
			BeforeEach(func() {
				withFakeZai(fakeZaiServer(`{"choices":[{"delta":{"content":"invented"},"finish_reason":"stop"}]}`))
				id = newLoopSession()
				args := tc.extra()
				if tc.withConfig {
					args = append(args, "--config", writeConfigFixture(`{"default_provider":"z.ai"}`))
				}
				run = runCLILoop(id, args...)
			})
			It("exits with the usage status", func() { Expect(run.exit).To(Equal(2)) })
			It("emits the usage error code", func() { Expect(stderrCode(run.stderr)).To(Equal("usage")) })
			It("names --allow, --allow-file and tool_allowlist", func() {
				Expect(run.stderr).To(MatchRegexp(`--allow, --allow-file or .*tool_allowlist`))
			})
			It("does not complete the session", func() { Expect(sessionStatusViaList(id)).NotTo(Equal("completed")) })
		})
	}
})

var _ = Describe("Session run --agents", func() {
	var userAgents string

	putProfile := func(dir, name string) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			panic(err)
		}
		text := "---\nname: " + name + "\ndescription: d\ntools: [fs.read]\n---\nYou review.\n"
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(text), 0o600); err != nil {
			panic(err)
		}
	}

	BeforeEach(func() {
		config := GinkgoT().TempDir()
		for _, env := range []string{"XDG_CONFIG_HOME", "HOME", "APPDATA"} {
			GinkgoT().Setenv(env, config)
		}
		base, err := os.UserConfigDir()
		if err != nil {
			panic(err)
		}
		userAgents = filepath.Join(base, "flowstate", "agents")
		withFakeZai(fakeZaiServer(`{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`))
	})

	DescribeTable("exits 2 for a scope and an allowlist that disagree",
		func(flags ...string) {
			Expect(runCLILoop(newLoopSession(), flags...).exit).To(Equal(2))
		},
		Entry("delegate allowlisted without --agents", "--allow", "delegate"),
		Entry("--agents without delegate allowlisted", "--agents", "user", "--allow", "echo"),
		Entry("--agents with no allowlist", "--agents", "user"),
		Entry("an invalid scope", "--agents", "bogus", "--allow", "delegate"),
		Entry("an empty scope", "--agents=", "--allow", "delegate"),
	)

	It("names the missing allowlist entry on stderr", func() {
		run := runCLILoop(newLoopSession(), "--agents", "user", "--allow", "echo")
		Expect(run.stderr).To(ContainSubstring("--agents loads profiles but delegate is not allowlisted"))
	})

	It("names the missing flag on stderr", func() {
		Expect(runCLILoop(newLoopSession(), "--allow", "delegate").stderr).To(ContainSubstring("delegate needs --agents"))
	})

	It("exits 4 before anything runs when both directories hold the same profile", func() {
		workdir := GinkgoT().TempDir()
		putProfile(userAgents, "dup")
		putProfile(filepath.Join(workdir, ".flowstate", "agents"), "dup")
		run := runCLILoop(newLoopSession(), "--agents", "both", "--allow", "delegate", "--workdir", workdir)
		Expect(run.exit).To(Equal(4))
	})

	It("leaves the session untouched after that conflict", func() {
		workdir := GinkgoT().TempDir()
		putProfile(userAgents, "dup")
		putProfile(filepath.Join(workdir, ".flowstate", "agents"), "dup")
		id := newLoopSession()
		_ = runCLILoop(id, "--agents", "both", "--allow", "delegate", "--workdir", workdir)
		Expect(sessionStatusViaList(id)).To(Equal("active"))
	})

	It("runs with a loaded profile and delegate allowlisted", func() {
		putProfile(userAgents, "reviewer")
		run := runCLILoop(newLoopSession(), "--agents", "user", "--allow", "delegate", "--workdir", GinkgoT().TempDir())
		Expect(run.exit).To(Equal(0))
	})
	It("delegates without --workdir: the log has the call, the receipt and the result", func() {
		putProfile(userAgents, "reviewer")
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk := `{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`
			if requests.Add(1) == 1 {
				chunk = `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":` +
					`{"name":"delegate","arguments":"{\"agent\":\"reviewer\",\"task\":\"look\"}"}}]},"finish_reason":"tool_calls"}]}`
			}
			_, _ = w.Write([]byte("data: " + chunk + "\n\ndata: [DONE]\n\n"))
		}))
		DeferCleanup(srv.Close)
		withFakeZai(srv)
		run := runCLILoop(newLoopSession(), "--agents", "user", "--allow", "delegate")
		Expect(stdoutEventTypes(run.stdout)).To(ContainElements("tool.call", "delegation.completed", "tool.result"))
	})

	It("finds a project profile under --workdir", func() {
		workdir := GinkgoT().TempDir()
		putProfile(filepath.Join(workdir, ".flowstate", "agents"), "reviewer")
		var seen string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			seen = string(body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"))
		}))
		DeferCleanup(srv.Close)
		withFakeZai(srv)
		_ = runCLILoop(newLoopSession(), "--agents", "project", "--allow", "delegate", "--workdir", workdir)
		Expect(seen).To(ContainSubstring("- reviewer: d"))
	})
})

// toolThenAnswerServer serves a tool call on its first toolTurns requests
// and a final answer on every later one, counting requests.
func toolThenAnswerServer(toolTurns int32, requests *atomic.Int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		chunks := []string{`{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`}
		if n := requests.Add(1); n <= toolTurns {
			chunks = []string{
				fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":"echo","arguments":"{}"}}]}}]}`, n),
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			}
		}
		for _, c := range chunks {
			_, _ = w.Write([]byte("data: " + c + "\n\n"))
			fl.Flush()
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		fl.Flush()
	}))
	DeferCleanup(srv.Close)
	return srv
}

// readThenAnswerServer asks for fs.read of path on its first request and answers
// "done" afterwards.
func readThenAnswerServer(path string) *httptest.Server {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := `{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`
		if requests.Add(1) == 1 {
			args, err := json.Marshal(map[string]string{"path": path})
			if err != nil {
				panic(err)
			}
			call, err := json.Marshal(string(args))
			if err != nil {
				panic(err)
			}
			chunk = `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":` +
				`{"name":"fs.read","arguments":` + string(call) + `}}]},"finish_reason":"tool_calls"}]}`
		}
		_, _ = w.Write([]byte("data: " + chunk + "\n\ndata: [DONE]\n\n"))
	}))
	DeferCleanup(srv.Close)
	return srv
}

// toolResultPayload returns the payload of the first projected tool.result.
func toolResultPayload(out string) string {
	for _, l := range lines(out) {
		var e struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			panic(err)
		}
		if e.Type == "tool.result" {
			return string(e.Payload)
		}
	}
	return ""
}

var _ = Describe("Session run with a relative --workdir", func() {
	var payload string

	BeforeEach(func() {
		work := GinkgoT().TempDir()
		if err := os.WriteFile(filepath.Join(work, "big.txt"), []byte("relative-content"), 0o600); err != nil {
			panic(err)
		}
		previous, err := os.Getwd()
		if err != nil {
			panic(err)
		}
		if err := os.Chdir(work); err != nil {
			panic(err)
		}
		DeferCleanup(func() {
			if err := os.Chdir(previous); err != nil {
				panic(err)
			}
		})
		withFakeZai(readThenAnswerServer("big.txt"))
		payload = toolResultPayload(runCLILoop(newLoopSession(), "--allow", "fs.read", "--workdir", ".").stdout)
	})

	It("records a successful fs.read", func() { Expect(payload).To(ContainSubstring(`"ok":true`)) })
	It("returns the file content in the tool.result", func() { Expect(payload).To(ContainSubstring("relative-content")) })
})

var _ = Describe("Session run --max-turns", func() {
	var requests atomic.Int32

	// runWithTools runs a loop over echo that asks for the tool on its
	// first toolTurns turns, with the given extra flags.
	runWithTools := func(toolTurns int32, extra ...string) result {
		requests.Store(0)
		withFakeZai(toolThenAnswerServer(toolTurns, &requests))
		return runCLILoop(newLoopSession(), append([]string{"--allow", "echo"}, extra...)...)
	}

	DescribeTable("refuses a turn limit that is not 1 to 1000 with the usage exit",
		func(value string) {
			Expect(runWithTools(0, "--max-turns", value).exit).To(Equal(2))
		},
		Entry("zero", "0"),
		Entry("negative", "-1"),
		Entry("not a number", "abc"),
		Entry("above the bound", "1001"),
	)

	It("accepts the bound of 1000", func() {
		Expect(runWithTools(0, "--max-turns", "1000").exit).To(Equal(0))
	})

	It("refuses --max-turns without a tool loop with the usage exit", func() {
		withFakeZai(fakeZaiServer(`{"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}`))
		Expect(runCLILoop(newLoopSession(), "--max-turns", "3").exit).To(Equal(2))
	})

	It("completes a run that answers on turn 3 under --max-turns 3", func() {
		Expect(runWithTools(2, "--max-turns", "3").exit).To(Equal(0))
	})

	It("exits 5 for a run still asking for tools at --max-turns 2", func() {
		Expect(runWithTools(2, "--max-turns", "2").exit).To(Equal(5))
	})

	It("reports max_turns for a run still asking for tools at --max-turns 2", func() {
		Expect(stderrCode(runWithTools(2, "--max-turns", "2").stderr)).To(Equal("max_turns"))
	})

	It("stops after exactly 2 provider turns under --max-turns 2", func() {
		runWithTools(5, "--max-turns", "2")
		Expect(requests.Load()).To(Equal(int32(2)))
	})

	It("completes a run that answers on turn 25 by default", func() {
		Expect(runWithTools(24).exit).To(Equal(0))
	})

	It("exits 5 for a run still asking for tools at turn 25 by default", func() {
		Expect(runWithTools(25).exit).To(Equal(5))
	})
})

// seedCrashSession creates an active z.ai session in the database at db and
// lets seed append events to it through the store's writer.
func seedCrashSession(db string, seed func(w *store.EventWriter)) string {
	ctx := context.Background()
	st, err := app.OpenStore(db)
	must(err)
	defer func() { must(st.Close()) }()
	sess, err := app.CreateSession(ctx, st, "z.ai", "glm-5.3", app.DefaultHarness, "3f7a", "greet")
	must(err)
	w, err := st.NewEventWriter(ctx, sess.ID)
	must(err)
	defer w.Close()
	seed(w)
	return sess.ID
}

// tamperFirstEvent breaks the payload digest of the session's first event
// through a second connection, as disk corruption would.
func tamperFirstEvent(db, id string) {
	conn, err := sql.Open("sqlite", db)
	must(err)
	defer func() { _ = conn.Close() }()
	_, err = conn.Exec(`UPDATE events SET payload_json = payload_json || ' ' WHERE session_id = ? AND seq = 0`, id)
	must(err)
}

// loggedTypesBeforeFirst replays the session's log and returns the event types
// up to, not including, the first one of type stop.
func loggedTypesBeforeFirst(db, id, stop string) []string {
	st, err := app.OpenStore(db)
	must(err)
	defer func() { must(st.Close()) }()
	events, err := st.Replay(context.Background(), id)
	must(err)
	types := []string{}
	for _, e := range events {
		if e.Type == stop {
			break
		}
		types = append(types, e.Type)
	}
	return types
}

// unansweredDelegateLog appends a delegate call that no result follows and a
// session.interrupted after it, so no turn.start is left dangling.
func unansweredDelegateLog(w *store.EventWriter) {
	ctx := context.Background()
	_, err := w.Append(ctx, "tool:delegate", "tool.call", map[string]any{
		"tool": "delegate", "tool_call_id": "d1", "args": map[string]any{}})
	must(err)
	_, err = w.Append(ctx, "engine", "session.interrupted", map[string]any{"reason": "process_lost"})
	must(err)
}

var _ = Describe("Session run crash recovery", func() {
	Context("a corrupt log on an active session", func() {
		var run result
		BeforeEach(func() {
			id := seedCrashSession(dbFor(), func(*store.EventWriter) {})
			tamperFirstEvent(dbFor(), id)
			run = runCLIRun(id)
		})
		It("exits with the replay mismatch status", func() { Expect(run.exit).To(Equal(7)) })
		It("reports replay_mismatch", func() { Expect(stderrCode(run.stderr)).To(Equal("replay_mismatch")) })
	})

	Context("a delegate call left unanswered with no dangling turn", func() {
		It("answers the call before the first provider request", func() {
			withFakeZai(fakeZaiServer(`{"choices":[{"delta":{"content":"ok"}}]}`))
			id := seedCrashSession(dbFor(), unansweredDelegateLog)
			if run := runCLIRun(id); run.exit != 0 {
				panic("session run failed")
			}
			Expect(loggedTypesBeforeFirst(dbFor(), id, "assistant.delta")).To(ContainElement("tool.result"))
		})
	})
})

// crashedLog marks a session's log as a run that died mid-turn: provider
// activity after the initial turn.start and no turn.end.
func crashedLog(w *store.EventWriter) {
	_, err := w.Append(context.Background(), "engine", "provider.request", map[string]any{"model": "glm-5.3"})
	must(err)
}

// leaseAt reads the exec lease row of session id from the database at db through a store handle of its own.
func leaseAt(db, id string) (store.LeaseInfo, bool) {
	st, err := app.OpenStore(db)
	must(err)
	defer func() { must(st.Close()) }()
	info, found, err := st.ReadLease(context.Background(), "exec:"+id)
	must(err)
	return info, found
}

// holdLeaseAt takes the run lease of session id in the database at db from a second store handle: a live holder.
func holdLeaseAt(db, id string) {
	st, err := app.OpenStore(db)
	must(err)
	h, err := st.AcquireRunLease(context.Background(), "exec:"+id, "run:live")
	must(err)
	DeferCleanup(func() {
		must(h.Release(context.Background()))
		must(st.Close())
	})
}

// legacyLeaseAt writes a row with the legacy acquire, as the writers that have not moved still do: no machine, no lock.
func legacyLeaseAt(db, id, owner string) {
	st, err := app.OpenStore(db)
	must(err)
	defer func() { must(st.Close()) }()
	_, err = st.AcquireLease(context.Background(), "exec:"+id, owner)
	must(err)
}

// canAcquire reports whether the run lease of session id can be taken now, and releases it again.
func canAcquire(id string) bool { return canAcquireAt(dbFor(), id) }

// canAcquireAt is canAcquire for the database at db.
func canAcquireAt(db, id string) bool {
	st, err := app.OpenStore(db)
	must(err)
	defer func() { must(st.Close()) }()
	h, err := st.AcquireRunLease(context.Background(), "exec:"+id, "run:probe")
	if err != nil {
		return false
	}
	must(h.Release(context.Background()))
	return true
}

// stopChunk is one provider chunk that ends a turn.
const stopChunk = `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`

// observingZai answers every request with one stop chunk, after recording the session's lease row as a second store
// handle sees it while the run is in flight.
func observingZai(db, id string, seen *atomic.Value) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info, _ := leaseAt(db, id)
		seen.Store(info)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: " + stopChunk + "\n\ndata: [DONE]\n\n"))
	}))
	DeferCleanup(srv.Close)
	return srv
}

// runQuiet runs argv under ctx with its output discarded and returns the exit status.
func runQuiet(ctx context.Context, argv []string) int {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	must(err)
	defer func() { _ = null.Close() }()
	return dispatchContexted(ctx, argv, null, null)
}

// cancellingStreamer cancels the run's context as soon as the loop asks it for a turn.
type cancellingStreamer struct {
	scriptedStreamer
	cancel context.CancelFunc
}

func (c *cancellingStreamer) Stream(ctx context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	c.cancel()
	return c.scriptedStreamer.Stream(ctx, req)
}

// probeLeaseAtCompletion installs a trigger that records, each time a session is marked completed, how many lease
// rows its exec item has at that moment, and returns a reader of those counts.
func probeLeaseAtCompletion(db string) func() []int {
	conn, err := sql.Open("sqlite", db)
	must(err)
	defer func() { _ = conn.Close() }()
	_, err = conn.Exec(`CREATE TABLE lease_probe (n INTEGER)`)
	must(err)
	_, err = conn.Exec(`CREATE TRIGGER lease_probe_trg AFTER UPDATE OF status ON sessions WHEN NEW.status = 'completed' ` +
		`BEGIN INSERT INTO lease_probe SELECT count(*) FROM leases WHERE item = 'exec:' || NEW.id; END`)
	must(err)
	return func() []int {
		c, err := sql.Open("sqlite", db)
		must(err)
		defer func() { _ = c.Close() }()
		rows, err := c.Query(`SELECT n FROM lease_probe`)
		must(err)
		defer func() { _ = rows.Close() }()
		var out []int
		for rows.Next() {
			var n int
			must(rows.Scan(&n))
			out = append(out, n)
		}
		must(rows.Err())
		return out
	}
}

// leaseSurfaces are the two run surfaces the preamble covers: the text-only turn and the tool-surface loop.
var leaseSurfaces = []struct {
	name string
	args []string
}{{"text-only", nil}, {"loop", []string{"--allow", "echo"}}}

// releaseCases are the ways a run ends; each drives one run of session id.
var releaseCases = []struct {
	name string
	run  func(id string)
}{
	{"a completed run", func(id string) {
		withFakeZai(fakeZaiServer(stopChunk))
		runCLILoop(id)
	}},
	{"a provider failure", func(id string) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"502","message":"down"}}`))
		}))
		DeferCleanup(srv.Close)
		withFakeZai(srv)
		runCLILoop(id, "--allow", "echo")
	}},
	{"a max_turns failure", func(id string) {
		withFakeZai(fakeZaiServer(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"echo","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`))
		runCLILoop(id, "--allow", "echo", "--max-turns", "1")
	}},
	{"a budget stop", func(id string) {
		withFakeZai(fakeZaiServer(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"echo","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`))
		runCLILoop(id, "--allow", "echo", "--budget", "1")
	}},
	{"a cancellation", func(id string) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		withProvider(&cancellingStreamer{cancel: cancel})
		runQuiet(ctx, []string{"session", "run", "--db", dbFor(), "--allow", "echo", id})
	}},
	{"a panic in the run", func(id string) {
		old := providerResolver
		providerResolver = func(string) (provider.Provider, error) { panic("boom") }
		DeferCleanup(func() { providerResolver = old })
		func() {
			defer func() { _ = recover() }()
			runQuiet(context.Background(), []string{"session", "run", "--db", dbFor(), id})
		}()
	}},
}

var _ = Describe("Session run takes the judged run lease", func() {
	var id string

	BeforeEach(func() { id = seedCrashSession(dbFor(), crashedLog) })

	for _, sf := range leaseSurfaces {
		Context("a live holder, "+sf.name+" run", func() {
			var before string
			var run result
			BeforeEach(func() {
				holdLease(id)
				before = runCLIEvents(id).stdout
				run = runCLILoop(id, sf.args...)
			})
			It("is refused with the session_busy status", func() { Expect(run.exit).To(Equal(9)) })
			It("reports the session_busy code", func() { Expect(stderrCode(run.stderr)).To(Equal("session_busy")) })
			It("names the holder", func() {
				Expect(stderrMessage(run.stderr)).To(ContainSubstring("run:live"))
			})
			It("names the unlock command", func() {
				Expect(stderrMessage(run.stderr)).To(ContainSubstring("flowstate session unlock " + id))
			})
			It("leaves the log byte-identical", func() { Expect(runCLIEvents(id).stdout).To(Equal(before)) })
		})

		Context("a crashed row of this machine, "+sf.name+" run", func() {
			var run result
			var seen atomic.Value
			BeforeEach(func() {
				seedLeaseFor(id, "run:dead", store.MachineIdentity(), "deadhost", 1)
				withFakeZai(observingZai(dbFor(), id, &seen))
				run = runCLILoop(id, sf.args...)
			})
			It("runs to completion", func() { Expect(run.exit).To(Equal(0)) })
			It("takes the row over with the next token", func() {
				Expect(seen.Load().(store.LeaseInfo).Token).To(Equal(int64(2)))
			})
			It("holds it under a run:<uuid> owner during the run", func() {
				Expect(seen.Load().(store.LeaseInfo).Owner).To(HavePrefix("run:"))
			})
			It("holds it under an owner that is not the old constant", func() {
				Expect(seen.Load().(store.LeaseInfo).Owner).NotTo(Equal("cli"))
			})
			It("records the machine in the row", func() {
				Expect(seen.Load().(store.LeaseInfo).Machine).To(Equal(store.MachineIdentity()))
			})
			It("then recovers the crash", func() { Expect(stdoutEventTypes(run.stdout)).To(ContainElement("session.interrupted")) })
			It("releases the row after the run", func() {
				_, found := leaseAt(dbFor(), id)
				Expect(found).To(BeFalse())
			})
		})

		Context("the post-loop writers, "+sf.name+" run", func() {
			It("completes the session while the lease row is still held", func() {
				read := probeLeaseAtCompletion(dbFor())
				withFakeZai(fakeZaiServer(stopChunk))
				if run := runCLILoop(id, sf.args...); run.exit != 0 {
					panic("session run failed")
				}
				Expect(read()).To(Equal([]int{1}))
			})
		})
	}

	for _, owner := range []string{"delegate:0190-legacy", "compact:0190-legacy"} {
		Context("a live legacy row of owner "+owner, func() {
			var before string
			var run result
			BeforeEach(func() {
				legacyLeaseAt(dbFor(), id, owner)
				before = runCLIEvents(id).stdout
				run = runCLIRun(id)
			})
			It("is refused, not taken over", func() { Expect(run.exit).To(Equal(9)) })
			It("reports the session_busy code", func() { Expect(stderrCode(run.stderr)).To(Equal("session_busy")) })
			It("leaves the log byte-identical", func() { Expect(runCLIEvents(id).stdout).To(Equal(before)) })
			It("leaves the row with its owner", func() {
				info, _ := leaseAt(dbFor(), id)
				Expect(info.Owner).To(Equal(owner))
			})
			It("names the unlock command", func() {
				Expect(stderrMessage(run.stderr)).To(ContainSubstring("flowstate session unlock " + id))
			})
		})
	}

	for _, c := range releaseCases {
		Context("after "+c.name, func() {
			BeforeEach(func() { c.run(id) })
			It("has deleted the lease row", func() {
				_, found := leaseAt(dbFor(), id)
				Expect(found).To(BeFalse())
			})
			It("has released the lock for the next holder", func() { Expect(canAcquire(id)).To(BeTrue()) })
		})
	}
})

// A run reads the user's hook file by default (--hooks user), so no spec may see the real one: every spec
// starts with an empty user config directory, and those that need hooks install them with withUserHooks.
var _ = BeforeEach(func() {
	config := GinkgoT().TempDir()
	for _, env := range []string{"XDG_CONFIG_HOME", "HOME", "APPDATA"} {
		GinkgoT().Setenv(env, config)
	}
})

// userHook is one command hook of the user's hook file: its id, its point and the body of its sh script.
type userHook struct{ id, point, body string }

// withUserHooks installs the hooks as the user's hook file and points the user config directory at them.
func withUserHooks(hooks ...userHook) {
	config := GinkgoT().TempDir()
	for _, env := range []string{"XDG_CONFIG_HOME", "HOME", "APPDATA"} {
		GinkgoT().Setenv(env, config)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		panic(err)
	}
	dir := filepath.Join(base, "flowstate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		panic(err)
	}
	specs := []string{}
	for _, h := range hooks {
		if err := os.WriteFile(filepath.Join(dir, h.id+".sh"), []byte("#!/bin/sh\n"+h.body+"\n"), 0o700); err != nil {
			panic(err)
		}
		specs = append(specs, `{"id":"`+h.id+`","point":"`+h.point+`","kind":"command","argv":["./`+h.id+`.sh"]}`)
	}
	doc := `{"version":1,"hooks":[` + strings.Join(specs, ",") + `]}`
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), []byte(doc), 0o600); err != nil {
		panic(err)
	}
}

// eventSequence is the log of a session as one line: the event types in order, a hook.invoked shown as the
// point it fired at, and the streamed deltas left out.
func eventSequence(out string) string {
	seq := []string{}
	for _, l := range lines(out) {
		var e struct {
			Type    string `json:"type"`
			Payload struct {
				Point string `json:"point"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			panic(err)
		}
		switch e.Type {
		case "assistant.delta":
		case "hook.invoked":
			seq = append(seq, e.Payload.Point)
		default:
			seq = append(seq, e.Type)
		}
	}
	return strings.Join(seq, ",")
}

var _ = Describe("Session run-level hooks (ADR-012 packet 4a)", func() {
	if runtime.GOOS == "windows" {
		return // the hooks are sh scripts
	}
	allowAll := func() []userHook {
		return []userHook{{"p", "user.prompt", "exit 0"}, {"s", "session.start", "exit 0"}, {"e", "session.end", "exit 0"}}
	}
	var id string
	BeforeEach(func() {
		withFakeZai(fakeZaiServer(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
		id = newLoopSession()
	})

	Describe("a text-only run", func() {
		It("fires hooks.loaded, user.prompt, session.start and session.end in the ADR's order", func() {
			withUserHooks(allowAll()...)
			Expect(eventSequence(runCLIRun(id).stdout)).To(Equal("turn.start,hooks.loaded,user.prompt,hook.result," +
				"session.start,hook.result,user.message,assistant.message,turn.end,session.end,hook.result"))
		})
		It("lists a tool.before hook as inert", func() {
			withUserHooks(userHook{"g", "tool.before", "exit 0"})
			Expect(runCLIRun(id).stdout).To(ContainSubstring(`"inert":["g"]`))
		})
		It("fires no hook under --hooks none", func() {
			withUserHooks(userHook{"gate", "user.prompt", "exit 2"})
			Expect(runArgv([]string{"session", "run", "--db", dbFor(), "--hooks", "none", id}).exit).To(Equal(0))
		})
		Describe("refused by a user.prompt hook", func() {
			var run result
			BeforeEach(func() {
				withUserHooks(append([]userHook{{"gate", "user.prompt", "exit 2"}}, allowAll()[1:]...)...)
				run = runCLIRun(id)
			})
			It("exits 2", func() { Expect(run.exit).To(Equal(2)) })
			It("reports the code hook_refused", func() { Expect(stderrCode(run.stderr)).To(Equal("hook_refused")) })
			It("writes only the hook records, no message and no provider output", func() {
				Expect(eventSequence(runCLIEvents(id).stdout)).To(Equal("turn.start,hooks.loaded,user.prompt" +
					",hook.result"))
			})
			It("leaves the session active", func() { Expect(sessionStatusViaList(id)).To(Equal("active")) })
		})
	})

	Describe("a paused session refused by a user.prompt hook", func() {
		var run result
		BeforeEach(func() {
			withFakeZai(fakeZaiServer(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"echo","arguments":"{}"}}]}}]}`,
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			))
			if paused := runCLILoop(id, "--allow", "echo", "--budget", "1"); paused.exit != 5 {
				panic("the setup run did not pause: " + paused.stderr)
			}
			withUserHooks(userHook{"gate", "user.prompt", "exit 2"})
			run = runCLILoop(id, "--allow", "echo")
		})
		It("exits 2", func() { Expect(run.exit).To(Equal(2)) })
		It("stays paused", func() { Expect(sessionStatusViaList(id)).To(Equal("paused")) })
		It("writes no session.resumed", func() {
			Expect(eventSequence(runCLIEvents(id).stdout)).NotTo(ContainSubstring("session.resumed"))
		})
	})

	Describe("a loop run", func() {
		It("fires the run-level points around the loop", func() {
			withUserHooks(allowAll()...)
			seq := eventSequence(runCLILoop(id, "--allow", "echo").stdout)
			Expect(seq).To(MatchRegexp(`^turn\.start,hooks\.loaded,user\.prompt,hook\.result,session\.start,.*,session\.end,hook\.result$`))
		})
		It("writes hooks.loaded once", func() {
			withUserHooks(allowAll()...)
			Expect(strings.Count(eventSequence(runCLILoop(id, "--allow", "echo").stdout), "hooks.loaded")).To(Equal(1))
		})
		It("exits 2 when a user.prompt hook refuses", func() {
			withUserHooks(userHook{"gate", "user.prompt", "exit 2"})
			Expect(runCLILoop(id, "--allow", "echo").exit).To(Equal(2))
		})
		It("writes no user.message when a user.prompt hook refuses", func() {
			withUserHooks(userHook{"gate", "user.prompt", "exit 2"})
			_ = runCLILoop(id, "--allow", "echo")
			Expect(eventSequence(runCLIEvents(id).stdout)).NotTo(ContainSubstring("user.message"))
		})
	})
})

var _ = Describe("Session run failover wiring", func() {
	const keyed = `{"default_provider":"z.ai","default_model":"glm-5.3","failover_retries":0}`
	const unkeyed = `{"default_provider":"z.ai","default_model":"glm-5.3"}`

	// runWith creates a session and runs it, both under the given config, with the given loop flags.
	runWith := func(cfg string, p provider.Provider, loopFlags ...string) result {
		path := writeConfigFixture(cfg)
		created := runCLINew("--config", path, "--task", "greet")
		if created.exit != 0 {
			panic("session new failed: " + created.stderr)
		}
		withProvider(p)
		argv := append([]string{"session", "run", "--db", dbFor(), "--config", path}, loopFlags...)
		return runArgv(append(argv, decodeNew(created.stdout).ID))
	}
	closedStream := func() provider.Provider { return &scriptedStreamer{} }
	answer := func() provider.Provider {
		return &scriptedStreamer{events: []provider.StreamEvent{{Content: "hi"}, {Kind: provider.StreamEventFinish, FinishReason: "stop"}}}
	}

	It("leaves a text-only run with no failover key unchanged: a zero-event close still completes", func() {
		Expect(runWith(unkeyed, closedStream()).exit).To(Equal(0))
	})

	It("leaves a loop run with no failover key unchanged: a zero-event close still completes", func() {
		Expect(runWith(unkeyed, closedStream(), "--allow", "echo").exit).To(Equal(0))
	})

	It("treats a text-only zero-event close as a provider failure when a tuning key is set", func() {
		Expect(runWith(keyed, closedStream()).exit).To(Equal(3))
	})

	It("treats a loop zero-event close as a provider failure when a tuning key is set", func() {
		Expect(runWith(keyed, closedStream(), "--allow", "echo").exit).To(Equal(3))
	})

	It("still completes a keyed text-only run whose provider answers", func() {
		Expect(runWith(keyed, answer()).exit).To(Equal(0))
	})

	It("returns a typed failure unchanged as the run's provider error", func() {
		failing := &scriptedStreamer{events: []provider.StreamEvent{{Err: provider.NewFailure(provider.ClassQuota, 402, errors.New("spent"))}}}
		Expect(runWith(keyed, failing).exit).To(Equal(3))
	})
})

// chainCall is one request a chainProvider saw.
type chainCall struct{ provider, credential, model string }

// chainLog records the requests of every chainProvider of a spec, and the waits the decorator asked for, in order.
type chainLog struct {
	mu      sync.Mutex
	calls   []chainCall
	waits   []time.Duration
	onSleep func() // runs inside the injected sleep, as a cancel arriving during the backoff does
}

func (l *chainLog) record(c chainCall) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, c)
}

// sleep is the failoverDeps seam of a spec: it records the wait and returns at once, with the run's error when it ended.
func (l *chainLog) sleep(ctx context.Context, d time.Duration) error {
	l.mu.Lock()
	l.waits = append(l.waits, d)
	l.mu.Unlock()
	if l.onSleep != nil {
		l.onSleep()
	}
	return ctx.Err()
}

// to is the requests one provider saw.
func (l *chainLog) to(name string) []chainCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []chainCall
	for _, c := range l.calls {
		if c.provider == name {
			out = append(out, c)
		}
	}
	return out
}

// slept is how many waits the decorator asked the injected sleep for.
func (l *chainLog) slept() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.waits)
}

// chainProvider is a streaming provider that holds its own credential and replays its script on every request.
type chainProvider struct {
	scriptedStreamer
	name, credential string
	log              *chainLog
}

func (p *chainProvider) Name() string { return p.name }

func (p *chainProvider) Stream(ctx context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	p.log.record(chainCall{provider: p.name, credential: p.credential, model: req.Model})
	return p.scriptedStreamer.Stream(ctx, req)
}

// rateLimited is a script whose only event is a 429 whose text holds a secret the run must never repeat.
func rateLimited() []provider.StreamEvent {
	return []provider.StreamEvent{{Err: provider.NewFailure(provider.ClassRateLimit, 429,
		errors.New("slow down: Authorization: Bearer sk-live-12345"))}}
}

// answers is a script that streams one delta and finishes.
func answers() []provider.StreamEvent {
	return []provider.StreamEvent{{Content: "hi"}, {Kind: provider.StreamEventFinish, FinishReason: "stop"}}
}

// withChain installs a resolver and the failoverDeps seam that records its sleeps and never waits; resolve answers
// each provider name the chain asks for, and both are restored after the spec.
func withChain(log *chainLog, resolve func(name string) (provider.Provider, error)) {
	oldResolver, oldDeps := providerResolver, failoverDeps
	providerResolver = resolve
	failoverDeps = app.FailoverDeps{Sleep: log.sleep, Rand: func() float64 { return 0 }}
	DeferCleanup(func() { providerResolver, failoverDeps = oldResolver, oldDeps })
}

// chainProviders is the resolver of a chain from z.ai to anthropic, each provider with a credential of its own; a
// fallback of nil or an error given in place of anthropic's provider is what the resolver answers for it.
func chainProviders(log *chainLog, head, fallback []provider.StreamEvent) func(string) (provider.Provider, error) {
	known := map[string]provider.Provider{
		"z.ai":      &chainProvider{scriptedStreamer: scriptedStreamer{events: head}, name: "z.ai", credential: "head-key", log: log},
		"anthropic": &chainProvider{scriptedStreamer: scriptedStreamer{events: fallback}, name: "anthropic", credential: "fallback-key", log: log},
	}
	return func(name string) (provider.Provider, error) {
		if p, ok := known[name]; ok {
			return p, nil
		}
		return nil, fmt.Errorf("unknown provider %s", name)
	}
}

// chainConfig writes an explicit --config for a session on z.ai/glm-5.3 with one fallback, the given retries and a
// state file of its own, and returns the path of the config and of the state file.
func chainConfig(retries int) (cfg, state string) {
	state = filepath.Join(GinkgoT().TempDir(), "health.json")
	return chainConfigAt(state, retries), state
}

// chainConfigAt is chainConfig with the state file at the given path.
func chainConfigAt(state string, retries int) string {
	raw, err := json.Marshal(map[string]any{"default_provider": "z.ai", "default_model": "glm-5.3",
		"failover_chain": []string{"anthropic/claude-sonnet-5-5"}, "failover_retries": retries, "failover_state_path": state})
	if err != nil {
		panic(err)
	}
	return writeConfigFixture(string(raw))
}

// runChain creates a session under the config and runs it through the real command.
func runChain(cfg string) result {
	created := runCLINew("--config", cfg, "--task", "greet")
	if created.exit != 0 {
		panic("session new failed: " + created.stderr)
	}
	return runArgv([]string{"session", "run", "--db", dbFor(), "--config", cfg, decodeNew(created.stdout).ID})
}

// terminalFailure is how a run that exhausted its chain ended: its exit, contract code, attempts entries and whether
// they leaked the secret.
type terminalFailure struct {
	exit     int
	code     string
	attempts int
	leaked   bool
}

// attemptsOf is the attempts entries of the provider.error event a run printed.
func attemptsOf(stdout string) []any {
	for _, l := range lines(stdout) {
		var e struct {
			Type    string `json:"type"`
			Payload struct {
				Attempts []any `json:"attempts"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			panic(err)
		}
		if e.Type == "provider.error" {
			return e.Payload.Attempts
		}
	}
	return nil
}

// processStderr runs fn with the process's own stderr captured: the cooldown store reports an unusable file there,
// not on the command's stderr.
func processStderr(fn func()) string {
	old := os.Stderr
	r, w, err := os.Pipe()
	must(err)
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	os.Stderr = old
	must(w.Close())
	return <-done
}

// cooldownKeys is the keys of the cooldown file; a missing file has none.
func cooldownKeys(state string) []string {
	raw, err := os.ReadFile(state)
	if err != nil {
		return nil
	}
	var doc map[string]int64
	if err := json.Unmarshal(raw, &doc); err != nil {
		panic(err)
	}
	keys := make([]string, 0, len(doc))
	for k := range doc {
		keys = append(keys, k)
	}
	return keys
}

var _ = Describe("Session run on a failover chain", func() {
	var (
		log   *chainLog
		cfg   string
		state string
	)

	// resolveWith installs the chain's resolver with the given scripts for the head and the fallback.
	resolveWith := func(headScript, fallbackScript []provider.StreamEvent) {
		withChain(log, chainProviders(log, headScript, fallbackScript))
	}

	BeforeEach(func() {
		log = &chainLog{}
		cfg, state = chainConfig(1)
	})

	Context("whose head is rate limited", func() {
		var run result
		BeforeEach(func() {
			resolveWith(rateLimited(), answers())
			run = runChain(cfg)
		})

		It("completes on the fallback", func() { Expect(run.exit).To(BeZero()) })
		It("waits through the injected sleep once", func() { Expect(log.slept()).To(Equal(1)) })
		It("tries the head twice before it hops", func() { Expect(log.to("z.ai")).To(HaveLen(2)) })
		It("sends the hop to the fallback once", func() { Expect(log.to("anthropic")).To(HaveLen(1)) })
		It("sends the fallback only its own credential", func() { Expect(log.to("anthropic")[0].credential).To(Equal("fallback-key")) })
		It("records the switch in the log", func() { Expect(stdoutEventTypes(run.stdout)).To(ContainElement("provider.failover")) })
		It("cools the head in the shared file", func() { Expect(cooldownKeys(state)).To(ContainElement("z.ai/glm-5.3")) })
		It("leaves the secret out of stdout", func() { Expect(run.stdout).NotTo(ContainSubstring("sk-live-12345")) })
		It("leaves the secret out of stderr", func() { Expect(run.stderr).NotTo(ContainSubstring("sk-live-12345")) })
		It("leaves the secret out of the cooldown file", func() {
			raw, err := os.ReadFile(state)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).NotTo(ContainSubstring("sk-live-12345"))
		})
		It("leaves the state path out of stdout", func() { Expect(run.stdout).NotTo(ContainSubstring(state)) })
	})

	It("starts a second session on the fallback once the first marked the head in the shared file", func() {
		resolveWith(rateLimited(), answers())
		runChain(cfg)
		before := len(log.to("z.ai"))
		runChain(cfg)
		Expect(log.to("z.ai")).To(HaveLen(before))
	})

	DescribeTable("ends a failed hop as the terminal provider_error with one attempt and no panic",
		func(fallback provider.Provider, fallbackErr error) {
			resolve := chainProviders(log, rateLimited(), answers())
			withChain(log, func(name string) (provider.Provider, error) {
				if name == "anthropic" {
					return fallback, fallbackErr
				}
				return resolve(name)
			})
			run := runChain(chainConfigAt(state, 0))
			attempts := attemptsOf(run.stdout)
			Expect(terminalFailure{run.exit, stderrCode(run.stderr), len(attempts), strings.Contains(fmt.Sprint(attempts), "sk-live-12345")}).
				To(Equal(terminalFailure{exit: 3, code: "provider_error", attempts: 1}))
		},
		Entry("a resolver error", nil, errors.New("no credential")),
		Entry("a nil provider", nil, nil),
		Entry("a provider that does not stream", plainProvider{}, nil),
	)

	Context("whose head fails after its first delta", func() {
		var run result
		BeforeEach(func() {
			resolveWith([]provider.StreamEvent{{Content: "partial"}, rateLimited()[0]}, answers())
			run = runChain(cfg)
		})

		It("is terminal as a provider error", func() { Expect(run.exit).To(Equal(3)) })
		It("never calls the fallback", func() { Expect(log.to("anthropic")).To(BeEmpty()) })
		It("never retries the head", func() { Expect(log.to("z.ai")).To(HaveLen(1)) })
		It("never waits", func() { Expect(log.slept()).To(BeZero()) })
		It("still marks the head", func() { Expect(cooldownKeys(state)).To(ContainElement("z.ai/glm-5.3")) })
	})

	Context("whose state file cannot be used", func() {
		var run result
		var notice string
		BeforeEach(func() {
			parent := filepath.Join(GinkgoT().TempDir(), "file")
			must(os.WriteFile(parent, []byte("x"), 0o600))
			state = filepath.Join(parent, "health.json") // a regular file as the parent: no chmod, so it holds on Windows
			resolveWith(answers(), answers())
			notice = processStderr(func() { run = runChain(chainConfigAt(state, 1)) })
		})

		It("lets the run complete on the head", func() { Expect(run.exit).To(BeZero()) })
		It("prints one stderr line saying the file is not used", func() {
			Expect(strings.Count(notice, "failover cooldown file not used")).To(Equal(1))
		})
	})

	Context("cancelled inside the backoff", func() {
		var exit int
		var id string
		BeforeEach(func() {
			resolveWith(rateLimited(), answers())
			id = decodeNew(runCLINew("--config", cfg, "--task", "greet").stdout).ID
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			log.onSleep = cancel
			exit = runQuiet(ctx, []string{"session", "run", "--db", dbFor(), "--config", cfg, id})
		})

		It("exits 130", func() { Expect(exit).To(Equal(exitSigint)) })
		It("sends no request to the fallback", func() { Expect(log.to("anthropic")).To(BeEmpty()) })
		It("records no provider.error", func() { Expect(runCLIEvents(id).stdout).NotTo(ContainSubstring("provider.error")) })
		It("keeps the head's cooldown", func() { Expect(cooldownKeys(state)).To(ContainElement("z.ai/glm-5.3")) })
	})

	It("leaves a run with no failover key on the undecorated streamer", func() {
		s := &scriptedStreamer{}
		got, err := failoverStreamer(s, &app.Session{Provider: "z.ai", ModelID: "glm-5.3"}, &flags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(BeIdenticalTo(s))
	})

	Context("with no failover key", func() {
		var run result
		BeforeEach(func() {
			resolveWith(answers(), answers())
			run = runChain(writeConfigFixture(`{"default_provider":"z.ai","default_model":"glm-5.3"}`))
		})

		It("writes no failover event", func() { Expect(stdoutEventTypes(run.stdout)).NotTo(ContainElement("provider.failover")) })
		It("never waits", func() { Expect(log.slept()).To(BeZero()) })
	})
})
