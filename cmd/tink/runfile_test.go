package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/dockerrun"
	"github.com/minihci/tink/internal/prepare"
	"github.com/minihci/tink/internal/resolve"
	"github.com/minihci/tink/internal/secrets"
)

// runRun is one `tink run` with the server stood in for: what it asked of each step, in a directory of its own.
type runRun struct {
	runErr      error                 // the instance did not come up
	madeNothing bool                  // ...because the run was refused before it created anything
	exported    *resolve.ExportResult // what the export answers (nil: a verified one-instance file)
	exportErr   error
	applyErr    error

	ran       []dockerrun.Options
	exports   []resolve.ExportOptions
	prepared  []prepare.Request
	applies   int
	refreshed int
	dir       string
}

func (r *runRun) run(t *testing.T, args ...string) (stdout string, err error) {
	t.Helper()
	if r.dir == "" {
		r.dir = t.TempDir()
	}
	t.Chdir(r.dir)
	runInstance = func(opts dockerrun.Options) (*dockerrun.Result, error) {
		r.ran = append(r.ran, opts)
		return &dockerrun.Result{Created: r.runErr == nil || !r.madeNothing}, r.runErr
	}
	connectIncus = func(string) (incus.InstanceServer, error) { return &planServer{}, nil }
	exportStack = func(_ incus.InstanceServer, opts resolve.ExportOptions) (*resolve.ExportResult, error) {
		r.exports = append(r.exports, opts)
		if r.exportErr != nil {
			return nil, r.exportErr
		}
		if r.exported != nil {
			return r.exported, nil
		}
		return &resolve.ExportResult{YAML: "kind: stack\nname: web\n---\nkind: instance\nname: web\nimage: docker-oci:library/nginx:1\nprofiles:\n  - default\n", Verified: true}, nil
	}
	prepareStack = func(req prepare.Request) (*prepare.Prepared, error) {
		r.prepared = append(r.prepared, req)
		return &prepare.Prepared{Server: &planServer{}}, nil
	}
	applyStack = func(context.Context, incus.InstanceServer, []resolve.Resource, [][]resolve.Resource, resolve.PlanOptions) ([]string, error) {
		r.applies++
		return nil, r.applyErr
	}
	refreshNarrowing = func(interface{ Write([]byte) (int, error) }, incus.InstanceServer) { r.refreshed++ }
	t.Cleanup(func() {
		runInstance, connectIncus, exportStack = dockerrun.Run, connectIncusDefault, resolve.Export
		prepareStack, applyStack, refreshNarrowing = prepare.Prepare, resolve.ApplyPrepared, refreshNarrowingDefault
	})
	var out, errOut bytes.Buffer
	root := newRootCmd()
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"run"}, args...))
	err = root.Execute()
	return out.String() + errOut.String(), err
}

