//go:build !windows

package providerhealth

import (
	"os"
	"path/filepath"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// ownedBy is a FileInfo whose owner is uid.
type ownedBy struct {
	os.FileInfo
	uid uint32
}

func (o ownedBy) Sys() any { return &syscall.Stat_t{Uid: o.uid} }

var _ = Describe("The cooldown file on Unix", func() {
	mode := func(path string) os.FileMode {
		info, err := os.Stat(path)
		if err != nil {
			panic(err)
		}
		return info.Mode().Perm()
	}

	It("writes the file with mode 0600", func() {
		r := newRig()
		r.store.Mark(headKey, epoch.Add(5*time.Minute))
		Expect(mode(r.path)).To(Equal(os.FileMode(0o600)))
	})

	It("creates its directory with mode 0700", func() {
		r := &rig{path: filepath.Join(GinkgoT().TempDir(), "made", "health.json")}
		r.store = r.open(r.path)
		r.store.Mark(headKey, epoch.Add(5*time.Minute))
		Expect(mode(filepath.Dir(r.path))).To(Equal(os.FileMode(0o700)))
	})

	It("refuses to open in an existing group-writable directory, saying why", func() {
		dir := GinkgoT().TempDir()
		mustDo(os.Chmod(dir, 0o770))
		_, err := Open(filepath.Join(dir, "health.json"), Options{})
		Expect(err).To(MatchError(ContainSubstring("writable by group or others")))
	})

	It("reads nothing once the directory has become group-writable", func() {
		r := newRig()
		r.plant(`{` + entry(headKey, time.Minute) + `}`)
		mustDo(os.Chmod(filepath.Dir(r.path), 0o770))
		Expect(r.store.Read(epoch)).To(BeEmpty())
	})

	It("takes a file owned by another user as foreign", func() {
		info, err := os.Stat(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		Expect(foreignOwner(ownedBy{info, uint32(os.Geteuid()) + 1})).To(BeTrue())
	})

	Context("through a symbolic link", func() {
		link := func() *rig {
			r := newRig()
			target := filepath.Join(filepath.Dir(r.path), "target.json")
			if err := os.WriteFile(target, []byte(`{`+entry(headKey, time.Minute)+`}`), 0o600); err != nil {
				panic(err)
			}
			if err := os.Symlink(target, r.path); err != nil {
				panic(err)
			}
			return r
		}

		It("refuses the file, which would otherwise park the candidate", func() {
			Expect(link().store.Read(epoch)).To(BeEmpty())
		})

		It("says why it refused it", func() {
			r := link()
			r.store.Read(epoch)
			Expect(r.warnings).To(ConsistOf(ContainSubstring("symbolic link")))
		})
	})
})
