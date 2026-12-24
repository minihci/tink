package resolve

import (
	"io"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// An instance whose process exits at once (#247). The start call succeeds, and the instance is Stopped a moment later with the reason in its console log.

// diesFake is stateFake with an instance that does not stay up, and a console log.
type diesFake struct {
	*stateFake
	log      string
	logReads int
}

func newDiesFake(log string) *diesFake {
	return &diesFake{stateFake: newStateFake("Stopped", "default"), log: log}
}

func (s *diesFake) UseProject(string) incus.InstanceServer { return s }

// The start is accepted and the process is gone again: the status never becomes Running.
func (s *diesFake) UpdateInstanceState(_ string, put api.InstanceStatePut, _ string) (incus.Operation, error) {
	s.actions = append(s.actions, put.Action)
	return waitOp{}, nil
}

func (s *diesFake) GetInstanceConsoleLog(string, *incus.InstanceConsoleLogArgs) (io.ReadCloser, error) {
	s.logReads++
	return io.NopCloser(strings.NewReader(s.log)), nil
}

func TestApplyFailsAnInstanceThatStopsStraightAfterItsStart(t *testing.T) {
	s := newDiesFake("cannot open /data/db, permission denied\n")
	err := updateInstance(s, appRes("default"), 0, "")
	if err == nil {
		t.Fatal("the apply said the instance was started; it is stopped")
	}
	for _, want := range []string{"app stopped straight after it started", "cannot open /data/db, permission denied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q:\n%v", want, err)
		}
	}
}

// What the app printed can hold a value from its environment: one whose name looks like a secret is not printed.
func TestTheConsoleLogInAFailedApplyIsRedacted(t *testing.T) {
	s := newDiesFake("connecting with hunter2-hunter2\n")
	s.inst.Config = map[string]string{"environment.DB_PASSWORD": "hunter2-hunter2"}
	r := appRes("default")
	r.Config = map[string]string{"environment.DB_PASSWORD": "hunter2-hunter2"}
	err := updateInstance(s, r, 0, "")
	if err == nil || strings.Contains(err.Error(), "hunter2-hunter2") {
		t.Errorf("the error must be there and must not hold the value: %v", err)
	}
}

func TestApplyOfAnInstanceThatStaysUpDoesNotReadItsConsole(t *testing.T) {
	s := &diesFake{stateFake: newStateFake("Stopped", "default")}
	base := s.stateFake
	if err := updateInstance(base, appRes("default"), 0, ""); err != nil {
		t.Fatal(err)
	}
	if s.logReads != 0 {
		t.Errorf("console reads = %d, want none", s.logReads)
	}
}

// plan, which only reads, says why an instance it would start is stopped: the end of its console log, as a note.
func TestPlanShowsTheConsoleOfAStoppedInstanceItWouldStart(t *testing.T) {
	s := newDiesFake("cannot open /data/db, permission denied\n")
	p, err := planOne(s, appRes("default"), PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(details(p.Notes()), "\n")
	if !strings.Contains(notes, "cannot open /data/db, permission denied") {
		t.Errorf("the notes lack the console's last line:\n%s", notes)
	}
	if p.Action != ActionUpdate {
		t.Errorf("action = %v, want the start that was planned before", p.Action)
	}
}

// A stopped instance that is declared stopped is as declared: nothing about its console is said.
func TestPlanSaysNothingAboutTheConsoleOfAnInstanceDeclaredStopped(t *testing.T) {
	s := newDiesFake("bye\n")
	r := appRes("default")
	r.State = StateStopped
	p, err := planOne(s, r, PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.logReads != 0 || strings.Contains(strings.Join(details(p.Notes()), "\n"), "bye") {
		t.Errorf("console reads = %d, notes = %q", s.logReads, details(p.Notes()))
	}
}
