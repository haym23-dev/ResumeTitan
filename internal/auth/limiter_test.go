package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"resumetitan/internal/httpx"
)

// limiterNow is a fixed clock so every run sees the same windows; the limiter
// measures elapsed time, and wall-clock tests would flake.
var limiterNow = time.Unix(1_700_000_000, 0)

func TestLimiterAllowsBurstThenRefuses(t *testing.T) {
	l := NewLimiter(attemptLimit, attemptWindow)

	for i := 1; i <= attemptLimit; i++ {
		if !l.Allow(limiterNow, "email:a@example.com") {
			t.Fatalf("attempt %d was refused, want allowed", i)
		}
	}
	if l.Allow(limiterNow, "email:a@example.com") {
		t.Fatalf("attempt %d was allowed, want refused", attemptLimit+1)
	}
}

func TestLimiterKeepsKeysIndependent(t *testing.T) {
	l := NewLimiter(attemptLimit, attemptWindow)

	for i := 0; i < attemptLimit; i++ {
		if !l.Allow(limiterNow, "ip:203.0.113.7") {
			t.Fatalf("attempt %d was refused early", i+1)
		}
	}
	if l.Allow(limiterNow, "ip:203.0.113.7") {
		t.Fatal("exhausted key was allowed")
	}
	if !l.Allow(limiterNow, "ip:198.51.100.9") {
		t.Fatal("a different key should start with a full budget")
	}
}

// TestLimiterHoldsTheWindowRate spreads the attempts across the window instead
// of hammering them at one instant: ten evenly spaced attempts leave no credit
// for an eleventh, which is the story's "the 11th failed login in 15 minutes
// gets 429" (rather than only holding for a rapid burst).
func TestLimiterHoldsTheWindowRate(t *testing.T) {
	l := NewLimiter(attemptLimit, attemptWindow)
	step := attemptWindow / attemptLimit

	for i := 1; i <= attemptLimit; i++ {
		if !l.Allow(limiterNow.Add(time.Duration(i-1)*step), "k") {
			t.Fatalf("attempt %d was refused, want allowed", i)
		}
	}
	if l.Allow(limiterNow.Add(time.Duration(attemptLimit-1)*step+time.Second), "k") {
		t.Fatal("the 11th attempt inside the window was allowed")
	}
}

func TestLimiterRefillsAfterWindow(t *testing.T) {
	l := NewLimiter(attemptLimit, attemptWindow)

	for i := 0; i < attemptLimit; i++ {
		l.Allow(limiterNow, "k")
	}
	if l.Allow(limiterNow, "k") {
		t.Fatal("refused attempt was allowed")
	}
	if !l.Allow(limiterNow.Add(attemptWindow), "k") {
		t.Fatal("key did not refill after a full window")
	}
}

func TestLimiterRefusalDoesNotResetTheKey(t *testing.T) {
	l := NewLimiter(attemptLimit, attemptWindow)

	for i := 0; i < attemptLimit; i++ {
		l.Allow(limiterNow, "k")
	}
	// A refused attempt must not hand the budget back.
	for i := 0; i < 5; i++ {
		if l.Allow(limiterNow.Add(time.Duration(i)*time.Second), "k") {
			t.Fatalf("refused attempt %d was allowed", i+1)
		}
	}
}

func TestLimiterDropsIdleKeys(t *testing.T) {
	l := NewLimiter(attemptLimit, attemptWindow)

	l.Allow(limiterNow, "stale")
	l.Allow(limiterNow.Add(attemptWindow/2), "fresh")

	// A new key arriving a full window later sweeps the idle ones.
	l.Allow(limiterNow.Add(attemptWindow), "new")

	if _, ok := l.entries["stale"]; ok {
		t.Error("idle key was not dropped")
	}
	if _, ok := l.entries["fresh"]; !ok {
		t.Error("key touched inside the window was dropped")
	}
}

// TestClientIPPrefersEdgeHeader covers the Fly case, where RemoteAddr is the
// proxy and only the edge-set header names the user.
func TestClientIPPrefersEdgeHeader(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "172.16.0.1:443"
	req.Header.Set("Fly-Client-IP", "203.0.113.7")

	if got := clientIP(req); got != "203.0.113.7" {
		t.Errorf("clientIP() = %q, want the edge header value", got)
	}
}

func TestClientIPFallsBackToRemoteAddr(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "203.0.113.7:51820"

	if got := clientIP(req); got != "203.0.113.7" {
		t.Errorf("clientIP() = %q, want 203.0.113.7", got)
	}
}

// doJSONFrom is doJSON with an explicit source address, for tests that need to
// tell one client IP from another.
func doJSONFrom(t *testing.T, handler http.HandlerFunc, remoteAddr, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remoteAddr
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestLoginThrottledAfterRepeatedAttempts(t *testing.T) {
	s := newTestService(t)
	s.now = func() time.Time { return limiterNow }
	if _, _, err := s.Signup(context.Background(), "target@example.com", "", "supersecret1"); err != nil {
		t.Fatalf("Signup: %v", err)
	}

	for i := 1; i <= attemptLimit; i++ {
		rec := doJSON(t, s.LoginHandler(), `{"email":"target@example.com","password":"wrongpassword1"}`)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401; body = %s", i, rec.Code, rec.Body)
		}
	}

	rec := doJSON(t, s.LoginHandler(), `{"email":"target@example.com","password":"wrongpassword1"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("attempt %d: status = %d, want 429; body = %s", attemptLimit+1, rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), string(httpx.CodeTooManyRequests)) {
		t.Errorf("body = %s, want code %q", rec.Body, httpx.CodeTooManyRequests)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Errorf("a throttled login set a cookie: %v", rec.Result().Cookies())
	}

	// A refused attempt must not reset the budget.
	if again := doJSON(t, s.LoginHandler(), `{"email":"target@example.com","password":"wrongpassword1"}`); again.Code != http.StatusTooManyRequests {
		t.Errorf("follow-up status = %d, want 429", again.Code)
	}

	// The right password is throttled as well: the limit counts requests, not
	// failures, so guesses cannot be mixed with a password the caller knows.
	right := doJSON(t, s.LoginHandler(), `{"email":"target@example.com","password":"supersecret1"}`)
	if right.Code != http.StatusTooManyRequests {
		t.Errorf("correct password status = %d, want 429", right.Code)
	}
}

func TestLoginThrottleIsIsolatedPerEmailAndIP(t *testing.T) {
	s := newTestService(t)
	s.now = func() time.Time { return limiterNow }
	for _, email := range []string{"a@example.com", "b@example.com"} {
		if _, _, err := s.Signup(context.Background(), email, "", "supersecret1"); err != nil {
			t.Fatalf("Signup(%s): %v", email, err)
		}
	}

	for i := 0; i < attemptLimit; i++ {
		if rec := doJSON(t, s.LoginHandler(), `{"email":"a@example.com","password":"wrongpassword1"}`); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, rec.Code)
		}
	}

	// The exhausted email stays throttled from a fresh IP.
	blocked := doJSONFrom(t, s.LoginHandler(), "198.51.100.9:1234", `{"email":"a@example.com","password":"supersecret1"}`)
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled email from a new IP: status = %d, want 429", blocked.Code)
	}

	// Another email from another IP is unaffected.
	other := doJSONFrom(t, s.LoginHandler(), "203.0.113.7:1234", `{"email":"b@example.com","password":"supersecret1"}`)
	if other.Code != http.StatusOK {
		t.Fatalf("other email: status = %d, want 200; body = %s", other.Code, other.Body)
	}
}
