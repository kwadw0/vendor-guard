package middleware

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"preuvio/utils"
)

var errRateLimited = errors.New("too many requests, slow down")

// RateLimiter is a small in-process fixed-window limiter. It protects the
// public auth endpoints from credential stuffing and enumeration. For a
// multi-instance deployment this should move to Redis, but it closes the hole
// today without adding infrastructure.
type RateLimiter struct {
	mu        sync.Mutex
	limit     int
	window    time.Duration
	clients   map[string]*windowEntry
	lastSweep time.Time
}

type windowEntry struct {
	count   int
	resetAt time.Time
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	if limit < 1 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	return &RateLimiter{
		limit:     limit,
		window:    window,
		clients:   make(map[string]*windowEntry),
		lastSweep: time.Now(),
	}
}

// Allow reports whether key may perform one more request in this window.
// It also returns the seconds until the window resets.
func (rl *RateLimiter) Allow(key string) (bool, int) {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	rl.sweepLocked(now)

	entry, ok := rl.clients[key]
	if !ok || now.After(entry.resetAt) {
		rl.clients[key] = &windowEntry{count: 1, resetAt: now.Add(rl.window)}
		return true, 0
	}
	if entry.count >= rl.limit {
		return false, int(time.Until(entry.resetAt).Seconds()) + 1
	}
	entry.count++
	return true, 0
}

// sweepLocked drops expired entries at most once per window to keep memory
// bounded without a background goroutine.
func (rl *RateLimiter) sweepLocked(now time.Time) {
	if now.Sub(rl.lastSweep) < rl.window {
		return
	}
	for k, v := range rl.clients {
		if now.After(v.resetAt) {
			delete(rl.clients, k)
		}
	}
	rl.lastSweep = now
}

func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, retryAfter := rl.Allow(clientKey(r)); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			utils.ErrorJSON(w, http.StatusTooManyRequests, errRateLimited, "RATE_LIMITED")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func clientKey(r *http.Request) string {
	// Only the ClientIPFrom* middleware decides whether forwarded headers are
	// trustworthy; never read X-Forwarded-For directly here.
	if ip := chimiddleware.GetClientIP(r.Context()); ip != "" {
		return ip
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
