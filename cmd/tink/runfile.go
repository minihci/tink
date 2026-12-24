package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	incus "github.com/lxc/incus/v7/client"
	"github.com/spf13/cobra"

	"github.com/minihci/tink/internal/daemon"
	"github.com/minihci/tink/internal/dockerrun"
	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/prepare"
	"github.com/minihci/tink/internal/resolve"
	"github.com/minihci/tink/internal/secrets"
)

// `tink run` leaves a file (the MVP design's section 5).
//
// A run makes one instance from a command line, and a command line is not something to keep an app by: there is nothing to plan against, nothing the
// daemon may put back, and nothing to edit. So a run that succeeds writes NAME.yaml in the current directory, the stack of that one app, named for it:
//
//  1. Before anything is made, the file must not exist. A run never overwrites one.
//  2. The instance, and each volume the run has to create, are stamped as stack NAME's in their creation request (dockerrun.Options.Stack).
//  3. The file is written by the code behind `tink export` (resolve.Export): one way to turn an instance into a file. A value whose name looks like a
//     secret is written as ${secret:NAME}, and the output gives the command that stores it.
//  4. The file is applied by the code behind `tink plan apply` (prepare, then resolve.ApplyPrepared), given the secret values this run holds. Nothing
//     changes on the server but the applied records, which is what the daemon corrects against; and it proves the file loads and plans.
//  5. A narrowed daemon certificate's rules are brought up to date, since they name each object a stack owns.
//
// --no-file and --rm (the instance deletes itself when it stops, so there is nothing to keep) write no file, and then the instance belongs to no stack:
// no stamps, no record, as `tink run` made it before. --dry-run makes and writes nothing, and refuses what the real run would refuse.

// The steps a run takes, as variables so a test can stand in for the server (like prepareStack and applyStack).
var (
	runInstance      = dockerrun.Run
	connectIncus     = connectIncusDefault
	exportStack      = resolve.Export
	refreshNarrowing = refreshNarrowingDefault
)

func connectIncusDefault(socket string) (incus.InstanceServer, error) {
	return incusapi.Connect(socket)
}

func refreshNarrowingDefault(out interface{ Write([]byte) (int, error) }, server incus.InstanceServer) {
	keepNarrowingCurrent(out, server, daemon.HelperAuthz{})
}

// runFileFor is the file a run of opts writes, or "" when it writes none. It is asked before anything is made: a name that is not a file name, and a
// file that exists, are refused here.
func runFileFor(opts dockerrun.Options, noFile bool) (string, error) {
	if noFile || opts.Rm || opts.Name == "" {
		return "", nil // no --name is refused by the run itself
	}
	path := opts.Name + ".yaml"
	if filepath.Base(path) != path || strings.HasPrefix(path, ".") {
		return "", fmt.Errorf("--name %q cannot name the stack file this run writes (%s): use a plain name, or --no-file to write none", opts.Name, path)
	}
	switch _, err := os.Lstat(path); {
	case err == nil:
		return "", fmt.Errorf("%s exists, and tink run does not overwrite a file. Nothing was made. If it is the stack of this app, change the app by editing it and running `tink plan apply %s`; otherwise move it away, or pass --no-file to make the instance without a file", path, path)
	case !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("checking whether %s exists: %w", path, err)
	}
	return path, nil
}

// runAndWrite is `tink run`: it makes the instance and, unless told not to, writes and applies its stack file.
func runAndWrite(cmd *cobra.Command, opts dockerrun.Options, noFile bool) error {
	out := cmd.OutOrStdout()
	path, err := runFileFor(opts, noFile)
	if err != nil {
		return err
	}
	if path != "" {
		opts.Stack = opts.Name
	}
	opts.Out = out // lines are printed as they happen: a first image pull is a silent minute otherwise
	if res, err := runInstance(opts); err != nil {
		if path != "" && res != nil && res.Created {
			fmt.Fprintf(out, "%s was not written: the run did not finish. The instance %s is left for you to look at; remove it (`incus delete %s`) before running again\n", path, opts.Name, opts.Name)
		}
		return err
	}
	switch {
	case path == "":
		return nil
	case opts.DryRun:
		fmt.Fprintf(out, "would write %s, the stack of this app (%s), and stamp what it makes as that stack's\n", path, opts.Name)
		return nil
	}
	return writeRunFile(cmd, opts, path)
}

