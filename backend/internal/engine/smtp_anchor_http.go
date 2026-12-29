package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

// ValidateSMTPFrom verifies that an SMTP From value contains a valid RFC 5321/5322 email address.
func ValidateSMTPFrom(from string) error {
	_, err := extractSMTPAddress(from)
	return err
}

// extractSMTPAddress extracts a bare RFC 5321 envelope address (e.g. "no-reply@example.com")
// from either a bare address or a display-name header like "AfterGlow <no-reply@example.com>".
func extractSMTPAddress(from string) (string, error) {
	cleaned := strings.TrimSpace(sanitizeHeader(from))
	if cleaned == "" {
		return "", fmt.Errorf("smtp from address is empty")
	}
	addr, err := mail.ParseAddress(cleaned)
	if err != nil || strings.TrimSpace(addr.Address) == "" || !strings.Contains(addr.Address, "@") {
		return "", fmt.Errorf("invalid smtp from address")
	}
	return addr.Address, nil
}

// SMTPConfig holds standard SMTP credentials for production mail dispatch.
type SMTPConfig struct {
	Host           string
	Port           string
	Username       string
	Password       string
	From           string
	AllowPlaintext bool
}

func isLoopbackSMTPHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

type SMTPProvider struct {
	Cfg SMTPConfig
}

func (p *SMTPProvider) Send(ctx context.Context, msg MailMessage) (*MailSendResult, error) {
	if p.Cfg.Host == "" || p.Cfg.From == "" {
		return nil, fmt.Errorf("smtp provider not configured")
	}
	port := p.Cfg.Port
	if port == "" {
		port = "587"
	}
	addr := net.JoinHostPort(p.Cfg.Host, port)
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var (
		conn      net.Conn
		err       error
		tlsActive bool
	)
	if port == "465" {
		// Implicit TLS (SMTPS), widely required by QQ / 163 / Aliyun / Tencent mail when port 25 is blocked.
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    &tls.Config{ServerName: p.Cfg.Host, MinVersion: tls.VersionTLS12},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
		tlsActive = err == nil
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("smtp dial failed: %w", err)
	}
	// Hard overall transaction deadline + context cancellation closure so a stalled SMTP peer can never hang the worker.
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	client, err := smtp.NewClient(conn, p.Cfg.Host)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("smtp client init failed: %w", err)
	}
	defer func() { _ = client.Close() }()

	if !tlsActive {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: p.Cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return nil, fmt.Errorf("smtp starttls failed: %w", err)
			}
			tlsActive = true
		}
	}
	if !tlsActive && !isLoopbackSMTPHost(p.Cfg.Host) && !p.Cfg.AllowPlaintext {
		return nil, fmt.Errorf("smtp refusing plaintext delivery to non-loopback host %q (STARTTLS not supported or stripped)", p.Cfg.Host)
	}
	if p.Cfg.Username != "" {
		if !tlsActive {
			return nil, fmt.Errorf("smtp refusing PlainAuth over unencrypted connection (STARTTLS not supported or stripped)")
		}
		auth := smtp.PlainAuth("", p.Cfg.Username, p.Cfg.Password, p.Cfg.Host)
		if err := client.Auth(auth); err != nil {
			return nil, fmt.Errorf("smtp auth failed: %w", err)
		}
	}
	envelopeFrom, err := extractSMTPAddress(p.Cfg.From)
	if err != nil {
		return nil, fmt.Errorf("smtp invalid from address: %w", err)
	}
	if err := client.Mail(envelopeFrom); err != nil {
		return nil, fmt.Errorf("smtp MAIL FROM failed: %w", err)
	}
	if err := client.Rcpt(msg.ToEmail); err != nil {
		return nil, fmt.Errorf("smtp RCPT TO failed: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return nil, fmt.Errorf("smtp DATA failed: %w", err)
	}
	rawEmail := buildRFC5322Message(p.Cfg.From, msg)
	if _, err := w.Write(rawEmail); err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("smtp write body failed: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("smtp close data failed: %w", err)
	}
	_ = client.Quit()
	return &MailSendResult{ProviderMessageID: msg.RFCMessageID}, nil
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

func normalizeMessageID(rawID, from string) string {
	id := sanitizeHeader(rawID)
	if !strings.HasSuffix(id, "@afterglow.local>") {
		return id
	}
	if addr, err := extractSMTPAddress(from); err == nil {
		if at := strings.LastIndex(addr, "@"); at > 0 && at+1 < len(addr) {
			domain := strings.TrimSpace(addr[at+1:])
			if domain != "" && domain != "localhost" {
				return strings.TrimSuffix(id, "@afterglow.local>") + "@" + domain + ">"
			}
		}
	}
	return id
}

func randomMIMEBoundary() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("ag-mime-%d", time.Now().UnixNano())
	}
	return "ag-mime-" + hex.EncodeToString(b[:])
}

