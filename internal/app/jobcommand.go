package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/baphled/flowstate/internal/store"
)

// The fixed refusals of the durable job routes (PLAN-RUN-001 R1a): a constant text the transport answers as is.
var (
	// ErrJobNotFound reports a job ID the path session's log does not record, a job of another session included; HTTP 404.
	ErrJobNotFound = errors.New("job_not_found: no job of this session has that id")
	// ErrCommandConflict reports a command_id already accepted with a different payload digest; HTTP 409; its text names neither payload nor digest.
	ErrCommandConflict = errors.New("command_conflict: command_id already accepted with a different payload")
	// ErrJobCapReached reports the serve-wide cap of concurrent jobs: a retryable refusal, HTTP 429, no unlock remedy.
	ErrJobCapReached = errors.New("job_cap_reached: too many jobs are running; retry when one has finished")
)

// Bounds of a swarm job's manifest path (PLAN-RUN-001 R1i).
const (
	// MaxSwarmPathBytes bounds the manifest path.
	MaxSwarmPathBytes = 4096
	// MaxSwarmManifestBytes bounds the manifest file, read after its symlinks resolve.
	MaxSwarmManifestBytes = 1 << 20
)

// jobCommandID is the command_id charset, the session-job-request schema's pattern.
var jobCommandID = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// refusalCode is the code of err when it is one of the three fixed job refusals, and "" otherwise.
func refusalCode(err error) string {
	switch {
	case errors.Is(err, ErrJobNotFound):
		return CodeJobNotFound
	case errors.Is(err, ErrCommandConflict):
		return CodeCommandConflict
	case errors.Is(err, ErrJobCapReached):
		return CodeJobCapReached
	}
	return ""
}

// Validate reports the first contract violation of c, wrapping ErrUsage, or nil: command_id of 1 to
// MaxJobCommandIDChars characters of [A-Za-z0-9._:-], message of at most MaxJobMessageChars characters, no
// negative budget or max_tokens, max_turns of at most MaxTurnsLimit, and a swarm that meets validateSwarm.
func (c JobCommand) Validate() error {
	if c.CommandID == "" {
		return fmt.Errorf("%w: command_id is required", ErrUsage)
	}
	if n := utf8.RuneCountInString(c.CommandID); n > MaxJobCommandIDChars {
		return fmt.Errorf("%w: command_id is %d characters, over %d", ErrUsage, n, MaxJobCommandIDChars)
	}
	if !jobCommandID.MatchString(c.CommandID) {
		return fmt.Errorf("%w: command_id must use only [A-Za-z0-9._:-]", ErrUsage)
	}
	if n := utf8.RuneCountInString(c.Message); n > MaxJobMessageChars {
		return fmt.Errorf("%w: message is %d characters, over %d", ErrUsage, n, MaxJobMessageChars)
	}
	if c.Budget < 0 || c.MaxTokens < 0 {
		return fmt.Errorf("%w: budget and max_tokens must not be negative", ErrUsage)
	}
	if c.MaxTurns < 0 || c.MaxTurns > MaxTurnsLimit {
		return fmt.Errorf("%w: max_turns must be from 1 to %d, or 0 for the default", ErrUsage, MaxTurnsLimit)
	}
	return c.validateSwarm()
}

// validateSwarm checks the swarm member without touching the file system: the command is exclusive with a message
// and the run limits, the budget is positive, and the path is absolute and at most MaxSwarmPathBytes.
func (c JobCommand) validateSwarm() error {
	sw := c.Swarm
	switch {
	case sw == nil:
		return nil
	case c.Message != "":
		return fmt.Errorf("%w: swarm and message are exclusive", ErrUsage)
	case c.Budget != 0 || c.MaxTokens != 0 || c.MaxTurns != 0:
		return fmt.Errorf("%w: swarm takes its own budget, not budget, max_tokens or max_turns", ErrUsage)
	case sw.Budget <= 0:
		return fmt.Errorf("%w: swarm budget must be positive", ErrUsage)
	case sw.Path == "" || len(sw.Path) > MaxSwarmPathBytes:
		return fmt.Errorf("%w: swarm path must be 1 to %d bytes", ErrUsage, MaxSwarmPathBytes)
	case !filepath.IsAbs(sw.Path):
		return fmt.Errorf("%w: swarm path must be absolute", ErrUsage)
	}
	return nil
}

