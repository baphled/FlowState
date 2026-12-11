package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
)

// ErrJobRegistryClosed reports an Accept, or a Cancel of a live job, on a registry that is shutting down or was
// shut down: nothing was appended for the command, and the job is left to the shutdown. ErrorCode has no arm for
// it; the transport gives a shutdown its own answer.
var ErrJobRegistryClosed = errors.New("job registry is closed")

// ErrJobShutdown is the cancellation cause Shutdown gives every live job's context, and the error the loop run
// of such a job returns: the one cause a loop run answers with session.interrupted instead of session.cancelled
// (PLAN-RUN-001 D6 b2). A synchronous run cancelled with the reason `shutdown` keeps cancelling its session, as
// before: only this cause, never that text, makes the difference.
var ErrJobShutdown = errors.New("job shutdown")

const (
	// ReasonShutdown is the session.interrupted reason of a job the registry's shutdown cut short, before or
	// after its loop's first event. The session stays active.
	ReasonShutdown = "shutdown"
	// ReasonLoopFailed is the session.interrupted reason of a job whose loop returned an error before it recorded
	// an end while the registry still held its lease: not process_lost, as no process was lost, and not shutdown.
	ReasonLoopFailed = "loop_failed"
)

// NewJobRegistry builds a registry over cfg. The store's own log reader and appender stand in for a nil one,
// and MaxConcurrentJobs for a cap that is not positive.
func NewJobRegistry(cfg JobRegistryConfig) *JobRegistry {
	limit := cfg.MaxConcurrent
	if limit <= 0 {
		limit = MaxConcurrentJobs
	}
	log, appender := cfg.Log, cfg.Appender
	if log == nil {
		log = &storeJobLog{st: cfg.Store}
	}
	if appender == nil {
		appender = storeJobAppender{st: cfg.Store}
	}
	root, cancel := context.WithCancelCause(context.Background())
	spawn := func() (context.Context, context.CancelCauseFunc) { return context.WithCancelCause(root) }
	return &JobRegistry{st: cfg.Store, dbPath: cfg.DBPath, loop: cfg.Loop, streamer: cfg.Streamer, swarm: cfg.Swarm, log: log,
		appender: appender, limit: limit, cancel: cancel, spawn: spawn, gate: make(chan struct{}, 1),
		live: make(map[string]*liveJob)}
}

// Accept starts cmd on sessionID as a durable job and returns its record, or the prior job of a repeat. The
// order is fixed (PLAN-RUN-001 R1b, D2, D4 and D7). An invalid command and a registry that cannot run a job are
// refused first; then the command check, appending nothing: the same command_id with
// the same digest repeats the prior job, a different digest is ErrCommandConflict. Then the session is loaded
// (unknown or terminal ones refused) and its streamer resolved; then the ADR-011 run lease is taken (a refusal
// is *SessionJobBusy) and the command check is re-read under it, as only its holder appends; then crash
// recovery runs and a job a lost process left accepted is recorded interrupted; then a cap slot is taken
// (ErrJobCapReached), a paused session is resumed and job.accepted is appended, making it durable, and the job starts.
//
// A command with a message is a conversational follow-up (PLAN-RUN-001 R1d, ADR-002 amendment): the same order,
// on an active, paused or completed root session, and after job.accepted exactly one user.message is recorded
// (a completed session is reopened by the same write) before the job runs one turn.
//
// A command with a swarm is a swarm job (PLAN-RUN-001 R1i): the same order, on an active root session only (a
// child, a paused or a terminal parent is ErrTerminal), no streamer, and its manifest file is checked
// (CheckSwarmFile) before the gate and the lease, so a bad one appends nothing. The job runs the swarm runner
// instead of the loop and ends with one swarm.job.* event; the parent session stays active.
//
// Every refusal releases what it took, so a retry finds the lease and the slot free. The job runs on a context
// of the registry, never of ctx, which only bounds this call.
func (r *JobRegistry) Accept(ctx context.Context, sessionID string, cmd JobCommand) (Job, error) {
	if err := cmd.Validate(); err != nil {
		return Job{}, err
	}
	if err := r.loopRefusal(); err != nil {
		return Job{}, err
	}
	if cmd.Swarm != nil {
		if r.swarm == nil {
			return Job{}, fmt.Errorf("%w: no swarm runner is configured", ErrExecLoopConfig)
		}
		if err := CheckSwarmFile(cmd.Swarm.Path); err != nil {
			return Job{}, err
		}
	}
	return r.acceptNew(ctx, sessionID, cmd)
}

