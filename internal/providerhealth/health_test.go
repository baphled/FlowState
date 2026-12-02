package providerhealth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var (
	epoch    = time.Unix(1_000_000, 0)
	headKey  = "z.ai/glm-5.3"
	wideKey  = "z.ai/*"
	otherKey = "anthropic/claude-sonnet-5-5"
)

// rig is one store in a temporary directory with an injected clock, a sleep that
// only records, and a warning log.
type rig struct {
	path     string
	store    *Store
	sleeps   []time.Duration
	warnings []string
}

func newRig() *rig {
	r := &rig{path: filepath.Join(GinkgoT().TempDir(), "health.json")}
	r.store = r.open(r.path)
	return r
}

// open makes a store over path that records its sleeps and warnings; a wait
// that never ends panics instead of hanging the spec.
func (r *rig) open(path string) *Store {
	s, err := Open(path, Options{
		MaxCooldown: time.Hour,
		Now:         func() time.Time { return epoch },
		Sleep: func(d time.Duration) {
			r.sleeps = append(r.sleeps, d)
			if len(r.sleeps) > 1000 {
				panic("the lock wait is unbounded")
			}
		},
		Warn: func(reason string) { r.warnings = append(r.warnings, reason) },
	})
	if err != nil {
		panic(err)
	}
	return s
}

func (r *rig) waited() time.Duration {
	var total time.Duration
	for _, d := range r.sleeps {
		total += d
	}
	return total
}

// plant writes raw bytes as the cooldown file.
func (r *rig) plant(content string) {
	if err := os.WriteFile(r.path, []byte(content), 0o600); err != nil {
		panic(err)
	}
}

// entry is one cooldown file entry expiring after d.
func entry(key string, d time.Duration) string {
	return `"` + key + `":` + strconv.FormatInt(epoch.Add(d).UnixMilli(), 10)
}

// holdLock takes the advisory lock on a separate handle, as another process would.
func holdLock(path string) {
	f, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	if held, err := tryLock(f); err != nil || held {
		panic("the lock was not free")
	}
	DeferCleanup(func() { _ = f.Close() })
}

// lockFree reports whether the lock can be taken now, which proves no handle holds it.
func lockFree(path string) bool {
	f, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	defer func() { _ = f.Close() }()
	held, err := tryLock(f)
	return err == nil && !held
}

// mustDo panics on a setup error, so a broken fixture is not read as a failed spec.
func mustDo(err error) {
	if err != nil {
		panic(err)
	}
}

// awaitClosed waits, bounded, for done to close; a writer that never finishes
// fails the spec by panic instead of hanging it.
func awaitClosed(done <-chan struct{}) {
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		panic("the writers did not finish within 10s")
	}
}

