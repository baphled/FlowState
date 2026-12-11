package server

import (
	"context"
	"encoding/json"
	"time"
)

// Ports is the narrow app surface serve may call; DTOs are server-owned.
// The three job ports may be left nil by a composition root that wires no
// job registry (serve does until PLAN-RUN-001 R1c.2); their routes then
// answer 500 internal "job port not wired".
type Ports struct {
	// ListSessions returns sessions, optionally filtered by status.
	ListSessions func(ctx context.Context, status string) ([]Session, error)
	// SessionsPage returns one filtered, cursor-ordered, bounded page of
	// sessions in list order (see SessionPage); the route validates the
	// limit against its cap. An unknown cursor or status keeps usage and an
	// unknown parent is an empty page, never nil; ListSessions stays the
	// unbounded legacy read.
	SessionsPage func(ctx context.Context, page SessionPage) ([]Session, error)
	// InspectSession returns one session and its ordered event log.
	InspectSession func(ctx context.Context, id string) (Session, []Event, error)
	// CloseSession closes a session and returns the closed row.
	CloseSession func(ctx context.Context, id string) (Session, error)
	// CancelSession cancels a session and returns the cancelled row.
	CancelSession func(ctx context.Context, id string) (Session, error)
	// DiagnoseSession returns one session's read-only diagnosis.
	DiagnoseSession func(ctx context.Context, id string) (Diagnosis, error)
	// BudgetOverview returns one session's budget overview.
	BudgetOverview func(ctx context.Context, id string) (Budget, error)
	// SetBudgetPool anchors the session's shared budget pool at a
	// positive total and returns the updated overview.
	SetBudgetPool func(ctx context.Context, id string, pool int64) (Budget, error)
	// SendSteeringMessage records one steering directive addressed to
	// the session and returns the stored message.
	SendSteeringMessage func(ctx context.Context, id, sender, body string) (Message, error)
	// ValidateSwarm validates one swarm manifest file without
	// executing it; validation failures surface the app error.
	ValidateSwarm func(ctx context.Context, manifestPath string) (SwarmValidation, error)
	// RunSwarm executes one configured swarm on behalf of a parent
	// session with the caller's budget total and returns the run
	// result; parent, manifest, budget and gate failures surface the
	// app error for the shared code table.
	RunSwarm func(ctx context.Context, parentID, manifestPath string, budget int64) (SwarmRun, error)
	// ValidateReceipt validates one receipt file and reports its
	// verdict; the verdict mirrors the CLI's per-file line, so an
	// invalid receipt is a verdict, not an error.
	ValidateReceipt func(ctx context.Context, path string) (ReceiptVerdict, error)
	// EventsAfter returns committed events with seq > afterSeq,
	// ordered by seq. SessionStatus returns the current status; the
	// SSE stream polls it for the terminal end states.
	EventsAfter   func(ctx context.Context, id string, afterSeq int64) ([]Event, error)
	SessionStatus func(ctx context.Context, id string) (string, error)
	// EventsPage returns at most limit committed events with seq >
	// afterSeq, ordered by seq, bounded in SQL; the route validates the
	// limit against its cap. An unknown id keeps session_not_found and a
	// page past the last seq is empty, never nil.
	EventsPage func(ctx context.Context, id string, afterSeq int64, limit int) ([]Event, error)
	// EventsTail returns a session's last n committed events in seq order,
	// only those of eventType when it is non-empty; the route validates n
	// against its cap and the type against its name rule. Optional: an
	// unwired port answers the tail query 400 usage. An unknown id keeps
	// session_not_found, as EventsPage does.
	EventsTail func(ctx context.Context, id, eventType string, n int) ([]Event, error)
	// RunSession runs one bounded provider turn synchronously and
	// returns the projected event log; the run preamble (crash
	// recovery, resume, steering drain, budget) is owned by the
	// port, mirroring `session run <id>`. CreateSession creates one
	// session; empty Provider/Model defer to the serve config.
	RunSession    func(ctx context.Context, id string, opts RunOptions) ([]Event, error)
	CreateSession func(ctx context.Context, req CreateRequest) (Session, error)
	// StartJob accepts cmd on the path session as a durable job and returns
	// its record, or the prior job of a command_id repeated with the same
	// payload. An invalid command, an unknown, terminal or busy session, a
	// conflicting command_id and the serve-wide cap surface the app error
	// for the shared code table. The job outlives the request: ctx only
	// bounds this call, never the job.
	StartJob func(ctx context.Context, id string, cmd JobCommand) (Job, error)
	// SessionJobs returns the jobs recorded in the session's event log,
	// oldest first and never nil; an unknown session keeps
	// session_not_found.
	SessionJobs func(ctx context.Context, id string) ([]Job, error)
	// CancelJob ends the session's live job jobID and returns the session
	// row read once its end is recorded. A job of another session, an
	// unknown ID and a job of this session that is not running are alike
	// job_not_found, and nothing is touched. A registry that is shutting
	// down answers an error wrapping ErrServeClosing.
	CancelJob func(ctx context.Context, id, jobID string) (Session, error)
	// ErrCode maps an error onto the closed contract code set.
	ErrCode func(err error) string
}

