package kiro

import (
	"fmt"
	"log"
	"maps"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

// Account-wide parks stay independent of model access restrictions.
const (
	parkMonthlyLimit  = "monthly limit reached"
	parkSuspended     = "account suspended"
	modelAccessWindow = 15 * time.Minute
)

const jitterPercent = 0.3

type credentialState struct {
	nextSlot time.Time
	issued   uint64 // incremented at dispatch, after any pacing wait
	applied  uint64 // newest confirmed success or parking decision
	parkedTo time.Time
	parkKind ErrorKind
	parkWhy  string
	models   map[string]*modelAccess
}

// Only keep entries for in-flight requests and restricted models. An overlapping
// success for a different model says nothing about this model's availability.
type modelAccess struct {
	active  int
	applied uint64
	until   time.Time
}

// rateLimiter paces requests per credential and remembers conditions Kiro
// reports that outlive a single request. Credential selection, failover and
// the 429 backoff ladder stay with CPA and are not duplicated here.
type rateLimiter struct {
	mu     sync.Mutex
	states map[string]*credentialState
	rng    *rand.Rand
	now    func() time.Time
	sleep  func(time.Duration)
}

var limiter = newRateLimiter()

func newRateLimiter() *rateLimiter {
	return &rateLimiter{
		states: make(map[string]*credentialState),
		// Only jitters request gaps; nothing security-relevant depends on it.
		rng:   rand.New(rand.NewSource(time.Now().UnixNano())), // #nosec G404
		now:   time.Now,
		sleep: time.Sleep,
	}
}

func (rl *rateLimiter) state(authID string) *credentialState {
	st, ok := rl.states[authID]
	if !ok {
		st = &credentialState{}
		rl.states[authID] = st
	}
	return st
}

// interval draws the jittered gap between two requests of one credential. The
// result never exceeds MaxTokenInterval: that value is also the cap admitCredential
// refuses a wait at, so jitter above it would reject a request that is only
// one slot behind.
func (rl *rateLimiter) interval(p config.Pacing) time.Duration {
	gap := p.MinTokenInterval
	if spread := p.MaxTokenInterval - p.MinTokenInterval; spread > 0 {
		gap += time.Duration(rl.rng.Int63n(int64(spread)))
	}
	gap += time.Duration(float64(gap) * jitterPercent * (rl.rng.Float64()*2 - 1))
	if gap <= 0 {
		return 0
	}
	if gap > p.MaxTokenInterval {
		return p.MaxTokenInterval
	}
	return gap
}

// admitCredential refuses a parked credential before any upstream call, then
// paces the request to its slot. The ABI gives the executor no caller context,
// so the wait is capped: a burst that would queue past max_token_interval fails
// over instead of stalling CPA.
func admitCredential(authID, modelID string, cred Credential, cfg config.PluginConfig) error {
	if cred.DisableCooling || authID == "" {
		return nil
	}
	pacing, err := cfg.Durations()
	if err != nil {
		// The config was validated on load, so this only happens for a value
		// written after the fact; pacing is better skipped than failed.
		log.Printf("kiro4cpa: ignoring invalid pacing config: %v", err)
		return nil
	}

	rl := limiter
	rl.mu.Lock()
	st := rl.state(authID)
	now := rl.now()
	if err := st.checkParked(now, modelID); err != nil {
		rl.mu.Unlock()
		return err
	}
	slot := st.nextSlot
	if slot.Before(now) {
		slot = now
	}
	wait := slot.Sub(now)
	if wait > pacing.MaxTokenInterval {
		rl.mu.Unlock()
		return &UpstreamError{
			Status: http.StatusTooManyRequests,
			Kind:   ErrRateLimited,
			Body:   fmt.Sprintf("credential %s is paced for another %v", authID, wait),
		}
	}
	st.nextSlot = slot.Add(rl.interval(pacing))
	rl.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	rl.sleep(wait)
	return nil
}

func (st *credentialState) checkParked(now time.Time, modelID string) error {
	if now.Before(st.parkedTo) {
		return parkedError(st.parkWhy, st.parkKind, st.parkedTo.Sub(now))
	}
	if m := st.models[modelID]; m != nil && now.Before(m.until) {
		// A zero hint would make CPA use its default 12-hour cooldown.
		seconds := (m.until.Sub(now) + time.Second - 1) / time.Second
		return &pluginabi.Error{
			Code: pluginabi.ErrorCodeModelNotFound, HTTPStatus: http.StatusNotFound,
			Message:           "Kiro temporarily restricted access to this model on this credential",
			RetryAfterSeconds: int(seconds),
		}
	}
	return nil
}

type credentialAttempt struct {
	authID  string
	modelID string
	seq     uint64
	started time.Time
}

// Recheck the credential after queueing and encoding the request. Assign the
// sequence here so a waiting request cannot supersede an in-flight one.
func beginAttempt(authID, modelID string, cred Credential) (credentialAttempt, error) {
	if cred.DisableCooling || authID == "" {
		return credentialAttempt{}, nil
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	st := limiter.state(authID)
	now := limiter.now()
	if err := st.checkParked(now, modelID); err != nil {
		return credentialAttempt{}, err
	}
	if st.models == nil {
		st.models = make(map[string]*modelAccess)
	}
	if st.models[modelID] == nil {
		st.models[modelID] = &modelAccess{}
	}
	st.models[modelID].active++
	st.issued++
	return credentialAttempt{authID: authID, modelID: modelID, seq: st.issued, started: now}, nil
}

func (a credentialAttempt) release() {
	if a.seq == 0 {
		return
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	st := limiter.state(a.authID)
	m := st.models[a.modelID]
	m.active--
	if m.active == 0 && !limiter.now().Before(m.until) {
		delete(st.models, a.modelID)
	}
}

// A valid response can restore a credential parked by an earlier concurrent
// call. An HTTP 200 alone is insufficient: Kiro can still fail in-band.
func (a credentialAttempt) completed(response responseState) {
	if a.seq == 0 {
		return
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	st := limiter.state(a.authID)
	m := st.models[a.modelID]
	if a.seq > m.applied {
		m.applied = a.seq
		m.until = time.Time{}
		if response.modelRestricted {
			now := limiter.now()
			m.until = now.Add(modelAccessWindow)
			maps.DeleteFunc(st.models, func(_ string, entry *modelAccess) bool {
				return entry.active == 0 && !now.Before(entry.until)
			})
		}
	}
	if response.modelRestricted {
		return
	}
	if a.seq > st.applied {
		st.applied = a.seq
		st.parkedTo, st.parkKind, st.parkWhy = time.Time{}, ErrUnknown, ""
	}
}

func (a credentialAttempt) failed(err error, cfg config.PluginConfig) {
	defer a.release()
	up, ok := err.(*UpstreamError)
	if !ok || a.seq == 0 {
		return
	}
	var why string
	switch {
	case up.Kind == ErrQuotaExhausted:
		why = parkMonthlyLimit
	case up.Kind == ErrForbidden && isSuspendedBody(up.Body):
		why = parkSuspended
	default:
		return
	}
	pacing, err := cfg.Durations()
	if err != nil {
		return
	}
	limiter.mu.Lock()
	st := limiter.state(a.authID)
	now := limiter.now()
	until := now.Add(pacing.SuspendCooldown)
	if up.Kind == ErrQuotaExhausted {
		// A delayed 402 belongs to the request's original UTC window.
		until = nextUTCMidnight(a.started)
	}
	if a.seq <= st.applied || !now.Before(until) {
		limiter.mu.Unlock()
		return
	}
	st.applied = a.seq
	st.parkedTo, st.parkKind, st.parkWhy = until, up.Kind, why
	limiter.mu.Unlock()
	log.Printf("kiro4cpa: credential %s parked for %v (%s)", a.authID, until.Sub(now).Round(time.Second), why)
}

// parkedError reports a parked credential with the status CPA needs to fail
// over at once instead of retrying the same one.
func parkedError(reason string, kind ErrorKind, remaining time.Duration) *UpstreamError {
	status := http.StatusTooManyRequests
	if kind == ErrQuotaExhausted {
		status = http.StatusPaymentRequired
	} else if kind == ErrForbidden {
		status = http.StatusForbidden
	}
	return &UpstreamError{
		Status: status,
		Kind:   kind,
		Body:   fmt.Sprintf("credential is out of rotation for another %v (%s)", remaining.Round(time.Second), reason),
	}
}

// isSuspendedBody reports the markers Kiro uses for a suspended account.
func isSuspendedBody(body string) bool {
	return strings.Contains(body, "SUSPENDED") || strings.Contains(body, blockedAccountMessage)
}

// nextUTCMidnight is the window applied after a monthly-limit response.
func nextUTCMidnight(now time.Time) time.Time {
	utc := now.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day()+1, 0, 0, 0, 0, time.UTC)
}
