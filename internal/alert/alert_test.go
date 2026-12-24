package alert

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minihci/tink/internal/observe"
)

func rec(what, resource, target, state, reason string) observe.Record {
	return observe.Record{What: what, Resource: resource, Target: target, State: state, Reason: reason}
}

var (
	copyFailing = rec("backup", "default/data", "offsite", observe.Failing, "the copy has failed since its last success")
	webBlocked  = rec("declared", "instance/default/web", "", observe.Blocked, "a key needs a restart")
	webDrifted  = rec("declared", "instance/default/web", "", observe.Drifted, "it differs; the daemon waits")
	volSkipped  = rec("backup", "default/other", "", observe.Skipped, "the pool could not be listed")
)

// A problem is a state that is failing or blocked, or a volume that is not copied. Drifted is the daemon waiting: not a message.
func TestProblemsAreFailingAndBlockedStates(t *testing.T) {
	got := Problems([]observe.Record{copyFailing, webBlocked, webDrifted, volSkipped, rec("declared", "", "", observe.Converged, "")})
	if len(got) != 3 || got[0].Name() != "backup/default/data -> offsite" || got[1].Name() != "declared/instance/default/web" || got[2].Name() != "backup/default/other" {
		t.Errorf("problems = %+v", got)
	}
}

// receiver is a webhook and a heartbeat address that records what it was sent.
type receiver struct {
	mu     sync.Mutex
	bodies []string
	types  []string
	pings  int
	fail   bool
	srv    *httptest.Server
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.fail {
			http.Error(w, "no", http.StatusBadGateway)
			return
		}
		if strings.HasPrefix(req.URL.Path, "/ping") {
			r.pings++
			return
		}
		b, _ := io.ReadAll(req.Body)
		r.bodies = append(r.bodies, string(b))
		r.types = append(r.types, req.Header.Get("Content-Type"))
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.bodies...)
}

func (r *receiver) pinged() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pings
}

// notifier is a Notifier whose config file names r, with a clock the test moves and a log the test reads.
func notifier(t *testing.T, r *receiver, cfg Config) (*Notifier, *time.Time, *[]string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "alerts.json")
	if cfg.Webhook == "token-in-path" {
		cfg.Webhook = r.srv.URL + "/hook/s3cr3t-token"
	}
	if cfg.Heartbeat == "token-in-path" {
		cfg.Heartbeat = r.srv.URL + "/ping/s3cr3t-token"
	}
	cfg.Name = "lab"
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	var log []string
	n := &Notifier{Path: path, Logf: func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }}
	return n, &now, &log
}

func all(string) bool { return true }

func TestAMessageWhenAProblemAppearsAndWhenItRecovers(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path"})

	n.Observe(nil, all, *now) // a healthy first look: nothing to say
	if len(r.got()) != 0 {
		t.Fatalf("a message with nothing wrong: %q", r.got())
	}
	n.Observe([]observe.Record{copyFailing, webDrifted}, all, *now)
	got := r.got()
	if len(got) != 1 {
		t.Fatalf("messages = %q", got)
	}
	for _, want := range []string{"lab", "backup/default/data -> offsite", "failing", "the copy has failed since its last success"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the message lacks %q:\n%s", want, got[0])
		}
	}
	if strings.Contains(got[0], "instance/default/web") {
		t.Errorf("a drifted object is not a problem:\n%s", got[0])
	}

	// still failing: nothing new to say, however often it is looked at
	for i := 0; i < 5; i++ {
		*now = now.Add(10 * time.Second)
		n.Observe([]observe.Record{copyFailing}, all, *now)
	}
	if len(r.got()) != 1 {
		t.Fatalf("a standing problem was announced again: %q", r.got())
	}

	n.Observe(nil, all, *now)
	got = r.got()
	if len(got) != 2 || !strings.Contains(got[1], "recovered") || !strings.Contains(got[1], "backup/default/data -> offsite") {
		t.Fatalf("messages = %q", got)
	}
}

// Several things that go wrong in one look are one message.
func TestOneMessageForOneLook(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path"})
	n.Observe([]observe.Record{copyFailing, webBlocked}, all, *now)
	if got := r.got(); len(got) != 1 || !strings.Contains(got[0], "offsite") || !strings.Contains(got[0], "instance/default/web") {
		t.Errorf("messages = %q", got)
	}
}