// loopRefusal is the typed error of a registry that cannot run a job: one built without a store or a streamer
// resolver, or whose loop request cannot run. It repeats checkExecLoopRequest and loadRunHooks, so no job is
// accepted only to stop before its first event, and there is no fallback to the text turn.
func (r *JobRegistry) loopRefusal() error {
	if r.st == nil || r.streamer == nil {
		return fmt.Errorf("%w: a store and a streamer resolver are required", ErrExecLoopConfig)
	}
	if _, _, _, err := checkExecLoopRequest(r.loop); err != nil {
		return err
	}
	_, _, err := loadRunHooks(r.loop.Hooks, r.loop.HooksScope, HooksProjectRoot(r.loop))
	return err
}

// acceptNew takes a new command through the gate, which lets one acceptance at a time append: the first read
// inside sees every job accepted before it, so concurrent duplicates of one command all get the first's job.
func (r *JobRegistry) acceptNew(ctx context.Context, sessionID string, cmd JobCommand) (Job, error) {
	select {
	case r.gate <- struct{}{}:
	case <-ctx.Done():
		return Job{}, ctx.Err()
	}
	defer func() { <-r.gate }()
	return r.acceptSerialised(ctx, sessionID, cmd)
}

// acceptSerialised is one acceptance under the gate: the command check, the session, its streamer, then the
// lease. From the lease on acceptUnderLease owns it and releases it on every failure.
func (r *JobRegistry) acceptSerialised(ctx context.Context, sessionID string, cmd JobCommand) (Job, error) {
	prior, repeat, err := ResolveJobCommand(ctx, sessionID, cmd, r.log)
	if err != nil || repeat {
		return prior, err
	}
	load, reload := r.loadRunnable, (func(context.Context, string) (*store.Session, error))(nil)
	switch {
	case cmd.Swarm != nil:
		load, reload = r.loadSwarmParent, r.loadSwarmParent
	case cmd.Message != "":
		load, reload = r.loadFollowUpSession, r.loadFollowUpSession
	}
	sess, err := load(ctx, sessionID)
	if err != nil {
		return Job{}, err
	}
	var streamer provider.Streamer // a swarm job streams nothing
	if cmd.Swarm == nil {
		if streamer, err = r.streamer(ctx, sess, cmd); err != nil || streamer == nil {
			if err == nil {
				err = fmt.Errorf("%w: no streamer for session %s", ErrExecLoopConfig, sessionID)
			}
			return Job{}, err
		}
	}
	lease, sess, err := r.acquireLease(ctx, sess, reload)
	if err != nil {
		return Job{}, leaseRefused(err)
	}
	job, started, err := r.acceptUnderLease(ctx, lease, sess, streamer, cmd)
	if err != nil || !started {
		_ = lease.Release(context.WithoutCancel(ctx))
	}
	return job, err
}

// acceptUnderLease accepts a command under the held run lease and reports whether it started a job: only then
// does the job's runner keep the lease. The cap slot is taken first, so a refused command leaves a paused
// session paused; then it is resumed, as `session run` resumes it; a failed resume or append releases the slot.
func (r *JobRegistry) acceptUnderLease(ctx context.Context, lease *store.RunLease, sess *store.Session,
	streamer provider.Streamer, cmd JobCommand) (Job, bool, error) {
	if prior, repeat, err := ResolveJobCommand(ctx, sess.ID, cmd, r.log); err != nil || repeat {
		return prior, false, err
	}
	if err := RecoverCrashedSession(ctx, r.st, sess.ID); err != nil {
		return Job{}, false, err
	}
	if err := r.interruptOpenJob(ctx, sess.ID, ReasonProcessLost); err != nil {
		return Job{}, false, err
	}
	if err := r.takeSlot(); err != nil {
		return Job{}, false, err
	}
	completed := sess.Status == "completed"
	if sess.Status == "paused" {
		if err := ResumePausedSession(ctx, r.st, sess); err != nil {
			r.releaseSlot()
			return Job{}, false, err
		}
	}
	job, err := r.appendAccepted(ctx, sess.ID, cmd)
	if err == nil && cmd.Message != "" {
		err = r.appendFollowUp(ctx, sess, cmd.Message, completed)
	}
	if err != nil {
		r.releaseSlot()
		return Job{}, false, err
	}
	r.launch(ctx, job, lease, sess, streamer, cmd)
	return job, true, nil
}

