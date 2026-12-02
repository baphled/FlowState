package providerhealth

import (
	"os"
	"sync"
	"time"
)

// Options are the Store's seams; a zero field takes its production value.
type Options struct {
	// MaxCooldown clamps every expiry to now plus this, and the first Read or
	// write that sees a longer one stores the clamp, so a far-future entry
	// expires and cannot park a candidate. Zero means no clamp is applied.
	MaxCooldown time.Duration
	// Now is the clock, time.Now when nil.
	Now func() time.Time
	// Sleep waits between attempts to take the lock, time.Sleep when nil. The
	// total wait is bounded by lockWait whatever the clock does.
	Sleep func(time.Duration)
	// Warn receives the reason the file is untrusted, at most once per Store.
	Warn func(reason string)
}

// Store is the cooldown file: a JSON object of "provider/model" or
// "provider/*" to a Unix millisecond expiry, shared by every run of the user.
// It is a hint: no method fails, and an untrusted or unreadable file means
// nothing is cooling. It satisfies the application's cooldown port structurally.
type Store struct {
	path string
	opts Options
	once sync.Once

	// rename, tempName and foreign are specs' seams for the write mechanics and
	// the owner check.
	rename   func(oldPath, newPath string) error
	tempName func() string
	foreign  func(os.FileInfo) bool
}
