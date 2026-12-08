package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
)

// jobBG is the context every job call of these specs is made on: no job may depend on it.
var jobBG = context.Background()

// jobDone is a stream that answers at once: a job that completes on its first turn.
var jobDone = [][]provider.StreamEvent{{provText("done"), provFinish()}}

// jobAsk is a stream that asks for the allowlisted echo tool, then one that answers: under a budget of 1 or a
// turn limit of 1 the run stops before the second.
var jobAsk = [][]provider.StreamEvent{{provText("need a tool"), provCall(echoCall("j1")), provFinish()}, {provText("late")}}

// doneFact is a streamer factory that answers jobDone.
func doneFact() provider.Streamer { return &execLoopStreamer{turns: jobDone} }

// heldStream holds its stream until release is closed, then answers answer (jobDone[0] for a nil one or any later
// request); it signals in, when set, as requests arrive, and a run cancelled meanwhile gets no event.
type heldStream struct {
	execLoopStreamer
	in      chan struct{}
	release <-chan struct{}
	answer  []provider.StreamEvent
}

func (h *heldStream) Stream(ctx context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	answer := h.answer
	if len(h.reqs) > 0 || answer == nil {
		answer = jobDone[0]
	}
	h.reqs = append(h.reqs, req)
	select {
	case h.in <- struct{}{}: // a nil in is never ready, so the specs that set none skip the signal
	default:
	}
	out := make(chan provider.StreamEvent, len(answer))
	go func() {
		select {
		case <-h.release:
			for _, ev := range answer {
				out <- ev
			}
		case <-ctx.Done():
		}
		close(out)
	}()
	return out
}

// jobSeed is a session with the task "do the thing" on st.
func jobSeed(st *store.Store) *store.Session {
	sess := must(st.CreateSession(jobBG, must(session.NewID()), "scripted", "scripted-model", "harness", "sha"))
	appendLog(st, sess.ID, logged{session.ActorUser, session.TypeTurnStart, `{"task":"do the thing"}`})
	return sess
}

// jobs is a registry over st on cfg whose every job streams through a fresh streamer of fact, a Streamer in cfg
// notwithstanding; it is stopped, joining every runner, when the spec ends.
func jobs(st *store.Store, cfg JobRegistryConfig, fact func() provider.Streamer) *JobRegistry {
	if cfg.Streamer == nil {
		cfg.Streamer = func(context.Context, *store.Session, JobCommand) (provider.Streamer, error) { return fact(), nil }
	}
	cfg.Store, cfg.DBPath = st, filepath.Join(GinkgoT().TempDir(), "jobs.db")
	reg := NewJobRegistry(cfg)
	DeferCleanup(func() { check(reg.stop(jobBG)) })
	return reg
}

// newJobs is jobs with the loop request loop and turns scripted for every job.
func newJobs(st *store.Store, loop SessionExecLoopRequest, turns ...[]provider.StreamEvent) *JobRegistry {
	return jobs(st, JobRegistryConfig{Loop: loop}, func() provider.Streamer { return &execLoopStreamer{turns: turns} })
}

// jobOf is the job jobID as sessionID's log records it now.
func jobOf(st *store.Store, sessionID, jobID string) Job {
	return must(LookupJob(jobBG, sessionID, jobID, SessionJobLog(st)))
}

// eventsOfType is a session's events of the given types, in log order.
func eventsOfType(st *store.Store, sessionID string, eventTypes ...string) []store.RecordedEvent {
	var found []store.RecordedEvent
	for _, e := range must(st.Replay(jobBG, sessionID)) {
		if slices.Contains(eventTypes, e.Type) {
			found = append(found, e)
		}
	}
	return found
}

// leaseFree takes the session's run lease and releases it at once: it fails while any holder keeps the lease.
func leaseFree(st *store.Store, sessionID string) error {
	lease, err := st.AcquireRunLease(jobBG, "exec:"+sessionID, "run:free")
	if err != nil {
		return err
	}
	return lease.Release(jobBG)
}

// tapAppender is the store's appender behind a tap: it notes every event asked of it and fails the type fail names.
type tapAppender struct {
	st   *store.Store
	fail string
	seen []string
}

