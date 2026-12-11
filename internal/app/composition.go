// Package app wires the M1 runtime graph explicitly: store, tool
// registry and per-session allowlisted tool loops. Composition is
// plain configuration with no ambient globals or package-level
// singletons: building twice from the same Dependencies yields two
// independent but identically-shaped graphs (M1-COMPOSITION).
package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/tool"
)

// validate rejects incomplete wiring instead of panicking later.
func (d *Dependencies) validate() error {
	if d.Store == nil {
		return errors.New("app: store must not be nil")
	}
	if d.Registry == nil {
		return errors.New("app: registry must not be nil")
	}
	return nil
}

// Wire builds the composition graph from Dependencies. Identical
// dependencies produce identical wiring; it performs no I/O.
func Wire(deps *Dependencies) (*Composition, error) {
	if deps == nil {
		return nil, errors.New("app: dependencies must not be nil")
	}
	if err := deps.validate(); err != nil {
		return nil, err
	}
	allow := make(map[string]bool, len(deps.Allowlist))
	for _, n := range deps.Allowlist {
		allow[n] = true
	}
	return &Composition{store: deps.Store, registry: deps.Registry, allow: allow}, nil
}

// Store exposes the wired store for session lifecycle calls.
func (c *Composition) Store() *store.Store { return c.store }

// SessionRepo exposes the consumer-side session-persistence port
// (DB-abstraction ADR packet B-2). Consumers should depend on this
// interface, not on *store.Store.
func (c *Composition) SessionRepo() SessionRepo { return c.store }

// EventLog exposes the consumer-side event-persistence port.
func (c *Composition) EventLog() EventLog { return c.store }

// Registry exposes the wired tool registry.
func (c *Composition) Registry() *tool.Registry { return c.registry }

// Allowed reports whether name is wired into the allowlist.
func (c *Composition) Allowed(name string) bool { return c.allow[name] }

// ErrReservationSettle marks a failure to settle a cancelled session's
// budget reservation; the session itself is already cancelled (code
// internal).
var ErrReservationSettle = errors.New("reservation_settle_failed")

// CancelSession transitions an active or paused session to
// cancelled (session.cancelled event) so cmd stays app-only. The
// cancel is committed before the session's budget reservation is
// settled; if settling fails the cancelled session is still returned
// together with an error wrapping ErrReservationSettle, so a caller
// can report the failure without treating the session as uncancelled
// (a second cancel would only answer session_terminal). A session whose
// event writer another run holds is store.ErrSessionBusy (session_busy):
// nothing is cancelled and the session stays as it was.
func CancelSession(ctx context.Context, st *store.Store, id string) (*store.Session, error) {
	sess, err := session.Close(ctx, st, id)
	if errors.Is(err, store.ErrWriterExists) {
		return nil, fmt.Errorf("%w: session %s is held by a running writer: %w", store.ErrSessionBusy, id, err)
	}
	if err != nil {
		return sess, err
	}
	if serr := st.SetReservationCharged(ctx, id); serr != nil {
		return sess, fmt.Errorf("%w: session %s is cancelled: %v", ErrReservationSettle, id, serr)
	}
	return sess, nil
}

// Close releases the loop's event-writer registration.
func (h *LoopHandle) Close() error { return h.close() }

// SessionLoop wires a tool loop for one session through the store's
// single serialized event writer.
func (c *Composition) SessionLoop(ctx context.Context, sessionID string) (*LoopHandle, error) {
	w, err := c.store.NewEventWriter(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	l, err := tool.NewLoop(c.registry, w, c.allowNames())
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	return &LoopHandle{Loop: l, close: w.Close}, nil
}

// allowNames renders the allowlist set as a slice; order is not
// significant to the loop, which consults it by name.
func (c *Composition) allowNames() []string {
	names := make([]string, 0, len(c.allow))
	for n := range c.allow {
		names = append(names, n)
	}
	return names
}
