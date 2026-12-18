package common

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// SendEmailContext sends one email like SendEmail but bounds the whole SMTP
// exchange with ctx: connection dialing and every command use the context's
// deadline. The plain SendEmail has no deadline, so an unresponsive SMTP server
// can block a background worker indefinitely.
func SendEmailContext(ctx context.Context, subject string, receiver string, content string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	OptionMapRWMutex.RLock()
	provider := OptionMap["EmailProvider"]
	resendKey := OptionMap["ResendApiKey"]
	resendFrom := OptionMap["ResendFrom"]
	OptionMapRWMutex.RUnlock()
	// One selector controls delivery. Never fall back to a second provider:
	// a failed response does not prove that the first provider did not send.
	switch provider {
	case "resend":
		return sendResendEmail(resendKey, resendFrom, subject, receiver, content)
	case "", "smtp": // Preserve existing installations without a selector.
	default:
		return NewMessage("Email sending method must be SMTP or Resend")
	}
	if SMTPFrom == "" { // for compatibility
		SMTPFrom = SMTPAccount
	}
	id, err2 := generateMessageID()
	if err2 != nil {
		return err2
	}
	if SMTPServer == "" && SMTPAccount == "" {
		return NewMessage("SMTP server is not configured")
	}
	encodedSubject := fmt.Sprintf("=?UTF-8?B?%s?=", base64.StdEncoding.EncodeToString([]byte(subject)))
	mail := []byte(fmt.Sprintf("To: %s\r\n"+
		"From: %s <%s>\r\n"+
		"Subject: %s\r\n"+
		"Date: %s\r\n"+
		"Message-ID: %s\r\n"+ // 添加 Message-ID 头
		"Content-Type: text/html; charset=UTF-8\r\n\r\n%s\r\n",
		receiver, SystemName, SMTPFrom, encodedSubject, time.Now().Format(time.RFC1123Z), id, content))
	auth := getSMTPAuth()
	addr := fmt.Sprintf("%s:%d", SMTPServer, SMTPPort)
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(30 * time.Second)
	}
	client, conn, err := newSMTPClientContext(ctx, addr, deadline)
	if err != nil {
		return err
	}
	defer client.Close()
	defer func() {
		if conn != nil {
			_ = conn.Close()
		}
	}()
	if shouldAuthenticateSMTP() {
		if err = client.Auth(auth); err != nil {
			return err
		}
	}
	if err = client.Mail(SMTPFrom); err != nil {
		return err
	}
	for _, address := range strings.Split(receiver, ";") {
		if err = client.Rcpt(address); err != nil {
			return err
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	_, err = w.Write(mail)
	if err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	if err = client.Quit(); err != nil {
		return err
	}
	return nil
}

// newSMTPClientContext is the context-bounded counterpart of newSMTPClient.
// It dials with ctx, applies the deadline to the socket so a stalled SMTP
// server cannot hold the connection forever, and performs the STARTTLS
// upgrade when configured.
func newSMTPClientContext(ctx context.Context, addr string, deadline time.Time) (*smtp.Client, net.Conn, error) {
	useTLS := SMTPSSLEnabled || (SMTPPort == 465 && !SMTPStartTLSEnabled)
	if useTLS {
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, nil, err
		}
		if err := raw.SetDeadline(deadline); err != nil {
			_ = raw.Close()
			return nil, nil, err
		}
		conn := tls.Client(raw, smtpTLSConfig())
		if err := conn.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, nil, err
		}
		client, err := smtp.NewClient(conn, SMTPServer)
		if err != nil {
			_ = raw.Close()
			return nil, nil, err
		}
		return client, raw, nil
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	client, err := smtp.NewClient(conn, SMTPServer)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if SMTPStartTLSEnabled {
		startTLSSupported, _ := client.Extension("STARTTLS")
		if !startTLSSupported {
			_ = client.Close()
			_ = conn.Close()
			return nil, nil, fmt.Errorf("SMTP server does not support STARTTLS")
		}
		if err := client.StartTLS(smtpTLSConfig()); err != nil {
			_ = client.Close()
			_ = conn.Close()
			return nil, nil, err
		}
	}
	return client, conn, nil
}
