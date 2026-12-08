package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
)

// ErrJobRegistryClosed reports an Accept on a registry that is closing or was stopped: nothing was appended for
// the command. ErrorCode has no arm for it; the transport gives a shutdown its own answer.
var ErrJobRegistryClosed = errors.New("job registry is closed")

// ReasonShutdown is the session.interrupted reason of a job the registry's closing cut short before its run began.
const ReasonShutdown = "shutdown"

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
	return &JobRegistry{st: cfg.Store, dbPath: cfg.DBPath, loop: cfg.Loop, streamer: cfg.Streamer, log: log,
		appender: appender, limit: limit, cancel: cancel, spawn: spawn, gate: make(chan struct{}, 1)}
}

// Accept starts cmd on sessionID as a durable job and returns its record, or the prior job of a repeat. The
// order is fixed (PLAN-RUN-001 R1b, D2, D4 and D7). An invalid command, a follow-up message and a registry
// that cannot run a job are refused first; then the command check, appending nothing: the same command_id with
// the same digest repeats the prior job, a different digest is ErrCommandConflict. Then the session is loaded
// (unknown or terminal ones refused) and its streamer resolved; then the ADR-011 run lease is taken (a refusal
// is *SessionJobBusy) and the command check is re-read under it, as only its holder appends; then crash
// recovery runs and a job a lost process left accepted is recorded interrupted; then a cap slot is taken
// (ErrJobCapReached), a paused session is resumed and job.accepted is appended, making it durable, and the job starts.
//
// Every refusal releases what it took, so a retry finds the lease and the slot free. The job runs on a context
// of the registry, never of ctx, which only bounds this call.
func (r *JobRegistry) Accept(ctx context.Context, sessionID string, cmd JobCommand) (Job, error) {
	if err := cmd.Validate(); err != nil {
		return Job{}, err
	}
	if cmd.Message != "" {
		return Job{}, fmt.Errorf("%w: message makes the command a follow-up turn, which is not served yet", ErrUsage)
	}
	if err := r.loopRefusal(); err != nil {
		return Job{}, err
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
	sess, err := r.loadRunnable(ctx, sessionID)
	if err != nil {
		return Job{}, err
	}
	streamer, err := r.streamer(ctx, sess, cmd)
	if err != nil || streamer == nil {
		if err == nil {
			err = fmt.Errorf("%w: no streamer for session %s", ErrExecLoopConfig, sessionID)
		}
		return Job{}, err
	}
	lease, sess, err := AcquireSessionRunLease(ctx, r.st, sess)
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
	if sess.Status == "paused" {
		if err := ResumePausedSession(ctx, r.st, sess); err != nil {
			r.releaseSlot()
			return Job{}, false, err
		}
	}
	job, err := r.appendAccepted(ctx, sess.ID, cmd)
	if err != nil {
		r.releaseSlot()
		return Job{}, false, err
	}
	r.launch(ctx, lease, sess, streamer, cmd)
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

// launch hands an accepted job to its runner. When the registry began closing since the slot was taken no
// runner starts: the acceptance is already durable, so the job is recorded interrupted at once, its slot and
// lease are released, and the command is still answered with that job.
func (r *JobRegistry) launch(ctx context.Context, lease *store.RunLease, sess *store.Session,
	streamer provider.Streamer, cmd JobCommand) {
	jctx, cancel := r.spawn()
	r.mu.Lock()
	closing := r.closing
	if !closing {
		r.wg.Add(1)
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
	go func() {
		defer cancel(nil)
		r.run(jctx, lease, sess, streamer, cmd)
	}()
}

// run is one job's runner. It holds the run lease for the job's whole lifetime and drives RunSessionExecLoop only
// (decision 6). Its return ends its hold on the lease, then on the slot, whatever ended the run, a pause included.
func (r *JobRegistry) run(ctx context.Context, lease *store.RunLease, sess *store.Session,
	streamer provider.Streamer, cmd JobCommand) {
	defer r.wg.Done()
	defer r.releaseSlot()
	defer func() { _ = lease.Release(context.WithoutCancel(ctx)) }()
	_, _ = RunSessionExecLoop(ctx, r.st, r.dbPath, sess, streamer, r.loopRequest(cmd, lease))
}

// loopRequest is one job's loop request: the registry's serve configuration under the lease it holds and the
// limits of its command.
func (r *JobRegistry) loopRequest(cmd JobCommand, lease ExecLease) SessionExecLoopRequest {
	req := r.loop
	req.Lease, req.Budget, req.MaxTokens, req.MaxTurns = lease, cmd.Budget, cmd.MaxTokens, cmd.MaxTurns
	return req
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

// releaseSlot gives back a slot: of a job that never started, or of one whose runner is returning.
func (r *JobRegistry) releaseSlot() { r.mu.Lock(); r.inUse--; r.mu.Unlock() }

// InUse returns the cap slots held: the jobs accepted whose runner has not yet returned.
func (r *JobRegistry) InUse() int { r.mu.Lock(); defer r.mu.Unlock(); return r.inUse }

// stop closes the registry to new commands, cancels every live job's context and joins the runners, or waits for
// ctx to be done. Unexported, it only joins: nothing outside the package can end a job through it.
func (r *JobRegistry) stop(ctx context.Context) error {
	r.mu.Lock()
	r.closing = true
	r.cancel(nil)
	r.mu.Unlock()
	return r.wait(ctx)
}

// wait blocks on the runners until all have returned or ctx is done.
func (r *JobRegistry) wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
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
