package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/baphled/flowstate/internal/app"
	"github.com/baphled/flowstate/internal/server"
)

// defaultServeAddr is the loopback-only default listen address.
const defaultServeAddr = "127.0.0.1:7600"

// jobShutdownWait bounds the end of `flowstate serve`: once its listener has drained (5 s), serve waits this long
// for its live jobs to record session.interrupted and give back their leases (PLAN-RUN-001 R1c.2, D6 b2). A
// stopped job needs only a cancelled provider call, or a killed hook (a 3 s grace), and one store write, so 5 s
// leaves slack and keeps the whole stop inside 10 s, the common supervisor budget. A job still running when the
// wait ends is left accepted: serve exits 1 (see serveExit) and the next command on its session records it
// process_lost, as after a crash.
const jobShutdownWait = 5 * time.Second

func routeServe(ctx context.Context, args []string, stdout, stderr *os.File) int {
	addr, fl := defaultServeAddr, &flags{db: defaultDBPath}
	for i := 1; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		if !inline {
			i++
			if i >= len(args) {
				writeError(stderr, fmt.Errorf("%w: flag %s requires a value", errUsageCmd, name))
				return exitUsage
			}
			value = args[i]
		}
		switch name {
		case "--addr":
			addr = value
		case "--db":
			fl.db, fl.dbSet = value, true
		case "--config":
			fl.configPath = value
		case "--hooks":
			if herr := fl.setHooks(value); herr != nil {
				writeError(stderr, fmt.Errorf("%w: %v", errUsageCmd, herr))
				return exitUsage
			}
		default:
			writeError(stderr, fmt.Errorf("%w: unknown flag %q", errUsageCmd, name))
			return exitUsage
		}
	}
	if code, done := applySessionConfig(fl, surfaceServe, stderr); done {
		return code
	}
	return cmdServe(ctx, fl, addr, stdout, stderr)
}

