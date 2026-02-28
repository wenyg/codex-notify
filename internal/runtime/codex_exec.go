package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"codex-notify/internal/config"
	"codex-notify/internal/mail"
	"codex-notify/internal/store"

	"golang.org/x/term"
)

type codexExecRuntime struct {
	cfg        config.Config
	store      *store.Store
	sender     *mail.Sender
	poller     *mail.Poller
	stdout     io.Writer
	stderr     io.Writer
	sessionID  string
	title      string
	command    []string
	replyTok   string
	mailCursor uint32

	workDir       string
	initialArgs   []string
	initialPrompt []string
	resumeArgs    []string
	threadID      string

	outputSeq     int
	notifySeq     int
	knownMsgIDs   map[string]struct{}
	threadRefs    []string
	lastPrompt    string
	lastThreadID  string
	lastNotifyKey string
}

type codexJSONEvent struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Message  string `json:"message"`
	Item     struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"item"`
}

func runCodexExec(opts RunOptions) error {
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

	plan, err := buildCodexPlan(opts.Command, opts.Stdin)
	if err != nil {
		return err
	}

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

	r := &codexExecRuntime{
		cfg:           cfg,
		store:         stateStore,
		sender:        mail.NewSender(cfg.Mail),
		poller:        mail.NewPoller(cfg.Mail),
		stdout:        opts.Stdout,
		stderr:        opts.Stderr,
		sessionID:     sessionID,
		title:         title,
		command:       opts.Command,
		replyTok:      replyToken,
		mailCursor:    0,
		workDir:       plan.WorkDir,
		initialArgs:   plan.InitialArgs,
		initialPrompt: plan.PromptArgs,
		resumeArgs:    plan.ResumeArgs,
		knownMsgIDs:   make(map[string]struct{}),
		threadRefs:    make([]string, 0, 8),
	}

	if cfg.Mail.Enabled {
		cursor, err := r.poller.BootstrapCursor(ctx)
		if err != nil {
			return err
		}
		r.mailCursor = cursor
		if err := r.store.SetMailCursor(ctx, r.sessionID, cursor); err != nil {
			return err
		}
	}

	_, _ = fmt.Fprintf(opts.Stderr, "session %s started for %s\n", sessionID, strings.Join(opts.Command, " "))
	return r.loop(ctx, opts.Stdin)
}

func (r *codexExecRuntime) loop(ctx context.Context, stdin *os.File) error {
	if err := r.runInitialTurn(ctx, stdin); err != nil {
		if ctx.Err() != nil {
			_ = r.store.UpdateSessionStatus(context.Background(), r.sessionID, "interrupted", r.lastPrompt)
			return ctx.Err()
		}
		_ = r.store.UpdateSessionStatus(context.Background(), r.sessionID, "failed", r.lastPrompt)
		return err
	}

	if !r.cfg.Mail.Enabled {
		return r.store.UpdateSessionStatus(ctx, r.sessionID, "exited", r.lastPrompt)
	}

	for {
		reply, err := r.waitForReply(ctx)
		if err != nil {
			if ctx.Err() != nil {
				_ = r.store.UpdateSessionStatus(context.Background(), r.sessionID, "interrupted", r.lastPrompt)
				return ctx.Err()
			}
			_ = r.store.UpdateSessionStatus(context.Background(), r.sessionID, "failed", r.lastPrompt)
			return err
		}
		if err := r.runResumeTurn(ctx, reply); err != nil {
			if ctx.Err() != nil {
				_ = r.store.UpdateSessionStatus(context.Background(), r.sessionID, "interrupted", r.lastPrompt)
				return ctx.Err()
			}
			_ = r.store.UpdateSessionStatus(context.Background(), r.sessionID, "failed", r.lastPrompt)
			return err
		}
	}
}

func (r *codexExecRuntime) runInitialTurn(ctx context.Context, stdin *os.File) error {
	args, promptFromStdin := buildInitialExecInvocation(r.initialArgs, r.initialPrompt)
	return r.runTurn(ctx, args, promptFromStdin, stdin)
}

func (r *codexExecRuntime) runResumeTurn(ctx context.Context, reply string) error {
	if strings.TrimSpace(r.threadID) == "" {
		return fmt.Errorf("missing Codex thread id for resume")
	}

	args, err := buildResumeInvocation(r.resumeArgs, r.threadID, reply)
	if err != nil {
		return err
	}
	return r.runTurn(ctx, args, false, nil)
}

func (r *codexExecRuntime) runTurn(ctx context.Context, args []string, promptFromStdin bool, stdin *os.File) error {
	args = append(args, "--json")
	cmd := exec.CommandContext(ctx, "codex", args...)
	if r.workDir != "" {
		cmd.Dir = r.workDir
	}
	if promptFromStdin && stdin != nil {
		cmd.Stdin = stdin
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("capture codex stdout: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("capture codex stderr: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start codex exec: %w", err)
	}
	if err := r.store.UpdateSessionRuntime(ctx, r.sessionID, cmd.Process.Pid, "running", r.lastPrompt); err != nil {
		return err
	}

	type streamParseResult struct {
		threadID    string
		finalOutput string
		err         error
	}
	parseCh := make(chan streamParseResult, 1)
	go func() {
		threadID, finalOutput, parseErr := parseCodexJSONStream(stdoutPipe)
		parseCh <- streamParseResult{threadID: threadID, finalOutput: finalOutput, err: parseErr}
	}()

	copyErrCh := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(r.stderr, stderrPipe)
		copyErrCh <- copyErr
	}()

	waitErr := cmd.Wait()
	streamResult := <-parseCh
	copyErr := <-copyErrCh

	if streamResult.err != nil {
		return streamResult.err
	}
	if copyErr != nil {
		return fmt.Errorf("read codex stderr: %w", copyErr)
	}
	if streamResult.threadID != "" {
		r.threadID = streamResult.threadID
	}
	finalOutput := strings.TrimSpace(streamResult.finalOutput)

	if waitErr != nil {
		if finalOutput != "" {
			_ = r.recordFinalOutput(ctx, finalOutput)
		}
		return fmt.Errorf("codex exec failed: %w", waitErr)
	}
	if finalOutput == "" {
		return fmt.Errorf("codex exec returned no final output")
	}

	return r.recordFinalOutput(ctx, finalOutput)
}

func (r *codexExecRuntime) recordFinalOutput(ctx context.Context, finalOutput string) error {
	r.outputSeq++
	stored := finalOutput
	if !strings.HasSuffix(stored, "\n") {
		stored += "\n"
	}
	if err := r.store.AppendOutput(ctx, r.sessionID, r.outputSeq, stored); err != nil {
		return err
	}

	if _, err := io.WriteString(r.stdout, stored); err != nil {
		return err
	}

	r.lastPrompt = summarizeOutput(finalOutput)
	if err := r.store.UpdateSessionStatus(ctx, r.sessionID, "waiting_for_reply", r.lastPrompt); err != nil {
		return err
	}
	if !r.cfg.Mail.Enabled {
		return nil
	}
	return r.sendNotification(ctx, finalOutput)
}

func (r *codexExecRuntime) sendNotification(ctx context.Context, finalOutput string) error {
	notifyKey := finalOutput
	if notifyKey == r.lastNotifyKey {
		return nil
	}

	r.notifySeq++
	subject := fmt.Sprintf("[Codex][session:%s] update - %s", r.sessionID, summarizeOutput(finalOutput))
	body := strings.TrimSpace(fmt.Sprintf(`Codex finished a turn and is waiting for your next reply.

