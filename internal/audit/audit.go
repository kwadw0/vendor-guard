// Package audit records append-only, hash-chained events for every
// state-changing operation. The chain is per tenant: audit_chain_heads holds
// the tip and writers lock it before appending, so concurrent events cannot
// fork the chain.
package audit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"preuvio/internal/repo"

	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PlatformOrganizationID is the chain used by events without a tenant,
// such as signup or login.
var PlatformOrganizationID = uuid.MustParse("00000000-0000-0000-0000-000000000000")

var sensitiveKeys = map[string]struct{}{
	"password":      {},
	"password_hash": {},
	"refresh_token": {},
	"access_token":  {},
	"token":         {},
	"authorization": {},
	"api_key":       {},
	"secret":        {},
	"jwt":           {},
	"otp":           {},
	"code":          {},
}

// Event is one auditable mutation. Before/After are redacted before storage.
type Event struct {
	OrganizationID uuid.UUID
	ActorID        uuid.UUID
	Action         string
	EntityType     string
	EntityID       uuid.UUID
	Before         any
	After          any
}

// Hasher produces the chain hash. An HMAC key makes the chain unforgeable
// without the application secret; without one it is a plain SHA-256 chain.
type Hasher struct {
	key []byte
}

func NewHasher(key string) Hasher {
	return Hasher{key: []byte(key)}
}

func (h Hasher) Algo() string {
	if len(h.key) > 0 {
		return "hmac-sha256"
	}
	return "sha256"
}

