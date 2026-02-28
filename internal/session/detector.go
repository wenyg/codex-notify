package session

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	ansiPattern    = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	oscPattern     = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	controlPattern = regexp.MustCompile(`[\x00-\x08\x0b-\x1f\x7f]`)
	progressWords  = []string{
		"working",
		"preparing",
		"asking",
		"thinking",
		"analyzing",
		"reviewing",
		"reading",
		"searching",
		"planning",
		"drafting",
		"summarizing",
	}
	transientPhrases = []string{
		"working",
		"preparing",
		"asking",
		"thinking",
		"analyzing",
		"reviewing",
		"reading",
		"searching",
		"planning",
		"drafting",
		"summarizing",
		"doing no action",
		"no action",
		"responding",
		"generating response",
		"final answer",
		"processing request",
		"composing response",
	}
	promptPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(yes/no|y/n|proceed|continue|confirm|approval|choose|select|pick|reply|input|enter|provide|what do you want|which option|should i|do you want)\b`),
		regexp.MustCompile(`(?i)\b(awaiting|waiting for)\b.*\b(input|reply|confirmation|decision)\b`),
		regexp.MustCompile(`(?i)\bpress enter\b`),
	}
)

type Notification struct {
	Summary     string
	Excerpt     string
	Interactive bool
}

type Detector struct {
	mu               sync.Mutex
	idleThreshold    time.Duration
	excerptLines     int
	recentLines      []string
	lastMeaningfulAt time.Time
	lastFingerprint  string
	notified         bool
}

func NewDetector(idleThreshold time.Duration, excerptLines int) *Detector {
	if excerptLines <= 0 {
		excerptLines = 12
	}
	return &Detector{
		idleThreshold: idleThreshold,
		excerptLines:  excerptLines,
		recentLines:   make([]string, 0, excerptLines*2),
	}
}

func (d *Detector) ObserveOutput(chunk string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	lines := meaningfulLines(chunk)
	if len(lines) == 0 {
		return
	}

	for _, line := range lines {
		if len(d.recentLines) > 0 && d.recentLines[len(d.recentLines)-1] == line {
			continue
		}
		d.recentLines = append(d.recentLines, line)
	}

	fingerprint := strings.Join(lines, "\n")
	if fingerprint == d.lastFingerprint {
		return
	}

	d.lastFingerprint = fingerprint
	d.lastMeaningfulAt = time.Now()
	d.notified = false
}

func (d *Detector) ObserveInput() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notified = false
}

func (d *Detector) Check() (Notification, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.notified || d.lastMeaningfulAt.IsZero() || time.Since(d.lastMeaningfulAt) < d.idleThreshold {
		return Notification{}, false
	}

	notification, ok := d.latestNotification()
	if !ok {
		return Notification{}, false
	}

	d.notified = true
	return notification, true
}

func (d *Detector) excerptTail(lines []string) []string {
	return append([]string(nil), lines...)
}

func (d *Detector) latestNotification() (Notification, bool) {
	block := latestRelevantBlock(d.recentLines)
	if len(block) == 0 {
		return Notification{}, false
	}

	display := make([]string, 0, len(block))
	for _, line := range block {
		display = append(display, userFacingLine(line))
	}

	summary := display[len(display)-1]
	return Notification{
		Summary:     summary,
		Excerpt:     strings.Join(d.excerptTail(display), "\n"),
		Interactive: looksInteractive(summary),
	}, true
}

func latestRelevantBlock(lines []string) []string {
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || isTransientLine(line) {
			continue
		}
		end = i
		break
	}
	if end == -1 {
		return nil
	}

	start := end
	for start >= 0 {
		line := strings.TrimSpace(lines[start])
		if line == "" || isTransientLine(line) {
			break
		}
		start--
	}
	return append([]string(nil), lines[start+1:end+1]...)
}

func sanitizeText(chunk string) string {
	chunk = oscPattern.ReplaceAllString(chunk, "")
	chunk = ansiPattern.ReplaceAllString(chunk, "")
	chunk = strings.ReplaceAll(chunk, "\r", "\n")
	chunk = controlPattern.ReplaceAllString(chunk, "")
	return chunk
}

func looksInteractive(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	for _, pattern := range promptPatterns {
		if pattern.MatchString(line) {
			return true
		}
	}
	return strings.HasSuffix(line, "?") || strings.Contains(line, "[y/N]") || strings.Contains(line, "[Y/n]") || strings.HasSuffix(line, ":")
}

func meaningfulLines(chunk string) []string {
	cleaned := sanitizeText(chunk)
	if strings.TrimSpace(cleaned) == "" {
		return nil
	}

	rawLines := strings.Split(cleaned, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = normalizeLine(line)
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

func normalizeLine(line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}

	line = strings.Join(strings.Fields(line), " ")
	if idx := strings.Index(line, "? for shortcuts"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if strings.HasSuffix(line, "context left") {
		return ""
	}
	if line == "?" || line == "›" {
		return ""
	}
	return line
}

func isTransientLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return true
	}

	lower := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "•")))
	lower = strings.TrimSpace(strings.TrimPrefix(lower, "›"))
	if lower == "" {
		return true
	}

	switch {
	case strings.HasPrefix(line, "› ") && !looksInteractive(userFacingLine(line)):
		return true
	case strings.Contains(lower, "esc to interrupt"):
		return true
	case strings.HasPrefix(lower, "use /skills"),
		strings.HasPrefix(lower, "openai codex"),
		strings.HasPrefix(lower, "update available!"),
		strings.HasPrefix(lower, "run npm install -g @openai/codex"),
		strings.HasPrefix(lower, "see full release notes:"),
		strings.HasPrefix(lower, "tip:"),
		strings.HasPrefix(lower, "model:"),
		strings.HasPrefix(lower, "directory:"):
		return true
	}

	if looksLikeTransientFragment(lower) {
		return true
	}

	token := firstWord(lower)
	for _, word := range progressWords {
		if token == word {
			return true
		}
		if len(token) >= 3 && strings.HasPrefix(word, token) {
			return true
		}
	}
	return false
}

func firstWord(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	return strings.Trim(fields[0], ".,:;!?()[]{}\"'")
}

func userFacingLine(line string) string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "• ")
	line = strings.TrimPrefix(line, "› ")
	line = strings.TrimSpace(line)
	line = stripTrailingTransientSuffix(line)
	return strings.TrimSpace(line)
}

func stripTrailingTransientSuffix(line string) string {
	lower := strings.ToLower(line)
	for _, phrase := range transientPhrases {
		idx := strings.LastIndex(lower, phrase)
		if idx <= 0 {
			continue
		}
		prefix := strings.TrimSpace(line[:idx])
		if prefix != "" && endsWithSentenceBoundary(prefix) {
			return prefix
		}
	}

	runes := []rune(line)
	for i := len(runes) - 1; i >= 0; i-- {
		if !isSentenceBoundary(runes[i]) {
			continue
		}
		suffix := strings.TrimSpace(string(runes[i+1:]))
		if suffix != "" && len([]rune(suffix)) <= 32 && isMostlyASCII(suffix) && !looksLikeResponseSuffix(suffix) {
			return strings.TrimSpace(string(runes[:i+1]))
		}
	}
	return line
}

func looksLikeTransientFragment(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return true
	}
	if len([]rune(line)) < 3 || len([]rune(line)) > 24 || !isMostlyASCII(line) {
		return false
	}
	for _, phrase := range transientPhrases {
		if strings.Contains(phrase, line) || strings.Contains(line, phrase) {
			return true
		}
	}
	return false
}

func isMostlyASCII(value string) bool {
	letters := 0
	ascii := 0
	for _, r := range value {
		if r <= 127 {
			ascii++
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				letters++
			}
		}
	}
	return ascii > 0 && letters > 0 && ascii >= len([]rune(value))*3/4
}

func endsWithSentenceBoundary(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	runes := []rune(value)
	return isSentenceBoundary(runes[len(runes)-1])
}

func isSentenceBoundary(r rune) bool {
	switch r {
	case '.', '!', '?', ';', ':', '。', '！', '？', '；', '：':
		return true
	default:
		return false
	}
}

func looksLikeResponseSuffix(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.Contains(value, "yes/no") ||
		strings.Contains(value, "y/n") ||
		strings.Contains(value, "[y/n]") ||
		strings.Contains(value, "[y/n") ||
		strings.Contains(value, "(y/n)") ||
		strings.Contains(value, "(yes/no)") ||
		strings.Contains(value, "（yes/no）")
}
