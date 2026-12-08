package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/baphled/flowstate/internal/agent"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/tool"
)

// RunDelegatedChild runs one profile-driven child of req.Parent through the
// existing execution loop and settles it (ADR-009). Order: the parent, depth,
// profile tools and working directory are checked first, with nothing written;
// the grant is then reserved BEFORE the child exists, so a refusal leaves no
// orphan session; the child runs with exactly the profile's tools, prompt and
// turn cap; whatever the outcome, the consumed turns are charged, the
// reservation is settled, the unspent grant returns to req.Pool and a
// delegation.completed receipt lands in the parent's log.
//
// A failed or cancelled child, and a refused budget, come back as a result with
// a nil error so the caller can show them to the model. A refused request (a
// terminal parent, depth, `delegate` among the tools of a child already at the
// nesting limit, an unknown tool, a working directory outside the parent's) and
// an infrastructure failure are errors. A child whose profile lists `delegate`
// gets its own delegate tool, bound to it as the parent (see bindNestedDelegate).
// A child that reaches MaxTurns while the model still asks for tools fails with
// max_turns (ADR-009 D13), and one cut off at the output cap twice fails with
// output_truncated: its session is failed, and like any failed child it comes back as a result with a nil error.
// The child runs under ctx: a cancelled ctx cancels it with ctx's reason, and
// the settlement runs on a detached context, unless the job registry's shutdown
// is the cause (ErrJobShutdown): the child is then left as a crash leaves it,
// for ResumeDelegatedChild (see finishDelegatedChild).
func RunDelegatedChild(ctx context.Context, req DelegateRequest) (DelegateResult, error) {
	plan, offered, err := planDelegation(ctx, &req)
	if err != nil {
		return DelegateResult{}, err
	}
	slot, ok := req.limiter.acquire(ctx)
	if !ok {
		return DelegateResult{Status: DelegateStatusCancelled, Reason: CancelReason(ctx)}, nil
	}
	defer slot.release()
	childID, err := session.NewID()
	if err != nil {
		return DelegateResult{}, fmt.Errorf("generate session id: %w", err)
	}
	owner, err := newDelegateOwner()
	if err != nil {
		return DelegateResult{}, err
	}
	grant := int64(req.Profile.MaxTurns)
	if out, rerr := reserveDelegateBudget(ctx, &req, childID, grant); rerr != nil || out.Status != "" {
		return out, rerr
	}
	child, err := openChildSession(context.WithoutCancel(ctx), req.Store, childSpec{
		id: childID, parentID: req.Parent.ID, provider: req.Parent.Provider, modelID: plan.modelID,
		harness: req.Parent.Harness, configSHA: req.Parent.ConfigSHA, task: req.Task,
		profile: profileRef(req.Profile),
	})
	if err != nil {
		unwindDelegateBudget(ctx, &req, childID, grant)
		return DelegateResult{}, fmt.Errorf("app: delegate: create child: %w", err)
	}
	run := &delegateRun{owner: owner, child: child, grant: grant, workdir: plan.workdir, slot: slot, offered: offered}
	return runAndSettleDelegated(ctx, &req, run, plan.registry)
}

// runAndSettleDelegated is the tail a fresh and a resumed child share: record
// delegation.started in the parent's log, run the child under its grant and
// settle it. A panic in the loop is settled and re-raised. A failed started
// write, like a failed receipt, does not stop the child: the failure is
// returned beside its result. The write is detached from ctx, as the receipt is.
func runAndSettleDelegated(ctx context.Context, req *DelegateRequest, run *delegateRun, registry *tool.Registry) (DelegateResult, error) {
	leaseErr := holdDelegateLease(ctx, req, run)
	defer func() { // after settleDelegatedPanic and finishDelegatedChild: the handle outlives their writes
		if run.lease != nil {
			_ = run.lease.Release(context.WithoutCancel(ctx))
		}
	}()
	defer settleDelegatedPanic(ctx, req, run)
	startErr := appendDelegationStarted(context.WithoutCancel(ctx), req, run)
	cfg, err := delegateLoopConfig(ctx, req, run, registry)
	if err == nil {
		err = leaseErr
	}
	var res *ExecLoopResult
	if err == nil {
		res, err = RunExecLoop(ctx, cfg)
	}
	out, ferr := finishDelegatedChild(ctx, req, run, res, err)
	return out, errors.Join(startErr, ferr)
}

