package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	jwtutil "preuvio/auth/jwt"
)

func TestRequireAuth(t *testing.T) {
	const secret = "test-secret-that-is-long-enough-for-hs256"
	pair, err := jwtutil.GenerateTokenPair("user-123", "role-456", secret, 15, 7)
	if err != nil {
		t.Fatalf("GenerateTokenPair: %v", err)
	}

	var gotUserID string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUserID = GetUserID(r)
		w.WriteHeader(http.StatusOK)
	})
	handler := RequireAuth(secret)(next)

	tests := []struct {
		name   string
		header string
		want   int
	}{
		{name: "missing token", header: "", want: http.StatusUnauthorized},
		{name: "malformed token", header: "Bearer not-a-jwt", want: http.StatusUnauthorized},
		{name: "refresh token as access token", header: "Bearer " + pair.RefreshToken, want: http.StatusUnauthorized},
		{name: "valid access token", header: "Bearer " + pair.AccessToken, want: http.StatusOK},
		{name: "bare valid access token", header: pair.AccessToken, want: http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotUserID = ""
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == http.StatusOK && gotUserID != "user-123" {
				t.Fatalf("context user id = %q, want user-123", gotUserID)
			}
		})
	}
}

func TestRequireAuthRejectsForeignSecret(t *testing.T) {
	pair, err := jwtutil.GenerateTokenPair("user-123", "role-456", "another-secret", 15, 7)
	if err != nil {
		t.Fatalf("GenerateTokenPair: %v", err)
	}

	handler := RequireAuth("expected-secret")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}
