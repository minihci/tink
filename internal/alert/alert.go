// Package alert is how the daemon tells somebody. It sends one message to a webhook when something it keeps goes wrong (a copy that fails, a declared
// object it cannot put back) and one when that is right again, and it pings a heartbeat address while it runs, so that a daemon that has stopped is
// noticed by its silence (#135).
//
// What is wrong is read from the states the status document carries, and nothing else: a problem is a state that is failing or blocked, or a volume with a
// copy policy that is not copied (observe.Record.Problem, which the helper's health uses too). A drifted object is the daemon waiting, and is not a
// message. A message is the name the alerts file gives the server, each problem's address, its state and the reason the status document gives. It never
// holds a value of a setting or the content of anything.
//
// The two addresses usually carry a token. They live in one file that only the daemon reads (Config), are never logged, never put into the status
// document and never part of an error: a request that fails is reported by one of a few fixed phrases (send.go).
//
// The package imports only observe, so the daemon and the command line can both use it.
package alert

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/minihci/tink/internal/observe"
)

// Problems are the states that somebody should hear about (observe.Record.Problem), in the order given. Two looks' problems are the same one when their
// names are (Record.Name): a reason or a state that changes is not a new problem. The one change of reason that is said is the daemon's last word
// (Notifier.Final).
func Problems(states []observe.Record) []observe.Record {
	var out []observe.Record
	for _, s := range states {
		if s.Problem() {
			out = append(out, s)
		}
	}
	return out
}

