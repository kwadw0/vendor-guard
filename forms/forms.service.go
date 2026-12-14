package forms

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"preuvio/internal/audit"
	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var ErrFormNotFound = errors.New("form not found")
var ErrAccessDenied = errors.New("access denied")

type FormService interface {
	CreateForm(ctx context.Context, dto CreateFormDto, userID string) (FormResponse, error)
	GetFormByID(ctx context.Context, id string, userID string) (FormResponse, error)
	GetFormsByOrg(ctx context.Context, userID string) ([]FormResponse, error)
	UpdateForm(ctx context.Context, id string, dto UpdateFormDto, userID string) (FormResponse, error)
	DeleteForm(ctx context.Context, id string, userID string) error
	GetFormDetail(ctx context.Context, id string, userID string) (FormDetailResponse, error)
}

type formService struct {
	repo *repo.Queries
}

func NewService(queries *repo.Queries) FormService {
	return &formService{repo: queries}
}

func (s *formService) CreateForm(ctx context.Context, dto CreateFormDto, userID string) (FormResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return FormResponse{}, err
	}

	org, err := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if err != nil {
		return FormResponse{}, ErrAccessDenied
	}

	// Scratch creation only - template cloning is via POST /templates/{id}/clone
	// which correctly deep-copies sections/fields with lineage.
	allowResubmit := false
	if dto.AllowResubmit != nil {
		allowResubmit = *dto.AllowResubmit
	}
	form, err := s.repo.CreateForm(ctx, repo.CreateFormParams{
		OrganizationID: org.ID,
		TemplateID:     pgtype.UUID{Valid: false},
		Title:          dto.Title,
		Description: pgtype.Text{
			String: dto.Description,
			Valid:  dto.Description != "",
		},
		Status:        "draft",
		AllowResubmit: allowResubmit,
	})
	if err != nil {
		return FormResponse{}, err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: org.ID,
		ActorID:        userUUID,
		Action:         "form.created",
		EntityType:     "form",
		EntityID:       form.ID,
		After:          form,
	})
	return mapFormToResponse(form), nil
}

func (s *formService) GetFormByID(ctx context.Context, id string, userID string) (FormResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return FormResponse{}, err
	}

	formUUID, err := uuid.Parse(id)
	if err != nil {
		return FormResponse{}, err
	}

	org, orgErr := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if orgErr == nil {
		form, err := s.repo.GetFormByID(ctx, formUUID)
		if err != nil {
			return FormResponse{}, ErrFormNotFound
		}

		if form.OrganizationID != org.ID {
			return FormResponse{}, ErrAccessDenied
		}

		return mapFormToResponse(form), nil
	}

	// Partner users may read forms assigned to them (vendor work queue).
	partner, pErr := s.repo.GetPartnerByUserID(ctx, userUUID)
	if pErr != nil {
		return FormResponse{}, ErrAccessDenied
	}
	form, err := s.repo.GetFormByID(ctx, formUUID)
	if err != nil {
		return FormResponse{}, ErrFormNotFound
	}
	if form.OrganizationID != partner.OrganizationID {
		return FormResponse{}, ErrAccessDenied
	}
	if _, err := s.repo.GetLiveAssignment(ctx, repo.GetLiveAssignmentParams{
		FormID:    formUUID,
		PartnerID: partner.ID,
	}); err != nil {
		return FormResponse{}, ErrAccessDenied
	}

	return mapFormToResponse(form), nil
}

func (s *formService) GetFormsByOrg(ctx context.Context, userID string) ([]FormResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return nil, err
	}

	org, err := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if err != nil {
		return nil, ErrAccessDenied
	}

	forms, err := s.repo.GetFormsByOrg(ctx, org.ID)
	if err != nil {
		return nil, err
	}

	response := make([]FormResponse, 0, len(forms))
	for _, f := range forms {
		response = append(response, mapFormToResponse(f))
	}
	return response, nil
}

func (s *formService) UpdateForm(ctx context.Context, id string, dto UpdateFormDto, userID string) (FormResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return FormResponse{}, err
	}

	formUUID, err := uuid.Parse(id)
	if err != nil {
		return FormResponse{}, err
	}

	org, err := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if err != nil {
		return FormResponse{}, ErrAccessDenied
	}

	form, err := s.repo.GetFormByID(ctx, formUUID)
	if err != nil {
		return FormResponse{}, ErrFormNotFound
	}

	if form.OrganizationID != org.ID {
		return FormResponse{}, ErrAccessDenied
	}

	status := form.Status
	if dto.Status != "" {
		status = dto.Status
	}
	allowResubmit := form.AllowResubmit
	if dto.AllowResubmit != nil {
		allowResubmit = *dto.AllowResubmit
	}

	updated, err := s.repo.UpdateForm(ctx, repo.UpdateFormParams{
		ID:    formUUID,
		Title: dto.Title,
		Description: pgtype.Text{
			String: dto.Description,
			Valid:  dto.Description != "",
		},
		Status:        status,
		AllowResubmit: allowResubmit,
	})
	if err != nil {
		return FormResponse{}, err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: org.ID,
		ActorID:        userUUID,
		Action:         "form.updated",
		EntityType:     "form",
		EntityID:       formUUID,
		Before:         form,
		After:          updated,
	})
	return mapFormToResponse(updated), nil
}