// holdDelegateLease gives run its judged lease when it has none: a fresh child takes
// "exec:<child id>" under the run's owner. A refusal comes back as ErrExecLoopFenced, the error the
// loop's own acquire gave, so the child fails exactly as it did.
func holdDelegateLease(ctx context.Context, req *DelegateRequest, run *delegateRun) error {
	if run.lease != nil {
		return nil
	}
	lease, err := req.Store.AcquireRunLease(ctx, "exec:"+run.child.ID, run.owner)
	if err != nil {
		if errors.Is(err, store.ErrSessionBusy) {
			return fmt.Errorf("%w: %v", ErrExecLoopFenced, err)
		}
		return fmt.Errorf("exec loop lease: %w", err)
	}
	run.lease = lease
	return nil
}

// errDelegatePanic is the failure recorded for a child whose loop panicked. The
// turns it spent are unknown, so its whole grant is charged.
var errDelegatePanic = errors.New("panic")

// settleDelegatedPanic runs deferred: if the loop panicked it fails the child with
// reason "panic", charges the whole grant, settles it on a detached context and
// re-panics with the value.
func settleDelegatedPanic(ctx context.Context, req *DelegateRequest, run *delegateRun) {
	if p := recover(); p != nil {
		_, _ = finishDelegatedChild(context.WithoutCancel(ctx), req, run, nil, errDelegatePanic)
		panic(p)
	}
}

// planDelegation validates the request without writing anything and returns the
// child's registry, model and working directory, beside the skills its profile
// offers the child, for its listing.
func planDelegation(ctx context.Context, req *DelegateRequest) (*delegatePlan, *skillOffer, error) {
	if err := validateDelegateRequest(req); err != nil {
		return nil, nil, err
	}
	modelID := req.Parent.ModelID
	if m := req.Profile.Model; m != "" && m != agent.InheritModel {
		modelID = m // sent as ChatRequest.Model, which every provider passes through
	}
	if err := checkChildFailover(req.Streamer, modelID, req.Profile.ContextWindow, req.Compaction); err != nil {
		return nil, nil, err
	}
	req.bindPacket(req.Task)
	if err := checkChildCreation(ctx, req.Store, req.Parent.ID, req.Parent.Provider, modelID, req.Task); err != nil {
		return nil, nil, err
	}
	if err := checkNestDepth(ctx, req.Store, req.Parent.ID, req.Profile); err != nil {
		return nil, nil, err
	}
	registry, offered, workdir, err := childRegistry(req)
	if err != nil {
		return nil, nil, err
	}
	return &delegatePlan{registry: registry, modelID: modelID, workdir: workdir}, offered, nil
}

// childRegistry builds the child's registry in its confined working directory, with the root run's protected
// hook directories (ADR-012 D20) and the skills its profile offers over the run's loaded set (ADR-013 D6, D12),
// and checks that the profile's tools exist in it, apart from `delegate`, which
// the run binds to the child once it exists. A profile that lists skill.load has the tool whatever its offer: one
// whose prefixes all match nothing, a warning rather than an error, still runs, and every load there is
// skill_not_offered. The protection and the offer travel as the options handed to the
// builder, so a custom NewRegistry receives them too and must pass them on. It returns the
// registry, the offer (the child's listing, delegateLoopConfig) and the resolved directory.
func childRegistry(req *DelegateRequest) (*tool.Registry, *skillOffer, string, error) {
	workdir, err := confineChildWorkdir(req.ParentWorkdir, req.Workdir)
	if err != nil {
		return nil, nil, "", err
	}
	// The offer is the profile's skills over the run's loaded skills, in the profile's order; an exact name that
	// matches none refuses the child as it refuses the run, and so does a required skill the run does not hold,
	// or one whose file is gone or broken now (ADR-013 D10, D17).
	if _, err := checkProfileSkills([]agent.Profile{req.Profile}, req.LoadedSkills); err != nil {
		return nil, nil, "", err
	}
	if err := checkRequiredFresh(req.Profile, req.LoadedSkills); err != nil {
		return nil, nil, "", err
	}
	offer := newSkillOffer(skillSet{roots: req.SkillRoots, loaded: req.LoadedSkills}, req.Profile.Skills, req.Profile.RequiresSkills, false)
	opts := []tool.FSOption{tool.WithProtectedDirs(req.ProtectedDirs...)}
	if slices.Contains(req.Profile.Tools, agent.SkillLoadTool) {
		opts = append(opts, tool.WithOfferedSkills(offer.catalog()))
	}
	build := req.NewRegistry
	if build == nil {
		build = NewSessionToolRegistry
	}
	registry, err := build(workdir, opts...)
	if err != nil {
		return nil, nil, "", fmt.Errorf("app: delegate: child registry: %w", err)
	}
	tools := slices.DeleteFunc(slices.Clone(req.Profile.Tools), func(n string) bool { return n == agent.DelegateTool })
	if _, derr := SessionToolDefinitions(registry, tools); derr != nil {
		return nil, nil, "", fmt.Errorf("%w: profile %s tools: %v", ErrUsage, req.Profile.Name, derr)
	}
	return registry, offer, workdir, nil
}

