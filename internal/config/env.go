package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Host         string
	Port         string
	DatabasePath string
	BackupDir    string
	BackupKeep   int

	// AppBaseURL is the public origin used to build links in outbound email
	// (password reset, email verification).
	AppBaseURL string
	// DevMode prints outbound email to the log instead of sending it, and is
	// only allowed when no SMTP relay is configured.
	DevMode bool
	// SessionTTL is how long a session lasts between touches (sliding expiry).
	SessionTTL time.Duration

	// SMTP delivery for auth email (reset/verify). Required once not in DevMode.
	SMTPHost string
	SMTPPort int
	SMTPUser string
	SMTPPass string
	MailFrom string
}

// Load is used to safely load in environment variables
func Load() (Config, error) {
	var problems []string

	host := getEnvOrDefault("HOST", "0.0.0.0")
	port := getEnvOrDefault("PORT", "8080")
	databasePath := getEnvOrDefault("DATABASE_PATH", "./db/resumetitan.db")
	backupDir := getEnvOrDefault("BACKUP_DIR", filepath.Join(filepath.Dir(databasePath), "backups"))
	backupKeep := 7

	if raw := strings.TrimSpace(os.Getenv("BACKUP_KEEP")); raw != "" {
		keep, err := strconv.Atoi(raw)
		if err != nil || keep < 1 {
			problems = append(problems, fmt.Sprintf("variable BACKUP_KEEP must be an integer of at least 1, got %q", raw))
		} else {
			backupKeep = keep
		}
	}

	trimmedPort := strings.TrimSpace(port)
	n, err := strconv.Atoi(strings.TrimSpace(trimmedPort))
	if err != nil || n < 1 || n > 65535 {
		problems = append(problems, fmt.Sprintf("variable PORT must be an integer between 1 and 65535, got %q", port))
	} else {
		port = trimmedPort
	}

	appBaseURL := getEnvOrDefault("APP_BASE_URL", "http://localhost:8080")

	devMode := true
	if raw := strings.TrimSpace(os.Getenv("DEV_MODE")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			problems = append(problems, fmt.Sprintf("variable DEV_MODE must be a boolean, got %q", raw))
		} else {
			devMode = parsed
		}
	}

	sessionTTL := 30 * 24 * time.Hour
	if raw := strings.TrimSpace(os.Getenv("SESSION_TTL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			problems = append(problems, fmt.Sprintf("variable SESSION_TTL must be a positive duration such as 720h, got %q", raw))
		} else {
			sessionTTL = parsed
		}
	}

	smtpHost := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	smtpPort := 587
	if raw := strings.TrimSpace(os.Getenv("SMTP_PORT")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 65535 {
			problems = append(problems, fmt.Sprintf("variable SMTP_PORT must be an integer between 1 and 65535, got %q", raw))
		} else {
			smtpPort = parsed
		}
	}
	smtpUser := os.Getenv("SMTP_USER")
	smtpPass := os.Getenv("SMTP_PASS")
	mailFrom := strings.TrimSpace(os.Getenv("MAIL_FROM"))

	switch {
	case smtpHost != "" && mailFrom == "":
		problems = append(problems, "MAIL_FROM must be set when SMTP_HOST is set")
	case smtpHost == "" && !devMode:
		problems = append(problems, "SMTP_HOST must be set unless DEV_MODE is true")
	}

	if len(problems) > 0 {
		return Config{}, fmt.Errorf("invalid configuration:\n - %s", strings.Join(problems, "\n - "))
	}

	return Config{
		Host:         host,
		Port:         port,
		DatabasePath: databasePath,
		BackupDir:    backupDir,
		BackupKeep:   backupKeep,
		AppBaseURL:   appBaseURL,
		DevMode:      devMode,
		SessionTTL:   sessionTTL,
		SMTPHost:     smtpHost,
		SMTPPort:     smtpPort,
		SMTPUser:     smtpUser,
		SMTPPass:     smtpPass,
		MailFrom:     mailFrom,
	}, nil
}

// Get environment variable, or return default fallback string.
// Used for optional env variables
func getEnvOrDefault(key, fallback string) string {
	if val, ok := os.LookupEnv(key); ok && strings.TrimSpace(val) != "" {
		return val
	}

	return fallback
}
