package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultPathPrefersExistingDotConfigFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	configPath := filepath.Join(home, ".config", "codex-notify", "config.toml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.WriteFile(configPath, []byte(""), 0o644); err != nil {
		t.Fatalf("write config file: %v", err)
	}

	got, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath returned error: %v", err)
	}
	if got != configPath {
		t.Fatalf("unexpected config path: got %q want %q", got, configPath)
	}
}

func TestValidateMailRejectsSameSenderAndRecipient(t *testing.T) {
	cfg := Config{
		Mail: MailConfig{
			Enabled:     true,
			FromAddress: "same@example.com",
			ToAddress:   "same@example.com",
			Username:    "same@example.com",
			Password:    "secret",
			SMTPHost:    "smtp.example.com",
			SMTPPort:    587,
			IMAPHost:    "imap.example.com",
			IMAPPort:    993,
		},
	}

	err := cfg.ValidateMail()
	if err == nil {
		t.Fatal("expected validation error")
	}
	if got := err.Error(); got != "mail.from_address and mail.to_address must be different" {
		t.Fatalf("unexpected error: %q", got)
	}
}