// validateDelegateRequest rejects missing collaborators and a terminal parent.
// Whether a profile may list `delegate` depends on the depth (see checkNestDepth).
func validateDelegateRequest(req *DelegateRequest) error {
	switch {
	case req.Store == nil, req.Parent == nil, req.Streamer == nil:
		return fmt.Errorf("%w: delegate: store, parent and streamer are required", ErrUsage)
	case req.Profile.Name == "" || req.Profile.MaxTurns <= 0:
		return fmt.Errorf("%w: delegate: a validated profile is required", ErrUsage)
	case req.ParentWorkdir == "":
		return fmt.Errorf("%w: delegate: the parent working directory is required", ErrUsage)
	case delegatedParentTerminal[req.Parent.Status]:
		return fmt.Errorf("%w: parent session %s is %s", ErrUsage, req.Parent.ID, req.Parent.Status)
	}
	return nil
}

// confineChildWorkdir resolves the child's directory: the parent's when child is
// empty, else child (relative to the parent's) cleaned and then resolved through
// symlinks. A path outside the parent's directory is refused, so a child never
// widens the parent's filesystem reach. The path is cleaned before anything
// touches the disk, so a `..` never makes the call stat a component that the
// cleaned path does not contain. Each refusal of the child's directory is the one
// errWorkdirRefused message and each refusal of the parent's directory is the one
// errParentWorkdirRefused message; neither carries an OS path or an OS error. The
// resolved directory is returned for the caller to use, not to show the model.
func confineChildWorkdir(parent, child string) (string, error) {
	// A relative parent (`--workdir .`) is anchored first: pathWithin cannot
	// compare it with an absolute child.
	parent, err := filepath.Abs(parent)
	if err != nil {
		return "", errParentWorkdirRefused()
	}
	root, err := filepath.EvalSymlinks(parent)
	if err != nil || !isDirectory(root) {
		return "", errParentWorkdirRefused()
	}
	if child == "" {
		return root, nil
	}
	target := child
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target = filepath.Clean(target)
	if !pathWithin(root, target) && !pathWithin(filepath.Clean(parent), target) {
		return "", errWorkdirRefused()
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil || !pathWithin(root, resolved) || !isDirectory(resolved) {
		return "", errWorkdirRefused()
	}
	return resolved, nil
}

// errWorkdirRefused is the one error for every refused child working directory.
func errWorkdirRefused() error {
	return fmt.Errorf("%w: delegate: the working directory must be an existing directory inside the parent's", ErrUsage)
}

// errParentWorkdirRefused is the one error for a parent working directory that
// is missing, unreadable or not a directory.
func errParentWorkdirRefused() error {
	return fmt.Errorf("%w: delegate: the parent working directory must be an existing directory", ErrUsage)
}

// pathWithin reports whether path is root or lies below it, by name only.
func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// isDirectory reports whether path is an existing directory.
func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// profileRef is the identity of a profile as recorded in events.
func profileRef(p agent.Profile) *DelegateProfileRef {
	return &DelegateProfileRef{Name: p.Name, Path: p.Path, SHA256: p.SHA256}
}

// reserveDelegateBudget draws grant from the parent's pool and the store. A
// refused grant returns a failed result and a cancellation a cancelled one, with
// nothing held; a zero Status means the grant is held.
func reserveDelegateBudget(ctx context.Context, req *DelegateRequest, childID string, grant int64) (DelegateResult, error) {
	if req.Pool == nil {
		return DelegateResult{}, nil
	}
	failed := func(why string) DelegateResult {
		return DelegateResult{Status: DelegateStatusFailed, Reason: "budget_exhausted: " + why}
	}
	if got := req.Pool.Reserve(grant); got != grant {
		req.Pool.Release(got)
		return failed(fmt.Sprintf("the parent pool cannot cover %d turns", grant)), nil
	}
	err := ReserveChildBudget(ctx, req.Store, req.Parent.ID, childID, grant)
	if err == nil {
		return DelegateResult{}, nil
	}
	req.Pool.Release(grant)
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return DelegateResult{Status: DelegateStatusCancelled, Reason: CancelReason(ctx)}, nil
	case errors.Is(err, store.ErrBudgetExceeded), errors.Is(err, store.ErrBudgetPoolMissing):
		return failed(err.Error()), nil
	}
	return DelegateResult{}, fmt.Errorf("app: delegate: reserve budget: %w", err)
}

