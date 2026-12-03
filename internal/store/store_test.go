package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestStore(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Store Suite")
}

func newTestStore() *Store {
	s, err := Open(filepath.Join(GinkgoT().TempDir(), "ws.db"))
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = s.Close() })
	return s
}

func mustSession(s *Store) string {
	id := fmt.Sprintf("sid-%d", time.Now().UnixNano())
	_, err := s.CreateSession(context.Background(), id, "zai", "glm-5.3", "test-harness", "cfgsha")
	Expect(err).NotTo(HaveOccurred())
	return id
}

func evCreatedAt(s *Store, sid string) string {
	var ts string
	err := s.db.QueryRow(`SELECT created_at_utc FROM events WHERE session_id=? AND seq=0`, sid).Scan(&ts)
	Expect(err).NotTo(HaveOccurred())
	return iso(timeParseResult(ts))
}

func timeParseResult(ts string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, ts)
	Expect(err).NotTo(HaveOccurred())
	return t
}

// seedPausedSession arranges a session that was paused then resumed.
func seedPausedSession(s *Store) (string, []RecordedEvent) {
	sid := mustSession(s)
	w, err := s.NewEventWriter(context.Background(), sid)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = w.Close() })
	err = w.Pause(context.Background(), PauseInfo{Reason: "budget", ConsumedBudget: 10})
	Expect(err).NotTo(HaveOccurred())
	err = w.Resume(context.Background())
	Expect(err).NotTo(HaveOccurred())
	evs, err := s.Replay(context.Background(), sid)
	Expect(err).NotTo(HaveOccurred())
	return sid, evs
}

