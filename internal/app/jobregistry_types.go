package app

import (
	"context"
	"sync"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/store"
)

// MaxConcurrentJobs is the serve-wide cap of jobs one registry holds at once (PLAN-RUN-001 D4; owner decision
// RUN-D4 of 4 December 2026, the number revisable by the owner): the next is refused with ErrJobCapReached. It
// bounds the durable path only; a synchronous run takes no slot.
const MaxConcurrentJobs = 4

// JobAppender appends one event to a session's log through a writer of its own. The job registry writes every
// event of its own through it while it holds the session's run lease, as only the lease holder appends (ADR-011).
type JobAppender interface {
	// Append appends payload as eventType on actor's behalf to sessionID's log and returns the event's seq, or
	// the error the write failed with.
	Append(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error)
	// Reopen appends payload as eventType and moves a completed session to active in one transaction, or
	// returns store.ErrNotCompleted when the session is not completed: a follow-up's one write.
	Reopen(ctx context.Context, sessionID, actor, eventType string, payload any) (int64, error)
}

// JobStreamer resolves, once per new command before the run lease is taken, the streamer its loop run streams
// through: the composition root's provider resolution and failover decoration for sess, for the limits of cmd.
type JobStreamer func(ctx context.Context, sess *store.Session, cmd JobCommand) (provider.Streamer, error)

// SwarmJobRunner runs the manifest swarm at path on parent with budget as its pool and returns the children it
// created: RunSwarmFile, or a fake in specs. A swarm job calls it once, on the job's context.
type SwarmJobRunner func(ctx context.Context, st *Store, parent *Session, path string, budget int64) (SwarmExecResult, error)

// JobRegistryConfig is what NewJobRegistry is built from. A nil Log or Appender is the store's own.
type JobRegistryConfig struct {
	// Store is the session store: its leases, its event log and its writers. Required.
	Store *store.Store
	// DBPath is the store's database path: a job's default workdir lies beside it, as it does for `session run`.
	DBPath string
	// Loop is the serve configuration every job's loop run shares: the allowlist, workdir, agent, hook and
	// skill scopes and the compaction. Lease, Budget, MaxTokens and MaxTurns are ignored here; each job's lease and
	// command supply them.
	Loop SessionExecLoopRequest
	// Streamer resolves each job's streamer. Required.
	Streamer JobStreamer
	// Swarm runs a swarm job's manifest; a registry without one refuses a swarm command as a configuration error.
	Swarm SwarmJobRunner
	// MaxConcurrent caps the jobs the registry holds at once; MaxConcurrentJobs when not positive.
	MaxConcurrent int
	// Log reads the jobs recorded in a session's log.
	Log JobLogReader
	// Appender appends the registry's own events.
	Appender JobAppender
}

// JobRegistry owns the durable jobs of one serve process (PLAN-RUN-001 R1b). A job is a command accepted on a
// session's log and run by the harness on a context of this registry, never a caller's, until it ends. The
// registry lends it the ADR-011 run lease and one cap slot and takes both back when its runner returns. It is
// not a daemon: it holds no session between jobs, recovers nothing until a command arrives, and ends with the
// process, interrupting every job at Shutdown.
//
// Every job's context is a child of one root context, which Shutdown cancels through cancel; spawn derives the
// children and holds the root, so that no field carries a context. Each live job is held in live, by its
// session, from its launch until its runner has returned: a Cancel finds it there and waits on its done.
//
// The zero value is not a registry: build one with NewJobRegistry. Every method is safe for concurrent use.
type JobRegistry struct {
	st       *store.Store
	dbPath   string
	loop     SessionExecLoopRequest
	streamer JobStreamer
	swarm    SwarmJobRunner
	log      JobLogReader
	appender JobAppender
	limit    int
	cancel   context.CancelCauseFunc
	spawn    func() (context.Context, context.CancelCauseFunc)
	gate     chan struct{}
	mu       sync.Mutex
	closing  bool
	inUse    int
	live     map[string]*liveJob
}

// liveJob is a session's running job as the registry holds it: the job it runs, the function that ends its
// context and the channel its runner closes once the job's end is recorded and its lease and slot given back.
// The runner is the only closer of done.
type liveJob struct {
	job    Job
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// storeJobLog is the JobLogReader over the store: a session's jobs are derived from its event log, nowhere else.
type storeJobLog struct{ st *store.Store }

// storeJobAppender is the JobAppender over the store.
type storeJobAppender struct{ st *store.Store }
