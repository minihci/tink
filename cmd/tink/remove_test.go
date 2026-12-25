package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/prepare"
	"github.com/minihci/tink/internal/resolve"
)

// The guards around deleting what a stack no longer declares, as `tink plan apply` and `tink plan` apply them (the MVP design, section 3). The
// resolver's own tests (internal/resolve/remove_test.go) hold what may be listed; these hold when anything is deleted at all.

// removalRun is one run of a command with the server stood in for: what the apply ends with, what the stack no longer declares, and a
// record of what was asked of the resolver.
type removalRun struct {
	applied     error           // what the apply ends with
	first       resolve.Removal // what is no longer declared, without the data
	withData    resolve.Removal // and with it (after the first list has gone)
	removeErr   error           // a deletion that fails
	removeLeft  int             // how many of the list it leaves when it does
	terminal    bool            // whether there is a person to ask
	answer      string          // what they type
	loadErr     error           // the files do not load
	planned     []bool          // each call of planRemoval, by its deleteData
	removed     [][]string      // each call of removeObjects, by the addresses it was given
	appliedRuns int
}

func undeclared(addresses ...string) []resolve.Undeclared {
	var out []resolve.Undeclared
	for _, a := range addresses {
		out = append(out, resolve.Undeclared{Address: a})
	}
	return out
}

func (r *removalRun) run(t *testing.T, args ...string) (stdout string, err error) {
	t.Helper()
	resources := ownershipStack(true)
	levels, lerr := resolve.Levels(resources)
	if lerr != nil {
		t.Fatal(lerr)
	}
	prepareStack = func(prepare.Request) (*prepare.Prepared, error) {
		if r.loadErr != nil {
			return nil, r.loadErr
		}
		return &prepare.Prepared{Server: &planServer{stamp: "lab", resource: "own", record: true}, Resources: resources, Levels: levels}, nil
	}
	applyStack = func(_ context.Context, _ incus.InstanceServer, _ []resolve.Resource, _ [][]resolve.Resource, opts resolve.PlanOptions) ([]string, error) {
		r.appliedRuns++
		return nil, r.applied
	}
	planRemoval = func(_ incus.InstanceServer, _ []resolve.Resource, deleteData bool) (resolve.Removal, error) {
		r.planned = append(r.planned, deleteData)
		if deleteData {
			return r.withData, nil
		}
		return r.first, nil
	}
	removeObjects = func(_ context.Context, _ incus.InstanceServer, objects []resolve.Undeclared, progress func(string, ...any)) (resolve.RemovalResult, error) {
		var given []string
		for _, u := range objects {
			given = append(given, u.Address)
		}
		r.removed = append(r.removed, given)
		if r.removeErr != nil {
			done := len(objects) - r.removeLeft
			return resolve.RemovalResult{Deleted: objects[:done], Left: objects[done:]}, r.removeErr
		}
		for _, u := range objects {
			progress("%s: deleted", u.Address)
		}
		return resolve.RemovalResult{Deleted: objects}, nil
	}
	isTerminal = func(io.Reader) bool { return r.terminal }
	t.Cleanup(func() {
		prepareStack, applyStack, planRemoval, removeObjects = prepare.Prepare, resolve.ApplyPrepared, resolve.PlanRemoval, resolve.Remove
	})
	var out, errOut bytes.Buffer
	root := newRootCmd()
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(r.answer))
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), err
}

func statusOf(err error) int {
	var ec *exitCodeError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ec):
		return ec.code
	}
	return 1
}

func twoGone() resolve.Removal {
	return resolve.Removal{Stack: "lab", Delete: undeclared("instance/default/old", "network/old0"),
		Kept: []resolve.Undeclared{{Address: "storage-volume/default/default/data", Data: true, KeptBecause: "kept, holds data"}}}
}