// What stood before the daemon restarted is not new, and its recovery after the restart is still said.
func TestARestartDoesNotAnnounceWhatStoodBefore(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path"})
	n.Seed([]observe.Record{copyFailing})
	n.Observe([]observe.Record{copyFailing}, all, *now)
	if len(r.got()) != 0 {
		t.Fatalf("announced again after a restart: %q", r.got())
	}
	n.Observe(nil, all, *now)
	if got := r.got(); len(got) != 1 || !strings.Contains(got[0], "recovered") {
		t.Errorf("messages = %q", got)
	}
}

// Before a pass over a kind of thing has ended, its absence is "not looked yet": no recovery is said.
func TestNothingRecoversBeforeItsKindWasLookedAt(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path"})
	n.Seed([]observe.Record{copyFailing, webBlocked})
	onlyBackup := func(what string) bool { return what == "backup" }
	n.Observe([]observe.Record{copyFailing}, onlyBackup, *now)
	if len(r.got()) != 0 {
		t.Fatalf("a recovery of something nobody has looked at: %q", r.got())
	}
	n.Observe([]observe.Record{copyFailing}, all, *now)
	if got := r.got(); len(got) != 1 || !strings.Contains(got[0], "instance/default/web") || !strings.Contains(got[0], "recovered") {
		t.Errorf("messages = %q", got)
	}
}

func TestTheJSONFormatIsATextField(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path", Format: FormatJSON})
	n.Observe([]observe.Record{copyFailing}, all, *now)
	got := r.got()
	if len(got) != 1 || !strings.HasPrefix(got[0], `{"text":"`) || r.types[0] != "application/json" {
		t.Errorf("body %q, type %q", got, r.types)
	}
	n2, now2, _ := notifier(t, r, Config{Webhook: "token-in-path"})
	n2.Observe([]observe.Record{copyFailing}, all, *now2)
	if !strings.HasPrefix(r.types[1], "text/plain") {
		t.Errorf("the default is plain text, got %q", r.types[1])
	}
}

// A message that cannot be delivered is kept and sent when the address answers again; the log says so once each way, and never holds the address.
func TestAnUndeliveredMessageIsSentLaterAndTheAddressIsNeverLogged(t *testing.T) {
	r := newReceiver(t)
	n, now, log := notifier(t, r, Config{Webhook: "token-in-path"})
	r.fail = true
	n.Observe([]observe.Record{copyFailing}, all, *now)
	for i := 0; i < 3; i++ {
		*now = now.Add(2 * time.Minute)
		n.Observe([]observe.Record{copyFailing}, all, *now)
	}
	if len(r.got()) != 0 {
		t.Fatal("delivered to an address that refuses")
	}
	st := n.Status()
	if st == nil || !st.Webhook || st.Undelivered != 1 {
		t.Errorf("status = %+v", st)
	}
	failures := 0
	for _, l := range *log {
		if strings.Contains(l, "could not be delivered") {
			failures++
		}
	}
	if failures != 1 {
		t.Errorf("the failure is logged once, got %d: %q", failures, *log)
	}

	r.fail = false
	*now = now.Add(2 * time.Minute)
	n.Observe([]observe.Record{copyFailing}, all, *now)
	if got := r.got(); len(got) != 1 || !strings.Contains(got[0], "offsite") {
		t.Errorf("messages = %q", got)
	}
	if st := n.Status(); st.Undelivered != 0 {
		t.Errorf("status = %+v", st)
	}
	joined := strings.Join(*log, "\n")
	if strings.Contains(joined, "s3cr3t-token") || strings.Contains(joined, r.srv.URL) {
		t.Errorf("the log holds the address:\n%s", joined)
	}
	if !strings.Contains(joined, "delivered again") {
		t.Errorf("the recovery of the delivery is logged:\n%s", joined)
	}
}

// An address that cannot be reached at all gives an error from the HTTP client that quotes the URL. It must not reach the log.
func TestAnUnreachableAddressIsNotLogged(t *testing.T) {
	r := newReceiver(t)
	n, now, log := notifier(t, r, Config{Webhook: "token-in-path", Heartbeat: "token-in-path"})
	r.srv.Close()
	n.Observe([]observe.Record{copyFailing}, all, *now)
	joined := strings.Join(*log, "\n")
	if len(*log) == 0 || strings.Contains(joined, "s3cr3t-token") || strings.Contains(joined, "127.0.0.1") {
		t.Errorf("log:\n%s", joined)
	}
}