// loadRunnable is the session a job can run on: loaded by ID and refused with ErrTerminal unless active or
// paused, as `session run` loads it, before any lease is taken.
func (r *JobRegistry) loadRunnable(ctx context.Context, sessionID string) (*store.Session, error) {
	sess, err := r.st.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Status != "active" && sess.Status != "paused" {
		return nil, fmt.Errorf("%w: session %s is %s", ErrTerminal, sessionID, sess.Status)
	}
	return sess, nil
}

// loadFollowUpSession is the session a follow-up can run on: loaded by ID and refused with ErrTerminal unless it
// is an active, paused or completed root, before any lease is taken. A cancelled or failed session and any
// session with a parent (a child) are refused; the check is repeated under the lease.
func (r *JobRegistry) loadFollowUpSession(ctx context.Context, sessionID string) (*store.Session, error) {
	sess, err := r.st.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	switch {
	case sess.ParentID != "":
		return nil, fmt.Errorf("%w: session %s is a child session", ErrTerminal, sessionID)
	case sess.Status != "active" && sess.Status != "paused" && sess.Status != "completed":
		return nil, fmt.Errorf("%w: session %s is %s", ErrTerminal, sessionID, sess.Status)
	}
	return sess, nil
}

// loadSwarmParent is the session a swarm job can run on: loaded by ID and refused with ErrTerminal unless it is
// an active root, before any lease is taken; the check is repeated under the lease. A swarm creates children, so
// a child, a paused session and a terminal one are refused.
func (r *JobRegistry) loadSwarmParent(ctx context.Context, sessionID string) (*store.Session, error) {
	sess, err := r.st.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	switch {
	case sess.ParentID != "":
		return nil, fmt.Errorf("%w: session %s is a child session", ErrTerminal, sessionID)
	case sess.Status != "active":
		return nil, fmt.Errorf("%w: session %s is %s", ErrTerminal, sessionID, sess.Status)
	}
	return sess, nil
}

// acquireLease takes the session's run lease. A follow-up or a swarm job takes it here, not through
// AcquireSessionRunLease, which refuses a completed session under the lease: it re-reads the session under the
// lease with reload, its own status rule; a nil reload is the plain run's. A refused lease is *SessionJobBusy,
// and none is held after any error.
func (r *JobRegistry) acquireLease(ctx context.Context, sess *store.Session,
	reload func(context.Context, string) (*store.Session, error)) (*store.RunLease, *store.Session, error) {
	if reload == nil {
		return AcquireSessionRunLease(ctx, r.st, sess)
	}
	owner, err := session.NewID()
	if err != nil {
		return nil, nil, fmt.Errorf("run lease owner: %w", err)
	}
	lease, err := r.st.AcquireRunLease(ctx, "exec:"+sess.ID, "run:"+owner)
	if err != nil {
		return nil, nil, leaseRefused(fmt.Errorf("run lease: %w", err))
	}
	fresh, err := reload(ctx, sess.ID)
	if err != nil {
		_ = lease.Release(context.WithoutCancel(ctx))
		return nil, nil, err
	}
	return lease, fresh, nil
}

// appendFollowUp records the follow-up's one user.message, after job.accepted and any resume. The payload carries
// follow_up (D9), so history replay keeps a message equal to the first task. A completed session is reopened by
// the same write (R1e): a session that is no longer completed (a race) is ErrTerminal, nothing is appended and
// the job stays open for the next command's reconcile.
func (r *JobRegistry) appendFollowUp(ctx context.Context, sess *store.Session, message string, completed bool) error {
	payload := map[string]any{"content": message, "follow_up": true}
	if !completed {
		if _, err := r.appender.Append(ctx, sess.ID, session.ActorUser, TypeUserMessage, payload); err != nil {
			return fmt.Errorf("record follow-up message: %w", err)
		}
		return nil
	}
	if _, err := r.appender.Reopen(ctx, sess.ID, session.ActorUser, TypeUserMessage, payload); err != nil {
		if errors.Is(err, store.ErrNotCompleted) {
			return fmt.Errorf("%w: session %s is not completed: %w", ErrTerminal, sess.ID, err)
		}
		return fmt.Errorf("reopen session %s: %w", sess.ID, err)
	}
	sess.Status = "active"
	return nil
}