// Session is the session DTO; wire field names live in sessions.go.
type Session struct {
	ID        string
	CreatedAt time.Time
	UpdatedAt time.Time
	Status    string
	Provider  string
	ModelID   string
	Harness   string
	ConfigSHA string
	ParentID  string
}

// SessionPage is the server-owned page request for Ports.SessionsPage:
// Status and ParentID filter exactly (empty = no filter), AfterID is the
// session id whose position in list order the page continues after, and
// Limit bounds the page (0 = unbounded). The store's page type stays behind
// the app port's scalar arguments; serve maps this DTO onto them.
type SessionPage struct {
	Status   string
	ParentID string
	AfterID  string
	Limit    int
}

// Event is the event DTO; Payload is the stored canonical JSON object.
type Event struct {
	SessionID  string
	Seq        int64
	CreatedAt  time.Time
	Actor      string
	Type       string
	Payload    json.RawMessage
	PayloadSHA string
}

// Diagnosis is the doctor DTO mirroring the session-doctor wire shape
// (schemas/cli.json): Pool and Available are nil without a budget pool;
// FinishReason is empty and Truncated false when no finish reason was
// recorded, and both are then omitted from the wire body.
type Diagnosis struct {
	SessionID       string
	Status          string
	Crashed         bool
	RunActivity     bool
	PendingMessages int
	Reserved        int64
	Pool            *int64
	Available       *int64
	FinishReason    string
	Truncated       bool
	Usage           DiagnosisUsage
	Compactions     DiagnosisCompactions
	ContextWindow   DiagnosisWindow
	// Hooks summarises the log's hook events (ADR-012); nil when the log holds none, and then the wire
	// body omits the hooks object.
	Hooks *DiagnosisHooks
	// Warnings are the diagnosis notes; the wire field is omitted when empty.
	Warnings []string
}

// DiagnosisHooks is the doctor's lifecycle hook summary (ADR-012), mirroring the hooks object of the
// session-doctor wire shape. Loaded is nil when the log records no hooks.loaded (a child, a swarm run)
// and renders as JSON null; Outcome is nil when no hook stopped or refused the run and is then omitted.
// Ids and reasons arrive stripped of control characters and bounded from the owning layer.
type DiagnosisHooks struct {
	Loaded    *DiagnosisHookLoaded
	Unmatched []DiagnosisHookInvocation
	Denials   []DiagnosisHookDenial
	Failed    int64
	Outcome   *DiagnosisHookOutcome
}

// DiagnosisHookLoaded is the last hooks.loaded of the log.
type DiagnosisHookLoaded struct {
	Scope     string
	SetSHA256 string
	// IDs groups the hook ids by source (user, project, a profile).
	IDs     map[string][]string
	Skipped []DiagnosisHookSkipped
	Inert   []string
}

// DiagnosisHookSkipped is one skipped hooks.loaded entry: a hook id and why.
type DiagnosisHookSkipped struct {
	ID     string
	Reason string
}

// DiagnosisHookInvocation is one hook.invoked the log holds without a result.
type DiagnosisHookInvocation struct {
	Point string
	ID    string
	Seq   int64
}

// DiagnosisHookDenial is one hook's denials: the count and the last reason (empty renders as omitted).
type DiagnosisHookDenial struct {
	Point  string
	ID     string
	Count  int64
	Reason string
}

// DiagnosisHookOutcome is the last stop or refusal a hook recorded: Code is hook_stop or hook_refused.
type DiagnosisHookOutcome struct {
	Code   string
	ID     string
	Reason string
}

