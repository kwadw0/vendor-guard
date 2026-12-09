package users

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"

	"preuvio/internal/authz"
	appErrors "preuvio/internal/common"
	"preuvio/middleware"
	"preuvio/utils"
)

type Handler interface {
	CreateUser(w http.ResponseWriter, r *http.Request)
	GetUser(w http.ResponseWriter, r *http.Request)
	GetMe(w http.ResponseWriter, r *http.Request)
	GetAllUsers(w http.ResponseWriter, r *http.Request)
	UpdateUser(w http.ResponseWriter, r *http.Request)
	DeleteUser(w http.ResponseWriter, r *http.Request)
}

type handler struct {
	service   UserService
	validator *validator.Validate
}

func NewHandler(service UserService, v *validator.Validate) Handler {
	return &handler{service: service, validator: v}
}

// CreateUser godoc
//
//	@Summary		Create a user in my organization
//	@Description	Admin-only. Creates a user inside the caller's organization and assigns an allowed role.
//	@Tags			users
//	@Accept			json
//	@Produce		json
//	@Param			request	body		CreateUserDto	true	"User creation data"
//	@Success		201		{object}	utils.SuccessResponse{data=users.UserResponseDto}
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		401		{object}	utils.ErrorResponse
//	@Failure		403		{object}	utils.ErrorResponse
//	@Failure		409		{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/users [post]
func (h *handler) CreateUser(w http.ResponseWriter, r *http.Request) {
	var dto CreateUserDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "BAD_REQUEST")
		return
	}
	if err := h.validator.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}

	res, err := h.service.CreateUser(r.Context(), dto, middleware.GetUserID(r))
	if err != nil {
		writeUserError(w, err)
		return
	}
	utils.WriteJSON(w, http.StatusCreated, "User created successfully", res)
}

// GetUser godoc
//
//	@Summary		Get a user by ID
//	@Description	Returns a user when the caller is that user or a member of the same organization.
//	@Tags			users
//	@Produce		json
//	@Param			id	path		string	true	"User ID"
//	@Success		200	{object}	utils.SuccessResponse{data=users.UserResponseDto}
//	@Failure		400	{object}	utils.ErrorResponse
//	@Failure		401	{object}	utils.ErrorResponse
//	@Failure		403	{object}	utils.ErrorResponse
//	@Failure		404	{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/users/{id} [get]
func (h *handler) GetUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		utils.ErrorJSON(w, http.StatusBadRequest, errors.New("missing user id"), "VALIDATION_ERROR")
		return
	}
	res, err := h.service.GetUser(r.Context(), id, middleware.GetUserID(r))
	if err != nil {
		writeUserError(w, err)
		return
	}
	utils.WriteJSON(w, http.StatusOK, "User retrieved successfully", res)
}

// GetMe godoc
//
//	@Summary		Get current user
//	@Description	Returns the authenticated user from the Bearer token
//	@Tags			users
//	@Produce		json
//	@Success		200	{object}	utils.SuccessResponse{data=users.UserResponseDto}
//	@Failure		401	{object}	utils.ErrorResponse
//	@Failure		404	{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/users/me [get]
func (h *handler) GetMe(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, errors.New("unauthorized"), "UNAUTHORIZED")
		return
	}
	res, err := h.service.GetUser(r.Context(), userID, userID)
	if err != nil {
		writeUserError(w, err)
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Current user retrieved successfully", res)
}

// GetAllUsers godoc
//
//	@Summary		List users in my organization (paginated)
//	@Description	Retrieve only the members of the caller's organization.
//	@Tags			users
//	@Produce		json
//	@Param			page	query		int	false	"Page (1-based, default 1)"	Minimum(1)
//	@Param			limit	query		int	false	"Limit (default 20, max 50)"	Minimum(1)	Maximum(50)
//	@Success		200		{object}	utils.SuccessResponse{data=[]users.UserResponseDto,meta=utils.PaginationMeta}
//	@Failure		401		{object}	utils.ErrorResponse
//	@Failure		403		{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/users [get]
func (h *handler) GetAllUsers(w http.ResponseWriter, r *http.Request) {
	res, err := h.service.GetAllUsers(r.Context(), middleware.GetUserID(r))
	if err != nil {
		writeUserError(w, err)
		return
	}
	page, limit, _ := utils.ParsePagination(r.URL.Query(), utils.DefaultLimit, utils.MaxLimit)
	paged, meta := utils.PaginateSlice(res, page, limit)
	utils.WriteJSONWithMeta(w, http.StatusOK, "Users retrieved successfully", paged, meta)
}

// UpdateUser godoc
//
//	@Summary		Update a user
//	@Description	Users may update their own profile (name, phone, avatar). Owners/admins may update any member of their organization, including role; email and role changes are admin-only.
//	@Tags			users
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"User ID"
//	@Param			request	body		UpdateUserDto	true	"Update data"
//	@Success		200		{object}	utils.SuccessResponse{data=users.UserResponseDto}
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		401		{object}	utils.ErrorResponse
//	@Failure		403		{object}	utils.ErrorResponse
//	@Failure		404		{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/users/{id} [put]
func (h *handler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		utils.ErrorJSON(w, http.StatusBadRequest, errors.New("missing user id"), "VALIDATION_ERROR")
		return
	}
	var dto UpdateUserDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "BAD_REQUEST")
		return
	}
	if err := h.validator.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	res, err := h.service.UpdateUser(r.Context(), id, dto, middleware.GetUserID(r))
	if err != nil {
		writeUserError(w, err)
		return
	}
	utils.WriteJSON(w, http.StatusOK, "User updated successfully", res)
}

// DeleteUser godoc
//
//	@Summary		Delete a user
//	@Description	Admin-only. Removes a member from the caller's organization. Owners can only be removed by another owner; you cannot delete yourself.
//	@Tags			users
//	@Param			id	path		string									true	"User ID"
//	@Success		200	{object}	utils.SuccessResponse{data=utils.EmptyData}	"User deleted successfully"
//	@Failure		400	{object}	utils.ErrorResponse
//	@Failure		401	{object}	utils.ErrorResponse
//	@Failure		403	{object}	utils.ErrorResponse
//	@Failure		404	{object}	utils.ErrorResponse
//	@Security		BearerAuth
//	@Router			/api/users/{id} [delete]
func (h *handler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		utils.ErrorJSON(w, http.StatusBadRequest, errors.New("missing user id"), "VALIDATION_ERROR")
		return
	}
	if err := h.service.DeleteUser(r.Context(), id, middleware.GetUserID(r)); err != nil {
		writeUserError(w, err)
		return
	}
	utils.WriteJSON(w, http.StatusOK, "User deleted successfully", nil)
}

func writeUserError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, appErrors.ErrUserNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err, "USER_NOT_FOUND")
	case errors.Is(err, appErrors.ErrEmailExists):
		utils.ErrorJSON(w, http.StatusConflict, err, "EMAIL_EXISTS")
	case errors.Is(err, ErrPhoneExists):
		utils.ErrorJSON(w, http.StatusConflict, err, "PHONE_EXISTS")
	case errors.Is(err, ErrInvalidRole), errors.Is(err, appErrors.ErrInvalidUser):
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
	case errors.Is(err, ErrAccessDenied),
		errors.Is(err, ErrCannotDeleteSelf),
		errors.Is(err, ErrOwnerProtected),
		errors.Is(err, authz.ErrAdminRequired),
		errors.Is(err, authz.ErrOwnerRequired),
		errors.Is(err, authz.ErrNotMember):
		utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
	}
}
