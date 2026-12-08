package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gtypes "github.com/onsi/gomega/types"

	"github.com/baphled/flowstate/internal/agent"
	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/tool"
)

// delegateFixture is one parent session with a pool, a workdir and a scripted
// provider; every spec builds its own.
type delegateFixture struct {
	st       *store.Store
	parent   *store.Session
	pool     *BudgetPool
	workdir  string
	streamer *execLoopStreamer
	profile  agent.Profile
	dbPath   string
}

const delegateParentPool int64 = 100

const delegateBodyPrompt = "You review. You do not edit."

// check panics on a setup failure; must returns v or panics likewise.
func check(err error) {
	if err != nil {
		panic(err)
	}
}

func must[T any](v T, err error) T {
	check(err)
	return v
}

func newDelegateFixture(turns ...[]provider.StreamEvent) *delegateFixture {
	return newDelegateFixtureOn(must(store.OpenMemory()), "", turns...)
}

// newDelegateFileFixture is newDelegateFixture on a real database file under the spec's temp
// directory, so a spec can read or alter it through a second connection.
func newDelegateFileFixture(turns ...[]provider.StreamEvent) *delegateFixture {
	path := filepath.Join(GinkgoT().TempDir(), "delegate.db")
	return newDelegateFixtureOn(must(store.Open(path)), path, turns...)
}

func newDelegateFixtureOn(st *store.Store, path string, turns ...[]provider.StreamEvent) *delegateFixture {
	DeferCleanup(func() { _ = st.Close() })
	ctx := context.Background()
	parent := must(st.CreateSession(ctx, "parent-session", "scripted", "parent-model", "harness", "sha"))
	check(st.SetBudgetPool(ctx, parent.ID, delegateParentPool))
	w := must(st.NewEventWriter(ctx, parent.ID))
	if _, err := w.Append(ctx, session.ActorUser, session.TypeTurnStart, map[string]any{"task": "parent task"}); err != nil {
		panic(err)
	}
	check(w.Close())
	return &delegateFixture{
		st: st, dbPath: path, parent: parent, pool: NewBudgetPool(delegateParentPool), workdir: GinkgoT().TempDir(),
		streamer: &execLoopStreamer{turns: turns},
		profile: agent.Profile{
			Name: "reviewer", Description: "reviews", Tools: []string{"fs.read"}, Model: agent.InheritModel,
			MaxTurns: 3, Path: "/profiles/reviewer.md", SHA256: "feedface", Body: delegateBodyPrompt,
		},
	}
}

func (f *delegateFixture) request() DelegateRequest {
	return DelegateRequest{
		Store: f.st, Parent: f.parent, Streamer: f.streamer, Pool: f.pool,
		ParentWorkdir: f.workdir, Profile: f.profile, Task: "review the change",
	}
}

func (f *delegateFixture) events(id, typ string) []store.RecordedEvent {
	all := must(f.st.Replay(context.Background(), id))
	var out []store.RecordedEvent
	for _, e := range all {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func (f *delegateFixture) status(id string) string {
	s := must(f.st.GetSession(context.Background(), id))
	return s.Status
}

func (f *delegateFixture) reservation(id string) store.BudgetReservation {
	r := must(f.st.ReservationFor(context.Background(), id))
	return r
}

func (f *delegateFixture) sessionCount() int {
	all := must(f.st.ListSessions(context.Background(), ""))
	return len(all)
}

// receiptPayload decodes the parent's single delegation.completed receipt.
func (f *delegateFixture) receiptPayload() map[string]any {
	evs := f.events(f.parent.ID, TypeDelegationCompleted)
	if len(evs) != 1 {
		panic("expected exactly one delegation receipt")
	}
	var m map[string]any
	check(json.Unmarshal([]byte(evs[0].PayloadJSON), &m))
	return m
}

func finishText(text string) []provider.StreamEvent {
	return []provider.StreamEvent{provText(text), provFinish()}
}

func callTurn(c provider.ToolCall) []provider.StreamEvent {
	return []provider.StreamEvent{provCall(c), provFinish()}
}

func writeCallID(id string) provider.ToolCall {
	c := writeCall()
	c.ID = id
	return c
}

func writeCall() provider.ToolCall {
	return provider.ToolCall{ID: "w1", Name: "fs.write", Arguments: json.RawMessage(`{"path":"new.txt","content":"x"}`)}
}

type blockingStreamer struct {
	execLoopStreamer
	started chan struct{}
	once    sync.Once
}

func (b *blockingStreamer) Stream(ctx context.Context, _ *provider.ChatRequest) <-chan provider.StreamEvent {
	b.once.Do(func() { close(b.started) })
	out := make(chan provider.StreamEvent)
	go func() {
		<-ctx.Done()
		close(out)
	}()
	return out
}

// cutStreamer answers a child's first request with text and one tool call, then holds its second
// until ctx ends: a run cut mid-turn, whose log already shows the run's activity, as a crash
// recovery reads it. started closes when the second request is reached.
type cutStreamer struct {
	execLoopStreamer
	started chan struct{}
	once    sync.Once
}

func newCutStreamer() *cutStreamer {
	return &cutStreamer{execLoopStreamer: execLoopStreamer{turns: [][]provider.StreamEvent{
		{provText("partial"), provCall(echoCall("c1")), provFinish()},
	}}, started: make(chan struct{})}
}

func (c *cutStreamer) Stream(ctx context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	if len(c.reqs) == 0 {
		return c.execLoopStreamer.Stream(ctx, req)
	}
	c.once.Do(func() { close(c.started) })
	out := make(chan provider.StreamEvent)
	go func() {
		<-ctx.Done()
		close(out)
	}()
	return out
}

// cutRequest is the fixture's request under a cut streamer, with a profile whose tool call carries
// the child to the request the cut waits for.
func (f *delegateFixture) cutRequest() (DelegateRequest, *cutStreamer) {
	cut := newCutStreamer()
	req := f.request()
	req.Profile.Tools, req.Streamer = []string{"echo"}, cut
	return req, cut
}

// cutDelegatedChild runs a child under req until reached closes, cancels the run with cause and
// returns how RunDelegatedChild settled the child: the child a job's shutdown or a client's cancel
// cuts mid-run. A child that never reaches the request, or never returns once cut, is a setup failure.
func cutDelegatedChild(req DelegateRequest, reached <-chan struct{}, cause error) (DelegateResult, error) {
	cctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	type outcome struct {
		res DelegateResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		r, e := RunDelegatedChild(cctx, req)
		done <- outcome{r, e}
	}()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		panic("the child never reached the provider")
	}
	cancel(cause)
	select {
	case o := <-done:
		return o.res, o.err
	case <-time.After(10 * time.Second):
		panic("the child loop did not return after it was cut")
	}
}

// interruptedReasons lists the reasons of id's session.interrupted events, in log order.
func interruptedReasons(f *delegateFixture, id string) []string {
	var out []string
	for _, e := range f.events(id, TypeSessionInterrupted) {
		out = append(out, payloadFieldText(e.PayloadJSON, "reason"))
	}
	return out
}

// withStoreFile runs a statement on the database at path through a connection of its own, as a later
// process reaches the file.
func withStoreFile(path, stmt string) {
	db := must(sql.Open("sqlite", "file:"+path))
	defer func() { _ = db.Close() }()
	_, err := db.Exec(stmt)
	check(err)
}

// refuseInterruptedAppend makes the database at path refuse every session.interrupted insert, through
// any connection, as a store that cannot record the marker; allowInterruptedAppend lifts that for the
// next run.
func refuseInterruptedAppend(path string) {
	withStoreFile(path, `CREATE TRIGGER refuse_interrupted BEFORE INSERT ON events WHEN NEW.type = '`+TypeSessionInterrupted+
		`' BEGIN SELECT RAISE(ABORT, 'interrupted refused'); END`)
}

func allowInterruptedAppend(path string) { withStoreFile(path, `DROP TRIGGER refuse_interrupted`) }

// lateDeadlineCtx expires with context.DeadlineExceeded only when expire is
// called, so a spec can arm the deadline after the provider has been reached.
type lateDeadlineCtx struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newLateDeadlineCtx() *lateDeadlineCtx {
	return &lateDeadlineCtx{Context: context.Background(), done: make(chan struct{})}
}

func (c *lateDeadlineCtx) Done() <-chan struct{} { return c.done }

func (c *lateDeadlineCtx) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *lateDeadlineCtx) expire() { c.once.Do(func() { close(c.done) }) }