// CheckSwarmFile reports a usage error unless path, after its symlinks resolve, is a regular file of at most
// MaxSwarmManifestBytes that passes the swarm manifest validation. It stats before it opens, so a FIFO is refused
// without being read. A swarm job runs it before the run lease is taken, never under the acceptance lock.
func CheckSwarmFile(path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("%w: swarm manifest: %v", ErrUsage, err)
	}
	info, err := os.Stat(resolved)
	switch {
	case err != nil:
		return fmt.Errorf("%w: swarm manifest: %v", ErrUsage, err)
	case !info.Mode().IsRegular():
		return fmt.Errorf("%w: swarm manifest is not a regular file", ErrUsage)
	case info.Size() > MaxSwarmManifestBytes:
		return fmt.Errorf("%w: swarm manifest is over %d bytes", ErrUsage, MaxSwarmManifestBytes)
	}
	if _, err := ValidateSwarmManifest(resolved); err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	return nil
}

// Digest returns the full 64-character lowercase hex SHA-256 of c's canonical text, or c's usage error and no
// digest: it is taken over the decoded, validated typed command, never over raw bytes, so field order,
// whitespace and JSON escapes do not count. The text is jobDigestDomain, one `name=value` line for each
// non-zero limit in the order budget, max_tokens, max_turns, then `message:` and the message: an absent and a
// zero limit write nothing, and message, budget, max_tokens and max_turns each change the digest. A swarm adds
// `swarm_path=<quoted path>` and `swarm_budget=N` lines after the limits; a command without one is unchanged.
func (c JobCommand) Digest() (string, error) {
	if err := c.Validate(); err != nil {
		return "", err
	}
	var text strings.Builder
	text.WriteString(jobDigestDomain)
	line := func(name string, value int64) {
		if value != 0 {
			fmt.Fprintf(&text, "%s=%d\n", name, value)
		}
	}
	line("budget", c.Budget)
	line("max_tokens", c.MaxTokens)
	line("max_turns", c.MaxTurns)
	if c.Swarm != nil { // a command without one writes nothing here, so its digest is the one it always had
		fmt.Fprintf(&text, "swarm_path=%q\nswarm_budget=%d\n", c.Swarm.Path, c.Swarm.Budget)
	}
	fmt.Fprintf(&text, "message:%s", c.Message)
	sum := sha256.Sum256([]byte(text.String()))
	return hex.EncodeToString(sum[:]), nil
}

// Error is the fixed session_busy text; Holder's detail never renders.
func (e *SessionJobBusy) Error() string {
	return "session_busy: a run or job already holds this session"
}

// Unwrap exposes store.ErrSessionBusy and Holder, so errors.Is matches the store's lease refusal and ErrorCode
// answers session_busy whatever Holder is, nil included.
func (e *SessionJobBusy) Unwrap() []error { return []error{store.ErrSessionBusy, e.Holder} }

// ResolveJobCommand decides what starting cmd on sessionID repeats, before any lease, cap slot or provider
// call (PLAN-RUN-001 D2 and D7): the session's job and true when the same command_id was accepted with the
// same payload digest (answer that job again and run nothing), ErrCommandConflict when it was accepted with a
// different digest, and false when the command is new to the session. An invalid command is a usage error
// before the log is read; a nil reader is refused; the reader's error is returned.
func ResolveJobCommand(ctx context.Context, sessionID string, cmd JobCommand, log JobLogReader) (Job, bool, error) {
	if log == nil {
		return Job{}, false, errors.New("job log reader is nil")
	}
	digest, err := cmd.Digest()
	if err != nil {
		return Job{}, false, err
	}
	jobs, err := log.Jobs(ctx, sessionID)
	if err != nil {
		return Job{}, false, err
	}
	for _, job := range jobs {
		if job.CommandID != cmd.CommandID {
			continue
		}
		if job.PayloadDigest == digest {
			return job, true, nil
		}
		return Job{}, false, ErrCommandConflict
	}
	return Job{}, false, nil
}

// LookupJob finds jobID among the jobs recorded in sessionID's log: the only job lookup (PLAN-RUN-001 D7). A
// job of another session answers ErrJobNotFound, the same fixed error as an unknown job ID. An empty jobID is
// a usage error, never an absent one; a nil reader fails closed as not found; the reader's error is returned.
func LookupJob(ctx context.Context, sessionID, jobID string, log JobLogReader) (Job, error) {
	if jobID == "" {
		return Job{}, fmt.Errorf("%w: job_id is required", ErrUsage)
	}
	if log == nil {
		return Job{}, ErrJobNotFound
	}
	jobs, err := log.Jobs(ctx, sessionID)
	if err != nil {
		return Job{}, err
	}
	for _, job := range jobs {
		if job.JobID == jobID {
			return job, nil
		}
	}
	return Job{}, ErrJobNotFound
}
