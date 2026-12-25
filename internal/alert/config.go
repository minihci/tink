package alert

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FileName is the name of the alerts file. It sits beside the Incus client configuration, which in the helper is a volume of its own: an upgrade that
// replaces the helper's instance keeps it.
const FileName = "tink-alerts.json"

// The two formats a message is posted in.
const (
	FormatText = "text" // the message is the body, as plain text (ntfy and the like)
	FormatJSON = "json" // {"text": "..."}, which the chat services' incoming webhooks read
)

// DefaultEvery is how often the heartbeat address is pinged when the file does not say, and MinEvery is the shortest it may say.
const (
	DefaultEvery = 5 * time.Minute
	MinEvery     = time.Minute
)

// Config is the alerts file: where a message goes and which address is pinged. Both addresses may carry a token, so a Config is never printed, logged or
// put into the status document; Validate's errors name the field and never quote its value.
type Config struct {
	// Name is what a message calls the server, so that one address can serve several.
	Name      string `json:"name,omitempty"`
	Webhook   string `json:"webhook,omitempty"`
	Format    string `json:"format,omitempty"`
	Heartbeat string `json:"heartbeat,omitempty"`
	Every     string `json:"every,omitempty"`
}

// Set says whether the file names anything to send to.
func (c Config) Set() bool { return c.Webhook != "" || c.Heartbeat != "" }

// every is the heartbeat's interval.
func (c Config) every() time.Duration {
	if d, err := time.ParseDuration(c.Every); err == nil && d >= MinEvery {
		return d
	}
	return DefaultEvery
}

// Validate refuses what the daemon could not use. Its errors say which field and what it must be, never what it was.
func (c Config) Validate() error {
	if err := httpAddress("webhook", c.Webhook); err != nil {
		return err
	}
	if err := httpAddress("heartbeat", c.Heartbeat); err != nil {
		return err
	}
	switch c.Format {
	case "", FormatText, FormatJSON:
	default:
		return fmt.Errorf("the format must be %q or %q", FormatText, FormatJSON)
	}
	if strings.ContainsAny(c.Name, "\r\n") || len(c.Name) > 80 {
		return errors.New("the name must be one line of at most 80 characters")
	}
	if c.Every != "" {
		d, err := time.ParseDuration(c.Every)
		if err != nil {
			return errors.New("the heartbeat's interval must be a duration such as 5m")
		}
		if d < MinEvery {
			return fmt.Errorf("the heartbeat's interval must be at least %s", MinEvery)
		}
	}
	return nil
}

func httpAddress(field, value string) error {
	if value == "" {
		return nil
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("the %s address must be an http:// or https:// URL", field)
	}
	return nil
}

// Load reads the alerts file. A file that is not there is no alerts, which is how a helper starts; one that is there and cannot be used is an error, so that
// a typing mistake is not silence.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, errors.New("the alerts file could not be read")
	}
	return Parse(raw)
}

// Parse reads the content of an alerts file.
func Parse(raw []byte) (Config, error) {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		// the decoder's own message can quote a piece of the file, and the file holds the addresses
		return Config{}, errors.New("the alerts file is not the JSON object tink writes")
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Marshal is the content of an alerts file.
func (c Config) Marshal() ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// Save writes the alerts file, readable by its owner only, whole or not at all.
func Save(path string, c Config) error {
	raw, err := c.Marshal()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
