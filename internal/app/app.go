package app

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"codex-notify/internal/config"
	"codex-notify/internal/mail"
	"codex-notify/internal/runtime"
	"codex-notify/internal/store"
)

func Run(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}

	switch args[0] {
	case "run":
		return runCommand(args[1:], stdin, stdout, stderr)
	case "sessions":
		return sessionsCommand(args[1:], stdout, stderr)
	case "logs":
		return logsCommand(args[1:], stdout, stderr)
	case "doctor":
		return doctorCommand(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  codex-notify run [--config PATH] [--title TITLE] -- <command...>
  codex-notify sessions [--config PATH] [--limit N]
  codex-notify logs --session ID [--config PATH] [--limit N]
  codex-notify doctor [--config PATH]
`)
}

func runCommand(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)

	var cfgPath string
	var title string
	flags.StringVar(&cfgPath, "config", "", "config file path")
	flags.StringVar(&title, "title", "", "session title override")

	commandArgs, err := parseRunArgs(flags, args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if len(commandArgs) == 0 {
		fmt.Fprintln(stderr, "missing command after --")
		return 2
	}

	err = runtime.Run(runtime.RunOptions{
		ConfigPath: cfgPath,
		Title:      title,
		Command:    commandArgs,
		Stdin:      stdin,
		Stdout:     stdout,
		Stderr:     stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "run failed: %v\n", err)
		return 1
	}
	return 0
}

func sessionsCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("sessions", flag.ContinueOnError)
	flags.SetOutput(stderr)

	var cfgPath string
	var limit int
	flags.StringVar(&cfgPath, "config", "", "config file path")
	flags.IntVar(&limit, "limit", 20, "max sessions to print")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "load config: %v\n", err)
		return 1
	}
	stateStore, err := store.Open(cfg.DatabasePath())
	if err != nil {
		fmt.Fprintf(stderr, "open state: %v\n", err)
		return 1
	}
	defer stateStore.Close()

	sessions, err := stateStore.ListSessions(context.Background(), limit)
	if err != nil {
		fmt.Fprintf(stderr, "list sessions: %v\n", err)
		return 1
	}

	for _, session := range sessions {
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\n", session.ID, session.Status, session.UpdatedAt.Format("2006-01-02 15:04:05"), session.Title, session.LastPrompt)
	}
	return 0
}

func logsCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("logs", flag.ContinueOnError)
	flags.SetOutput(stderr)

	var cfgPath string
	var sessionID string
	var limit int
	flags.StringVar(&cfgPath, "config", "", "config file path")
	flags.StringVar(&sessionID, "session", "", "session id")
	flags.IntVar(&limit, "limit", 50, "max chunks to print")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if sessionID == "" {
		fmt.Fprintln(stderr, "--session is required")
		return 2
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "load config: %v\n", err)
		return 1
	}
	stateStore, err := store.Open(cfg.DatabasePath())
	if err != nil {
		fmt.Fprintf(stderr, "open state: %v\n", err)
		return 1
	}
	defer stateStore.Close()

	outputs, err := stateStore.GetOutputs(context.Background(), sessionID, limit)
	if err != nil {
		fmt.Fprintf(stderr, "load logs: %v\n", err)
		return 1
	}
	for _, output := range outputs {
		fmt.Fprintf(stdout, "[%04d] %s", output.Sequence, output.Text)
		if !strings.HasSuffix(output.Text, "\n") {
			fmt.Fprintln(stdout)
		}
	}
	return 0
}

func doctorCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(stderr)

	var cfgPath string
	flags.StringVar(&cfgPath, "config", "", "config file path")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "load config: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "config ok\nstate dir: %s\ndatabase: %s\nmail enabled: %t\n", cfg.StateDir, cfg.DatabasePath(), cfg.Mail.Enabled)
	if !cfg.Mail.Enabled {
		return 0
	}

	sender := mail.NewSender(cfg.Mail)
	poller := mail.NewPoller(cfg.Mail)
	if _, err := poller.BootstrapCursor(context.Background()); err != nil {
		fmt.Fprintf(stderr, "imap check failed: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "imap login ok")

	_, err = sender.Send(context.Background(), mail.OutboundMessage{
		Subject: "codex-notify doctor check",
		Body:    "This is a connectivity test from codex-notify doctor.\n",
	})
	if err != nil {
		fmt.Fprintf(stderr, "smtp check failed: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "smtp send ok")
	return 0
}

func parseRunArgs(flags *flag.FlagSet, args []string) ([]string, error) {
	delim := -1
	for i, arg := range args {
		if arg == "--" {
			delim = i
			break
		}
	}

	if delim == -1 {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		return flags.Args(), nil
	}
	if err := flags.Parse(args[:delim]); err != nil {
		return nil, err
	}
	return args[delim+1:], nil
}