// unwindDelegateBudget gives back a grant whose child could not be created.
func unwindDelegateBudget(ctx context.Context, req *DelegateRequest, childID string, grant int64) {
	if req.Pool == nil {
		return
	}
	_ = settleChildReservation(context.WithoutCancel(ctx), req.Store, childID)
	req.Pool.Release(grant)
}

// newDelegateOwner returns the lease owner of one delegated run: unique per call.
func newDelegateOwner() (string, error) {
	id, err := session.NewID()
	if err != nil {
		return "", fmt.Errorf("generate lease owner: %w", err)
	}
	return delegateLeasePrefix + id, nil
}

// delegateLoopConfig composes the loop for the child: exactly the profile's
// tools, prompt and turn cap, drawing one unit per turn from its grant. It runs under
// the run's judged handle (run.lease), which the loop fences and never releases.
// A profile that lists `delegate` gets its own tool, drawing from the same pool.
// A profile with requires_skills gets the gate that holds the child to them, and its listing names them (ADR-013 D10).
func delegateLoopConfig(ctx context.Context, req *DelegateRequest, run *delegateRun,
	registry *tool.Registry) (ExecLoopConfig, error) {
	child, grant := run.child, run.grant
	// The depth is informational for hooks: a chain that cannot be read leaves the floor, 1, since a child
	// is never a root, and is not a reason to fail the child.
	chain, _ := req.Store.DelegationChain(ctx, child.ID)
	cfg := ExecLoopConfig{
		Store: req.Store, Session: child, Streamer: req.Streamer, Registry: registry,
		Allowlist: req.Profile.Tools,
		// The listing follows the profile's body, in the profile's own order (ADR-013 D7), naming what it requires;
		// it is built at request time from the turn's snapshot (Offer).
		MaxTurns: grant, SystemPrompt: req.Profile.Body, Offer: run.offered,
		Compaction: req.Compaction, ProfileWindow: req.Profile.ContextWindow,
		Hooks: emptyHookSet(req.Hooks), Workdir: run.workdir, Agent: req.Profile.Name, Depth: max(len(chain), 1),
		Skills: newSessionSkills(req.Profile.RequiresSkills), Serving: servingReaderOf(req.Streamer),
	}
	if run.lease != nil {
		cfg.Lease = run.lease
	}
	if req.Pool != nil {
		cfg.Pool, cfg.TurnBudget = NewBudgetPool(grant), 1
		run.pool = cfg.Pool
	}
	if slices.Contains(req.Profile.Tools, agent.DelegateTool) {
		return cfg, bindNestedDelegate(ctx, req, run, registry)
	}
	return cfg, nil
}

