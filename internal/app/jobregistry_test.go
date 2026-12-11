package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/tool"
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
// request); it signals in, when set, as requests arrive, and a run cancelled meanwhile gets no event. cut, when
// set, is closed as the run's context ends, and the stream then stays open until release.
type heldStream struct {
	execLoopStreamer
	in      chan struct{}
	release <-chan struct{}
	answer  []provider.StreamEvent
	cut     chan struct{}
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
			if h.cut != nil {
				close(h.cut)
				<-h.release
			}
		}
		close(out)
	}()
	return out
}

// toolThenHold answers its first request at once with a tool call, then holds the next one, signalling arrived
// as it comes, until the run's context ends: a run with partial output, held at its second request.
type toolThenHold struct {
	execLoopStreamer
	arrived chan struct{}
	asks    int
}

func (s *toolThenHold) Stream(ctx context.Context, _ *provider.ChatRequest) <-chan provider.StreamEvent {
	s.asks++
	if s.asks == 1 {
		out := make(chan provider.StreamEvent, 2)
		out <- provCall(echoCall("p1"))
		out <- provFinish()
		close(out)
		return out
	}
	s.arrived <- struct{}{}
	out := make(chan provider.StreamEvent)
	go func() {
		<-ctx.Done()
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
// notwithstanding; it is shut down, joining every runner, when the spec ends.
func jobs(st *store.Store, cfg JobRegistryConfig, fact func() provider.Streamer) *JobRegistry {
	if cfg.Streamer == nil {
		cfg.Streamer = func(context.Context, *store.Session, JobCommand) (provider.Streamer, error) { return fact(), nil }
	}
	cfg.Store, cfg.DBPath = st, filepath.Join(GinkgoT().TempDir(), "jobs.db")
	reg := NewJobRegistry(cfg)
	DeferCleanup(func() { check(reg.Shutdown(jobBG)) })
	return reg
}

// cancelBeforeRun makes every job reg launches start on a context already cancelled with cause, as a Cancel or a
// Shutdown that reached the job between its launch and its runner's first write.
func cancelBeforeRun(reg *JobRegistry, cause error) {
	spawn := reg.spawn
	reg.spawn = func() (context.Context, context.CancelCauseFunc) {
		jctx, cancel := spawn()
		cancel(cause)
		return jctx, cancel
	}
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
	st        *store.Store
	fail      string
	seen      []string
	reopenErr error // when set, Reopen answers it and writes nothing: a session that stopped being completed
}

// Reopen notes the event and fails the type fail names, or answers reopenErr, before the store's own reopen.
func (a *tapAppender) Reopen(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error) {
	a.seen = append(a.seen, "reopen:"+eventType)
	if a.reopenErr != nil {
		return 0, a.reopenErr
	}
	if eventType == a.fail {
		return 0, errors.New("append failed: " + eventType)
	}
	return storeJobAppender{st: a.st}.Reopen(ctx, sessionID, actor, eventType, payload)
}

func (a *tapAppender) Append(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error) {
	a.seen = append(a.seen, eventType)
	if eventType == a.fail {
		return 0, errors.New("append failed: " + eventType)
	}
	return storeJobAppender{st: a.st}.Append(ctx, sessionID, actor, eventType, payload)
}

// stopOnAccepted is the store's appender behind a shutdown of reg: once job.accepted is appended, after the slot
// was taken and before the runner is launched, it notes the slots held and shuts the registry down.
type stopOnAccepted struct {
	*tapAppender
	reg  *JobRegistry
	held int
}

func (a *stopOnAccepted) Append(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error) {
	seq, err := a.tapAppender.Append(ctx, sessionID, actor, eventType, payload)
	if err == nil && eventType == TypeJobAccepted {
		a.held = a.reg.InUse()
		check(a.reg.Shutdown(jobBG))
	}
	return seq, err
}

// cancelOnReadLog is the store's job log until its at-th read, which ends the caller's context after it: a
// command whose caller gave up between the slot and the resume.
type cancelOnReadLog struct {
	storeJobLog
	at     int
	reads  int
	cancel context.CancelFunc
}

func (l *cancelOnReadLog) Jobs(ctx context.Context, sessionID string) ([]Job, error) {
	jobs, err := l.storeJobLog.Jobs(ctx, sessionID)
	l.reads++
	if l.reads == l.at {
		l.cancel()
	}
	return jobs, err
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
		Entry("that carries a message over the bound", SessionExecLoopRequest{}, JobCommand{CommandID: "c1", Message: strings.Repeat("m", MaxJobMessageChars+1)}, CodeUsage),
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
			check(reg.Shutdown(jobBG))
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
			check(reg.Shutdown(jobBG))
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
			check(reg.Shutdown(jobBG))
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
			stopper = &stopOnAccepted{tapAppender: &tapAppender{st: st}}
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

	Context("when the registry shuts down after a command took its slot and the interrupted record fails", func() {
		var job Job
		BeforeEach(func() {
			stopper := &stopOnAccepted{tapAppender: &tapAppender{st: st, fail: TypeSessionInterrupted}}
			reg = jobs(st, JobRegistryConfig{Appender: stopper}, doneFact)
			stopper.reg = reg
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
		})
		It("gives the slot back", func() { Expect(reg.InUse()).To(BeZero()) })
		It("releases the run lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("leaves the job accepted until a later command", func() {
			Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobAccepted))
		})
		Context("and a later registry takes the next command", func() {
			BeforeEach(func() {
				must(newJobs(st, SessionExecLoopRequest{}, jobDone...).Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"}))
			})
			It("records the job interrupted", func() {
				Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobInterrupted))
			})
			It("appends one session.interrupted in all", func() {
				Expect(eventsOfType(st, sess.ID, TypeSessionInterrupted)).To(HaveLen(1))
			})
		})
	})

	Context("when a paused session's resume fails because the caller's context ended", func() {
		var err error
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{Allow: []string{"echo"}}, jobAsk...)
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1", Budget: 1}))
			check(reg.wait(jobBG))
			ctx, cancel := context.WithCancel(jobBG)
			DeferCleanup(cancel)
			reg.log = &cancelOnReadLog{storeJobLog: storeJobLog{st: st}, at: 3, cancel: cancel}
			_, err = reg.Accept(ctx, sess.ID, JobCommand{CommandID: "c2"})
		})
		It("answers the resume error", func() { Expect(err).To(MatchError(ContainSubstring("resume"))) })
		It("gives the slot back", func() { Expect(reg.InUse()).To(BeZero()) })
		It("releases the run lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("leaves the session paused", func() { Expect(statusOf(st, sess.ID)).To(Equal("paused")) })
		It("appends no job.accepted", func() { Expect(eventsOfType(st, sess.ID, TypeJobAccepted)).To(HaveLen(1)) })
	})

	Context("with a job held at its stream and a wait whose context ended first", func() {
		var waitErr error
		BeforeEach(func() {
			reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{} })
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			ctx, cancel := context.WithCancel(jobBG)
			cancel()
			waitErr = reg.wait(ctx)
		})
		It("answers the context's error", func() { Expect(waitErr).To(MatchError(context.Canceled)) })
		It("leaves no goroutine of its own parked on the runners", func() {
			buf := make([]byte, 1<<20)
			Expect(string(buf[:runtime.Stack(buf, true)])).NotTo(ContainSubstring("(*JobRegistry).wait"))
		})
	})

	Context("with a job held at its stream until its context ends", func() {
		var (
			cut, release chan struct{}
			letGo        func()
			job          Job
			failure      error
		)
		BeforeEach(func() {
			cut, release = make(chan struct{}), make(chan struct{})
			letGo = sync.OnceFunc(func() { close(release) })
			entered := make(chan struct{}, 1)
			reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer {
				return &heldStream{in: entered, release: release, cut: cut}
			})
			DeferCleanup(letGo) // before the registry's Shutdown, so a run left cut still ends
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			select {
			case <-entered: // the run is at its stream, where a signal finds it
			case <-time.After(10 * time.Second):
				panic("the job never reached its stream")
			}
		})
		It("refuses an empty job ID as usage, never as the whole session", func() {
			Expect(ErrorCode(reg.Cancel(jobBG, sess.ID, ""))).To(Equal(CodeUsage))
		})
		It("keeps the live job running after an empty job ID", func() {
			_ = reg.Cancel(jobBG, sess.ID, "")
			Expect(reg.InUse()).To(Equal(1))
		})
		Describe("Cancel", func() {
			var returned chan error
			BeforeEach(func() {
				ch := make(chan error, 1)
				returned = ch // a local for the goroutine: the next spec rebinds returned
				go func() { ch <- reg.Cancel(jobBG, sess.ID, job.JobID) }()
				<-cut // the job's context is cut; its run is held at the stream until let go
			})
			It("has not returned while the job is still ending", func() {
				Consistently(returned).WithTimeout(100 * time.Millisecond).WithPolling(10 * time.Millisecond).ShouldNot(Receive())
			})
			Context("once the run reached its end", func() {
				BeforeEach(func() {
					letGo()
					failure = <-returned
				})
				It("returns no error", func() { Expect(failure).NotTo(HaveOccurred()) })
				It("ends the job cancelled", func() {
					Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCancelled))
				})
				It("marks the session cancelled", func() { Expect(statusOf(st, sess.ID)).To(Equal("cancelled")) })
				It("writes one session.cancelled", func() {
					Expect(eventsOfType(st, sess.ID, session.TypeSessionCancelled)).To(HaveLen(1))
				})
				It("gives the slot back", func() { Expect(reg.InUse()).To(BeZero()) })
				It("releases the run lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
			})
		})
		Describe("Shutdown", func() {
			var shutdown chan error
			BeforeEach(func() {
				ch := make(chan error, 1)
				shutdown = ch // a local for the goroutine: the next spec rebinds shutdown
				go func() { ch <- reg.Shutdown(jobBG) }()
				<-cut // the registry is closing: the job's context was cut under its lock
			})
			It("has not returned while the job is still ending", func() {
				Consistently(shutdown).WithTimeout(100 * time.Millisecond).WithPolling(10 * time.Millisecond).ShouldNot(Receive())
			})
			Context("once the run reached its end", func() {
				BeforeEach(func() {
					letGo()
					failure = <-shutdown
				})
				It("returns no error", func() { Expect(failure).NotTo(HaveOccurred()) })
				It("ends the job interrupted", func() {
					Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobInterrupted))
				})
				It("records one session.interrupted", func() {
					Expect(eventsOfType(st, sess.ID, TypeSessionInterrupted)).To(HaveLen(1))
				})
				It("records the reason shutdown", func() {
					Expect(payloadFieldText(eventsOfType(st, sess.ID, TypeSessionInterrupted)[0].PayloadJSON, "reason")).To(Equal(ReasonShutdown))
				})
				It("leaves the session active", func() { Expect(statusOf(st, sess.ID)).To(Equal("active")) })
				It("writes no session.cancelled", func() {
					Expect(eventsOfType(st, sess.ID, session.TypeSessionCancelled)).To(BeEmpty())
				})
				It("gives the slot back", func() { Expect(reg.InUse()).To(BeZero()) })
				It("releases the run lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
				It("makes Accept refuse a later command", func() {
					_, err := reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"})
					Expect(err).To(MatchError(ErrJobRegistryClosed))
				})
				It("needs no second session.interrupted on the next run", func() {
					next := newJobs(st, SessionExecLoopRequest{}, jobDone...)
					must(next.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"}))
					check(next.wait(jobBG))
					Expect(eventsOfType(st, sess.ID, TypeSessionInterrupted)).To(HaveLen(1))
				})
			})
		})
		Context("when Shutdown is waiting for the job", func() {
			BeforeEach(func() {
				shutdown := make(chan error, 1)
				go func() { shutdown <- reg.Shutdown(jobBG) }()
				<-cut // the registry is closing: the job's context was cut under its lock
				failure = reg.Cancel(jobBG, sess.ID, job.JobID)
				letGo()
				check(<-shutdown)
			})
			It("answers Cancel ErrJobRegistryClosed", func() { Expect(failure).To(MatchError(ErrJobRegistryClosed)) })
			It("still ends the job interrupted", func() {
				Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobInterrupted))
			})
			It("writes no session.cancelled for it", func() {
				Expect(eventsOfType(st, sess.ID, session.TypeSessionCancelled)).To(BeEmpty())
			})
		})
	})
	Context("with a run Shutdown cuts at its second request, after a tool call", func() {
		BeforeEach(func() {
			arrived := make(chan struct{}, 1)
			loop := SessionExecLoopRequest{Allow: []string{"echo"}}
			reg = jobs(st, JobRegistryConfig{Loop: loop}, func() provider.Streamer { return &toolThenHold{arrived: arrived} })
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			select {
			case <-arrived: // the run recorded its tool call and waits for its second request
			case <-time.After(10 * time.Second):
				panic("the run never asked for its second request")
			}
			check(reg.Shutdown(jobBG))
		})
		It("records session.interrupted after the partial output", func() {
			Expect(types(eventsOfType(st, sess.ID, tool.TypeToolResult, TypeSessionInterrupted))).To(
				Equal([]string{tool.TypeToolResult, TypeSessionInterrupted}))
		})
		It("leaves the session active", func() { Expect(statusOf(st, sess.ID)).To(Equal("active")) })
	})

	Describe("a job whose context a signal ended before its loop's first event", func() {
		// ended accepts c1 on a context already cancelled with cause, and waits for its runner. The budget makes
		// the loop's prologue stop at its first write, before any event.
		ended := func(cause error) Job {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			cancelBeforeRun(reg, cause)
			job := must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1", Budget: 1}))
			check(reg.wait(jobBG))
			return job
		}
		DescribeTable("ends the job",
			func(cause error, want JobState) {
				job := ended(cause)
				Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(want))
			},
			Entry("cancelled, for a cancel", &CancelCause{Reason: ReasonCancelled}, JobCancelled),
			Entry("interrupted, for a shutdown", ErrJobShutdown, JobInterrupted),
		)
		DescribeTable("and leaves its session",
			func(cause error, want string) {
				ended(cause)
				Expect(statusOf(st, sess.ID)).To(Equal(want))
			},
			Entry("cancelled, for a cancel", &CancelCause{Reason: ReasonCancelled}, "cancelled"),
			Entry("active, for a shutdown", ErrJobShutdown, "active"),
		)
		It("records the reason shutdown for a shutdown", func() {
			ended(ErrJobShutdown)
			Expect(payloadFieldText(eventsOfType(st, sess.ID, TypeSessionInterrupted)[0].PayloadJSON, "reason")).To(Equal(ReasonShutdown))
		})
		It("gives the slot back", func() { ended(ErrJobShutdown); Expect(reg.InUse()).To(BeZero()) })
		It("releases the run lease", func() {
			ended(ErrJobShutdown)
			Expect(leaseFree(st, sess.ID)).To(Succeed())
		})
	})

	Context("when a job's loop stops before its first event with an error", func() {
		var job Job
		BeforeEach(func() {
			// The default workdir cannot be created, as its parent is a file, so the run stops before any write.
			reg = newJobs(st, SessionExecLoopRequest{Allow: []string{"delegate"}, Agents: "project", ProjectRoot: GinkgoT().TempDir()}, jobDone...)
			check(os.WriteFile(SessionWorkdirRoot(reg.dbPath), nil, 0o600))
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			check(reg.wait(jobBG))
		})
		It("records the job interrupted", func() { Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobInterrupted)) })
		It("with the reason loop_failed", func() {
			Expect(payloadFieldText(eventsOfType(st, sess.ID, TypeSessionInterrupted)[0].PayloadJSON, "reason")).To(Equal(ReasonLoopFailed))
		})
		It("leaves its session active", func() { Expect(statusOf(st, sess.ID)).To(Equal("active")) })
		It("gives the slot back", func() { Expect(reg.InUse()).To(BeZero()) })
		It("releases the run lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
	})

	Context("given jobs no cancel on the session may name", func() {
		var (
			ended, foreign Job
			other          *JobRegistry
		)
		BeforeEach(func() {
			// The session's first job ended paused at its budget and a later one runs: only that one is live.
			reg = newJobs(st, SessionExecLoopRequest{Allow: []string{"echo"}}, jobAsk...)
			ended = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1", Budget: 1}))
			check(reg.wait(jobBG))
			reg.streamer = func(context.Context, *store.Session, JobCommand) (provider.Streamer, error) {
				return &heldStream{}, nil
			}
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"}))
			other = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{} })
			foreign = must(other.Accept(jobBG, jobSeed(st).ID, JobCommand{CommandID: "c1"}))
		})
		DescribeTable("Cancel answers job_not_found for",
			func(jobID func() string) {
				Expect(ErrorCode(reg.Cancel(jobBG, sess.ID, jobID()))).To(Equal(CodeJobNotFound))
			},
			Entry("a job of another session", func() string { return foreign.JobID }),
			Entry("an unknown job ID", func() string { return "nope" }),
			Entry("a job of this session that has ended", func() string { return ended.JobID }),
		)
		DescribeTable("and leaves the session as it was",
			func(jobID func() string) {
				before := stateOf(st, reg, sess.ID)
				_ = reg.Cancel(jobBG, sess.ID, jobID())
				Expect(stateOf(st, reg, sess.ID)).To(Equal(before))
			},
			Entry("a job of another session", func() string { return foreign.JobID }),
			Entry("an unknown job ID", func() string { return "nope" }),
			Entry("a job of this session that has ended", func() string { return ended.JobID }),
		)
		It("keeps the job of the other session running", func() {
			_ = reg.Cancel(jobBG, sess.ID, foreign.JobID)
			Expect(other.InUse()).To(Equal(1))
		})
		It("keeps the session's running job going after a cancel of its earlier one", func() {
			_ = reg.Cancel(jobBG, sess.ID, ended.JobID)
			Expect(reg.InUse()).To(Equal(1))
		})
	})
})