type panicStreamer struct{ execLoopStreamer }

func (*panicStreamer) Stream(context.Context, *provider.ChatRequest) <-chan provider.StreamEvent {
	panic("provider exploded")
}

type captureSink struct{ types []string }

func (c *captureSink) Append(_ context.Context, _, typ string, _ any) (int64, error) {
	c.types = append(c.types, typ)
	return int64(len(c.types)), nil
}

// escapeEntries are the working directories a child must be refused; each
// refusal is the one uniform message, which names neither the parent's directory
// nor the directory outside it.
func escapeEntries() []TableEntry {
	entries := []TableEntry{
		Entry("a parent-relative escape", func(*delegateFixture) string { return "../" }),
		Entry("an absolute directory elsewhere", func(*delegateFixture) string { return GinkgoT().TempDir() }),
		Entry("a missing subdirectory", func(*delegateFixture) string { return "absent" }),
		Entry("a file", func(f *delegateFixture) string {
			check(os.WriteFile(filepath.Join(f.workdir, "afile"), []byte("x"), 0o600))
			return "afile"
		}),
		Entry("a path that cleans to outside through a missing component", func(f *delegateFixture) string {
			return f.workdir + string(filepath.Separator) + "trap" + string(filepath.Separator) + ".." + string(filepath.Separator) + ".." + string(filepath.Separator) + "x"
		}),
	}
	if runtime.GOOS != "windows" {
		entries = append(entries, Entry("a symlink that leaves the parent's directory", func(f *delegateFixture) string {
			check(os.Symlink(GinkgoT().TempDir(), filepath.Join(f.workdir, "out")))
			return "out"
		}), Entry("a symlink to a missing directory", func(f *delegateFixture) string {
			check(os.Symlink(filepath.Join(GinkgoT().TempDir(), "gone"), filepath.Join(f.workdir, "dangling")))
			return "dangling"
		}), Entry("a path through a symlink that leaves the parent's directory", func(f *delegateFixture) string {
			check(os.Symlink(GinkgoT().TempDir(), filepath.Join(f.workdir, "out")))
			return "out/x"
		}))
	}
	return entries
}

var _ = Describe("confineChildWorkdir with a relative parent", func() {
	var base string

	BeforeEach(func() {
		base = GinkgoT().TempDir()
		check(os.Mkdir(filepath.Join(base, "sub"), 0o750))
		previous, err := os.Getwd()
		check(err)
		check(os.Chdir(base))
		DeferCleanup(func() { check(os.Chdir(previous)) })
	})

	It("accepts an absolute child inside a relative parent", func() {
		// The child is named by its physical path: on macOS the temporary directory
		// sits behind a symlink and a relative parent is anchored at the physical
		// current directory.
		got, err := confineChildWorkdir(".", filepath.Join(resolvedPath(base), "sub"))
		check(err)
		Expect(got).To(Equal(resolvedPath(filepath.Join(base, "sub"))))
	})
	It("accepts a relative child of a relative parent", func() {
		got, err := confineChildWorkdir(".", "sub")
		check(err)
		Expect(got).To(Equal(resolvedPath(filepath.Join(base, "sub"))))
	})
	It("returns an absolute directory when the child is empty", func() {
		got, err := confineChildWorkdir(".", "")
		check(err)
		Expect(filepath.IsAbs(got)).To(BeTrue())
	})
	It("refuses a child that leaves a relative parent", func() {
		_, err := confineChildWorkdir("sub", "..")
		Expect(err).To(MatchError(errWorkdirRefused()))
	})
})

// resolvedPath is dir with symbolic links resolved (temp dirs may sit behind one).
func resolvedPath(dir string) string {
	resolved, err := filepath.EvalSymlinks(dir)
	check(err)
	return resolved
}

