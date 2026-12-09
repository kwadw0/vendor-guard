package main

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	_ "preuvio/docs"
	"preuvio/mail"
)

// @title			Preuvio API
// @version		1.0
// @description	This is a sample server for Preuvio.
// @termsOfService	http://swagger.io/terms/
// @contact.name	API Support
// @contact.url	http://www.swagger.io/support
// @contact.email	support@swagger.io
// @license.name	Apache 2.0
// @license.url	http://www.apache.org/licenses/LICENSE-2.0.html
// @host			localhost:8000
// @BasePath		/
// @securityDefinitions.apikey	BearerAuth
// @in							header
// @name						Authorization
// @description					Type "Bearer" followed by a space and JWT token.
func main() {
	Logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if _, err := os.Stat(".env"); err == nil {
		err := godotenv.Load()
		if err != nil {
			Logger.Warn("Failed to load env", "error", err)
		}
	}

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		Logger.Error("JWT_SECRET is required; refusing to start with an insecure default")
		os.Exit(1)
	}
	if len(jwtSecret) < 32 {
		Logger.Warn("JWT_SECRET should be at least 32 characters")
	}

	mailCfg := mail.LoadConfig()
	if err := mailCfg.Validate(); err != nil {
		Logger.Warn("Invalid mail config, mail will be disabled", "error", err)
		mailCfg.Host = ""
	}

	corsAllowedOrigins := splitCSV(os.Getenv("CORS_ALLOWED_ORIGINS"))
	if len(corsAllowedOrigins) == 0 {
		corsAllowedOrigins = []string{"http://localhost:3000", "http://localhost:5173", "http://localhost:8000"}
	}

	cfg := config{
		Addr: ":" + os.Getenv("PORT"),
		db: dbConfig{
			DSN: os.Getenv("DATABASE_URL"),
		},
		jwtSecret:            jwtSecret,
		requireEmailVerified: parseBool(os.Getenv("REQUIRE_EMAIL_VERIFIED")),
		corsAllowedOrigins:   corsAllowedOrigins,
		mail:                 mailCfg,
	}

	conn, err := pgxpool.New(context.Background(), cfg.db.DSN)
	if err != nil {
		Logger.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer conn.Close()

	app := &application{
		config:    cfg,
		db:        conn,
		validator: validator.New(),
		logger:    Logger,
	}

	if err := app.run(app.mount()); err != nil {
		Logger.Error("Failed to start application", "error", err)
		os.Exit(1)
	}

}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseBool(raw string) bool {
	if raw == "" {
		return false
	}
	v, err := strconv.ParseBool(raw)
	return err == nil && v
}
