package resolve

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// #318: `plan apply` printed nothing until the whole apply had finished. Every line is now handed to the caller as it is known, so a person
// sees the first level's results while the second is still working.
func TestApplyHandsOverEachLineBeforeItReturns(t *testing.T) {
	levels := [][]Resource{{{Kind: KindProject, Name: "p"}}, {{Kind: KindInstance, Name: "slow"}}}
	firstSeen := make(chan string, 8)
	release := make(chan struct{})
	var mu sync.Mutex
	var streamed []string
	progress := func(line string) {
		mu.Lock()
		streamed = append(streamed, line)
		mu.Unlock()
		firstSeen <- line
	}
	done := make(chan struct{})
	var notes []string
	var err error
	go func() {
		defer close(done)
		notes, err = applyLevelsReporting(context.Background(), levels, func(r Resource, note func(string, ...any)) (outcome, error) {
			if r.Name == "slow" {
				<-release // the second level does not finish until the test has seen the first level's line
			}
			note("%s/%s: created", r.Kind, r.Name)
			return outChanged, nil
		}, progress)
	}()
	select {
	case line := <-firstSeen:
		if line != "project/p: created" {
			t.Errorf("the first line handed over was %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was handed over while the apply was still running")
	}
	select {
	case <-done:
		t.Fatal("the apply returned before its second level was released")
	default:
	}
	close(release)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(streamed, "\n") != strings.Join(notes, "\n") {
		t.Errorf("handed over:\n%s\nreturned:\n%s", strings.Join(streamed, "\n"), strings.Join(notes, "\n"))
	}
	if last := notes[len(notes)-1]; !strings.HasPrefix(last, "summary: 0 converged, 2 changed") {
		t.Errorf("the summary is the last line, handed over too: %q", last)
	}
}

// A step that can take minutes (creating an instance, whose image the server may have to fetch) says that it started and, while it runs, how long
// it has been, so that "working" can be told from "hung".
func TestASlowStepSaysThatItStartedAndThatItIsStillGoing(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	say := func(line string) {
		mu.Lock()
		lines = append(lines, line)
		mu.Unlock()
	}
	opts := PlanOptions{}.WithProgress(say)
	opts.tick = 10 * time.Millisecond
	err := opts.slowStep("instance/web: creating from docker.io/library/nginx (the server fetches the image first when it does not have it)", "instance/web: still creating", func() error {
		time.Sleep(60 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
	got := snapshot()
	if len(got) < 2 || !strings.HasPrefix(got[0], "instance/web: creating from docker.io/library/nginx") {
		t.Fatalf("lines: %q", got)
	}
	if !strings.HasPrefix(got[1], "instance/web: still creating (") || !strings.HasSuffix(got[1], " so far)") {
		t.Errorf("the second line: %q", got[1])
	}
	time.Sleep(40 * time.Millisecond)
	if later := snapshot(); len(later) != len(got) {
		t.Errorf("it went on saying so after the step ended: %q", later[len(got):])
	}

	// With nobody listening it is the step and nothing else.
	ran := false
	if err := (PlanOptions{}).slowStep("a", "b", func() error { ran = true; return nil }); err != nil || !ran {
		t.Errorf("no listener: ran %v, err %v", ran, err)
	}
}