// leaseRefused is the durable routes' fixed session_busy for a refused run lease; any other lease error is
// returned as it is.
func leaseRefused(err error) error {
	if errors.Is(err, store.ErrSessionBusy) {
		return &SessionJobBusy{Holder: err}
	}
	return err
}

// takeSlot takes one cap slot under the registry lock and refuses without taking one: ErrJobRegistryClosed
// when the registry is shutting down, since no job may start after that, and ErrJobCapReached at the cap.
func (r *JobRegistry) takeSlot() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.closing:
		return ErrJobRegistryClosed
	case r.inUse >= r.limit:
		return ErrJobCapReached
	}
	r.inUse++
	return nil
}

// appendAccepted appends the job.accepted event that makes a command durable, under a server-generated job
// ID, and returns the job it records.
func (r *JobRegistry) appendAccepted(ctx context.Context, sessionID string, cmd JobCommand) (Job, error) {
	jobID, err := session.NewID()
	if err != nil {
		return Job{}, fmt.Errorf("job id: %w", err)
	}
	digest, err := cmd.Digest()
	if err != nil {
		return Job{}, err
	}
	payload := JobAcceptedPayload{JobID: jobID, CommandID: cmd.CommandID, PayloadDigest: digest}
	seq, err := r.appender.Append(ctx, sessionID, session.ActorUser, TypeJobAccepted, payload)
	if err != nil {
		return Job{}, fmt.Errorf("record job.accepted: %w", err)
	}
	return Job{JobID: jobID, SessionID: sessionID, CommandID: cmd.CommandID, PayloadDigest: digest,
		State: JobAccepted, Cursor: seq}, nil
}

