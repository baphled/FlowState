package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/baphled/flowstate/internal/app"
	"github.com/baphled/flowstate/internal/server"
)

// withJobPorts returns p with its three job ports bound to the one job registry of a serve process, which it
// also returns so serve stops it before the store closes (PLAN-RUN-001 R1c.2). A start converts the server's
// command with appJobCommand, which names every field so a drifted one fails to compile or its spec, and the registry's
// closed error reaches every job route as server.ErrServeClosing (503 unavailable).
func withJobPorts(p server.Ports, st *app.Store, fl *flags) (server.Ports, *app.JobRegistry) {
	sk := effectiveSkills(fl)
	jobs := app.NewJobRegistry(app.JobRegistryConfig{
		Store: st, DBPath: fl.db, Streamer: jobStreamer(fl), Swarm: app.RunSwarmFile,
		// A job drives the execution loop only (R1b decision 6), tool-less when nothing is allowlisted, under the
		// allowlist, workdir, agent, hook, skill and compaction settings of this serve; its limits are its command's.
		Loop: app.SessionExecLoopRequest{Allow: effectiveAllowlist(fl), AllowFile: fl.allowFile, Workdir: fl.workdir,
			Agents: fl.agents, HooksScope: hooksScope(fl), SkillsScope: skillsScope(fl), SkillsPaths: sk.Paths,
			SkillsDefault: sk.Default, Compaction: fl.config.Compaction},
	})
	p.StartJob = func(ctx context.Context, id string, cmd server.JobCommand) (server.Job, error) {
		job, err := jobs.Accept(ctx, id, appJobCommand(cmd))
		if err != nil {
			return server.Job{}, serveJobError(err)
		}
		return serveJob(job), nil
	}
	p.SessionJobs = func(ctx context.Context, id string) ([]server.Job, error) {
		// The jobs the session's event log records, oldest first and never nil; an unknown id keeps its store error.
		recorded, err := app.SessionJobLog(st).Jobs(ctx, id)
		if err != nil {
			return nil, err
		}
		out := make([]server.Job, len(recorded))
		for i, job := range recorded {
			out[i] = serveJob(job)
		}
		return out, nil
	}
	cancelJob := func(ctx context.Context, id, jobID string) (server.Session, error) {
		// Cancel returns once the job's end is recorded; the row is read after that, so it already reads cancelled.
		if err := serveJobError(jobs.Cancel(ctx, id, jobID)); err != nil {
			return server.Session{}, err
		}
		sess, _, err := app.InspectSession(ctx, st, id)
		if err != nil {
			return server.Session{}, err
		}
		return serveSession(*sess), nil
	}
	p.CancelJob = cancelJob
	// A cancel with no job id ends the session's live job the way the job_id form does; with none live, or when
	// the job ended first (ErrJobNotFound), it is the composed port's whole-session cancel, unchanged. A swarm
	// job's end leaves its parent active, so a session still active after the job's cancel is then cancelled by
	// the base port: only the job_id form leaves the parent active.
	base := p.CancelSession
	p.CancelSession = func(ctx context.Context, id string) (server.Session, error) {
		jobID, live := jobs.LiveJob(id)
		if !live {
			return base(ctx, id)
		}
		sess, err := cancelJob(ctx, id, jobID)
		if errors.Is(err, app.ErrJobNotFound) || (err == nil && sess.Status == "active") {
			return base(ctx, id)
		}
		return sess, err
	}
	return p, jobs
}

// appJobCommand converts the server's job command onto the app's, member by member.
func appJobCommand(cmd server.JobCommand) app.JobCommand {
	out := app.JobCommand{CommandID: cmd.CommandID, Message: cmd.Message, Budget: cmd.Budget, MaxTokens: cmd.MaxTokens,
		MaxTurns: cmd.MaxTurns}
	if cmd.Swarm != nil {
		out.Swarm = &app.SwarmJobCommand{Path: cmd.Swarm.Path, Budget: cmd.Swarm.Budget}
	}
	return out
}

// serveJobError maps the registry's closed error onto the server's closing sentinel, which the job routes answer
// 503 unavailable; every other error passes to the shared code table unchanged.
func serveJobError(err error) error {
	if errors.Is(err, app.ErrJobRegistryClosed) {
		return fmt.Errorf("%w: %w", server.ErrServeClosing, err)
	}
	return err
}