// DiagnosisCompactions is what the event log records about context
// compactions. LastTokensAfter is nil without a compaction and renders as
// JSON null; the summary totals render as null while SummariesReported is 0.
type DiagnosisCompactions struct {
	Count               int64
	Invalid             int64
	LastTokensAfter     *int64
	SummariesReported   int64
	SummaryInputTokens  int64
	SummaryOutputTokens int64
}

// DiagnosisWindow is the resolved context window. Tokens is 0 when the window
// is unknown and renders as JSON null, never 0; Source is one of profile,
// config, table or unknown.
type DiagnosisWindow struct {
	Tokens int
	Source string
}

// DiagnosisUsage is the provider usage the event log records. The totals and
// LastContextTokens are rendered as JSON null while TurnsReported is 0: not
// reported is never read as zero tokens used.
type DiagnosisUsage struct {
	InputTokens       int64
	OutputTokens      int64
	CacheReadTokens   int64
	CacheWriteTokens  int64
	TurnsReported     int64
	TurnsTotal        int64
	LastContextTokens int64
}

// Message is the steering-message DTO mirroring the CLI message
// output (wire fields id/session_id/sender).
type Message struct {
	ID        string
	SessionID string
	Sender    string
}

// Budget is the budget-overview DTO mirroring the CLI budget output
// (wire fields session_id/reserved/budget_pool/available); Pool and
// Available are nil without a declared pool.
type Budget struct {
	SessionID string
	Reserved  int64
	Pool      *int64
	Available *int64
}

// SwarmValidation is the swarm-validate DTO mirroring the CLI swarm
// validate output (wire fields name/valid); Valid is true on every
// success body because a validation failure surfaces as an error
// through the shared code table instead.
type SwarmValidation struct {
	Name  string
	Valid bool
}

// SwarmChild is one delegated child row of a swarm run, mirroring
// the CLI swarm run child item (wire fields packet/session/status/
// parent_id).
type SwarmChild struct {
	Packet   string
	Session  string
	Status   string
	ParentID string
}

// SwarmRun is the swarm-run DTO mirroring the CLI swarm run output
// (wire fields manifest/admitted/accepted/children).
type SwarmRun struct {
	Manifest string
	Admitted []string
	Accepted bool
	Children []SwarmChild
}

// ReceiptVerdict is the receipt-validate DTO mirroring the CLI
// receipt validate per-file output (wire fields path/verdict; the
// verdict is "valid" or "invalid").
type ReceiptVerdict struct {
	Path    string
	Verdict string
}

// RunOptions carries the optional run request body onto the run
// port, mirroring the CLI --budget/--max-tokens/--max-turns flags; zero values
// mean unset exactly as omitted flags do.
type RunOptions struct {
	Budget    int64
	MaxTokens int64
	MaxTurns  int64
}

// CreateRequest carries the POST /sessions body onto the create
// port; empty Provider/Model defer to the serve config defaults.
type CreateRequest struct {
	Provider string
	Model    string
	Task     string
}

// JobCommand carries the POST /sessions/{id}/jobs body onto the start
// port as the transport strictly decodes it. A missing optional member
// is the zero value, which the payload digest treats as absent. The
// bounds of schemas/http.json session-job-request (a command_id of 1 to
// 128 characters of [A-Za-z0-9._:-], a message of at most 65536
// characters, non-negative limits and a max_turns of at most 1000) are
// the port's to enforce as usage errors.
type JobCommand struct {
	CommandID string `json:"command_id"`
	Message   string `json:"message"`
	Budget    int64  `json:"budget"`
	MaxTokens int64  `json:"max_tokens"`
	MaxTurns  int64  `json:"max_turns"`
	// Swarm, when set, runs the manifest swarm as the job; it is exclusive with Message.
	Swarm *SwarmJobCommand `json:"swarm,omitempty"`
}

// SwarmJobCommand is the swarm member of a job command: an absolute manifest path and the parent's budget pool.
type SwarmJobCommand struct {
	Path   string `json:"path"`
	Budget int64  `json:"budget"`
}

// Job is the job DTO mirroring the session-job wire shape: JobID is
// generated by the server and differs from the session id, State is the
// state the session's event log records, and Cursor is the seq of the
// job.accepted event, the position the job is observed from.
type Job struct {
	JobID     string
	SessionID string
	CommandID string
	State     string
	Cursor    int64
}

// Server renders the serve surface (reads, session writes, turn runs) over Ports.
type Server struct {
	ports Ports
	token string
}

type apiError struct {
	Code    string        `json:"code"`
	Message string        `json:"message"`
	Session *sessionState `json:"session,omitempty"`
}

