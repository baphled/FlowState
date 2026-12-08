package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// secretBodyKeyPattern matches credential-looking request keys,
// mirroring the CLI config scan so the same key names are rejected
// in serve bodies (secrets are environment-only).
var secretBodyKeyPattern = regexp.MustCompile(`(?i)key|token|secret|password`)

// createHandler answers POST /sessions {"provider","model","task"}
// with the created row in the session-new wire shape.
// Empty provider/model defer to the port's serve-config defaults, a
// missing task is usage, and secret-looking body keys are rejected
// with 400 (the body is client input, unlike the config document).
func (s *Server) createHandler(w http.ResponseWriter, r *http.Request) {
	var data []byte
	if r.Body != nil { // absent only on a request built without one; then the body is empty
		var rerr error
		if data, rerr = io.ReadAll(r.Body); rerr != nil {
			s.badBody(w, rerr, "invalid create body")
			return
		}
	}
	var raw any
	if uerr := decodeStrict(bytes.NewReader(data), &raw); uerr != nil {
		s.badBody(w, uerr, "invalid create body")
		return
	}
	if serr := rejectSecretBodyKeys(raw); serr != nil {
		s.writeErrorStatus(w, http.StatusBadRequest, "usage", serr.Error())
		return
	}
	var body createBody
	if derr := decodeStrict(bytes.NewReader(data), &body); derr != nil {
		s.badBody(w, derr, "invalid create body")
		return
	}
	if strings.TrimSpace(body.Task) == "" {
		s.writeErrorStatus(w, http.StatusBadRequest, "usage", "task is required")
		return
	}
	sess, err := s.ports.CreateSession(writeContext(r), CreateRequest(body))
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, sessionNewBody{ID: sess.ID, Status: sess.Status, ParentID: sess.ParentID})
}

// rejectSecretBodyKeys walks a decoded request body and rejects any
// object key that looks like a credential at any depth, mirroring the
// CLI config secret scan's rule for the serve surface.
func rejectSecretBodyKeys(v any) error {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if secretBodyKeyPattern.MatchString(k) {
				return fmt.Errorf("body key %q looks like a secret; secrets must come from the environment", k)
			}
			if err := rejectSecretBodyKeys(child); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range t {
			if err := rejectSecretBodyKeys(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// closeHandler answers POST /sessions/{id}/close with the closed
// session row. Closing is not idempotent by contract: closing an
// already-closed/terminal session surfaces the app's session_terminal
// error, which the shared code table maps onto 409.
func (s *Server) closeHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, err := s.ports.CloseSession(writeContext(r), id)
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.writeJSON(w, http.StatusOK, sessionWire(sess))
	}
}

// cancelHandler answers POST /sessions/{id}/cancel. With no body, or an
// empty JSON object, it cancels the whole session and answers the
// cancelled session row. As with close, cancelling a terminal session
// surfaces session_terminal → 409 rather than a second terminal
// transition. When the cancel committed but settling the budget
// reservation failed (the port wraps ErrReservationUnsettled) the answer
// stays 500 but carries the stable code reservation_unsettled and the
// session's id and status. Those come from the row the port returned,
// never from a constant: a port that reports the marker without a
// cancelled row gets the plain error answer. A JSON body naming a job_id
// cancels that job of the session instead and answers the session row
// (see cancelTarget); any other body is 400 usage and cancels nothing.
func (s *Server) cancelHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jobID, ok := s.cancelTarget(w, r)
		if !ok {
			return
		}
		if jobID != "" {
			s.cancelJob(w, r, id, jobID)
			return
		}
		sess, err := s.ports.CancelSession(writeContext(r), id)
		if errors.Is(err, ErrReservationUnsettled) && sess.ID == id && sess.Status == "cancelled" {
			s.writeJSON(w, statusFor("reservation_unsettled"), apiError{Code: "reservation_unsettled",
				Message: err.Error(), Session: &sessionState{ID: sess.ID, Status: sess.Status}})
			return
		}
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.writeJSON(w, http.StatusOK, sessionWire(sess))
	}
}

// doctorHandler answers GET /sessions/{id}/doctor with the read-only
// diagnosis in the session-doctor wire shape (schemas/cli.json key
// session-doctor, shared with the CLI doctor output).
func (s *Server) doctorHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, err := s.ports.DiagnoseSession(r.Context(), id)
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.writeJSON(w, http.StatusOK, diagnosisWire(d))
	}
}

// diagnosisWire translates the diagnosis DTO into its wire object; a nil
// pool renders budget_pool/available as JSON null, and no hooks renders no
// hooks object.
func diagnosisWire(d Diagnosis) diagnosisBody {
	body := diagnosisBody{SessionID: d.SessionID, Status: d.Status, Crashed: d.Crashed,
		RunActivity: d.RunActivity, PendingMessages: d.PendingMessages, Reserved: d.Reserved,
		BudgetPool: d.Pool, Available: d.Available, FinishReason: d.FinishReason, Truncated: d.Truncated,
		Usage: usageWire(d.Usage), Compactions: compactionsWire(d.Compactions),
		ContextWindow: windowWire(d.ContextWindow), Warnings: d.Warnings}
	if d.Hooks != nil {
		body.Hooks = hooksWire(d.Hooks)
	}
	return body
}

