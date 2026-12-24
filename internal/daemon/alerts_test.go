package daemon

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minihci/tink/internal/alert"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/observe"
)

// hook is a webhook and a heartbeat address in one test server; both paths carry a token.
type hook struct {
	mu     sync.Mutex
	bodies []string
	pings  int
	srv    *httptest.Server
}

const hookToken = "s3cr3t-token"

func newHook(t *testing.T) *hook {
	h := &hook{}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/ping") {
			h.pings++
			return
		}
		b, _ := io.ReadAll(r.Body)
		h.bodies = append(h.bodies, string(b))
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hook) messages() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.bodies...)
}

func (h *hook) pinged() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pings
}

// alertsFile writes an alerts file that names the hook.
func (h *hook) alertsFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), alert.FileName)
	cfg := alert.Config{Name: "lab", Webhook: h.srv.URL + "/hook/" + hookToken, Heartbeat: h.srv.URL + "/ping/" + hookToken}
	if err := alert.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	return path
}

// lockedLog is a log the test can read while the worker writes it.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

var failingCopy = observe.Record{What: observe.WhatBackup, Resource: "default/data", Target: "offsite", State: observe.Failing, Reason: reasonCopyFailing, Failures: 3}

// The daemon sends one message when a copy starts failing and one when it is right again, pings the heartbeat address once it has published, and puts
// neither address into its log or its status document.
func TestTheStatusWorkerSendsAMessageForAFailingCopyAndForItsRecovery(t *testing.T) {
	h := newHook(t)
	rec := &patchRecorder{}
	live := &Live{}
	o := StatusOptions{
		Publisher: &helper.Publisher{Patch: rec.patch, Heartbeat: time.Hour}, Interval: 10 * time.Millisecond, Version: "v1",
		Alerts: &alert.Notifier{Path: h.alertsFile(t)},
	}
	w := &lockedLog{}
	o.Alerts.Logf = func(format string, args ...any) { fmt.Fprintf(w, "tink daemon: "+format+"\n", args...) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runStatus(ctx, w, o, live, time.Now()); close(done) }()

	until(t, "the first ping", func() bool { return h.pinged() == 1 })
	if got := h.messages(); len(got) != 0 {
		t.Fatalf("a message with nothing wrong: %q", got)
	}
	live.setBackup(nil, []observe.Record{failingCopy}, time.Now())
	until(t, "the message about the copy", func() bool { return len(h.messages()) == 1 })
	if got := h.messages()[0]; !strings.Contains(got, "tink on lab: 1 new problem") || !strings.Contains(got, "failing: backup/default/data -> offsite: "+reasonCopyFailing) {
		t.Errorf("message:\n%s", got)
	}
	time.Sleep(60 * time.Millisecond) // many looks at a copy that is still failing
	if got := h.messages(); len(got) != 1 {
		t.Fatalf("a standing problem was announced again: %q", got)
	}
	live.setBackup(nil, nil, time.Now())
	until(t, "the recovery", func() bool { return len(h.messages()) == 2 })
	if got := h.messages()[1]; !strings.Contains(got, "1 recovered") || !strings.Contains(got, "recovered: backup/default/data -> offsite") {
		t.Errorf("message:\n%s", got)
	}
	cancel()
	<-done

	rec.mu.Lock()
	defer rec.mu.Unlock()
	sawAlerts := false
	for _, write := range rec.writes {
		doc := write[helper.StatusKey]
		if strings.Contains(doc, hookToken) || strings.Contains(doc, h.srv.URL) {
			t.Fatalf("the status document holds an address:\n%s", doc)
		}
		if st, err := helper.Parse(doc); err == nil && st.Alerts != nil && st.Alerts.Webhook && st.Alerts.Heartbeat {
			sawAlerts = true
		}
	}
	if !sawAlerts {
		t.Error("no status document said that a webhook and a heartbeat address are set")
	}
	log := w.String()
	if strings.Contains(log, hookToken) || strings.Contains(log, h.srv.URL) {
		t.Errorf("the log holds an address:\n%s", log)
	}
	if !strings.Contains(log, "alerts: a message was sent to the webhook") {
		t.Errorf("the log does not say a message was sent:\n%s", log)
	}
}