// asLeft is a session as a denied cancel must leave it: its status, the length of its log and the slots held.
type asLeft struct {
	status string
	events int
	inUse  int
}

func stateOf(st *store.Store, reg *JobRegistry, sessionID string) asLeft {
	return asLeft{statusOf(st, sessionID), len(must(st.Replay(jobBG, sessionID))), reg.InUse()}
}

// logTypes is a session's event types in log order.
func logTypes(st *store.Store, sessionID string) []string {
	var types []string
	for _, e := range must(st.Replay(jobBG, sessionID)) {
		types = append(types, e.Type)
	}
	return types
}

// userContents is the content of a session's user.message events, in log order.
func userContents(st *store.Store, sessionID string) []string {
	var found []string
	for _, e := range eventsOfType(st, sessionID, TypeUserMessage) {
		found = append(found, payloadFieldText(e.PayloadJSON, "content"))
	}
	return found
}

// followUp is the command c with a message.
func followUp(c, message string) JobCommand { return JobCommand{CommandID: c, Message: message} }

// scriptedStreams answers the first stream it is asked for with first and every later one with jobDone.
func scriptedStreams(first [][]provider.StreamEvent) func() provider.Streamer {
	asked := 0
	return func() provider.Streamer {
		asked++
		if asked == 1 {
			return &execLoopStreamer{turns: first}
		}
		return doneFact()
	}
}