var _ = Describe("RunDelegatedChild", func() {
	var ctx context.Context
	BeforeEach(func() { ctx = context.Background() })

	Describe("a completed child", func() {
		var f *delegateFixture
		var res DelegateResult
		BeforeEach(func() {
			f = newDelegateFixture(finishText("all good"))
			res = must(RunDelegatedChild(ctx, f.request()))
		})

		It("reports the completed status", func() { Expect(res.Status).To(Equal(DelegateStatusCompleted)) })
		It("returns the child's final message", func() { Expect(res.FinalContent).To(Equal("all good")) })
		It("counts the provider turns", func() { Expect(res.Turns).To(Equal(int64(1))) })
		It("leaves the parent active", func() { Expect(f.status(f.parent.ID)).To(Equal("active")) })
		It("marks the child session completed", func() { Expect(f.status(res.ChildID)).To(Equal("completed")) })
		It("sends the profile body as the first, system message", func() {
			Expect(f.streamer.reqs[0].Messages[0]).To(Equal(provider.Message{Role: "system", Content: delegateBodyPrompt}))
		})
		It("sends the task as the user message after it", func() {
			Expect(f.streamer.reqs[0].Messages[1]).To(Equal(provider.Message{Role: "user", Content: "review the change"}))
		})
		It("sends the parent's model for an inherit profile", func() {
			Expect(f.streamer.reqs[0].Model).To(Equal("parent-model"))
		})
		It("records the profile name in the child's session.delegated payload", func() {
			Expect(f.events(res.ChildID, TypeSessionDelegated)[0].PayloadJSON).To(ContainSubstring(`"name":"reviewer"`))
		})
		It("records the profile path in the child's session.delegated payload", func() {
			Expect(f.events(res.ChildID, TypeSessionDelegated)[0].PayloadJSON).To(ContainSubstring(`"path":"/profiles/reviewer.md"`))
		})
		It("records the profile sha256 in the child's session.delegated payload", func() {
			Expect(f.events(res.ChildID, TypeSessionDelegated)[0].PayloadJSON).To(ContainSubstring(`"sha256":"feedface"`))
		})
		It("writes the receipt with the profile name", func() {
			Expect(f.receiptPayload()["profile"]).To(HaveKeyWithValue("name", "reviewer"))
		})
		It("writes the receipt with the profile path", func() {
			Expect(f.receiptPayload()["profile"]).To(HaveKeyWithValue("path", "/profiles/reviewer.md"))
		})
		It("writes the receipt with the profile sha256", func() {
			Expect(f.receiptPayload()["profile"]).To(HaveKeyWithValue("sha256", "feedface"))
		})
		It("writes the receipt with the status", func() { Expect(f.receiptPayload()).To(HaveKeyWithValue("status", "completed")) })
		It("writes the receipt with the turns", func() { Expect(f.receiptPayload()).To(HaveKeyWithValue("turns", BeNumerically("==", 1))) })
		It("writes the receipt with the child id", func() { Expect(f.receiptPayload()).To(HaveKeyWithValue("child_id", res.ChildID)) })
		It("writes the receipt with an empty reason", func() { Expect(f.receiptPayload()).To(HaveKeyWithValue("reason", "")) })
		It("charges the spent turn against the reservation", func() { Expect(f.reservation(res.ChildID).Consumed).To(Equal(int64(1))) })
		It("settles the reservation", func() {
			Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusCharged))
		})
		It("returns only the unspent grant to the parent pool", func() {
			Expect(f.pool.Remaining()).To(Equal(delegateParentPool - 1))
		})
		It("writes the receipt with the consumed turns", func() {
			Expect(f.receiptPayload()).To(HaveKeyWithValue("consumed", BeNumerically("==", 1)))
		})
	})

	Describe("consumption over several turns", func() {
		var f *delegateFixture
		var res DelegateResult
		BeforeEach(func() {
			f = newDelegateFixture(callTurn(echoCall("e1")), finishText("done"))
			f.profile.Tools = []string{"echo"}
			res = must(RunDelegatedChild(ctx, f.request()))
		})
		It("charges every spent turn", func() { Expect(f.reservation(res.ChildID).Consumed).To(Equal(int64(2))) })
		It("returns the rest of the grant to the pool", func() { Expect(f.pool.Remaining()).To(Equal(delegateParentPool - 2)) })
		It("counts the tool calls", func() { Expect(res.ToolCalls).To(Equal(int64(1))) })
	})

	Describe("a read-only profile whose model asks to write", func() {
		var f *delegateFixture
		var res DelegateResult
		BeforeEach(func() {
			f = newDelegateFixture(callTurn(writeCall()), finishText("could not write"))
			res = must(RunDelegatedChild(ctx, f.request()))
		})
		It("creates no file", func() {
			_, err := os.Stat(filepath.Join(f.workdir, "new.txt"))
			Expect(os.IsNotExist(err)).To(BeTrue())
		})
		It("records the denial", func() {
			Expect(f.events(res.ChildID, tool.TypeToolResult)[0].PayloadJSON).To(ContainSubstring("tool_denied"))
		})
		It("lets the child continue to completion", func() { Expect(res.Status).To(Equal(DelegateStatusCompleted)) })
		It("leaves the parent active", func() { Expect(f.status(f.parent.ID)).To(Equal("active")) })
	})

	It("a profile with no tools: denies any tool request", func() {
		f := newDelegateFixture(callTurn(echoCall("e1")), finishText("none"))
		f.profile.Tools = nil
		res := must(RunDelegatedChild(ctx, f.request()))
		Expect(f.events(res.ChildID, tool.TypeToolResult)[0].PayloadJSON).To(ContainSubstring("tool_denied"))
	})

	DescribeTable("refused requests",
		func(mutate func(f *delegateFixture, req *DelegateRequest), want gtypes.GomegaMatcher) {
			f := newDelegateFixture()
			req := f.request()
			mutate(f, &req)
			_, err := RunDelegatedChild(ctx, req)
			Expect(err).To(want)
		},
		Entry("a profile that lists delegate for a child at the nesting limit", func(f *delegateFixture, r *DelegateRequest) {
			r.Profile.Tools = []string{"fs.read", "delegate"}
			r.Parent = must(CreateChildSession(ctx, f.st, f.parent.ID, "scripted", "m", "h", "s", "t"))
		}, MatchError(ContainSubstring("delegate is not available at depth 2: the nesting limit is 2"))),
		Entry("an unknown tool, as a usage error", func(_ *delegateFixture, r *DelegateRequest) {
			r.Profile.Tools = []string{"fs.nope"}
		}, MatchError(ErrUsage)),
		Entry("a terminal parent", func(f *delegateFixture, _ *DelegateRequest) {
			check(f.st.UpdateSessionStatus(ctx, f.parent.ID, "completed"))
		}, MatchError(ErrUsage)),
		Entry("a nested delegation beyond the depth cap", func(f *delegateFixture, r *DelegateRequest) {
			c1 := must(CreateChildSession(ctx, f.st, f.parent.ID, "scripted", "m", "h", "s", "t"))
			r.Parent = must(CreateChildSession(ctx, f.st, c1.ID, "scripted", "m", "h", "s", "t"))
		}, MatchError(ContainSubstring("delegation depth exceeds"))),
		Entry("a request without a store", func(_ *delegateFixture, r *DelegateRequest) { r.Store = nil },
			MatchError(ErrUsage)),
	)

	It("creates no child for a refused profile", func() {
		f := newDelegateFixture()
		f.profile.Tools = []string{"delegate"}
		req := f.request()
		req.Parent = must(CreateChildSession(ctx, f.st, f.parent.ID, "scripted", "m", "h", "s", "t"))
		_, _ = RunDelegatedChild(ctx, req)
		Expect(f.sessionCount()).To(Equal(2))
	})

	Describe("the child's working directory", func() {
		var f *delegateFixture
		var seen string
		BeforeEach(func() {
			f = newDelegateFixture(finishText("ok"))
			seen = ""
		})
		request := func(workdir string) DelegateRequest {
			req := f.request()
			req.Workdir = workdir
			req.NewRegistry = func(dir string, opts ...tool.FSOption) (*tool.Registry, error) {
				seen = dir
				return NewSessionToolRegistry(dir, opts...)
			}
			return req
		}
		DescribeTable("refuses with the uniform message", func(dir func(*delegateFixture) string) {
			_, err := RunDelegatedChild(ctx, request(dir(f)))
			Expect(err).To(MatchError(errWorkdirRefused().Error()))
		}, escapeEntries())
		It("creates no child for a refused directory", func() {
			_, _ = RunDelegatedChild(ctx, request("../"))
			Expect(f.sessionCount()).To(Equal(1))
		})
		It("refuses a parent working directory that is a file", func() {
			file := filepath.Join(f.workdir, "afile")
			check(os.WriteFile(file, []byte("x"), 0o600))
			req := request("")
			req.ParentWorkdir = file
			_, err := RunDelegatedChild(ctx, req)
			Expect(err).To(MatchError(errParentWorkdirRefused().Error()))
		})
		It("refuses a parent working directory that is missing, without naming it", func() {
			req := request("")
			req.ParentWorkdir = filepath.Join(f.workdir, "gone")
			_, err := RunDelegatedChild(ctx, req)
			Expect(err).To(MatchError(errParentWorkdirRefused().Error()))
		})
		It("accepts a path that cleans to a directory inside the parent's through a missing component", func() {
			check(os.Mkdir(filepath.Join(f.workdir, "pkg"), 0o750))
			sep := string(filepath.Separator)
			res := must(RunDelegatedChild(ctx, request(f.workdir+sep+"trap"+sep+".."+sep+"pkg")))
			Expect(res.Status).To(Equal(DelegateStatusCompleted))
		})
		if runtime.GOOS != "windows" {
			Describe("under a symlinked parent", func() {
				var real, link string
				BeforeEach(func() {
					real = must(filepath.EvalSymlinks(f.workdir))
					check(os.Mkdir(filepath.Join(real, "sub"), 0o750))
					link = filepath.Join(GinkgoT().TempDir(), "link")
					check(os.Symlink(real, link))
				})
				run := func(child string) {
					req := request(child)
					req.ParentWorkdir = link
					_ = must(RunDelegatedChild(ctx, req))
				}
				It("accepts an absolute child named through the symlink", func() {
					run(filepath.Join(link, "sub"))
					Expect(seen).To(Equal(filepath.Join(real, "sub")))
				})
				It("accepts an absolute child named by the real path", func() {
					run(filepath.Join(real, "sub"))
					Expect(seen).To(Equal(filepath.Join(real, "sub")))
				})
			})
		}
		It("roots the registry at the parent's directory by default", func() {
			_, _ = RunDelegatedChild(ctx, request(""))
			Expect(seen).To(Equal(must(filepath.EvalSymlinks(f.workdir))))
		})
		It("accepts a subdirectory and roots the registry there", func() {
			sub := filepath.Join(f.workdir, "pkg")
			check(os.Mkdir(sub, 0o750))
			res := must(RunDelegatedChild(ctx, request("pkg")))
			Expect([]string{res.Status, seen}).To(Equal([]string{DelegateStatusCompleted, must(filepath.EvalSymlinks(sub))}))
		})
	})

	Describe("a budget that cannot cover max_turns", func() {
		var f *delegateFixture
		var res DelegateResult
		var err error
		BeforeEach(func() {
			f = newDelegateFixture(finishText("never"))
			f.pool = NewBudgetPool(2)
			res, err = RunDelegatedChild(ctx, f.request())
		})
		It("reports a failed delegation", func() { Expect(res.Status).To(Equal(DelegateStatusFailed)) })
		It("names the budget in the reason", func() { Expect(res.Reason).To(ContainSubstring("budget_exhausted")) })
		It("returns no error", func() { Expect(err).To(Succeed()) })
		It("creates no child session", func() { Expect(f.sessionCount()).To(Equal(1)) })
		It("leaves the pool unchanged", func() { Expect(f.pool.Remaining()).To(Equal(int64(2))) })
		It("runs no provider turn", func() { Expect(f.streamer.reqs).To(BeEmpty()) })
	})

	Describe("a store pool that cannot cover max_turns", func() {
		var f *delegateFixture
		var res DelegateResult
		var err error
		BeforeEach(func() {
			f = newDelegateFixture(finishText("never"))
			check(f.st.SetBudgetPool(ctx, f.parent.ID, 2))
			res, err = RunDelegatedChild(ctx, f.request())
		})
		It("reports a failed delegation", func() { Expect(res.Status).To(Equal(DelegateStatusFailed)) })
		It("names the budget in the reason", func() { Expect(res.Reason).To(ContainSubstring("budget_exhausted")) })
		It("returns no error", func() { Expect(err).To(Succeed()) })
		It("returns the in-memory draw", func() { Expect(f.pool.Remaining()).To(Equal(delegateParentPool)) })
		It("creates no child session", func() { Expect(f.sessionCount()).To(Equal(1)) })
	})

	Describe("a cancellation between the creation checks and the reserve", func() {
		var f *delegateFixture
		var res DelegateResult
		var err error
		BeforeEach(func() {
			f = newDelegateFixture(finishText("never"))
			cctx, cancel := context.WithCancelCause(ctx)
			req := f.request()
			req.NewRegistry = func(dir string, opts ...tool.FSOption) (*tool.Registry, error) {
				cancel(&CancelCause{Reason: "client_disconnected"})
				return NewSessionToolRegistry(dir, opts...)
			}
			res, err = RunDelegatedChild(cctx, req)
		})
		It("reports the cancelled status with the cause's reason", func() {
			Expect(res).To(Equal(DelegateResult{Status: DelegateStatusCancelled, Reason: "client_disconnected"}))
		})
		It("returns no error", func() { Expect(err).To(Succeed()) })
		It("returns the in-memory draw", func() { Expect(f.pool.Remaining()).To(Equal(delegateParentPool)) })
		It("creates no child session", func() { Expect(f.sessionCount()).To(Equal(1)) })
	})

	Describe("a deadline", func() {
		var f *delegateFixture
		var res DelegateResult
		BeforeEach(func() {
			f = newDelegateFixture()
			req := f.request()
			req.Streamer = &blockingStreamer{started: make(chan struct{})}
			blocker := req.Streamer.(*blockingStreamer)
			dctx := newLateDeadlineCtx()
			type outcome struct {
				res DelegateResult
				err error
			}
			done := make(chan outcome, 1)
			go func() {
				r, e := RunDelegatedChild(dctx, req)
				done <- outcome{r, e}
			}()
			select {
			case <-blocker.started:
			case <-time.After(10 * time.Second):
				panic("child never reached the provider")
			}
			dctx.expire()
			select {
			case o := <-done:
				if o.err != nil {
					panic(o.err)
				}
				res = o.res
			case <-time.After(10 * time.Second):
				panic("the child loop did not return after the deadline")
			}
		})
		It("fails the child rather than cancelling it", func() { Expect(f.status(res.ChildID)).To(Equal("failed")) })
		It("says the deadline was exceeded", func() { Expect(res.Reason).To(ContainSubstring("deadline exceeded")) })
	})

	Describe("which failures are the child's own", func() {
		expired := func() context.Context {
			c := newLateDeadlineCtx()
			c.expire()
			return c
		}
		It("counts an unrelated error once the context's deadline has expired", func() {
			Expect(delegateFailureIsChild(expired(), errors.New("lease read: interrupted"))).To(BeTrue())
		})
		It("counts a deadline in the error chain", func() {
			Expect(delegateFailureIsChild(ctx, fmt.Errorf("read: %w", context.DeadlineExceeded))).To(BeTrue())
		})
		It("leaves an unrelated error to the caller while the deadline holds", func() {
			Expect(delegateFailureIsChild(ctx, errors.New("lease read: disk full"))).To(BeFalse())
		})
	})

	// ADR-013 packet 5d: nothing produces ErrSkillRequired until packet 5c, the reminder turn, so the spec hands
	// the sentinel to the finisher RunDelegatedChild settles a child with, as a loop that ended that way would.
	Describe("a child that ended skill_required (ADR-013 packet 5d)", func() {
		var (
			f    *delegateFixture
			res  DelegateResult
			rerr error
		)
		BeforeEach(func() {
			f = newDelegateFixture()
			req := f.request()
			run := &delegateRun{child: f.seedChild(f.parent, 2), grant: int64(f.profile.MaxTurns)}
			res, rerr = finishDelegatedChild(context.Background(), &req, run, &ExecLoopResult{Turns: 1},
				fmt.Errorf("%w: tdd was not loaded after the reminder", ErrSkillRequired))
		})
		It("ends the child failed", func() { Expect(res.Status).To(Equal(DelegateStatusFailed)) })
		It("gives skill_required as the reason", func() { Expect(res.Reason).To(Equal(CodeSkillRequired)) })
		It("marks the child session failed", func() { Expect(f.status(res.ChildID)).To(Equal("failed")) })
		It("is the child's own failure: the caller gets no error", func() { Expect(rerr).To(Succeed()) })
		It("records skill_required in the receipt", func() {
			Expect(f.receiptPayload()).To(HaveKeyWithValue("reason", "skill_required"))
		})
		It("gives skill_required, not max_turns, when the last permitted turn was text-only", func() {
			Expect(delegateFailureReason(fmt.Errorf("%w: %w", ErrMaxTurns, ErrSkillRequired))).To(Equal(CodeSkillRequired))
		})
	})

	Describe("a panicking provider", func() {
		var f *delegateFixture
		var recovered any
		var childID string
		BeforeEach(func() {
			f = newDelegateFixture()
			req := f.request()
			req.Streamer = &panicStreamer{}
			func() {
				defer func() { recovered = recover() }()
				_, _ = RunDelegatedChild(ctx, req)
			}()
			all, err := f.st.ListSessions(ctx, "")
			if err != nil || len(all) != 2 {
				panic("expected the parent and one child")
			}
			childID = all[0].ID
			if childID == f.parent.ID {
				childID = all[1].ID
			}
		})
		It("propagates the original panic", func() { Expect(recovered).To(Equal("provider exploded")) })
		It("marks the child failed", func() { Expect(f.status(childID)).To(Equal("failed")) })
		It("settles the reservation", func() {
			Expect(f.reservation(childID).Status).To(Equal(store.ReservationStatusCharged))
		})
		It("charges the whole grant, as the spent turns are unknown", func() {
			Expect(f.reservation(childID).Consumed).To(Equal(int64(f.profile.MaxTurns)))
		})
		It("keeps the whole grant out of the pool", func() {
			Expect(f.pool.Remaining()).To(Equal(delegateParentPool - int64(f.profile.MaxTurns)))
		})
		It("writes the receipt with the reason panic", func() {
			Expect(f.receiptPayload()).To(HaveKeyWithValue("reason", "panic"))
		})
	})

	It("a child failure: clips a long reason in the receipt with the truncation notice", func() {
		f := newDelegateFixture([]provider.StreamEvent{provError(strings.Repeat("r", 200*1024))})
		if _, err := RunDelegatedChild(ctx, f.request()); err != nil {
			panic(err)
		}
		Expect(f.receiptPayload()["reason"]).To(HaveSuffix("cut at 50 KB / 2000 lines]"))
	})

	It("a nil receipt sink with concurrent children: writes one receipt per child", func() {
		f := newDelegateFixture()
		var wg sync.WaitGroup
		for range 8 {
			req := f.request()
			req.Streamer = &execLoopStreamer{turns: [][]provider.StreamEvent{finishText("ok")}}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer GinkgoRecover()
				if _, err := RunDelegatedChild(ctx, req); err != nil {
					panic(err)
				}
			}()
		}
		wg.Wait()
		Expect(f.events(f.parent.ID, TypeDelegationCompleted)).To(HaveLen(8))
	})

	It("the receipt locks: hold back a receipt for a parent that is locked", func() {
		f := newDelegateFixture(finishText("ok"))
		release := receiptLocks.acquire(f.parent.ID)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := RunDelegatedChild(ctx, f.request()); err != nil {
				panic(err)
			}
		}()
		Consistently(func() int { return len(f.events(f.parent.ID, TypeDelegationCompleted)) }).
			WithTimeout(200 * time.Millisecond).WithPolling(20 * time.Millisecond).Should(BeZero())
		release()
		<-done
	})
	It("forget a parent once its last user is done", func() {
		receiptLocks.acquire("q")()
		receiptLocks.mu.Lock()
		defer receiptLocks.mu.Unlock()
		Expect(receiptLocks.locks).NotTo(HaveKey("q"))
	})

	Describe("a provider failure in the child", func() {
		var f *delegateFixture
		var res DelegateResult
		var err error
		BeforeEach(func() {
			f = newDelegateFixture([]provider.StreamEvent{provError("upstream down")}, finishText("second ok"))
			res, err = RunDelegatedChild(ctx, f.request())
		})
		It("returns no error", func() { Expect(err).To(Succeed()) })
		It("reports the failed status", func() { Expect(res.Status).To(Equal(DelegateStatusFailed)) })
		It("carries the provider reason", func() { Expect(res.Reason).To(ContainSubstring("upstream down")) })
		It("marks the child failed", func() { Expect(f.status(res.ChildID)).To(Equal("failed")) })
		It("settles the reservation", func() {
			Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusCharged))
		})
		It("charges the turn the failure used", func() { Expect(f.reservation(res.ChildID).Consumed).To(Equal(int64(1))) })
		It("returns the unspent grant to the parent pool", func() {
			Expect(f.pool.Remaining()).To(Equal(delegateParentPool - 1))
		})
		It("leaves the parent active", func() { Expect(f.status(f.parent.ID)).To(Equal("active")) })
		It("writes the receipt with the failure reason", func() {
			Expect(f.receiptPayload()["reason"]).To(ContainSubstring("upstream down"))
		})
		It("lets a second delegation complete", func() {
			second := must(RunDelegatedChild(ctx, f.request()))
			Expect(second.Status).To(Equal(DelegateStatusCompleted))
		})
	})

	Describe("a parent cancelled mid-child", func() {
		var f *delegateFixture
		var res DelegateResult
		var err error
		BeforeEach(func() {
			f = newDelegateFixture()
			blocker := &blockingStreamer{started: make(chan struct{})}
			req := f.request()
			req.Streamer = blocker
			res, err = cutDelegatedChild(req, blocker.started, &CancelCause{Reason: "sigterm"})
		})
		It("returns no error", func() { Expect(err).To(Succeed()) })
		It("reports the cancelled status", func() { Expect(res.Status).To(Equal(DelegateStatusCancelled)) })
		It("carries the parent's reason", func() { Expect(res.Reason).To(Equal("sigterm")) })
		It("marks the child cancelled", func() { Expect(f.status(res.ChildID)).To(Equal("cancelled")) })
		It("records the parent's reason in the child's session.cancelled event", func() {
			Expect(f.events(res.ChildID, session.TypeSessionCancelled)[0].PayloadJSON).To(ContainSubstring(`"reason":"sigterm"`))
		})
		It("settles the reservation", func() {
			Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusCharged))
		})
		It("returns the unspent grant to the parent pool", func() {
			Expect(f.pool.Remaining()).To(Equal(delegateParentPool - 1))
		})
		It("records the cancellation in the receipt", func() {
			Expect(f.receiptPayload()).To(HaveKeyWithValue("status", "cancelled"))
		})
	})

	Describe("a parent cut mid-child by the job registry's shutdown", func() {
		var f *delegateFixture
		var res DelegateResult
		var err error
		BeforeEach(func() {
			f = newDelegateFixture(finishText("resumed ok")) // the script of a resumed child
			req, cut := f.cutRequest()
			res, err = cutDelegatedChild(req, cut.started, ErrJobShutdown)
		})
		It("returns no error", func() { Expect(err).To(Succeed()) })
		It("reports the cancelled status", func() { Expect(res.Status).To(Equal(DelegateStatusCancelled)) })
		It("gives shutdown as the reason", func() { Expect(res.Reason).To(Equal(ReasonShutdown)) })
		It("records session.interrupted on the child with the reason shutdown", func() {
			Expect(interruptedReasons(f, res.ChildID)).To(Equal([]string{ReasonShutdown}))
		})
		It("leaves the child active, as a crash does", func() { Expect(f.status(res.ChildID)).To(Equal("active")) })
		It("writes no session.cancelled on the child", func() {
			Expect(f.events(res.ChildID, session.TypeSessionCancelled)).To(BeEmpty())
		})
		It("writes no delegation.completed receipt to the parent", func() {
			Expect(f.events(f.parent.ID, TypeDelegationCompleted)).To(BeEmpty())
		})
		It("leaves the child's reservation reserved", func() {
			Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusReserved))
		})
		It("charges the reservation nothing", func() { Expect(f.reservation(res.ChildID).Consumed).To(BeZero()) })
		It("keeps the child's whole grant out of the parent pool", func() {
			Expect(f.pool.Remaining()).To(Equal(delegateParentPool - int64(f.profile.MaxTurns)))
		})
		It("releases the child's lease", func() { Expect(leaseBusy(f.st, res.ChildID)).To(BeFalse()) })

		Context("resumed afterwards", func() {
			var resumed DelegateResult
			var rerr error
			BeforeEach(func() {
				resumed, rerr = ResumeDelegatedChild(context.Background(), f.resumeRequest(res.ChildID, ""))
			})
			It("is accepted by ResumeDelegatedChild", func() { Expect(rerr).To(Succeed()) })
			It("completes once resumed", func() { Expect(resumed.Status).To(Equal(DelegateStatusCompleted)) })
			It("appends no second session.interrupted", func() {
				Expect(interruptedReasons(f, res.ChildID)).To(Equal([]string{ReasonShutdown}))
			})
			It("charges the turn the shutdown marker closed and the resumed one", func() {
				Expect(f.reservation(res.ChildID).Consumed).To(Equal(int64(2)))
			})
			It("settles the reservation once it completes", func() {
				Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusCharged))
			})
		})

		Context("when the child's session.interrupted cannot be recorded", func() {
			BeforeEach(func() {
				f = newDelegateFileFixture(finishText("resumed ok"))
				refuseInterruptedAppend(f.dbPath)
				req, cut := f.cutRequest()
				res, err = cutDelegatedChild(req, cut.started, ErrJobShutdown)
			})
			It("returns the append failure", func() {
				Expect(err).To(MatchError(ContainSubstring("interrupted refused")))
			})
			It("writes no marker on the child", func() {
				Expect(interruptedReasons(f, res.ChildID)).To(BeEmpty())
			})
			It("leaves the child active, as a crash does", func() { Expect(f.status(res.ChildID)).To(Equal("active")) })
			It("writes no session.cancelled on the child", func() {
				Expect(f.events(res.ChildID, session.TypeSessionCancelled)).To(BeEmpty())
			})
			It("leaves the reservation reserved", func() {
				Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusReserved))
			})
			It("is recorded process_lost by the next crash recovery", func() {
				allowInterruptedAppend(f.dbPath) // the refusal was the shutting process's; the next run writes
				check(RecoverCrashedSession(context.Background(), f.st, res.ChildID))
				Expect(interruptedReasons(f, res.ChildID)).To(Equal([]string{ReasonProcessLost}))
			})
		})
	})

	Describe("a parent cut mid-child by a client's cancel", func() {
		var f *delegateFixture
		var res DelegateResult
		BeforeEach(func() {
			f = newDelegateFixture()
			req, cut := f.cutRequest()
			res, _ = cutDelegatedChild(req, cut.started, &CancelCause{Reason: ReasonCancelled})
		})
		It("still ends the child cancelled", func() { Expect(f.status(res.ChildID)).To(Equal("cancelled")) })
		It("records the client's reason, not shutdown, in the child's session.cancelled", func() {
			Expect(f.events(res.ChildID, session.TypeSessionCancelled)[0].PayloadJSON).To(ContainSubstring(`"reason":"cancelled"`))
		})
		It("records no session.interrupted on the child", func() {
			Expect(interruptedReasons(f, res.ChildID)).To(BeEmpty())
		})
		It("settles the reservation", func() {
			Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusCharged))
		})
	})

	It("the system prompt: is not part of the parent's own requests", func() {
		f := newDelegateFixture(finishText("child"), finishText("parent"))
		if _, err := RunDelegatedChild(ctx, f.request()); err != nil {
			panic(err)
		}
		registry := must(NewSessionToolRegistry(""))
		lease, _ := acquireTestLease(f.st, "exec:"+f.parent.ID, "cli")
		_, err := RunExecLoop(ctx, ExecLoopConfig{
			Store: f.st, Session: f.parent, Streamer: f.streamer, Registry: registry,
			Lease: lease, MaxTurns: 1,
		})
		if err != nil {
			panic(err)
		}
		Expect(f.streamer.reqs[1].Messages[0].Role).To(Equal("user"))
	})

	It("the model: uses a named profile model for the child", func() {
		f := newDelegateFixture(finishText("ok"))
		f.profile.Model = "other-model"
		if _, err := RunDelegatedChild(ctx, f.request()); err != nil {
			panic(err)
		}
		Expect(f.streamer.reqs[0].Model).To(Equal("other-model"))
	})

	Context("a child still asking for tools at its max_turns", func() {
		var f *delegateFixture
		var res DelegateResult
		var rerr error
		BeforeEach(func() {
			ask := func(id, text string) []provider.StreamEvent {
				return []provider.StreamEvent{provText(text), provCall(echoCall(id)), provFinish()}
			}
			f = newDelegateFixture(ask("a", "so far"), ask("b", "last words"))
			f.profile.Tools, f.profile.MaxTurns = []string{"echo"}, 2
			res, rerr = RunDelegatedChild(ctx, f.request())
		})

		It("ends failed", func() { Expect(res.Status).To(Equal(DelegateStatusFailed)) })
		It("gives max_turns as the reason", func() { Expect(res.Reason).To(Equal("max_turns")) })
		It("marks the result partial", func() { Expect(res.Partial).To(BeTrue()) })
		It("keeps the child's last text", func() { Expect(res.FinalContent).To(Equal("last words")) })
		It("marks the child session failed", func() { Expect(f.status(res.ChildID)).To(Equal("failed")) })
		It("is not an error for the caller: the parent continues", func() { Expect(rerr).To(Succeed()) })
		It("charges the reservation for every turn", func() {
			Expect(f.reservation(res.ChildID).Consumed).To(Equal(int64(2)))
		})
		It("settles the reservation", func() {
			Expect(f.reservation(res.ChildID).Status).To(Equal(store.ReservationStatusCharged))
		})
		It("records max_turns in the receipt", func() {
			Expect(f.receiptPayload()).To(HaveKeyWithValue("reason", "max_turns"))
		})
	})

	Context("a child cut off by the output cap twice", func() {
		var f *delegateFixture
		var res DelegateResult
		var rerr error
		BeforeEach(func() {
			f = newDelegateFixture(lengthTurn("I"), lengthTurn("I"))
			res, rerr = RunDelegatedChild(ctx, f.request())
		})

		It("ends failed instead of completed", func() { Expect(res.Status).To(Equal(DelegateStatusFailed)) })
		It("gives output_truncated as the reason", func() { Expect(res.Reason).To(Equal("output_truncated")) })
		It("marks the child session failed", func() { Expect(f.status(res.ChildID)).To(Equal("failed")) })
		It("is the child's failure, not an error for the caller", func() { Expect(rerr).To(Succeed()) })
		It("records output_truncated in the receipt", func() {
			Expect(f.receiptPayload()).To(HaveKeyWithValue("reason", "output_truncated"))
		})
	})

	Context("a parent whose child is cut off by the output cap twice", func() {
		It("tells the model the child failed with output_truncated", func() {
			f := newToolFixture(callTurn(delegateCall(`{"agent":"writer","task":"look"}`)),
				lengthTurn("I"), lengthTurn("I"), finishText("parent done"))
			if _, perr := f.runParent(ctx); perr != nil {
				panic(perr)
			}
			Expect(f.toolResultContent()).To(ContainSubstring("failed after 2 turns: output_truncated"))
		})
	})

	Context("a parent whose child reaches max_turns", func() {
		var f *toolFixture
		var res *ExecLoopResult
		var perr error
		ask := func(id, text string) []provider.StreamEvent {
			return []provider.StreamEvent{provText(text), provCall(writeCallID(id)), provFinish()}
		}
		BeforeEach(func() {
			f = newToolFixture(callTurn(delegateCall(`{"agent":"writer","task":"look"}`)),
				ask("w1", "wrote one"), ask("w2", "wrote two"), finishText("parent done"))
			res, perr = f.runParent(ctx)
		})

		It("continues and answers", func() { Expect(res.FinalContent).To(Equal("parent done")) })
		It("completes without an error", func() { Expect(perr).To(Succeed()) })
		It("tells the model the child failed with max_turns", func() {
			Expect(f.toolResultContent()).To(ContainSubstring("failed after 2 turns: max_turns"))
		})
		It("tells the model the child's output is partial", func() {
			Expect(f.toolResultContent()).To(ContainSubstring("partial output:\nwrote two"))
		})
	})

	It("a parallel entry whose child reaches max_turns: reports failed, max_turns and the partial text", func() {
		ask := func(id, text string) []provider.StreamEvent {
			return []provider.StreamEvent{provText(text), provCall(writeCallID(id)), provFinish()}
		}
		f := newToolFixture(callTurn(delegateCall(`{"tasks":[{"agent":"writer","task":"look"}]}`)),
			ask("w1", "wrote one"), ask("w2", "wrote two"), finishText("parent done"))
		_, perr := f.runParent(ctx)
		if perr != nil {
			panic(perr)
		}
		Expect(f.toolResultContent()).To(ContainSubstring(`"status":"failed","turns":2,"text":"wrote two","reason":"max_turns"`))
	})

	It("a receipt through the caller's sink: is appended to the sink instead of a new parent writer", func() {
		f := newDelegateFixture(finishText("ok"))
		sink := &captureSink{}
		req := f.request()
		req.ParentEvents = sink
		if _, err := RunDelegatedChild(ctx, req); err != nil {
			panic(err)
		}
		Expect(sink.types).To(Equal([]string{TypeDelegationStarted, TypeDelegationCompleted}))
	})

	Describe("the delegation.started event", func() {
		var f *delegateFixture
		var res DelegateResult
		BeforeEach(func() {
			f = newDelegateFixture(finishText("ok"))
			idx := 2
			req := f.request()
			req.BatchIndex = &idx
			res = must(RunDelegatedChild(ctx, req))
		})
		It("is written to the parent's log once", func() { Expect(f.events(f.parent.ID, TypeDelegationStarted)).To(HaveLen(1)) })
		It("names the child", func() {
			Expect(f.events(f.parent.ID, TypeDelegationStarted)[0].PayloadJSON).To(ContainSubstring(`"child_id":"` + res.ChildID + `"`))
		})
		It("names the profile's digest", func() {
			Expect(f.events(f.parent.ID, TypeDelegationStarted)[0].PayloadJSON).To(ContainSubstring(`"sha256":"feedface"`))
		})
		It("carries a batch entry's index", func() {
			Expect(f.events(f.parent.ID, TypeDelegationStarted)[0].PayloadJSON).To(ContainSubstring(`"index":2`))
		})
		It("comes before the receipt", func() {
			Expect(f.events(f.parent.ID, TypeDelegationStarted)[0].Seq).To(BeNumerically("<", f.events(f.parent.ID, TypeDelegationCompleted)[0].Seq))
		})
	})

	Describe("a failed started write", func() {
		var res DelegateResult
		var err error
		BeforeEach(func() {
			f := newDelegateFixture(finishText("ok"))
			req := f.request()
			req.ParentEvents = receiptFailSink{}
			res, err = RunDelegatedChild(ctx, req)
		})
		It("still runs the child", func() { Expect(res.Status).To(Equal(DelegateStatusCompleted)) })
		It("reports the failure beside the result", func() {
			Expect(err).To(MatchError(ContainSubstring("record delegation.started")))
		})
	})

	It("a parent writer released within the retry window: still writes the receipt", func() {
		f := newDelegateFixture(finishText("ok"))
		held := must(f.st.NewEventWriter(ctx, f.parent.ID))
		time.AfterFunc(30*time.Millisecond, func() { _ = held.Close() })
		must(RunDelegatedChild(ctx, f.request()))
		Expect(f.events(f.parent.ID, TypeDelegationCompleted)).To(HaveLen(1))
	})

	It("a parent whose event writer is held elsewhere: reports the receipt failure as an error", func() {
		f := newDelegateFixture(finishText("ok"))
		req := f.request()
		held := must(f.st.NewEventWriter(ctx, f.parent.ID))
		defer func() { _ = held.Close() }()
		_, rerr := RunDelegatedChild(ctx, req)
		Expect(rerr).To(MatchError(ContainSubstring("receipt writer")))
	})
})

