package audit

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"preuvio/internal/authz"
	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var ErrForbidden = errors.New("audit log requires an owner or admin role")

type ListFilter struct {
	ActorID    string `validate:"omitempty,uuid"`
	Action     string `validate:"omitempty,max=120"`
	EntityType string `validate:"omitempty,max=60"`
	EntityID   string `validate:"omitempty,uuid"`
	DateFrom   string `validate:"omitempty"`
	DateTo     string `validate:"omitempty"`
	Page       int    `validate:"omitempty,min=1"`
	Limit      int    `validate:"omitempty,min=1,max=100"`
}

type EventResponse struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	ActorID        string    `json:"actor_id,omitempty"`
	Action         string    `json:"action"`
	EntityType     string    `json:"entity_type"`
	EntityID       string    `json:"entity_id,omitempty"`
	Before         any       `json:"before,omitempty"`
	After          any       `json:"after,omitempty"`
	IP             string    `json:"ip,omitempty"`
	UserAgent      string    `json:"user_agent,omitempty"`
	ChainSeq       int64     `json:"chain_seq"`
	PrevHash       string    `json:"prev_hash"`
	Hash           string    `json:"hash"`
	HashAlgo       string    `json:"hash_algo"`
	CreatedAt      time.Time `json:"created_at"`
}