func names(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		panic(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

var _ = Describe("The cooldown file", func() {
	It("reads back a cooldown it was given", func() {
		r := newRig()
		r.store.Mark(headKey, epoch.Add(5*time.Minute))
		Expect(r.store.Read(epoch)).To(Equal(map[string]time.Time{headKey: epoch.Add(5 * time.Minute)}))
	})

	It("keeps the later expiry when an earlier one is marked", func() {
		r := newRig()
		r.store.Mark(headKey, epoch.Add(5*time.Minute))
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(r.store.Read(epoch)[headKey]).To(Equal(epoch.Add(5 * time.Minute)))
	})

	It("drops an expired entry on read", func() {
		r := newRig()
		r.plant(`{` + entry(headKey, -time.Second) + `}`)
		Expect(r.store.Read(epoch)).To(BeEmpty())
	})

	It("drops an expired entry when it writes", func() {
		r := newRig()
		r.plant(`{` + entry(headKey, -time.Second) + `}`)
		r.store.Mark(otherKey, epoch.Add(time.Minute))
		data, err := os.ReadFile(r.path)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).NotTo(ContainSubstring(headKey))
	})

	It("holds names and expiry times only", func() {
		r := newRig()
		r.store.Mark(headKey, epoch.Add(time.Minute))
		var raw map[string]int64
		data, err := os.ReadFile(r.path)
		if err != nil {
			panic(err)
		}
		mustDo(json.Unmarshal(data, &raw))
		Expect(raw).To(Equal(map[string]int64{headKey: epoch.Add(time.Minute).UnixMilli()}))
	})

	It("reads a missing file as nothing cooling", func() {
		Expect(newRig().store.Read(epoch)).To(BeEmpty())
	})

	It("reads a corrupt file as nothing cooling", func() {
		r := newRig()
		r.plant(`{"z.ai/glm-5.3": `)
		Expect(r.store.Read(epoch)).To(BeEmpty())
	})

	It("replaces a corrupt file on the next mark", func() {
		r := newRig()
		r.plant(`not json`)
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(r.store.Read(epoch)).To(HaveKey(headKey))
	})

	It("clamps a far-future expiry to the longest cooldown", func() {
		r := newRig()
		r.plant(`{` + entry(headKey, 1000*time.Hour) + `}`)
		Expect(r.store.Read(epoch)[headKey]).To(Equal(epoch.Add(time.Hour)))
	})

	It("persists the clamp so a far-future entry expires", func() {
		r := newRig()
		r.plant(`{` + entry(headKey, 1000*time.Hour) + `}`)
		r.store.Read(epoch)
		Expect(r.store.Read(epoch.Add(time.Hour + time.Second))).To(BeEmpty())
	})

	It("clears the entries it is given and keeps the rest", func() {
		r := newRig()
		r.plant(`{` + entry(headKey, time.Minute) + `,` + entry(wideKey, time.Minute) + `,` + entry(otherKey, time.Minute) + `}`)
		r.store.Clear(headKey, wideKey)
		Expect(r.store.Read(epoch)).To(HaveLen(1))
	})

	It("creates no file when it clears an absent entry", func() {
		r := newRig()
		r.store.Clear(headKey)
		Expect(names(filepath.Dir(r.path))).To(BeEmpty())
	})
})

var _ = Describe("The cooldown file when it is untrusted", func() {
	foreignFile := func(s *Store) { s.foreign = func(fi os.FileInfo) bool { return !fi.IsDir() } }
	foreignDir := func(s *Store) { s.foreign = func(fi os.FileInfo) bool { return fi.IsDir() } }
	// untrusted plants a file that would park the candidate were it trusted, then breaks the trust.
	untrusted := func(r *rig, tweak func(*Store), body string) {
		r.plant(`{` + entry(headKey, time.Minute) + `}` + body)
		tweak(r.store)
	}
	oversize := func() string { return strings.Repeat(" ", maxFileSize) }
	none := func(*Store) {}

	DescribeTable("reads nothing",
		func(tweak func(*Store), body string) {
			r := newRig()
			untrusted(r, tweak, body)
			Expect(r.store.Read(epoch)).To(BeEmpty())
		},
		Entry("from an oversize file", none, oversize()),
		Entry("from a foreign-owned file", foreignFile, ""),
		Entry("in a directory the user does not own", foreignDir, ""),
	)

	DescribeTable("says why, once",
		func(tweak func(*Store), body, reason string) {
			r := newRig()
			untrusted(r, tweak, body)
			r.store.Read(epoch)
			r.store.Read(epoch)
			Expect(r.warnings).To(ConsistOf(ContainSubstring(reason)))
		},
		Entry("an oversize file", none, oversize(), "64 KiB"),
		Entry("a foreign-owned file", foreignFile, "", "file is not owned by the user"),
		Entry("a directory the user does not own", foreignDir, "", "directory is not owned by the user"),
	)

	It("does not write over a foreign-owned file", func() {
		r := newRig()
		r.plant(`{}`)
		foreignFile(r.store)
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(os.ReadFile(r.path)).To(Equal([]byte(`{}`)))
	})

	It("writes nothing into a directory the user does not own", func() {
		r := newRig()
		foreignDir(r.store)
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(names(filepath.Dir(r.path))).To(BeEmpty())
	})

	It("refuses a directory where the file belongs", func() {
		r := newRig()
		mustDo(os.Mkdir(r.path, 0o700))
		r.store.Read(epoch)
		Expect(r.warnings).To(ConsistOf(ContainSubstring("not a regular file")))
	})
})

var _ = Describe("The cooldown file write", func() {
	It("skips the write when the lock stays held, after waiting through the injected sleep", func() {
		r := newRig()
		holdLock(r.path)
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(r.waited()).To(Equal(lockWait))
	})

	It("writes nothing while the lock is held", func() {
		r := newRig()
		holdLock(r.path)
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(r.store.Read(epoch)).To(BeEmpty())
	})

	It("releases the lock after a write", func() {
		r := newRig()
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(lockFree(r.path)).To(BeTrue())
	})

	Context("when the rename fails", func() {
		failing := func() *rig {
			r := newRig()
			r.store.rename = func(string, string) error { return os.ErrPermission }
			r.store.Mark(headKey, epoch.Add(time.Minute))
			return r
		}

		It("leaves no temporary file in the directory", func() {
			r := failing()
			Expect(names(filepath.Dir(r.path))).To(ConsistOf("health.json.lock"))
		})

		It("leaves no lock handle open", func() {
			r := failing()
			Expect(lockFree(r.path)).To(BeTrue())
		})

	})

	It("succeeds when only the first rename fails", func() {
		r := newRig()
		first := true
		r.store.rename = func(oldPath, newPath string) error {
			if first {
				first = false
				return os.ErrPermission
			}
			return os.Rename(oldPath, newPath)
		}
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(r.store.Read(epoch)).To(HaveKey(headKey))
	})

	It("writes through a temporary file in the file's own directory", func() {
		r := newRig()
		var from string
		r.store.rename = func(oldPath, newPath string) error {
			from = oldPath
			return os.Rename(oldPath, newPath)
		}
		r.store.Mark(headKey, epoch.Add(time.Minute))
		Expect(filepath.Dir(from)).To(Equal(filepath.Dir(r.path)))
	})

	Context("with a file already at the temporary name", func() {
		sentinel := func() (*rig, string) {
			r := newRig()
			name := filepath.Join(filepath.Dir(r.path), "taken.tmp")
			if err := os.WriteFile(name, []byte("sentinel"), 0o600); err != nil {
				panic(err)
			}
			r.store.tempName = func() string { return name }
			r.store.Mark(headKey, epoch.Add(time.Minute))
			return r, name
		}

		It("does not overwrite it, because the temporary file is created exclusively", func() {
			_, name := sentinel()
			Expect(os.ReadFile(name)).To(Equal([]byte("sentinel")))
		})

		It("skips the write", func() {
			r, _ := sentinel()
			Expect(r.store.Read(epoch)).To(BeEmpty())
		})
	})

	It("keeps the later expiry when two writers overlap", func() {
		r := newRig()
		other := newRig().open(r.path)
		inside, polled, finished, once := make(chan struct{}), make(chan struct{}), make(chan struct{}), new(sync.Once)
		var wg sync.WaitGroup
		r.store.rename = func(oldPath, newPath string) error {
			close(inside)
			select { // the second writer has either waited on the lock or run to its end
			case <-polled:
			case <-finished:
			}
			return os.Rename(oldPath, newPath)
		}
		release := make(chan struct{})
		other.opts.Sleep = func(time.Duration) {
			once.Do(func() { close(polled) })
			<-release
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			r.store.Mark(headKey, epoch.Add(time.Minute))
			close(release)
		}()
		go func() {
			defer wg.Done()
			<-inside
			other.Mark(headKey, epoch.Add(5*time.Minute))
			close(finished)
		}()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		awaitClosed(done)
		Expect(r.store.Read(epoch)[headKey]).To(Equal(epoch.Add(5 * time.Minute)))
	})
})
