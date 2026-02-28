package mail

import "testing"

func TestEvaluateReplyMatchesByThreadHeader(t *testing.T) {
	decision := EvaluateReply("sess-123", ReplyMessage{
		Subject:   "Re: [Codex][session:sess-123] reply needed",
		InReplyTo: "<msg-1@example.com>",
		Text:      "yes\n\n> quoted",
	}, map[string]struct{}{
		"<msg-1@example.com>": {},
	})

	if !decision.Matched {
		t.Fatal("expected reply to match session")
	}
	if decision.Body != "yes" {
		t.Fatalf("unexpected decision body: %q", decision.Body)
	}
}

func TestEvaluateReplyRejectsOtherSession(t *testing.T) {
	decision := EvaluateReply("sess-123", ReplyMessage{
		Subject: "Re: [Codex][session:sess-999] reply needed",
		Text:    "no",
	}, nil)

	if decision.Matched {
		t.Fatal("expected reply not to match")
	}
	if decision.Reason != "other_session" {
		t.Fatalf("unexpected reason: %q", decision.Reason)
	}
}

func TestAuthorizedSender(t *testing.T) {
	if !AuthorizedSender("You@Example.com", []string{"you@example.com"}) {
		t.Fatal("expected sender to be authorized")
	}
	if AuthorizedSender("other@example.com", []string{"you@example.com"}) {
		t.Fatal("did not expect sender to be authorized")
	}
}

func TestIgnoreKnownOutboundMessage(t *testing.T) {
	if !IgnoreKnownOutboundMessage("<msg-1@example.com>", map[string]struct{}{
		"<msg-1@example.com>": {},
	}) {
		t.Fatal("expected own outbound message to be ignored")
	}
	if IgnoreKnownOutboundMessage("<msg-2@example.com>", map[string]struct{}{
		"<msg-1@example.com>": {},
	}) {
		t.Fatal("did not expect unknown message id to be ignored")
	}
}
