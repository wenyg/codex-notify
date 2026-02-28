package runtime

import (
	"strings"
	"testing"
)

func TestBuildCodexPlanTransformsInteractiveCommand(t *testing.T) {
	plan, err := buildCodexPlan([]string{
		"codex",
		"--no-alt-screen",
		"-C", "/tmp/repo",
		"--model", "gpt-5-codex",
		"--full-auto",
		"Review the README",
	}, nil)
	if err != nil {
		t.Fatalf("buildCodexPlan returned error: %v", err)
	}

	if plan.WorkDir != "/tmp/repo" {
		t.Fatalf("unexpected work dir: %q", plan.WorkDir)
	}
	if got := strings.Join(plan.InitialArgs, " "); got != "--model gpt-5-codex --full-auto" {
		t.Fatalf("unexpected initial args: %q", got)
	}
	if got := strings.Join(plan.ResumeArgs, " "); got != "--model gpt-5-codex --full-auto" {
		t.Fatalf("unexpected resume args: %q", got)
	}
	if got := strings.Join(plan.PromptArgs, " "); got != "Review the README" {
		t.Fatalf("unexpected prompt args: %q", got)
	}
}

func TestBuildCodexPlanRejectsEphemeral(t *testing.T) {
	_, err := buildCodexPlan([]string{"codex", "--ephemeral", "hello"}, nil)
	if err == nil || !strings.Contains(err.Error(), "--ephemeral") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildInitialExecInvocationUsesPromptArgs(t *testing.T) {
	args, stdin := buildInitialExecInvocation([]string{"--model", "gpt-5-codex"}, []string{"Say hi"})
	if stdin {
		t.Fatal("did not expect stdin prompt")
	}
	if got := strings.Join(args, " "); got != "exec --model gpt-5-codex Say hi" {
		t.Fatalf("unexpected args: %q", got)
	}
}

func TestBuildResumeInvocation(t *testing.T) {
	args, err := buildResumeInvocation([]string{"--model", "gpt-5-codex"}, "thread-123", "yes")
	if err != nil {
		t.Fatalf("buildResumeInvocation returned error: %v", err)
	}
	if got := strings.Join(args, " "); got != "exec resume --model gpt-5-codex thread-123 yes" {
		t.Fatalf("unexpected args: %q", got)
	}
}

func TestParseCodexJSONStreamCapturesThreadID(t *testing.T) {
	threadID, finalOutput, err := parseCodexJSONStream(strings.NewReader(strings.Join([]string{
		`{"type":"thread.started","thread_id":"thread-123"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"final answer"}}`,
		`{"type":"error","message":"retrying"}`,
	}, "\n")))
	if err != nil {
		t.Fatalf("parseCodexJSONStream returned error: %v", err)
	}
	if threadID != "thread-123" {
		t.Fatalf("unexpected thread id: %q", threadID)
	}
	if finalOutput != "final answer" {
		t.Fatalf("unexpected final output: %q", finalOutput)
	}
}

func TestSummarizeOutputUsesLastNonBlankLine(t *testing.T) {
	got := summarizeOutput("line one\n\nline two\n")
	if got != "line two" {
		t.Fatalf("unexpected summary: %q", got)
	}
}
