package organizations

import (
	"errors"
	"net/http"

	"preuvio/middleware"
	"preuvio/utils"

	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
)

type OrganizationHandler struct {
	service  OrganizationService
	validate *validator.Validate
}

func NewOrganizationHandler(service OrganizationService, validate *validator.Validate) *OrganizationHandler {
	return &OrganizationHandler{service: service, validate: validate}
}

// CreateOrganization godoc
//
//	@Summary		Create a new organization
//	@Description	Creates a new organization and links it to the authenticated user. Requires Bearer token.
//	@Tags			organizations
//	@Accept			json
//	@Produce		json
//	@Param			request	body		CreateOrganizationDto	true	"Organization data"
//	@Success		201		{object}	utils.SuccessResponse{data=organizations.OrganizationResponseDto}
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		401		{object}	utils.ErrorResponse
//	@Failure		500		{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/organizations [post]
func (h *OrganizationHandler) CreateOrganization(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, errors.New("unauthorized"), "UNAUTHORIZED")
		return
	}

	var dto CreateOrganizationDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "INVALID_JSON")
		return
	}

	if err := h.validate.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}

	org, err := h.service.CreateOrganization(r.Context(), dto, userID)
	if err != nil {
		switch {
		case errors.Is(err, ErrAlreadyMember):
			utils.ErrorJSON(w, http.StatusConflict, err, "ALREADY_MEMBER")
		case errors.Is(err, ErrNameExists):
			utils.ErrorJSON(w, http.StatusConflict, err, "ORGANIZATION_EXISTS")
		case errors.Is(err, ErrAccessDenied):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}

	utils.WriteJSON(w, http.StatusCreated, "Organization created successfully", org)
}

// GetOrganizationByUserID godoc
//
//	@Summary		Get my organization
//	@Description	Returns the organization the authenticated user belongs to. Requires Bearer token.
//	@Tags			organizations
//	@Produce		json
//	@Success		200	{object}	utils.SuccessResponse{data=organizations.OrganizationResponseDto}
//	@Failure		401	{object}	utils.ErrorResponse
//	@Failure		404	{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/organizations/me [get]
func (h *OrganizationHandler) GetOrganizationByUserID(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, errors.New("unauthorized"), "UNAUTHORIZED")
		return
	}

	org, err := h.service.GetOrganizationByUserID(r.Context(), userID)
	if err != nil {
		if errors.Is(err, ErrOrganizationNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, err, "NOT_FOUND")
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		return
	}

	utils.WriteJSON(w, http.StatusOK, "Organization retrieved successfully", org)
}

// GetOrganizationById godoc
//
//	@Summary		Get organization by ID
//	@Description	Retrieve organization details by its UUID. Callers must be members of that organization.
//	@Tags			organizations
//	@Produce		json
//	@Param			id	path		string	true	"Organization ID"
//	@Success		200	{object}	utils.SuccessResponse{data=organizations.OrganizationResponseDto}
//	@Failure		400	{object}	utils.ErrorResponse
//	@Failure		401	{object}	utils.ErrorResponse
//	@Failure		403	{object}	utils.ErrorResponse
//	@Failure		404	{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/organizations/{id} [get]
func (h *OrganizationHandler) GetOrganizationById(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "INVALID_ID")
		return
	}

	org, err := h.service.GetOrganizationById(r.Context(), id, middleware.GetUserID(r))
	if err != nil {
		if errors.Is(err, ErrAccessDenied) {
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
			return
		}
		if errors.Is(err, ErrOrganizationNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, err, "NOT_FOUND")
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		return
	}

	utils.WriteJSON(w, http.StatusOK, "Organization retrieved successfully", org)
}

// GetAllOrganizations godoc
//
//	@Summary		List my organizations (paginated)
//	@Description	Returns only the organizations the caller belongs to.
//	@Tags			organizations
//	@Produce		json
//	@Param			page	query		int	false	"Page (1-based, default 1)"	Minimum(1)
//	@Param			limit	query		int	false	"Limit (default 20, max 50)"	Minimum(1)	Maximum(50)
//	@Success		200		{object}	utils.SuccessResponse{data=[]organizations.OrganizationResponseDto,meta=utils.PaginationMeta}
//	@Failure		401		{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/organizations [get]
func (h *OrganizationHandler) GetAllOrganizations(w http.ResponseWriter, r *http.Request) {
	orgs, err := h.service.GetAllOrganizations(r.Context(), middleware.GetUserID(r))
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		return
	}
	page, limit, _ := utils.ParsePagination(r.URL.Query(), utils.DefaultLimit, utils.MaxLimit)
	paged, meta := utils.PaginateSlice(orgs, page, limit)
	utils.WriteJSONWithMeta(w, http.StatusOK, "Organizations retrieved successfully", paged, meta)
}

// UpdateOrganization godoc
//
//	@Summary		Update an organization
//	@Description	Partial update of an existing organization by ID. Only members of the organization may update it. Omitted fields keep existing values.
//	@Tags			organizations
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string					true	"Organization ID"
//	@Param			request	body		UpdateOrganizationDto	true	"Updated organization data (all fields optional)"
//	@Success		200		{object}	utils.SuccessResponse{data=organizations.OrganizationResponseDto}
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		401		{object}	utils.ErrorResponse
//	@Failure		403		{object}	utils.ErrorResponse
//	@Failure		404		{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/organizations/{id} [put]
func (h *OrganizationHandler) UpdateOrganization(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, errors.New("unauthorized"), "UNAUTHORIZED")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "INVALID_ID")
		return
	}

	var dto UpdateOrganizationDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "INVALID_JSON")
		return
	}

	if err := h.validate.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}

	org, err := h.service.UpdateOrganization(r.Context(), id, dto, userID)
	if err != nil {
		switch {
		case errors.Is(err, ErrAccessDenied):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		case errors.Is(err, ErrNameExists):
			utils.ErrorJSON(w, http.StatusConflict, err, "ORGANIZATION_EXISTS")
		case errors.Is(err, ErrOrganizationNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "NOT_FOUND")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}

	utils.WriteJSON(w, http.StatusOK, "Organization updated successfully", org)
}

// DeleteOrganization godoc
//
//	@Summary		Delete an organization
//	@Description	Delete an organization by ID. Only members of the organization may delete it.
//	@Tags			organizations
//	@Produce		json
//	@Param			id	path		string	true	"Organization ID"
//	@Success		200	{object}	utils.SuccessResponse{data=utils.EmptyData}
//	@Failure		400	{object}	utils.ErrorResponse
//	@Failure		401	{object}	utils.ErrorResponse
//	@Failure		403	{object}	utils.ErrorResponse
//	@Failure		404	{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/organizations/{id} [delete]
func (h *OrganizationHandler) DeleteOrganization(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, errors.New("unauthorized"), "UNAUTHORIZED")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "INVALID_ID")
		return
	}

	if err := h.service.DeleteOrganization(r.Context(), id, userID); err != nil {
		switch {
		case errors.Is(err, ErrAccessDenied):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		case errors.Is(err, ErrOrganizationNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "NOT_FOUND")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}

	utils.WriteJSON(w, http.StatusOK, "Organization deleted successfully", utils.EmptyData{})
}