// lateCancelContext reports context.Canceled from Err as soon as the session's
// log holds a tool.result, and never closes Done. That is the window the
// last-turn guard has to cover: a cancel that lands after the last tool
// result is recorded (the store refuses events on a cancelled context, so a
// cancel any earlier is caught elsewhere) and before the loop looks at the
// context again.
type lateCancelContext struct {
	context.Context
	st        *store.Store
	sessionID string
	seen      atomic.Bool
}

// Err is also polled by database/sql goroutines (Rows.awaitDone) that can outlive the spec and its store. Once
// the tool.result has been seen the answer is final, and a log that cannot be read any more (the store closed in
// cleanup, or briefly busy) is reported as not cancelled rather than panicking in a goroutine nobody can recover.
func (c *lateCancelContext) Err() error {
	if err := c.Context.Err(); err != nil {
		return err
	}
	if c.seen.Load() {
		return context.Canceled
	}
	events, err := c.st.Replay(context.Background(), c.sessionID)
	if err != nil {
		return nil
	}
	for _, e := range events {
		if e.Type == tool.TypeToolResult {
			c.seen.Store(true)
			return context.Canceled
		}
	}
	return nil
}

var _ = Describe("A parent cancelled during its last turn's delegation", func() {
	var (
		st      *store.Store
		sess    *store.Session
		workdir string
		cctx    *lateCancelContext
		turns   [][]provider.StreamEvent
	)

	BeforeEach(func() {
		config := GinkgoT().TempDir()
		for _, env := range []string{"XDG_CONFIG_HOME", "HOME", "APPDATA"} {
			GinkgoT().Setenv(env, config)
		}
		base := must(os.UserConfigDir())
		putAgent(filepath.Join(base, "flowstate", "agents"), "reviewer.md", agentText("reviewer"))
		st, sess = execLoopSeed()
		DeferCleanup(func() { _ = st.Close() })
		workdir = GinkgoT().TempDir()
		cctx = &lateCancelContext{Context: context.Background(), st: st, sessionID: sess.ID}
		// Request 1 is the parent's only turn; request 2 is the child's.
		turns = [][]provider.StreamEvent{callTurn(delegateCall(`{"agent":"reviewer","task":"look"}`)), finishText("child")}
	})

	Context("through RunExecLoop", func() {
		var err error
		BeforeEach(func() {
			registry := must(NewSessionToolRegistry(workdir))
			streamer := &execLoopStreamer{turns: turns}
			profiles := must(LoadProfiles("user", workdir))
			check(registry.Register(NewDelegateTool(DelegateToolConfig{
				Store: st, Parent: sess, Streamer: streamer, Workdir: workdir, Profiles: profiles,
			})))
			lease, _ := acquireTestLease(st, "exec:"+sess.ID, "cli")
			_, err = RunExecLoop(cctx, ExecLoopConfig{
				Store: st, Session: sess, Streamer: streamer, Registry: registry, Allowlist: []string{"delegate"},
				Lease: lease, MaxTurns: 1,
			})
		})

		It("reports the context error, not success", func() { Expect(err).To(MatchError(context.Canceled)) })
		It("does not fail the run with max_turns", func() { Expect(err).NotTo(MatchError(ErrMaxTurns)) })
		It("records no provider.error", func() {
			Expect(lastType(st, sess.ID)).NotTo(Equal(TypeProviderError))
		})
	})

	Context("through RunSessionExecLoop", func() {
		var err error
		BeforeEach(func() {
			streamer := &execLoopStreamer{turns: turns}
			_, err = RunSessionExecLoop(cctx, st, filepath.Join(workdir, "run.db"), sess, streamer, SessionExecLoopRequest{
				Allow: []string{"delegate"}, Agents: "user", Workdir: workdir, MaxTurns: 1,
				Lease: heldSessionLease(st, sess),
			})
		})

		It("reports the session cancelled", func() { Expect(err).To(MatchError(ErrSessionCancelled)) })
		It("ends the session cancelled, not active or failed", func() {
			Expect(statusOf(st, sess.ID)).To(Equal("cancelled"))
		})
	})
})