// A daemon that cannot write its status document pings nothing: the heartbeat means it runs and could publish.
func TestNoPingWhileTheStatusCannotBePublished(t *testing.T) {
	h := newHook(t)
	o := StatusOptions{
		Publisher: &helper.Publisher{Heartbeat: time.Hour, Patch: func(map[string]string) error { return context.DeadlineExceeded }},
		Interval:  5 * time.Millisecond, Alerts: &alert.Notifier{Path: h.alertsFile(t)},
	}
	live := &Live{}
	live.setBackup(nil, []observe.Record{failingCopy}, time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runStatus(ctx, &syncWriter{w: &bytes.Buffer{}}, o, live, time.Now()); close(done) }()
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	if h.pinged() != 0 || len(h.messages()) != 0 {
		t.Errorf("%d pings, messages %q", h.pinged(), h.messages())
	}
}

// A restart seeds the alerts with what the stored document said, so the copy that was failing before is not announced again, and its recovery still is.
func TestARestartedDaemonDoesNotAnnounceAStandingProblemAgain(t *testing.T) {
	shortSeedRetry(t)
	h := newHook(t)
	var prev Live
	prev.setBackup(nil, []observe.Record{failingCopy}, stateT0)
	stored := storedBy(t, &prev)

	rec := &patchRecorder{}
	live := &Live{}
	o := StatusOptions{
		Publisher: &helper.Publisher{Patch: rec.patch, Read: func() (string, error) { return stored, nil }, Heartbeat: time.Hour},
		Interval:  5 * time.Millisecond, Alerts: &alert.Notifier{Path: h.alertsFile(t)},
	}
	seedFromStored(context.Background(), io.Discard, o.Publisher, live, o.Alerts)
	live.setBackup(nil, []observe.Record{failingCopy}, time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runStatus(ctx, &syncWriter{w: &bytes.Buffer{}}, o, live, time.Now()); close(done) }()
	until(t, "a ping", func() bool { return h.pinged() >= 1 })
	time.Sleep(40 * time.Millisecond)
	if got := h.messages(); len(got) != 0 {
		t.Fatalf("announced again after a restart: %q", got)
	}
	live.setBackup(nil, nil, time.Now())
	until(t, "the recovery", func() bool { return len(h.messages()) == 1 })
	cancel()
	<-done
	if got := h.messages()[0]; !strings.Contains(got, "recovered: backup/default/data -> offsite") {
		t.Errorf("message:\n%s", got)
	}
}

// A message that was waiting to be delivered when the daemon stopped went with it. The stored document says one was waiting, so the daemon that starts
// takes nothing as said, and what still stands is announced: twice is better than never.
func TestARestartWithAMessageStillWaitingAnnouncesWhatStands(t *testing.T) {
	shortSeedRetry(t)
	h := newHook(t)
	var prev Live
	prev.setBackup(nil, []observe.Record{failingCopy}, stateT0)
	st := buildStatus(StatusOptions{Zone: time.UTC}, &prev, stateT0, stateT0)
	st.Proto = helper.StatusProto
	st.Alerts = &alert.Status{Webhook: true, Undelivered: 1, Reason: alert.ReasonUndelivered}
	stored, err := helper.Encode(st)
	if err != nil {
		t.Fatal(err)
	}

	live := &Live{}
	o := StatusOptions{
		Publisher: &helper.Publisher{Patch: (&patchRecorder{}).patch, Read: func() (string, error) { return stored, nil }, Heartbeat: time.Hour},
		Interval:  5 * time.Millisecond, Alerts: &alert.Notifier{Path: h.alertsFile(t)},
	}
	seedFromStored(context.Background(), io.Discard, o.Publisher, live, o.Alerts)
	live.setBackup(nil, []observe.Record{failingCopy}, time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runStatus(ctx, &syncWriter{w: &bytes.Buffer{}}, o, live, time.Now()); close(done) }()
	until(t, "the message", func() bool { return len(h.messages()) == 1 })
	cancel()
	<-done
	if got := h.messages()[0]; !strings.Contains(got, "failing: backup/default/data -> offsite") {
		t.Errorf("message:\n%s", got)
	}
}