Session: %s
Session-ID: %s
Reply-Token: %s
Command: %s
Status: waiting_for_reply

Latest output:
%s

Reply directly to this email from an authorized sender. Your reply will be sent as the next prompt with %q.
`, r.title, r.sessionID, r.replyTok, strings.Join(r.command, " "), finalOutput, "codex exec resume")) + "\n"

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
	return r.store.AddNotification(ctx, r.sessionID, r.notifySeq, sent.MessageID, subject, r.lastPrompt, finalOutput)
}

func (r *codexExecRuntime) waitForReply(ctx context.Context) (string, error) {
	ticker := time.NewTicker(r.cfg.PollInterval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
			replies, nextCursor, err := r.poller.Poll(ctx, r.mailCursor)
			if err != nil {
				_, _ = fmt.Fprintf(r.stderr, "mail poll failed: %v\n", err)
				continue
			}
			if nextCursor != r.mailCursor {
				r.mailCursor = nextCursor
				if err := r.store.SetMailCursor(ctx, r.sessionID, r.mailCursor); err != nil {
					return "", err
				}
			}

			for _, reply := range replies {
				body, matched, err := r.consumeReply(ctx, reply)
				if err != nil {
					_, _ = fmt.Fprintf(r.stderr, "skip inbound reply %s: %v\n", reply.MessageID, err)
					continue
				}
				if matched {
					return body, nil
				}
			}
		}
	}
}

func (r *codexExecRuntime) consumeReply(ctx context.Context, reply mail.ReplyMessage) (string, bool, error) {
	if reply.MessageID == "" {
		return "", false, nil
	}
	if mail.IgnoreKnownOutboundMessage(reply.MessageID, r.knownMsgIDs) {
		_, _ = fmt.Fprintf(r.stderr, "ignoring outbound notification copy %s for session %s\n", reply.MessageID, r.sessionID)
		return "", false, nil
	}
	if !mail.AuthorizedSender(reply.From, r.cfg.Mail.AuthorizedSenders) {
		_, _ = r.store.RecordInboundReply(ctx, reply.MessageID, r.sessionID, mail.ReplyHash(reply.Text), "rejected_sender", false)
		return "", false, fmt.Errorf("unauthorized sender %s", reply.From)
	}

	decision := mail.EvaluateReply(r.sessionID, reply, r.knownMsgIDs)
	if !decision.Matched && decision.Reason == "other_session" {
		_, _ = fmt.Fprintf(r.stderr, "ignoring reply %s for other session %s\n", reply.MessageID, decision.ParsedSessionID)
		return "", false, nil
	}
	if !decision.Matched {
		_, _ = fmt.Fprintf(r.stderr, "ignoring unmatched mail %s for session %s\n", reply.MessageID, r.sessionID)
		return "", false, nil
	}

	body := strings.TrimSpace(decision.Body)
	if body == "" {
		_, _ = r.store.RecordInboundReply(ctx, reply.MessageID, r.sessionID, mail.ReplyHash(reply.Text), "empty", false)
		return "", false, fmt.Errorf("empty reply body")
	}

	inserted, err := r.store.RecordInboundReply(ctx, reply.MessageID, r.sessionID, mail.ReplyHash(body), "accepted", true)
	if err != nil {
		return "", false, err
	}
	if !inserted {
		return "", false, nil
	}

	_, _ = fmt.Fprintf(r.stderr, "accepted email reply %s from %s for session %s\n", reply.MessageID, reply.From, r.sessionID)
	return body, true, r.store.UpdateSessionStatus(ctx, r.sessionID, "running", "")
}

type codexPlan struct {
	WorkDir     string
	InitialArgs []string
	PromptArgs  []string
	ResumeArgs  []string
}

func buildCodexPlan(command []string, stdin *os.File) (codexPlan, error) {
	if len(command) == 0 || !isCodexCommand(command) {
		return codexPlan{}, fmt.Errorf("not a codex command")
	}

	args := append([]string(nil), command[1:]...)
	if len(args) > 0 && args[0] == "exec" {
		args = args[1:]
	}
	if len(args) > 0 && args[0] == "resume" {
		return codexPlan{}, fmt.Errorf("manual codex exec resume is not supported; reply to the email thread instead")
	}
	if len(args) > 0 && args[0] == "review" {
		return codexPlan{}, fmt.Errorf("codex exec review is not supported by codex-notify run")
	}

	workDir := ""
	initialFlags := make([]string, 0, len(args))
	resumeFlags := make([]string, 0, len(args))
	promptArgs := make([]string, 0, 1)

	appendResumeFlag := func(flag string, value string, hasValue bool) {
		switch flag {
		case "-c", "--config", "--enable", "--disable", "-i", "--image", "-m", "--model",
			"--full-auto", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check":
			resumeFlags = append(resumeFlags, flag)
			if hasValue {
				resumeFlags = append(resumeFlags, value)
			}
		}
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--no-alt-screen":
			continue
		case "--json":
			continue
		case "-o", "--output-last-message":
			if i+1 >= len(args) {
				return codexPlan{}, fmt.Errorf("%s requires a value", arg)
			}
			i++
			continue
		case "-C", "--cd":
			if i+1 >= len(args) {
				return codexPlan{}, fmt.Errorf("%s requires a directory", arg)
			}
			i++
			workDir = args[i]
			continue
		case "--ephemeral":
			return codexPlan{}, fmt.Errorf("codex-notify requires persistent Codex sessions; remove --ephemeral")
		case "-c", "--config", "--enable", "--disable", "-i", "--image", "-m", "--model",
			"--local-provider", "-s", "--sandbox", "-p", "--profile", "--add-dir",
			"--output-schema", "--color":
			if i+1 >= len(args) {
				return codexPlan{}, fmt.Errorf("%s requires a value", arg)
			}
			value := args[i+1]
			i++
			initialFlags = append(initialFlags, arg, value)
			appendResumeFlag(arg, value, true)
			continue
		case "--oss", "--full-auto", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check":
			initialFlags = append(initialFlags, arg)
			appendResumeFlag(arg, "", false)
			continue
		}

		if strings.HasPrefix(arg, "-") {
			initialFlags = append(initialFlags, arg)
			continue
		}
		promptArgs = append(promptArgs, arg)
	}

	if len(promptArgs) == 0 && stdin != nil && term.IsTerminal(int(stdin.Fd())) {
		return codexPlan{}, fmt.Errorf("codex non-interactive mode requires an initial prompt argument or piped stdin")
	}

	return codexPlan{
		WorkDir:     workDir,
		InitialArgs: initialFlags,
		PromptArgs:  promptArgs,
		ResumeArgs:  resumeFlags,
	}, nil
}

func buildInitialExecInvocation(initialFlags, promptArgs []string) ([]string, bool) {
	args := []string{"exec"}
	args = append(args, initialFlags...)
	if len(promptArgs) == 0 {
		return args, true
	}
	args = append(args, promptArgs...)
	return args, false
}

func buildResumeInvocation(resumeFlags []string, threadID, reply string) ([]string, error) {
	reply = strings.TrimSpace(strings.ReplaceAll(reply, "\r\n", "\n"))
	if reply == "" {
		return nil, fmt.Errorf("empty resume reply")
	}

	args := []string{"exec", "resume"}
	args = append(args, resumeFlags...)
	args = append(args, threadID, reply)
	return args, nil
}

func parseCodexJSONStream(r io.Reader) (string, string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	threadID := ""
	finalOutput := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}

		var event codexJSONEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		if event.Type == "thread.started" && strings.TrimSpace(event.ThreadID) != "" {
			threadID = strings.TrimSpace(event.ThreadID)
		}
		if event.Type == "item.completed" && event.Item.Type == "agent_message" && strings.TrimSpace(event.Item.Text) != "" {
			finalOutput = strings.TrimSpace(event.Item.Text)
		}
	}
	if err := scanner.Err(); err != nil {
		return threadID, finalOutput, fmt.Errorf("read codex json stream: %w", err)
	}
	return threadID, finalOutput, nil
}

func summarizeOutput(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line
		}
	}
	return ""
}

func isCodexCommand(command []string) bool {
	if len(command) == 0 {
		return false
	}
	return strings.EqualFold(filepath.Base(command[0]), "codex")
}