// leaseBusy reports whether a second acquire of the session's exec item is refused as busy. It
// releases whatever it got, so a refusal is the only lasting outcome.
func leaseBusy(st *store.Store, id string) bool {
	h, err := st.AcquireRunLease(context.Background(), "exec:"+id, "run:probe")
	if err == nil {
		_ = h.Release(context.Background())
		return false
	}
	return errors.Is(err, store.ErrSessionBusy)
}

// leaseBusyOwner is the owner a refused acquire of the session's exec item names, "" when it was not refused.
func leaseBusyOwner(st *store.Store, id string) string {
	h, err := st.AcquireRunLease(context.Background(), "exec:"+id, "run:probe")
	if err == nil {
		_ = h.Release(context.Background())
		return ""
	}
	var busy *store.SessionBusyError
	if errors.As(err, &busy) {
		return busy.Owner
	}
	return ""
}

// childrenOf lists the ids of the sessions whose parent is parentID.
func childrenOf(st *store.Store, parentID string) []string {
	var out []string
	for _, s := range must(st.ListSessions(context.Background(), "")) {
		if s.ParentID == parentID {
			out = append(out, s.ID)
		}
	}
	return out
}

// installLeaseProbe makes the database at path record, in lease_probe, how many lease rows a
// session's exec item has at the moment its status becomes status: what a post-loop writer sees.
func installLeaseProbe(path, status string) {
	db := must(sql.Open("sqlite", "file:"+path))
	defer func() { _ = db.Close() }()
	for _, stmt := range []string{
		`CREATE TABLE lease_probe (session_id TEXT NOT NULL, lease_rows INTEGER NOT NULL)`,
		`CREATE TRIGGER probe_lease AFTER UPDATE OF status ON sessions WHEN NEW.status = '` + status + `' BEGIN ` +
			`INSERT INTO lease_probe SELECT NEW.id, count(*) FROM leases WHERE item = 'exec:' || NEW.id; END`,
	} {
		must(db.Exec(stmt))
	}
}