// hooksWire renders the hooks object of the session-doctor item; loaded stays null
// without a hooks.loaded, the lists are never null and the outcome is omitted
// when no hook stopped or refused the run.
func hooksWire(h *DiagnosisHooks) *hooksBody {
	out := &hooksBody{Unmatched: []hookInvocationBody{}, Denials: []hookDenialBody{}, Failed: h.Failed}
	if h.Loaded != nil {
		loaded := &hookLoadedBody{Scope: h.Loaded.Scope, SetSHA256: h.Loaded.SetSHA256,
			IDs: h.Loaded.IDs, Skipped: []hookSkippedBody{}, Inert: []string{}}
		if loaded.IDs == nil {
			loaded.IDs = map[string][]string{}
		}
		for _, s := range h.Loaded.Skipped {
			loaded.Skipped = append(loaded.Skipped, hookSkippedBody(s))
		}
		loaded.Inert = append(loaded.Inert, h.Loaded.Inert...)
		out.Loaded = loaded
	}
	for _, u := range h.Unmatched {
		out.Unmatched = append(out.Unmatched, hookInvocationBody(u))
	}
	for _, dn := range h.Denials {
		out.Denials = append(out.Denials, hookDenialBody(dn))
	}
	if h.Outcome != nil {
		out.Outcome = &hookOutcomeBody{Code: h.Outcome.Code, ID: h.Outcome.ID, Reason: h.Outcome.Reason}
	}
	return out
}

// compactionsWire renders the compactions object; the summary totals are null
// until a compaction reported usage.
func compactionsWire(c DiagnosisCompactions) compactionsBody {
	out := compactionsBody{Count: c.Count, Invalid: c.Invalid, LastTokensAfter: c.LastTokensAfter,
		SummariesReported: c.SummariesReported}
	if c.SummariesReported > 0 {
		out.SummaryInputTokens, out.SummaryOutputTokens = &c.SummaryInputTokens, &c.SummaryOutputTokens
	}
	return out
}

// windowWire renders the context_window object; an unknown window is null,
// never 0.
func windowWire(w DiagnosisWindow) windowBody {
	if w.Tokens == 0 {
		return windowBody{Source: w.Source}
	}
	return windowBody{Tokens: &w.Tokens, Source: w.Source}
}

// usageWire renders the usage object; totals are null while no turn reported.
func usageWire(u DiagnosisUsage) usageBody {
	out := usageBody{TurnsReported: u.TurnsReported, TurnsTotal: u.TurnsTotal}
	if u.TurnsReported > 0 {
		out.InputTokens, out.OutputTokens = &u.InputTokens, &u.OutputTokens
		out.CacheReadTokens, out.CacheWriteTokens = &u.CacheReadTokens, &u.CacheWriteTokens
		out.LastContextTokens = &u.LastContextTokens
	}
	return out
}

// runWriteWindow extends the run route's write deadline for one
// synchronous turn, which can outlive the global 30s WriteTimeout.
const runWriteWindow = 10 * time.Minute

// runMaxTurnsLimit is the largest max_turns a run body may carry; it
// equals the CLI --max-turns bound.
const runMaxTurnsLimit = 1000

// runHandler answers POST /sessions/{id}/run: one synchronous
// provider turn behind the run port, mirroring `session run <id>`
// including the detect-crash → recover → resume-pause preamble, with
// the projected event log answered as the session-events array. The
// optional body {"budget":N,"max_tokens":N,"max_turns":N} mirrors the CLI
// flags (an empty body means no options; unknown fields are usage);
// negative values, or a max_turns above 1000, are usage. Failure classes ride the shared code table
// (provider 502, budget stop 409, terminal 409). The run's
// EventWriter holds no connection across the turn, so polls proceed.
func (s *Server) runHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req runRequest
		if err := decodeStrict(r.Body, &req); err != nil && !errors.Is(err, io.EOF) {
			s.badBody(w, err, "invalid run body")
			return
		}
		if req.Budget < 0 || req.MaxTokens < 0 {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", "budget and max_tokens must not be negative")
			return
		}
		if req.MaxTurns < 0 || req.MaxTurns > runMaxTurnsLimit {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", "max_turns must be from 1 to 1000")
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(runWriteWindow))
		ctx, release := runContext(r)
		defer release()
		events, err := s.ports.RunSession(ctx, id, RunOptions(req))
		if err != nil {
			s.writeError(w, err)
			return
		}
		items := make([]eventItem, len(events))
		for i, e := range events {
			items[i] = eventWire(e)
		}
		s.writeJSON(w, http.StatusOK, items)
	}
}
