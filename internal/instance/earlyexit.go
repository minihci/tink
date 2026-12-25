package instance

import (
	"fmt"
	"io"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/secrets"
)

// Say why when the process is gone (#176, #247).
//
// An instance whose process exits at once (a volume it cannot write to, a missing setting) is "started" as far as the start call can tell, or, when it has a
// published port, fails with Incus's `Error occurred when starting proxy device ... pidfd`: the proxy is started after the process, and the process is
// already gone, so the message names a device that was never the problem. The reason is in the instance's console log.
//
// So whoever starts an instance for a person (`tink run`, a stack's apply) waits a short settle time after a start that succeeded and asks whether the
// instance is still running (StillRunning); if it is not, the error is an *Exited that carries the end of the console log. After a start that failed, Explain
// gives the same lines to print beside the error. The check is a snapshot: an instance with a restart policy (boot.autorestart) that crashes in a loop may
// be running at the moment it is asked.
//
// The console log can hold what the app printed, including a value passed in its environment. The values of the environment variables whose names look like
// secrets (secrets.SensitiveKey, the rule that masks them in a recorded command line and in an export) are redacted from the lines.

const (
	// DefaultSettle is how long to wait after a start before asking whether the instance is still running.
	DefaultSettle = 2 * time.Second
	// consoleTailLines is how many lines of the console log are given.
	consoleTailLines = 20
	// consoleReadLimit bounds what is read of the console log; a log longer than this is cut at its start, which is not what a person wants, so the limit is large.
	consoleReadLimit = 4 << 20
)

// Exited is the error of an instance that is not running straight after a start that succeeded.
type Exited struct {
	Name string
	// Lines say what was found and, when there is one, give the end of the console log (indented): what to print for a person.
	Lines []string
	// short is the one-line error.
	short string
}

func (e *Exited) Error() string { return e.short }

// Detail is Lines as one text.
func (e *Exited) Detail() string { return strings.Join(e.Lines, "\n") }

// SecretValues are the values in config of the environment variables whose names look like secrets: what is redacted from a console log.
func SecretValues(config map[string]string) *secrets.Redactor {
	r := secrets.NewRedactor()
	for k, v := range config {
		if name, ok := strings.CutPrefix(k, "environment."); ok && secrets.SensitiveKey(name) {
			r.Add(v)
		}
	}
	return r
}

// ConsoleTail is the last lines of the instance's console log, redacted, and without trailing blank lines. server must be scoped to the instance's project.
func ConsoleTail(server incus.InstanceServer, name string, redact *secrets.Redactor) ([]string, error) {
	rc, err := server.GetInstanceConsoleLog(name, &incus.InstanceConsoleLogArgs{})
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, consoleReadLimit))
	if err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	if redact != nil {
		text = redact.Redact(text)
	}
	text = strings.TrimRight(text, "\n ")
	if text == "" {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > consoleTailLines {
		lines = lines[len(lines)-consoleTailLines:]
	}
	return lines, nil
}

// Explain gives the end of the instance's console log under a line that starts with what (which says what happened). A log that cannot be read is said, not
// left out, unless the instance has none to read (a start that failed before the process existed).
func Explain(server incus.InstanceServer, name, what string, redact *secrets.Redactor) []string {
	lines, err := ConsoleTail(server, name, redact)
	switch {
	case err != nil && incusapi.IsNotFound(err):
		return []string{what + "; it has no console log to show"}
	case err != nil:
		return []string{fmt.Sprintf("%s; its console log could not be read: %v", what, err)}
	case len(lines) == 0:
		return []string{what + "; its console log is empty"}
	}
	out := []string{what + "; the last lines of its console log:"}
	for _, l := range lines {
		out = append(out, "  "+l)
	}
	return out
}

// StillRunning is asked after a start that succeeded. It waits settle, and when the instance is not running returns an *Exited with the end of its console
// log. redact, when nil, is made from the instance's own config as it is read here. server must be scoped to the instance's project.
func StillRunning(server incus.InstanceServer, name string, ephemeral bool, settle time.Duration, redact *secrets.Redactor) error {
	if settle > 0 {
		time.Sleep(settle)
	}
	inst, _, found, err := incusapi.LookupInstance(server, name)
	switch {
	case err != nil:
		return fmt.Errorf("started %s, but checking that it is still running failed: %w", name, err)
	case !found && ephemeral:
		return fmt.Errorf("%s stopped straight after it started and, being ephemeral, was deleted with its console log: run it again without --rm or ephemeral to see why", name)
	case !found:
		return fmt.Errorf("%s is gone straight after it started", name)
	case inst.Status == "Running":
		return nil
	}
	if redact == nil {
		redact = SecretValues(inst.Config)
	}
	return &Exited{
		Name:  name,
		Lines: Explain(server, name, fmt.Sprintf("%s stopped straight after it started (status %s)", name, inst.Status), redact),
		short: fmt.Sprintf("%s stopped straight after it started: the process exited", name),
	}
}