func (s *formService) DeleteForm(ctx context.Context, id string, userID string) error {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return err
	}

	formUUID, err := uuid.Parse(id)
	if err != nil {
		return err
	}

	org, err := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if err != nil {
		return ErrAccessDenied
	}

	form, err := s.repo.GetFormByID(ctx, formUUID)
	if err != nil {
		return ErrFormNotFound
	}

	if form.OrganizationID != org.ID {
		return ErrAccessDenied
	}

	// Archive the form and revoke live assignments; submissions are kept.
	if err := s.repo.DeleteForm(ctx, formUUID); err != nil {
		return err
	}
	if err := s.repo.RevokeAssignmentsByForm(ctx, formUUID); err != nil {
		return err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: form.OrganizationID,
		ActorID:        userUUID,
		Action:         "form.archived",
		EntityType:     "form",
		EntityID:       formUUID,
		Before:         form,
	})
	return nil
}

func (s *formService) GetFormDetail(ctx context.Context, id string, userID string) (FormDetailResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return FormDetailResponse{}, err
	}
	formUUID, err := uuid.Parse(id)
	if err != nil {
		return FormDetailResponse{}, err
	}
	org, orgErr := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if orgErr == nil {
		form, err := s.repo.GetFormByID(ctx, formUUID)
		if err != nil {
			return FormDetailResponse{}, ErrFormNotFound
		}
		if form.OrganizationID != org.ID {
			return FormDetailResponse{}, ErrAccessDenied
		}
		return s.buildFormDetail(ctx, form)
	}

	// Partner users may read the full detail of forms assigned to them,
	// so the vendor renderer needs only this one call.
	partner, pErr := s.repo.GetPartnerByUserID(ctx, userUUID)
	if pErr != nil {
		return FormDetailResponse{}, ErrAccessDenied
	}
	form, err := s.repo.GetFormByID(ctx, formUUID)
	if err != nil {
		return FormDetailResponse{}, ErrFormNotFound
	}
	if form.OrganizationID != partner.OrganizationID {
		return FormDetailResponse{}, ErrAccessDenied
	}
	if _, err := s.repo.GetLiveAssignment(ctx, repo.GetLiveAssignmentParams{
		FormID:    formUUID,
		PartnerID: partner.ID,
	}); err != nil {
		return FormDetailResponse{}, ErrAccessDenied
	}
	return s.buildFormDetail(ctx, form)
}

func (s *formService) buildFormDetail(ctx context.Context, form repo.Form) (FormDetailResponse, error) {
	formUUID := form.ID
	sections, err := s.repo.GetFormSectionsByFormID(ctx, pgtype.UUID{Bytes: formUUID, Valid: true})
	if err != nil {
		return FormDetailResponse{}, err
	}
	fields, err := s.repo.GetFormFieldsByFormID(ctx, pgtype.UUID{Bytes: formUUID, Valid: true})
	if err != nil {
		return FormDetailResponse{}, err
	}
	fieldsBySection := make(map[uuid.UUID][]FormFieldDetail, len(sections))
	for _, f := range fields {
		fieldsBySection[f.SectionID] = append(fieldsBySection[f.SectionID], mapFormFieldToDetail(f))
	}
	detailSections := make([]FormSectionWithFields, 0, len(sections))
	for _, sec := range sections {
		detailSections = append(detailSections, FormSectionWithFields{
			Section: mapFormSectionToDetail(sec),
			Fields:  fieldsBySection[sec.ID],
		})
	}
	for i := range detailSections {
		if detailSections[i].Fields == nil {
			detailSections[i].Fields = []FormFieldDetail{}
		}
	}
	return FormDetailResponse{
		Form:     mapFormToResponse(form),
		Sections: detailSections,
	}, nil
}

func mapFormSectionToDetail(s repo.FormSection) SectionDetailResponse {
	formID := ""
	if s.FormID.Valid {
		formID = uuid.UUID(s.FormID.Bytes).String()
	}
	return SectionDetailResponse{
		ID:          s.ID.String(),
		FormID:      formID,
		Title:       s.Title,
		Description: s.Description.String,
		SortOrder:   int(s.SortOrder),
		CreatedAt:   s.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:   s.UpdatedAt.Time.Format(time.RFC3339),
	}
}

func mapFormFieldToDetail(f repo.FormField) FormFieldDetail {
	var validation interface{}
	if f.Validation != nil {
		_ = json.Unmarshal(f.Validation, &validation)
	}
	var options interface{}
	if f.Options != nil {
		_ = json.Unmarshal(f.Options, &options)
	}
	formID := ""
	if f.FormID.Valid {
		formID = uuid.UUID(f.FormID.Bytes).String()
	}
	return FormFieldDetail{
		ID:          f.ID.String(),
		FormID:      formID,
		SectionID:   f.SectionID.String(),
		FieldType:   f.FieldType,
		Label:       f.Label,
		Key:         f.Key,
		Description: f.Description.String,
		Placeholder: f.Placeholder.String,
		IsRequired:  f.IsRequired,
		SortOrder:   int(f.SortOrder),
		Validation:  validation,
		Options:     options,
		CreatedAt:   f.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:   f.UpdatedAt.Time.Format(time.RFC3339),
	}
}

func mapFormToResponse(f repo.Form) FormResponse {
	templateID := ""
	if f.TemplateID.Valid {
		templateID = uuid.UUID(f.TemplateID.Bytes).String()
	}
	return FormResponse{
		ID:             f.ID.String(),
		OrganizationID: f.OrganizationID.String(),
		TemplateID:     templateID,
		Title:          f.Title,
		Description:    f.Description.String,
		Status:         f.Status,
		AllowResubmit:  f.AllowResubmit,
		CreatedAt:      f.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:      f.UpdatedAt.Time.Format(time.RFC3339),
	}
}