// sessionState names a session's status inside an error body, so a client
// can tell a partly failed operation from one that did nothing.
type sessionState struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// sessionItem mirrors the CLI session-list item field-for-field.
type sessionItem struct {
	ID           string `json:"id"`
	CreatedAtUTC string `json:"created_at_utc"`
	UpdatedAtUTC string `json:"updated_at_utc"`
	Status       string `json:"status"`
	Provider     string `json:"provider"`
	ModelID      string `json:"model_id"`
	Harness      string `json:"harness"`
	ConfigSHA    string `json:"config_sha256"`
	ParentID     string `json:"parent_id"`
}

// eventItem mirrors the CLI session-events item field-for-field.
type eventItem struct {
	SessionID    string          `json:"session_id"`
	Seq          int64           `json:"seq"`
	CreatedAtUTC string          `json:"created_at_utc"`
	Actor        string          `json:"actor"`
	Type         string          `json:"type"`
	Payload      json.RawMessage `json:"payload"`
	PayloadSHA   string          `json:"payload_sha256"`
}

type inspectBody struct {
	sessionItem
	Events []eventItem `json:"events"`
}

// budgetBody mirrors the CLI budget output field-for-field; a nil
// pool renders budget_pool/available as JSON null, as the CLI does.
type budgetBody struct {
	SessionID  string `json:"session_id"`
	Reserved   int64  `json:"reserved"`
	BudgetPool *int64 `json:"budget_pool"`
	Available  *int64 `json:"available"`
}

// messageBody mirrors the CLI message output field-for-field.
type messageBody struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Sender    string `json:"sender"`
}

// jobBody mirrors the session-job wire shape field for field
// (schemas/http.json key session-job, one item of session-jobs).
type jobBody struct {
	JobID     string `json:"job_id"`
	SessionID string `json:"session_id"`
	CommandID string `json:"command_id"`
	State     string `json:"state"`
	Cursor    int64  `json:"cursor"`
}

// budgetRequest is the POST /sessions/{id}/budget body; Pool is a
// pointer so a missing pool field is distinguishable from zero.
type budgetRequest struct {
	Pool *int64 `json:"pool"`
}

// messageRequest is the POST /sessions/{id}/message body.
type messageRequest struct {
	From string `json:"from"`
	Body string `json:"body"`
}

// pathRequest is the POST body for the path-based endpoints
// (/swarm/validate, /receipt/validate), mirroring the CLI surface
// that names one operator-local file.
type pathRequest struct {
	Path string `json:"path"`
}

// swarmRunRequest is the POST /swarm/run body; Budget is a pointer
// so a missing budget is distinguishable from zero.
type swarmRunRequest struct {
	Parent string `json:"parent"`
	Path   string `json:"path"`
	Budget *int64 `json:"budget"`
}

// swarmValidationBody mirrors the CLI swarm validate output
// field-for-field (schemas/cli.json key swarm-validate).
type swarmValidationBody struct {
	Name  string `json:"name"`
	Valid bool   `json:"valid"`
}

// swarmChildBody mirrors the CLI swarm run child item
// field-for-field.
type swarmChildBody struct {
	Packet   string `json:"packet"`
	Session  string `json:"session"`
	Status   string `json:"status"`
	ParentID string `json:"parent_id"`
}

// swarmRunBody mirrors the CLI swarm run output field-for-field
// (schemas/cli.json key swarm-run).
type swarmRunBody struct {
	Manifest string           `json:"manifest"`
	Admitted []string         `json:"admitted"`
	Accepted bool             `json:"accepted"`
	Children []swarmChildBody `json:"children"`
}

// receiptVerdictBody mirrors the CLI receipt validate per-file
// output field-for-field (schemas/cli.json key receipt-validate).
type receiptVerdictBody struct {
	Path    string `json:"path"`
	Verdict string `json:"verdict"`
}

// runRequest is the optional POST /sessions/{id}/run body mirroring
// the CLI run flags; a missing field decodes as the unset zero value.
type runRequest struct {
	Budget    int64 `json:"budget"`
	MaxTokens int64 `json:"max_tokens"`
	MaxTurns  int64 `json:"max_turns"`
}

// createBody is the POST /sessions request body; empty provider and
// model fall back to the serve config defaults inside the port.
type createBody struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Task     string `json:"task"`
}