// finishDelegatedChild ends the child in the status the run implies and settles
// it on a detached context: consumption charged, reservation settled, the unspent
// grant released, the receipt appended. Cancellation wins over any loop error, and the
// job registry's shutdown (ErrJobShutdown) over both: the child is left as a crash
// leaves it, the shutdown marker in its log, for ResumeDelegatedChild.
func finishDelegatedChild(ctx context.Context, req *DelegateRequest, run *delegateRun,
	res *ExecLoopResult, runErr error) (DelegateResult, error) {
	child, grant := run.child, run.grant
	reason := CancelReason(ctx) // read before detaching: WithoutCancel drops the cause
	dctx := context.WithoutCancel(ctx)
	out := DelegateResult{ChildID: child.ID}
	if res != nil {
		out.Turns, out.ToolCalls, out.FinalContent = res.Turns, res.ToolCalls, res.FinalContent
	}
	// A shutdown leaves the child as a crash does (PLAN-RUN-001 D6 b2): active, with session.interrupted
	// in its log and its grant still reserved and out of the parent's pool. Nothing is charged, settled,
	// released or receipted, so ResumeDelegatedChild continues the child after the restart. The cause
	// decides before any loop error, as a cancellation does. A marker that cannot be written leaves the
	// child as a crash strictly leaves it: the next crash recovery records it process_lost.
	if errors.Is(context.Cause(ctx), ErrJobShutdown) {
		out.Status, out.Reason, out.Partial = DelegateStatusCancelled, ReasonShutdown, out.FinalContent != ""
		if ierr := appendShutdownMarker(dctx, req.Store, child.ID); ierr != nil {
			return out, fmt.Errorf("app: delegate: interrupt child: %w", ierr)
		}
		return out, nil
	}
	consumed := out.Turns
	if run.pool != nil {
		consumed = max(consumed, grant-run.pool.Remaining()) // the child's turns and its descendants' spend
	}
	if req.Pool != nil && consumed > grant || errors.Is(runErr, errDelegatePanic) {
		consumed = grant
	}
	var errs []error
	if req.Pool != nil {
		errs = append(errs, chargeDelegation(dctx, req.Store, child.ID, run.prior+consumed))
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		out.Status, out.Reason = DelegateStatusCancelled, reason
		errs = append(errs, cancelSwarmChild(dctx, req.Store, child.ID, reason))
	case runErr == nil:
		out.Status = DelegateStatusCompleted
		errs = append(errs, completeExecLoopRun(dctx, req.Store, child.ID, res.FinishReason))
	default:
		out.Status, out.Reason = DelegateStatusFailed, delegateFailureReason(runErr)
		errs = append(errs, failDelegatedChild(dctx, req.Store, child.ID, runErr))
		if !delegateFailureIsChild(ctx, runErr) {
			errs = append(errs, runErr)
		}
	}
	if req.Pool != nil {
		req.Pool.Release(grant - consumed)
	}
	out.Partial = out.Status != DelegateStatusCompleted && out.FinalContent != ""
	errs = append(errs, appendDelegationReceipt(dctx, req, out, consumed, run.resumed))
	return out, errors.Join(errs...)
}

// delegateFailureReason is the reason a failed child reports: the code of a limit or stop, else the error text.
// skill_required outranks max_turns (a text-only last permitted turn fails the former); budget_exceeded has no arm here.
func delegateFailureReason(err error) string {
	switch {
	case errors.Is(err, ErrSkillRequired):
		return CodeSkillRequired
	case errors.Is(err, ErrMaxTurns):
		return CodeMaxTurns
	case errors.Is(err, ErrOutputTruncated):
		return CodeOutputTruncated
	case errors.Is(err, ErrHookStop):
		return CodeHookStop
	}
	return err.Error()
}