func (h Hasher) Sum(payload []byte) string {
	if len(h.key) == 0 {
		sum := sha256.Sum256(payload)
		return hex.EncodeToString(sum[:])
	}
	mac := hmac.New(sha256.New, h.key)
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// Recorder writes audit events. It reads IP and user agent from the request
// context and resolves the tenant from the actor when not supplied.
type Recorder struct {
	hasher Hasher
	logger *slog.Logger
	pool   *pgxpool.Pool
	repo   *repo.Queries
}

func NewRecorder(logger *slog.Logger, pool *pgxpool.Pool) *Recorder {
	return &Recorder{
		hasher: NewHasher(hashKeyFromEnv()),
		logger: logger,
		pool:   pool,
		repo:   repo.New(pool),
	}
}

func hashKeyFromEnv() string {
	return os.Getenv("AUDIT_HMAC_KEY")
}

type ctxKey int

const (
	recorderKey ctxKey = iota
	requestMetaKey
)

type requestMeta struct {
	ip        string
	userAgent string
}

func WithRecorder(ctx context.Context, r *Recorder) context.Context {
	return context.WithValue(ctx, recorderKey, r)
}

func RecorderFromContext(ctx context.Context) (*Recorder, bool) {
	r, ok := ctx.Value(recorderKey).(*Recorder)
	return r, ok
}

func WithRequestMeta(ctx context.Context, ip, userAgent string) context.Context {
	return context.WithValue(ctx, requestMetaKey, requestMeta{ip: ip, userAgent: userAgent})
}

func metaFromContext(ctx context.Context) requestMeta {
	m, _ := ctx.Value(requestMetaKey).(requestMeta)
	return m
}

// Middleware injects the recorder and request metadata into the request
// context. It must run after the ClientIPFrom* middleware.
func Middleware(recorder *Recorder) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := WithRecorder(r.Context(), recorder)
			ctx = WithRequestMeta(ctx, chimiddleware.GetClientIP(ctx), r.UserAgent())
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Record writes an event on transaction-bound Queries. Callers must pass the
// qtx of their mutation's transaction so the event commits atomically with it.
func Record(ctx context.Context, q *repo.Queries, e Event) error {
	r, ok := RecorderFromContext(ctx)
	if !ok {
		return nil
	}
	return r.Record(ctx, q, e)
}

// Try records an event in its own transaction and logs a failure instead of
// returning it. Use it outside a transaction, where the mutation has already
// committed and the audit write cannot share its transaction.
func Try(ctx context.Context, e Event) {
	r, ok := RecorderFromContext(ctx)
	if !ok {
		return
	}
	if err := r.recordStandalone(ctx, e); err != nil && r.logger != nil {
		r.logger.Error("audit record failed",
			"action", e.Action,
			"entity_type", e.EntityType,
			"entity_id", e.EntityID,
			"error", err)
	}
}

func (r *Recorder) recordStandalone(ctx context.Context, e Event) error {
	if r.pool == nil {
		return errors.New("audit: recorder has no database pool")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := r.Record(ctx, r.repo.WithTx(tx), e); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Actor parses a user ID for an Event; invalid input yields the nil UUID.
func Actor(id string) uuid.UUID {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

func (r *Recorder) Record(ctx context.Context, q *repo.Queries, e Event) error {
	if e.Action == "" || e.EntityType == "" {
		return errors.New("audit: action and entity type are required")
	}

	orgID := e.OrganizationID
	if orgID == uuid.Nil {
		orgID = resolveOrganizationID(ctx, q, e.ActorID)
	}

	beforeJSON, err := Redact(e.Before)
	if err != nil {
		return err
	}
	afterJSON, err := Redact(e.After)
	if err != nil {
		return err
	}
	meta := metaFromContext(ctx)

	head, err := q.LockAuditChainHead(ctx, orgID)
	if err != nil {
		return err
	}
	chainSeq := head.LastSeq + 1
	id := uuid.New()

	payload := canonicalPayload(chainEntry{
		PrevHash:       head.LastHash,
		ChainSeq:       chainSeq,
		ID:             id,
		OrganizationID: orgID,
		ActorID:        e.ActorID,
		Action:         e.Action,
		EntityType:     e.EntityType,
		EntityID:       e.EntityID,
		Before:         beforeJSON,
		After:          afterJSON,
		IP:             meta.ip,
		UserAgent:      meta.userAgent,
	})
	hash := r.hasher.Sum(payload)

	if _, err := q.CreateAuditEvent(ctx, repo.CreateAuditEventParams{
		ID:             id,
		OrganizationID: orgID,
		ActorID:        optionalUUID(e.ActorID),
		Action:         e.Action,
		EntityType:     e.EntityType,
		EntityID:       optionalUUID(e.EntityID),
		Before:         beforeJSON,
		After:          afterJSON,
		Ip:             optionalText(meta.ip),
		UserAgent:      optionalText(meta.userAgent),
		ChainSeq:       chainSeq,
		PrevHash:       head.LastHash,
		Hash:           hash,
		HashAlgo:       r.hasher.Algo(),
	}); err != nil {
		return err
	}

	return q.UpdateAuditChainHead(ctx, repo.UpdateAuditChainHeadParams{
		OrganizationID: orgID,
		LastSeq:        chainSeq,
		LastHash:       hash,
	})
}

func resolveOrganizationID(ctx context.Context, q *repo.Queries, actorID uuid.UUID) uuid.UUID {
	if actorID == uuid.Nil {
		return PlatformOrganizationID
	}
	membership, err := q.GetOrganizationMembershipByUserID(ctx, actorID)
	if err != nil {
		return PlatformOrganizationID
	}
	return membership.OrganizationID
}

// Redact marshals v, masks sensitive keys recursively, and returns canonical
// JSON (encoding/json sorts map keys) so verification can reproduce it.
func Redact(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, err
	}
	return json.Marshal(redactValue(generic))
}

func redactValue(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, child := range value {
			if _, sensitive := sensitiveKeys[strings.ToLower(k)]; sensitive {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = redactValue(child)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, child := range value {
			out[i] = redactValue(child)
		}
		return out
	default:
		return v
	}
}

type chainEntry struct {
	PrevHash       string
	ChainSeq       int64
	ID             uuid.UUID
	OrganizationID uuid.UUID
	ActorID        uuid.UUID
	Action         string
	EntityType     string
	EntityID       uuid.UUID
	Before         []byte
	After          []byte
	IP             string
	UserAgent      string
}

// canonicalPayload is the exact byte sequence that is hashed. Struct field
// order fixes it; JSONB round-trips cannot change it because Before/After are
// canonicalized before they reach the database.
func canonicalPayload(e chainEntry) []byte {
	entry := struct {
		PrevHash       string          `json:"prev_hash"`
		ChainSeq       int64           `json:"chain_seq"`
		ID             string          `json:"id"`
		OrganizationID string          `json:"organization_id"`
		ActorID        string          `json:"actor_id,omitempty"`
		Action         string          `json:"action"`
		EntityType     string          `json:"entity_type"`
		EntityID       string          `json:"entity_id,omitempty"`
		Before         json.RawMessage `json:"before,omitempty"`
		After          json.RawMessage `json:"after,omitempty"`
		IP             string          `json:"ip,omitempty"`
		UserAgent      string          `json:"user_agent,omitempty"`
	}{
		PrevHash:       e.PrevHash,
		ChainSeq:       e.ChainSeq,
		ID:             e.ID.String(),
		OrganizationID: e.OrganizationID.String(),
		Action:         e.Action,
		EntityType:     e.EntityType,
		Before:         e.Before,
		After:          e.After,
		IP:             e.IP,
		UserAgent:      e.UserAgent,
	}
	if e.ActorID != uuid.Nil {
		entry.ActorID = e.ActorID.String()
	}
	if e.EntityID != uuid.Nil {
		entry.EntityID = e.EntityID.String()
	}
	payload, _ := json.Marshal(entry)
	return payload
}

func optionalUUID(id uuid.UUID) pgtype.UUID {
	if id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

func optionalText(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: s != ""}
}

// OrgOrPlatform returns the tenant chain for a row, or the platform chain
// when the row has no organization.
func OrgOrPlatform(org pgtype.UUID) uuid.UUID {
	if org.Valid {
		return org.Bytes
	}
	return PlatformOrganizationID
}
