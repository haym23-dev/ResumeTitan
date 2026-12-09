package config_test

import (
	"resumetitan/internal/config"
	"testing"
	"time"
)

// test structure for unit testing the env tests
type test struct {
	name    string
	env     map[string]string
	want    config.Config
	wantErr bool
}

// TestLoad written to test the environment variable loading functions
func TestLoad(t *testing.T) {
	tests := []test{
		{
			name: "valid custom values",
			env: map[string]string{
				"HOST": "0.0.0.0",
				"PORT": "8080",
			},
			want: config.Config{
				Host:         "0.0.0.0",
				Port:         "8080",
				DatabasePath: "./db/resumetitan.db",
				BackupDir:    "db/backups",
				BackupKeep:   7,
				AppBaseURL:   "http://localhost:8080",
				DevMode:      true,
				SessionTTL:   30 * 24 * time.Hour,
				SMTPPort:     587,
			},
			wantErr: false,
		},
		{
			name: "custom database path",
			env: map[string]string{
				"DATABASE_PATH": "/data/resumetitan.db",
			},
			want: config.Config{
				Host:         "0.0.0.0",
				Port:         "8080",
				DatabasePath: "/data/resumetitan.db",
				BackupDir:    "/data/backups",
				BackupKeep:   7,
				AppBaseURL:   "http://localhost:8080",
				DevMode:      true,
				SessionTTL:   30 * 24 * time.Hour,
				SMTPPort:     587,
			},
			wantErr: false,
		},
		{
			name: "custom backup settings",
			env: map[string]string{
				"BACKUP_DIR":  "/mnt/offsite",
				"BACKUP_KEEP": "3",
			},
			want: config.Config{
				Host:         "0.0.0.0",
				Port:         "8080",
				DatabasePath: "./db/resumetitan.db",
				BackupDir:    "/mnt/offsite",
				BackupKeep:   3,
				AppBaseURL:   "http://localhost:8080",
				DevMode:      true,
				SessionTTL:   30 * 24 * time.Hour,
				SMTPPort:     587,
			},
			wantErr: false,
		},
		{
			name: "all auth settings parsed",
			env: map[string]string{
				"APP_BASE_URL": "https://resumetitan.com",
				"DEV_MODE":     "false",
				"SESSION_TTL":  "1h",
				"SMTP_HOST":    "smtp.example.com",
				"SMTP_PORT":    "465",
				"SMTP_USER":    "apikey",
				"SMTP_PASS":    "secret",
				"MAIL_FROM":    "noreply@resumetitan.com",
			},
			want: config.Config{
				Host:         "0.0.0.0",
				Port:         "8080",
				DatabasePath: "./db/resumetitan.db",
				BackupDir:    "db/backups",
				BackupKeep:   7,
				AppBaseURL:   "https://resumetitan.com",
				DevMode:      false,
				SessionTTL:   time.Hour,
				SMTPHost:     "smtp.example.com",
				SMTPPort:     465,
				SMTPUser:     "apikey",
				SMTPPass:     "secret",
				MailFrom:     "noreply@resumetitan.com",
			},
			wantErr: false,
		},
		{
			name: "invalid backup keep returns error",
			env: map[string]string{
				"BACKUP_KEEP": "0",
			},
			want:    config.Config{},
			wantErr: true,
		},
		{
			name: "invalid port returns error",
			env: map[string]string{
				"PORT": "abcd",
			},
			want:    config.Config{},
			wantErr: true,
		},
		{
			name: "smtp host without mail from returns error",
			env: map[string]string{
				"SMTP_HOST": "smtp.example.com",
			},
			want:    config.Config{},
			wantErr: true,
		},
		{
			name: "auth requires smtp outside dev mode",
			env: map[string]string{
				"DEV_MODE": "false",
			},
			want:    config.Config{},
			wantErr: true,
		},
		{
			name: "invalid dev mode returns error",
			env: map[string]string{
				"DEV_MODE": "yes-please",
			},
			want:    config.Config{},
			wantErr: true,
		},
		{
			name: "invalid session ttl returns error",
			env: map[string]string{
				"SESSION_TTL": "forever",
			},
			want:    config.Config{},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOST", "")
			t.Setenv("PORT", "")
			t.Setenv("DATABASE_PATH", "")
			t.Setenv("BACKUP_DIR", "")
			t.Setenv("BACKUP_KEEP", "")
			t.Setenv("APP_BASE_URL", "")
			t.Setenv("DEV_MODE", "")
			t.Setenv("SESSION_TTL", "")
			t.Setenv("SMTP_HOST", "")
			t.Setenv("SMTP_PORT", "")
			t.Setenv("SMTP_USER", "")
			t.Setenv("SMTP_PASS", "")
			t.Setenv("MAIL_FROM", "")

			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			got, err := config.Load()

			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}

			if got != tt.want {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
