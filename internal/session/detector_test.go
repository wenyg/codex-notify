package session

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDetectorFindsInteractivePrompt(t *testing.T) {
	detector := NewDetector(10*time.Millisecond, 6)
	detector.ObserveOutput("Should I continue? [y/N]\n")
	time.Sleep(15 * time.Millisecond)

	prompt, ok := detector.Check()
	if !ok {
		t.Fatal("expected awaiting prompt")
	}
	if prompt.Summary != "Should I continue? [y/N]" {
		t.Fatalf("unexpected summary: %q", prompt.Summary)
	}
	if !prompt.Interactive {
		t.Fatal("expected interactive notification")
	}
}

func TestDetectorIgnoresPlainLogs(t *testing.T) {
	detector := NewDetector(10*time.Millisecond, 6)
	detector.ObserveOutput("• Working (3s • esc to interrupt)\n")
	time.Sleep(15 * time.Millisecond)

	if _, ok := detector.Check(); ok {
		t.Fatal("did not expect awaiting prompt")
	}
}

func TestDetectorIgnoresRepeatedTUIRedraws(t *testing.T) {
	detector := NewDetector(20*time.Millisecond, 6)
	chunk := "\x1b[17;1H\x1b[1m›\x1b[22m Should I continue? [y/N]\x1b[19;3H\x1b[2m? for shortcuts\x1b[0m"

	detector.ObserveOutput(chunk)
	time.Sleep(15 * time.Millisecond)
	detector.ObserveOutput(chunk)
	time.Sleep(10 * time.Millisecond)

	prompt, ok := detector.Check()
	if !ok {
		t.Fatal("expected repeated redraws not to postpone detection")
	}
	if prompt.Summary != "Should I continue? [y/N]" {
		t.Fatalf("unexpected prompt summary: %q", prompt.Summary)
	}
}

func TestMeaningfulLinesStripsTerminalNoise(t *testing.T) {
	lines := meaningfulLines("\x1b]10;?\x1b\\\x1b[17;1H\x1b[1m›\x1b[22m Do you want me to continue?\x1b[19;3H\x1b[2m? for shortcuts\x1b[0m")
	if len(lines) != 1 {
		t.Fatalf("unexpected line count: %d", len(lines))
	}
	if lines[0] != "› Do you want me to continue?" {
		t.Fatalf("unexpected line: %q", lines[0])
	}
}

func TestDetectorFindsLatestInteractivePromptNotLatestLine(t *testing.T) {
	detector := NewDetector(10*time.Millisecond, 8)
	detector.ObserveOutput("Do you want me to continue? (yes/no)\n")
	detector.ObserveOutput("› Implement {feature}\n")
	time.Sleep(15 * time.Millisecond)

	prompt, ok := detector.Check()
	if !ok {
		t.Fatal("expected prompt detection")
	}
	if prompt.Summary != "Do you want me to continue? (yes/no)" {
		t.Fatalf("unexpected summary: %q", prompt.Summary)
	}
}

func TestDetectorFindsDeclarativeFinalOutput(t *testing.T) {
	detector := NewDetector(10*time.Millisecond, 8)
	detector.ObserveOutput("• Preparing summary (2s • esc to interrupt)\n")
	detector.ObserveOutput("• 已完成分析，暂时不需要修改代码。\n")
	detector.ObserveOutput("› Implement {feature}\n")
	time.Sleep(15 * time.Millisecond)

	notification, ok := detector.Check()
	if !ok {
		t.Fatal("expected final output notification")
	}
	if notification.Summary != "已完成分析，暂时不需要修改代码。" {
		t.Fatalf("unexpected summary: %q", notification.Summary)
	}
	if notification.Interactive {
		t.Fatal("did not expect interactive notification")
	}
}

func TestDetectorKeepsFullFinalOutputBlock(t *testing.T) {
	detector := NewDetector(10*time.Millisecond, 4)
	detector.ObserveOutput("• Preparing summary (2s • esc to interrupt)\n")
	for i := 1; i <= 30; i++ {
		detector.ObserveOutput(fmt.Sprintf("第 %d 行：测试输出。\n", i))
	}
	time.Sleep(15 * time.Millisecond)

	notification, ok := detector.Check()
	if !ok {
		t.Fatal("expected long final output notification")
	}
	if !strings.Contains(notification.Excerpt, "第 1 行：测试输出。") {
		t.Fatalf("expected first line in excerpt: %q", notification.Excerpt)
	}
	if !strings.Contains(notification.Excerpt, "第 30 行：测试输出。") {
		t.Fatalf("expected last line in excerpt: %q", notification.Excerpt)
	}
	if got := len(strings.Split(notification.Excerpt, "\n")); got != 30 {
		t.Fatalf("unexpected excerpt line count: %d", got)
	}
}

func TestUserFacingLineStripsTrailingStatusSuffix(t *testing.T) {
	line := userFacingLine("明白。不做任何操作，等待你的下一条指令。 no action")
	if line != "明白。不做任何操作，等待你的下一条指令。" {
		t.Fatalf("unexpected cleaned line: %q", line)
	}
}

func TestTransientFragmentIsIgnored(t *testing.T) {
	if !looksLikeTransientFragment("ng no acti") {
		t.Fatal("expected transient fragment to be ignored")
	}
	if looksLikeTransientFragment("第 10 行：正常输出") {
		t.Fatal("did not expect normal output to be treated as transient")
	}
}
