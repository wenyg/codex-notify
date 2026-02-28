package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type SessionRecord struct {
	ID         string
	Title      string
	Command    string
	Status     string
	PID        int
	ReplyToken string
	LastPrompt string
	MailCursor uint32
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type SessionSummary struct {
	ID         string
	Title      string
	Command    string
	Status     string
	LastPrompt string
	UpdatedAt  time.Time
}

type OutputRecord struct {
	Sequence  int
	Text      string
	CreatedAt time.Time
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	store := &Store{db: db}
	if err := store.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sessions (
			session_id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			command_text TEXT NOT NULL,
			status TEXT NOT NULL,
			pid INTEGER NOT NULL DEFAULT 0,
			reply_token TEXT NOT NULL,
			last_prompt TEXT NOT NULL DEFAULT '',
			mail_cursor INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS outputs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			sequence_number INTEGER NOT NULL,
			text_chunk TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS notifications (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			sequence_number INTEGER NOT NULL,
			message_id TEXT NOT NULL UNIQUE,
			subject TEXT NOT NULL,
			prompt TEXT NOT NULL,
			excerpt TEXT NOT NULL,
			sent_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS inbound_replies (
			provider_message_id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			body_hash TEXT NOT NULL,
			route_status TEXT NOT NULL,
			received_at TEXT NOT NULL,
			injected_at TEXT NOT NULL DEFAULT ''
		)`,
	}

	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate sqlite: %w", err)
		}
	}
	return nil
}

func (s *Store) CreateSession(ctx context.Context, rec SessionRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (
			session_id, title, command_text, status, pid, reply_token, last_prompt, mail_cursor, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.Title, rec.Command, rec.Status, rec.PID, rec.ReplyToken, rec.LastPrompt, rec.MailCursor, rec.CreatedAt.Format(time.RFC3339Nano), rec.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (s *Store) UpdateSessionRuntime(ctx context.Context, sessionID string, pid int, status, prompt string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions
		SET pid = ?, status = ?, last_prompt = ?, updated_at = ?
		WHERE session_id = ?
	`, pid, status, prompt, time.Now().UTC().Format(time.RFC3339Nano), sessionID)
	if err != nil {
		return fmt.Errorf("update session runtime: %w", err)
	}
	return nil
}

func (s *Store) UpdateSessionStatus(ctx context.Context, sessionID, status, prompt string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions
		SET status = ?, last_prompt = ?, updated_at = ?
		WHERE session_id = ?
	`, status, prompt, time.Now().UTC().Format(time.RFC3339Nano), sessionID)
	if err != nil {
		return fmt.Errorf("update session status: %w", err)
	}
	return nil
}

func (s *Store) SetMailCursor(ctx context.Context, sessionID string, cursor uint32) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions
		SET mail_cursor = ?, updated_at = ?
		WHERE session_id = ?
	`, cursor, time.Now().UTC().Format(time.RFC3339Nano), sessionID)
	if err != nil {
		return fmt.Errorf("set mail cursor: %w", err)
	}
	return nil
}

func (s *Store) GetMailCursor(ctx context.Context, sessionID string) (uint32, error) {
	var cursor uint32
	err := s.db.QueryRowContext(ctx, `SELECT mail_cursor FROM sessions WHERE session_id = ?`, sessionID).Scan(&cursor)
	if err != nil {
		return 0, fmt.Errorf("get mail cursor: %w", err)
	}
	return cursor, nil
}

func (s *Store) AppendOutput(ctx context.Context, sessionID string, sequence int, text string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO outputs (session_id, sequence_number, text_chunk, created_at)
		VALUES (?, ?, ?, ?)
	`, sessionID, sequence, text, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("append output: %w", err)
	}
	return nil
}

func (s *Store) ListSessions(ctx context.Context, limit int) ([]SessionSummary, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, title, command_text, status, last_prompt, updated_at
		FROM sessions
		ORDER BY updated_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	summaries := make([]SessionSummary, 0, limit)
	for rows.Next() {
		var summary SessionSummary
		var updated string
		if err := rows.Scan(&summary.ID, &summary.Title, &summary.Command, &summary.Status, &summary.LastPrompt, &updated); err != nil {
			return nil, fmt.Errorf("scan session summary: %w", err)
		}
		summary.UpdatedAt = parseTimestamp(updated)
		summaries = append(summaries, summary)
	}
	return summaries, rows.Err()
}

func (s *Store) GetOutputs(ctx context.Context, sessionID string, limit int) ([]OutputRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT sequence_number, text_chunk, created_at
		FROM outputs
		WHERE session_id = ?
		ORDER BY id DESC
		LIMIT ?
	`, sessionID, limit)
	if err != nil {
		return nil, fmt.Errorf("get outputs: %w", err)
	}
	defer rows.Close()

	reversed := make([]OutputRecord, 0, limit)
	for rows.Next() {
		var record OutputRecord
		var created string
		if err := rows.Scan(&record.Sequence, &record.Text, &created); err != nil {
			return nil, fmt.Errorf("scan output: %w", err)
		}
		record.CreatedAt = parseTimestamp(created)
		reversed = append(reversed, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}
	return reversed, nil
}

func (s *Store) AddNotification(ctx context.Context, sessionID string, sequence int, messageID, subject, prompt, excerpt string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO notifications (session_id, sequence_number, message_id, subject, prompt, excerpt, sent_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, sessionID, sequence, messageID, subject, prompt, excerpt, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("add notification: %w", err)
	}
	return nil
}

func (s *Store) NotificationMessageIDs(ctx context.Context, sessionID string) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT message_id
		FROM notifications
		WHERE session_id = ?
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list notification ids: %w", err)
	}
	defer rows.Close()

	ids := make(map[string]struct{})
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, fmt.Errorf("scan notification id: %w", err)
		}
		ids[strings.TrimSpace(value)] = struct{}{}
	}
	return ids, rows.Err()
}

func (s *Store) RecordInboundReply(ctx context.Context, providerMessageID, sessionID, bodyHash, routeStatus string, injected bool) (bool, error) {
	injectedAt := ""
	if injected {
		injectedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO inbound_replies (
			provider_message_id, session_id, body_hash, route_status, received_at, injected_at
		) VALUES (?, ?, ?, ?, ?, ?)
	`, providerMessageID, sessionID, bodyHash, routeStatus, time.Now().UTC().Format(time.RFC3339Nano), injectedAt)
	if err != nil {
		return false, fmt.Errorf("record inbound reply: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record inbound reply rows affected: %w", err)
	}
	return affected == 1, nil
}

func parseTimestamp(raw string) time.Time {
	value, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return value
}