// Message is the text sent for one look: what is newly wrong and what the daemon has given up on, each with its state and reason, and what is right
// again.
func Message(server string, began, givenUp, recovered []observe.Record) string {
	var head []string
	if n := len(began); n > 0 {
		head = append(head, fmt.Sprintf("%d new %s", n, plural(n, "problem")))
	}
	if n := len(givenUp); n > 0 {
		head = append(head, fmt.Sprintf("%d given up", n))
	}
	if n := len(recovered); n > 0 {
		head = append(head, fmt.Sprintf("%d recovered", n))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "tink%s: %s", on(server), strings.Join(head, ", "))
	for _, p := range append(append([]observe.Record(nil), began...), givenUp...) {
		fmt.Fprintf(&b, "\n%s: %s", p.State, p.Name())
		if p.Reason != "" {
			fmt.Fprintf(&b, ": %s", p.Reason)
		}
	}
	for _, p := range recovered {
		fmt.Fprintf(&b, "\nrecovered: %s", p.Name())
	}
	return b.String()
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// Status is what the status document says about alerts: whether each address is set, how many messages wait to be delivered, and a fixed phrase when
// something about alerts is itself wrong. It holds no address.
type Status struct {
	Webhook     bool   `json:"webhook,omitempty"`
	Heartbeat   bool   `json:"heartbeat,omitempty"`
	Undelivered int    `json:"undelivered,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// The fixed phrases of Status.Reason.
const (
	ReasonUndelivered = "an alert could not be delivered"
	ReasonNoHeartbeat = "the heartbeat address does not answer"
	ReasonBadFile     = "the alerts file cannot be used"
)

// retryEvery is how long an address that failed is left alone before it is tried again, and maxPending is how many undelivered messages are kept (the
// oldest goes first; each is a few lines).
const (
	retryEvery = time.Minute
	maxPending = 20
)

// A Notifier turns the states of successive looks into messages. The daemon calls Observe each time it has published its status document, which is why
// the heartbeat means "the daemon runs and could write its status".
//
// It keeps in memory what it has said is wrong, so a standing problem is one message, and the messages it could not deliver, which it tries again about
// once a minute. Seed gives it what stood before the daemon restarted, so a restart announces nothing again. Messages that were waiting when the daemon
// stopped are lost with it.
type Notifier struct {
	// Path is the alerts file, read at every look so that changing it needs no restart.
	Path string
	// Logf writes a line to the daemon's log. Nothing given to it holds an address.
	Logf func(format string, args ...any)
	// Client makes the requests; nil is a client with a short timeout.
	Client *http.Client
	// Final says that a problem's reason is the daemon's last word on it: it has stopped trying, and nothing more will be said until the problem is
	// gone. A problem that stands and whose reason becomes final is said once more ("given up"), because the message a person got first said the
	// daemon tries again. No other change of reason is a message. Nil means no reason is final.
	Final func(observe.Record) bool

	mu       sync.Mutex
	standing map[string]observe.Record // what has been said (or was seeded) and has not recovered
	pending  []string                  // messages not delivered yet, oldest first
	tried    time.Time                 // when the webhook last failed
	failing  bool                      // the webhook's failure has been logged
	pinged   time.Time                 // when the heartbeat address was last asked
	silent   bool                      // the heartbeat's failure has been logged
	badFile  string                    // the file's error, as last logged
	status   *Status
}

func (n *Notifier) logf(format string, args ...any) {
	if n.Logf != nil {
		n.Logf(format, args...)
	}
}

func (n *Notifier) client() *http.Client {
	if n.Client != nil {
		return n.Client
	}
	return defaultClient()
}

// Seed records the problems a stored status document held as already said. It is called before the first Observe.
func (n *Notifier) Seed(states []observe.Record) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.standing = map[string]observe.Record{}
	for _, p := range Problems(states) {
		n.standing[p.Name()] = p
	}
}

// Status is what the last look left to say about alerts, or nil when no address is set and nothing is wrong with the file.
func (n *Notifier) Status() *Status {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.status == nil {
		return nil
	}
	s := *n.status
	return &s
}

// Observe is one look: states are the status document's, passed says whether a pass over a kind of thing has ended since the daemon started (before
// that, a problem that is not listed has not been looked at, and is not said to have recovered), and now is the time.
func (n *Notifier) Observe(states []observe.Record, passed func(what string) bool, now time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()

	cfg, err := Load(n.Path)
	if err != nil {
		if n.badFile != err.Error() {
			n.badFile = err.Error()
			n.logf("alerts: %v; no message is sent and nothing is pinged until it is fixed (tink helper alerts set)", err)
		}
	} else if n.badFile != "" {
		n.badFile = ""
		n.logf("alerts: the alerts file can be used again")
	}

	began, givenUp, recovered := n.diff(states, passed)
	switch {
	case cfg.Webhook == "":
		// nowhere to send: what happened is still remembered as said, so that an address set later is not sent old news
		n.pending, n.failing = nil, false
	case len(began)+len(givenUp)+len(recovered) > 0:
		n.pending = append(n.pending, Message(cfg.Name, began, givenUp, recovered))
		if len(n.pending) > maxPending {
			n.pending = n.pending[len(n.pending)-maxPending:]
		}
	}
	if cfg.Webhook != "" && len(n.pending) > 0 && (!n.failing || now.Sub(n.tried) >= retryEvery) {
		n.send(cfg, now)
	}
	if cfg.Heartbeat != "" && (n.pinged.IsZero() || now.Sub(n.pinged) >= n.pingWait(cfg)) {
		n.ping(cfg, now)
	}
	if cfg.Heartbeat == "" {
		n.silent = false
	}

	n.status = nil
	if cfg.Set() || err != nil {
		st := Status{Webhook: cfg.Webhook != "", Heartbeat: cfg.Heartbeat != "", Undelivered: len(n.pending)}
		switch {
		case err != nil:
			st.Reason = ReasonBadFile
		case st.Undelivered > 0:
			st.Reason = ReasonUndelivered
		case n.silent:
			st.Reason = ReasonNoHeartbeat
		}
		n.status = &st
	}
}

// diff compares this look's problems with what stands, and brings what stands up to date. givenUp are the problems that stood, still stand, and whose
// reason has become final since the last look.
func (n *Notifier) diff(states []observe.Record, passed func(string) bool) (began, givenUp, recovered []observe.Record) {
	if n.standing == nil {
		n.standing = map[string]observe.Record{}
	}
	now := map[string]bool{}
	for _, p := range Problems(states) {
		name := p.Name()
		now[name] = true
		if before, known := n.standing[name]; !known {
			began = append(began, p)
		} else if n.Final != nil && n.Final(p) && !n.Final(before) {
			givenUp = append(givenUp, p)
		}
		n.standing[name] = p
	}
	for name, p := range n.standing {
		if !now[name] && (passed == nil || passed(p.What)) {
			recovered = append(recovered, p)
			delete(n.standing, name)
		}
	}
	sort.Slice(recovered, func(i, j int) bool { return recovered[i].Name() < recovered[j].Name() })
	return began, givenUp, recovered
}

// send delivers the waiting messages, oldest first, and stops at the first that fails. The log gets one line when delivery starts failing and one when
// it works again.
func (n *Notifier) send(cfg Config, now time.Time) {
	c := n.client()
	for len(n.pending) > 0 {
		if err := deliver(c, cfg, n.pending[0]); err != nil {
			n.tried = now
			if !n.failing {
				n.failing = true
				n.logf("alerts: a message could not be delivered to the webhook (%v); it is kept and tried again every minute", err)
			}
			return
		}
		n.pending = n.pending[1:]
		n.logf("alerts: a message was sent to the webhook")
	}
	if n.failing {
		n.failing = false
		n.logf("alerts: messages are delivered again")
	}
}

// pingWait is how long to wait before the next ping: the file's interval, or the retry wait after one that failed.
func (n *Notifier) pingWait(cfg Config) time.Duration {
	if n.silent {
		return retryEvery
	}
	return cfg.every()
}

func (n *Notifier) ping(cfg Config, now time.Time) {
	n.pinged = now
	if err := get(n.client(), cfg.Heartbeat); err != nil {
		if !n.silent {
			n.silent = true
			n.logf("alerts: the heartbeat address could not be pinged (%v); it is tried again every minute", err)
		}
		return
	}
	if n.silent {
		n.silent = false
		n.logf("alerts: the heartbeat address answers again")
	}
}