type ListResponse struct {
	Events   []EventResponse `json:"events"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
}

type VerifyResult struct {
	OK       bool   `json:"ok"`
	Checked  int64  `json:"checked"`
	BrokenAt int64  `json:"broken_at,omitempty"`
	Reason   string `json:"reason,omitempty"`
	HeadHash string `json:"head_hash,omitempty"`
}

type AdminService struct {
	repo   *repo.Queries
	hasher Hasher
}

func NewAdminService(q *repo.Queries) *AdminService {
	return &AdminService{repo: q, hasher: NewHasher(hashKeyFromEnv())}
}

func (s *AdminService) List(ctx context.Context, userID string, filter ListFilter) (ListResponse, error) {
	membership, err := authz.RequireAdmin(ctx, s.repo, userID)
	if err != nil {
		return ListResponse{}, ErrForbidden
	}
	page, limit := normalizePage(filter.Page, filter.Limit)
	params, err := listParams(membership.OrganizationID, filter, page, limit)
	if err != nil {
		return ListResponse{}, err
	}
	rows, err := s.repo.ListAuditEvents(ctx, params)
	if err != nil {
		return ListResponse{}, err
	}
	events := make([]EventResponse, 0, len(rows))
	total := 0
	for _, row := range rows {
		total = int(row.TotalCount)
		events = append(events, mapEventRow(row))
	}
	return ListResponse{Events: events, Total: total, Page: page, PageSize: limit}, nil
}

// Export returns at most exportCap events, page by page, for CSV download.
func (s *AdminService) Export(ctx context.Context, userID string, filter ListFilter) ([]EventResponse, error) {
	membership, err := authz.RequireAdmin(ctx, s.repo, userID)
	if err != nil {
		return nil, ErrForbidden
	}
	const pageSize = 500
	const exportCap = 10000

	out := make([]EventResponse, 0, pageSize)
	for page := 1; len(out) < exportCap; page++ {
		params, err := listParams(membership.OrganizationID, filter, page, pageSize)
		if err != nil {
			return nil, err
		}
		rows, err := s.repo.ListAuditEvents(ctx, params)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out = append(out, mapEventRow(row))
		}
		if len(rows) < pageSize {
			break
		}
	}
	if len(out) > exportCap {
		out = out[:exportCap]
	}
	return out, nil
}

func (s *AdminService) Verify(ctx context.Context, userID string) (VerifyResult, error) {
	membership, err := authz.RequireAdmin(ctx, s.repo, userID)
	if err != nil {
		return VerifyResult{}, ErrForbidden
	}
	head, err := s.repo.GetAuditChainHead(ctx, membership.OrganizationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return VerifyResult{OK: true}, nil
	}
	if err != nil {
		return VerifyResult{}, err
	}
	rows, err := s.repo.ListAuditEventsForVerify(ctx, membership.OrganizationID)
	if err != nil {
		return VerifyResult{}, err
	}

	prev := ""
	for i, row := range rows {
		position := int64(i) + 1
		broken := func(reason string) (VerifyResult, error) {
			return VerifyResult{OK: false, Checked: position - 1, BrokenAt: position, Reason: reason}, nil
		}
		if row.ChainSeq != position {
			return broken("chain sequence is not continuous")
		}
		if row.PrevHash != prev {
			return broken("previous hash does not match")
		}
		if row.HashAlgo != s.hasher.Algo() {
			return broken("hash algorithm mismatch (audit key rotated?)")
		}
		if s.hasher.Sum(canonicalPayload(chainEntryFromRow(row))) != row.Hash {
			return broken("event hash does not match its contents")
		}
		prev = row.Hash
	}
	if prev != head.LastHash {
		return VerifyResult{OK: false, Checked: int64(len(rows)), BrokenAt: int64(len(rows)), Reason: "chain head does not match the last event"}, nil
	}
	return VerifyResult{OK: true, Checked: int64(len(rows)), HeadHash: head.LastHash}, nil
}

func normalizePage(page, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit
}

func listParams(orgID uuid.UUID, filter ListFilter, page, limit int) (repo.ListAuditEventsParams, error) {
	params := repo.ListAuditEventsParams{
		OrganizationID: orgID,
		Action:         pgtype.Text{String: filter.Action, Valid: filter.Action != ""},
		EntityType:     pgtype.Text{String: filter.EntityType, Valid: filter.EntityType != ""},
		LimitVal:       int32(limit),
		OffsetVal:      int32((page - 1) * limit),
	}
	if filter.ActorID != "" {
		id, err := uuid.Parse(filter.ActorID)
		if err != nil {
			return params, err
		}
		params.ActorID = pgtype.UUID{Bytes: id, Valid: true}
	}
	if filter.EntityID != "" {
		id, err := uuid.Parse(filter.EntityID)
		if err != nil {
			return params, err
		}
		params.EntityID = pgtype.UUID{Bytes: id, Valid: true}
	}
	var err error
	if params.DateFrom, err = parseTime(filter.DateFrom); err != nil {
		return params, err
	}
	if params.DateTo, err = parseTime(filter.DateTo); err != nil {
		return params, err
	}
	return params, nil
}

func parseTime(raw string) (pgtype.Timestamptz, error) {
	if raw == "" {
		return pgtype.Timestamptz{}, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t, err = time.Parse("2006-01-02", raw)
		if err != nil {
			return pgtype.Timestamptz{}, err
		}
	}
	return pgtype.Timestamptz{Time: t, Valid: true}, nil
}

func mapEventRow(row repo.ListAuditEventsRow) EventResponse {
	return EventResponse{
		ID:             row.ID.String(),
		OrganizationID: row.OrganizationID.String(),
		ActorID:        formatUUID(row.ActorID),
		Action:         row.Action,
		EntityType:     row.EntityType,
		EntityID:       formatUUID(row.EntityID),
		Before:         decodeJSON(row.Before),
		After:          decodeJSON(row.After),
		IP:             row.Ip.String,
		UserAgent:      row.UserAgent.String,
		ChainSeq:       row.ChainSeq,
		PrevHash:       row.PrevHash,
		Hash:           row.Hash,
		HashAlgo:       row.HashAlgo,
		CreatedAt:      row.CreatedAt.Time,
	}
}

func chainEntryFromRow(row repo.AuditEvent) chainEntry {
	return chainEntry{
		PrevHash:       row.PrevHash,
		ChainSeq:       row.ChainSeq,
		ID:             row.ID,
		OrganizationID: row.OrganizationID,
		ActorID:        uuidOrNil(row.ActorID),
		Action:         row.Action,
		EntityType:     row.EntityType,
		EntityID:       uuidOrNil(row.EntityID),
		Before:         canonicalJSON(row.Before),
		After:          canonicalJSON(row.After),
		IP:             row.Ip.String,
		UserAgent:      row.UserAgent.String,
	}
}

// canonicalJSON normalizes a JSONB round-trip back to encoding/json's
// deterministic output (sorted map keys) before hashing.
func canonicalJSON(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return raw
	}
	out, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return out
}

func decodeJSON(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	return value
}

func formatUUID(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

func uuidOrNil(id pgtype.UUID) uuid.UUID {
	if !id.Valid {
		return uuid.Nil
	}
	return id.Bytes
}
