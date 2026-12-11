package app

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
)

// SessionJobLog is the job log reader over st: every job lookup reads the session's event log (PLAN-RUN-001
// D7), so no job of another session can be found.
func SessionJobLog(st *store.Store) JobLogReader { return &storeJobLog{st: st} }

// Jobs returns the jobs recorded in sessionID's log, oldest first: one for each job.accepted event, closed as
// terminal by the first event after it that ends a run. A nil reader, typed or not, is refused as no reader;
// the store's read error is returned as it is.
func (l *storeJobLog) Jobs(ctx context.Context, sessionID string) ([]Job, error) {
	if l == nil || l.st == nil {
		return nil, errors.New("job log reader is nil")
	}
	events, err := l.st.Replay(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return jobsFromEvents(events), nil
}

// jobsFromEvents derives a session's jobs from its log. A job.accepted event opens a job, and the newest open
// job takes the state of the first event after it that ends a run (closedJobState); an earlier job keeps its
// terminal state. A job.accepted whose payload does not decode, or names no job, opens none.
func jobsFromEvents(events []store.RecordedEvent) []Job {
	var jobs []Job
	for _, e := range events {
		if e.Type == TypeJobAccepted {
			if job, ok := acceptedJob(e); ok {
				jobs = append(jobs, job)
			}
			continue
		}
		if n := len(jobs) - 1; n >= 0 && jobs[n].State == JobAccepted {
			jobs[n].State = closedJobState(e)
		}
	}
	return jobs
}

// acceptedJob is the job a job.accepted event records, at the cursor of that event.
func acceptedJob(e store.RecordedEvent) (Job, bool) {
	var p JobAcceptedPayload
	if err := json.Unmarshal([]byte(e.PayloadJSON), &p); err != nil || p.JobID == "" {
		return Job{}, false
	}
	return Job{JobID: p.JobID, SessionID: e.SessionID, CommandID: p.CommandID, PayloadDigest: p.PayloadDigest,
		State: JobAccepted, Cursor: e.Seq}, true
}

// closedJobState is the state e gives the job it ends, and JobAccepted when e ends none. A budget stop writes
// turn.end and then session.paused: only the pause closes the job, so a process lost between the two leaves the
// job accepted, to be reconciled, not completed.
func closedJobState(e store.RecordedEvent) JobState {
	switch e.Type {
	case session.TypeSessionCancelled, TypeSwarmJobCancelled:
		return JobCancelled
	case TypeSwarmJobCompleted:
		return JobCompleted
	case TypeSwarmJobFailed:
		return JobFailed
	case TypeSessionInterrupted:
		return JobInterrupted
	case "session.paused":
		return JobPaused
	case TypeTurnEnd:
		if payloadFieldText(e.PayloadJSON, "status") != "budget_exhausted" {
			return JobCompleted
		}
	case TypeProviderError:
		if payloadFieldRaw(e.PayloadJSON, "terminal") == "true" {
			return JobFailed
		}
	}
	return JobAccepted
}