func TestTheHeartbeatIsPingedAtMostOncePerInterval(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Heartbeat: "token-in-path", Every: "5m"})
	for i := 0; i < 61; i++ { // ten minutes of looks, ten seconds apart
		n.Observe(nil, all, *now)
		*now = now.Add(10 * time.Second)
	}
	if got := r.pinged(); got != 3 { // at 0, 5 and 10 minutes
		t.Errorf("pings = %d, want 3", got)
	}
	if st := n.Status(); st == nil || !st.Heartbeat || st.Webhook {
		t.Errorf("status = %+v", st)
	}
}

// With no file there is nothing to send to: nothing is sent, nothing is logged, and the status says nothing is set.
func TestNoFileIsNoAlerts(t *testing.T) {
	var log []string
	n := &Notifier{Path: filepath.Join(t.TempDir(), "none.json"), Logf: func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }}
	n.Observe([]observe.Record{copyFailing}, all, time.Now())
	if st := n.Status(); st != nil || len(log) != 0 {
		t.Errorf("status %+v, log %q", st, log)
	}
}

// A file that cannot be used is said once in the log and in the status, with nothing of what the file holds.
func TestAFileThatCannotBeUsedIsSaidOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	if err := os.WriteFile(path, []byte(`{"webhook":"https://example.org/hook/s3cr3t-token","format":"xml"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var log []string
	n := &Notifier{Path: path, Logf: func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }}
	for i := 0; i < 3; i++ {
		n.Observe([]observe.Record{copyFailing}, all, time.Now())
	}
	if st := n.Status(); st == nil || st.Reason != ReasonBadFile {
		t.Errorf("status = %+v", st)
	}
	if len(log) != 1 || strings.Contains(log[0], "example.org") || strings.Contains(log[0], "s3cr3t") {
		t.Errorf("log = %q", log)
	}
}

// The file is read at every look, so a change needs no restart; and a problem that began before an address was set is not sent to it later.
func TestTheFileIsReadAtEveryLook(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{})
	n.Observe([]observe.Record{copyFailing}, all, *now)
	if err := Save(n.Path, Config{Name: "lab", Webhook: r.srv.URL + "/hook"}); err != nil {
		t.Fatal(err)
	}
	n.Observe([]observe.Record{copyFailing}, all, *now)
	if len(r.got()) != 0 {
		t.Fatalf("an old problem was sent to a new address: %q", r.got())
	}
	n.Observe([]observe.Record{copyFailing, webBlocked}, all, *now)
	if got := r.got(); len(got) != 1 || !strings.Contains(got[0], "instance/default/web") || strings.Contains(got[0], "offsite") {
		t.Errorf("messages = %q", got)
	}
}

func TestConfigIsValidated(t *testing.T) {
	for _, bad := range []Config{
		{Webhook: "ftp://example.org/x"},
		{Webhook: "not a url"},
		{Heartbeat: "example.org/ping"},
		{Webhook: "https://example.org/x", Format: "xml"},
		{Heartbeat: "https://example.org/p", Every: "soon"},
		{Heartbeat: "https://example.org/p", Every: "10s"},
		{Webhook: "https://example.org/x", Name: "two\nlines"},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v was accepted", bad)
		} else if strings.Contains(err.Error(), "example.org") {
			t.Errorf("the error quotes the address: %v", err)
		}
	}
	if err := (Config{Webhook: "https://example.org/x", Heartbeat: "http://example.org/p", Format: FormatJSON, Every: "1m"}).Validate(); err != nil {
		t.Errorf("a good config was refused: %v", err)
	}
}

func TestTheFileIsPrivateAndAFileThatDoesNotParseIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	if err := Save(path, Config{Webhook: "https://example.org/x"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", fi.Mode(), err)
	}
	if c, err := Load(path); err != nil || c.Webhook != "https://example.org/x" {
		t.Errorf("load = %+v, %v", c, err)
	}
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("a file that does not parse was read as empty")
	}
	if c, err := Load(filepath.Join(t.TempDir(), "missing.json")); err != nil || c.Set() {
		t.Errorf("a missing file is no alerts: %+v, %v", c, err)
	}
}

func TestSendErrorsNeverQuoteTheAddress(t *testing.T) {
	err := post(http.DefaultClient, "http://127.0.0.1:1/hook/s3cr3t-token", "text/plain", "x")
	if err == nil {
		t.Fatal("no error from a closed port")
	}
	if strings.Contains(err.Error(), "s3cr3t-token") || strings.Contains(err.Error(), "127.0.0.1:1/") {
		t.Errorf("the error quotes the address: %v", err)
	}
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) {
		t.Errorf("the error wraps the client's own, which quotes the address: %v", err)
	}
}

var (
	portTrying = rec("declared", "instance/default/port", "", observe.Failing, "it did not start; the daemon tries again")
	portGaveUp = rec("declared", "instance/default/port", "", observe.Failing, "it did not start in five attempts; the daemon gave up")
)

func gaveUp(r observe.Record) bool { return strings.HasSuffix(r.Reason, "the daemon gave up") }

// A problem whose reason becomes the daemon's last word on it (it has stopped trying) is said once more, so that a person who waits is told. Any other
// change of reason is still not a message, and the last word is said once, however long it stands.
func TestOneMessageWhenTheDaemonGivesUp(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path"})
	n.Final = gaveUp

	n.Observe([]observe.Record{portTrying}, all, *now)
	if got := r.got(); len(got) != 1 || !strings.Contains(got[0], "1 new problem") {
		t.Fatalf("messages = %q", got)
	}
	// another reason that is not the last word: nothing
	other := portTrying
	other.Reason = "it was put back and still differs"
	n.Observe([]observe.Record{other}, all, *now)
	n.Observe([]observe.Record{portTrying}, all, *now)
	if got := r.got(); len(got) != 1 {
		t.Fatalf("a changed reason was a message: %q", got)
	}

	n.Observe([]observe.Record{portGaveUp}, all, *now)
	got := r.got()
	if len(got) != 2 {
		t.Fatalf("no message when the daemon gave up: %q", got)
	}
	if want := "tink on lab: 1 given up\nfailing: declared/instance/default/port: it did not start in five attempts; the daemon gave up"; got[1] != want {
		t.Errorf("the message:\n got %q\nwant %q", got[1], want)
	}
	for i := 0; i < 5; i++ {
		*now = now.Add(time.Minute)
		n.Observe([]observe.Record{portGaveUp}, all, *now)
	}
	if got := r.got(); len(got) != 2 {
		t.Fatalf("the last word was said again: %q", got)
	}

	n.Observe(nil, all, *now)
	if got := r.got(); len(got) != 3 || !strings.Contains(got[2], "1 recovered") {
		t.Fatalf("messages = %q", got)
	}
}

// A problem that is first seen with the last word already is one message, the new problem. One that stood with it before a restart is none. And
// after the daemon tried again (its reason went back), giving up again is said again.
func TestGivingUpIsNotSaidTwiceForOneGivingUp(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path"})
	n.Final = gaveUp
	n.Observe([]observe.Record{portGaveUp}, all, *now)
	if got := r.got(); len(got) != 1 || !strings.Contains(got[0], "1 new problem") || strings.Contains(got[0], "given up") {
		t.Fatalf("first seen as given up: %q", got)
	}

	r2 := newReceiver(t)
	n2, now2, _ := notifier(t, r2, Config{Webhook: "token-in-path"})
	n2.Final = gaveUp
	n2.Seed([]observe.Record{portGaveUp})
	n2.Observe([]observe.Record{portGaveUp}, all, *now2)
	if got := r2.got(); len(got) != 0 {
		t.Fatalf("said again after a restart: %q", got)
	}
	n2.Observe([]observe.Record{portTrying}, all, *now2) // the new daemon tries again: not a message
	n2.Observe([]observe.Record{portGaveUp}, all, *now2) // and gives up again: one
	if got := r2.got(); len(got) != 1 || !strings.Contains(got[0], "1 given up") {
		t.Fatalf("after trying again: %q", got)
	}
}

// With no Final, no reason is a last word: the rule is as before.
func TestWithoutFinalAChangedReasonIsNeverAMessage(t *testing.T) {
	r := newReceiver(t)
	n, now, _ := notifier(t, r, Config{Webhook: "token-in-path"})
	n.Observe([]observe.Record{portTrying}, all, *now)
	n.Observe([]observe.Record{portGaveUp}, all, *now)
	if got := r.got(); len(got) != 1 {
		t.Fatalf("messages = %q", got)
	}
}
