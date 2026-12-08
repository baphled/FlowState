package app

import (
	"errors"

	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
)

// Closed error-code set from specs/CLI-AND-API-CONTRACT.md §2; the
// thin cmd adapter renders these verbatim. hook_refused and hook_stop amend the set (ADR-012 D7).
const (
	// CodeUsage marks argument misuse.
	CodeUsage = "usage"
	// CodeConfigInvalid marks configuration or database-open failures.
	CodeConfigInvalid = "config_invalid"
	// CodeInternal marks unexpected internal failures.
	CodeInternal = "internal"
	// CodeSessionTerminal marks operations on finished sessions.
	CodeSessionTerminal = "session_terminal"
	// CodeSessionMissing marks unknown session ids.
	CodeSessionMissing = "session_not_found"
	// CodeReplayMismatch marks hash or seq verification failures.
	CodeReplayMismatch = "replay_mismatch"
	// CodeBudgetExceeded marks budget-cap stops.
	CodeBudgetExceeded = "budget_exceeded"
	// CodeSessionCancelled marks cancellation by a signal, a client
	// disconnect or a server shutdown.
	CodeSessionCancelled = "session_cancelled"
	// CodeReceiptInvalid marks receipts failing schema validation.
	CodeReceiptInvalid = "receipt_invalid"
	// CodeMaxTurns marks a run that used all its turns while still asking for tools.
	CodeMaxTurns = "max_turns"
	// CodeSkillRequired marks a run that ended with a required skill still not loaded: a text-only turn
	// after the one reminder ADR-013 D10 gives, or a text-only last permitted turn (skill_required, not
	// max_turns). A failed-terminal limit code like max_turns: exit 5, HTTP 409. The
	// reminder turn (skillload.go) is its only producer.
	CodeSkillRequired = "skill_required"
	// CodeOutputTruncated marks a run whose model finished `length` with no complete tool call,
	// again after one retry with a doubled output cap (a limit failure, like max_turns).
	CodeOutputTruncated = "output_truncated"
	// CodeHookRefused marks a run refused by a user.prompt hook before any provider request
	// (ADR-012 D7; exit 2 like usage, HTTP 422; ADR-012 amends the contract as ADR-011 D11 did).
	CodeHookRefused = "hook_refused"
	// CodeHookStop marks a run stopped by a turn.after hook (ADR-012 D7; exit 5, HTTP 409).
	CodeHookStop = "hook_stop"
	// CodeProvider marks provider failures.
	CodeProvider = "provider_error"
	// CodeSessionBusy marks a lease refused at acquire: the session is held by a live
	// or unjudgeable holder (store.ErrSessionBusy, *CompactLeaseHeld, ErrLeaseLive).
	// A lease taken from a running holder mid-run (ErrExecLoopFenced) is not this code.
	CodeSessionBusy = "session_busy"
	// CodeJobNotFound marks a job ID the path session's log does not record, a job of another session included; HTTP 404.
	CodeJobNotFound = "job_not_found"
	// CodeCommandConflict marks a command_id already accepted with a different payload digest; HTTP 409.
	CodeCommandConflict = "command_conflict"
	// CodeJobCapReached marks the serve-wide cap of concurrent jobs reached: a retryable refusal, HTTP 429.
	CodeJobCapReached = "job_cap_reached"
)

// ErrConfigInvalid marks configuration or database-open failures
// (code config_invalid, exit 4 per CLI-AND-API-CONTRACT §1).
var ErrConfigInvalid = errors.New("config_invalid")

// ErrUsage marks argument misuse (code usage, exit 2 per
// CLI-AND-API-CONTRACT §1); the session domain sentinel is aliased so
// cmd depends only on app.
var ErrUsage = session.ErrUsage

// ErrBudgetExceeded marks budget-cap stops (code budget_exceeded,
// exit 5 per CLI-AND-API-CONTRACT §1).
var ErrBudgetExceeded = errors.New("budget_exceeded")

// ErrSessionCancelled marks cancellation by SIGINT, SIGTERM, SIGHUP, a
// client disconnect or a shutdown (code session_cancelled, exit 130).
var ErrSessionCancelled = errors.New("session_cancelled")

