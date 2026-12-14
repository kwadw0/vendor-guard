package audit

import (
	"strings"
	"testing"
)

func TestRedactMasksSecretsRecursively(t *testing.T) {
	raw, err := Redact(map[string]any{
		"email":    "user@example.invalid",
		"password": "hunter2",
		"nested": map[string]any{
			"refresh_token": "refresh-secret",
			"api_key":       "api-secret",
			"count":         2,
		},
		"items": []any{
			map[string]any{"token": "list-secret", "label": "keep"},
		},
	})
	if err != nil {
		t.Fatalf("redact: %v", err)
	}
	text := string(raw)
	for _, secret := range []string{"hunter2", "refresh-secret", "api-secret", "list-secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret %q leaked into %s", secret, text)
		}
	}
	for _, keep := range []string{"user@example.invalid", "keep", "[REDACTED]"} {
		if !strings.Contains(text, keep) {
			t.Fatalf("expected %q in %s", keep, text)
		}
	}
}

func TestHashIsStable(t *testing.T) {
	entry := chainEntry{
		PrevHash:       "",
		ChainSeq:       1,
		ID:             PlatformOrganizationID,
		OrganizationID: PlatformOrganizationID,
		Action:         "test.action",
		EntityType:     "test",
		Before:         []byte(`{"a":1}`),
		After:          []byte(`{"b":2}`),
	}
	first := NewHasher("").Sum(canonicalPayload(entry))
	second := NewHasher("").Sum(canonicalPayload(entry))
	if first != second {
		t.Fatal("hash is not deterministic")
	}
	if NewHasher("a-key").Sum(canonicalPayload(entry)) == first {
		t.Fatal("HMAC key did not change the hash")
	}
}