// sessionNewBody mirrors the CLI session-new wire shape
// (schemas/cli.json key session-new, shared with `session new`).
type sessionNewBody struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	ParentID string `json:"parent_id"`
}

// streamStatusBody is the terminal status frame that closes an SSE
// follow stream after the last committed event frame.
type streamStatusBody struct {
	SessionID string `json:"session_id"`
	Status    string `json:"status"`
}

// diagnosisBody mirrors the session-doctor item field-for-field; a nil
// pool renders budget_pool/available as JSON null, as the CLI does.
type diagnosisBody struct {
	SessionID       string          `json:"session_id"`
	Status          string          `json:"status"`
	Crashed         bool            `json:"crashed"`
	RunActivity     bool            `json:"run_activity"`
	PendingMessages int             `json:"pending_messages"`
	Reserved        int64           `json:"reserved"`
	BudgetPool      *int64          `json:"budget_pool"`
	Available       *int64          `json:"available"`
	FinishReason    string          `json:"finish_reason,omitempty"`
	Truncated       bool            `json:"truncated,omitempty"`
	Usage           usageBody       `json:"usage"`
	Compactions     compactionsBody `json:"compactions"`
	ContextWindow   windowBody      `json:"context_window"`
	Hooks           *hooksBody      `json:"hooks,omitempty"`
	Warnings        []string        `json:"warnings,omitempty"`
}

// hooksBody is the hooks object of the session-doctor item (ADR-012), as the CLI renders it: loaded
// is null when the log records no hooks.loaded; the lists are never null; outcome and an empty denial
// reason are omitted.
type hooksBody struct {
	Loaded    *hookLoadedBody      `json:"loaded"`
	Unmatched []hookInvocationBody `json:"unmatched"`
	Denials   []hookDenialBody     `json:"denials"`
	Failed    int64                `json:"failed"`
	Outcome   *hookOutcomeBody     `json:"outcome,omitempty"`
}

// hookLoadedBody is the hooks.loaded summary of the hooks object.
type hookLoadedBody struct {
	Scope     string              `json:"scope"`
	SetSHA256 string              `json:"set_sha256"`
	IDs       map[string][]string `json:"ids"`
	Skipped   []hookSkippedBody   `json:"skipped"`
	Inert     []string            `json:"inert"`
}

// hookSkippedBody is one skipped hooks.loaded entry.
type hookSkippedBody struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// hookInvocationBody is one unmatched hook.invoked.
type hookInvocationBody struct {
	Point string `json:"point"`
	ID    string `json:"id"`
	Seq   int64  `json:"seq"`
}

// hookDenialBody is one denying hook; an empty reason is omitted.
type hookDenialBody struct {
	Point  string `json:"point"`
	ID     string `json:"id"`
	Count  int64  `json:"count"`
	Reason string `json:"reason,omitempty"`
}

// hookOutcomeBody is the last stop or refusal a hook recorded; an empty reason is omitted.
type hookOutcomeBody struct {
	Code   string `json:"code"`
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
}

// compactionsBody is the compactions object of the session-doctor item; the
// pointers are nil (JSON null) as the CLI renders them.
type compactionsBody struct {
	Count               int64  `json:"count"`
	Invalid             int64  `json:"invalid"`
	LastTokensAfter     *int64 `json:"last_tokens_after"`
	SummariesReported   int64  `json:"summaries_reported"`
	SummaryInputTokens  *int64 `json:"summary_input_tokens"`
	SummaryOutputTokens *int64 `json:"summary_output_tokens"`
}

// windowBody is the context_window object of the session-doctor item; tokens
// is nil (JSON null) when the window is unknown.
type windowBody struct {
	Tokens *int   `json:"tokens"`
	Source string `json:"source"`
}

// usageBody is the usage object of the session-doctor item; the pointers are
// nil (JSON null) when no turn reported usage.
type usageBody struct {
	InputTokens       *int64 `json:"input_tokens"`
	OutputTokens      *int64 `json:"output_tokens"`
	CacheReadTokens   *int64 `json:"cache_read_tokens"`
	CacheWriteTokens  *int64 `json:"cache_write_tokens"`
	TurnsReported     int64  `json:"turns_reported"`
	TurnsTotal        int64  `json:"turns_total"`
	LastContextTokens *int64 `json:"last_context_tokens"`
}

// cancelCause is a request cancellation cause that also names the reason a
// cancelled run records; internal/app reads CancelReason through an
// interface, as this package must not import it.
type cancelCause struct {
	message string
	reason  string
}
