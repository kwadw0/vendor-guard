package form_templates

import (
	"errors"
	"net/http"

	"preuvio/middleware"
	"preuvio/utils"

	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"
)

type FormTemplateHandler interface {
	CreateTemplate(w http.ResponseWriter, r *http.Request)
	GetTemplateByID(w http.ResponseWriter, r *http.Request)
	GetAllTemplates(w http.ResponseWriter, r *http.Request)
	UpdateTemplate(w http.ResponseWriter, r *http.Request)
	DeleteTemplate(w http.ResponseWriter, r *http.Request)
	CloneTemplateToForm(w http.ResponseWriter, r *http.Request)
	GetTemplateDetail(w http.ResponseWriter, r *http.Request)
}

type formTemplateHandler struct {
	service   FormTemplateService
	validator *validator.Validate
}

func NewHandler(service FormTemplateService, v *validator.Validate) FormTemplateHandler {
	return &formTemplateHandler{
		service:   service,
		validator: v,
	}
}

// CreateTemplate godoc
//
//	@Summary		Create a form template
//	@Description	Creates a new global form template
//	@Tags			form-templates
//	@Accept			json
//	@Produce		json
//	@Param			body	body		CreateFormTemplateDto							true	"Template payload"
//	@Success		201		{object}	utils.SuccessResponse{data=FormTemplateResponse}	"Template created successfully"
//	@Failure		400		{object}	utils.ErrorResponse								"Bad request or validation error"
//	@Failure		500		{object}	utils.ErrorResponse								"Internal server error"
//	@Security		BearerAuth
//	@Router			/api/templates [post]
func (h *formTemplateHandler) CreateTemplate(w http.ResponseWriter, r *http.Request) {
	var dto CreateFormTemplateDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "BAD_REQUEST")
		return
	}
	if err := h.validator.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	template, err := h.service.CreateTemplate(r.Context(), dto, middleware.GetUserID(r))
	if err != nil {
		if errors.Is(err, ErrAccessDenied) {
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		return
	}
	utils.WriteJSON(w, http.StatusCreated, "Template created successfully", template)
}

// GetTemplateByID godoc
//
//	@Summary		Get a form template
//	@Description	Retrieves a form template by ID
//	@Tags			form-templates
//	@Produce		json
//	@Param			id	path		string											true	"Template UUID"
//	@Success		200	{object}	utils.SuccessResponse{data=FormTemplateResponse}	"Template retrieved successfully"
//	@Failure		404	{object}	utils.ErrorResponse								"Template not found"
//	@Security		BearerAuth
//	@Router			/api/templates/{id} [get]
func (h *formTemplateHandler) GetTemplateByID(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	template, err := h.service.GetTemplateByID(r.Context(), id, middleware.GetUserID(r))
	if err != nil {
		if errors.Is(err, ErrTemplateNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, err, "TEMPLATE_NOT_FOUND")
			return
		}
		if errors.Is(err, ErrAccessDenied) {
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Template retrieved successfully", template)
}

// GetAllTemplates godoc
//
//	@Summary		List all form templates (paginated)
//	@Description	Retrieves all active form templates
//	@Tags			form-templates
//	@Produce		json
//	@Param			page	query		int	false	"Page (1-based, default 1)"	Minimum(1)
//	@Param			limit	query		int	false	"Limit (default 20, max 50)"	Minimum(1)	Maximum(50)
//	@Success		200		{object}	utils.SuccessResponse{data=[]FormTemplateResponse,meta=utils.PaginationMeta}	"Templates retrieved successfully"
//	@Failure		500		{object}	utils.ErrorResponse									"Internal server error"
//	@Security		BearerAuth
//	@Router			/api/templates [get]
func (h *formTemplateHandler) GetAllTemplates(w http.ResponseWriter, r *http.Request) {
	templates, err := h.service.GetAllTemplates(r.Context(), middleware.GetUserID(r))
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		return
	}
	page, limit, _ := utils.ParsePagination(r.URL.Query(), utils.DefaultLimit, utils.MaxLimit)
	paged, meta := utils.PaginateSlice(templates, page, limit)
	utils.WriteJSONWithMeta(w, http.StatusOK, "Templates retrieved successfully", paged, meta)
}