// probedLeaseRows is what installLeaseProbe recorded for the session.
func probedLeaseRows(path, sessionID string) []int {
	db := must(sql.Open("sqlite", "file:"+path))
	defer func() { _ = db.Close() }()
	rows := must(db.Query(`SELECT lease_rows FROM lease_probe WHERE session_id = ?`, sessionID))
	defer func() { _ = rows.Close() }()
	var out []int
	for rows.Next() {
		var n int
		check(rows.Scan(&n))
		out = append(out, n)
	}
	check(rows.Err())
	return out
}

var _ = Describe("A delegated child's judged lease", func() {
	var ctx context.Context
	BeforeEach(func() { ctx = context.Background() })

	Describe("while the child runs", func() {
		var busy bool
		var owner string
		BeforeEach(func() {
			f := newDelegateFixture()
			ps := &probeStreamer{execLoopStreamer: execLoopStreamer{turns: [][]provider.StreamEvent{finishText("ok")}}}
			ps.probe = func() {
				id := childrenOf(f.st, f.parent.ID)[0]
				busy, owner = leaseBusy(f.st, id), leaseBusyOwner(f.st, id)
			}
			req := f.request()
			req.Streamer = ps
			must(RunDelegatedChild(ctx, req))
		})
		It("refuses a second acquire of the child's item", func() { Expect(busy).To(BeTrue()) })
		It("names the run's delegate owner as the holder", func() { Expect(owner).To(HavePrefix(delegateLeasePrefix)) })
	})

	DescribeTable("is still held when the child's settlement writes its status",
		func(status string, turns ...[]provider.StreamEvent) {
			f := newDelegateFileFixture(turns...)
			installLeaseProbe(f.dbPath, status)
			must(RunDelegatedChild(ctx, f.request()))
			Expect(probedLeaseRows(f.dbPath, childrenOf(f.st, f.parent.ID)[0])).To(Equal([]int{1}))
		},
		Entry("completed, in completeExecLoopRun", "completed", finishText("ok")),
		Entry("failed, in failDelegatedChild", "failed", []provider.StreamEvent{provError("upstream down")}),
	)

	It("is still held when a cancelled child's settlement writes its status", func() {
		f := newDelegateFileFixture()
		installLeaseProbe(f.dbPath, "cancelled")
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		req := f.request()
		req.Streamer = &cancelOnStream{n: 1, cancel: cancel}
		must(RunDelegatedChild(cctx, req))
		Expect(probedLeaseRows(f.dbPath, childrenOf(f.st, f.parent.ID)[0])).To(Equal([]int{1}))
	})

	DescribeTable("leaves no lease row once the child's run is over",
		func(run func(f *delegateFixture)) {
			f := newDelegateFixture()
			run(f)
			Expect(f.st.LeaseToken(ctx, "exec:"+childrenOf(f.st, f.parent.ID)[0])).To(BeZero())
		},
		Entry("after success", func(f *delegateFixture) {
			f.streamer.turns = [][]provider.StreamEvent{finishText("ok")}
			must(RunDelegatedChild(context.Background(), f.request()))
		}),
		Entry("after a provider failure", func(f *delegateFixture) {
			f.streamer.turns = [][]provider.StreamEvent{{provError("upstream down")}}
			must(RunDelegatedChild(context.Background(), f.request()))
		}),
		Entry("after a panic", func(f *delegateFixture) {
			req := f.request()
			req.Streamer = &panicStreamer{}
			func() {
				defer func() { _ = recover() }()
				_, _ = RunDelegatedChild(context.Background(), req)
			}()
		}),
		Entry("after the parent cancelled it", func(f *delegateFixture) {
			cctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := f.request()
			req.Streamer = &cancelOnStream{n: 1, cancel: cancel}
			must(RunDelegatedChild(cctx, req))
		}),
		Entry("after it stopped at max_turns", func(f *delegateFixture) {
			ask := func(id string) []provider.StreamEvent {
				return []provider.StreamEvent{provCall(echoCall(id)), provFinish()}
			}
			f.streamer.turns = [][]provider.StreamEvent{ask("a"), ask("b")}
			f.profile.Tools, f.profile.MaxTurns = []string{"echo"}, 2
			must(RunDelegatedChild(context.Background(), f.request()))
		}),
	)

	It("lets a second acquire of the item succeed after the child has finished", func() {
		f := newDelegateFixture(finishText("ok"))
		must(RunDelegatedChild(ctx, f.request()))
		Expect(leaseBusy(f.st, childrenOf(f.st, f.parent.ID)[0])).To(BeFalse())
	})

	Describe("a live holder of the child's item", func() {
		var f *delegateFixture
		var run *delegateRun
		BeforeEach(func() {
			f = newDelegateFixture()
			child := f.seedChild(f.parent, 1)
			held := must(f.st.AcquireRunLease(ctx, "exec:"+child.ID, "run:other"))
			DeferCleanup(func() { _ = held.Release(context.Background()) })
			run = &delegateRun{owner: "delegate:mine", child: child}
		})
		It("is refused with the error the loop's own acquire gave", func() {
			req := f.request()
			Expect(holdDelegateLease(ctx, &req, run)).To(MatchError(ErrExecLoopFenced))
		})
		It("fails the child, as a refused loop acquire did", func() {
			req := f.request()
			req.Pool = nil
			out, _ := runAndSettleDelegated(ctx, &req, run, must(NewSessionToolRegistry("")))
			Expect(out.Status).To(Equal(DelegateStatusFailed))
		})
	})
})

