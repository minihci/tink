package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runImport(t *testing.T, compose string) (stdout, stderr string, err error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(path, []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newImportCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceUsage = true // as the root command sets it
	cmd.SetArgs([]string{"--stack", "demo", path})
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestImportWritesTheStackToStdoutAndTheRestToStderr(t *testing.T) {
	out, errOut, err := runImport(t, "services:\n  web:\n    image: nginx\n    ports: ['8080:80']\n    healthcheck: {test: [CMD, true]}\n")
	if err != nil {
		t.Fatalf("import: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "kind: stack\nname: demo\n") || !strings.Contains(out, "kind: instance\nname: web\n") {
		t.Errorf("stdout is not the stack:\n%s", out)
	}
	if !strings.Contains(errOut, "warning: service web: healthcheck was dropped") {
		t.Errorf("a dropped key must be a warning on stderr:\n%s", errOut)
	}
	if strings.Contains(out, "warning") || strings.Contains(out, "note:") {
		t.Errorf("stdout must hold the stack only:\n%s", out)
	}
}

func TestImportRefusesAndWritesNothing(t *testing.T) {
	out, errOut, err := runImport(t, "services:\n  web:\n    image: nginx\n    build: .\n    network_mode: host\n")
	if err == nil {
		t.Fatal("a refused file must exit non-zero")
	}
	if out != "" {
		t.Errorf("a refused file must write nothing, got:\n%s", out)
	}
	if !strings.Contains(errOut, "refused: service web: build:") || !strings.Contains(errOut, "refused: service web: network_mode:") {
		t.Errorf("every refusal must be printed:\n%s", errOut)
	}
}

// The importer is `tink compose import`. The old name, `tink import`, is not kept as a second way in: it stops with the new name and the page.
func TestImportIsUnderComposeAndTheOldNameSaysSo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(path, []byte("services:\n  web:\n    image: nginx\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := newRootCmd()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs([]string{"compose", "import", "--stack", "demo", path})
	if err := root.Execute(); err != nil || !strings.Contains(out.String(), "kind: instance\nname: web\n") {
		t.Fatalf("tink compose import: %v\n%s\n%s", err, out.String(), errOut.String())
	}

	root = newRootCmd()
	out.Reset()
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs([]string{"import", "--stack", "demo", path})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "tink compose import") || !strings.Contains(err.Error(), "docs/removals/file-format.md") {
		t.Errorf("tink import: err = %v, want it to name tink compose import and the page", err)
	}
	if out.Len() != 0 {
		t.Errorf("tink import wrote a stack:\n%s", out.String())
	}
	for _, c := range root.Commands() {
		if c.Name() == "import" && !c.Hidden {
			t.Error("the old name is listed in the help")
		}
	}
}