// launch hands an accepted job to its runner. When the registry began shutting down since the slot was taken no
// runner starts: the acceptance is already durable, so the job is recorded interrupted at once, its slot and
// lease are released, and the command is still answered with that job.
func (r *JobRegistry) launch(ctx context.Context, job Job, lease *store.RunLease, sess *store.Session,
	streamer provider.Streamer, cmd JobCommand) {
	jctx, cancel := r.spawn()
	live := &liveJob{job: job, cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	closing := r.closing
	if !closing {
		r.live[sess.ID] = live
	}
	r.mu.Unlock()
	if closing {
		cancel(nil)
		cctx := context.WithoutCancel(ctx)
		_ = r.interruptOpenJob(cctx, sess.ID, ReasonShutdown)
		_ = lease.Release(cctx)
		r.releaseSlot()
		return
	}
	go r.run(jctx, live, lease, sess, streamer, cmd)
}

// run is one job's runner. It holds the run lease for the job's whole lifetime and drives RunSessionExecLoop only
// (decision 6). Its return ends the job's hold on the lease and then on the slot, whatever ended the run, a
// budget or hook pause included; before either, settle records a signal or an error that ended the run before
// it recorded its end. done is closed last, so a waiter on it finds the session and the slot free. No caller is
// left to take settle's error: a record that fails leaves the job accepted until the next command on its
// session reconciles it (decision 2, option B).
func (r *JobRegistry) run(ctx context.Context, live *liveJob, lease *store.RunLease, sess *store.Session,
	streamer provider.Streamer, cmd JobCommand) {
	cctx := context.WithoutCancel(ctx)
	defer live.cancel(nil) // last: the child leaves the root's once the job is recorded and given back
	defer close(live.done)
	defer r.retire(sess.ID, live)
	defer func() { _ = lease.Release(cctx) }()
	if cmd.Swarm != nil {
		res, err := r.swarm(ctx, r.st, sess, cmd.Swarm.Path, cmd.Swarm.Budget)
		_ = r.settleSwarm(cctx, lease, sess.ID, live.job.JobID, ctx, res, err)
		return
	}
	_, err := RunSessionExecLoop(ctx, r.st, r.dbPath, sess, streamer, r.loopRequest(cmd, lease))
	if err != nil {
		_ = r.settle(cctx, lease, sess.ID, context.Cause(ctx))
	}
}

// loopRequest is one job's loop request: the registry's serve configuration under the lease it holds and the
// limits of its command.
func (r *JobRegistry) loopRequest(cmd JobCommand, lease ExecLease) SessionExecLoopRequest {
	req := r.loop
	req.Lease, req.Budget, req.MaxTokens, req.MaxTurns = lease, cmd.Budget, cmd.MaxTokens, cmd.MaxTurns
	return req
}

// settle records the end of a job whose loop returned an error without one, so the job still reads accepted
// (decision 11). Only the holder of the lease may append: a lease another owner has taken since leaves the job
// to the next command's reconcile, as a lost run. The log is read first, as a job that ended needs nothing. A
// shutdown is session.interrupted with reason shutdown (D6 b2), a cancel is the session's own cancellation, and
// any other error is session.interrupted with reason loop_failed.
func (r *JobRegistry) settle(ctx context.Context, lease ExecLease, sessionID string, cause error) error {
	jobs, err := r.log.Jobs(ctx, sessionID)
	if err != nil || !openJob(jobs) {
		return err
	}
	if err := lease.Fence(ctx); err != nil {
		return fmt.Errorf("job on session %s: its lease is no longer held: %w", sessionID, err)
	}
	switch {
	case errors.Is(cause, ErrJobShutdown):
		return r.interruptOpenJob(ctx, sessionID, ReasonShutdown)
	case cause != nil:
		_, err := CancelSession(ctx, r.st, sessionID)
		return err
	default:
		return r.interruptOpenJob(ctx, sessionID, ReasonLoopFailed)
	}
}

// settleSwarm records the end of a swarm job with exactly one event, and none when the job's end is already
// recorded or the lease is no longer held (the next command's reconcile then records it lost). The runner's
// answer decides: no error is completed accepted, ErrSwarmNotAccepted is completed not accepted, a runner that
// stopped on a cancelled ctx is interrupted by a shutdown (D6 b2) and cancelled otherwise, and any other error is
// failed. The parent session is never touched: only an explicit session cancel ends it. jctx is the job's context,
// whose cause tells a shutdown from a cancel; ctx must be detached from it.
func (r *JobRegistry) settleSwarm(ctx context.Context, lease ExecLease, sessionID, jobID string, jctx context.Context,
	res SwarmExecResult, runErr error) error {
	jobs, err := r.log.Jobs(ctx, sessionID)
	if err != nil || !openJob(jobs) {
		return err
	}
	if err := lease.Fence(ctx); err != nil {
		return fmt.Errorf("swarm job on session %s: its lease is no longer held: %w", sessionID, err)
	}
	childIDs := make([]string, len(res.Children))
	for i, c := range res.Children {
		childIDs[i] = c.Session.ID
	}
	payload := map[string]any{"job_id": jobID, "child_ids": childIDs}
	eventType := TypeSwarmJobCompleted
	switch {
	case runErr == nil:
		payload["accepted"] = true
	case errors.Is(runErr, ErrSwarmNotAccepted):
		payload["accepted"] = false
	case jctx.Err() != nil && errors.Is(context.Cause(jctx), ErrJobShutdown):
		return r.interruptOpenJob(ctx, sessionID, ReasonShutdown)
	case jctx.Err() != nil:
		eventType = TypeSwarmJobCancelled
	default:
		eventType = TypeSwarmJobFailed
	}
	if _, err := r.appender.Append(ctx, sessionID, session.ActorEngine, eventType, payload); err != nil {
		return fmt.Errorf("record %s: %w", eventType, err)
	}
	return nil
}

// interruptOpenJob appends session.interrupted, with reason, for the session's open job, when it has one. It
// is called only by the holder of the session's run lease, the one writer the log has.
func (r *JobRegistry) interruptOpenJob(ctx context.Context, sessionID, reason string) error {
	jobs, err := r.log.Jobs(ctx, sessionID)
	if err != nil || !openJob(jobs) {
		return err
	}
	payload := map[string]any{"reason": reason}
	if _, err := r.appender.Append(ctx, sessionID, session.ActorEngine, TypeSessionInterrupted, payload); err != nil {
		return fmt.Errorf("record interrupted job: %w", err)
	}
	return nil
}

// openJob reports whether a session's newest job is still accepted; at most one job of a session is open.
func openJob(jobs []Job) bool {
	n := len(jobs)
	return n > 0 && jobs[n-1].State == JobAccepted
}

// releaseSlot gives back a slot taken for a job that never started.
func (r *JobRegistry) releaseSlot() { r.mu.Lock(); r.inUse--; r.mu.Unlock() }

// retire ends a job's hold on its slot and on its session, when its runner returns. The live entry goes only
// when it is still this job's: the lease is free since the line above, and a later job of the session may hold it.
func (r *JobRegistry) retire(sessionID string, live *liveJob) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live[sessionID] == live {
		delete(r.live, sessionID)
	}
	r.inUse--
}

