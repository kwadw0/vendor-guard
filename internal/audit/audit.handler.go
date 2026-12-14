package audit

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"preuvio/middleware"
	"preuvio/utils"

	"github.com/go-playground/validator/v10"
)

type Handler struct {
	service   *AdminService
	validator *validator.Validate
}

func NewHandler(service *AdminService, v *validator.Validate) *Handler {
	return &Handler{service: service, validator: v}
}

// List godoc
//
//	@Summary		List audit events
//	@Description	Append-only audit log for the caller's organization. Owner/admin only.
//	@Tags			audit
//	@Produce		json
//	@Param			actor_id	query		string	false	"Actor user UUID"	Format(uuid)
//	@Param			action		query		string	false	"Exact action, e.g. partner.deleted"
//	@Param			entity_type	query		string	false	"Entity type, e.g. partner"
//	@Param			entity_id	query		string	false	"Entity UUID"	Format(uuid)
//	@Param			date_from	query		string	false	"From (RFC3339 or YYYY-MM-DD)"
//	@Param			date_to		query		string	false	"To (RFC3339 or YYYY-MM-DD)"
//	@Param			page		query		int		false	"Page (default 1)"
//	@Param			limit		query		int		false	"Limit (default 20, max 100)"
//	@Success		200			{object}	utils.SuccessResponse{data=ListResponse}
//	@Failure		400			{object}	utils.ErrorResponse
//	@Failure		403			{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/audit-events [get]
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	filter, err := h.parseFilter(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	result, err := h.service.List(r.Context(), middleware.GetUserID(r), filter)
	if err != nil {
		writeAuditError(w, err)
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Audit events retrieved", result)
}

// Export godoc
//
//	@Summary		Export audit events as CSV
//	@Description	Streams up to 10,000 matching events. Owner/admin only.
//	@Tags			audit
//	@Produce		text/csv
//	@Param			actor_id	query		string	false	"Actor user UUID"	Format(uuid)
//	@Param			action		query		string	false	"Exact action"
//	@Param			entity_type	query		string	false	"Entity type"
//	@Param			entity_id	query		string	false	"Entity UUID"	Format(uuid)
//	@Param			date_from	query		string	false	"From (RFC3339 or YYYY-MM-DD)"
//	@Param			date_to		query		string	false	"To (RFC3339 or YYYY-MM-DD)"
//	@Success		200			{file}		file
//	@Failure		400			{object}	utils.ErrorResponse
//	@Failure		403			{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/audit-events/export [get]
func (h *Handler) Export(w http.ResponseWriter, r *http.Request) {
	filter, err := h.parseFilter(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	events, err := h.service.Export(r.Context(), middleware.GetUserID(r), filter)
	if err != nil {
		writeAuditError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit-events.csv"`)
	writer := csv.NewWriter(w)
	defer writer.Flush()

	_ = writer.Write([]string{
		"id", "created_at", "action", "entity_type", "entity_id", "actor_id",
		"ip", "user_agent", "chain_seq", "hash", "prev_hash", "before", "after",
	})
	for _, e := range events {
		_ = writer.Write([]string{
			e.ID,
			e.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
			e.Action,
			e.EntityType,
			e.EntityID,
			e.ActorID,
			e.IP,
			e.UserAgent,
			strconv.FormatInt(e.ChainSeq, 10),
			e.Hash,
			e.PrevHash,
			jsonCell(e.Before),
			jsonCell(e.After),
		})
	}
}

// Verify godoc
//
//	@Summary		Verify the audit hash chain
//	@Description	Recomputes the caller's org chain and reports the first broken link. Owner/admin only.
//	@Tags			audit
//	@Produce		json
//	@Success		200	{object}	utils.SuccessResponse{data=VerifyResult}
//	@Failure		403	{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/audit-events/verify [get]
func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	result, err := h.service.Verify(r.Context(), middleware.GetUserID(r))
	if err != nil {
		writeAuditError(w, err)
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Audit chain verified", result)
}

func (h *Handler) parseFilter(r *http.Request) (ListFilter, error) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	filter := ListFilter{
		ActorID:    strings.TrimSpace(q.Get("actor_id")),
		Action:     strings.TrimSpace(q.Get("action")),
		EntityType: strings.TrimSpace(q.Get("entity_type")),
		EntityID:   strings.TrimSpace(q.Get("entity_id")),
		DateFrom:   strings.TrimSpace(q.Get("date_from")),
		DateTo:     strings.TrimSpace(q.Get("date_to")),
		Page:       page,
		Limit:      limit,
	}
	if err := h.validator.Struct(filter); err != nil {
		return ListFilter{}, err
	}
	return filter, nil
}

func writeAuditError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrForbidden) {
		utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		return
	}
	utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
}

func jsonCell(value any) string {
	if value == nil {
		return ""
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}