var _ = Describe("Store open/migrations", func() {
	It("applies the mandated pragmas on open", func() {
		s := newTestStore()
		for pragma, want := range map[string]string{
			"journal_mode": "wal",
			"synchronous":  "1",
			"foreign_keys": "1",
		} {
			var got string
			err := s.db.QueryRow("PRAGMA " + pragma).Scan(&got)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(want), "pragma %s", pragma)
		}
	})

	It("applies the busy_timeout pragma on open", func() {
		s := newTestStore()
		var got string
		err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&got)
		if err != nil {
			panic(err)
		}
		Expect(got).To(Equal("5000"))
	})

	It("enforces declared foreign keys on the opened connection", func() {
		s := newTestStore()
		for _, ddl := range []string{
			`CREATE TABLE fk_parent (id TEXT PRIMARY KEY)`,
			`CREATE TABLE fk_child (pid TEXT NOT NULL REFERENCES fk_parent(id))`,
		} {
			if _, err := s.db.Exec(ddl); err != nil {
				panic(err)
			}
		}
		_, err := s.db.Exec(`INSERT INTO fk_child (pid) VALUES ('missing')`)
		Expect(err).To(HaveOccurred())
	})

	It("rejects a raw event insert for a session that does not exist in a freshly created store", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO events (session_id,seq,created_at_utc,actor,type,payload_sha256,payload_json)
			VALUES ('ghost',0,'t','user','x',?,?)`, sha256HexStr(`{}`), `{}`)
		Expect(err).To(MatchError(ContainSubstring("FOREIGN KEY constraint failed")))
	})

	It("rejects a raw session insert naming a parent that does not exist in a freshly created store", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO sessions (id,created_at_utc,updated_at_utc,status,provider,model_id,harness,config_sha256,parent_id)
			VALUES ('orphan','t','t','active','p','m','h','c','ghost')`)
		Expect(err).To(MatchError(ContainSubstring("FOREIGN KEY constraint failed")))
	})

	It("accepts a root session whose parent_id is NULL in a freshly created store", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO sessions (id,created_at_utc,updated_at_utc,status,provider,model_id,harness,config_sha256,parent_id)
			VALUES ('root','t','t','active','p','m','h','c',NULL)`)
		Expect(err).NotTo(HaveOccurred())
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM sessions WHERE id='root'`).Scan(&n); err != nil {
			panic(err)
		}
		Expect(n).To(Equal(1))
	})

	It("rejects a raw steering message for a session that does not exist in a freshly created store", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO session_messages (id,session_id,sender,body,created_at_utc)
			VALUES ('m1','ghost','s','b','t')`)
		Expect(err).To(MatchError(ContainSubstring("FOREIGN KEY constraint failed")))
	})

	It("rejects a raw budget reservation for a parent session that does not exist in a freshly created store", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO budget_reservations (id,parent_id,child_id,granted,consumed,status,created_at_utc)
			VALUES ('r1','ghost','c1',1,0,'reserved','t')`)
		Expect(err).To(MatchError(ContainSubstring("FOREIGN KEY constraint failed")))
	})

	It("rejects a raw swarm run packet for a run that does not exist in a freshly created store", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO swarm_run_packets (id,run_id,packet_id,admitted,reason,created_at_utc)
			VALUES ('p1','ghost','pk',1,'r','t')`)
		Expect(err).To(MatchError(ContainSubstring("FOREIGN KEY constraint failed")))
	})

	It("rejects a raw swarm run child for a run that does not exist in a freshly created store", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO swarm_run_children (id,run_id,packet_id,session_id,created_at_utc)
			VALUES ('c1','ghost','pk','s','t')`)
		Expect(err).To(MatchError(ContainSubstring("FOREIGN KEY constraint failed")))
	})

	It("reports a SQLite version of at least 3.40", func() {
		s := newTestStore()
		var v string
		if err := s.db.QueryRow(`SELECT sqlite_version()`).Scan(&v); err != nil {
			panic(err)
		}
		var major, minor int
		if _, err := fmt.Sscanf(v, "%d.%d", &major, &minor); err != nil {
			Fail("unparseable sqlite_version " + v + ": " + err.Error())
		}
		Expect(major*1000 + minor).To(BeNumerically(">=", 3*1000+40))
	})

	It("exposes the open handle for adapters that bind their own ORM", func() {
		s := newTestStore()
		Expect(s.DB().Ping()).To(Succeed())
	})

	It("exposes no handle once closed", func() {
		s := newTestStore()
		if err := s.Close(); err != nil {
			panic(err)
		}
		Expect(s.DB()).To(BeNil())
	})

	for _, table := range []string{"schema_migrations", "sessions", "events", "receipts"} {
		tbl := table
		It("creates the "+tbl+" table on open", func() {
			s := newTestStore()
			var name string
			err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name)
			Expect(errors.Is(err, sql.ErrNoRows)).To(BeFalse(), "table %s missing", tbl)
			Expect(err).NotTo(HaveOccurred())
		})
	}

	It("records a non-zero schema version on first open", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		s1, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		v1, err := s1.SchemaVersion()
		Expect(err).NotTo(HaveOccurred())
		err = s1.Close()
		Expect(err).NotTo(HaveOccurred())
		Expect(v1).NotTo(BeZero())
	})

	It("closes an opened store cleanly", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		s1, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(s1.Close()).To(Succeed())
	})

	It("reopen yields the same schema version (migrations are idempotent)", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		s1, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		v1, err := s1.SchemaVersion()
		Expect(err).NotTo(HaveOccurred())
		err = s1.Close()
		Expect(err).NotTo(HaveOccurred())
		s2, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = s2.Close() })
		v2, err := s2.SchemaVersion()
		Expect(err).NotTo(HaveOccurred())
		Expect(v2).To(Equal(v1))
	})

	It("rejects future schema versions", func() {
		s := newTestStore()
		_, err := s.db.Exec(`INSERT INTO schema_migrations (version, applied_at_utc) VALUES (999, 'x')`)
		Expect(err).NotTo(HaveOccurred())
		err = s.Close()
		Expect(err).NotTo(HaveOccurred())
		path := filepath.Join(GinkgoT().TempDir(), "future.db")
		db, err := sql.Open("sqlite", "file:"+path)
		Expect(err).NotTo(HaveOccurred())
		_, err = db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at_utc TEXT NOT NULL)`)
		Expect(err).NotTo(HaveOccurred())
		_, err = db.Exec(`INSERT INTO schema_migrations VALUES (999,'x')`)
		Expect(err).NotTo(HaveOccurred())
		err = db.Close()
		Expect(err).NotTo(HaveOccurred())
		_, err = Open(path)
		Expect(err).To(MatchError(ErrFutureSchema))
	})

	It("fails opening in a bad directory", func() {
		dir := GinkgoT().TempDir()
		_, err := Open(filepath.Join(dir, "not-a-dir", "x.db"))
		Expect(err).To(HaveOccurred())
	})
})

func sha256HexStr(s string) string {
	return hex.EncodeToString(sha256Sum([]byte(s)))
}

var _ = Describe("EventWriter", func() {
	It("assigns contiguous seq numbers to appended events", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		for i := 0; i < 5; i++ {
			seq, err := w.Append(context.Background(), "user", "turn.start", map[string]any{"i": i, "z": true, "a": "x"})
			Expect(err).NotTo(HaveOccurred())
			Expect(seq).To(Equal(int64(i)))
		}
	})

	It("replays all appended events", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		for i := 0; i < 5; i++ {
			_, err := w.Append(context.Background(), "user", "turn.start", map[string]any{"i": i, "z": true, "a": "x"})
			Expect(err).NotTo(HaveOccurred())
		}
		evs, err := s.Replay(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		Expect(evs).To(HaveLen(5))
	})

	It("replays events in seq order", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		for i := 0; i < 5; i++ {
			_, err := w.Append(context.Background(), "user", "turn.start", map[string]any{"i": i, "z": true, "a": "x"})
			Expect(err).NotTo(HaveOccurred())
		}
		evs, err := s.Replay(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		for i, e := range evs {
			Expect(e.Seq).To(Equal(int64(i)), "event %d", i)
		}
	})

	It("canonicalises payload JSON with sorted keys", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		_, err = w.Append(context.Background(), "user", "x", map[string]any{"b": 1, "a": 2})
		Expect(err).NotTo(HaveOccurred())
		evs, err := s.Replay(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		Expect(evs[0].PayloadJSON).To(Equal(`{"a":2,"b":1}`))
	})

	It("enforces a single writer per session", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = s.NewEventWriter(context.Background(), sid)
		Expect(err).To(MatchError(ErrWriterExists))
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
	})

	It("allows re-registering a writer after close", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
		w2, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		err = w2.Close()
		Expect(err).NotTo(HaveOccurred())
		Expect(w2).NotTo(BeNil())
	})

	It("resumes from the committed seq", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "a", nil)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "b", nil)
		Expect(err).NotTo(HaveOccurred())
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
		w2, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w2.Close() })
		Expect(w2.NextSeq()).To(Equal(int64(2)))
	})

	It("rejects an empty actor", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		_, err = w.Append(context.Background(), "", "t", nil)
		Expect(err).To(MatchError(ErrEmptyActor))
	})

	It("rejects an empty type", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		_, err = w.Append(context.Background(), "user", "", nil)
		Expect(err).To(MatchError(ErrEmptyType))
	})

	It("rejects unknown sessions", func() {
		s := newTestStore()
		_, err := s.NewEventWriter(context.Background(), "nope")
		Expect(err).To(MatchError(ErrUnknownSession))
	})

	It("rejects appends after the store is closed", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		s, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		err = s.Close()
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "t", nil)
		Expect(err).To(MatchError(ErrClosed))
	})

	It("rejects replay after the store is closed", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		s, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		err = s.Close()
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Replay(context.Background(), sid)
		Expect(err).To(MatchError(ErrClosed))
	})

	It("rejects seq collisions from a forged racing writer", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		_, err = w.Append(context.Background(), "user", "a", nil)
		Expect(err).NotTo(HaveOccurred())
		_, err = s.db.Exec(`INSERT INTO events (session_id,seq,created_at_utc,actor,type,payload_sha256,payload_json)
		VALUES (?,1,'t','user','forged',?,?)`, sid, sha256HexStr(`{}`), `{}`)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "b", nil)
		Expect(err).To(MatchError(ErrSeqCollision))
	})

	It("concurrent appends never fail", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		const n = 50
		var mu sync.Mutex
		var failures []error
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				if _, err := w.Append(context.Background(), "engine", "provider.delta", map[string]int{"i": i}); err != nil {
					mu.Lock()
					failures = append(failures, err)
					mu.Unlock()
				}
			}(i)
		}
		wg.Wait()
		Expect(failures).To(BeEmpty())
	})

	It("persists all concurrent appends contiguously", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		const n = 50
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, _ = w.Append(context.Background(), "engine", "provider.delta", map[string]int{"i": i})
			}(i)
		}
		wg.Wait()
		evs, err := s.Replay(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		seqs := make([]int64, 0, len(evs))
		for _, ev := range evs {
			seqs = append(seqs, ev.Seq)
		}
		want := make([]int64, n)
		for i := range want {
			want[i] = int64(i)
		}
		Expect(seqs).To(Equal(want))
	})

	It("pause flips the session status to paused", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = w.Close() })
		err = w.Pause(context.Background(), PauseInfo{Reason: "budget", ConsumedBudget: 10})
		Expect(err).NotTo(HaveOccurred())
		sess, err := s.GetSession(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		Expect(sess.Status).To(Equal("paused"))
	})

	It("resume flips the session status back to active", func() {
		s := newTestStore()
		sid, _ := seedPausedSession(s)
		sess, err := s.GetSession(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		Expect(sess.Status).To(Equal("active"))
	})

	It("pause emits a session.paused event", func() {
		s := newTestStore()
		_, evs := seedPausedSession(s)
		Expect(evs[0].Type).To(Equal("session.paused"))
	})

	It("resume emits a session.resumed event", func() {
		s := newTestStore()
		_, evs := seedPausedSession(s)
		Expect(evs[1].Type).To(Equal("session.resumed"))
	})

	It("persists events to the file DB across reopen", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		s, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "a", nil)
		Expect(err).NotTo(HaveOccurred())
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
		err = s.Close()
		Expect(err).NotTo(HaveOccurred())
		s2, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = s2.Close() })
		evs, err := s2.Replay(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		Expect(evs).To(HaveLen(1))
	})

	It("maintains a wal sidecar next to the database file", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ws.db")
		s, err := Open(path)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = s.Close() })
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "a", nil)
		Expect(err).NotTo(HaveOccurred())
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
		info, err := os.Stat(path + "-wal")
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Size()).To(BeNumerically(">", 0))
	})
})

var _ = Describe("Replay integrity", func() {
	It("fails replay on tampered payload hash", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "t", map[string]int{"n": 1})
		Expect(err).NotTo(HaveOccurred())
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
		_, err = s.db.Exec(`UPDATE events SET payload_json='{"tampered":1}' WHERE session_id=? AND seq=0`, sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Replay(context.Background(), sid)
		Expect(err).To(MatchError(ErrHashMismatch))
	})

	It("fails replay on a seq gap", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "a", nil)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "b", nil)
		Expect(err).NotTo(HaveOccurred())
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
		_, err = s.db.Exec(`DELETE FROM events WHERE session_id=? AND seq=0`, sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Replay(context.Background(), sid)
		Expect(err).To(MatchError(ErrSeqGap))
	})
})

// seedListing arranges two sessions, the second completed.
func seedListing(s *Store) (context.Context, string, string) {
	ctx := context.Background()
	first, err := s.CreateSession(ctx, "sid-1", "p1", "m1", "h", "sha")
	Expect(err).NotTo(HaveOccurred())
	_, err = s.CreateSession(ctx, "sid-2", "p2", "m2", "h", "sha")
	Expect(err).NotTo(HaveOccurred())
	err = s.UpdateSessionStatus(ctx, "sid-2", "completed")
	Expect(err).NotTo(HaveOccurred())
	return ctx, first.ID, "sid-2"
}

var _ = Describe("Session listing", func() {
	It("marks a session completed via UpdateSessionStatus", func() {
		s := newTestStore()
		sid := mustSession(s)
		Expect(s.UpdateSessionStatus(context.Background(), sid, "completed")).To(Succeed())
	})

	It("lists all sessions regardless of status", func() {
		s := newTestStore()
		ctx, _, _ := seedListing(s)
		all, err := s.ListSessions(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(HaveLen(2))
	})

	It("lists all sessions in creation order", func() {
		s := newTestStore()
		ctx, firstID, secondID := seedListing(s)
		all, err := s.ListSessions(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(all[0].ID).To(Equal(firstID))
		_ = secondID
	})

	It("lists the later session second", func() {
		s := newTestStore()
		ctx, _, secondID := seedListing(s)
		all, err := s.ListSessions(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(all[1].ID).To(Equal(secondID))
	})

	It("reflects the completed status in the listed session", func() {
		s := newTestStore()
		ctx, _, _ := seedListing(s)
		all, err := s.ListSessions(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(all[1].Status).To(Equal("completed"))
	})

	It("updates UpdatedAt beyond CreatedAt on status change", func() {
		s := newTestStore()
		ctx, _, _ := seedListing(s)
		all, err := s.ListSessions(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(all[1].UpdatedAt).To(BeTemporally(">=", all[1].CreatedAt))
	})

	It("lists only active sessions when filtered by active", func() {
		s := newTestStore()
		ctx, _, _ := seedListing(s)
		active, err := s.ListSessions(ctx, "active")
		Expect(err).NotTo(HaveOccurred())
		Expect(active).To(HaveLen(1))
	})

	It("the active session is the first created", func() {
		s := newTestStore()
		ctx, firstID, _ := seedListing(s)
		active, err := s.ListSessions(ctx, "active")
		Expect(err).NotTo(HaveOccurred())
		Expect(active[0].ID).To(Equal(firstID))
	})

	It("lists only completed sessions when filtered by completed", func() {
		s := newTestStore()
		ctx, _, _ := seedListing(s)
		done, err := s.ListSessions(ctx, "completed")
		Expect(err).NotTo(HaveOccurred())
		Expect(done).To(HaveLen(1))
	})

	It("the completed session is the second created", func() {
		s := newTestStore()
		ctx, _, secondID := seedListing(s)
		done, err := s.ListSessions(ctx, "completed")
		Expect(err).NotTo(HaveOccurred())
		Expect(done[0].ID).To(Equal(secondID))
	})

	It("errors on unknown session id for status update", func() {
		s := newTestStore()
		err := s.UpdateSessionStatus(context.Background(), "nope", "cancelled")
		Expect(err).To(HaveOccurred())
	})

	It("errors listing sessions after close", func() {
		s := newTestStore()
		err := s.Close()
		Expect(err).NotTo(HaveOccurred())
		_, err = s.ListSessions(context.Background(), "")
		Expect(err).To(MatchError(ErrClosed))
	})
})

// seedPage creates eleven root sessions named page-00.. and returns every
// session in list order, so a spec's expected pages come from the order the
// pages must follow; panics are setup failures.
func seedPage(s *Store) []Session {
	ctx := context.Background()
	for i := 0; i < 11; i++ {
		if _, err := s.CreateSession(ctx, fmt.Sprintf("page-%02d", i), "p", "m", "h", "c"); err != nil {
			panic(err)
		}
	}
	all, err := s.ListSessions(ctx, "")
	if err != nil {
		panic(err)
	}
	return all
}

// pageIDs projects a page onto its ids.
func pageIDs(rows []Session) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

// pageWalk collects the ids of successive Limit-1 pages from page's cursor
// until an empty page (at most twenty pages, so a cursor that never
// advances fails a spec instead of hanging it).
func pageWalk(s *Store, page SessionPage) []string {
	ctx := context.Background()
	var ids []string
	for i := 0; i < 20; i++ {
		got, err := s.ListSessionsPage(ctx, page)
		if err != nil {
			panic(err)
		}
		if len(got) == 0 {
			break
		}
		ids = append(ids, pageIDs(got)...)
		page.AfterID = got[len(got)-1].ID
	}
	return ids
}

// pageFamily seeds eleven sessions: roots p, q and r1..r5, p's children
// c1..c3 (c2 completed) and q's child d1; it returns p and c1..c3.
func pageFamily(s *Store) (string, [3]string) {
	ctx := context.Background()
	for _, id := range []string{"p", "q", "r1", "r2", "r3", "r4", "r5"} {
		if _, err := s.CreateSession(ctx, id, "p", "m", "h", "c"); err != nil {
			panic(err)
		}
	}
	kids := [3]string{"c1", "c2", "c3"}
	for _, c := range []struct{ id, parent string }{{"c1", "p"}, {"c2", "p"}, {"c3", "p"}, {"d1", "q"}} {
		if _, err := s.CreateChildSession(ctx, c.id, c.parent, "p", "m", "h", "c"); err != nil {
			panic(err)
		}
	}
	if err := s.UpdateSessionStatus(ctx, "c2", "completed"); err != nil {
		panic(err)
	}
	return "p", kids
}

var _ = Describe("Session paging", func() {
	DescribeTable("returns at most Limit sessions after the cursor in list order",
		func(after, limit, lo, hi int) {
			s := newTestStore()
			all := seedPage(s)
			afterID := ""
			if after >= 0 {
				afterID = all[after].ID
			}
			got, err := s.ListSessionsPage(context.Background(), SessionPage{AfterID: afterID, Limit: limit})
			Expect(err).NotTo(HaveOccurred())
			Expect(pageIDs(got)).To(Equal(pageIDs(all[lo:hi])))
		},
		Entry("the first five from the start", -1, 5, 0, 5),
		Entry("the next five after the fifth", 4, 5, 5, 10),
		Entry("the last one after the tenth", 9, 5, 10, 11),
		Entry("every row after the cursor under a large limit", 3, 500, 4, 11),
	)

	It("answers a non-nil empty page past the last session", func() {
		s := newTestStore()
		all := seedPage(s)
		got, err := s.ListSessionsPage(context.Background(), SessionPage{AfterID: all[10].ID, Limit: 5})
		Expect(err).NotTo(HaveOccurred())
		// DeepEqual tells a nil slice from an empty one, so this pins
		// the [] the route renders, never null.
		Expect(got).To(Equal([]Session{}))
	})

	It("returns everything after the cursor when Limit is zero", func() {
		s := newTestStore()
		all := seedPage(s)
		got, err := s.ListSessionsPage(context.Background(), SessionPage{AfterID: all[3].ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(pageIDs(got)).To(Equal(pageIDs(all[4:])))
	})

	It("refuses a negative limit with an error", func() {
		s := newTestStore()
		seedPage(s)
		_, err := s.ListSessionsPage(context.Background(), SessionPage{Limit: -1})
		Expect(err).To(MatchError("sessions page limit -1: must not be negative"))
	})

	It("answers a wrapped ErrUnknownSession for an unknown cursor", func() {
		s := newTestStore()
		seedPage(s)
		_, err := s.ListSessionsPage(context.Background(), SessionPage{AfterID: "nope", Limit: 5})
		// GetSession appends the id, so pin the cursor context and the
		// sentinel text rather than the store's whole message.
		Expect(err).To(MatchError(And(ContainSubstring("sessions page after cursor nope"),
			ContainSubstring(ErrUnknownSession.Error()))))
	})

	It("pages legacy variable-width timestamps chronologically, each row once", func() {
		s := newTestStore()
		for _, id := range []string{"a-trim", "m-fixed", "z-wide"} {
			if _, err := s.CreateSession(context.Background(), id, "p", "m", "h", "c"); err != nil {
				panic(err)
			}
		}
		// SQL text order (fixed < wide < trimmed) disagrees with the
		// chronological order (trimmed = fixed < wide) at every position.
		mustRawExec(s, `UPDATE sessions SET created_at_utc=? WHERE id='a-trim'`, trimmedEarlier)
		mustRawExec(s, `UPDATE sessions SET created_at_utc=? WHERE id='m-fixed'`, "2026-11-22T02:03:27.131000000Z")
		mustRawExec(s, `UPDATE sessions SET created_at_utc=? WHERE id='z-wide'`, wideLater)
		Expect(pageWalk(s, SessionPage{Limit: 1})).To(Equal([]string{"a-trim", "m-fixed", "z-wide"}))
	})

	It("breaks an equal created_at across page boundaries by id", func() {
		s := newTestStore()
		for _, id := range []string{"z-id", "a-id"} {
			if _, err := s.CreateSession(context.Background(), id, "p", "m", "h", "c"); err != nil {
				panic(err)
			}
		}
		mustRawExec(s, `UPDATE sessions SET created_at_utc=? WHERE id='a-id'`, trimmedEarlier)
		mustRawExec(s, `UPDATE sessions SET created_at_utc=? WHERE id='z-id'`, "2026-11-22T02:03:27.131000000Z")
		Expect(pageWalk(s, SessionPage{Limit: 1})).To(Equal([]string{"a-id", "z-id"}))
	})

	DescribeTable("returns only the parent's children across pages",
		func(afterID string, want []string) {
			s := newTestStore()
			p, _ := pageFamily(s)
			got, err := s.ListSessionsPage(context.Background(), SessionPage{ParentID: p, AfterID: afterID, Limit: 2})
			Expect(err).NotTo(HaveOccurred())
			Expect(pageIDs(got)).To(Equal(want))
		},
		Entry("two of three from the start", "", []string{"c1", "c2"}),
		Entry("the last one after the second child", "c2", []string{"c3"}),
	)

	It("never returns a root or another parent's child for the filter", func() {
		s := newTestStore()
		p, _ := pageFamily(s)
		got, err := s.ListSessionsPage(context.Background(), SessionPage{ParentID: p})
		Expect(err).NotTo(HaveOccurred())
		Expect(pageIDs(got)).To(Equal([]string{"c1", "c2", "c3"}))
	})

	It("answers a non-nil empty page for an unknown parent", func() {
		s := newTestStore()
		pageFamily(s)
		got, err := s.ListSessionsPage(context.Background(), SessionPage{ParentID: "nope"})
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]Session{}))
	})

	DescribeTable("combines the parent filter with the status",
		func(status string, want []string) {
			s := newTestStore()
			p, _ := pageFamily(s)
			got, err := s.ListSessionsPage(context.Background(), SessionPage{ParentID: p, Status: status})
			Expect(err).NotTo(HaveOccurred())
			Expect(pageIDs(got)).To(Equal(want))
		},
		Entry("the completed child alone", "completed", []string{"c2"}),
		Entry("the two active children", "active", []string{"c1", "c3"}),
	)

	It("returns the context error for a cancelled context", func() {
		s := newTestStore()
		seedPage(s)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := s.ListSessionsPage(ctx, SessionPage{Limit: 5})
		Expect(err).To(MatchError(context.Canceled))
	})

	It("returns no rows for a cancelled context", func() {
		s := newTestStore()
		seedPage(s)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		got, _ := s.ListSessionsPage(ctx, SessionPage{Limit: 5})
		Expect(got).To(BeNil())
	})

})

// seedTrimmedExport stores a one-event session whose created_at_utc is a
// trimmed old-format value, and returns the store and session id.
func seedTrimmedExport() (*Store, string) {
	s := newTestStore()
	sid := mustSession(s)
	w, err := s.NewEventWriter(context.Background(), sid)
	if err != nil {
		panic(err)
	}
	if _, err = w.Append(context.Background(), "user", "turn.start", map[string]any{"a": 1}); err != nil {
		panic(err)
	}
	if err = w.Close(); err != nil {
		panic(err)
	}
	if _, err = s.db.Exec(`UPDATE events SET created_at_utc='2026-01-01T00:00:00.131Z' WHERE session_id=?`, sid); err != nil {
		panic(err)
	}
	return s, sid
}

var _ = Describe("Export", func() {
	It("exports a session as canonical JSONL", func() {
		s := newTestStore()
		sid := mustSession(s)
		w, err := s.NewEventWriter(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Append(context.Background(), "user", "turn.start", map[string]any{"b": 2, "a": 1})
		Expect(err).NotTo(HaveOccurred())
		err = w.Close()
		Expect(err).NotTo(HaveOccurred())
		b, err := s.ExportJSONL(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		want := fmt.Sprintf(`{"actor":"user","created_at_utc":%q,"payload":{"a":1,"b":2},"payload_sha256":"`+
			sha256HexStr(`{"a":1,"b":2}`)+`","seq":0,"session_id":%q,"type":"turn.start"}`+"\n",
			evCreatedAt(s, sid), sid)
		Expect(string(b)).To(Equal(want))
	})

	It("renders a trimmed old-format created_at_utc with nine fractional digits", func() {
		s, sid := seedTrimmedExport()
		b, err := s.ExportJSONL(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(ContainSubstring(`"created_at_utc":"2026-01-01T00:00:00.131000000Z"`))
	})

	It("exports a trimmed old-format created_at_utc as the helper's fixed-width rendering", func() {
		s, sid := seedTrimmedExport()
		b, err := s.ExportJSONL(context.Background(), sid)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(ContainSubstring(fmt.Sprintf(`"created_at_utc":%q`, evCreatedAt(s, sid))))
	})
})
