package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimiterAllow(t *testing.T) {
	rl := NewRateLimiter(2, time.Minute)

	if ok, _ := rl.Allow("a"); !ok {
		t.Fatal("first request should be allowed")
	}
	if ok, _ := rl.Allow("a"); !ok {
		t.Fatal("second request should be allowed")
	}
	ok, retryAfter := rl.Allow("a")
	if ok {
		t.Fatal("third request should be blocked")
	}
	if retryAfter < 1 {
		t.Fatalf("retryAfter = %d, want >= 1", retryAfter)
	}
	if ok, _ := rl.Allow("b"); !ok {
		t.Fatal("other keys must not be affected")
	}
}

func TestRateLimiterMiddleware(t *testing.T) {
	rl := NewRateLimiter(1, time.Minute)
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	do := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
		req.RemoteAddr = "203.0.113.9:54321"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(); rec.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", rec.Code)
	}
	rec := do()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header")
	}
}

func TestRateLimiterWindowReset(t *testing.T) {
	rl := NewRateLimiter(1, 10*time.Millisecond)
	if ok, _ := rl.Allow("a"); !ok {
		t.Fatal("first request should be allowed")
	}
	if ok, _ := rl.Allow("a"); ok {
		t.Fatal("second request should be blocked")
	}
	time.Sleep(15 * time.Millisecond)
	if ok, _ := rl.Allow("a"); !ok {
		t.Fatal("request after window reset should be allowed")
	}
}
