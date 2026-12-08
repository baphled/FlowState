package store

import (
	"context"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("EventWriter sequence accounting across a rolled-back transaction", func() {
	var s *Store
	var w *EventWriter
	var ctx context.Context

	// failStatusUpdate makes every session status update abort, so Pause
	// and Resume fail after their event insert and roll back.
	failStatusUpdate := func() {
		mustRawExec(s, `CREATE TRIGGER fail_status BEFORE UPDATE ON sessions
			BEGIN SELECT RAISE(ABORT, 'forced status failure'); END`)
	}

	BeforeEach(func() {
		ctx = context.Background()
		s = newTestStore()
		sid := mustSession(s)
		var err error
		w, err = s.NewEventWriter(ctx, sid)
		if err != nil {
			panic(err)
		}
		DeferCleanup(func() { _ = w.Close() })
	})

	It("leaves the writer where it was when Pause rolls back", func() {
		failStatusUpdate()
		if err := w.Pause(ctx, PauseInfo{Reason: "budget"}); err == nil {
			panic("pause unexpectedly succeeded")
		}
		Expect(w.NextSeq()).To(Equal(int64(0)))
	})

	It("assigns the next append the first free seq after a rolled-back Pause", func() {
		failStatusUpdate()
		if err := w.Pause(ctx, PauseInfo{Reason: "budget"}); err == nil {
			panic("pause unexpectedly succeeded")
		}
		seq, err := w.Append(ctx, "user", "after", nil)
		if err != nil {
			panic(err)
		}
		Expect(seq).To(Equal(int64(0)))
	})

	It("leaves the writer where it was when Resume rolls back", func() {
		if err := w.Pause(ctx, PauseInfo{Reason: "budget"}); err != nil {
			panic(err)
		}
		failStatusUpdate()
		if err := w.Resume(ctx); err == nil {
			panic("resume unexpectedly succeeded")
		}
		Expect(w.NextSeq()).To(Equal(int64(1)))
	})

	It("assigns the next append the first free seq after a rolled-back Resume", func() {
		if err := w.Pause(ctx, PauseInfo{Reason: "budget"}); err != nil {
			panic(err)
		}
		failStatusUpdate()
		if err := w.Resume(ctx); err == nil {
			panic("resume unexpectedly succeeded")
		}
		seq, err := w.Append(ctx, "user", "after", nil)
		if err != nil {
			panic(err)
		}
		Expect(seq).To(Equal(int64(1)))
	})
})

var _ = Describe("CreateChildSession", func() {
	var ctx context.Context
	BeforeEach(func() { ctx = context.Background() })

	It("returns the created child linked to its parent", func() {
		s := newTestStore()
		parent := mustSession(s)
		child, err := s.CreateChildSession(ctx, "child-link", parent, "zai", "glm-5.3", "test-harness", "cfgsha")
		Expect(err).NotTo(HaveOccurred())
		Expect(child.ParentID).To(Equal(parent))
	})

	It("reads the parent linkage back through GetSession", func() {
		s := newTestStore()
		parent := mustSession(s)
		_, err := s.CreateChildSession(ctx, "child-read", parent, "zai", "glm-5.3", "test-harness", "cfgsha")
		Expect(err).NotTo(HaveOccurred())
		sess, err := s.GetSession(ctx, "child-read")
		Expect(err).NotTo(HaveOccurred())
		Expect(sess.ParentID).To(Equal(parent))
	})

	It("lists child sessions with their parent linkage", func() {
		s := newTestStore()
		parent := mustSession(s)
		_, err := s.CreateChildSession(ctx, "child-list", parent, "zai", "glm-5.3", "test-harness", "cfgsha")
		Expect(err).NotTo(HaveOccurred())
		all, err := s.ListSessions(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		linked := ""
		for _, row := range all {
			if row.ID == "child-list" {
				linked = row.ParentID
			}
		}
		Expect(linked).To(Equal(parent))
	})

	It("creates a root session when the parent id is empty", func() {
		s := newTestStore()
		child, err := s.CreateChildSession(ctx, "child-root", "", "zai", "glm-5.3", "test-harness", "cfgsha")
		Expect(err).NotTo(HaveOccurred())
		Expect(child.ParentID).To(Equal(""))
	})
})

// cancelledOnceStarted is a context whose cancellation lands just after
// an append began: it reports no error the first time it is asked and is
// cancelled, with its Done channel closed, from then on.
type cancelledOnceStarted struct {
	context.Context
	asked atomic.Bool
}

// Done is always closed: anything still watching the context stops.
func (c *cancelledOnceStarted) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// Err is nil for the first caller only.
func (c *cancelledOnceStarted) Err() error {
	if c.asked.Swap(true) {
		return context.Canceled
	}
	return nil
}

var _ = Describe("EventWriter.Append under cancellation", func() {
	var (
		s   *Store
		sid string
		w   *EventWriter
	)

	BeforeEach(func() {
		s = newTestStore()
		sid = mustSession(s)
		var err error
		w, err = s.NewEventWriter(context.Background(), sid)
		if err != nil {
			panic(err)
		}
		DeferCleanup(w.Close)
	})

	Context("when the context is already cancelled", func() {
		var err error

		BeforeEach(func() {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err = w.Append(ctx, "engine", "assistant.delta", map[string]string{"delta": "x"})
		})

		It("refuses the append with the cancellation", func() {
			Expect(err).To(MatchError(context.Canceled))
		})

		It("writes nothing", func() {
			Expect(s.Replay(context.Background(), sid)).To(BeEmpty())
		})

		It("gives the next append the refused append's seq", func() {
			Expect(w.Append(context.Background(), "engine", "session.cancelled", nil)).To(Equal(int64(0)))
		})
	})

	Context("when the cancellation lands after the append began", func() {
		var seq int64

		BeforeEach(func() {
			ctx := &cancelledOnceStarted{Context: context.Background()}
			// A failed append reports seq -1, which the first spec rejects.
			seq, _ = w.Append(ctx, "engine", "assistant.delta", map[string]string{"delta": "x"})
		})

		It("completes the append and reports the committed seq", func() {
			Expect(seq).To(Equal(int64(0)))
		})

		It("commits the event", func() {
			Expect(s.Replay(context.Background(), sid)).To(HaveLen(1))
		})

		It("keeps the writer in step with the log, so recording the cancellation does not collide", func() {
			Expect(w.Append(context.Background(), "engine", "session.cancelled", nil)).To(Equal(int64(1)))
		})
	})
})

// reopenPayload is the caller-supplied follow-up the reopen specs append.
var reopenPayload = map[string]any{"text": "continue"}

// newCompletedWriter builds a temp store and the single writer of a
// session stored as completed.
func newCompletedWriter() (*Store, *EventWriter, string) {
	s := newTestStore()
	sid := mustSession(s)
	w, err := s.NewEventWriter(context.Background(), sid)
	if err != nil {
		panic(err)
	}
	DeferCleanup(func() { _ = w.Close() })
	mustStoreStatus(s, sid, "completed")
	return s, w, sid
}

// mustStoreStatus sets the stored session status; a setup failure panics.
func mustStoreStatus(s *Store, sid, status string) {
	if err := s.UpdateSessionStatus(context.Background(), sid, status); err != nil {
		panic(err)
	}
}

// mustReplay returns the session's event log; a setup failure panics.
func mustReplay(s *Store, sid string) []RecordedEvent {
	evs, err := s.Replay(context.Background(), sid)
	if err != nil {
		panic(err)
	}
	return evs
}

// raceReopen runs two reopen calls concurrently and reports how many
// succeeded.
func raceReopen(w *EventWriter) int {
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := w.ReopenWith(context.Background(), "user", "user.message", reopenPayload)
			errs <- err
		}()
	}
	succeeded := 0
	for range 2 {
		if <-errs == nil {
			succeeded++
		}
	}
	return succeeded
}