// A person at a terminal who says yes: the list is shown with the files that were read, and exactly that list is deleted.
func TestApplyListsWhatIsNoLongerDeclaredAsksAndDeletesOnYes(t *testing.T) {
	r := &removalRun{first: twoGone(), terminal: true, answer: "y\n"}
	out, err := r.run(t, "plan", "apply", "--offline", "a.yaml", "b.yaml")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{
		"no longer declared by stack lab, and kept (1):",
		"storage-volume/default/default/data: kept, holds data (`tink plan apply --delete-data` deletes it)",
		"no longer declared, to delete (2). Stack lab is what these files declare: a.yaml, b.yaml",
		"  instance/default/old\n  network/old0\n",
		"Delete these 2 object(s)? [y/N]",
		"instance/default/old: deleted",
		"deleted 2 object(s) that stack lab no longer declares",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if len(r.removed) != 1 || strings.Join(r.removed[0], " ") != "instance/default/old network/old0" {
		t.Errorf("deleted %v", r.removed)
	}
	if len(r.planned) != 1 || r.planned[0] {
		t.Errorf("without --delete-data the data is never planned for deletion: %v", r.planned)
	}
}

// Each way of not saying yes deletes nothing, and the exit status says so.
func TestNothingIsDeletedWithoutAYes(t *testing.T) {
	for name, c := range map[string]struct {
		run  removalRun
		args []string
		code int
		says string
	}{
		"the answer is no":              {removalRun{first: twoGone(), terminal: true, answer: "n\n"}, nil, exitNotDeleted, "nothing was deleted"},
		"the answer is nothing":         {removalRun{first: twoGone(), terminal: true, answer: "\n"}, nil, exitNotDeleted, "nothing was deleted"},
		"no terminal and no --yes":      {removalRun{first: twoGone(), terminal: false, answer: "y\n"}, nil, exitNotDeleted, "there is no terminal to ask on, and --yes was not given"},
		"something is blocked":          {removalRun{first: twoGone(), terminal: true, answer: "y\n", applied: &resolve.NotConvergedError{Blocked: 1}}, nil, exitBlocked, "nothing was deleted: the apply did not converge"},
		"an update failed":              {removalRun{first: twoGone(), terminal: true, answer: "y\n", applied: errors.New("instance/app: the server said no")}, nil, 1, "nothing was deleted: the apply did not converge"},
		"blocked, and --yes":            {removalRun{first: twoGone(), applied: &resolve.NotConvergedError{Blocked: 1}}, []string{"--yes"}, exitBlocked, "nothing was deleted: the apply did not converge"},
		"an update failed, and --yes":   {removalRun{first: twoGone(), applied: errors.New("boom")}, []string{"--yes", "--delete-data"}, 1, "nothing was deleted: the apply did not converge"},
		"a file failed to load":         {removalRun{first: twoGone(), terminal: true, answer: "y\n", loadErr: errors.New("b.yaml: line 3: bad")}, []string{"--yes"}, 1, ""},
		"a file failed to load, no yes": {removalRun{first: twoGone(), loadErr: errors.New("b.yaml: line 3: bad")}, nil, 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := c.run
			out, err := r.run(t, append([]string{"plan", "apply", "--offline"}, c.args...)...)
			if got := statusOf(err); got != c.code {
				t.Errorf("exit status %d (%v), want %d", got, err, c.code)
			}
			if len(r.removed) != 0 {
				t.Errorf("deleted %v", r.removed)
			}
			if c.says != "" && !strings.Contains(out, c.says) {
				t.Errorf("the output lacks %q:\n%s", c.says, out)
			}
			if r.loadErr != nil && (r.appliedRuns != 0 || len(r.planned) != 0) {
				t.Errorf("a stack that did not load was applied (%d) or asked about (%v)", r.appliedRuns, r.planned)
			}
			if !r.terminal && strings.Contains(out, "[y/N]") {
				t.Errorf("a question was asked of nobody:\n%s", out)
			}
		})
	}
}

// --yes answers for a script, with no terminal.
func TestYesDeletesWithoutATerminal(t *testing.T) {
	r := &removalRun{first: twoGone()}
	out, err := r.run(t, "plan", "apply", "--offline", "--yes")
	if err != nil || len(r.removed) != 1 || strings.Contains(out, "[y/N]") {
		t.Errorf("err %v, deleted %v\n%s", err, r.removed, out)
	}
	if !strings.Contains(out, "Stack lab is what these files declare: tink.yaml") {
		t.Errorf("with no file given the default one is named:\n%s", out)
	}
}