func (a *tapAppender) Append(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error) {
	a.seen = append(a.seen, eventType)
	if eventType == a.fail {
		return 0, errors.New("append failed: " + eventType)
	}
	return storeJobAppender{st: a.st}.Append(ctx, sessionID, actor, eventType, payload)
}

// stopOnAccepted is the store's appender behind a stop of reg: once job.accepted is appended, after the slot was
// taken and before the runner is launched, it notes the slots held and stops the registry, as a shutdown there does.
type stopOnAccepted struct {
	storeJobAppender
	reg  *JobRegistry
	held int
}

func (a *stopOnAccepted) Append(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error) {
	seq, err := a.storeJobAppender.Append(ctx, sessionID, actor, eventType, payload)
	if err == nil && eventType == TypeJobAccepted {
		a.held = a.reg.InUse()
		check(a.reg.stop(jobBG))
	}
	return seq, err
}

// lateJobLog reads no job once and later's jobs afterwards: a job another process appended between the two reads
// of one acceptance.
type lateJobLog struct {
	reads int
	later []Job
}

func (l *lateJobLog) Jobs(context.Context, string) ([]Job, error) {
	l.reads++
	if l.reads == 1 {
		return nil, nil
	}
	return l.later, nil
}

// leftAccepted is the window a lost process leaves: job.accepted for old (c9) appended, no event of its run.
func leftAccepted(st *store.Store, sessionID string) {
	appendLog(st, sessionID, logged{session.ActorUser, TypeJobAccepted, `{"job_id":"old","command_id":"c9","payload_digest":"d"}`})
}

