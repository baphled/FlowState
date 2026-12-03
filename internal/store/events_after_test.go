package store

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"gorm.io/gorm"
)

// pageStore seeds one session with n events (seq 0..n-1) and returns
// the store and the session id; panics are setup failures.
func pageStore(n int) (*Store, string) {
	s := newTestStore()
	id := mustSession(s)
	w, err := s.NewEventWriter(context.Background(), id)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = w.Close() })
	for i := 0; i < n; i++ {
		_, err := w.Append(context.Background(), "user", "turn.start", map[string]any{"i": i})
		Expect(err).NotTo(HaveOccurred())
	}
	return s, id
}

// pageSeqs projects a page onto its seq values.
func pageSeqs(events []RecordedEvent) []int64 {
	out := make([]int64, len(events))
	for i, e := range events {
		out[i] = e.Seq
	}
	return out
}

// rangeSeqs lists seq from..to-1, the seqs a page over that span carries.
func rangeSeqs(from, to int64) []int64 {
	out := make([]int64, 0, to-from)
	for seq := from; seq < to; seq++ {
		out = append(out, seq)
	}
	return out
}

// countQueries counts the SELECT statements the store issues from here
// on, so a spec can prove a refusal read nothing.
func countQueries(s *Store) *int {
	n := 0
	err := s.gdb.Callback().Query().Before("gorm:query").Register("test:count-queries", func(*gorm.DB) { n++ })
	Expect(err).NotTo(HaveOccurred())
	return &n
}

var _ = Describe("EventsPage", func() {
	DescribeTable("returns at most limit events after the cursor in seq order",
		func(afterSeq int64, limit int, want []int64) {
			s, id := pageStore(11)
			events, err := s.EventsPage(context.Background(), id, afterSeq, limit)
			Expect(err).NotTo(HaveOccurred())
			Expect(pageSeqs(events)).To(Equal(want))
		},
		Entry("the first five from before the log", int64(-1), 5, rangeSeqs(0, 5)),
		Entry("the next five after seq 4", int64(4), 5, rangeSeqs(5, 10)),
		Entry("the last event alone after seq 9", int64(9), 5, []int64{10}),
	)

	It("answers a cursor at the last seq with a non-nil empty page", func() {
		s, id := pageStore(11)
		events, err := s.EventsPage(context.Background(), id, 10, 5)
		Expect(err).NotTo(HaveOccurred())
		// DeepEqual tells a nil slice from an empty one, so this pins
		// the [] the route renders, never null.
		Expect(events).To(Equal([]RecordedEvent{}))
	})

	It("returns every row after the cursor when the limit exceeds them", func() {
		s, id := pageStore(11)
		events, err := s.EventsPage(context.Background(), id, -1, 1000)
		Expect(err).NotTo(HaveOccurred())
		Expect(pageSeqs(events)).To(Equal(rangeSeqs(0, 11)))
	})

	It("carries the same fields EventsAfter does for the same rows", func() {
		s, id := pageStore(11)
		page, err := s.EventsPage(context.Background(), id, -1, 1000)
		Expect(err).NotTo(HaveOccurred())
		all, err := s.EventsAfter(context.Background(), id, -1)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(Equal(all))
	})

	It("keeps EventsAfter unbounded", func() {
		s, id := pageStore(11)
		events, err := s.EventsAfter(context.Background(), id, -1)
		Expect(err).NotTo(HaveOccurred())
		Expect(pageSeqs(events)).To(Equal(rangeSeqs(0, 11)))
	})

	DescribeTable("refuses a non-positive limit with an error",
		func(limit int) {
			s, id := pageStore(11)
			_, err := s.EventsPage(context.Background(), id, -1, limit)
			Expect(err).To(MatchError(fmt.Errorf("events page limit %d: must be positive", limit)))
		},
		Entry("limit-zero", 0),
		Entry("limit-negative", -1),
	)

	DescribeTable("reads nothing for a non-positive limit",
		func(limit int) {
			s, id := pageStore(11)
			queries := countQueries(s)
			_, _ = s.EventsPage(context.Background(), id, -1, limit)
			Expect(*queries).To(Equal(0))
		},
		Entry("limit-zero", 0),
		Entry("limit-negative", -1),
	)

	It("returns the context error for a cancelled context", func() {
		s, id := pageStore(11)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := s.EventsPage(ctx, id, -1, 5)
		Expect(err).To(MatchError(context.Canceled))
	})

	It("returns no rows for a cancelled context", func() {
		s, id := pageStore(11)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		events, _ := s.EventsPage(ctx, id, -1, 5)
		Expect(events).To(BeNil())
	})

	It("answers ErrClosed on a closed store", func() {
		s, id := pageStore(11)
		if err := s.Close(); err != nil {
			panic(err)
		}
		_, err := s.EventsPage(context.Background(), id, -1, 5)
		Expect(err).To(MatchError(ErrClosed))
	})
})
