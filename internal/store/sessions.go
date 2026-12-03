package store

import (
	"context"
	"fmt"
	"time"
)

// CreateChildSession inserts a session row linked to parentID in one
// operation and returns it with status active. An empty parentID
// creates a root session, persisted as a SQL NULL parent_id.
func (s *Store) CreateChildSession(ctx context.Context, id, parentID, provider, modelID, harness, configSHA string) (*Session, error) {
	return s.insertSession(ctx, id, parentID, provider, modelID, harness, configSHA)
}

// ListSessions returns sessions ordered by creation time (oldest first),
// breaking ties by ID. A non-empty status filters on it. Invalid stored
// timestamps return a parsing error rather than a zero timestamp.
func (s *Store) ListSessions(ctx context.Context, status string) ([]Session, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.sessionRows(ctx, status, "")
	if err != nil {
		return nil, err
	}
	return sessionList(rows)
}

// ListSessionsPage returns one filtered, cursor-ordered, bounded page of
// sessions through the same rows, SQL order and Go-side sort as
// ListSessions, which it leaves unchanged. Status and ParentID select in SQL
// (the parent match is exact, so a root's NULL never matches); everything
// else happens in Go after the sort, never as SQL LIMIT, because legacy
// variable-width timestamps make the text order non-chronological
// (timeorder.go). AfterID is resolved to its (CreatedAt, ID) key before the
// list is read, so an unknown id is ErrUnknownSession (wrapped) and reads
// no list; the cursor row and everything before it are then dropped under
// the sortChronological order, so a page boundary neither skips nor repeats
// a row. Limit > 0 keeps at most Limit rows, 0 is unbounded and a negative
// value is an error. An empty page is non-nil, rendered [] by the route.
func (s *Store) ListSessionsPage(ctx context.Context, page SessionPage) ([]Session, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	if page.Limit < 0 {
		return nil, fmt.Errorf("sessions page limit %d: must not be negative", page.Limit)
	}
	var after *Session
	if page.AfterID != "" {
		sess, err := s.GetSession(ctx, page.AfterID)
		if err != nil {
			return nil, fmt.Errorf("sessions page after cursor %s: %w", page.AfterID, err)
		}
		after = sess
	}
	rows, err := s.sessionRows(ctx, page.Status, page.ParentID)
	if err != nil {
		return nil, err
	}
	out, err := sessionList(rows)
	if err != nil {
		return nil, err
	}
	if after != nil {
		kept := make([]Session, 0, len(out))
		for _, sess := range out {
			if sessionKeyAfter(sess, *after) {
				kept = append(kept, sess)
			}
		}
		out = kept
	}
	if page.Limit > 0 && page.Limit < len(out) {
		out = out[:page.Limit]
	}
	return out, nil
}

// sessionRows reads the session rows under an optional status and an optional
// exact parent_id match, in ListSessions' SQL order; the caller re-sorts.
func (s *Store) sessionRows(ctx context.Context, status, parentID string) ([]sessionRow, error) {
	q := s.gdb.WithContext(ctx).Model(&sessionRow{})
	if status != "" {
		q = q.Where(map[string]any{"status": status})
	}
	if parentID != "" {
		q = q.Where(map[string]any{"parent_id": parentID})
	}
	var rows []sessionRow
	if err := q.Order("created_at_utc, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// sessionList projects session rows onto the public record in the
// chronological list order: the parsed instant, then the id. An empty input
// yields a non-nil empty slice; an invalid stored timestamp is an error.
func sessionList(rows []sessionRow) ([]Session, error) {
	out := []Session{}
	for _, r := range rows {
		sess := Session{
			ID: r.ID, Status: r.Status, Provider: r.Provider, ModelID: r.ModelID,
			Harness: r.Harness, ConfigSHA: r.ConfigSHA,
		}
		if r.ParentID != nil {
			sess.ParentID = *r.ParentID
		}
		var err error
		if sess.CreatedAt, err = time.Parse(time.RFC3339Nano, r.CreatedAtUTC); err != nil {
			return nil, err
		}
		if sess.UpdatedAt, err = time.Parse(time.RFC3339Nano, r.UpdatedAtUTC); err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	sortChronological(out, func(s Session) (time.Time, string) { return s.CreatedAt, s.ID })
	return out, nil
}

// sessionKeyAfter reports whether a sorts strictly after b under the
// sortChronological order: the parsed instant first, then the id. It is the
// cursor comparison of ListSessionsPage, so the cursor row itself is never
// returned and a tie is broken the same way the list is.
func sessionKeyAfter(a, b Session) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return b.CreatedAt.Before(a.CreatedAt)
	}
	return a.ID > b.ID
}

// TamperEventPayload rewrites an event payload without fixing
// payload_sha256. It exists ONLY for tests that verify Replay's hash
// checking (VA-E1); production code must never call it.
func (s *Store) TamperEventPayload(ctx context.Context, sessionID string, seq int64, payloadJSON string) error {
	q := s.gdb.WithContext(ctx).Model(&eventRow{}).
		Where(map[string]any{"session_id": sessionID, "seq": seq}).
		Update("payload_json", payloadJSON)
	return q.Error
}

// UpdateSessionStatus sets sessions.status and refreshes
// updated_at_utc. Unknown ids are ErrUnknownSession.
func (s *Store) UpdateSessionStatus(ctx context.Context, id, status string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	q := s.gdb.WithContext(ctx).Model(&sessionRow{}).
		Where(map[string]any{"id": id}).
		Updates(map[string]any{"status": status, "updated_at_utc": iso(time.Now().UTC())})
	if q.Error != nil {
		return fmt.Errorf("update status %s for %s: %w", status, id, q.Error)
	}
	if q.RowsAffected == 0 {
		return fmt.Errorf("%w: %s", ErrUnknownSession, id)
	}
	return nil
}