var _ = Describe("JobRegistry", func() {
	var (
		st   *store.Store
		sess *store.Session
		reg  *JobRegistry
	)
	// refuse accepts c1 on the outer session and returns its refusal, when there is one.
	refuse := func() error {
		_, err := reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"})
		return err
	}
	BeforeEach(func() {
		st = must(store.OpenMemory())
		DeferCleanup(func() { _ = st.Close() })
		sess = jobSeed(st)
	})

	Describe("a new command", func() {
		var job Job
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
		})
		It("is answered with the acceptance its job.accepted event records", func() {
			Expect(job).To(Equal(Job{JobID: job.JobID, SessionID: sess.ID, CommandID: "c1", PayloadDigest: must(JobCommand{CommandID: "c1"}.Digest()), State: JobAccepted, Cursor: 1}))
		})
		It("gets a job ID that is not empty", func() { Expect(job.JobID).NotTo(BeEmpty()) })
		It("gets a job ID distinct from the session's", func() { Expect(job.JobID).NotTo(Equal(sess.ID)) })
		It("records the acceptance on behalf of the user", func() { Expect(eventsOfType(st, sess.ID, TypeJobAccepted)[0].Actor).To(Equal(session.ActorUser)) })
		It("runs to completion through the loop on a session with no tools", func() {
			check(reg.wait(jobBG))
			Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCompleted))
		})
		It("marks the session completed once the job ends", func() { check(reg.wait(jobBG)); Expect(statusOf(st, sess.ID)).To(Equal("completed")) })
		It("releases the run lease once the job ends", func() {
			check(reg.wait(jobBG))
			Expect(leaseFree(st, sess.ID)).To(Succeed())
		})
	})
	It("runs a job on the registry's context, not the caller's", func() {
		release := make(chan struct{})
		reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{release: release} })
		ctx, cancel := context.WithCancel(jobBG)
		defer cancel()
		job := must(reg.Accept(ctx, sess.ID, JobCommand{CommandID: "c1"}))
		cancel()
		close(release)
		check(reg.wait(jobBG))
		Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCompleted))
	})
	DescribeTable("refuses a command before anything is taken",
		func(loop SessionExecLoopRequest, cmd JobCommand, code string) {
			reg = newJobs(st, loop, jobDone...)
			_, err := reg.Accept(jobBG, sess.ID, cmd)
			Expect(ErrorCode(err)).To(Equal(code))
		},
		Entry("that is invalid", SessionExecLoopRequest{}, JobCommand{}, CodeUsage),
		Entry("that carries a message, the follow-up turn R1d serves", SessionExecLoopRequest{}, JobCommand{CommandID: "c1", Message: "again"}, CodeUsage),
		Entry("when its loop needs an allowlist and has none, instead of falling back to the text turn", SessionExecLoopRequest{RequireAllowlist: true}, JobCommand{CommandID: "c1"}, CodeUsage),
	)
	Context("with a streamer resolver that answers none", func() {
		BeforeEach(func() {
			reg = jobs(st, JobRegistryConfig{Streamer: func(context.Context, *store.Session, JobCommand) (provider.Streamer, error) { return nil, nil }}, nil)
		})
		It("refuses the command, rather than accepting a job that cannot run", func() { Expect(refuse()).To(MatchError(ErrExecLoopConfig)) })
		It("takes no lease for it", func() { _ = refuse(); Expect(leaseFree(st, sess.ID)).To(Succeed()) })
	})
	It("refuses a command on an unknown session with session_not_found", func() {
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		_, err := reg.Accept(jobBG, "nope", JobCommand{CommandID: "c1"})
		Expect(ErrorCode(err)).To(Equal(CodeSessionMissing))
	})

	Context("with a job held at its stream", func() {
		var job Job
		BeforeEach(func() {
			reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{} })
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
		})
		It("holds one slot while the job runs", func() { Expect(reg.InUse()).To(Equal(1)) })
		It("keeps the session's run lease while the job runs", func() { Expect(leaseFree(st, sess.ID)).To(MatchError(store.ErrSessionBusy)) })
		It("answers a new command on the same session session_busy", func() {
			_, err := reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"})
			Expect(ErrorCode(err)).To(Equal(CodeSessionBusy))
		})
		It("answers a repeat of the command with the running job", func() { Expect(must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))).To(Equal(job)) })
		It("appends no second job.accepted for a repeat", func() {
			_, _ = reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"})
			Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(HaveLen(1))
		})
		It("gives the slot back once the job ends", func() {
			check(reg.stop(jobBG))
			Expect(reg.InUse()).To(BeZero())
		})
	})
	Context("with the session's run lease held by another run", func() {
		var err error
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			acquireTestLease(st, "exec:"+sess.ID, "cli")
			err = refuse()
		})
		It("answers session_busy", func() { Expect(ErrorCode(err)).To(Equal(CodeSessionBusy)) })
		It("with the fixed message, carrying no holder detail", func() { Expect(err.Error()).To(Equal("session_busy: a run or job already holds this session")) })
		It("takes no slot", func() { Expect(reg.InUse()).To(BeZero()) })
		It("appends nothing", func() { Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(BeEmpty()) })
	})
	Context("with the cap full", func() {
		var (
			release  chan struct{}
			accepted [MaxConcurrentJobs]Job
			ids      [MaxConcurrentJobs]string
		)
		BeforeEach(func() {
			release = make(chan struct{})
			reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{release: release} })
			for i := range accepted {
				ids[i] = jobSeed(st).ID
				accepted[i] = must(reg.Accept(jobBG, ids[i], JobCommand{CommandID: "c1"}))
			}
		})
		It("refuses the next job with job_cap_reached", func() { Expect(ErrorCode(refuse())).To(Equal(CodeJobCapReached)) })
		It("appends nothing for the refused command", func() { _ = refuse(); Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(BeEmpty()) })
		It("leaves the in-use count unchanged", func() { _ = refuse(); Expect(reg.InUse()).To(Equal(MaxConcurrentJobs)) })
		It("releases the refused session's lease", func() { _ = refuse(); Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("answers a repeat of a held job with that job", func() {
			Expect(must(reg.Accept(jobBG, ids[0], JobCommand{CommandID: "c1"}))).To(Equal(accepted[0]))
		})
		It("takes no slot for a repeat at the cap", func() {
			_, _ = reg.Accept(jobBG, ids[0], JobCommand{CommandID: "c1"})
			Expect(reg.InUse()).To(Equal(MaxConcurrentJobs))
		})
		It("decides a held lease before the cap: session_busy, not job_cap_reached", func() {
			acquireTestLease(st, "exec:"+sess.ID, "cli")
			Expect(ErrorCode(refuse())).To(Equal(CodeSessionBusy))
		})
		It("accepts the command once a slot is free, not session_busy", func() {
			_ = refuse()
			close(release)
			check(reg.wait(jobBG))
			Expect(refuse()).NotTo(HaveOccurred())
		})
	})
	Context("when job.accepted cannot be appended", func() {
		var err error
		BeforeEach(func() {
			reg = jobs(st, JobRegistryConfig{Appender: &tapAppender{st: st, fail: TypeJobAccepted}}, doneFact)
			err = refuse()
		})
		It("returns the append error", func() { Expect(err).To(MatchError(ContainSubstring("record job.accepted"))) })
		It("releases the slot", func() { Expect(reg.InUse()).To(BeZero()) })
		It("releases the lease, so a retry is not session_busy", func() {
			reg.appender = storeJobAppender{st: st}
			Expect(refuse()).NotTo(HaveOccurred())
		})
	})
	Context("after the registry is stopped", func() {
		var err error
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			check(reg.stop(jobBG))
			err = refuse()
		})
		It("refuses a command without starting a job", func() { Expect(err).To(MatchError(ErrJobRegistryClosed)) })
		It("appends nothing for it", func() { Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(BeEmpty()) })
		It("leaves the in-use count unchanged", func() { Expect(reg.InUse()).To(BeZero()) })
		It("releases the lease it took", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
	})

	Context("with a job that ended", func() {
		var ended Job
		conflict := func() error {
			_, err := reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1", Budget: 5})
			return err
		}
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			ended = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			check(reg.wait(jobBG))
		})
		It("answers a repeat with the job in the state it ended in", func() {
			Expect(must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))).To(Equal(Job{JobID: ended.JobID,
				SessionID: sess.ID, CommandID: "c1", PayloadDigest: ended.PayloadDigest, State: JobCompleted, Cursor: 1}))
		})
		It("answers the same command_id with a different digest command_conflict", func() {
			Expect(ErrorCode(conflict())).To(Equal(CodeCommandConflict))
		})
		It("takes no lease for a command_conflict", func() { _ = conflict(); Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("appends nothing for a command_conflict", func() {
			_ = conflict()
			Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(HaveLen(1))
		})
		It("refuses a new command on the completed session with session_terminal", func() {
			_, err := reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"})
			Expect(ErrorCode(err)).To(Equal(CodeSessionTerminal))
		})
	})

	Describe("concurrent repeats of one command", func() {
		type outcome struct {
			job Job
			err error
		}
		var ids []string
		BeforeEach(func() {
			reg, ids = newJobs(st, SessionExecLoopRequest{}, jobDone...), nil
			out, wg := make(chan outcome, 100), (sync.WaitGroup{})
			for range 100 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					job, err := reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"})
					out <- outcome{job, err}
				}()
			}
			wg.Wait()
			close(out)
			for o := range out {
				check(o.err)
				ids = append(ids, o.job.JobID)
			}
			check(reg.wait(jobBG))
		})
		It("are all answered with the same job", func() { Expect(ids).To(HaveEach(ids[0])) })
		It("all hundred of them", func() { Expect(ids).To(HaveLen(100)) })
		It("append one job.accepted", func() { Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(HaveLen(1)) })
		It("run one turn", func() { Expect(eventsOfType(st, sess.ID, TypeAssistantMessage)).To(HaveLen(1)) })
	})

	Describe("a job another process appended between the two reads of a command", func() {
		var (
			prior Job
			tap   *tapAppender
		)
		BeforeEach(func() {
			prior = Job{JobID: "j0", SessionID: sess.ID, CommandID: "c1", PayloadDigest: must(JobCommand{CommandID: "c1"}.Digest()),
				State: JobAccepted, Cursor: 9}
			tap = &tapAppender{st: st}
			reg = jobs(st, JobRegistryConfig{Log: &lateJobLog{later: []Job{prior}}, Appender: tap}, doneFact)
		})
		It("is answered with that job", func() { Expect(must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))).To(Equal(prior)) })
		It("appends no second job.accepted", func() {
			_, _ = reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"})
			Expect(tap.seen).To(BeEmpty())
		})
		It("releases the lease it took for the re-read", func() {
			_, _ = reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"})
			Expect(leaseFree(st, sess.ID)).To(Succeed())
		})
	})

	Describe("four jobs stopped at their budget", func() {
		var (
			paused []string
			fifth  Job
		)
		BeforeEach(func() {
			paused, reg = nil, newJobs(st, SessionExecLoopRequest{Allow: []string{"echo"}}, jobAsk...)
			for range MaxConcurrentJobs {
				id := jobSeed(st).ID
				must(reg.Accept(jobBG, id, JobCommand{CommandID: "c1", Budget: 1}))
				paused = append(paused, id)
			}
			check(reg.wait(jobBG))
			fifth = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
		})
		It("leave all four sessions paused", func() {
			Expect([]string{statusOf(st, paused[0]), statusOf(st, paused[1]), statusOf(st, paused[2]), statusOf(st, paused[3])}).To(Equal([]string{"paused", "paused", "paused", "paused"}))
		})
		It("give their four slots back", func() { Expect(reg.InUse()).To(Equal(1)) })
		It("do not block a fifth job", func() { Expect(fifth.JobID).NotTo(BeEmpty()) })
		It("let the fifth job run to its end", func() {
			check(reg.wait(jobBG))
			Expect(jobOf(st, sess.ID, fifth.JobID).State).To(Equal(JobCompleted))
		})
	})
	DescribeTable("a command's limits reach the loop",
		func(cmd JobCommand, want JobState) {
			reg = newJobs(st, SessionExecLoopRequest{Allow: []string{"echo"}}, jobAsk...)
			job := must(reg.Accept(jobBG, sess.ID, cmd))
			check(reg.wait(jobBG))
			Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(want))
		},
		Entry("a budget of 1 stops the job at the budget: paused", JobCommand{CommandID: "c1", Budget: 1}, JobPaused),
		Entry("a turn limit of 1 fails the job at the limit", JobCommand{CommandID: "c1", MaxTurns: 1}, JobFailed),
	)

	Context("with a session its job paused at the budget", func() {
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{Allow: []string{"echo"}}, jobAsk...)
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1", Budget: 1}))
			check(reg.wait(jobBG))
			// The second job's stream is held, so that the session is read while that job runs.
			release := make(chan struct{})
			reg.streamer = func(context.Context, *store.Session, JobCommand) (provider.Streamer, error) {
				return &heldStream{release: release}, nil
			}
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"}))
		})
		It("records session.resumed between the two job.accepted events", func() {
			Expect(types(eventsOfType(st, sess.ID, TypeJobAccepted, "session.resumed"))).To(
				Equal([]string{TypeJobAccepted, "session.resumed", TypeJobAccepted}))
		})
		It("has the session active while the second job runs", func() { Expect(statusOf(st, sess.ID)).To(Equal("active")) })
	})
	Context("with a session paused at the budget, after the registry is stopped", func() {
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{Allow: []string{"echo"}}, jobAsk...)
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c0", Budget: 1}))
			check(reg.wait(jobBG))
			check(reg.stop(jobBG))
		})
		It("refuses its command", func() { Expect(refuse()).To(MatchError(ErrJobRegistryClosed)) })
		It("leaves the session paused", func() { _ = refuse(); Expect(statusOf(st, sess.ID)).To(Equal("paused")) })
		It("appends no session.resumed", func() { _ = refuse(); Expect(eventsOfType(st, sess.ID, "session.resumed")).To(BeEmpty()) })
	})

	Describe("a job a lost process left accepted", func() {
		var (
			tap *tapAppender
			job Job
		)
		BeforeEach(func() {
			leftAccepted(st, sess.ID)
			tap = &tapAppender{st: st}
			reg = jobs(st, JobRegistryConfig{Appender: tap}, doneFact)
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			check(reg.wait(jobBG))
		})
		It("is recorded interrupted before the next command is accepted", func() {
			Expect(tap.seen).To(Equal([]string{TypeSessionInterrupted, TypeJobAccepted}))
		})
		It("then reads interrupted", func() { Expect(jobOf(st, sess.ID, "old").State).To(Equal(JobInterrupted)) })
		It("with the reason process_lost", func() {
			Expect(payloadFieldText(eventsOfType(st, sess.ID, TypeSessionInterrupted)[0].PayloadJSON, "reason")).To(Equal(ReasonProcessLost))
		})
		It("while the next command's job runs as usual", func() { Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCompleted)) })
	})
	It("gets no second record when the crash recovery already recorded a mid-run crash", func() {
		leftAccepted(st, sess.ID)
		appendLog(st, sess.ID, logged{session.ActorEngine, "provider.request", `{}`})
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
		check(reg.wait(jobBG))
		Expect(eventsOfType(st, sess.ID, TypeSessionInterrupted)).To(HaveLen(1))
	})
	Context("when the interrupted record of a lost job cannot be appended", func() {
		var err error
		BeforeEach(func() {
			leftAccepted(st, sess.ID)
			reg = jobs(st, JobRegistryConfig{Appender: &tapAppender{st: st, fail: TypeSessionInterrupted}}, doneFact)
			err = refuse()
		})
		It("returns the append error", func() { Expect(err).To(MatchError(ContainSubstring("record interrupted job"))) })
		It("appends no job.accepted for the new command", func() { Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(HaveLen(1)) })
		It("releases the lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("takes no slot", func() { Expect(reg.InUse()).To(BeZero()) })
	})

	Context("when the registry stops after a command took its slot", func() {
		var (
			job     Job
			stopper *stopOnAccepted
		)
		BeforeEach(func() {
			stopper = &stopOnAccepted{storeJobAppender: storeJobAppender{st: st}}
			reg = jobs(st, JobRegistryConfig{Appender: stopper}, doneFact)
			stopper.reg = reg
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			check(reg.wait(jobBG)) // no runner was launched, so the join returns at once
		})
		It("had its slot held when the stop landed", func() { Expect(stopper.held).To(Equal(1)) })
		It("records the job interrupted", func() { Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobInterrupted)) })
		It("with the reason shutdown", func() {
			Expect(payloadFieldText(eventsOfType(st, sess.ID, TypeSessionInterrupted)[0].PayloadJSON, "reason")).To(Equal(ReasonShutdown))
		})
		It("records no session.cancelled", func() { Expect(eventsOfType(st, sess.ID, session.TypeSessionCancelled)).To(BeEmpty()) })
		It("leaves the session active", func() { Expect(statusOf(st, sess.ID)).To(Equal("active")) })
		It("gives the slot back", func() { Expect(reg.InUse()).To(BeZero()) })
		It("releases the run lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("starts no runner", func() { Expect(eventsOfType(st, sess.ID, TypeAssistantMessage)).To(BeEmpty()) })
	})

	Context("when the job's run lease is stolen mid-run", func() {
		var (
			job    Job
			stream *heldStream
			free   func() // releases the thief's lease
		)
		BeforeEach(func() {
			// The loop's entry observer hands over the runner's lease; it is restored once the runners are joined.
			prev, leases := observeExecLoop, make(chan ExecLease, 1)
			observeExecLoop = func(cfg ExecLoopConfig) { leases <- cfg.Lease }
			DeferCleanup(func() { observeExecLoop = prev })
			release := make(chan struct{})
			stream = &heldStream{in: make(chan struct{}, 1), release: release, answer: jobAsk[0]}
			reg = jobs(st, JobRegistryConfig{Loop: SessionExecLoopRequest{Allow: []string{"echo"}}}, func() provider.Streamer { return stream })
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			handle := <-leases // the runner's lease, as its loop starts
			<-stream.in        // while its first request is streamed
			check(handle.(*store.RunLease).Release(jobBG))
			_, free = acquireTestLease(st, "exec:"+sess.ID, "thief")
			close(release)
			check(reg.wait(jobBG))
		})
		It("streamed a turn under the lease before it was lost", func() { Expect(eventsOfType(st, sess.ID, TypeAssistantMessage)).To(HaveLen(1)) })
		It("makes no request after the fence", func() { Expect(stream.reqs).To(HaveLen(1)) })
		It("appends no end of its own: the job stays open, as a lost run", func() { Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobAccepted)) })
		It("leaves the session active", func() { Expect(statusOf(st, sess.ID)).To(Equal("active")) })
		It("gives the slot back", func() { Expect(reg.InUse()).To(BeZero()) })
		It("leaves the thief's lease held", func() { Expect(leaseFree(st, sess.ID)).To(MatchError(store.ErrSessionBusy)) })
		It("is recorded interrupted by the next command", func() {
			free()
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"}))
			check(reg.wait(jobBG))
			Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobInterrupted))
		})
	})
})
