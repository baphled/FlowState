package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
)

// mustOpenStore opens an in-memory store, panicking on setup errors so
// specs keep a single behavioural expectation.
func mustOpenStore() *store.Store {
	st, err := store.OpenMemory()
	if err != nil {
		panic(err)
	}
	return st
}

// mustCreateSession composes a probe session, panicking on setup
// errors so specs keep a single behavioural expectation.
func mustCreateSession(ctx context.Context, st *store.Store, provider string) *store.Session {
	sess, err := CreateSession(ctx, st, provider, "probe-model", DefaultHarness, "probe-config-sha", "probe task")
	if err != nil {
		panic(err)
	}
	return sess
}

// mustCreateChildSession composes a probe child session under
// parentID, panicking on setup errors so specs keep a single
// behavioural expectation.
func mustCreateChildSession(ctx context.Context, st *store.Store, parentID string) *store.Session {
	sess, err := CreateChildSession(ctx, st, parentID, "probe.ai", "probe-model", DefaultHarness, "probe-config-sha", "delegate task")
	if err != nil {
		panic(err)
	}
	return sess
}

var _ = Describe("child session delegation", func() {
	var ctx context.Context
	BeforeEach(func() { ctx = context.Background() })

	It("round-trips the parent linkage on the created child", func() {
		st := mustOpenStore()
		parent := mustCreateSession(ctx, st, "probe.ai")
		child := mustCreateChildSession(ctx, st, parent.ID)
		Expect(child.ParentID).To(Equal(parent.ID))
	})

	It("records the delegated event before the initial turn start", func() {
		st := mustOpenStore()
		parent := mustCreateSession(ctx, st, "probe.ai")
		child := mustCreateChildSession(ctx, st, parent.ID)
		events, err := st.Replay(ctx, child.ID)
		Expect(err).NotTo(HaveOccurred())
		types := make([]string, 0, len(events))
		for _, e := range events {
			types = append(types, e.Type)
		}
		Expect(types).To(Equal([]string{"session.delegated", "turn.start"}))
	})

	It("attributes the delegated event to the user", func() {
		st := mustOpenStore()
		parent := mustCreateSession(ctx, st, "probe.ai")
		child := mustCreateChildSession(ctx, st, parent.ID)
		events, err := st.Replay(ctx, child.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(events[0].Actor).To(Equal("user"))
	})

	It("carries the parent id in the delegated payload", func() {
		st := mustOpenStore()
		parent := mustCreateSession(ctx, st, "probe.ai")
		child := mustCreateChildSession(ctx, st, parent.ID)
		events, err := st.Replay(ctx, child.ID)
		Expect(err).NotTo(HaveOccurred())
		var m map[string]any
		mErr := json.Unmarshal([]byte(events[0].PayloadJSON), &m)
		Expect(mErr).NotTo(HaveOccurred())
		Expect(m["parent_id"]).To(Equal(parent.ID))
	})

	It("rejects an unknown parent with a usage error", func() {
		st := mustOpenStore()
		_, err := CreateChildSession(ctx, st, "00000000-0000-4000-8000-000000000000", "probe.ai", "probe-model", DefaultHarness, "probe-config-sha", "probe task")
		Expect(err).To(MatchError(ErrUsage))
	})

	It("rejects a terminal parent with a usage error", func() {
		st := mustOpenStore()
		parent := mustCreateSession(ctx, st, "probe.ai")
		_, cerr := CloseSession(ctx, st, parent.ID)
		if cerr != nil {
			panic(cerr)
		}
		_, err := CreateChildSession(ctx, st, parent.ID, "probe.ai", "probe-model", DefaultHarness, "probe-config-sha", "probe task")
		Expect(err).To(MatchError(ErrUsage))
	})

	It("supports nested children chains", func() {
		st := mustOpenStore()
		parent := mustCreateSession(ctx, st, "probe.ai")
		child := mustCreateChildSession(ctx, st, parent.ID)
		grandchild := mustCreateChildSession(ctx, st, child.ID)
		Expect(grandchild.ParentID).To(Equal(child.ID))
	})

	It("keeps freshly created roots without a parent", func() {
		st := mustOpenStore()
		root := mustCreateSession(ctx, st, "probe.ai")
		Expect(root.ParentID).To(Equal(""))
	})

	It("persists the parent linkage across store reopen", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		st, err := store.Open(path)
		Expect(err).NotTo(HaveOccurred())
		parent := mustCreateSession(ctx, st, "probe.ai")
		child := mustCreateChildSession(ctx, st, parent.ID)
		err = st.Close()
		Expect(err).NotTo(HaveOccurred())
		reopened, err := store.Open(path)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = reopened.Close() })
		sess, err := reopened.GetSession(ctx, child.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(sess.ParentID).To(Equal(parent.ID))
	})
})