// UpdateTemplate godoc
//
//	@Summary		Update a form template
//	@Description	Updates an existing form template
//	@Tags			form-templates
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string											true	"Template UUID"
//	@Param			body	body		UpdateFormTemplateDto							true	"Updated template payload"
//	@Success		200		{object}	utils.SuccessResponse{data=FormTemplateResponse}	"Template updated successfully"
//	@Failure		400		{object}	utils.ErrorResponse								"Bad request or validation error"
//	@Failure		404		{object}	utils.ErrorResponse								"Template not found"
//	@Security		BearerAuth
//	@Router			/api/templates/{id} [put]
func (h *formTemplateHandler) UpdateTemplate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var dto UpdateFormTemplateDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "BAD_REQUEST")
		return
	}
	if err := h.validator.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	template, err := h.service.UpdateTemplate(r.Context(), id, dto, middleware.GetUserID(r))
	if err != nil {
		switch {
		case errors.Is(err, ErrTemplateNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "TEMPLATE_NOT_FOUND")
		case errors.Is(err, ErrAccessDenied):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Template updated successfully", template)
}

// DeleteTemplate godoc
//
//	@Summary		Delete a form template
//	@Description	Permanently deletes a form template
//	@Tags			form-templates
//	@Produce		json
//	@Param			id	path		string				true	"Template UUID"
//	@Success		200	{object}	utils.SuccessResponse	"Template deleted successfully"
//	@Failure		404	{object}	utils.ErrorResponse		"Template not found"
//	@Security		BearerAuth
//	@Router			/api/templates/{id} [delete]
func (h *formTemplateHandler) DeleteTemplate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.service.DeleteTemplate(r.Context(), id, middleware.GetUserID(r)); err != nil {
		switch {
		case errors.Is(err, ErrTemplateNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "TEMPLATE_NOT_FOUND")
		case errors.Is(err, ErrAccessDenied):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Template deleted successfully", nil)
}

// CloneTemplateToForm godoc
//
//	@Summary		Clone a template to a form
//	@Description	Clones a form template into a new org form with fresh sections and fields
//	@Tags			form-templates
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string										true	"Template UUID"
//	@Param			body	body		CloneTemplateDto							true	"Clone payload"
//	@Success		201		{object}	utils.SuccessResponse{data=CloneFormResponse}	"Form cloned successfully"
//	@Failure		400		{object}	utils.ErrorResponse							"Bad request or validation error"
//	@Failure		403		{object}	utils.ErrorResponse							"Access denied"
//	@Failure		404		{object}	utils.ErrorResponse							"Template not found"
//	@Security		BearerAuth
//	@Router			/api/templates/{id}/clone [post]
func (h *formTemplateHandler) CloneTemplateToForm(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	id := chi.URLParam(r, "id")
	var dto CloneTemplateDto
	if err := utils.ReadJSON(w, r, &dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "BAD_REQUEST")
		return
	}
	if err := h.validator.Struct(dto); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err, "VALIDATION_ERROR")
		return
	}
	form, err := h.service.CloneTemplateToForm(r.Context(), id, dto, userID)
	if err != nil {
		if errors.Is(err, ErrTemplateNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, err, "TEMPLATE_NOT_FOUND")
			return
		}
		if errors.Is(err, ErrAccessDenied) {
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		return
	}
	utils.WriteJSON(w, http.StatusCreated, "Form cloned successfully", form)
}

// GetTemplateDetail godoc
//
//	@Summary		Get full template with sections and fields
//	@Description	Retrieves a template with all its sections and nested fields in one call
//	@Tags			form-templates
//	@Produce		json
//	@Param			id	path		string										true	"Template UUID"
//	@Success		200	{object}	utils.SuccessResponse{data=TemplateDetailResponse}	"Template detail retrieved successfully"
//	@Failure		404	{object}	utils.ErrorResponse							"Template not found"
//	@Security		BearerAuth
//	@Router			/api/templates/{id}/detail [get]
func (h *formTemplateHandler) GetTemplateDetail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	detail, err := h.service.GetTemplateDetail(r.Context(), id, middleware.GetUserID(r))
	if err != nil {
		switch {
		case errors.Is(err, ErrTemplateNotFound):
			utils.ErrorJSON(w, http.StatusNotFound, err, "TEMPLATE_NOT_FOUND")
		case errors.Is(err, ErrAccessDenied):
			utils.ErrorJSON(w, http.StatusForbidden, err, "FORBIDDEN")
		default:
			utils.ErrorJSON(w, http.StatusInternalServerError, err, "INTERNAL_ERROR")
		}
		return
	}
	utils.WriteJSON(w, http.StatusOK, "Template detail retrieved successfully", detail)
}
