package mail

import (
	"regexp"
	"strings"
)

var (
	sessionIDPattern = regexp.MustCompile(`(?i)(?:session-id:\s*|session:)([a-z0-9_-]+)`)
	subjectPattern   = regexp.MustCompile(`(?i)\[session:([a-z0-9_-]+)\]`)
	quoteBreakers    = []*regexp.Regexp{
		regexp.MustCompile(`^On .+wrote:$`),
		regexp.MustCompile(`^在 .+写道：$`),
		regexp.MustCompile(`^From:\s`),
		regexp.MustCompile(`^发件人：`),
	}
)

type ParsedReply struct {
	SessionID string
	Text      string
}

func ParseReply(subject, body string) ParsedReply {
	sessionID := extractSessionID(subject, body)
	return ParsedReply{
		SessionID: sessionID,
		Text:      cleanReplyBody(body),
	}
}

func extractSessionID(subject, body string) string {
	if match := subjectPattern.FindStringSubmatch(subject); len(match) == 2 {
		return strings.ToLower(match[1])
	}
	if match := sessionIDPattern.FindStringSubmatch(body); len(match) == 2 {
		return strings.ToLower(match[1])
	}
	return ""
}

func cleanReplyBody(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(body, "\n")
	cleaned := make([]string, 0, len(lines))

	for i, line := range lines {
		trimmed := strings.TrimRight(line, " \t")
		if strings.HasPrefix(strings.TrimSpace(trimmed), ">") {
			break
		}
		if isQuoteBreaker(lines, i, trimmed) {
			break
		}
		cleaned = append(cleaned, trimmed)
	}

	for len(cleaned) > 0 && strings.TrimSpace(cleaned[len(cleaned)-1]) == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	if idx := signatureIndex(cleaned); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	return strings.TrimSpace(strings.Join(cleaned, "\n"))
}

func isQuoteBreaker(lines []string, index int, line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	if strings.EqualFold(line, "wrote:") {
		return true
	}
	if strings.HasPrefix(line, "On ") || strings.HasPrefix(line, "在 ") {
		next := nextNonEmptyLine(lines, index+1)
		if strings.EqualFold(next, "wrote:") {
			return true
		}
	}
	for _, breaker := range quoteBreakers {
		if breaker.MatchString(line) {
			return true
		}
	}
	return false
}

func signatureIndex(lines []string) int {
	for i, line := range lines {
		if strings.TrimSpace(line) == "--" || strings.TrimSpace(line) == "-- " {
			return i
		}
	}
	return -1
}

func nextNonEmptyLine(lines []string, start int) string {
	for i := start; i < len(lines); i++ {
		value := strings.TrimSpace(lines[i])
		if value != "" {
			return value
		}
	}
	return ""
}