var _ = Describe("JobRegistry.LiveJob (PLAN-RUN-001 R1h)", func() {
	var (
		st      *store.Store
		sess    *store.Session
		reg     *JobRegistry
		release chan struct{}
		letGo   func()
		entered chan struct{}
	)
	BeforeEach(func() {
		st = must(store.OpenMemory())
		DeferCleanup(func() { _ = st.Close() })
		sess = jobSeed(st)
		release, entered = make(chan struct{}), make(chan struct{}, 1)
		letGo = sync.OnceFunc(func() { close(release) })
		reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{in: entered, release: release} })
		DeferCleanup(letGo) // before the registry's Shutdown, so a held run still ends
	})
	It("reports no live job before a command is accepted", func() {
		_, ok := reg.LiveJob(sess.ID)
		Expect(ok).To(BeFalse())
	})
	Context("while a job runs", func() {
		var job Job
		BeforeEach(func() {
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"}))
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				panic("the job never reached its stream")
			}
		})
		It("reports the job's id", func() {
			id, _ := reg.LiveJob(sess.ID)
			Expect(id).To(Equal(job.JobID))
		})
		It("reports ok", func() {
			_, ok := reg.LiveJob(sess.ID)
			Expect(ok).To(BeTrue())
		})
		It("reports no live job for another session", func() {
			_, ok := reg.LiveJob("another")
			Expect(ok).To(BeFalse())
		})
		It("reports no live job once the job ended", func() {
			letGo()
			check(reg.wait(jobBG))
			_, ok := reg.LiveJob(sess.ID)
			Expect(ok).To(BeFalse())
		})
	})
})