var _ = Describe("EventWriter.ReopenWith", func() {
	var (
		s   *Store
		w   *EventWriter
		sid string
		seq int64
		err error
	)

	BeforeEach(func() {
		s, w, sid = newCompletedWriter()
		err, seq = nil, 0
	})

	Context("when the writer is closed", func() {
		BeforeEach(func() {
			if err := w.Close(); err != nil {
				panic(err)
			}
			_, err = w.ReopenWith(context.Background(), "user", "user.message", reopenPayload)
		})

		It("returns ErrClosed", func() {
			Expect(err).To(MatchError(ErrClosed))
		})

		It("appends no event", func() {
			Expect(mustReplay(s, sid)).To(BeEmpty())
		})

		It("leaves the session completed", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("completed"))
		})
	})

	It("refuses an empty actor before the context is consulted, as Append does", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := w.ReopenWith(ctx, "", "user.message", reopenPayload)
		Expect(err).To(MatchError(ErrEmptyActor))
	})

	It("clears the paused flag on success, so a later Resume returns ErrNotPaused", func() {
		if err := w.Pause(context.Background(), PauseInfo{Reason: "budget"}); err != nil {
			panic(err)
		}
		mustStoreStatus(s, sid, "completed")
		if _, err := w.ReopenWith(context.Background(), "user", "user.message", reopenPayload); err != nil {
			panic(err)
		}
		Expect(w.Resume(context.Background())).To(MatchError(ErrNotPaused))
	})

	DescribeTable("refuses a session that is not stored as completed",
		func(status string) {
			mustStoreStatus(s, sid, status)
			_, err := w.ReopenWith(context.Background(), "user", "user.message", reopenPayload)
			Expect(err).To(MatchError(ErrNotCompleted))
		},
		Entry("active", "active"),
		Entry("paused", "paused"),
		Entry("cancelled", "cancelled"),
		Entry("failed", "failed"),
	)

	Context("when the actor is empty", func() {
		BeforeEach(func() { _, err = w.ReopenWith(context.Background(), "", "user.message", reopenPayload) })

		It("returns ErrEmptyActor", func() {
			Expect(err).To(MatchError(ErrEmptyActor))
		})

		It("appends no event", func() {
			Expect(mustReplay(s, sid)).To(BeEmpty())
		})

		It("leaves the session completed", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("completed"))
		})
	})

	Context("when the type is empty", func() {
		BeforeEach(func() { _, err = w.ReopenWith(context.Background(), "user", "", reopenPayload) })

		It("returns ErrEmptyType", func() {
			Expect(err).To(MatchError(ErrEmptyType))
		})

		It("appends no event", func() {
			Expect(mustReplay(s, sid)).To(BeEmpty())
		})

		It("leaves the session completed", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("completed"))
		})
	})

	Context("when the session is stored as completed", func() {
		BeforeEach(func() {
			for _, typ := range []string{"turn.start", "turn.end"} {
				if _, err := w.Append(context.Background(), "engine", typ, nil); err != nil {
					panic(err)
				}
			}
			seq, err = w.ReopenWith(context.Background(), "user", "user.message", reopenPayload)
		})

		It("returns the next contiguous seq", func() {
			Expect(seq).To(Equal(int64(2)))
		})

		It("appends the event at that seq", func() {
			Expect(mustReplay(s, sid)[2].Seq).To(Equal(int64(2)))
		})

		It("moves the session to active", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("active"))
		})

		It("records the caller's type", func() {
			Expect(mustReplay(s, sid)[2].Type).To(Equal("user.message"))
		})

		It("records the caller's actor", func() {
			Expect(mustReplay(s, sid)[2].Actor).To(Equal("user"))
		})

		It("records the caller's payload", func() {
			Expect(mustReplay(s, sid)[2].PayloadJSON).To(Equal(`{"text":"continue"}`))
		})
	})

	Context("when the session is still active", func() {
		BeforeEach(func() {
			mustStoreStatus(s, sid, "active")
			_, err = w.ReopenWith(context.Background(), "user", "user.message", reopenPayload)
		})

		It("appends no event", func() {
			Expect(mustReplay(s, sid)).To(BeEmpty())
		})

		It("leaves the status unchanged", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("active"))
		})

		It("leaves the writer's paused flag clear, so Resume returns ErrNotPaused", func() {
			Expect(w.Resume(context.Background())).To(MatchError(ErrNotPaused))
		})
	})

	Context("when the writer paused the session", func() {
		BeforeEach(func() {
			if err := w.Pause(context.Background(), PauseInfo{Reason: "budget"}); err != nil {
				panic(err)
			}
			_, err = w.ReopenWith(context.Background(), "user", "user.message", reopenPayload)
		})

		It("returns ErrNotCompleted", func() {
			Expect(err).To(MatchError(ErrNotCompleted))
		})

		It("leaves the session paused", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("paused"))
		})

		It("leaves the writer's paused flag set, so Resume still succeeds", func() {
			Expect(w.Resume(context.Background())).To(Succeed())
		})
	})

	Context("when the status change fails after the append", func() {
		BeforeEach(func() {
			mustRawExec(s, `CREATE TRIGGER fail_reopen BEFORE UPDATE ON sessions
				BEGIN SELECT RAISE(ABORT, 'forced reopen failure'); END`)
			_, err = w.ReopenWith(context.Background(), "user", "user.message", reopenPayload)
		})

		It("returns the failure", func() {
			Expect(err).To(MatchError(ContainSubstring("forced reopen failure")))
		})

		It("appends no event", func() {
			Expect(mustReplay(s, sid)).To(BeEmpty())
		})

		It("leaves the session completed", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("completed"))
		})

		It("leaves the writer's next seq unchanged", func() {
			Expect(w.NextSeq()).To(Equal(int64(0)))
		})
	})

	It("lets exactly one of two concurrent calls on a completed session succeed", func() {
		Expect(raceReopen(w)).To(Equal(1))
	})

	Context("when the context is already done", func() {
		BeforeEach(func() {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err = w.ReopenWith(ctx, "user", "user.message", reopenPayload)
		})

		It("returns an error wrapping the context error", func() {
			Expect(err).To(MatchError(context.Canceled))
		})

		It("appends nothing", func() {
			Expect(mustReplay(s, sid)).To(BeEmpty())
		})

		It("leaves the session completed", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("completed"))
		})

		It("leaves the writer's next seq unchanged", func() {
			Expect(w.NextSeq()).To(Equal(int64(0)))
		})

		It("gives the next append the refused call's seq", func() {
			Expect(w.Append(context.Background(), "engine", "session.cancelled", nil)).To(Equal(int64(0)))
		})
	})

	Context("when the context is cancelled after the insert", func() {
		BeforeEach(func() {
			ctx := &cancelledOnceStarted{Context: context.Background()}
			seq, err = w.ReopenWith(ctx, "user", "user.message", reopenPayload)
		})

		It("completes the reopen and reports the committed seq", func() {
			Expect(seq).To(Equal(int64(0)))
		})

		It("keeps the writer in step with the log, so the next append does not collide", func() {
			Expect(w.Append(context.Background(), "engine", "turn.start", nil)).To(Equal(int64(1)))
		})

		It("commits the event", func() {
			Expect(mustReplay(s, sid)).To(HaveLen(1))
		})

		It("moves the session to active", func() {
			sess, _ := getSession(s, sid)
			Expect(sess.Status).To(Equal("active"))
		})
	})
})