var _ = Describe("The protected hook trees below the root (ADR-012 D20)", func() {
	var user string
	// writeTurns is a child that writes the user hook file relative to its workdir, then answers.
	writeTurns := func(id string) [][]provider.StreamEvent {
		return [][]provider.StreamEvent{callTurn(writeCallTo(id, user)), finishText("done")}
	}

	Describe("a delegated child", func() {
		var (
			f     *delegateFixture
			child string
		)
		BeforeEach(func() {
			f = newDelegateFixture()
			user = userHooksUnder(f.workdir)
			f.profile.Tools = []string{tool.FSWriteName}
			f.streamer.turns = writeTurns("c1")
			req := f.request()
			req.ProtectedDirs = ProtectedHookDirs("")
			res, err := RunDelegatedChild(context.Background(), req)
			check(err)
			child = res.ChildID
		})
		It("is refused the user hook file with fs_path_protected", func() { Expect(protectedResults(f.st, child)).To(HaveLen(1)) })
		It("creates no user hook directory", func() {
			Expect(filepath.Join(f.workdir, filepath.Dir(user))).NotTo(BeADirectory())
		})
	})

	Context("through a custom registry builder", func() {
		var (
			f     *delegateFixture
			child string
			opts  int // the options the builder was handed
		)
		BeforeEach(func() {
			f = newDelegateFixture()
			user = userHooksUnder(f.workdir)
			f.profile.Tools = []string{tool.FSWriteName}
			f.streamer.turns = writeTurns("c1")
			req := f.request()
			req.ProtectedDirs = ProtectedHookDirs("")
			req.NewRegistry = func(dir string, got ...tool.FSOption) (*tool.Registry, error) {
				opts = len(got)
				return NewSessionToolRegistry(dir, got...)
			}
			res, err := RunDelegatedChild(context.Background(), req)
			check(err)
			child = res.ChildID
		})
		It("is handed the protection as the builder's options", func() { Expect(opts).To(Equal(1)) })
		It("is refused the user hook file once the builder passes them on", func() {
			Expect(protectedResults(f.st, child)).To(HaveLen(1))
		})
	})

	Describe("a nested child", func() {
		var (
			f          *nestFixture
			grandchild string
		)
		BeforeEach(func() {
			f = newNestFixture(1)
			user = userHooksUnder(f.workdir)
			f.addProfile(nestProfile("writer", 2, tool.FSWriteName))
			f.tool.cfg.Profiles[0].Delegates = []string{"writer"}
			f.tool.cfg.ProtectedDirs = ProtectedHookDirs("")
			f.say("root", delegates(`{"agent":"lead","task":"plan it"}`), finishText("root done"))
			f.say("lead", delegates(`{"agent":"writer","task":"write it"}`), finishText("lead done"))
			f.say("writer", writeTurns("w1")...)
			_, err := f.runRoot(context.Background())
			check(err)
			grandchild = f.childOf(f.childOf(f.parent.ID))
		})
		It("is refused the user hook file with fs_path_protected", func() { Expect(protectedResults(f.st, grandchild)).To(HaveLen(1)) })
		It("creates no user hook directory", func() {
			Expect(filepath.Join(f.workdir, filepath.Dir(user))).NotTo(BeADirectory())
		})
	})

	Describe("a resumed child", func() {
		var (
			f     *delegateFixture
			child *store.Session
		)
		BeforeEach(func() {
			f = newDelegateFixture()
			user = userHooksUnder(f.workdir)
			f.profile.Tools = []string{tool.FSWriteName}
			child = f.seedChild(f.parent, 1)
			f.streamer.turns = writeTurns("r1")
			rr := f.resumeRequest(child.ID, "")
			rr.ProtectedDirs = ProtectedHookDirs("")
			_, err := ResumeDelegatedChild(context.Background(), rr)
			check(err)
		})
		It("is refused the user hook file with fs_path_protected", func() { Expect(protectedResults(f.st, child.ID)).To(HaveLen(1)) })
		It("creates no user hook directory", func() {
			Expect(filepath.Join(f.workdir, filepath.Dir(user))).NotTo(BeADirectory())
		})
	})
})

