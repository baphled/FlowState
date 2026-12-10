package main

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/store"
)

var _ = Describe("Session events --follow terminal set", func() {
	var db, id string
	var st *store.Store
	var ctx context.Context
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	BeforeEach(func() {
		ctx = context.Background()
		db = GinkgoT().TempDir() + "/follow-set.db"
		var err error
		st, err = store.Open(db)
		must(err)
		DeferCleanup(func() { _ = st.Close() })
		sess, err := st.CreateSession(ctx, "sid-follow-set", "p", "m", "h", "sha")
		must(err)
		id = sess.ID
		w, err := st.NewEventWriter(ctx, id)
		must(err)
		_, err = w.Append(ctx, "user", "turn.start", map[string]any{"task": "t"})
		must(err)
		must(w.Close())
		must(st.UpdateSessionStatus(ctx, id, "completed"))
	})

	It("exits 0 on a completed session", func() {
		Expect(runArgv([]string{"session", "events", id, "--db", db, "--follow"}).exit).To(BeZero())
	})

	Context("a reopened (active) session", func() {
		var exit chan int
		BeforeEach(func() {
			w, err := st.NewEventWriter(ctx, id)
			must(err)
			_, err = w.ReopenWith(ctx, "user", "user.message", map[string]any{"text": "again"})
			must(err)
			must(w.Close())
			exit = make(chan int, 1)
			go func() { exit <- runArgv([]string{"session", "events", id, "--db", db, "--follow"}).exit }()
			DeferCleanup(func() {
				_ = st.UpdateSessionStatus(ctx, id, "completed")
				select {
				case <-exit:
				case <-time.After(5 * time.Second):
				}
			})
		})

		It("keeps following until it completes", func() {
			Consistently(exit).WithTimeout(700 * time.Millisecond).WithPolling(50 * time.Millisecond).ShouldNot(Receive())
		})

		It("exits 0 once marked completed", func() {
			must(st.UpdateSessionStatus(ctx, id, "completed"))
			Eventually(exit).WithTimeout(5 * time.Second).WithPolling(50 * time.Millisecond).Should(Receive(BeZero()))
		})
	})
})