// delegateFailureIsChild reports whether a loop error is the child's own failure
// (a provider failure, an exhausted budget, the turn limit, a turn.after hook stop, a required skill left
// unloaded or an expired deadline), which the
// model sees, rather than an infrastructure failure, which the caller sees. A
// deadline can expire inside a store read before the provider is reached, so an
// expired ctx counts even when the error does not wrap the deadline.
func delegateFailureIsChild(ctx context.Context, err error) bool {
	return errors.Is(err, ErrProvider) || errors.Is(err, ErrExecLoopBudget) || errors.Is(err, ErrMaxTurns) ||
		errors.Is(err, ErrOutputTruncated) || errors.Is(err, ErrHookStop) || errors.Is(err, ErrSkillRequired) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// chargeDelegation records the turns the child spent against its reservation.
func chargeDelegation(ctx context.Context, st *store.Store, childID string, consumed int64) error {
	if err := st.ChargeReservation(ctx, childID, consumed); err != nil {
		return fmt.Errorf("app: delegate: charge reservation: %w", err)
	}
	return nil
}

// failDelegatedChild makes the child failed, final event first, unless the loop
// already did (a provider failure), and settles its reservation.
func failDelegatedChild(ctx context.Context, st *store.Store, id string, cause error) error {
	cur, err := st.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if cur.Status != "failed" {
		w, werr := st.NewEventWriter(ctx, id)
		if werr != nil {
			return werr
		}
		defer func() { _ = w.Close() }()
		if _, aerr := w.Append(ctx, session.ActorEngine, TypeDelegationFailed, map[string]any{"error": cause.Error()}); aerr != nil {
			return aerr
		}
		if uerr := st.UpdateSessionStatus(ctx, id, "failed"); uerr != nil {
			return uerr
		}
	}
	return settleChildReservation(ctx, st, id)
}

// appendDelegationReceipt writes the delegation.completed receipt to the
// parent's log, through req.ParentEvents when given. Otherwise it opens a writer
// on the parent, serialised in-process per parent and retried briefly while
// another holder (the parent loop) has the one writer the store allows.
func appendDelegationReceipt(ctx context.Context, req *DelegateRequest, out DelegateResult, consumed int64, resumed bool) error {
	payload := delegationPayload(req, out.ChildID)
	payload["status"], payload["turns"], payload["tool_calls"] = out.Status, out.Turns, out.ToolCalls
	payload["reason"], payload["consumed"] = capDelegateText(out.Reason), consumed
	if resumed {
		payload["resumed"] = true
	}
	return appendParentEvent(ctx, req, TypeDelegationCompleted, payload)
}

// appendDelegationStarted writes delegation.started to the parent's log, through
// the same sink or fallback as the receipt, as soon as the child exists.
func appendDelegationStarted(ctx context.Context, req *DelegateRequest, run *delegateRun) error {
	payload := delegationPayload(req, run.child.ID)
	if run.resumed {
		payload["resumed"] = true
	}
	return appendParentEvent(ctx, req, TypeDelegationStarted, payload)
}

// delegationPayload is the part of the started and completed payloads they share.
func delegationPayload(req *DelegateRequest, childID string) map[string]any {
	payload := map[string]any{"child_id": childID, "profile": profileRef(req.Profile)}
	if req.BatchIndex != nil {
		payload["index"] = *req.BatchIndex
	}
	return payload
}

// appendParentEvent appends one engine event to the parent's log: to
// req.ParentEvents when given, else through a retried fallback writer.
func appendParentEvent(ctx context.Context, req *DelegateRequest, typ string, payload map[string]any) error {
	if req.ParentEvents != nil {
		return recordParentEvent(ctx, req.ParentEvents, typ, payload)
	}
	var err error
	for attempt := 0; attempt < receiptWriterAttempts; attempt++ {
		if attempt > 0 {
			t := time.NewTimer(receiptWriterBackoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return err
			case <-t.C:
			}
		}
		if err = appendParentReceipt(ctx, req, typ, payload); !errors.Is(err, store.ErrWriterExists) {
			return err
		}
	}
	return err
}

// appendParentReceipt opens the parent's writer under the per-parent lock,
// appends the receipt and closes the writer.
func appendParentReceipt(ctx context.Context, req *DelegateRequest, typ string, payload map[string]any) error {
	defer receiptLocks.acquire(req.Parent.ID)()
	w, err := req.Store.NewEventWriter(ctx, req.Parent.ID)
	if err != nil {
		return fmt.Errorf("app: delegate: receipt writer: %w", err)
	}
	defer func() { _ = w.Close() }()
	return recordParentEvent(ctx, w, typ, payload)
}

// recordParentEvent appends the event to sink.
func recordParentEvent(ctx context.Context, sink tool.EventSink, typ string, payload map[string]any) error {
	if _, err := sink.Append(ctx, session.ActorEngine, typ, payload); err != nil {
		return fmt.Errorf("app: delegate: record %s: %w", typ, err)
	}
	return nil
}

// receiptLocks serialises the fallback receipt writers by parent session id.
var receiptLocks = &receiptLockTable{locks: map[string]*receiptLock{}}

// receiptWriterAttempts and receiptWriterBackoff bound the wait for a parent
// writer held elsewhere.
const (
	receiptWriterAttempts = 5
	receiptWriterBackoff  = 20 * time.Millisecond
)

// acquire locks id and returns the unlock; the entry is dropped with its last user.
func (t *receiptLockTable) acquire(id string) func() {
	t.mu.Lock()
	l := t.locks[id]
	if l == nil {
		l = &receiptLock{}
		t.locks[id] = l
	}
	l.users++
	t.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		t.mu.Lock()
		l.users--
		if l.users == 0 {
			delete(t.locks, id)
		}
		t.mu.Unlock()
	}
}