// ErrOutputTruncated reports a turn the output cap cut off twice with no complete tool call (code
// output_truncated, exit 5, HTTP 409): the loop retried once with an escalated cap, or the cap was
// already at the model's ceiling. The run ends failed; the cut-off text stays in the result.
var ErrOutputTruncated = errors.New("output_truncated")

// ErrHookRefused reports a run a user.prompt hook refused (code hook_refused, exit 2, HTTP 422). The
// error names the hook id; nothing produces it until ADR-012 packet 4a.
var ErrHookRefused = errors.New("hook_refused")

// ErrHookStop reports a run a turn.after hook stopped (code hook_stop, exit 5, HTTP 409). A root run
// is paused with reason hook_stop, a child failed, a swarm coordinator's swarm failed (fireTurnAfter).
var ErrHookStop = errors.New("hook_stop")

// ErrSkillRequired reports a run that ended with a required skill still not loaded after the reminder turn
// ADR-013 D10 gives (code skill_required, exit 5, HTTP 409): the session fails, a child fails with the
// reason skill_required, and a text-only last permitted turn fails this way rather than max_turns.
// The reminder turn (skillload.go) is its only producer.
var ErrSkillRequired = errors.New("skill_required")

// ErrorCode maps any error onto the closed error-code set of the
// CLI-and-API contract so the thin cmd adapter needs no direct
// session or store knowledge.
func ErrorCode(err error) string {
	// Precedence: usage and config_invalid, then the limit codes (limitCode), then the hook codes. Packets 4a
	// and 4a2 must not wrap a hook error with ErrProvider or ErrSessionCancelled: finishRun checks cancel, budget,
	// usage and provider before exitCodeFor, so such a wrap exits 3 or 130, not 2 or 5.
	limit := limitCode(err)
	switch {
	case errors.Is(err, session.ErrUsage):
		return CodeUsage
	case errors.Is(err, ErrConfigInvalid):
		return CodeConfigInvalid
	case limit != "":
		return limit
	case errors.Is(err, ErrHookRefused):
		return CodeHookRefused
	case errors.Is(err, ErrHookStop):
		return CodeHookStop
	case errors.Is(err, ErrSessionCancelled):
		return CodeSessionCancelled
	case errors.Is(err, ErrSwarmNotAccepted):
		return CodeReceiptInvalid
	case errors.Is(err, session.ErrTerminal):
		return CodeSessionTerminal
	case isLeaseRefusal(err):
		return CodeSessionBusy
	case errors.Is(err, store.ErrUnknownSession):
		return CodeSessionMissing
	case refusalCode(err) != "":
		return refusalCode(err)
	case errors.Is(err, store.ErrHashMismatch), errors.Is(err, store.ErrSeqGap), errors.Is(err, ErrInvalidCompaction):
		return CodeReplayMismatch
	case errors.Is(err, ErrProvider):
		return CodeProvider
	default:
		return CodeInternal
	}
}

// limitCode reports the code of a limit failure in their order of precedence: budget_exceeded,
// skill_required, max_turns, output_truncated; empty when err is none of them. skill_required outranks
// max_turns: a text-only last permitted turn fails skill_required, not max_turns (ADR-013 D10), whichever
// order packet 5c joins the two in. A budget stop outranks skill_required: that stop is paused and
// resumable, so the requirement can yet be met.
func limitCode(err error) string {
	switch {
	case errors.Is(err, ErrBudgetExceeded):
		return CodeBudgetExceeded
	case errors.Is(err, ErrSkillRequired):
		return CodeSkillRequired
	case errors.Is(err, ErrMaxTurns):
		return CodeMaxTurns
	case errors.Is(err, ErrOutputTruncated):
		return CodeOutputTruncated
	}
	return ""
}

// isLeaseRefusal reports a lease refused at acquire, or an unlock refused because the holder is
// alive. ErrExecLoopFenced alone is not one: it also reports a lease taken from this run mid-run,
// which keeps code internal; a compaction refusal matches it too, so it is tested by type.
func isLeaseRefusal(err error) bool {
	var held *CompactLeaseHeld
	return errors.Is(err, store.ErrSessionBusy) || errors.Is(err, ErrLeaseLive) || errors.As(err, &held)
}
