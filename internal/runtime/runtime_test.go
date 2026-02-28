package runtime

import "testing"

func TestInjectionChunksUsesCodexSubmitSequence(t *testing.T) {
	chunks := injectionChunks([]string{"codex", "--no-alt-screen"}, "yes")
	if len(chunks) != 2 {
		t.Fatalf("unexpected chunk count: %d", len(chunks))
	}
	if chunks[0] != "yes" {
		t.Fatalf("unexpected body chunk: %q", chunks[0])
	}
	if chunks[1] != "\x1b[13u" {
		t.Fatalf("unexpected submit chunk: %q", chunks[1])
	}
}

func TestInjectionChunksUsesCarriageReturnForGenericCommand(t *testing.T) {
	chunks := injectionChunks([]string{"/bin/sh", "-lc", "read ans"}, "yes")
	if len(chunks) != 2 {
		t.Fatalf("unexpected chunk count: %d", len(chunks))
	}
	if chunks[1] != "\r" {
		t.Fatalf("unexpected submit chunk: %q", chunks[1])
	}
}
