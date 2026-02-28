package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"codex-notify/internal/config"
	"codex-notify/internal/mail"
	"codex-notify/internal/session"
	"codex-notify/internal/store"
)

type RunOptions struct {
	ConfigPath string
	Title      string
	Command    []string
	Stdin      *os.File
	Stdout     io.Writer
	Stderr     io.Writer
}

type Runtime struct {
	cfg       config.Config
	store     *store.Store
	manager   *session.Manager
	detector  *session.Detector
	sender    *mail.Sender
	poller    *mail.Poller
	stdin     *os.File
	stdout    io.Writer
	stderr    io.Writer
	sessionID string
	title     string
	command   []string
	replyTok  string

	awaiting      bool
	outputSeq     int
	notifySeq     int
	mailCursor    uint32
	knownMsgIDs   map[string]struct{}
	threadRefs    []string
	lastPrompt    string
	lastThreadID  string
	lastNotifyKey string
}

func Run(opts RunOptions) error {
	if isCodexCommand(opts.Command) {
		return runCodexExec(opts)
	}

	if len(opts.Command) == 0 {
		return fmt.Errorf("missing command after run")
	}

	cfg, err := config.Load(opts.ConfigPath)
	if err != nil {
		return err
	}

	stateStore, err := store.Open(cfg.DatabasePath())
	if err != nil {
		return err
	}
	defer stateStore.Close()

	title := opts.Title
	if strings.TrimSpace(title) == "" {
		title = cfg.SessionTitle("", strings.Join(opts.Command, " "))
	}

	sessionID := generateID("sess")
	replyToken := generateID("reply")

	now := time.Now().UTC()
	if err := stateStore.CreateSession(context.Background(), store.SessionRecord{
		ID:         sessionID,
		Title:      title,
		Command:    strings.Join(opts.Command, " "),
		Status:     "starting",
		PID:        0,
		ReplyToken: replyToken,
		LastPrompt: "",
		MailCursor: 0,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	manager, err := session.Start(ctx, opts.Command, opts.Stdin, opts.Stdout)
	if err != nil {
		return err
	}
	defer manager.Close()

	runtime := &Runtime{
		cfg:         cfg,
		store:       stateStore,
		manager:     manager,
		detector:    session.NewDetector(cfg.IdleThreshold(), cfg.Session.ExcerptLines),
		sender:      mail.NewSender(cfg.Mail),
		poller:      mail.NewPoller(cfg.Mail),
		stdin:       opts.Stdin,
		stdout:      opts.Stdout,
		stderr:      opts.Stderr,
		sessionID:   sessionID,
		title:       title,
		command:     opts.Command,
		replyTok:    replyToken,
		knownMsgIDs: make(map[string]struct{}),
		threadRefs:  make([]string, 0, 8),
	}

	if err := runtime.store.UpdateSessionRuntime(ctx, runtime.sessionID, manager.PID(), "running", ""); err != nil {
		return err
	}

	if cfg.Mail.Enabled {
		cursor, err := runtime.poller.BootstrapCursor(ctx)
		if err != nil {
			return err
		}
		runtime.mailCursor = cursor
		if err := runtime.store.SetMailCursor(ctx, runtime.sessionID, cursor); err != nil {
			return err
		}
	}

	_, _ = fmt.Fprintf(opts.Stderr, "session %s started for %s\n", sessionID, strings.Join(opts.Command, " "))
	return runtime.loop(ctx)
}

func (r *Runtime) loop(ctx context.Context) error {
	detectTicker := time.NewTicker(1 * time.Second)
	defer detectTicker.Stop()

	var pollTicker *time.Ticker
	if r.cfg.Mail.Enabled {
		pollTicker = time.NewTicker(r.cfg.PollInterval())
		defer pollTicker.Stop()
	}

	for {
		select {
		case <-ctx.Done():
			_ = r.store.UpdateSessionStatus(context.Background(), r.sessionID, "interrupted", r.lastPrompt)
			return ctx.Err()
		case event, ok := <-r.manager.Events():
			if !ok {
				return nil
			}
			if err := r.handleEvent(ctx, event); err != nil {
				return err
			}
			if event.Type == session.EventExit {
				return event.Err
			}
		case <-detectTicker.C:
			if err := r.handleDetection(ctx); err != nil {
				return err
			}
		case <-pollTick(pollTicker):
			if err := r.handleMailPoll(ctx); err != nil {
				_, _ = fmt.Fprintf(r.stderr, "mail poll failed: %v\n", err)
			}
		}
	}
}

func (r *Runtime) handleEvent(ctx context.Context, event session.Event) error {
	switch event.Type {
	case session.EventOutput:
		r.outputSeq++
		r.detector.ObserveOutput(event.Text)
		if err := r.store.AppendOutput(ctx, r.sessionID, r.outputSeq, event.Text); err != nil {
			return err
		}
		if r.awaiting && strings.TrimSpace(sessionSanitize(event.Text)) != "" {
			r.awaiting = false
			r.lastPrompt = ""
			if err := r.store.UpdateSessionStatus(ctx, r.sessionID, "running", ""); err != nil {
				return err
			}
		}
	case session.EventInput:
		r.detector.ObserveInput()
		if r.awaiting {
			r.awaiting = false
			r.lastPrompt = ""
			if err := r.store.UpdateSessionStatus(ctx, r.sessionID, "running", ""); err != nil {
				return err
			}
		}
	case session.EventExit:
		status := "exited"
		if event.Err != nil {
			status = "failed"
		}
		if err := r.store.UpdateSessionStatus(ctx, r.sessionID, status, r.lastPrompt); err != nil {
			return err
		}
		if event.Err != nil {
			return event.Err
		}
	case session.EventError:
		return event.Err
	}
	return nil
}

func (r *Runtime) handleDetection(ctx context.Context) error {
	notification, ok := r.detector.Check()
	if !ok {
		return nil
	}
	r.awaiting = notification.Interactive
	r.lastPrompt = notification.Summary

	status := "notified"
	if notification.Interactive {
		status = "awaiting_input"
	}
	if err := r.store.UpdateSessionStatus(ctx, r.sessionID, status, notification.Summary); err != nil {
		return err
	}
	if !r.cfg.Mail.Enabled {
		return nil
	}
	return r.sendNotification(ctx, notification)
}

func (r *Runtime) sendNotification(ctx context.Context, notification session.Notification) error {
	notifyKey := notification.Summary + "\n---\n" + notification.Excerpt
	if notifyKey == r.lastNotifyKey {
		return nil
	}
	r.notifySeq++

	subjectPrompt := notification.Summary
	subjectPrefix := "update"
	if notification.Interactive {
		subjectPrefix = "reply requested"
	}
	subject := fmt.Sprintf("[Codex][session:%s] %s - %s", r.sessionID, subjectPrefix, subjectPrompt)
	body := r.notificationBody(notification)

	sent, err := r.sender.Send(ctx, mail.OutboundMessage{
		Subject:    subject,
		Body:       body,
		InReplyTo:  r.lastThreadID,
		References: append([]string(nil), r.threadRefs...),
	})
	if err != nil {
		return err
	}

	r.lastThreadID = sent.MessageID
	r.knownMsgIDs[sent.MessageID] = struct{}{}
	r.threadRefs = append(r.threadRefs, sent.MessageID)
	r.lastNotifyKey = notifyKey
	return r.store.AddNotification(ctx, r.sessionID, r.notifySeq, sent.MessageID, subject, notification.Summary, notification.Excerpt)
}

func (r *Runtime) notificationBody(notification session.Notification) string {
	statusText := "update available"
	introText := "Codex has an update for you."
	if notification.Interactive {
		statusText = "awaiting input"
		introText = "Codex needs your reply."
	}

	return strings.TrimSpace(fmt.Sprintf(`%s

Session: %s
Session-ID: %s
Reply-Token: %s
Command: %s
Status: %s

Latest output:
%s

Reply directly to this email from an authorized sender. Only the new text you write will be injected back into the session.
`, introText, r.title, r.sessionID, r.replyTok, strings.Join(r.command, " "), statusText, notification.Excerpt)) + "\n"
}

func (r *Runtime) handleMailPoll(ctx context.Context) error {
	replies, nextCursor, err := r.poller.Poll(ctx, r.mailCursor)
	if err != nil {
		return err
	}
	if nextCursor != r.mailCursor {
		r.mailCursor = nextCursor
		if err := r.store.SetMailCursor(ctx, r.sessionID, r.mailCursor); err != nil {
			return err
		}
	}

	for _, reply := range replies {
		if err := r.handleReply(ctx, reply); err != nil {
			_, _ = fmt.Fprintf(r.stderr, "skip inbound reply %s: %v\n", reply.MessageID, err)
		}
	}
	return nil
}

func (r *Runtime) handleReply(ctx context.Context, reply mail.ReplyMessage) error {
	if reply.MessageID == "" {
		return nil
	}
	if mail.IgnoreKnownOutboundMessage(reply.MessageID, r.knownMsgIDs) {
		_, _ = fmt.Fprintf(r.stderr, "ignoring outbound notification copy %s for session %s\n", reply.MessageID, r.sessionID)
		return nil
	}
	if !mail.AuthorizedSender(reply.From, r.cfg.Mail.AuthorizedSenders) {
		_, _ = r.store.RecordInboundReply(ctx, reply.MessageID, r.sessionID, mail.ReplyHash(reply.Text), "rejected_sender", false)
		return fmt.Errorf("unauthorized sender %s", reply.From)
	}

	decision := mail.EvaluateReply(r.sessionID, reply, r.knownMsgIDs)
	if !decision.Matched && decision.Reason == "other_session" {
		_, _ = fmt.Fprintf(r.stderr, "ignoring reply %s for other session %s\n", reply.MessageID, decision.ParsedSessionID)
		return nil
	}
	if !decision.Matched {
		_, _ = fmt.Fprintf(r.stderr, "ignoring unmatched mail %s for session %s\n", reply.MessageID, r.sessionID)
		return nil
	}

	body := decision.Body
	if body == "" {
		_, _ = r.store.RecordInboundReply(ctx, reply.MessageID, r.sessionID, mail.ReplyHash(reply.Text), "empty", false)
		return fmt.Errorf("empty reply body")
	}

	routeStatus := "injected"
	inserted, err := r.store.RecordInboundReply(ctx, reply.MessageID, r.sessionID, mail.ReplyHash(body), routeStatus, true)
	if err != nil || !inserted {
		return err
	}

	if err := r.manager.InjectChunks(injectionChunks(r.command, body), 120*time.Millisecond); err != nil {
		return err
	}
	r.detector.ObserveInput()
	r.awaiting = false
	r.lastPrompt = ""
	_, _ = fmt.Fprintf(r.stderr, "injected email reply %s from %s into session %s\n", reply.MessageID, reply.From, r.sessionID)
	return r.store.UpdateSessionStatus(ctx, r.sessionID, "running", "")
}

func generateID(prefix string) string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(buf)
}

func pollTick(ticker *time.Ticker) <-chan time.Time {
	if ticker == nil {
		return nil
	}
	return ticker.C
}

func sessionSanitize(chunk string) string {
	return strings.TrimSpace(strings.ReplaceAll(chunk, "\r", ""))
}

func injectionPayload(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.TrimRight(body, "\n")
	return body + "\r"
}

func injectionChunks(command []string, body string) []string {
	payload := strings.ReplaceAll(body, "\r\n", "\n")
	payload = strings.TrimRight(payload, "\n")
	if payload == "" {
		return []string{submitSequence(command)}
	}
	return []string{payload, submitSequence(command)}
}

func submitSequence(command []string) string {
	if len(command) == 0 {
		return "\r"
	}

	name := strings.ToLower(filepath.Base(command[0]))
	if name == "codex" {
		return "\x1b[13u"
	}
	return "\r"
}
