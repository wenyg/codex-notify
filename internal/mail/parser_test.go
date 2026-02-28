package mail

import "testing"

func TestParseReplyCleansQuotedBody(t *testing.T) {
	reply := ParseReply("[Codex][session:sess-123abc] reply needed", "Use option A.\n\nOn Sat, Feb 28, 2026 at 10:00 AM Codex wrote:\n> Session-ID: sess-123abc\n> prompt")
	if reply.SessionID != "sess-123abc" {
		t.Fatalf("unexpected session id: %q", reply.SessionID)
	}
	if reply.Text != "Use option A." {
		t.Fatalf("unexpected cleaned reply: %q", reply.Text)
	}
}

func TestParseReplyFindsSessionIDInBody(t *testing.T) {
	reply := ParseReply("Re: Codex notify", "Ship it.\n\nSession-ID: sess-abc999")
	if reply.SessionID != "sess-abc999" {
		t.Fatalf("unexpected session id: %q", reply.SessionID)
	}
	if reply.Text != "Ship it.\n\nSession-ID: sess-abc999" {
		t.Fatalf("unexpected cleaned reply text: %q", reply.Text)
	}
}

func TestParseReplyStripsSplitQuoteHeader(t *testing.T) {
	reply := ParseReply("Re: [Codex][session:sess-123] reply needed", "yes\n\nOn Sat, 28 Feb 2026 at 13:32, Codex Notify <bot@example.com>\nwrote:\n> quoted")
	if reply.Text != "yes" {
		t.Fatalf("unexpected cleaned reply: %q", reply.Text)
	}
}
