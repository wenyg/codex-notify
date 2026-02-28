package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

const (
	defaultPollInterval  = 20 * time.Second
	defaultIdleThreshold = 4 * time.Second
	defaultExcerptLines  = 12
)

type Config struct {
	StateDir string        `toml:"state_dir"`
	Mail     MailConfig    `toml:"mail"`
	Session  SessionConfig `toml:"session"`
}

type MailConfig struct {
	Enabled           bool     `toml:"enabled"`
	FromName          string   `toml:"from_name"`
	FromAddress       string   `toml:"from_address"`
	ToAddress         string   `toml:"to_address"`
	Username          string   `toml:"username"`
	Password          string   `toml:"password"`
	PasswordEnv       string   `toml:"password_env"`
	SMTPHost          string   `toml:"smtp_host"`
	SMTPPort          int      `toml:"smtp_port"`
	IMAPHost          string   `toml:"imap_host"`
	IMAPPort          int      `toml:"imap_port"`
	Inbox             string   `toml:"inbox"`
	AuthorizedSenders []string `toml:"authorized_senders"`
	PollInterval      string   `toml:"poll_interval"`
}

type SessionConfig struct {
	IdleThreshold string `toml:"idle_threshold"`
	ExcerptLines  int    `toml:"excerpt_lines"`
	TitlePrefix   string `toml:"title_prefix"`
}

func DefaultPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); strings.TrimSpace(xdg) != "" {
		return filepath.Join(xdg, "codex-notify", "config.toml"), nil
	}

	home, err := os.UserHomeDir()
	if err == nil {
		legacy := filepath.Join(home, ".config", "codex-notify", "config.toml")
		if _, statErr := os.Stat(legacy); statErr == nil {
			return legacy, nil
		}
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate config dir: %w", err)
	}
	return filepath.Join(configDir, "codex-notify", "config.toml"), nil
}

func Load(path string) (Config, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return Config{}, err
		}
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}

	var cfg Config
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}

	if err := cfg.applyDefaults(path); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) applyDefaults(path string) error {
	if c.StateDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return fmt.Errorf("locate config dir: %w", err)
		}
		c.StateDir = filepath.Join(configDir, "codex-notify")
	}

	resolvedState, err := expandPath(c.StateDir)
	if err != nil {
		return fmt.Errorf("expand state_dir: %w", err)
	}
	c.StateDir = resolvedState

	c.Mail.Inbox = firstNonEmpty(c.Mail.Inbox, "INBOX")
	if c.Mail.PollInterval == "" {
		c.Mail.PollInterval = defaultPollInterval.String()
	}
	if len(c.Mail.AuthorizedSenders) == 0 {
		switch {
		case c.Mail.ToAddress != "":
			c.Mail.AuthorizedSenders = []string{strings.ToLower(c.Mail.ToAddress)}
		case c.Mail.Username != "":
			c.Mail.AuthorizedSenders = []string{strings.ToLower(c.Mail.Username)}
		}
	}
	for i, sender := range c.Mail.AuthorizedSenders {
		c.Mail.AuthorizedSenders[i] = strings.ToLower(strings.TrimSpace(sender))
	}
	if c.Mail.Password == "" && c.Mail.PasswordEnv != "" {
		c.Mail.Password = os.Getenv(c.Mail.PasswordEnv)
	}

	if c.Session.IdleThreshold == "" {
		c.Session.IdleThreshold = defaultIdleThreshold.String()
	}
	if c.Session.ExcerptLines <= 0 {
		c.Session.ExcerptLines = defaultExcerptLines
	}
	c.Session.TitlePrefix = firstNonEmpty(c.Session.TitlePrefix, "Codex")

	if err := ensureDir(c.StateDir); err != nil {
		return fmt.Errorf("ensure state dir: %w", err)
	}

	if c.Mail.Enabled {
		if err := c.ValidateMail(); err != nil {
			return fmt.Errorf("validate mail config in %s: %w", path, err)
		}
	}

	return nil
}

func (c Config) ValidateMail() error {
	missing := make([]string, 0, 8)
	require := func(value, name string) {
		if strings.TrimSpace(value) == "" {
			missing = append(missing, name)
		}
	}

	require(c.Mail.FromAddress, "mail.from_address")
	require(c.Mail.ToAddress, "mail.to_address")
	require(c.Mail.Username, "mail.username")
	require(c.Mail.Password, "mail.password or mail.password_env")
	require(c.Mail.SMTPHost, "mail.smtp_host")
	require(c.Mail.IMAPHost, "mail.imap_host")
	if c.Mail.SMTPPort == 0 {
		missing = append(missing, "mail.smtp_port")
	}
	if c.Mail.IMAPPort == 0 {
		missing = append(missing, "mail.imap_port")
	}
	if len(missing) > 0 {
		return errors.New("missing " + strings.Join(missing, ", "))
	}
	if strings.EqualFold(strings.TrimSpace(c.Mail.FromAddress), strings.TrimSpace(c.Mail.ToAddress)) {
		return errors.New("mail.from_address and mail.to_address must be different")
	}
	return nil
}

func (c Config) PollInterval() time.Duration {
	return parseDurationOrDefault(c.Mail.PollInterval, defaultPollInterval)
}

func (c Config) IdleThreshold() time.Duration {
	return parseDurationOrDefault(c.Session.IdleThreshold, defaultIdleThreshold)
}

func (c Config) DatabasePath() string {
	return filepath.Join(c.StateDir, "state.db")
}

func (c Config) SessionTitle(prefix, fallback string) string {
	prefix = firstNonEmpty(prefix, c.Session.TitlePrefix)
	if prefix == "" {
		return fallback
	}
	return prefix + ": " + fallback
}

func parseDurationOrDefault(raw string, fallback time.Duration) time.Duration {
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func expandPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		rest := strings.TrimPrefix(path, "~")
		rest = strings.TrimPrefix(rest, string(os.PathSeparator))
		path = filepath.Join(home, rest)
	}
	return os.ExpandEnv(path), nil
}

func ensureDir(path string) error {
	return os.MkdirAll(path, 0o755)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