// InUse returns the cap slots held: the jobs accepted whose runner has not yet returned.
func (r *JobRegistry) InUse() int { r.mu.Lock(); defer r.mu.Unlock(); return r.inUse }

// LiveJob is the ID of the job the registry is running on sessionID, and false when it runs none: before a
// command is accepted, and once the job's runner has retired it.
func (r *JobRegistry) LiveJob(sessionID string) (jobID string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	live := r.live[sessionID]
	if live == nil {
		return "", false
	}
	return live.job.JobID, true
}

// Cancel ends the live job jobID of sessionID. The signal is the job's own context, cancelled with the reason
// `cancelled`: the run's own path writes session.cancelled through a fresh writer once the loop's has closed,
// never two at once; a swarm job writes swarm.job.cancelled and leaves its session active. It returns once the job's end is recorded and its lease and slot are given back, or when ctx
// is done, with ctx.Err(); the job still ends. Any other job ID is a no-op answered ErrJobNotFound, and nothing
// is touched: a job of another session, an unknown ID and a job of this session that is not running are alike.
// While the registry is shutting down a live job is left to that and answered ErrJobRegistryClosed.
func (r *JobRegistry) Cancel(ctx context.Context, sessionID, jobID string) error {
	if jobID == "" {
		return fmt.Errorf("%w: job_id is required", ErrUsage)
	}
	r.mu.Lock()
	live := r.live[sessionID]
	if live == nil || live.job.JobID != jobID {
		r.mu.Unlock()
		return ErrJobNotFound
	}
	if r.closing {
		r.mu.Unlock()
		return ErrJobRegistryClosed
	}
	// Under the lock Shutdown takes: the signal and the shutdown are ordered, so each job has one cause.
	live.cancel(&CancelCause{Reason: ReasonCancelled})
	r.mu.Unlock()
	return waitDone(ctx, live.done)
}

// Shutdown ends every live job the way a serve shutdown does (PLAN-RUN-001 D6 b2): each job's context is
// cancelled with ErrJobShutdown, so its run records session.interrupted and leaves the session active. It
// blocks until every runner has returned, so every lease and slot is given back, or until ctx is done, when
// some may still be recording and ctx.Err() is returned: call it before the store is closed. From the call on
// Accept refuses a command with ErrJobRegistryClosed. A second call only waits again.
func (r *JobRegistry) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	r.closing = true
	r.cancel(ErrJobShutdown)
	r.mu.Unlock()
	return r.wait(ctx)
}

// wait blocks until every live job's runner has returned or ctx is done. It waits on the runners' own done
// channels, so a ctx that ends first parks no goroutine: the jobs live at the call are the ones waited for, and
// a shutting-down registry launches no more.
func (r *JobRegistry) wait(ctx context.Context) error {
	r.mu.Lock()
	pending := make([]<-chan struct{}, 0, len(r.live))
	for _, live := range r.live {
		pending = append(pending, live.done)
	}
	r.mu.Unlock()
	for _, done := range pending {
		if err := waitDone(ctx, done); err != nil {
			return err
		}
	}
	return nil
}

// waitDone returns nil once done is closed, or ctx.Err() when ctx is done first.
func waitDone(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Append appends through a writer of its own, as the loop's post-run writers do.
func (a storeJobAppender) Append(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error) {
	w, err := a.st.NewEventWriter(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = w.Close() }()
	return w.Append(ctx, actor, eventType, payload)
}

// Reopen appends one event and moves a completed session to active in one transaction (EventWriter.ReopenWith).
func (a storeJobAppender) Reopen(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error) {
	w, err := a.st.NewEventWriter(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = w.Close() }()
	return w.ReopenWith(ctx, actor, eventType, payload)
}