func (r *runRun) file(name string) string {
	b, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

func TestRunWritesTheStackOfTheInstanceItMade(t *testing.T) {
	r := &runRun{}
	out, err := r.run(t, "--name", "web", "--project", "apps", "nginx:1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(r.ran) != 1 || r.ran[0].Stack != "web" {
		t.Fatalf("the instance is made for the stack named after it: %+v", r.ran)
	}
	if len(r.exports) != 1 {
		t.Fatalf("exports = %d", len(r.exports))
	}
	e := r.exports[0]
	if e.Stack != "web" || !e.NoProject || e.Project != "apps" || len(e.Instances) != 1 || e.Instances[0] != "web" || len(e.Header) == 0 {
		t.Errorf("export options = %+v", e)
	}
	if got := r.file("web.yaml"); !strings.HasPrefix(got, "kind: stack\nname: web\n") {
		t.Errorf("web.yaml = %q", got)
	}
	// the file is applied by the code `plan apply` runs, which is what writes the applied record and proves the file loads
	if len(r.prepared) != 1 || len(r.prepared[0].Files) != 1 || r.prepared[0].Files[0] != "web.yaml" || r.applies != 1 {
		t.Errorf("prepared %+v, applies %d", r.prepared, r.applies)
	}
	if r.refreshed != 1 {
		t.Errorf("the narrowed certificate's rules are brought up to date once, got %d", r.refreshed)
	}
	if !strings.Contains(out, "wrote web.yaml") || !strings.Contains(out, "tink plan web.yaml") {
		t.Errorf("the output says what was written and what to do with it:\n%s", out)
	}
}

func TestRunRefusesToOverwriteAFileBeforeItMakesAnything(t *testing.T) {
	r := &runRun{dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(r.dir, "web.yaml"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := r.run(t, "--name", "web", "nginx:1")
	if err == nil || !strings.Contains(err.Error(), "web.yaml") || !strings.Contains(err.Error(), "--no-file") {
		t.Errorf("err = %v\n%s", err, out)
	}
	if len(r.ran) != 0 {
		t.Error("an instance was made although the file could not be written")
	}
	if r.file("web.yaml") != "mine\n" {
		t.Error("the file was changed")
	}
}

func TestRunWritesNoFileWhenToldNotTo(t *testing.T) {
	for _, flag := range []string{"--no-file", "--rm"} {
		t.Run(flag, func(t *testing.T) {
			r := &runRun{}
			out, err := r.run(t, "--name", "web", flag, "nginx:1")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if len(r.ran) != 1 || r.ran[0].Stack != "" {
				t.Errorf("with %s the instance belongs to no stack: %+v", flag, r.ran)
			}
			if len(r.exports) != 0 || r.applies != 0 || r.file("web.yaml") != "" {
				t.Errorf("with %s nothing is exported, applied or written", flag)
			}
		})
	}
}

// A dry run writes nothing and says what the run would write; it refuses what the run would refuse, the existing file included.
func TestADryRunSaysWhatWouldBeWritten(t *testing.T) {
	r := &runRun{}
	out, err := r.run(t, "--name", "web", "--dry-run", "nginx:1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(r.ran) != 1 || r.ran[0].Stack != "web" || !r.ran[0].DryRun {
		t.Errorf("the dry run is of the run that makes the stack: %+v", r.ran)
	}
	if len(r.exports) != 0 || r.applies != 0 || r.file("web.yaml") != "" {
		t.Error("a dry run exported, applied or wrote something")
	}
	if !strings.Contains(out, "would write web.yaml") {
		t.Errorf("output:\n%s", out)
	}

	if err := os.WriteFile(filepath.Join(r.dir, "web.yaml"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(t, "--name", "web", "--dry-run", "nginx:1"); err == nil || !strings.Contains(err.Error(), "web.yaml exists") {
		t.Errorf("a dry run over an existing file: %v", err)
	}
}

// An existing file is no obstacle when no file is to be written.
func TestRunWithNoFileIgnoresAnExistingFile(t *testing.T) {
	r := &runRun{dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(r.dir, "web.yaml"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := r.run(t, "--name", "web", "--no-file", "nginx:1"); err != nil || len(r.ran) != 1 {
		t.Errorf("err %v, ran %d\n%s", err, len(r.ran), out)
	}
}

// A run that was refused before it made anything says so itself; there is no instance to look at, and nothing is said about one.
func TestRunThatMadeNothingSaysNothingAboutAnInstance(t *testing.T) {
	r := &runRun{runErr: errors.New("refused: nothing was made"), madeNothing: true}
	out, err := r.run(t, "--name", "web", "nginx:1")
	if err == nil || strings.Contains(out, "incus delete") {
		t.Errorf("err %v\n%s", err, out)
	}
}

func TestRunThatFailsWritesNoFile(t *testing.T) {
	r := &runRun{runErr: errors.New("web stopped straight after it started: the process exited")}
	out, err := r.run(t, "--name", "web", "nginx:1")
	if err == nil || !strings.Contains(err.Error(), "stopped straight after") {
		t.Fatalf("err = %v", err)
	}
	if len(r.exports) != 0 || r.file("web.yaml") != "" {
		t.Error("a file was written for an instance that did not come up")
	}
	if !strings.Contains(out, "web.yaml was not written") {
		t.Errorf("the output says no file was written:\n%s", out)
	}
}

// The values the file refers to are handed to the apply, never written, and the output gives the command that stores each.
func TestRunGivesTheSecretValuesToTheApplyAndTheCommandToThePerson(t *testing.T) {
	r := &runRun{exported: &resolve.ExportResult{
		YAML:     "kind: stack\nname: db\n---\nkind: instance\nname: db\nimage: docker-oci:library/postgres:17\nprofiles:\n  - default\nconfig:\n  environment.POSTGRES_PASSWORD: ${secret:db-postgres_password}\n",
		Verified: true,
		Secrets:  map[string]string{"db-postgres_password": "hunter2-hunter2"},
	}}
	out, err := r.run(t, "--name", "db", "-e", "POSTGRES_PASSWORD=hunter2-hunter2", "postgres:17")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(r.prepared) != 1 || r.prepared[0].Given["db-postgres_password"] != "hunter2-hunter2" {
		t.Errorf("the apply was not given the value: %+v", r.prepared)
	}
	if strings.Contains(r.file("db.yaml")+out, "hunter2-hunter2") {
		t.Errorf("the value is in the file or the output:\n%s\n%s", r.file("db.yaml"), out)
	}
	if !strings.Contains(out, "tink secret set db-postgres_password") {
		t.Errorf("the output gives the command that stores the value:\n%s", out)
	}
	// this directory has no store, and `secret set` alone would fail: the output says what comes first
	if !strings.Contains(out, "tink secret keygen --add") {
		t.Errorf("with no store here, the output says how to make one:\n%s", out)
	}
}

// With a store that has a recipient, the one command is enough and nothing else is said.
func TestRunGivesOnlyTheSetCommandWhenThereIsAStore(t *testing.T) {
	r := &runRun{dir: t.TempDir(), exported: &resolve.ExportResult{
		YAML: "kind: stack\nname: db\n", Verified: true, Secrets: map[string]string{"db-postgres_password": "hunter2-hunter2"},
	}}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	store, err := secrets.Open(filepath.Join(r.dir, secrets.DefaultFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRecipients([]string{id.Recipient().String()}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	out, err := r.run(t, "--name", "db", "-e", "POSTGRES_PASSWORD=hunter2-hunter2", "postgres:17")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "tink secret set db-postgres_password") || strings.Contains(out, "keygen") {
		t.Errorf("output:\n%s", out)
	}
}

// A file that does not plan as "no changes" is written, said to be wrong, and not applied: applying it would change the instance that was just made.
func TestRunDoesNotApplyAFileThatDoesNotDescribeTheInstance(t *testing.T) {
	r := &runRun{exported: &resolve.ExportResult{
		YAML:  "kind: stack\nname: web\n---\nkind: instance\nname: web\n",
		Plans: []resolve.PlannedResource{{Resource: resolve.Resource{Kind: resolve.KindInstance, Name: "web"}, Action: resolve.ActionUpdate, Changes: []string{"x: 1 -> 2"}}},
	}}
	out, err := r.run(t, "--name", "web", "nginx:1")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	if r.file("web.yaml") == "" || r.applies != 0 {
		t.Errorf("the file is written and not applied: file %q, applies %d", r.file("web.yaml"), r.applies)
	}
	if !strings.Contains(out, "x: 1 -> 2") {
		t.Errorf("the output shows what differs:\n%s", out)
	}
}

func TestRunRefusesANameThatIsNotAFileName(t *testing.T) {
	r := &runRun{}
	if _, err := r.run(t, "--name", "../web", "nginx:1"); err == nil || len(r.ran) != 0 {
		t.Errorf("err = %v, ran %d", err, len(r.ran))
	}
}
