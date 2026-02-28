package mail

import "strings"

type RouteDecision struct {
	Matched         bool
	Body            string
	Reason          string
	ParsedSessionID string
}

func IgnoreKnownOutboundMessage(messageID string, knownMessageIDs map[string]struct{}) bool {
	if strings.TrimSpace(messageID) == "" {
		return false
	}
	_, ok := knownMessageIDs[strings.TrimSpace(messageID)]
	return ok
}

func EvaluateReply(sessionID string, reply ReplyMessage, knownMessageIDs map[string]struct{}) RouteDecision {
	parsed := ParseReply(reply.Subject, reply.Text)
	if parsed.SessionID != "" && parsed.SessionID != sessionID {
		return RouteDecision{
			Matched:         false,
			Body:            parsed.Text,
			Reason:          "other_session",
			ParsedSessionID: parsed.SessionID,
		}
	}

	matched := false
	if reply.InReplyTo != "" {
		if _, ok := knownMessageIDs[reply.InReplyTo]; ok {
			matched = true
		}
	}
	if !matched {
		for _, reference := range reply.References {
			if _, ok := knownMessageIDs[reference]; ok {
				matched = true
				break
			}
		}
	}
	if !matched && parsed.SessionID == sessionID {
		matched = true
	}
	if !matched {
		return RouteDecision{
			Matched:         false,
			Body:            parsed.Text,
			Reason:          "no_thread_match",
			ParsedSessionID: parsed.SessionID,
		}
	}
	if strings.TrimSpace(parsed.Text) == "" {
		return RouteDecision{
			Matched:         true,
			Body:            "",
			Reason:          "empty_body",
			ParsedSessionID: parsed.SessionID,
		}
	}
	return RouteDecision{
		Matched:         true,
		Body:            parsed.Text,
		Reason:          "matched",
		ParsedSessionID: parsed.SessionID,
	}
}

func AuthorizedSender(sender string, allowed []string) bool {
	sender = strings.ToLower(strings.TrimSpace(sender))
	for _, entry := range allowed {
		if sender == strings.ToLower(strings.TrimSpace(entry)) {
			return true
		}
	}
	return false
}