// Data has a list and a question of its own, after the first list has gone; saying no to it keeps the data and says so with the exit status.
func TestDeleteDataAsksAgainWithItsOwnList(t *testing.T) {
	data := resolve.Removal{Stack: "lab", Delete: undeclared("storage-volume/default/default/data", "project/old")}
	r := &removalRun{first: twoGone(), withData: data, terminal: true, answer: "y\nn\n"}
	out, err := r.run(t, "plan", "apply", "--offline", "--delete-data")
	if statusOf(err) != exitNotDeleted {
		t.Errorf("exit status %d (%v), want %d", statusOf(err), err, exitNotDeleted)
	}
	if len(r.removed) != 1 || r.removed[0][0] != "instance/default/old" {
		t.Errorf("deleted %v, want the first list only", r.removed)
	}
	if !strings.Contains(out, "--delete-data: data, and what can only go with it, to delete (2)") || !strings.Contains(out, "Data that is deleted cannot be brought back.") {
		t.Errorf("the data's own list and question:\n%s", out)
	}

	r = &removalRun{first: twoGone(), withData: data}
	if _, err := r.run(t, "plan", "apply", "--offline", "--delete-data", "--yes"); err != nil {
		t.Fatal(err)
	}
	if len(r.removed) != 2 || strings.Join(r.removed[1], " ") != "storage-volume/default/default/data project/old" {
		t.Errorf("with --yes both lists go: %v", r.removed)
	}

	// no to the first list: the data is not even asked about
	r = &removalRun{first: twoGone(), withData: data, terminal: true, answer: "n\ny\n"}
	if _, err := r.run(t, "plan", "apply", "--offline", "--delete-data"); statusOf(err) != exitNotDeleted || len(r.removed) != 0 || len(r.planned) != 1 {
		t.Errorf("exit %d, deleted %v, planned %v", statusOf(err), r.removed, r.planned)
	}
}

// A deletion that fails part way: apply says what went and what is left, and fails.
func TestAFailedDeletionSaysWhatIsLeft(t *testing.T) {
	r := &removalRun{first: twoGone(), removeErr: errors.New("network/old0: in use"), removeLeft: 1}
	out, err := r.run(t, "plan", "apply", "--offline", "--yes")
	if statusOf(err) != 1 || !strings.Contains(err.Error(), "network/old0: in use") {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(out, "deleting stopped: 1 deleted, 1 left") || !strings.Contains(out, "  left: network/old0") {
		t.Errorf("the output:\n%s", out)
	}
}

// With nothing that is no longer declared, apply asks nothing and says nothing about it.
func TestApplyWithNothingToRemoveSaysNothingAboutIt(t *testing.T) {
	r := &removalRun{first: resolve.Removal{Stack: "lab"}, terminal: true, answer: "y\n"}
	out, err := r.run(t, "plan", "apply", "--offline")
	if err != nil || len(r.removed) != 0 || strings.Contains(out, "declared") || strings.Contains(out, "[y/N]") {
		t.Errorf("err %v, deleted %v\n%s", err, r.removed, out)
	}
}

// `plan` shows the same lists in a group of its own, counts a deletion as a change and what is kept as none, and says which with its exit status.
func TestPlanListsDeletionsAndExitsByWhatItFound(t *testing.T) {
	r := &removalRun{first: twoGone()}
	out, err := r.run(t, "plan", "--offline", "a.yaml")
	if statusOf(err) != exitChanges {
		t.Errorf("exit status %d (%v), want %d", statusOf(err), err, exitChanges)
	}
	for _, want := range []string{
		"no longer declared, would delete after asking (2). Stack lab is what these files declare: a.yaml",
		"no longer declared by stack lab, and kept (1):",
		"summary: 2 to delete",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if len(r.removed) != 0 || r.appliedRuns != 0 {
		t.Errorf("a plan changed the server: %v, %d", r.removed, r.appliedRuns)
	}

	// only kept objects: listed, and no changes
	r = &removalRun{first: resolve.Removal{Stack: "lab", Kept: twoGone().Kept}}
	out, err = r.run(t, "plan", "--offline")
	if err != nil || !strings.Contains(out, "and kept (1):") || !strings.HasSuffix(out, "summary: no changes\n") {
		t.Errorf("only kept objects: err %v\n%s", err, out)
	}
}