// writeRunFile writes the stack file of the instance the run has just made, and applies it.
func writeRunFile(cmd *cobra.Command, opts dockerrun.Options, path string) error {
	out := cmd.OutOrStdout()
	left := fmt.Sprintf("%s is running and was left as it is", opts.Name)
	server, err := connectIncus(opts.Socket)
	if err != nil {
		return fmt.Errorf("%s, but %s was not written: connecting to incus: %w", left, path, err)
	}
	exp, err := exportStack(server, resolve.ExportOptions{
		Project:   opts.Project,
		Instances: []string{opts.Name},
		Stack:     opts.Name,
		NoProject: true,
		Header: []string{
			"Written by `tink run`: the stack of one app, as it was made. `tink plan " + path + "` shows what differs from",
			"this file, `tink plan apply " + path + "` applies an edit, and the daemon keeps the server as it was last applied.",
		},
	})
	if err != nil {
		return fmt.Errorf("%s, but %s was not written: %w (`tink export %s` tries again)", left, path, err, opts.Name)
	}
	// O_EXCL: the file did not exist before the run, and one that appeared meanwhile is not overwritten either
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("%s, but %s could not be written: %w (`tink export %s` writes it to stdout)", left, path, err, opts.Name)
	}
	if _, err := io.WriteString(f, exp.YAML); err != nil {
		f.Close()
		return fmt.Errorf("%s, but writing %s failed: %w", left, path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("%s, but writing %s failed: %w", left, path, err)
	}
	for _, n := range exp.Notes {
		fmt.Fprintln(out, "note:", n)
	}

	if !exp.Verified {
		fmt.Fprintf(out, "%s was written, but it does not describe %s exactly. Planned against the server:\n", path, opts.Name)
		for _, p := range exp.Plans {
			printPlanned(out, p)
		}
		return fmt.Errorf("%s does not plan as \"no changes\" (above), so it was not applied: %s, with the stack's stamps and no applied record. Review the file, then `tink plan apply %s`", path, left, path)
	}

	// The file is applied by what `tink plan apply` runs. The secret values it refers to are the ones this run was given; no store holds them yet.
	for _, value := range exp.Secrets {
		redactor.Add(value)
	}
	stack, err := prepareStack(prepare.Request{Files: []string{path}, Socket: opts.Socket, Redactor: redactor, Given: exp.Secrets})
	if err != nil {
		return fmt.Errorf("%s was written, but it could not be read back: %w (%s)", path, err, left)
	}
	ctx, stop := interruptContext(cmd.Context())
	defer stop()
	popts := helperPolicyOptions(stack.Server, resolve.NewPlanOptions(false)).WithHelperAuthz(daemon.HelperAuthz{})
	lines, err := applyStack(ctx, stack.Server, stack.Resources, stack.Levels, popts)
	if err != nil {
		for _, l := range lines {
			fmt.Fprintln(out, l)
		}
		return fmt.Errorf("%s was written, but applying it failed: %w (%s; `tink plan %s` shows what differs)", path, err, left, path)
	}
	refreshNarrowing(out, stack.Server)

	fmt.Fprintf(out, "wrote %s: the stack %s. `tink plan %s` shows what differs from it; edit it and `tink plan apply %s` to change the app\n", path, opts.Name, path, path)
	names := make([]string, 0, len(exp.Secrets))
	for name := range exp.Secrets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(out, "%s refers to ${secret:%s} and holds no value: store it with `tink secret set %s` (in this directory), or the next plan is blocked\n", path, name, name)
	}
	if len(names) > 0 && !storeTakesSecrets(filepath.Join(filepath.Dir(path), secrets.DefaultFile)) {
		fmt.Fprintf(out, "there is no secret store with a recipient here yet, and `tink secret set` needs one: first `tink secret keygen --add` (a new key, and the store %s), or `tink secret recipients add KEY` for a key you have\n", secrets.DefaultFile)
	}
	return nil
}

// storeTakesSecrets reports whether the store at path can be given a value: it has someone to encrypt to.
func storeTakesSecrets(path string) bool {
	store, err := secrets.Open(path)
	return err == nil && len(store.Recipients()) > 0
}
