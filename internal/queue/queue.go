package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// SlotInfo describes an active or queued bandwidth test session for the dashboard.
type SlotInfo struct {
	SessionID string    `json:"session_id"`
	Site      string    `json:"site"`
	IP        string    `json:"ip"`
	Phase     string    `json:"phase"` // queued, ready, download, upload
	Position  int       `json:"position"`
	ETASec    int       `json:"eta_sec"`
	StartedAt time.Time `json:"started_at"`
}

// Snapshot represents the current speed-test queue state.
type Snapshot struct {
	Active  *SlotInfo  `json:"active,omitempty"`
	Waiting []SlotInfo `json:"waiting,omitempty"`
}

type waiter struct {
	id       string
	site     string
	ip       string
	notify   func(pos int, etaSec int)
	granted  chan *Lease
	canceled chan struct{}
}

// Lease grants temporary exclusive access to run download/upload throughput tests.
type Lease struct {
	Token   string
	sched   *Scheduler
	once    sync.Once
	timer   *time.Timer
}

// Release frees the active slot and wakes the next queued tester.
func (l *Lease) Release() {
	l.once.Do(func() {
		if l.timer != nil {
			l.timer.Stop()
		}
		l.sched.releaseToken(l.Token)
	})
}

// Scheduler serializes bandwidth tests so simultaneous branch testers do not starve the server link.
type Scheduler struct {
	mu           sync.Mutex
	estPerRunSec int
	maxLease     time.Duration
	active       *activeLease
	waiters      []*waiter
	onChange     func(Snapshot)
}

type activeLease struct {
	token string
	info  SlotInfo
	lease *Lease
}

// New creates a FIFO speed-test scheduler.
func New(estPerRunSec int, maxLease time.Duration, onChange func(Snapshot)) *Scheduler {
	if estPerRunSec < 4 {
		estPerRunSec = 12
	}
	if maxLease <= 0 {
		maxLease = 40 * time.Second
	}
	return &Scheduler{
		estPerRunSec: estPerRunSec,
		maxLease:     maxLease,
		onChange:     onChange,
	}
}

func randomToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Acquire waits in FIFO order until the bandwidth slot is free or ctx is canceled.
func (s *Scheduler) Acquire(ctx context.Context, sessionID, site, ip string, onQueueUpdate func(pos int, etaSec int)) (*Lease, error) {
	s.mu.Lock()
	if s.active == nil && len(s.waiters) == 0 {
		lease := s.grantLocked(sessionID, site, ip)
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.emitChange(snap)
		return lease, nil
	}

	w := &waiter{
		id:       sessionID,
		site:     site,
		ip:       ip,
		notify:   onQueueUpdate,
		granted:  make(chan *Lease, 1),
		canceled: make(chan struct{}),
	}
	s.waiters = append(s.waiters, w)
	pos := len(s.waiters)
	eta := s.etaForPositionLocked(pos)
	snap := s.snapshotLocked()
	s.mu.Unlock()

	if onQueueUpdate != nil {
		onQueueUpdate(pos, eta)
	}
	s.emitChange(snap)

	select {
	case lease := <-w.granted:
		return lease, nil
	case <-ctx.Done():
		close(w.canceled)
		s.removeWaiter(w)
		return nil, ctx.Err()
	}
}

func (s *Scheduler) grantLocked(sessionID, site, ip string) *Lease {
	tok := randomToken()
	lease := &Lease{
		Token: tok,
		sched: s,
	}
	lease.timer = time.AfterFunc(s.maxLease, func() {
		lease.Release()
	})
	s.active = &activeLease{
		token: tok,
		lease: lease,
		info: SlotInfo{
			SessionID: sessionID,
			Site:      site,
			IP:        ip,
			Phase:     "ready",
			Position:  0,
			StartedAt: time.Now(),
		},
	}
	return lease
}

func (s *Scheduler) removeWaiter(target *waiter) {
	var updates []func()
	var snap Snapshot
	changed := false

	s.mu.Lock()
	for i, w := range s.waiters {
		if w == target {
			s.waiters = append(s.waiters[:i], s.waiters[i+1:]...)
			changed = true
			break
		}
	}
	// If race occurred where it was already popped and granted, release that lease!
	select {
	case lease := <-target.granted:
		s.mu.Unlock()
		lease.Release()
		return
	default:
	}

	if changed {
		updates = s.collectWaiterUpdatesLocked()
		snap = s.snapshotLocked()
	}
	s.mu.Unlock()

	for _, fn := range updates {
		fn()
	}
	if changed {
		s.emitChange(snap)
	}
}

func (s *Scheduler) releaseToken(token string) {
	var updates []func()
	var snap Snapshot

	s.mu.Lock()
	if s.active == nil || s.active.token != token {
		s.mu.Unlock()
		return
	}
	s.active = nil

	for len(s.waiters) > 0 {
		next := s.waiters[0]
		s.waiters = s.waiters[1:]
		select {
		case <-next.canceled:
			continue
		default:
		}
		lease := s.grantLocked(next.id, next.site, next.ip)
		next.granted <- lease
		break
	}
	updates = s.collectWaiterUpdatesLocked()
	snap = s.snapshotLocked()
	s.mu.Unlock()

	for _, fn := range updates {
		fn()
	}
	s.emitChange(snap)
}

func (s *Scheduler) etaForPositionLocked(pos int) int {
	remActive := s.estPerRunSec
	if s.active != nil {
		elapsed := int(time.Since(s.active.info.StartedAt).Seconds())
		remActive = s.estPerRunSec - elapsed
		if remActive < 2 {
			remActive = 2
		}
	}
	return remActive + (pos-1)*s.estPerRunSec
}

func (s *Scheduler) collectWaiterUpdatesLocked() []func() {
	fns := make([]func(), 0, len(s.waiters))
	for i, w := range s.waiters {
		if w.notify == nil {
			continue
		}
		pos := i + 1
		eta := s.etaForPositionLocked(pos)
		fn := w.notify
		fns = append(fns, func() { fn(pos, eta) })
	}
	return fns
}

// SetPhase updates the active slot's current phase ("download" or "upload") and validates token ownership.
func (s *Scheduler) SetPhase(token, phase string) bool {
	s.mu.Lock()
	if s.active == nil || s.active.token != token {
		s.mu.Unlock()
		return false
	}
	s.active.info.Phase = phase
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.emitChange(snap)
	return true
}

// Snapshot returns the current queue state.
func (s *Scheduler) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Scheduler) snapshotLocked() Snapshot {
	var out Snapshot
	if s.active != nil {
		cp := s.active.info
		out.Active = &cp
	}
	if len(s.waiters) > 0 {
		out.Waiting = make([]SlotInfo, len(s.waiters))
		for i, w := range s.waiters {
			out.Waiting[i] = SlotInfo{
				SessionID: w.id,
				Site:      w.site,
				IP:        w.ip,
				Phase:     "queued",
				Position:  i + 1,
				ETASec:    s.etaForPositionLocked(i + 1),
			}
		}
	}
	return out
}

func (s *Scheduler) emitChange(snap Snapshot) {
	if s.onChange != nil {
		s.onChange(snap)
	}
}
