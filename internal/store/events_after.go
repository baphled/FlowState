package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"
)

// EventsAfter returns committed events for sessionID with seq greater
// than afterSeq, ordered by seq. Used by the follow (tail) surface to
// print only new events; digest verification is skipped here because
// Replay owns integrity checking. The read is unbounded: the SSE stream
// tails the log through it, so it takes no limit.
func (s *Store) EventsAfter(ctx context.Context, sessionID string, afterSeq int64) ([]RecordedEvent, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	var rows []eventRow
	if err := s.eventsAfterQuery(ctx, sessionID, afterSeq).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("events after seq %d: %w", afterSeq, err)
	}
	return recordedEvents(rows), nil
}

// EventsPage returns at most limit committed events for sessionID with
// seq greater than afterSeq, ordered by seq: one bounded page of the
// same rows EventsAfter reads, with the limit applied in SQL. The
// cursor is EventsAfter's, so afterSeq at or past the last seq yields
// a non-nil empty slice (the route renders it [], never null). limit
// must be positive; the route validates 1..1000 before calling, and a
// non-positive limit is an error rather than an unbounded or empty
// read, so a bad value never silently changes what a client asked for.
func (s *Store) EventsPage(ctx context.Context, sessionID string, afterSeq int64, limit int) ([]RecordedEvent, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, fmt.Errorf("events page limit %d: must be positive", limit)
	}
	var rows []eventRow
	if err := s.eventsAfterQuery(ctx, sessionID, afterSeq).Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("events after seq %d: %w", afterSeq, err)
	}
	return recordedEvents(rows), nil
}

// EventsTail returns the last n committed events for sessionID in seq
// order, only those of eventType when it is non-empty: one indexed read,
// seq descending with the limit in SQL (the (session_id, seq) primary key,
// or the (session_id, type) index when typed), reversed afterwards so the
// caller sees the same order as EventsPage. An unknown or empty session
// yields a non-nil empty slice, as EventsPage does; n must be positive,
// since the route validates 1..1000 and a bad value must never silently
// change what a client asked for.
func (s *Store) EventsTail(ctx context.Context, sessionID, eventType string, n int) ([]RecordedEvent, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	if n <= 0 {
		return nil, fmt.Errorf("events tail count %d: must be positive", n)
	}
	q := s.gdb.WithContext(ctx).Where(map[string]any{"session_id": sessionID})
	if eventType != "" {
		q = q.Where(map[string]any{"type": eventType})
	}
	var rows []eventRow
	if err := q.Order("seq DESC").Limit(n).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("events tail %d: %w", n, err)
	}
	slices.Reverse(rows)
	return recordedEvents(rows), nil
}

// eventsAfterQuery is the one cursor query behind EventsAfter and
// EventsPage: the session's committed rows past afterSeq in seq order.
// The caller adds Limit; nothing else selects or orders events here.
func (s *Store) eventsAfterQuery(ctx context.Context, sessionID string, afterSeq int64) *gorm.DB {
	return s.gdb.WithContext(ctx).
		Where(map[string]any{"session_id": sessionID}).
		Where("seq > ?", afterSeq).
		Order("seq")
}

// recordedEvents projects event rows onto the public record and is
// never nil, so an empty page and a full one share one shape.
func recordedEvents(rows []eventRow) []RecordedEvent {
	out := make([]RecordedEvent, 0, len(rows))
	for _, r := range rows {
		created, _ := time.Parse(time.RFC3339Nano, r.CreatedAtUTC)
		out = append(out, RecordedEvent{
			SessionID: r.SessionID, Seq: r.Seq, CreatedAt: created,
			Actor: r.Actor, Type: r.Type, PayloadSHA: r.PayloadSHA, PayloadJSON: r.PayloadJSON,
		})
	}
	return out
}
