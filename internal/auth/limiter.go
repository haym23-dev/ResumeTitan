package auth

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// attemptLimit and attemptWindow bound the credential endpoints: each key may
// make attemptLimit attempts in a window of attemptWindow, so the 11th attempt
// for one key inside 15 minutes is refused.
const (
	attemptLimit  = 10
	attemptWindow = 15 * time.Minute
)

// Limiter is an in-memory limiter keyed by an arbitrary string. Every key is
// counted on its own, so exhausting one key never affects another: the per-IP
// and per-email limits stay independent. Safe for concurrent use.
type Limiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]*limiterEntry
}

type limiterEntry struct {
	count   int
	resetAt time.Time
}

// NewLimiter returns a Limiter allowing attempts requests per key per window.
func NewLimiter(attempts int, window time.Duration) *Limiter {
	if attempts < 1 {
		attempts = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	return &Limiter{
		limit:   attempts,
		window:  window,
		entries: make(map[string]*limiterEntry),
	}
}

// Allow reports whether key has an attempt left. A true result consumes one.
//
// Attempts are counted in fixed windows that start at the key's first attempt,
// and the count only clears once a whole window has passed. A token bucket
// would let a caller pace attempts out to stay under the average rate and never
// be refused; counting cannot. The cost is a window boundary, where a caller
// can fit up to two windows' worth of attempts across two adjacent windows.
func (l *Limiter) Allow(now time.Time, key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	e, ok := l.entries[key]
	if !ok {
		l.dropEnded(now)
		e = &limiterEntry{resetAt: now.Add(l.window)}
		l.entries[key] = e
	} else if !now.Before(e.resetAt) {
		e.count = 0
		e.resetAt = now.Add(l.window)
	}

	if e.count >= l.limit {
		return false
	}
	e.count++
	return true
}

// dropEnded forgets keys whose window has passed. Their count is stale, so
// dropping one cannot let a caller through, and the map stays proportional to
// the keys used in the current window instead of growing forever. Called with
// l.mu held.
func (l *Limiter) dropEnded(now time.Time) {
	for key, e := range l.entries {
		if !now.Before(e.resetAt) {
			delete(l.entries, key)
		}
	}
}

// clientIP returns the source IP of r, used only as a rate-limit key.
//
// The app is served behind Fly's proxy (see fly.toml), so r.RemoteAddr is the
// proxy, and keying on it would put every user in one bucket. Fly's edge sets
// Fly-Client-IP to the real client and does not let a client override it, so it
// wins when present. X-Forwarded-For is deliberately ignored: its left-most
// entry is attacker-controlled, which would let a caller rotate the value and
// dodge the limit. A different proxy needs a different header here.
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("Fly-Client-IP"); ip != "" {
		return ip
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// allow reports whether this attempt on action may proceed, spending one
// attempt from the per-IP budget and, when the request names an email, one from
// the per-email budget. action names the budget — "login", "signup", "reset",
// "reset:confirm" — so each endpoint keeps its own count and one does not spend
// another's attempts.
//
// An attempt is spent even when the credentials turn out to be wrong, and also
// when they are right: the limit is on requests, which is what makes it hold
// against a caller that mixes guesses with a password it knows.
func (s *Service) allow(r *http.Request, action, email string) bool {
	now := s.now()
	if !s.limiter.Allow(now, action+":ip:"+clientIP(r)) {
		return false
	}
	if email == "" {
		return true
	}
	return s.limiter.Allow(now, action+":email:"+NormalizeEmail(email))
}
