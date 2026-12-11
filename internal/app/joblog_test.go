package app

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
)

// logged is one event as a spec seeds a session's log with it.
type logged struct{ actor, typ, payload string }

// The events that end a job, as the engine writes them.
const (
	endLog       = `{"status":"completed"}`
	budgetEndLog = `{"status":"budget_exhausted"}`
	fatalLog     = `{"error":"boom","terminal":true}`
	overflowLog  = `{"error":"too long","terminal":false}`
)

// acceptedLog is a job.accepted event naming j1 (c1, digest d1).
var acceptedLog = logged{session.ActorUser, TypeJobAccepted, `{"job_id":"j1","command_id":"c1","payload_digest":"d1"}`}

// appendLog appends events to sessionID's log through one writer.
func appendLog(st *store.Store, sessionID string, events ...logged) {
	w := must(st.NewEventWriter(jobBG, sessionID))
	for _, e := range events {
		must(w.Append(jobBG, e.actor, e.typ, json.RawMessage(e.payload)))
	}
	check(w.Close())
}

// logSeed is a store and a session whose log holds events.
func logSeed(events ...logged) (*store.Store, string) {
	st := must(store.OpenMemory())
	DeferCleanup(func() { _ = st.Close() })
	sess := must(st.CreateSession(jobBG, "job-log", "scripted", "scripted-model", "harness", "sha"))
	appendLog(st, sess.ID, events...)
	return st, sess.ID
}

var _ = Describe("SessionJobLog", func() {
	DescribeTable("reads one job from job.accepted, closed by the first event after it that ends its run",
		func(tail []logged, want JobState) {
			st, id := logSeed(append([]logged{acceptedLog}, tail...)...)
			jobs := must(SessionJobLog(st).Jobs(jobBG, id))
			Expect(jobs).To(Equal([]Job{{JobID: "j1", SessionID: id, CommandID: "c1", PayloadDigest: "d1",
				State: want, Cursor: 0}}))
		},
		Entry("accepted while nothing ended it", nil, JobAccepted),
		Entry("completed, on turn.end", []logged{{session.ActorEngine, TypeTurnEnd, endLog}}, JobCompleted),
		Entry("still accepted, on a budget turn.end alone", []logged{{session.ActorEngine, TypeTurnEnd, budgetEndLog}}, JobAccepted),
		Entry("paused, on a budget turn.end and its session.paused", []logged{{session.ActorEngine, TypeTurnEnd, budgetEndLog},
			{session.ActorEngine, "session.paused", `{"reason":"budget_exhausted"}`}}, JobPaused),
		Entry("paused, on session.paused", []logged{{session.ActorEngine, "session.paused", `{"reason":"hook_stop"}`}}, JobPaused),
		Entry("cancelled, on session.cancelled", []logged{{session.ActorEngine, session.TypeSessionCancelled, `{"status":"cancelled"}`}}, JobCancelled),
		Entry("interrupted, on session.interrupted", []logged{{session.ActorEngine, TypeSessionInterrupted, `{"reason":"process_lost"}`}}, JobInterrupted),
		Entry("completed, on swarm.job.completed", []logged{{session.ActorEngine, TypeSwarmJobCompleted, `{"job_id":"j1","child_ids":[],"accepted":false}`}}, JobCompleted),
		Entry("failed, on swarm.job.failed", []logged{{session.ActorEngine, TypeSwarmJobFailed, `{"job_id":"j1","child_ids":[]}`}}, JobFailed),
		Entry("cancelled, on swarm.job.cancelled", []logged{{session.ActorEngine, TypeSwarmJobCancelled, `{"job_id":"j1","child_ids":[]}`}}, JobCancelled),
		Entry("failed, on a terminal provider.error", []logged{{session.ActorEngine, TypeProviderError, fatalLog}}, JobFailed),
		Entry("still accepted, on a provider.error that is not terminal", []logged{{session.ActorEngine, TypeProviderError, overflowLog}}, JobAccepted),
	)
	It("lists a session's jobs oldest first, each with the state its own run ended in", func() {
		st, id := logSeed(acceptedLog, logged{session.ActorEngine, TypeTurnEnd, endLog},
			logged{session.ActorUser, TypeJobAccepted, `{"job_id":"j2","command_id":"c2","payload_digest":"d2"}`},
			logged{session.ActorEngine, session.TypeSessionCancelled, `{"status":"cancelled"}`})
		Expect(must(SessionJobLog(st).Jobs(jobBG, id))).To(Equal([]Job{
			{JobID: "j1", SessionID: id, CommandID: "c1", PayloadDigest: "d1", State: JobCompleted, Cursor: 0},
			{JobID: "j2", SessionID: id, CommandID: "c2", PayloadDigest: "d2", State: JobCancelled, Cursor: 2}}))
	})
	DescribeTable("opens no job",
		func(events ...logged) {
			st, id := logSeed(events...)
			Expect(must(SessionJobLog(st).Jobs(jobBG, id))).To(BeEmpty())
		},
		Entry("for a session that has none"),
		Entry("for a job.accepted that names no job", logged{session.ActorUser, TypeJobAccepted, `{"command_id":"c1"}`}),
		Entry("for a job.accepted whose payload does not decode into the record", logged{session.ActorUser, TypeJobAccepted, `{"job_id":42}`}),
	)
	It("refuses a typed nil reader as no reader", func() {
		_, err := JobLogReader((*storeJobLog)(nil)).Jobs(jobBG, "s1")
		Expect(err).To(MatchError("job log reader is nil"))
	})
	It("returns the store's error instead of a job list", func() {
		st := must(store.OpenMemory())
		check(st.Close())
		_, err := SessionJobLog(st).Jobs(jobBG, "s1")
		Expect(err).To(MatchError(store.ErrClosed))
	})
})
