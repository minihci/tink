package alert

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"
)

// timeout bounds one request. The daemon's status loop waits for it, so it is short.
const timeout = 10 * time.Second

func defaultClient() *http.Client { return &http.Client{Timeout: timeout} }

// post sends body to address and get asks for it. What they return when it did not work is one of a few fixed phrases: the HTTP client's own error quotes
// the whole address, token included, and the errors under it quote the host, so none of them is passed on or wrapped.
func post(c *http.Client, address, contentType, body string) error {
	req, err := http.NewRequest(http.MethodPost, address, bytes.NewBufferString(body))
	if err != nil {
		return errors.New("the address is not one a request can be made to")
	}
	req.Header.Set("Content-Type", contentType)
	return do(c, req)
}

func get(c *http.Client, address string) error {
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return errors.New("the address is not one a request can be made to")
	}
	return do(c, req)
}

func do(c *http.Client, req *http.Request) error {
	req.Header.Set("User-Agent", "tink")
	resp, err := c.Do(req)
	if err != nil {
		return errors.New(why(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("it answered HTTP %d", resp.StatusCode)
	}
	return nil
}

// why turns a failed request into a phrase that holds nothing of the address.
func why(err error) string {
	var (
		dns      *net.DNSError
		verify   *tls.CertificateVerificationError
		unknown  x509.UnknownAuthorityError
		hostname x509.HostnameError
		invalid  x509.CertificateInvalidError
		netErr   net.Error
	)
	switch {
	case errors.As(err, &dns):
		return "its name does not resolve"
	case errors.As(err, &verify), errors.As(err, &unknown), errors.As(err, &hostname), errors.As(err, &invalid):
		return "its certificate was not accepted"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "the connection was refused"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "it did not answer in time"
	}
	return "it could not be reached"
}

// deliver posts one message to the webhook in the format the file asks for.
func deliver(c *http.Client, cfg Config, text string) error {
	if cfg.Format == FormatJSON {
		raw, err := json.Marshal(map[string]string{"text": text})
		if err != nil {
			return errors.New("the message could not be encoded")
		}
		return post(c, cfg.Webhook, "application/json", string(raw))
	}
	return post(c, cfg.Webhook, "text/plain; charset=utf-8", text)
}

// Test sends one message to the webhook and pings the heartbeat address, whichever the file at path names, so a person learns at once whether the
// addresses work from where the daemon runs. It returns what was tried, and an error that names which of the two failed and never the address.
func Test(path string) (tried []string, err error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}
	if !cfg.Set() {
		return nil, errors.New("no webhook and no heartbeat address is set")
	}
	c := defaultClient()
	var failed []error
	if cfg.Webhook != "" {
		tried = append(tried, "webhook")
		if err := deliver(c, cfg, "tink"+on(cfg.Name)+": this is a test message. Nothing is wrong."); err != nil {
			failed = append(failed, fmt.Errorf("the webhook: %v", err))
		}
	}
	if cfg.Heartbeat != "" {
		tried = append(tried, "heartbeat")
		if err := get(c, cfg.Heartbeat); err != nil {
			failed = append(failed, fmt.Errorf("the heartbeat address: %v", err))
		}
	}
	return tried, errors.Join(failed...)
}

func on(server string) string {
	if server == "" {
		return ""
	}
	return " on " + server
}