// serveJob converts one recorded job onto the server DTO.
func serveJob(job app.Job) server.Job {
	return server.Job{JobID: job.JobID, SessionID: job.SessionID, CommandID: job.CommandID,
		State: string(job.State), Cursor: job.Cursor}
}

// jobStreamer resolves the streamer a job's loop run streams through: the provider resolution and failover
// decoration of serveStreamer, judged for the job command's limits as D9 needs (its tool surface).
func jobStreamer(fl *flags) app.JobStreamer {
	return func(_ context.Context, sess *app.Session, cmd app.JobCommand) (app.Streamer, error) {
		jobFl := *fl
		jobFl.maxTurns = cmd.MaxTurns
		return serveStreamer(sess.Provider, sess.ModelID, &jobFl)
	}
}

// serveEventsAfter wires the snapshot/stream cursor onto
// app.SessionEventsAfter, whose existence check keeps unknown ids
// on the shared session_not_found mapping.
func serveEventsAfter(ctx context.Context, st *app.Store, id string, afterSeq int64) ([]server.Event, error) {
	events, err := app.SessionEventsAfter(ctx, st, id, afterSeq)
	if err != nil {
		return nil, err
	}
	return serveEvents(events), nil
}

// serveEventsPage wires the bounded snapshot onto app.SessionEventsPage:
// the same existence check and the same row conversion as
// serveEventsAfter, so a page and an unbounded read of the same rows
// differ only in their count.
func serveEventsPage(ctx context.Context, st *app.Store, id string, afterSeq int64, limit int) ([]server.Event, error) {
	events, err := app.SessionEventsPage(ctx, st, id, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	return serveEvents(events), nil
}

// serveEventsTail wires the bounded tail onto app.SessionEventsTail with
// serveEventsPage's existence check and row conversion.
func serveEventsTail(ctx context.Context, st *app.Store, id, eventType string, n int) ([]server.Event, error) {
	events, err := app.SessionEventsTail(ctx, st, id, eventType, n)
	if err != nil {
		return nil, err
	}
	return serveEvents(events), nil
}

// serveEvents converts committed event rows onto the server DTO; the
// payload passes through as the stored canonical JSON. An empty input
// yields a non-nil empty slice, which the route renders as [].
func serveEvents(events []app.RecordedEvent) []server.Event {
	out := make([]server.Event, len(events))
	for i, e := range events {
		out[i] = server.Event{SessionID: e.SessionID, Seq: e.Seq, CreatedAt: e.CreatedAt, Actor: e.Actor,
			Type: e.Type, Payload: json.RawMessage(e.PayloadJSON), PayloadSHA: e.PayloadSHA}
	}
	return out
}

// serveSessionStatus wires the stream loop's terminal probe onto the
// store session read; an unknown id keeps session_not_found.
func serveSessionStatus(ctx context.Context, st *app.Store, id string) (string, error) {
	sess, err := st.GetSession(ctx, id)
	if err != nil {
		return "", err
	}
	return sess.Status, nil
}

// serveRun wires POST /sessions/{id}/run onto the `session run <id>`
// machinery: the identical preamble (load-runnable, run lease, crash
// recovery, pause resume, steering drain, budget resolve), turn loop and replay
// projection; the CLI's exit classes ride the shared code table.
func serveRun(ctx context.Context, st *app.Store, fl *flags, id string, opts server.RunOptions) ([]server.Event, error) {
	if id == "" {
		return nil, fmt.Errorf("%w: session id required", app.ErrUsage)
	}
	if opts.Budget < 0 || opts.MaxTokens < 0 {
		return nil, fmt.Errorf("%w: budget and max-tokens must not be negative", app.ErrUsage)
	}
	runFl := *fl
	runFl.budget, runFl.budgetSet, runFl.maxTokens = opts.Budget, opts.Budget > 0, opts.MaxTokens
	runFl.maxTurns = opts.MaxTurns
	applyRunDefaults(&runFl)
	sess, err := loadRunnableSession(ctx, st, id)
	if err != nil {
		return nil, err
	}
	lease, sess, err := app.AcquireSessionRunLease(ctx, st, sess)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lease.Release(context.WithoutCancel(ctx)) }()
	if rerr := app.RecoverCrashedSession(ctx, st, id); rerr != nil {
		if app.ErrorCode(rerr) == app.CodeReplayMismatch { // a corrupt log answers as it always has
			return nil, rerr
		}
		return nil, fmt.Errorf("crash recovery: %w", rerr) // a store fault keeps its own class (500 internal)
	}
	hk, herr := app.BeginRootRunHooks(ctx, st, sess, rootHooksRequest(&runFl, lease))
	if herr != nil {
		return nil, herr
	}
	if sess.Status == "paused" {
		if rerr := app.ResumePausedSession(ctx, st, sess); rerr != nil {
			return nil, rerr
		}
	}
	if _, derr := app.DrainSteeringMessages(ctx, st, sess.ID); derr != nil {
		return nil, fmt.Errorf("steering drain: %w", derr)
	}
	budget, berr := app.ResolveRunBudget(ctx, st, sess, runFl.budget)
	if berr != nil {
		return nil, berr
	}
	runFl.budget = budget
	return serveRunTurn(ctx, st, sess, lease, hk, &runFl)
}