// stateCtx is a context carrying state as a run's failover state.
func stateCtx(state *failoverState) context.Context {
	return context.WithValue(context.Background(), failoverStateKey{}, state)
}

var _ = Describe("The serving reader of a delegated child (ADR-014 section 5)", func() {
	var sib *siblings
	var cfg ExecLoopConfig
	BeforeEach(func() {
		sib = newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		var err error
		cfg, err = delegateLoopConfig(context.Background(), &DelegateRequest{Streamer: sib.streamer},
			&delegateRun{child: &store.Session{}, grant: 1}, nil)
		check(err)
	})

	It("copies the decorator's reader into the child's loop", func() { Expect(cfg.Serving).NotTo(BeNil()) })

	It("reads the head's undecorated streamer before any failover", func() {
		s, _, _ := cfg.Serving(stateCtx(&failoverState{}))
		Expect(s).To(BeIdenticalTo(Streamer(sib.byModel)))
	})

	It("reads the candidate serving at call time, not the one serving when the loop was built", func() {
		state := &failoverState{}
		sib.request(state, "m1")
		s, _, _ := cfg.Serving(stateCtx(state))
		Expect(s).To(BeIdenticalTo(Streamer(sib.tail)))
	})

	It("reads the fallback's own model after a failover", func() {
		state := &failoverState{}
		sib.request(state, "m1")
		_, model, _ := cfg.Serving(stateCtx(state))
		Expect(model).To(Equal("claude-sonnet-5-5"))
	})

	It("leaves the child's loop without a reader when its streamer is not the decorator", func() {
		plain, err := delegateLoopConfig(context.Background(), &DelegateRequest{Streamer: &execLoopStreamer{}},
			&delegateRun{child: &store.Session{}, grant: 1}, nil)
		check(err)
		Expect(plain.Serving).To(BeNil())
	})

	It("reads the serving candidate of each of two children compacting in parallel, each on its own state", func() {
		served := make([]Streamer, 2)
		var wg sync.WaitGroup
		for i := range served {
			wg.Add(1)
			go func() {
				defer wg.Done()
				state := &failoverState{}
				sib.request(state, "m1")
				served[i], _, _ = cfg.Serving(stateCtx(state))
			}()
		}
		wg.Wait()
		Expect(served).To(Equal([]Streamer{sib.tail, sib.tail}))
	})
})
