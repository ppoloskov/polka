// Package mailer sends e-mails with a single file attachment over SMTP —
// used to deliver books to e-readers (send-to-Kindle and friends).
package mailer

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

const (
	dialTimeout = 10 * time.Second
	connTimeout = 30 * time.Second
)

// Config describes the sending SMTP account.
type Config struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string // envelope/From address; falls back to User
	Security string // "tls" (implicit), "starttls", or "none"
}

func (c Config) from() string {
	if c.From != "" {
		return c.From
	}
	return c.User
}

func (c Config) Valid() bool {
	return c.Host != "" && c.Port > 0 && c.Port <= 65535 && c.from() != ""
}

func parseBareAddress(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" || strings.ContainsAny(addr, "\r\n") {
		return "", fmt.Errorf("invalid email address")
	}
	parsed, err := mail.ParseAddress(addr)
	if err != nil || parsed.Address == "" || strings.ContainsAny(parsed.Address, "\r\n") {
		return "", fmt.Errorf("invalid email address")
	}
	return parsed.Address, nil
}

// Send delivers a message with one attachment to addr.
func (c Config) Send(to, subject, body, attachName string, attach []byte) error {
	if !c.Valid() {
		return fmt.Errorf("smtp is not configured")
	}
	fromAddr, err := parseBareAddress(c.from())
	if err != nil {
		return fmt.Errorf("invalid from address: %w", err)
	}
	toAddr, err := parseBareAddress(to)
	if err != nil {
		return fmt.Errorf("invalid recipient address: %w", err)
	}
	msg := c.build(fromAddr, toAddr, subject, body, attachName, attach)
	return c.deliver(fromAddr, toAddr, msg)
}

func (c Config) Verify() error {
	if !c.Valid() {
		return fmt.Errorf("smtp is not configured")
	}
	client, err := c.dial()
	if err != nil {
		return err
	}
	defer client.Close()
	if err := c.auth(client); err != nil {
		return err
	}
	return client.Quit()
}

func (c Config) deliver(from, to string, msg []byte) error {
	client, err := c.dial()
	if err != nil {
		return err
	}
	defer client.Close()
	if err := c.auth(client); err != nil {
		return err
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("MAIL FROM: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("RCPT TO: %w", err)
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(msg); err != nil {
		wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func (c Config) dial() (*smtp.Client, error) {
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	dialer := &net.Dialer{Timeout: dialTimeout}
	var conn net.Conn
	var err error
	if c.Security == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12})
		if err != nil {
			return nil, fmt.Errorf("tls dial: %w", err)
		}
	} else {
		conn, err = dialer.Dial("tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("dial: %w", err)
		}
	}
	_ = conn.SetDeadline(time.Now().Add(connTimeout))
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if c.Security == "starttls" {
		if err := client.StartTLS(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}); err != nil {
			client.Close()
			return nil, fmt.Errorf("starttls: %w", err)
		}
	}
	return client, nil
}

func (c Config) auth(client *smtp.Client) error {
	if c.User == "" {
		return nil
	}
	if err := client.Auth(smtp.PlainAuth("", c.User, c.Password, c.Host)); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	return nil
}

func (c Config) build(from, to, subject, body, attachName string, attach []byte) []byte {
	boundary := "polka-" + fmt.Sprint(time.Now().UnixNano())
	cleanName := strings.NewReplacer("\r", "", "\n", "", `"`, "_").Replace(attachName)
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	b.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", boundary)

	fmt.Fprintf(&b, "--%s\r\n", boundary)
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n")
	b.WriteString(body + "\r\n\r\n")

	fmt.Fprintf(&b, "--%s\r\n", boundary)
	fmt.Fprintf(&b, "Content-Type: application/octet-stream; name=%q\r\n", cleanName)
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	fmt.Fprintf(&b, "Content-Disposition: attachment; filename=%q\r\n\r\n", cleanName)
	enc64 := base64.StdEncoding.EncodeToString(attach)
	for i := 0; i < len(enc64); i += 76 {
		b.WriteString(enc64[i:min(i+76, len(enc64))] + "\r\n")
	}
	fmt.Fprintf(&b, "\r\n--%s--\r\n", boundary)
	return []byte(b.String())
}
