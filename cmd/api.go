package main

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-playground/validator/v10"
	"github.com/jackc/pgx/v5/pgxpool"
	httpSwagger "github.com/swaggo/http-swagger/v2"

	"preuvio/auth"
	"preuvio/form_assignments"
	"preuvio/form_fields"
	"preuvio/form_sections"
	"preuvio/form_submissions"
	"preuvio/form_templates"
	"preuvio/forms"
	"preuvio/internal/audit"
	"preuvio/internal/repo"
	"preuvio/mail"
	appMiddleware "preuvio/middleware"
	"preuvio/organizations"
	"preuvio/partners"
	"preuvio/roles"
	"preuvio/users"
)

func (app *application) run(h http.Handler) error {
	app.logger.Info("Server is running and listening at", "addr", app.config.Addr)
	app.logger.Info("Documentation at http://localhost:8000/api/docs/index.html")
	return http.ListenAndServe(app.config.Addr, h)
}

func (app *application) mount() http.Handler {
	r := chi.NewRouter()
	auditRecorder := audit.NewRecorder(app.logger, app.db)
	r.Use(middleware.Logger)
	// Client IP comes from the TCP peer by default. When deploying behind a
	// known reverse proxy, switch to ClientIPFromXFFTrustedProxies(n) or
	// ClientIPFromXFF(cidrs...) so X-Forwarded-For is only trusted from it.
	r.Use(middleware.ClientIPFromRemoteAddr)
	// The recorder reads the client IP above and the user agent header.
	r.Use(audit.Middleware(auditRecorder))
	r.Use(appMiddleware.CORS(app.config.corsAllowedOrigins))

	// Protect the public auth endpoints from credential stuffing and
	// enumeration. 20 requests per minute per client IP.
	authLimiter := appMiddleware.NewRateLimiter(20, time.Minute)

	r.Get("/api/docs/*", httpSwagger.Handler(
		httpSwagger.URL("/api/docs/doc.json"),
	))

	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		_, err := w.Write([]byte("hello world"))
		if err != nil {
			app.logger.Error("failed to write response", "error", err)
		}
	})

	repoQueries := repo.New(app.db)
	authMiddleware := appMiddleware.RequireAuth(app.config.jwtSecret)
	auditAdminService := audit.NewAdminService(repoQueries)
	auditHandler := audit.NewHandler(auditAdminService, app.validator)

	// Mail service (disabled when SMTP_HOST empty — logs instead of sending)
	mailService := mail.NewService(app.config.mail, app.logger)

	// Auth routes
	authService := auth.NewService(repoQueries, app.config.jwtSecret, app.config.requireEmailVerified, mailService)
	authHandler := auth.NewHandler(authService, app.validator)

	r.Route("/api/auth", func(r chi.Router) {
		r.With(authLimiter.Middleware).Post("/signup", authHandler.Signup)
		r.With(authLimiter.Middleware).Post("/login", authHandler.Login)
		r.With(authLimiter.Middleware).Post("/refresh", authHandler.RefreshToken)
		r.With(authMiddleware).Post("/logout", authHandler.Logout)
		r.Get("/verify-email", authHandler.VerifyEmail)
		r.With(authLimiter.Middleware).Post("/forgot-password", authHandler.ForgotPassword)
		r.With(authLimiter.Middleware).Post("/reset-password", authHandler.ResetPassword)
	})

	// User routes - all authenticated; authorization is enforced per-user and
	// scoped to the caller's organization inside the service.
	userService := users.NewService(app.db, repoQueries)
	userHandler := users.NewHandler(userService, app.validator)

	r.Route("/api/users", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/", userHandler.CreateUser)
		r.Get("/", userHandler.GetAllUsers)
		r.Get("/me", userHandler.GetMe)
		r.Get("/{id}", userHandler.GetUser)
		r.Put("/{id}", userHandler.UpdateUser)
		r.Delete("/{id}", userHandler.DeleteUser)
	})

	// Organization routes
	orgService := organizations.NewOrganizationService(app.db, repoQueries)
	orgHandler := organizations.NewOrganizationHandler(orgService, app.validator)

	r.Route("/api/organizations", func(r chi.Router) {
		r.With(authMiddleware).Post("/", orgHandler.CreateOrganization)
		r.With(authMiddleware).Get("/me", orgHandler.GetOrganizationByUserID)

		r.With(authMiddleware).Get("/", orgHandler.GetAllOrganizations)
		r.With(authMiddleware).Get("/{id}", orgHandler.GetOrganizationById)
		r.With(authMiddleware).Put("/{id}", orgHandler.UpdateOrganization)
		r.With(authMiddleware).Delete("/{id}", orgHandler.DeleteOrganization)
	})

	// Partner routes
	partnerService := partners.NewService(repoQueries)
	partnerHandler := partners.NewPartnerHandler(partnerService, app.validator)

	partnerInviteService := partners.NewInviteService(repoQueries, app.config.jwtSecret, mailService)
	partnerInviteHandler := partners.NewInviteHandler(partnerInviteService, app.validator)

	// Assignment service - the permission slip behind every submission
	assignmentService := form_assignments.NewService(repoQueries)
	assignmentHandler := form_assignments.NewHandler(assignmentService, app.validator)

	// Unified submission service - hoisted: reused by /api/partners/{id}/submissions + /api/forms + /api/submissions
	formSubmissionService := form_submissions.NewServiceWithPool(app.db, repoQueries)
	formSubmissionHandler := form_submissions.NewHandler(formSubmissionService, app.validator)

	// Role routes (writes admin/owner-only, reads need org membership — enforced in service)
	roleService := roles.NewService(repoQueries)
	roleHandler := roles.NewHandler(roleService, app.validator)

	r.Route("/api/roles", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/", roleHandler.CreateRole)
		r.Get("/", roleHandler.ListRoles)
		r.Get("/{id}", roleHandler.GetRoleByID)
		r.Put("/{id}", roleHandler.UpdateRole)
		r.Delete("/{id}", roleHandler.DeleteRole)
	})

	r.Route("/api/partners", func(r chi.Router) {
		r.With(authMiddleware).Post("/", partnerHandler.CreatePartner)
		r.With(authMiddleware).Get("/", partnerHandler.GetAllPartners)
		r.With(authMiddleware).Get("/me", partnerHandler.GetMyPartner)
		r.With(authMiddleware).Get("/{id}", partnerHandler.GetPartnerByID)
		r.With(authMiddleware).Put("/{id}", partnerHandler.UpdatePartner)
		r.With(authMiddleware).Delete("/{id}", partnerHandler.DeletePartner)

		// Partner invitation routes
		r.With(authMiddleware).Post("/{partnerId}/invite", partnerInviteHandler.InvitePartnerUser)
		r.With(authMiddleware).Get("/{partnerId}/invite", partnerInviteHandler.GetPartnerInvitations)

		// Partner assignments (org view for the vendor profile page)
		r.With(authMiddleware).Get("/{id}/assignments", assignmentHandler.GetAssignmentsByPartner)
		// Partner submissions (org view + partner own view — enforced in service)
		r.With(authMiddleware).Get("/{partnerId}/submissions", formSubmissionHandler.GetSubmissionsByPartnerID)
	})

	// Public partner invitation acceptance
	r.Post("/api/partners/invite/accept", partnerInviteHandler.AcceptInvitation)

	// Form template routes
	formTemplateService := form_templates.NewServiceWithPool(app.db, repoQueries)
	formTemplateHandler := form_templates.NewHandler(formTemplateService, app.validator)
	templateFieldService := form_templates.NewTemplateFieldService(repoQueries)
	templateFieldHandler := form_templates.NewTemplateFieldHandler(templateFieldService, app.validator)

	sectionService := form_sections.NewService(repoQueries)
	sectionHandler := form_sections.NewHandler(sectionService, app.validator)

	r.Route("/api/templates", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/", formTemplateHandler.CreateTemplate)
		r.Get("/", formTemplateHandler.GetAllTemplates)
		r.Get("/{id}", formTemplateHandler.GetTemplateByID)
		r.Get("/{id}/detail", formTemplateHandler.GetTemplateDetail)
		r.Put("/{id}", formTemplateHandler.UpdateTemplate)
		r.Delete("/{id}", formTemplateHandler.DeleteTemplate)
		r.Post("/{id}/clone", formTemplateHandler.CloneTemplateToForm)

		// Template section routes
		r.Post("/{id}/sections", sectionHandler.CreateTemplateSection)
		r.Get("/{id}/sections", sectionHandler.GetTemplateSections)

		// Template field routes
		r.Post("/{id}/fields", templateFieldHandler.CreateField)
		r.Get("/{id}/fields", templateFieldHandler.GetFieldsByTemplateID)
		r.Put("/fields/{fieldId}", templateFieldHandler.UpdateField)
		r.Delete("/fields/{fieldId}", templateFieldHandler.DeleteField)
	})

	// Form routes - unified services (scratch creation via forms, clone via templates)
	formService := forms.NewService(repoQueries)
	formHandler := forms.NewHandler(formService, app.validator)

	// Unified field service - single implementation for both form and template fields (same table)
	formFieldService := form_fields.NewService(repoQueries)
	formFieldHandler := form_fields.NewHandler(formFieldService, app.validator)

	r.Route("/api/forms", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/", formHandler.CreateForm) // scratch only; for template use POST /templates/{id}/clone
		r.Get("/", formHandler.GetFormsByOrg)
		r.Get("/{id}", formHandler.GetFormByID)
		r.Get("/{id}/detail", formHandler.GetFormDetail)
		r.Put("/{id}", formHandler.UpdateForm)
		r.Delete("/{id}", formHandler.DeleteForm)

		// Form section routes
		r.Post("/{id}/sections", sectionHandler.CreateFormSection)
		r.Get("/{id}/sections", sectionHandler.GetFormSections)

		// Form field routes
		r.Post("/{id}/fields", formFieldHandler.CreateField)
		r.Get("/{id}/fields", formFieldHandler.GetFieldsByFormID)
		r.Put("/{id}/fields/{fieldId}", formFieldHandler.UpdateField)
		r.Delete("/{id}/fields/{fieldId}", formFieldHandler.DeleteField)

		// Form submission routes
		r.Post("/{id}/submissions", formSubmissionHandler.CreateSubmission)
		r.Get("/{id}/submissions", formSubmissionHandler.GetSubmissionsByFormID)

		// Form assignment routes (the permission slip behind submissions)
		r.Post("/{id}/assign", assignmentHandler.AssignForm)
		r.Get("/{id}/assignments", assignmentHandler.GetAssignmentsByForm)
		r.Delete("/{id}/assignments/{partnerId}", assignmentHandler.RevokeAssignment)
	})

	// Vendor work queue - partner's assigned forms
	r.Route("/api/assignments", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Get("/me", assignmentHandler.GetMyAssignments)
	})

	// Generic section routes (update/delete both form and template sections)
	r.Route("/api/sections", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Put("/{sectionId}", sectionHandler.UpdateSection)
		r.Delete("/{sectionId}", sectionHandler.DeleteSection)
	})

	// Submission routes - org-scoped enriched list + detail/review (single query, no N+1)
	r.Route("/api/submissions", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Get("/", formSubmissionHandler.ListSubmissions)
		r.Get("/{id}", formSubmissionHandler.GetSubmissionByID)
		r.Put("/{id}/review", formSubmissionHandler.ReviewSubmission)
		r.Post("/{id}/reopen", formSubmissionHandler.ReopenSubmission)
		r.Get("/{id}/comments", formSubmissionHandler.ListComments)
		r.Post("/{id}/comments", formSubmissionHandler.CreateComment)
		r.Delete("/{id}/comments/{commentId}", formSubmissionHandler.DeleteComment)
	})

	// Audit log - owner/admin only, always scoped to the caller's org.
	r.Route("/api/audit-events", func(r chi.Router) {
		r.Use(authMiddleware)
		r.Get("/", auditHandler.List)
		r.Get("/export", auditHandler.Export)
		r.Get("/verify", auditHandler.Verify)
	})

	return r
}

type application struct {
	config    config
	db        *pgxpool.Pool
	validator *validator.Validate
	logger    *slog.Logger
}

type config struct {
	Addr                 string
	jwtSecret            string
	requireEmailVerified bool
	corsAllowedOrigins   []string
	db                   dbConfig
	mail                 mail.Config
}

type dbConfig struct {
	DSN string
}