var _ = Describe("JobRegistry follow-up (PLAN-RUN-001 R1d)", func() {
	var (
		st   *store.Store
		sess *store.Session
		reg  *JobRegistry
	)
	// settle runs reg's jobs to their end.
	settle := func() { check(reg.wait(jobBG)) }
	// finishFirst runs the seed session's first job to its end, on the registry already built.
	finishFirst := func() { must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c0"})); settle() }
	BeforeEach(func() {
		st = must(store.OpenMemory())
		DeferCleanup(func() { _ = st.Close() })
		sess = jobSeed(st)
	})

	Describe("on a completed root session", func() {
		var (
			shared *execLoopStreamer
			job    Job
		)
		BeforeEach(func() {
			shared = &execLoopStreamer{turns: [][]provider.StreamEvent{jobDone[0], jobDone[0]}}
			reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return shared })
			finishFirst()
			job = must(reg.Accept(jobBG, sess.ID, followUp("c1", "and then?")))
			settle()
		})
		It("appends one user.message with the text", func() { Expect(userContents(st, sess.ID)).To(Equal([]string{"and then?"})) })
		It("marks the message as a follow-up", func() {
			Expect(eventsOfType(st, sess.ID, TypeUserMessage)[0].PayloadJSON).To(MatchJSON(`{"content":"and then?","follow_up":true}`))
		})
		It("records the user.message after job.accepted, as the turn's first events", func() {
			Expect(logTypes(st, sess.ID)[len(logTypes(st, sess.ID))-5:]).To(Equal([]string{
				TypeJobAccepted, TypeUserMessage, TypeAssistantDelta, TypeAssistantMessage, TypeTurnEnd}))
		})
		It("ends the turn completed again", func() { Expect(statusOf(st, sess.ID)).To(Equal("completed")) })
		It("ends the job completed", func() { Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCompleted)) })
		It("sends the follow-up to the provider after the earlier answer", func() {
			Expect(shared.reqs[1].Messages[len(shared.reqs[1].Messages)-1]).To(Equal(provider.Message{Role: "user", Content: "and then?"}))
		})
		It("gives back the slot", func() { Expect(reg.InUse()).To(BeZero()) })
		It("gives back the run lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("answers a duplicate command with the same job", func() {
			Expect(must(reg.Accept(jobBG, sess.ID, followUp("c1", "and then?"))).JobID).To(Equal(job.JobID))
		})
		It("appends one user.message for a duplicate command", func() {
			must(reg.Accept(jobBG, sess.ID, followUp("c1", "and then?")))
			settle()
			Expect(userContents(st, sess.ID)).To(HaveLen(1))
		})
		It("runs no second turn for a retry after the ack", func() {
			must(reg.Accept(jobBG, sess.ID, followUp("c1", "and then?")))
			settle()
			Expect(shared.reqs).To(HaveLen(2))
		})
		It("refuses the same command_id with a changed message", func() {
			_, err := reg.Accept(jobBG, sess.ID, followUp("c1", "something else"))
			Expect(err).To(MatchError(ErrCommandConflict))
		})
		It("leaves one user.message after a refused changed message", func() {
			_, _ = reg.Accept(jobBG, sess.ID, followUp("c1", "something else"))
			Expect(userContents(st, sess.ID)).To(Equal([]string{"and then?"}))
		})
		It("gives a reader that saw the completed frame the new turn's events once", func() {
			var after []string
			cursor := int64(0)
			for _, e := range must(st.Replay(jobBG, sess.ID)) {
				if e.Type == TypeUserMessage {
					break
				}
				cursor = e.Seq
			}
			for _, e := range must(st.Replay(jobBG, sess.ID)) {
				if e.Seq > cursor && e.Type == TypeTurnEnd {
					after = append(after, e.Type)
				}
			}
			Expect(after).To(HaveLen(1))
		})
	})

	It("holds the session active while the follow-up turn runs", func() {
		reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{} })
		check(st.UpdateSessionStatus(jobBG, sess.ID, "completed"))
		must(reg.Accept(jobBG, sess.ID, followUp("c1", "again")))
		Expect(statusOf(st, sess.ID)).To(Equal("active"))
	})
	It("takes the slot for a follow-up that is running", func() {
		reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{} })
		check(st.UpdateSessionStatus(jobBG, sess.ID, "completed"))
		must(reg.Accept(jobBG, sess.ID, followUp("c1", "again")))
		Expect(reg.InUse()).To(Equal(1))
	})
	It("keeps the run lease for a follow-up that is running", func() {
		reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{} })
		check(st.UpdateSessionStatus(jobBG, sess.ID, "completed"))
		must(reg.Accept(jobBG, sess.ID, followUp("c1", "again")))
		Expect(leaseFree(st, sess.ID)).To(MatchError(store.ErrSessionBusy))
	})

	DescribeTable("replays a follow-up equal to the first task as a message",
		func(status string) {
			shared := &execLoopStreamer{turns: [][]provider.StreamEvent{jobDone[0], jobDone[0]}}
			reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return shared })
			if status == "completed" {
				finishFirst()
			}
			must(reg.Accept(jobBG, sess.ID, followUp("c1", "do the thing")))
			settle()
			last := shared.reqs[len(shared.reqs)-1].Messages
			Expect(last[len(last)-1]).To(Equal(provider.Message{Role: "user", Content: "do the thing"}))
		},
		Entry("on the completed branch", "completed"),
		Entry("on the active branch", "active"),
	)
	DescribeTable("records the follow-up marker and one message",
		func(status string) {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			if status == "completed" {
				finishFirst()
			}
			must(reg.Accept(jobBG, sess.ID, followUp("c1", "do the thing")))
			settle()
			Expect(eventsOfType(st, sess.ID, TypeUserMessage)[0].PayloadJSON).To(MatchJSON(`{"content":"do the thing","follow_up":true}`))
		},
		Entry("on the completed branch", "completed"),
		Entry("on the active branch", "active"),
	)
	It("yields one user.message for a follow-up on an active session", func() {
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		must(reg.Accept(jobBG, sess.ID, followUp("c1", "now this")))
		settle()
		Expect(userContents(st, sess.ID)).To(Equal([]string{"now this"}))
	})
	It("ends an active session's follow-up turn completed", func() {
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		must(reg.Accept(jobBG, sess.ID, followUp("c1", "now this")))
		settle()
		Expect(statusOf(st, sess.ID)).To(Equal("completed"))
	})

	Context("on a paused root session", func() {
		BeforeEach(func() {
			reg = jobs(st, JobRegistryConfig{Loop: SessionExecLoopRequest{Allow: []string{"echo"}}}, scriptedStreams(jobAsk))
			must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c0", Budget: 1}))
			settle()
			must(reg.Accept(jobBG, sess.ID, followUp("c1", "carry on")))
			settle()
		})
		It("resumes first, so session.resumed precedes the user.message", func() {
			types := logTypes(st, sess.ID)
			Expect(slices.Index(types, "session.resumed")).To(BeNumerically("<", slices.Index(types, TypeUserMessage)))
		})
		It("records job.accepted between the resume and the user.message", func() {
			types := logTypes(st, sess.ID)
			Expect(types[slices.Index(types, "session.resumed")+1 : slices.Index(types, TypeUserMessage)]).To(Equal([]string{TypeJobAccepted}))
		})
		It("appends one user.message", func() { Expect(userContents(st, sess.ID)).To(Equal([]string{"carry on"})) })
		It("runs the turn to completed", func() { Expect(statusOf(st, sess.ID)).To(Equal("completed")) })
	})

	It("gives the follow-up turn a fresh budget", func() {
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		finishFirst()
		job := must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1", Message: "again", Budget: 1}))
		settle()
		Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCompleted))
	})

	// refusing is a follow-up on the session target names, refused with session_terminal.
	refusing := func(name string, target func() string) {
		Context(name, func() {
			var (
				err    error
				before int
			)
			BeforeEach(func() {
				id := target()
				before = len(logTypes(st, id))
				reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
				_, err = reg.Accept(jobBG, id, followUp("c1", "hello"))
				sess = must(st.GetSession(jobBG, id))
			})
			It("is refused with session_terminal", func() { Expect(ErrorCode(err)).To(Equal(CodeSessionTerminal)) })
			It("holds no slot", func() { Expect(reg.InUse()).To(BeZero()) })
			It("holds no lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
			It("appends no event", func() { Expect(logTypes(st, sess.ID)).To(HaveLen(before)) })
		})
	}
	refusing("a cancelled session", func() string {
		check(st.UpdateSessionStatus(jobBG, sess.ID, "cancelled"))
		return sess.ID
	})
	refusing("a failed session", func() string {
		check(st.UpdateSessionStatus(jobBG, sess.ID, "failed"))
		return sess.ID
	})
	refusing("a child session", func() string {
		return must(st.CreateChildSession(jobBG, must(session.NewID()), sess.ID, "scripted", "scripted-model", "harness", "sha")).ID
	})

	It("leaves a plain command on a completed session refused as before", func() {
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		finishFirst()
		_, err := reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c1"})
		Expect(ErrorCode(err)).To(Equal(CodeSessionTerminal))
	})
	It("refuses a follow-up on an unknown session with session_not_found", func() {
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		_, err := reg.Accept(jobBG, "nope", followUp("c1", "hello"))
		Expect(ErrorCode(err)).To(Equal(CodeSessionMissing))
	})
	It("refuses a message over the bound as usage", func() {
		reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
		_, err := reg.Accept(jobBG, sess.ID, followUp("c1", strings.Repeat("m", MaxJobMessageChars+1)))
		Expect(ErrorCode(err)).To(Equal(CodeUsage))
	})

	Context("when a run holds the lease of a completed session", func() {
		var err error
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			finishFirst()
			acquireTestLease(st, "exec:"+sess.ID, "cli")
			_, err = reg.Accept(jobBG, sess.ID, followUp("c1", "hello"))
		})
		It("answers session_busy", func() { Expect(ErrorCode(err)).To(Equal(CodeSessionBusy)) })
		It("appends no user.message", func() { Expect(userContents(st, sess.ID)).To(BeEmpty()) })
		It("leaves the session completed", func() { Expect(statusOf(st, sess.ID)).To(Equal("completed")) })
		It("holds no slot", func() { Expect(reg.InUse()).To(BeZero()) })
	})

	Context("when the cap is reached", func() {
		var (
			other *store.Session
			err   error
		)
		BeforeEach(func() {
			reg = jobs(st, JobRegistryConfig{MaxConcurrent: 1}, scriptedStreams(jobDone))
			finishFirst()
			other = jobSeed(st)
			reg.streamer = func(context.Context, *store.Session, JobCommand) (provider.Streamer, error) {
				return &heldStream{}, nil
			}
			must(reg.Accept(jobBG, other.ID, JobCommand{CommandID: "o1"}))
			_, err = reg.Accept(jobBG, sess.ID, followUp("c1", "hello"))
		})
		It("answers job_cap_reached", func() { Expect(err).To(MatchError(ErrJobCapReached)) })
		It("leaves the session completed", func() { Expect(statusOf(st, sess.ID)).To(Equal("completed")) })
		It("appends no user.message", func() { Expect(userContents(st, sess.ID)).To(BeEmpty()) })
		It("releases the lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
	})

	Context("when the registry is closing", func() {
		var err error
		BeforeEach(func() {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			finishFirst()
			check(reg.Shutdown(jobBG))
			_, err = reg.Accept(jobBG, sess.ID, followUp("c1", "hello"))
		})
		It("refuses the follow-up", func() { Expect(err).To(MatchError(ErrJobRegistryClosed)) })
		It("leaves the session completed", func() { Expect(statusOf(st, sess.ID)).To(Equal("completed")) })
		It("appends no user.message", func() { Expect(userContents(st, sess.ID)).To(BeEmpty()) })
	})

	Context("when the reopen finds the session no longer completed", func() {
		var (
			tap *tapAppender
			err error
		)
		BeforeEach(func() {
			tap = &tapAppender{st: st, reopenErr: store.ErrNotCompleted}
			reg = jobs(st, JobRegistryConfig{Appender: tap}, doneFact)
			finishFirst()
			_, err = reg.Accept(jobBG, sess.ID, followUp("c1", "hello"))
		})
		It("answers session_terminal", func() { Expect(ErrorCode(err)).To(Equal(CodeSessionTerminal)) })
		It("appends no user.message", func() { Expect(userContents(st, sess.ID)).To(BeEmpty()) })
		It("leaves the status unchanged", func() { Expect(statusOf(st, sess.ID)).To(Equal("completed")) })
		It("leaves the job accepted, for the next command's reconcile", func() {
			Expect(must(SessionJobLog(st).Jobs(jobBG, sess.ID))[1].State).To(Equal(JobAccepted))
		})
		It("gives back the slot", func() { Expect(reg.InUse()).To(BeZero()) })
		It("gives back the lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
		It("has the next new command record the job interrupted", func() {
			tap.reopenErr = nil
			must(reg.Accept(jobBG, sess.ID, followUp("c2", "second")))
			settle := reg.wait
			check(settle(jobBG))
			Expect(must(SessionJobLog(st).Jobs(jobBG, sess.ID))[1].State).To(Equal(JobInterrupted))
		})
	})

	// failingAppend is a follow-up whose user.message write fails, on a session that is completed or active.
	failingAppend := func(name string, completed bool) {
		Context(name, func() {
			var err error
			BeforeEach(func() {
				reg = jobs(st, JobRegistryConfig{Appender: &tapAppender{st: st, fail: TypeUserMessage}}, doneFact)
				if completed {
					finishFirst()
				}
				_, err = reg.Accept(jobBG, sess.ID, followUp("c1", "hello"))
			})
			It("answers the write's error", func() { Expect(err).To(MatchError(ContainSubstring("append failed"))) })
			It("leaves the status as it was", func() {
				Expect(statusOf(st, sess.ID)).To(Equal(map[bool]string{true: "completed", false: "active"}[completed]))
			})
			It("holds no slot", func() { Expect(reg.InUse()).To(BeZero()) })
			It("holds no lease", func() { Expect(leaseFree(st, sess.ID)).To(Succeed()) })
			It("appends no user.message", func() { Expect(userContents(st, sess.ID)).To(BeEmpty()) })
			It("leaves the job open for the next command's reconcile", func() {
				Expect(must(SessionJobLog(st).Jobs(jobBG, sess.ID))).To(HaveLen(map[bool]int{true: 2, false: 1}[completed]))
			})
		})
	}
	failingAppend("when the reopen write fails on a completed session", true)
	failingAppend("when the append fails on an active session", false)

	Context("with a follow-up held at its stream", func() {
		var job Job
		BeforeEach(func() {
			reg = jobs(st, JobRegistryConfig{}, func() provider.Streamer { return &heldStream{} })
			check(st.UpdateSessionStatus(jobBG, sess.ID, "completed"))
			job = must(reg.Accept(jobBG, sess.ID, followUp("c1", "hello")))
		})
		It("ends cancelled when cancelled", func() {
			check(reg.Cancel(jobBG, sess.ID, job.JobID))
			Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCancelled))
		})
		It("cancels the session when cancelled", func() {
			check(reg.Cancel(jobBG, sess.ID, job.JobID))
			Expect(statusOf(st, sess.ID)).To(Equal("cancelled"))
		})
		It("records one user.message when cancelled", func() {
			check(reg.Cancel(jobBG, sess.ID, job.JobID))
			Expect(userContents(st, sess.ID)).To(HaveLen(1))
		})
		It("leaves no runner after a cancel", func() {
			check(reg.Cancel(jobBG, sess.ID, job.JobID))
			Eventually(runnerStacks).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				ShouldNot(ContainSubstring("(*JobRegistry).run("))
		})
		It("ends interrupted at shutdown", func() {
			check(reg.Shutdown(jobBG))
			Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobInterrupted))
		})
		It("leaves the session active at shutdown", func() {
			check(reg.Shutdown(jobBG))
			Expect(statusOf(st, sess.ID)).To(Equal("active"))
		})
		It("records one user.message at shutdown", func() {
			check(reg.Shutdown(jobBG))
			Expect(userContents(st, sess.ID)).To(HaveLen(1))
		})
		It("leaves no runner after a shutdown", func() {
			check(reg.Shutdown(jobBG))
			Eventually(runnerStacks).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				ShouldNot(ContainSubstring("(*JobRegistry).run("))
		})
	})

	Describe("a crash in the middle of a follow-up", func() {
		var job Job
		reconciled := func() {
			reg = newJobs(st, SessionExecLoopRequest{}, jobDone...)
			job = must(reg.Accept(jobBG, sess.ID, JobCommand{CommandID: "c2"}))
			settle()
		}
		It("is recorded by the next run on a completed session's reopen", func() {
			appendLog(st, sess.ID, logged{session.ActorEngine, TypeTurnEnd, endLog})
			check(st.UpdateSessionStatus(jobBG, sess.ID, "completed"))
			leftAccepted(st, sess.ID)
			w := must(st.NewEventWriter(jobBG, sess.ID))
			must(w.ReopenWith(jobBG, session.ActorUser, TypeUserMessage, map[string]any{"content": "x", "follow_up": true}))
			check(w.Close())
			reconciled()
			Expect(eventsOfType(st, sess.ID, TypeSessionInterrupted)).To(HaveLen(1))
		})
		It("is recorded by the next run on an active session", func() {
			appendLog(st, sess.ID, logged{session.ActorEngine, TypeTurnEnd, endLog}, acceptedLog,
				logged{session.ActorUser, TypeUserMessage, `{"content":"x","follow_up":true}`})
			reconciled()
			Expect(eventsOfType(st, sess.ID, TypeSessionInterrupted)).To(HaveLen(1))
		})
		It("records the open job of a paused follow-up interrupted at the next new command", func() {
			appendLog(st, sess.ID, logged{session.ActorEngine, "session.paused", `{}`},
				logged{session.ActorEngine, "session.resumed", `{}`}, acceptedLog,
				logged{session.ActorUser, TypeUserMessage, `{"content":"x","follow_up":true}`})
			reconciled()
			Expect(must(SessionJobLog(st).Jobs(jobBG, sess.ID))[0].State).To(Equal(JobInterrupted))
		})
		It("lets the next command's own job complete", func() {
			appendLog(st, sess.ID, logged{session.ActorEngine, TypeTurnEnd, endLog}, acceptedLog,
				logged{session.ActorUser, TypeUserMessage, `{"content":"x","follow_up":true}`})
			reconciled()
			Expect(jobOf(st, sess.ID, job.JobID).State).To(Equal(JobCompleted))
		})
	})
})

// runnerStacks is every goroutine's stack now, to find a job runner that outlived its job.
func runnerStacks() string {
	buf := make([]byte, 1<<20)
	return string(buf[:runtime.Stack(buf, true)])
}