// serveRunTurn mirrors runSessionTurn for the transport: provider
// resolution, one bounded turn, exit-class mapping and replay
// projection; a client disconnect surfaces as session_cancelled (the
// request context plays the signal's role; the engine records
// client_disconnected or shutdown).
func serveRunTurn(ctx context.Context, st *app.Store, sess *app.Session, lease app.ExecLease, hk *app.RootRunHooks, runFl *flags) ([]server.Event, error) {
	s, ferr := serveStreamer(sess.Provider, sess.ModelID, runFl)
	if ferr != nil { // D9 is judged for this request: its max_turns decides whether it has a tool surface
		return nil, ferr
	}
	res, terr := hk.Around(ctx, func() (*app.TurnResult, error) { return runTurnOrLoop(ctx, st, sess, s, runFl, lease, hk) })
	if terr == nil && res != nil && res.BudgetExceeded {
		return nil, fmt.Errorf("%w: budget of %d exceeded after %d tokens; session paused",
			app.ErrBudgetExceeded, runFl.budget, res.ConsumedBudget)
	}
	if terr != nil {
		// The engine already wraps provider failures in app.ErrProvider;
		// every other error keeps the class app.ErrorCode gives it.
		return nil, terr
	}
	evts, rerr := st.Replay(context.WithoutCancel(ctx), sess.ID)
	if rerr != nil {
		return nil, rerr
	}
	out := make([]server.Event, len(evts))
	for i, e := range evts {
		out[i] = server.Event{SessionID: e.SessionID, Seq: e.Seq, CreatedAt: e.CreatedAt, Actor: e.Actor,
			Type: e.Type, Payload: json.RawMessage(e.PayloadJSON), PayloadSHA: e.PayloadSHA}
	}
	return out, nil
}

// serveStreamer resolves the streamer one run of this serve streams through: the provider by name, and the serve
// surface's failover decoration, judged for fl as D9 needs (its tool surface). A synchronous run and a durable
// job share it, so both stream alike.
func serveStreamer(provider, model string, fl *flags) (app.Streamer, error) {
	p, perr := providerResolver(provider)
	if perr != nil {
		return nil, providerFailure(perr)
	}
	s, ok := p.(app.Streamer)
	if !ok {
		return nil, providerFailure(fmt.Errorf("provider %s does not support streaming turns", provider))
	}
	return decorateFailover(s, surfaceServe, app.FailoverCandidate{Provider: provider, Model: model}, fl)
}

// serveCreate wires POST /sessions onto the `session new` composition:
// body fields override the serve config's defaults as CLI flags do,
// the composition hash pins the serve invocation's db/config source
// and the default harness; child creation (--parent) stays CLI-only.
func serveCreate(ctx context.Context, st *app.Store, fl *flags, req server.CreateRequest) (server.Session, error) {
	cfl := *fl
	cfl.provider, cfl.model, cfl.task = req.Provider, req.Model, req.Task
	provider, model := effectiveProvider(&cfl), effectiveModel(&cfl)
	if provider == "" || model == "" {
		return server.Session{}, fmt.Errorf("%w: provider and model are required", app.ErrUsage)
	}
	if strings.TrimSpace(req.Task) == "" {
		return server.Session{}, fmt.Errorf("%w: task must not be empty", app.ErrUsage)
	}
	sha, cerr := compositionSHA256(provider, model, cfl.db, cfl.configSource, effectiveAllowlist(&cfl), effectiveSkills(&cfl), effectiveFailover(&cfl))
	if cerr != nil {
		return server.Session{}, cerr
	}
	sess, err := app.CreateSession(ctx, st, provider, model, app.DefaultHarness, sha, req.Task)
	if err != nil {
		return server.Session{}, err
	}
	return serveSession(*sess), nil
}