var _ = Describe("session command wrappers", func() {
	var ctx context.Context
	BeforeEach(func() {
		ctx = context.Background()
	})

	It("composes session creation with the supplied composition", func() {
		st := mustOpenStore()
		sess, err := CreateSession(ctx, st, "probe.ai", "probe-model", DefaultHarness, "probe-config-sha", "probe task")
		Expect(err).NotTo(HaveOccurred())
		Expect([3]string{sess.Provider, sess.ModelID, sess.ConfigSHA}).To(Equal([3]string{
			"probe.ai", "probe-model", "probe-config-sha",
		}))
	})

	It("composes session listing over the store", func() {
		st := mustOpenStore()
		a := mustCreateSession(ctx, st, "probe.ai")
		b := mustCreateSession(ctx, st, "probe.ai")
		sessions, err := ListSessions(ctx, st, "")
		Expect(err).NotTo(HaveOccurred())
		ids := make([]string, 0, len(sessions))
		for _, s := range sessions {
			ids = append(ids, s.ID)
		}
		Expect(ids).To(ConsistOf(a.ID, b.ID))
	})

	It("composes session inspection of the requested session", func() {
		st := mustOpenStore()
		created := mustCreateSession(ctx, st, "probe.ai")
		sess, _, err := InspectSession(ctx, st, created.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(sess.ID).To(Equal(created.ID))
	})
	It("composes session inspection with the verified event log", func() {
		st := mustOpenStore()
		created := mustCreateSession(ctx, st, "probe.ai")
		_, events, err := InspectSession(ctx, st, created.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(events).NotTo(BeEmpty())
	})

	It("composes explicit close to the cancelled status", func() {
		st := mustOpenStore()
		created := mustCreateSession(ctx, st, "probe.ai")
		closed, err := CloseSession(ctx, st, created.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(closed.Status).To(Equal("cancelled"))
	})

	It("surfaces unknown-session errors from inspection", func() {
		st := mustOpenStore()
		_, _, err := InspectSession(ctx, st, "00000000-0000-4000-8000-000000000000")
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("ReserveChildBudget", func() {
	reserveStore := func() *store.Store {
		st, err := store.OpenMemory()
		if err != nil {
			panic(err)
		}
		DeferCleanup(func() { _ = st.Close() })
		return st
	}
	newSess := func(st *store.Store, id, task string) *store.Session {
		sess, err := CreateSession(context.Background(), st, "prov", "model-x", DefaultHarness, "cfg", task)
		if err != nil {
			panic(err)
		}
		return sess
	}

	It("records the reservation grant for a pooled parent", func() {
		st := reserveStore()
		ctx := context.Background()
		parent := newSess(st, "rsv-parent", "parent")
		child := newSess(st, "rsv-child", "child")
		if err := st.SetBudgetPool(ctx, parent.ID, 100); err != nil {
			panic(err)
		}

		if rerr := ReserveChildBudget(ctx, st, parent.ID, child.ID, 40); rerr != nil {
			panic(rerr)
		}
		snap, serr := st.BudgetSnapshot(ctx, parent.ID)
		if serr != nil {
			panic(serr)
		}
		Expect(snap).To(Equal(store.BudgetSnapshot{Pool: &[]int64{100}[0], Reserved: 40, Available: &[]int64{60}[0]}))
	})

	It("maps a missing parent pool to usage on reserve", func() {
		st := reserveStore()
		ctx := context.Background()
		parent := newSess(st, "rsv-parent-2", "parent")
		child := newSess(st, "rsv-child-2", "child")

		err := ReserveChildBudget(ctx, st, parent.ID, child.ID, 10)
		Expect(errors.Is(err, ErrUsage)).To(BeTrue())
	})

	It("maps a capacity overrun to usage on reserve", func() {
		st := reserveStore()
		ctx := context.Background()
		parent := newSess(st, "rsv-parent-3", "parent")
		child := newSess(st, "rsv-child-3", "child")
		if err := st.SetBudgetPool(ctx, parent.ID, 10); err != nil {
			panic(err)
		}

		err := ReserveChildBudget(ctx, st, parent.ID, child.ID, 50)
		Expect(errors.Is(err, ErrUsage)).To(BeTrue())
	})
})

var _ = Describe("ResolveRunBudget", func() {
	resolveStore := func() *store.Store {
		st, err := store.OpenMemory()
		if err != nil {
			panic(err)
		}
		DeferCleanup(func() { _ = st.Close() })
		return st
	}

	It("returns an explicit budget unchanged", func() {
		st := resolveStore()
		ctx := context.Background()
		sess, err := CreateSession(ctx, st, "prov", "model-x", DefaultHarness, "cfg", "task")
		if err != nil {
			panic(err)
		}

		got, rerr := ResolveRunBudget(ctx, st, sess, 2000)
		if rerr != nil {
			panic(rerr)
		}
		Expect(got).To(Equal(int64(2000)))
	})

	It("anchors the session pool to an explicit budget", func() {
		st := resolveStore()
		ctx := context.Background()
		sess, err := CreateSession(ctx, st, "prov", "model-x", DefaultHarness, "cfg", "task")
		if err != nil {
			panic(err)
		}

		if _, rerr := ResolveRunBudget(ctx, st, sess, 2000); rerr != nil {
			panic(rerr)
		}
		snap, serr := st.BudgetSnapshot(ctx, sess.ID)
		if serr != nil {
			panic(serr)
		}
		pool := int64(0)
		if snap.Pool != nil {
			pool = *snap.Pool
		}
		Expect(pool).To(Equal(int64(2000)))
	})

	It("returns zero for a session without a reservation", func() {
		st := resolveStore()
		sess, err := CreateSession(context.Background(), st, "prov", "model-x", DefaultHarness, "cfg", "task")
		if err != nil {
			panic(err)
		}

		got, err := ResolveRunBudget(context.Background(), st, sess, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(int64(0)))
	})

	It("binds a delegated child to its remaining grant", func() {
		st := resolveStore()
		ctx := context.Background()
		parent, err := CreateSession(ctx, st, "prov", "model-x", DefaultHarness, "cfg", "parent")
		if err != nil {
			panic(err)
		}
		child, err := CreateChildSession(ctx, st, parent.ID, "prov", "model-x", DefaultHarness, "cfg", "child")
		if err != nil {
			panic(err)
		}
		if err := st.SetBudgetPool(ctx, parent.ID, 100); err != nil {
			panic(err)
		}
		if _, err := st.ReserveBudget(ctx, parent.ID, child.ID, 30); err != nil {
			panic(err)
		}
		if err := st.ChargeReservation(ctx, child.ID, 12); err != nil {
			panic(err)
		}

		got, err := ResolveRunBudget(ctx, st, child, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(int64(18)))
	})
})

var _ = Describe("Delegation graph", func() {
	graphStore := func() *store.Store {
		st, err := store.OpenMemory()
		if err != nil {
			panic(err)
		}
		DeferCleanup(func() { _ = st.Close() })
		return st
	}
	newGraphSession := func(st *store.Store, id, task string) *store.Session {
		sess, err := CreateSession(context.Background(), st, id, "model-x", DefaultHarness, "cfg", task)
		if err != nil {
			panic(err)
		}
		return sess
	}

	It("creates a nested child at depth 2", func() {
		st := graphStore()
		root := newGraphSession(st, "graph-root", "root")
		child, err := CreateChildSession(context.Background(), st, root.ID, "prov", "model-x", DefaultHarness, "cfg", "child")
		Expect(err).NotTo(HaveOccurred())
		nested, err := CreateChildSession(context.Background(), st, child.ID, "prov", "model-x", DefaultHarness, "cfg", "nested")
		Expect(err).NotTo(HaveOccurred())
		Expect(nested.ParentID).To(Equal(child.ID))
	})

	It("rejects a child of a nested child as beyond the depth cap", func() {
		st := graphStore()
		ctx := context.Background()
		root := newGraphSession(st, "graph-root-2", "root")
		child, err := CreateChildSession(ctx, st, root.ID, "prov", "model-x", DefaultHarness, "cfg", "child")
		Expect(err).NotTo(HaveOccurred())
		nested, err := CreateChildSession(ctx, st, child.ID, "prov", "model-x", DefaultHarness, "cfg", "nested")
		Expect(err).NotTo(HaveOccurred())

		_, derr := CreateChildSession(ctx, st, nested.ID, "prov", "model-x", DefaultHarness, "cfg", "too deep")
		Expect(errors.Is(derr, ErrUsage)).To(BeTrue())
	})

	It("names the depth cap in the rejection", func() {
		st := graphStore()
		ctx := context.Background()
		root := newGraphSession(st, "graph-root-3", "root")
		child, err := CreateChildSession(ctx, st, root.ID, "prov", "model-x", DefaultHarness, "cfg", "child")
		Expect(err).NotTo(HaveOccurred())
		nested, err := CreateChildSession(ctx, st, child.ID, "prov", "model-x", DefaultHarness, "cfg", "nested")
		Expect(err).NotTo(HaveOccurred())

		_, derr := CreateChildSession(ctx, st, nested.ID, "prov", "model-x", DefaultHarness, "cfg", "too deep")
		Expect(derr.Error()).To(ContainSubstring("delegation depth"))
	})

	It("rejects the over-depth child with the usage sentinel", func() {
		gst := graphStore()
		gctx := context.Background()
		groot := newGraphSession(gst, "graph-root-5", "root")
		gchild, err := CreateChildSession(gctx, gst, groot.ID, "prov", "model-x", DefaultHarness, "cfg", "child")
		Expect(err).NotTo(HaveOccurred())
		gnested, err := CreateChildSession(gctx, gst, gchild.ID, "prov", "model-x", DefaultHarness, "cfg", "nested")
		Expect(err).NotTo(HaveOccurred())

		_, derr2 := CreateChildSession(gctx, gst, gnested.ID, "prov", "model-x", DefaultHarness, "cfg", "too deep")
		Expect(derr2).To(MatchError(ErrUsage))
	})

	It("returns the root-first chain through the owning passthrough", func() {
		st := graphStore()
		ctx := context.Background()
		root := newGraphSession(st, "graph-root-4", "root")
		child, err := CreateChildSession(ctx, st, root.ID, "prov", "model-x", DefaultHarness, "cfg", "child")
		Expect(err).NotTo(HaveOccurred())

		chain, cerr := DelegationChain(ctx, st, child.ID)
		if cerr != nil {
			panic(cerr)
		}
		Expect([]string{chain[0].ID}).To(Equal([]string{root.ID}))
	})
})

// eventsAfterStore seeds a session with turn.start (seq 0), one
// delta (seq 1) and turn.end (seq 2); panics are setup failures.
func eventsAfterStore() (*store.Store, string) {
	st := mustOpenStore()
	DeferCleanup(func() { _ = st.Close() })
	ctx := context.Background()
	sess := mustCreateSession(ctx, st, "z.ai")
	mustAppendEvent(ctx, st, sess.ID, "engine", "assistant.delta", map[string]any{"content": "he"})
	mustAppendEvent(ctx, st, sess.ID, "engine", "turn.end", map[string]any{"status": "completed"})
	return st, sess.ID
}

// seqs projects an event slice onto its seq values.
func seqs(events []store.RecordedEvent) []int64 {
	out := make([]int64, len(events))
	for i, e := range events {
		out[i] = e.Seq
	}
	return out
}

var _ = Describe("Session events after", func() {
	It("returns every committed event past the zero cursor", func() {
		st, id := eventsAfterStore()
		events, err := SessionEventsAfter(context.Background(), st, id, 0)
		Expect(err).NotTo(HaveOccurred())
		// Seqs are 0-based and the cursor strictly greater-than, so the
		// zero cursor skips the seq-0 turn.start exactly as defined.
		Expect(seqs(events)).To(Equal([]int64{1, 2}))
	})

	It("returns only events past the cursor", func() {
		st, id := eventsAfterStore()
		events, err := SessionEventsAfter(context.Background(), st, id, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(seqs(events)).To(Equal([]int64{2}))
	})

	It("returns the whole log including seq 0 for cursor -1", func() {
		st, id := eventsAfterStore()
		events, err := SessionEventsAfter(context.Background(), st, id, -1)
		Expect(err).NotTo(HaveOccurred())
		Expect(seqs(events)).To(Equal([]int64{0, 1, 2}))
	})

	It("maps an unknown session onto session_not_found", func() {
		st, _ := eventsAfterStore()
		_, err := SessionEventsAfter(context.Background(), st, "01a1f000-0000-4000-8000-00000000dead", 0)
		if !errors.Is(err, store.ErrUnknownSession) {
			panic(err)
		}
		Expect(ErrorCode(err)).To(Equal(CodeSessionMissing))
	})
})

// eventsPageStore seeds a session with 11 events: the turn.start the
// creation writes (seq 0) and ten deltas (seq 1..10); panics are setup
// failures.
func eventsPageStore() (*store.Store, string) {
	st := mustOpenStore()
	DeferCleanup(func() { _ = st.Close() })
	sess := mustCreateSession(context.Background(), st, "z.ai")
	for i := 0; i < 10; i++ {
		mustAppendEvent(context.Background(), st, sess.ID, "engine", "assistant.delta", map[string]any{"i": i})
	}
	return st, sess.ID
}

var _ = Describe("Session events page", func() {
	DescribeTable("returns at most limit events after the cursor through the store",
		func(afterSeq int64, limit int, want []int64) {
			st, id := eventsPageStore()
			events, err := SessionEventsPage(context.Background(), st, id, afterSeq, limit)
			Expect(err).NotTo(HaveOccurred())
			Expect(seqs(events)).To(Equal(want))
		},
		Entry("the first five from before the log", int64(-1), 5, []int64{0, 1, 2, 3, 4}),
		Entry("the next five after seq 4", int64(4), 5, []int64{5, 6, 7, 8, 9}),
		Entry("the last event alone after seq 9", int64(9), 5, []int64{10}),
	)

	It("answers ErrUnknownSession for an unknown session", func() {
		st, _ := eventsPageStore()
		_, err := SessionEventsPage(context.Background(), st, "01a1f000-0000-4000-8000-00000000dead", -1, 5)
		Expect(err).To(MatchError(store.ErrUnknownSession))
	})

	It("maps an unknown session onto session_not_found, never an empty page", func() {
		st, _ := eventsPageStore()
		_, err := SessionEventsPage(context.Background(), st, "01a1f000-0000-4000-8000-00000000dead", -1, 5)
		Expect(ErrorCode(err)).To(Equal(CodeSessionMissing))
	})

	It("answers an unknown session before a non-positive limit is judged", func() {
		st, _ := eventsPageStore()
		_, err := SessionEventsPage(context.Background(), st, "01a1f000-0000-4000-8000-00000000dead", -1, 0)
		Expect(err).To(MatchError(store.ErrUnknownSession))
	})

	It("classes a non-positive limit as internal, adding no sentinel", func() {
		st, id := eventsPageStore()
		_, err := SessionEventsPage(context.Background(), st, id, -1, 0)
		Expect(ErrorCode(err)).To(Equal(CodeInternal))
	})

	It("returns the context error for a cancelled context", func() {
		st, id := eventsPageStore()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := SessionEventsPage(ctx, st, id, -1, 5)
		Expect(err).To(MatchError(context.Canceled))
	})

	It("returns no page for a cancelled context", func() {
		st, id := eventsPageStore()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		events, _ := SessionEventsPage(ctx, st, id, -1, 5)
		Expect(events).To(BeNil())
	})

	It("answers ErrClosed on a closed store", func() {
		st, id := eventsPageStore()
		if err := st.Close(); err != nil {
			panic(err)
		}
		_, err := SessionEventsPage(context.Background(), st, id, -1, 5)
		Expect(err).To(MatchError(store.ErrClosed))
	})
})

var _ = Describe("Session events tail", func() {
	It("returns the last events in seq order through the store", func() {
		st, id := eventsPageStore()
		events, err := SessionEventsTail(context.Background(), st, id, "", 3)
		Expect(err).NotTo(HaveOccurred())
		Expect(seqs(events)).To(Equal([]int64{8, 9, 10}))
	})

	It("answers ErrUnknownSession for an unknown session", func() {
		st, _ := eventsPageStore()
		_, err := SessionEventsTail(context.Background(), st, "01a1f000-0000-4000-8000-00000000dead", "", 5)
		Expect(err).To(MatchError(store.ErrUnknownSession))
	})

	It("maps an unknown session onto session_not_found, never an empty tail", func() {
		st, _ := eventsPageStore()
		_, err := SessionEventsTail(context.Background(), st, "01a1f000-0000-4000-8000-00000000dead", "", 5)
		Expect(ErrorCode(err)).To(Equal(CodeSessionMissing))
	})

	It("answers an unknown session before a non-positive n is judged", func() {
		st, _ := eventsPageStore()
		_, err := SessionEventsTail(context.Background(), st, "01a1f000-0000-4000-8000-00000000dead", "", 0)
		Expect(err).To(MatchError(store.ErrUnknownSession))
	})

	It("classes a non-positive n as internal, adding no sentinel", func() {
		st, id := eventsPageStore()
		_, err := SessionEventsTail(context.Background(), st, id, "", 0)
		Expect(ErrorCode(err)).To(Equal(CodeInternal))
	})
})

var _ = Describe("CreateChildSession under a done context", func() {
	var (
		st  *store.Store
		err error
	)

	BeforeEach(func() {
		st = mustOpenStore()
		parent := mustCreateSession(context.Background(), st, "probe.ai")
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = CreateChildSession(cctx, st, parent.ID, "probe.ai", "probe-model", DefaultHarness, "sha", "task")
	})

	It("reports the cancelled class", func() {
		Expect(err).To(MatchError(ErrSessionCancelled))
	})

	It("keeps the context error in the chain", func() {
		Expect(err).To(MatchError(context.Canceled))
	})

	It("maps onto the interrupt error code", func() {
		Expect(ErrorCode(err)).To(Equal(CodeSessionCancelled))
	})
})

// sessionIDs projects a session page onto its ids.
func sessionIDs(rows []store.Session) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

// sessionPageStore seeds three sessions and returns the store and their ids
// in list order; panics are setup failures.
func sessionPageStore() (*store.Store, []string) {
	st := mustOpenStore()
	DeferCleanup(func() { _ = st.Close() })
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		mustCreateSession(ctx, st, "z.ai")
	}
	rows, err := ListSessions(ctx, st, "")
	if err != nil {
		panic(err)
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return st, ids
}

var _ = Describe("ListSessionsPage", func() {
	It("returns the rows after the cursor through the scalar arguments", func() {
		st, ids := sessionPageStore()
		rows, err := ListSessionsPage(context.Background(), st, "", "", ids[0], 5)
		Expect(err).NotTo(HaveOccurred())
		Expect(sessionIDs(rows)).To(Equal(ids[1:]))
	})

	It("filters by parent and pages through the scalar arguments", func() {
		st, ids := sessionPageStore()
		child := mustCreateChildSession(context.Background(), st, ids[0])
		rows, err := ListSessionsPage(context.Background(), st, "", ids[0], "", 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(sessionIDs(rows)).To(Equal([]string{child.ID}))
	})

	It("maps an unknown cursor onto usage, never an empty page", func() {
		st, _ := sessionPageStore()
		_, err := ListSessionsPage(context.Background(), st, "", "", "01a1f000-0000-4000-8000-00000000dead", 5)
		Expect(ErrorCode(err)).To(Equal(CodeUsage))
	})

	It("keeps the store sentinel in the wrapped cursor error", func() {
		st, _ := sessionPageStore()
		_, err := ListSessionsPage(context.Background(), st, "", "", "01a1f000-0000-4000-8000-00000000dead", 5)
		Expect(err).To(MatchError(store.ErrUnknownSession))
	})

	It("maps an unknown status onto usage", func() {
		st, _ := sessionPageStore()
		_, err := ListSessionsPage(context.Background(), st, "banana", "", "", 5)
		Expect(ErrorCode(err)).To(Equal(CodeUsage))
	})

	It("refuses an unknown status before the store is read", func() {
		st := mustOpenStore()
		_ = st.Close()
		_, err := ListSessionsPage(context.Background(), st, "banana", "", "", 5)
		Expect(err).To(MatchError(session.ErrUsage))
	})
})

// mustCompleteSession stores the completed status on sessionID; a setup failure panics.
func mustCompleteSession(ctx context.Context, st *store.Store, sessionID string) {
	if err := st.UpdateSessionStatus(ctx, sessionID, "completed"); err != nil {
		panic(err)
	}
}

// mustReopenSession reopens a completed session as a follow-up message does (status active).
func mustReopenSession(ctx context.Context, st *store.Store, sessionID string) {
	w, err := st.NewEventWriter(ctx, sessionID)
	if err != nil {
		panic(err)
	}
	defer func() { _ = w.Close() }()
	if _, err := w.ReopenWith(ctx, session.ActorUser, "user.message", map[string]any{"text": "again"}); err != nil {
		panic(err)
	}
}

var _ = Describe("delegation parent terminal set", func() {
	var ctx context.Context
	var st *store.Store
	var parentID string
	BeforeEach(func() {
		ctx = context.Background()
		st = mustOpenStore()
		parentID = mustCreateSession(ctx, st, "probe.ai").ID
		mustCompleteSession(ctx, st, parentID)
	})

	It("refuses a child under a completed parent as usage", func() {
		_, err := CreateChildSession(ctx, st, parentID, "probe.ai", "probe-model", DefaultHarness, "sha", "task")
		Expect(err).To(MatchError(ErrUsage))
	})

	It("creates no child under a completed parent", func() {
		_, _ = CreateChildSession(ctx, st, parentID, "probe.ai", "probe-model", DefaultHarness, "sha", "task")
		rows, err := st.ListSessions(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(HaveLen(1))
	})

	It("accepts a child under the reopened (active) parent", func() {
		mustReopenSession(ctx, st, parentID)
		child, err := CreateChildSession(ctx, st, parentID, "probe.ai", "probe-model", DefaultHarness, "sha", "task")
		Expect(err).NotTo(HaveOccurred())
		Expect(child.ParentID).To(Equal(parentID))
	})
})