func writeFoldedBase64(buf *bytes.Buffer, raw []byte) {
	encoded := base64.StdEncoding.EncodeToString(raw)
	for i := 0; i < len(encoded); i += 76 {
		end := i + 76
		if end > len(encoded) {
			end = len(encoded)
		}
		buf.WriteString(encoded[i:end] + "\r\n")
	}
}

func buildRFC5322Message(from string, msg MailMessage) []byte {
	var buf bytes.Buffer
	buf.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	buf.WriteString("From: " + sanitizeHeader(from) + "\r\n")
	buf.WriteString("To: " + sanitizeHeader(msg.ToEmail) + "\r\n")
	buf.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", sanitizeHeader(msg.Subject)) + "\r\n")
	buf.WriteString("Message-ID: " + normalizeMessageID(msg.RFCMessageID, from) + "\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")

	if msg.AttachmentJSON == "" {
		buf.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		writeFoldedBase64(&buf, []byte(msg.BodyText))
		return buf.Bytes()
	}

	boundary := randomMIMEBoundary()
	buf.WriteString("Content-Type: multipart/mixed; boundary=\"" + boundary + "\"\r\n\r\n")
	buf.WriteString("--" + boundary + "\r\n")
	buf.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	writeFoldedBase64(&buf, []byte(msg.BodyText))

	attName := sanitizeHeader(msg.AttachmentName)
	if attName == "" {
		attName = "afterglow.agbundle.json"
	}
	buf.WriteString("--" + boundary + "\r\n")
	buf.WriteString(fmt.Sprintf("Content-Type: application/json; name=%q\r\n", attName))
	buf.WriteString("Content-Transfer-Encoding: base64\r\n")
	buf.WriteString(fmt.Sprintf("Content-Disposition: attachment; filename=%q\r\n\r\n", attName))
	writeFoldedBase64(&buf, []byte(msg.AttachmentJSON))
	buf.WriteString("--" + boundary + "--\r\n")
	return buf.Bytes()
}

// HTTPAnchorClient syncs monotonic checkpoints with independent external Anchor/Watchdog nodes (paid VPS or free edge).
type HTTPAnchorClient struct {
	Client        *http.Client
	AllowInsecure bool
}

func NewHTTPAnchorClient() *HTTPAnchorClient {
	return NewHTTPAnchorClientWithPolicy(false)
}

func NewHTTPAnchorClientWithPolicy(allowInsecure bool) *HTTPAnchorClient {
	baseDialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if isAlwaysBlockedMetadataIP(ipAddr.IP) {
					return nil, fmt.Errorf("anchor blocked metadata/link-local IP %s", ipAddr.IP.String())
				}
				if !allowInsecure && IsNonPublicIP(ipAddr.IP) {
					return nil, fmt.Errorf("anchor blocked non-public IP %s", ipAddr.IP.String())
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, err := baseDialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("anchor could not resolve host %s", host)
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	return &HTTPAnchorClient{
		AllowInsecure: allowInsecure,
		Client: &http.Client{
			Timeout:   10 * time.Second,
			Transport: tr,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *HTTPAnchorClient) PushCheckpoint(ctx context.Context, endpoint, secret string, cp AnchorCheckpoint) error {
	if err := ValidateWebhookURL(endpoint, c.AllowInsecure); err != nil {
		return fmt.Errorf("anchor endpoint rejected: %w", err)
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/checkpoint", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("anchor push returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (c *HTTPAnchorClient) FetchLatest(ctx context.Context, endpoint, secret string) (*AnchorPeerState, error) {
	if err := ValidateWebhookURL(endpoint, c.AllowInsecure); err != nil {
		return nil, fmt.Errorf("anchor endpoint rejected: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/checkpoint/latest", nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("anchor fetch returned HTTP %d", resp.StatusCode)
	}
	var st AnchorPeerState
	dec := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return nil, err
	}
	return &st, nil
}
