// Package providerhealth owns the provider cooldown file (ADR-014 D6): a small
// JSON hint, shared by every run of the user, naming candidates that recently
// failed and when they may be tried again. It is an adapter: it imports no
// application, runtime or CLI package and satisfies the application's cooldown
// port structurally. The file holds names and expiry times only, never an error
// message, header or credential, and it never affects the session log.
package providerhealth

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	// maxFileSize caps the cooldown file; a larger one is refused on read and
	// never written.
	maxFileSize = 64 << 10
	// lockWait bounds the wait for the advisory lock, in steps of lockPoll;
	// past it the write is skipped, because a missed cooldown only loses a hint.
	lockWait = 200 * time.Millisecond
	lockPoll = 20 * time.Millisecond
)

// Open returns the store for the file at path. It touches nothing on disk but
// refuses an existing directory that is untrusted (not owned by the user, or
// group or world writable, on Unix), so the caller can fall back to its
// in-memory store. A missing directory is created, 0700, on the first write.
func Open(path string, opts Options) (*Store, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Sleep == nil {
		opts.Sleep = time.Sleep
	}
	s := &Store{path: path, opts: opts, rename: os.Rename, foreign: foreignOwner}
	s.tempName = func() string {
		var b [8]byte
		_, _ = rand.Read(b[:])
		return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+"."+hex.EncodeToString(b[:])+".tmp")
	}
	if reason := s.dirReason(); reason != "" {
		return nil, fmt.Errorf("cooldown directory %s is untrusted: %s", filepath.Dir(path), reason)
	}
	return s, nil
}

// Read returns the unexpired cooldowns at now, each clamped to now plus
// MaxCooldown. Any refusal, a missing file or a corrupt one gives an empty map.
func (s *Store) Read(now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	if !s.usable() {
		return out
	}
	raw, _ := s.load()
	over := false
	for key, ms := range raw {
		until := time.UnixMilli(ms)
		if !until.After(now) {
			continue
		}
		if limit := now.Add(s.opts.MaxCooldown); s.opts.MaxCooldown > 0 && until.After(limit) {
			until, over = limit, true
		}
		out[key] = until
	}
	if over { // persist the clamp so the entry expires; a skipped write retries next read
		s.update(func(map[string]int64) bool { return false })
	}
	return out
}

// Mark cools key until the later of until and the expiry already in the file.
// The write is skipped when the file is untrusted or the lock is not won in time.
func (s *Store) Mark(key string, until time.Time) {
	s.update(func(m map[string]int64) bool {
		if ms := until.UnixMilli(); ms > m[key] {
			m[key] = ms
			return true
		}
		return false
	})
}

// Clear removes the cooldown of each key. A file that holds none of them is
// neither locked nor written, so the common success costs one read.
func (s *Store) Clear(keys ...string) {
	if !s.usable() {
		return
	}
	held, _ := s.load()
	present := false
	for _, k := range keys {
		_, ok := held[k]
		present = present || ok
	}
	if !present {
		return
	}
	s.update(func(m map[string]int64) bool {
		changed := false
		for _, k := range keys {
			if _, ok := m[k]; ok {
				delete(m, k)
				changed = true
			}
		}
		return changed
	})
}

// update applies edit to the file's live entries under the advisory lock and
// writes the result when edit reports a change or an expiry was clamped to
// now plus MaxCooldown.
func (s *Store) update(edit func(map[string]int64) bool) {
	if !s.usable() {
		return
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	release, ok := s.lock()
	if !ok {
		return
	}
	defer release()
	m, reason := s.load()
	if reason != "" {
		return
	}
	if m == nil {
		m = map[string]int64{}
	}
	now := s.opts.Now()
	limit := now.Add(s.opts.MaxCooldown).UnixMilli()
	clamped := false
	for k, ms := range m {
		if ms <= now.UnixMilli() {
			delete(m, k)
		} else if s.opts.MaxCooldown > 0 && ms > limit {
			m[k], clamped = limit, true
		}
	}
	if edit(m) || clamped {
		s.write(m)
	}
}

// lock takes the advisory lock on <path>.lock, polling through the injected
// sleep for at most lockWait. The returned func releases and closes it.
func (s *Store) lock() (release func(), ok bool) {
	f, err := os.OpenFile(s.path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false
	}
	for waited := time.Duration(0); ; waited += lockPoll {
		held, err := tryLock(f)
		if err != nil || (held && waited >= lockWait) {
			_ = f.Close()
			return nil, false
		}
		if !held {
			return func() { _ = unlock(f); _ = f.Close() }, true
		}
		s.opts.Sleep(lockPoll)
	}
}

// load reads and parses the file. reason is set when the file is untrusted (a
// symbolic link, not regular, over the cap, foreign-owned or swapped while
// opened) and is also reported once through Warn; a missing or corrupt file
// gives a nil map and no reason.
func (s *Store) load() (m map[string]int64, reason string) {
	fi, err := os.Lstat(s.path)
	if err != nil {
		return nil, ""
	}
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		reason = "the file is a symbolic link"
	case !fi.Mode().IsRegular():
		reason = "the file is not a regular file"
	case fi.Size() > maxFileSize:
		reason = "the file is over 64 KiB"
	case s.foreign(fi):
		reason = "the file is not owned by the user"
	}
	if reason != "" {
		s.warn(reason)
		return nil, reason
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, ""
	}
	defer func() { _ = f.Close() }()
	if opened, err := f.Stat(); err != nil || !os.SameFile(fi, opened) {
		s.warn("the file changed while it was opened")
		return nil, "the file changed while it was opened"
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil || len(data) > maxFileSize || json.Unmarshal(data, &m) != nil {
		return nil, ""
	}
	return m, ""
}

// write replaces the file with m: an O_EXCL temp file in the same directory,
// mode 0600, renamed over it (once more if the first rename fails). A failure
// leaves no temp file behind and is otherwise silent: the file is a hint.
func (s *Store) write(m map[string]int64) {
	data, err := json.Marshal(m)
	if err != nil || len(data) > maxFileSize {
		return
	}
	name := s.tempName()
	f, err := os.OpenFile(filepath.Clean(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return // never remove a file this call did not create
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr != nil || cerr != nil {
		_ = os.Remove(name)
		return
	}
	if err := s.rename(name, s.path); err != nil {
		if err = s.rename(name, s.path); err != nil {
			_ = os.Remove(name)
		}
	}
}

// usable reports whether the directory is trusted, warning once when it is not.
func (s *Store) usable() bool {
	reason := s.dirReason()
	if reason != "" {
		s.warn(reason)
	}
	return reason == ""
}

// dirReason says why an existing directory cannot be trusted, or "".
func (s *Store) dirReason() string {
	fi, err := os.Stat(filepath.Dir(s.path))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return ""
	case err != nil:
		return "the directory cannot be read"
	case !fi.IsDir():
		return "the directory is not a directory"
	case s.foreign(fi):
		return "the directory is not owned by the user"
	case openToOthers(fi):
		return "the directory is writable by group or others"
	}
	return ""
}

// warn reports a reason through Warn, once per Store.
func (s *Store) warn(reason string) {
	if s.opts.Warn == nil {
		return
	}
	s.once.Do(func() { s.opts.Warn(reason) })
}