// checkServeExposure refuses an address that is reachable from other
// hosts when no bearer token protects it (ADR-008: keep the loopback
// bind or set FLOWSTATE_SERVE_TOKEN). Loopback means a literal loopback
// IP or the name localhost, judged without any lookup; an empty host
// such as ":8080" binds every interface and a host that does not parse
// as an IP is not loopback. A malformed address passes here so the
// listen step reports it.
func checkServeExposure(addr, token string) error {
	if token != "" {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	return fmt.Errorf("%w: refusing to serve on non-loopback address %q without a token: "+
		"bind a loopback address such as %s, or set %s", app.ErrUsage, addr, defaultServeAddr, server.TokenEnv)
}

// cmdServe implements `flowstate serve`: one shared store, one job registry and one
// listener, graceful shutdown on ctx cancellation. The store opens before any listener,
// so a database failure exits 4 config_invalid without serving; the address
// is emitted as one JSON line. After the listener has drained, every live job is
// stopped and waited for before the deferred store close (serveExit).
func cmdServe(ctx context.Context, fl *flags, addr string, stdout, stderr *os.File) int {
	if xerr := checkServeExposure(addr, os.Getenv(server.TokenEnv)); xerr != nil {
		writeError(stderr, xerr)
		return exitUsage
	}
	st, err := openStore(fl.db)
	if err != nil {
		writeError(stderr, fmt.Errorf("%w: cannot open database %q: %v", app.ErrConfigInvalid, fl.db, err))
		return exitConfigInvalid
	}
	defer st.Close()
	ln, lerr := net.Listen("tcp", addr)
	if lerr != nil {
		writeError(stderr, fmt.Errorf("%w: cannot listen on %q: %v", app.ErrUsage, addr, lerr))
		return exitUsage
	}
	if werr := writeJSON(stdout, map[string]any{"listen": ln.Addr().String()}); werr != nil {
		writeError(stderr, werr)
		return exitCodeFor(werr)
	}
	ports, jobs := withJobPorts(servePorts(st, fl), st, fl)
	return serveExit(server.New(ports).Serve(ctx, ln), jobs, stderr)
}

// serveExit ends one serve once Serve has returned serr. The HTTP result is reported first; then every live job is
// stopped and waited for, on a fresh context bounded by jobShutdownWait, before the caller's deferred store close:
// a job records its end through a store that is still open (the R1b dispatch, decision 4). A job that has not
// stopped by the end of the wait is reported and makes serve exit 1 (internal, as exitCodeFor classifies the
// deadline): it stays accepted, and the next command on its session records it process_lost.
func serveExit(serr error, jobs *app.JobRegistry, stderr *os.File) int {
	code := exitOK
	if serr != nil {
		writeError(stderr, serr)
		code = exitCodeFor(serr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), jobShutdownWait)
	defer cancel()
	if jerr := jobs.Shutdown(ctx); jerr != nil {
		writeError(stderr, fmt.Errorf("job shutdown: %w: %d job(s) did not stop; "+
			"the next command on their sessions records them process_lost", jerr, jobs.InUse()))
		code = exitCodeFor(jerr)
	}
	return code
}

// servePorts maps the app session surface onto the server DTO ports;
// fl carries the invocation's config composition so creation and run
// defaults resolve exactly as the CLI's flags-over-config precedence does.
func servePorts(st *app.Store, fl *flags) server.Ports {
	list := func(ctx context.Context, status string) ([]server.Session, error) {
		rows, err := app.ListSessions(ctx, st, status)
		if err != nil {
			return nil, err
		}
		return serveSessions(rows), nil
	}
	inspect := func(ctx context.Context, id string) (server.Session, []server.Event, error) {
		sess, events, err := app.InspectSession(ctx, st, id)
		if err != nil {
			return server.Session{}, nil, err
		}
		out := make([]server.Event, len(events))
		for i, e := range events {
			out[i] = server.Event{SessionID: e.SessionID, Seq: e.Seq, CreatedAt: e.CreatedAt, Actor: e.Actor,
				Type: e.Type, Payload: json.RawMessage(e.PayloadJSON), PayloadSHA: e.PayloadSHA}
		}
		return serveSession(*sess), out, nil
	}
	closePort := func(ctx context.Context, id string) (server.Session, error) {
		return serveClose(ctx, st, id)
	}
	cancelPort := func(ctx context.Context, id string) (server.Session, error) {
		return serveCancel(ctx, st, id)
	}
	budgetPort := func(ctx context.Context, id string) (server.Budget, error) {
		return serveBudget(ctx, st, id)
	}
	setBudgetPort := func(ctx context.Context, id string, pool int64) (server.Budget, error) {
		return serveSetBudget(ctx, st, id, pool)
	}
	messagePort := func(ctx context.Context, id, sender, body string) (server.Message, error) {
		return serveMessage(ctx, st, id, sender, body)
	}
	return server.Ports{ListSessions: list,
		SessionsPage: func(ctx context.Context, page server.SessionPage) ([]server.Session, error) {
			return serveSessionsPage(ctx, st, page)
		}, InspectSession: inspect,
		CloseSession: closePort, CancelSession: cancelPort, DiagnoseSession: func(ctx context.Context, id string) (server.Diagnosis, error) {
			return serveDiagnose(ctx, st, id, fl.config.Compaction)
		}, BudgetOverview: budgetPort, SetBudgetPool: setBudgetPort,
		SendSteeringMessage: messagePort,
		EventsAfter: func(ctx context.Context, id string, afterSeq int64) ([]server.Event, error) {
			return serveEventsAfter(ctx, st, id, afterSeq)
		}, EventsPage: func(ctx context.Context, id string, afterSeq int64, limit int) ([]server.Event, error) {
			return serveEventsPage(ctx, st, id, afterSeq, limit)
		}, EventsTail: func(ctx context.Context, id, eventType string, n int) ([]server.Event, error) {
			return serveEventsTail(ctx, st, id, eventType, n)
		}, SessionStatus: func(ctx context.Context, id string) (string, error) {
			return serveSessionStatus(ctx, st, id)
		}, RunSession: func(ctx context.Context, id string, opts server.RunOptions) ([]server.Event, error) {
			return serveRun(ctx, st, fl, id, opts)
		}, CreateSession: func(ctx context.Context, req server.CreateRequest) (server.Session, error) {
			return serveCreate(ctx, st, fl, req)
		},
		ValidateSwarm: swarmValidatePort,
		RunSwarm: func(ctx context.Context, parentID, manifestPath string, budget int64) (server.SwarmRun, error) {
			return swarmRunPort(ctx, st, parentID, manifestPath, budget)
		}, ValidateReceipt: receiptPort, ErrCode: app.ErrorCode}
}

// serveClose wires POST /sessions/{id}/close onto app.CloseSession;
// a terminal close surfaces the app error for the shared table.
func serveClose(ctx context.Context, st *app.Store, id string) (server.Session, error) {
	sess, err := app.CloseSession(ctx, st, id)
	if err != nil {
		return server.Session{}, err
	}
	return serveSession(*sess), nil
}

// serveCancel wires POST /sessions/{id}/cancel onto app.CancelSession.
func serveCancel(ctx context.Context, st *app.Store, id string) (server.Session, error) {
	sess, err := app.CancelSession(ctx, st, id)
	if errors.Is(err, app.ErrReservationSettle) && sess != nil { // the cancel committed: return the row with the marker
		return serveSession(*sess), fmt.Errorf("%w: %w", server.ErrReservationUnsettled, err)
	}
	if err != nil {
		return server.Session{}, err
	}
	return serveSession(*sess), nil
}

// serveDiagnose wires GET /sessions/{id}/doctor onto app.DiagnoseSessionWith with
// the loaded compaction settings, as `session doctor` does, so both report the same
// compactions, context window, warnings and hooks.
func serveDiagnose(ctx context.Context, st *app.Store, id string, cfg app.CompactionConfig) (server.Diagnosis, error) {
	d, err := app.DiagnoseSessionWith(ctx, st, id, cfg)
	if err != nil {
		return server.Diagnosis{}, err
	}
	return server.Diagnosis{SessionID: d.SessionID, Status: d.Status, Crashed: d.Crashed,
		RunActivity: d.RunActivity, PendingMessages: d.PendingMessages,
		Reserved: d.Reserved, Pool: d.Pool, Available: d.Available,
		FinishReason: d.FinishReason, Truncated: d.Truncated, Usage: server.DiagnosisUsage{
			InputTokens: d.Usage.Totals.InputTokens, OutputTokens: d.Usage.Totals.OutputTokens,
			CacheReadTokens: d.Usage.Totals.CacheReadTokens, CacheWriteTokens: d.Usage.Totals.CacheWriteTokens,
			TurnsReported: d.Usage.Totals.UsageTurns, TurnsTotal: d.Usage.TurnsTotal,
			LastContextTokens: d.Usage.LastContextTokens},
		Compactions: server.DiagnosisCompactions{Count: d.Compactions.Count, Invalid: d.Compactions.Invalid,
			LastTokensAfter: d.Compactions.LastTokensAfter, SummariesReported: d.Compactions.SummariesReported,
			SummaryInputTokens: d.Compactions.SummaryInputTokens, SummaryOutputTokens: d.Compactions.SummaryOutputTokens},
		ContextWindow: server.DiagnosisWindow{Tokens: d.ContextWindow.Tokens, Source: d.ContextWindow.Source},
		Hooks:         serveDiagnosisHooks(d.Hooks),
		Warnings:      d.Warnings}, nil
}

// serveDiagnosisHooks translates the doctor's hook summary into the server DTO; nil stays nil so a
// log without hook events omits the hooks object over HTTP, as the CLI does.
func serveDiagnosisHooks(h *app.HookStats) *server.DiagnosisHooks {
	if h == nil {
		return nil
	}
	out := &server.DiagnosisHooks{Unmatched: []server.DiagnosisHookInvocation{}, Denials: []server.DiagnosisHookDenial{},
		Failed: h.Failed}
	if h.Loaded != nil {
		loaded := &server.DiagnosisHookLoaded{Scope: h.Loaded.Scope, SetSHA256: h.Loaded.SetSHA256, IDs: h.Loaded.IDs,
			Skipped: []server.DiagnosisHookSkipped{}, Inert: []string{}}
		for _, s := range h.Loaded.Skipped {
			loaded.Skipped = append(loaded.Skipped, server.DiagnosisHookSkipped{ID: s.ID, Reason: s.Reason})
		}
		loaded.Inert = append(loaded.Inert, h.Loaded.Inert...)
		out.Loaded = loaded
	}
	for _, u := range h.Unmatched {
		out.Unmatched = append(out.Unmatched, server.DiagnosisHookInvocation{Point: u.Point, ID: u.ID, Seq: u.Seq})
	}
	for _, dn := range h.Denials {
		out.Denials = append(out.Denials, server.DiagnosisHookDenial{Point: dn.Point, ID: dn.ID, Count: dn.Count, Reason: dn.Reason})
	}
	if h.Outcome != nil {
		out.Outcome = &server.DiagnosisHookOutcome{Code: h.Outcome.Code, ID: h.Outcome.ID, Reason: h.Outcome.Reason}
	}
	return out
}

// serveBudget wires GET /sessions/{id}/budget onto
// app.BudgetOverview; the snapshot stays unwrapped so an unknown
// session keeps its session_not_found mapping.
func serveBudget(ctx context.Context, st *app.Store, id string) (server.Budget, error) {
	snap, err := app.BudgetOverview(ctx, st, id)
	if err != nil {
		return server.Budget{}, err
	}
	return server.Budget{SessionID: id, Reserved: snap.Reserved,
		Pool: snap.Pool, Available: snap.Available}, nil
}

// serveSetBudget anchors the session's shared budget pool through the
// run command's seam: the row is loaded first (ResolveRunBudget takes
// the session), the positive pool anchors it exactly as `run --budget`
// does, and the response reports the updated overview.
func serveSetBudget(ctx context.Context, st *app.Store, id string, pool int64) (server.Budget, error) {
	sess, _, err := app.InspectSession(ctx, st, id)
	if err != nil {
		return server.Budget{}, err
	}
	if _, err := app.ResolveRunBudget(ctx, st, sess, pool); err != nil {
		return server.Budget{}, err
	}
	return serveBudget(ctx, st, id)
}

// serveMessage wires POST /sessions/{id}/message onto
// app.SendSteeringMessage. The app layer wraps every failure —
// unknown sessions and delegation-scope rejections — into ErrUsage,
// so the shared code table answers usage/400 for this endpoint; that
// wrapping is S2 app semantics and stays as-is.
func serveMessage(ctx context.Context, st *app.Store, id, sender, body string) (server.Message, error) {
	msg, err := app.SendSteeringMessage(ctx, st, id, sender, body)
	if err != nil {
		return server.Message{}, err
	}
	return server.Message{ID: msg.ID, SessionID: msg.SessionID, Sender: msg.Sender}, nil
}

// swarmValidatePort wires POST /swarm/validate onto
// app.ValidateSwarmManifest, wrapping failures into ErrUsage exactly
// as the CLI's swarm validate does, so the shared table answers
// usage/400 with the selector's message.
func swarmValidatePort(ctx context.Context, manifestPath string) (server.SwarmValidation, error) {
	m, err := app.ValidateSwarmManifest(manifestPath)
	if err != nil {
		return server.SwarmValidation{}, fmt.Errorf("%w: %v", app.ErrUsage, err)
	}
	return server.SwarmValidation{Name: m.Name, Valid: true}, nil
}

// swarmRunPort wires POST /swarm/run onto the CLI run composition:
// loadRunnableSession resolves the parent (unknown →
// session_not_found, terminal → session_terminal) and app.RunSwarmFile
// anchors the pool for a positive budget, creates the delegated
// children and drives the durable gate run. The app's not-accepted
// error wraps app.ErrSwarmNotAccepted, so it maps through ErrorCode
// onto receipt_invalid (422); the CLI exits 8 for the same class.
func swarmRunPort(ctx context.Context, st *app.Store, parentID, manifestPath string, budget int64) (server.SwarmRun, error) {
	parent, err := loadRunnableSession(ctx, st, parentID)
	if err != nil {
		return server.SwarmRun{}, err
	}
	res, err := app.RunSwarmFile(ctx, st, parent, manifestPath, budget)
	if err != nil {
		return server.SwarmRun{}, err
	}
	children := make([]server.SwarmChild, 0, len(res.Children))
	for _, c := range res.Children {
		children = append(children, server.SwarmChild{Packet: c.PacketID, Session: c.Session.ID,
			Status: c.Session.Status, ParentID: c.Session.ParentID})
	}
	return server.SwarmRun{Manifest: res.Manifest.Name, Admitted: res.Admitted,
		Accepted: res.Gates.Accepted, Children: children}, nil
}

// receiptPort wires POST /receipt/validate onto
// app.ValidateReceiptFile, mirroring the CLI's per-file verdict
// rendering: an invalid receipt is the "invalid" verdict, not an
// error. The error return stays reserved for failures that carry a
// contract code and render through the shared table
// (receipt_invalid → 422).
func receiptPort(ctx context.Context, path string) (server.ReceiptVerdict, error) {
	verdict := "valid"
	if err := app.ValidateReceiptFile(path); err != nil {
		verdict = "invalid"
	}
	return server.ReceiptVerdict{Path: path, Verdict: verdict}, nil
}

// serveSessionsPage maps the server-owned page DTO onto the app port's
// scalar arguments, so the store's page type stays inside app; the rows
// convert exactly as the unbounded list does.
func serveSessionsPage(ctx context.Context, st *app.Store, page server.SessionPage) ([]server.Session, error) {
	rows, err := app.ListSessionsPage(ctx, st, page.Status, page.ParentID, page.AfterID, page.Limit)
	if err != nil {
		return nil, err
	}
	return serveSessions(rows), nil
}

// serveSessions converts app session rows onto the server DTO in the order
// the owning layer returned them; an empty input yields a non-nil empty
// slice, which the route renders as [].
func serveSessions(rows []app.Session) []server.Session {
	out := make([]server.Session, len(rows))
	for i, row := range rows {
		out[i] = serveSession(row)
	}
	return out
}

func serveSession(r app.Session) server.Session {
	return server.Session{ID: r.ID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Status: r.Status,
		Provider: r.Provider, ModelID: r.ModelID, Harness: r.Harness, ConfigSHA: r.ConfigSHA, ParentID: r.ParentID}
}
