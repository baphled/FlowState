package app

import "context"

// Bounds of a job command (PLAN-RUN-001 R1a, RUN-D7 conditions 1 and 6).
const (
	// MaxJobCommandIDChars bounds command_id; an empty one fails the bound and is never read as absent.
	MaxJobCommandIDChars = 128
	// MaxJobMessageChars bounds message in characters: at most 4 bytes each, so a valid command stays under the 1 MiB body cap.
	MaxJobMessageChars = 1 << 16
	// jobDigestDomain opens the canonical text JobCommand.Digest hashes; a field added to JobCommand joins it.
	jobDigestDomain = "flowstate/job-command/v1\n"
)

// TypeJobAccepted is the event the run lease holder appends to accept a job command, before any response.
const TypeJobAccepted = "job.accepted"

// TypeSessionInterrupted is the event that ends a run no turn.end closed: a crash recovery's, a job a lost
// process left accepted, or a job the registry's shutdown cut short. It leaves the session active.
const TypeSessionInterrupted = "session.interrupted"

// ReasonProcessLost is the session.interrupted reason of a job whose run was lost before it recorded an end.
const ReasonProcessLost = "process_lost"

// The events that end a swarm job (PLAN-RUN-001 R1i). Each payload is {job_id, child_ids}; completed adds accepted.
// None is session.cancelled or turn.end: a swarm job's own end never ends its parent session.
const (
	// TypeSwarmJobCompleted ends a swarm job whose swarm ran; accepted is false when its gates rejected it.
	TypeSwarmJobCompleted = "swarm.job.completed"
	// TypeSwarmJobFailed ends a swarm job whose runner returned an error.
	TypeSwarmJobFailed = "swarm.job.failed"
	// TypeSwarmJobCancelled ends a swarm job an explicit cancel stopped.
	TypeSwarmJobCancelled = "swarm.job.cancelled"
)

// JobCommand is one typed durable run request: the body of POST /sessions/{id}/jobs as the transport strictly
// decodes it. A missing optional member is the zero value, so absent and zero are one value to Validate and
// Digest. command_id and message are stored in the session's event log and must render as text, never markup.
type JobCommand struct {
	// CommandID is the idempotency key, scoped to one session.
	CommandID string `json:"command_id"`
	// Message is empty for a plain run; present, it makes the command a follow-up turn.
	Message   string `json:"message"`
	Budget    int64  `json:"budget"`
	MaxTokens int64  `json:"max_tokens"`
	MaxTurns  int64  `json:"max_turns"`
	// Swarm, when set, makes the command a swarm job: the manifest swarm runs on the parent session instead of the
	// exec loop. It is exclusive with Message and with the three limits, which the swarm's own budget replaces.
	Swarm *SwarmJobCommand `json:"swarm,omitempty"`
}

// SwarmJobCommand names the manifest a swarm job runs: an absolute host path, as POST /swarm/run takes, and the
// parent's budget pool, split evenly across the manifest's packets.
type SwarmJobCommand struct {
	Path   string `json:"path"`
	Budget int64  `json:"budget"`
}

// JobState is a job's state as the session's event log records it.
type JobState string

// The job states of PLAN-RUN-001 R1a; all but JobAccepted are terminal and free the session and the cap slot.
const (
	// JobAccepted marks a command whose job.accepted event is appended and whose run has not ended.
	JobAccepted JobState = "accepted"
	// JobPaused marks a run stopped at a budget or hook pause; the session stays resumable.
	JobPaused JobState = "paused"
	// JobCompleted marks a run that ended its turn.
	JobCompleted JobState = "completed"
	// JobFailed marks a run that failed: provider, limit or hook refusal.
	JobFailed JobState = "failed"
	// JobCancelled marks a run cancelled through the job or its session.
	JobCancelled JobState = "cancelled"
	// JobInterrupted marks a run lost with its process, by shutdown or crash; the session stays active.
	JobInterrupted JobState = "interrupted"
)

// JobAcceptedPayload is the payload of the job.accepted event: what names the accepted command in the log.
type JobAcceptedPayload struct {
	JobID         string `json:"job_id"`
	CommandID     string `json:"command_id"`
	PayloadDigest string `json:"payload_digest"`
}

// Job is one job of a session: the acceptance a repeated command is answered with, and the job's current state.
type Job struct {
	JobID         string
	SessionID     string
	CommandID     string
	PayloadDigest string
	State         JobState
	// Cursor is the seq of the job.accepted event: the position the job is observed from.
	Cursor int64
}

// JobLogReader is the only job lookup (PLAN-RUN-001 D7): it reads the jobs recorded in one session's event
// log, and every read names the session, so no job of another session can be found.
//
// Pass an untyped nil for no reader. A typed nil, a nil pointer stored in this interface, is not nil to ==, so
// ResolveJobCommand and LookupJob call its Jobs instead of refusing it; an implementation must answer a nil
// receiver as no reader does, with an error and never a job (SessionJobLog's does).
type JobLogReader interface {
	// Jobs returns the jobs recorded in sessionID's log, oldest first, or the error the read failed with.
	Jobs(ctx context.Context, sessionID string) ([]Job, error)
}

// SessionJobBusy is the durable routes' session_busy: the session already holds a non-terminal job, or its
// run lease is refused. Holder is the error that refused, kept for errors.Is and the logs; Error is a fixed
// text, so the holder's host name, pid and unlock command never reach a client.
type SessionJobBusy struct {
	Holder error
}
