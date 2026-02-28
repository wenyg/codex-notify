package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	stdmail "net/mail"
	"net/smtp"
	"sort"
	"strings"
	"time"

	"codex-notify/internal/config"

	"github.com/emersion/go-imap"
	imapclient "github.com/emersion/go-imap/client"
	msgmail "github.com/emersion/go-message/mail"
)

type Sender struct {
	cfg config.MailConfig
}

type Poller struct {
	cfg config.MailConfig
}

type OutboundMessage struct {
	Subject    string
	Body       string
	InReplyTo  string
	References []string
}

type SentMessage struct {
	MessageID string
}

type ReplyMessage struct {
	UID         uint32
	MessageID   string
	From        string
	Subject     string
	InReplyTo   string
	References  []string
	Text        string
	ReceivedAt  time.Time
	RawMetadata map[string]string
}

func NewSender(cfg config.MailConfig) *Sender {
	return &Sender{cfg: cfg}
}

func NewPoller(cfg config.MailConfig) *Poller {
	return &Poller{cfg: cfg}
}

func (s *Sender) Send(ctx context.Context, outbound OutboundMessage) (SentMessage, error) {
	messageID := generateMessageID(s.cfg.FromAddress)

	headers := map[string]string{
		"From":         formatAddress(s.cfg.FromName, s.cfg.FromAddress),
		"To":           s.cfg.ToAddress,
		"Subject":      outbound.Subject,
		"Message-ID":   messageID,
		"Date":         time.Now().UTC().Format(time.RFC1123Z),
		"MIME-Version": "1.0",
		"Content-Type": `text/plain; charset="UTF-8"`,
	}
	if outbound.InReplyTo != "" {
		headers["In-Reply-To"] = outbound.InReplyTo
	}
	if len(outbound.References) > 0 {
		headers["References"] = strings.Join(outbound.References, " ")
	}

	var buf bytes.Buffer
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		buf.WriteString(key)
		buf.WriteString(": ")
		buf.WriteString(headers[key])
		buf.WriteString("\r\n")
	}
	buf.WriteString("\r\n")
	buf.WriteString(outbound.Body)

	auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.SMTPHost)
	addr := fmt.Sprintf("%s:%d", s.cfg.SMTPHost, s.cfg.SMTPPort)

	done := make(chan error, 1)
	go func() {
		done <- smtp.SendMail(addr, auth, s.cfg.FromAddress, []string{s.cfg.ToAddress}, buf.Bytes())
	}()

	select {
	case <-ctx.Done():
		return SentMessage{}, ctx.Err()
	case err := <-done:
		if err != nil {
			return SentMessage{}, fmt.Errorf("send smtp message: %w", err)
		}
	}
	return SentMessage{MessageID: messageID}, nil
}

func (p *Poller) BootstrapCursor(ctx context.Context) (uint32, error) {
	client, err := p.dial(ctx)
	if err != nil {
		return 0, err
	}
	defer client.Logout()

	mbox, err := client.Select(p.cfg.Inbox, false)
	if err != nil {
		return 0, fmt.Errorf("select inbox: %w", err)
	}
	if mbox.UidNext == 0 {
		return 0, nil
	}
	return mbox.UidNext - 1, nil
}

func (p *Poller) Poll(ctx context.Context, afterUID uint32) ([]ReplyMessage, uint32, error) {
	client, err := p.dial(ctx)
	if err != nil {
		return nil, afterUID, err
	}
	defer client.Logout()

	if _, err := client.Select(p.cfg.Inbox, false); err != nil {
		return nil, afterUID, fmt.Errorf("select inbox: %w", err)
	}

	criteria := imap.NewSearchCriteria()
	if afterUID > 0 {
		criteria.Uid = new(imap.SeqSet)
		criteria.Uid.AddRange(afterUID+1, 0)
	}

	uids, err := client.UidSearch(criteria)
	if err != nil {
		return nil, afterUID, fmt.Errorf("search inbox: %w", err)
	}
	if len(uids) == 0 {
		return nil, afterUID, nil
	}

	seqset := new(imap.SeqSet)
	seqset.AddNum(uids...)
	section := &imap.BodySectionName{}
	items := []imap.FetchItem{imap.FetchEnvelope, imap.FetchUid, imap.FetchInternalDate, section.FetchItem()}

	messages := make(chan *imap.Message, len(uids))
	errCh := make(chan error, 1)
	go func() {
		errCh <- client.UidFetch(seqset, items, messages)
	}()

	replies := make([]ReplyMessage, 0, len(uids))
	maxUID := afterUID
	for message := range messages {
		reply, ok, err := parseReplyMessage(message, section)
		if err != nil {
			return nil, afterUID, err
		}
		if message.Uid > maxUID {
			maxUID = message.Uid
		}
		if ok {
			replies = append(replies, reply)
		}
	}
	if err := <-errCh; err != nil {
		return nil, afterUID, fmt.Errorf("fetch inbox: %w", err)
	}

	sort.Slice(replies, func(i, j int) bool { return replies[i].UID < replies[j].UID })
	return replies, maxUID, nil
}

func ReplyHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (p *Poller) dial(ctx context.Context) (*imapclient.Client, error) {
	dialer := &tls.Dialer{
		Config: &tls.Config{
			ServerName: p.cfg.IMAPHost,
			MinVersion: tls.VersionTLS12,
		},
	}
	address := fmt.Sprintf("%s:%d", p.cfg.IMAPHost, p.cfg.IMAPPort)
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("dial imap: %w", err)
	}

	client, err := imapclient.New(conn)
	if err != nil {
		return nil, fmt.Errorf("create imap client: %w", err)
	}
	if err := client.Login(p.cfg.Username, p.cfg.Password); err != nil {
		return nil, fmt.Errorf("login imap: %w", err)
	}
	return client, nil
}

func parseReplyMessage(message *imap.Message, section *imap.BodySectionName) (ReplyMessage, bool, error) {
	body := message.GetBody(section)
	if body == nil {
		return ReplyMessage{}, false, nil
	}

	reader, err := msgmail.CreateReader(body)
	if err != nil {
		return ReplyMessage{}, false, fmt.Errorf("parse mail body: %w", err)
	}

	from, _ := reader.Header.AddressList("From")
	messageID, _ := reader.Header.MessageID()
	subject, _ := reader.Header.Subject()
	inReplyTo, _ := reader.Header.Text("In-Reply-To")
	references, _ := reader.Header.Text("References")

	text, err := readPlainText(reader)
	if err != nil {
		return ReplyMessage{}, false, fmt.Errorf("read plain text body: %w", err)
	}
	if strings.TrimSpace(text) == "" {
		return ReplyMessage{}, false, nil
	}

	sender := ""
	if len(from) > 0 {
		sender = strings.ToLower(from[0].Address)
	}

	return ReplyMessage{
		UID:        message.Uid,
		MessageID:  messageID,
		From:       sender,
		Subject:    subject,
		InReplyTo:  strings.TrimSpace(inReplyTo),
		References: strings.Fields(references),
		Text:       text,
		ReceivedAt: message.InternalDate,
		RawMetadata: map[string]string{
			"in_reply_to": strings.TrimSpace(inReplyTo),
			"references":  references,
		},
	}, true, nil
}

func readPlainText(reader *msgmail.Reader) (string, error) {
	var fallback bytes.Buffer
	for {
		part, err := reader.NextPart()
		if err != nil {
			if err == io.EOF {
				break
			}
			return "", err
		}

		contentType, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if strings.HasPrefix(contentType, "text/plain") {
			var body bytes.Buffer
			if _, err := body.ReadFrom(part.Body); err != nil {
				return "", err
			}
			return body.String(), nil
		}
		if fallback.Len() == 0 && strings.HasPrefix(contentType, "text/") {
			_, _ = fallback.ReadFrom(part.Body)
		}
	}
	return fallback.String(), nil
}

func formatAddress(name, address string) string {
	if strings.TrimSpace(name) == "" {
		return address
	}
	return (&stdmail.Address{Name: name, Address: address}).String()
}

func generateMessageID(address string) string {
	domain := "localhost"
	parts := strings.Split(address, "@")
	if len(parts) == 2 && parts[1] != "" {
		domain = parts[1]
	}
	token := randomToken(12)
	return fmt.Sprintf("<%d.%s@%s>", time.Now().UnixNano(), token, domain)
}

func randomToken(bytesLen int) string {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
