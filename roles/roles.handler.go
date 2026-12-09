package roles

import (
	"errors"
	"net/http"

	"preuvio/middleware"
	"preuvio/utils"

	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"
)

type RoleHandler interface {
	CreateRole(w http.ResponseWriter, r *http.Request)
	ListRoles(w http.ResponseWriter, r *http.Request)
	GetRoleByID(w http.ResponseWriter, r *http.Request)
	UpdateRole(w http.ResponseWriter, r *http.Request)
	DeleteRole(w http.ResponseWriter, r *http.Request)
}

type roleHandler struct {
	service   RoleService
	validator *validator.Validate
}

func NewHandler(service RoleService, v *validator.Validate) RoleHandler {
	return &roleHandler{service: service, validator: v}
}

// CreateRole godoc
//
//	@Summary		Create a new role
//	@Description	Creates a new role. Requires admin or owner role.
//	@Tags			roles
//	@Accept			json
//	@Produce		json
//	@Param			body	body		CreateRoleDto						true	"Role payload"
//	@Success		201		{object}	utils.SuccessResponse{data=roles.RoleResponseDto}	"Role created successfully"
//	@Failure		400		{object}	utils.ErrorResponse				"Bad request or validation error"
//	@Failure		403		{object}	utils.ErrorResponse				"Access denied"
//	@Failure		409		{object}	utils.ErrorResponse				"Role already exists"
//	@Security		BearerAuth
//	@Router			/api/roles [post]
func (h *roleHandler) CreateRole(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	var dto CreateRoleDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "BAD_REQUEST")
		return
	}
	if err := h.validator.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	role, err := h.service.CreateRole(r.Context(), dto, userID)
	if err != nil {
		switch {
		case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotOrgMember):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		case errors.Is(err, ErrReservedName):
			utils.ErrorJSON(w, http.StatusBadRequest, err, "RESERVED_ROLE_NAME")
		case errors.Is(err, ErrRoleExists):
			utils.ErrorJSON(w, http.StatusConflict, err, "ROLE_EXISTS")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	utils.WriteJSON(w, http.StatusCreated, "Role created successfully", role)
}

// ListRoles godoc
//
//	@Summary		List all roles (paginated)
//	@Description	Retrieves all roles. Requires organization membership (used by the invite flow).
//	@Tags			roles
//	@Produce		json
//	@Param			page	query		int	false	"Page (1-based, default 1)"	Minimum(1)
//	@Param			limit	query		int	false	"Limit (default 20, max 50)"	Minimum(1)	Maximum(50)
//	@Success		200		{object}	utils.SuccessResponse{data=[]roles.RoleResponseDto,meta=utils.PaginationMeta}	"Roles retrieved successfully"
//	@Failure		403		{object}	utils.ErrorResponse	"Access denied"
//	@Security		BearerAuth
//	@Router			/api/roles [get]
func (h *roleHandler) ListRoles(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	roles, err := h.service.ListRoles(r.Context(), userID)
	if err != nil {
		switch {
		case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotOrgMember):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	page, limit, _ := utils.ParsePagination(r.URL.Query(), utils.DefaultLimit, utils.MaxLimit)
	paged, meta := utils.PaginateSlice(roles, page, limit)
	utils.WriteJSONWithMeta(w, http.StatusOK, "Roles retrieved successfully", paged, meta)
}

// GetRoleByID godoc
//
//	@Summary		Get a role by ID
//	@Description	Retrieves a single role by its UUID. Requires organization membership.
//	@Tags			roles
//	@Produce		json
//	@Param			id	path		string								true	"Role UUID"
//	@Success		200	{object}	utils.SuccessResponse{data=roles.RoleResponseDto}	"Role retrieved successfully"
//	@Failure		403	{object}	utils.ErrorResponse					"Access denied"
//	@Failure		404	{object}	utils.ErrorResponse					"Role not found"
//	@Security		BearerAuth
//	@Router			/api/roles/{id} [get]
func (h *roleHandler) GetRoleByID(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	id := chi.URLParam(r, "id")
	role, err := h.service.GetRoleByID(r.Context(), id, userID)
	if err != nil {
		switch {
		case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotOrgMember):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		case errors.Is(err, ErrRoleNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "ROLE_NOT_FOUND")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Role retrieved successfully", role)
}

// UpdateRole godoc
//
//	@Summary		Update a role
//	@Description	Partial update of a role by ID. Requires admin or owner role.
//	@Tags			roles
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string								true	"Role UUID"
//	@Param			body	body		UpdateRoleDto						true	"Updated role payload (all fields optional)"
//	@Success		200		{object}	utils.SuccessResponse{data=roles.RoleResponseDto}	"Role updated successfully"
//	@Failure		400		{object}	utils.ErrorResponse					"Bad request or validation error"
//	@Failure		403		{object}	utils.ErrorResponse					"Access denied"
//	@Failure		404		{object}	utils.ErrorResponse					"Role not found"
//	@Failure		409		{object}	utils.ErrorResponse					"Role already exists"
//	@Security		BearerAuth
//	@Router			/api/roles/{id} [put]
func (h *roleHandler) UpdateRole(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	id := chi.URLParam(r, "id")
	var dto UpdateRoleDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "BAD_REQUEST")
		return
	}
	if err := h.validator.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	role, err := h.service.UpdateRole(r.Context(), id, dto, userID)
	if err != nil {
		switch {
		case errors.Is(err, ErrForbidden):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		case errors.Is(err, ErrRoleNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "ROLE_NOT_FOUND")
		case errors.Is(err, ErrReservedName):
			utils.ErrorJSON(w, http.StatusBadRequest, err, "RESERVED_ROLE_NAME")
		case errors.Is(err, ErrRoleExists):
			utils.ErrorJSON(w, http.StatusConflict, err, "ROLE_EXISTS")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Role updated successfully", role)
}

// DeleteRole godoc
//
//	@Summary		Delete a role
//	@Description	Permanently deletes a role by ID. Requires admin or owner role.
//	@Tags			roles
//	@Produce		json
//	@Param			id	path		string					true	"Role UUID"
//	@Success		200	{object}	utils.SuccessResponse	"Role deleted successfully"
//	@Failure		403	{object}	utils.ErrorResponse		"Access denied"
//	@Failure		404	{object}	utils.ErrorResponse		"Role not found"
//	@Security		BearerAuth
//	@Router			/api/roles/{id} [delete]
func (h *roleHandler) DeleteRole(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	id := chi.URLParam(r, "id")
	if err := h.service.DeleteRole(r.Context(), id, userID); err != nil {
		switch {
		case errors.Is(err, ErrForbidden):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		case errors.Is(err, ErrRoleNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "ROLE_NOT_FOUND")
		case errors.Is(err, ErrRoleInUse):
			utils.ErrorJSON(w, http.StatusConflict, err, "ROLE_IN_USE")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Role deleted successfully", nil)
}
