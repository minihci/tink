package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	incus "github.com/lxc/incus/v7/client"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/minihci/tink/internal/resolve"
)

// What `plan` and `plan apply` say with their exit status, so that a script can tell the outcomes apart without reading the output (#296).
// 0 is "the server matches the stack"; 1 is a failure (and every other error).
const (
	// exitChanges: `plan` found changes that `plan apply` would make (a create, an update, a rebuild, a deletion).
	exitChanges = 2
	// exitBlocked: something is BLOCKED (or, for apply, was left BLOCKED or SKIPPED): tink will not converge it as the stack stands.
	exitBlocked = 3
	// exitNotDeleted: `plan apply` converged what the stack declares, and did not delete what it no longer declares: nobody said yes.
	exitNotDeleted = 4
)

// The three calls the commands make to the resolver for an apply and for removing what is no longer declared. Variables, like prepareStack, so
// that a test can stand in for the server.
var (
	applyStack    = resolve.ApplyPrepared
	planRemoval   = resolve.PlanRemoval
	removeObjects = resolve.Remove
	// isTerminal says whether a person can be asked on in. Nothing is deleted on the word of something that is not one.
	isTerminal = func(in io.Reader) bool {
		f, ok := in.(*os.File)
		return ok && term.IsTerminal(int(f.Fd()))
	}
)

// filesRead names the files a stack was read from, as they were given: the stack IS those files, so a file left off the command line is why its
// objects are listed as no longer declared, and naming them is how a person sees that.
func filesRead(files []string) string {
	if len(files) == 0 {
		files = []string{resolve.DefaultFile}
	}
	return strings.Join(files, ", ")
}

func removalLine(u resolve.Undeclared) string {
	switch {
	case u.KeptBecause != "" && u.Data && u.KeptBecause == "kept, holds data":
		return fmt.Sprintf("%s: kept, holds data (`tink plan apply --delete-data` deletes it)", u.Address)
	case u.KeptBecause != "":
		return fmt.Sprintf("%s: kept, %s", u.Address, u.KeptBecause)
	case u.Note != "":
		return fmt.Sprintf("%s (%s)", u.Address, u.Note)
	}
	return u.Address
}

// printKept lists what the stack no longer declares and that stays. It is said on every plan and every apply, and is never a change.
func printKept(w io.Writer, r resolve.Removal) {
	if len(r.Kept) == 0 {
		return
	}
	fmt.Fprintf(w, "no longer declared by stack %s, and kept (%d):\n", r.Stack, len(r.Kept))
	for _, u := range r.Kept {
		fmt.Fprintf(w, "  %s\n", removalLine(u))
	}
}

// printDeletions lists what would be deleted, under a heading that names the stack and the files it was read from.
func printDeletions(w io.Writer, stack, heading string, objects []resolve.Undeclared, files []string) {
	fmt.Fprintf(w, "%s (%d). Stack %s is what these files declare: %s\n", heading, len(objects), stack, filesRead(files))
	for _, u := range objects {
		fmt.Fprintf(w, "  %s\n", removalLine(u))
	}
}

// printPlannedRemoval is the group `plan` ends its levels with: what apply would delete, after asking, and what stays.
func printPlannedRemoval(w io.Writer, r resolve.Removal, files []string) {
	if len(r.Delete) > 0 {
		printDeletions(w, r.Stack, "no longer declared, would delete after asking", r.Delete, files)
	}
	printKept(w, r)
}

// removalAnswer is how the question "delete these?" was answered.
type removalAnswer int

const (
	answeredYes removalAnswer = iota
	answeredNo
	notAsked // there is no terminal and no --yes
)

// askToDelete asks a person, on a terminal. --yes answers for a script. With neither, nobody is asked and the answer is no.
func askToDelete(cmd *cobra.Command, yes bool, question string) removalAnswer {
	if yes {
		return answeredYes
	}
	in := cmd.InOrStdin()
	if !isTerminal(in) {
		return notAsked
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s [y/N] ", question)
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return answeredYes
	}
	return answeredNo
}

// notDeleted ends an apply that converged and left what is no longer declared where it is.
func notDeleted(n int, stack string, why string) error {
	return &exitCodeError{code: exitNotDeleted, msg: fmt.Sprintf("%d object(s) that stack %s no longer declares were not deleted: %s", n, stack, why)}
}

// removeUndeclared is the last part of `plan apply`: after the stack's own resources have converged, what the stack owns on the server and no
// longer declares is listed, and deleted if a person says yes (or --yes was given). applied is the error the apply ended with. Nothing is deleted
// unless it is nil: something blocked, something failed, or an interrupt means the server is not what the files say, and a deletion is the one
// change that cannot be taken back. A file that failed to load never gets this far.
func removeUndeclared(ctx context.Context, cmd *cobra.Command, server incus.InstanceServer, resources []resolve.Resource, files []string, applied error, yes, deleteData bool) error {
	out := cmd.OutOrStdout()
	first, err := planRemoval(server, resources, false)
	if err != nil {
		if applied != nil {
			return applied
		}
		return err
	}
	if applied != nil {
		if n := len(first.Delete); n > 0 {
			fmt.Fprintf(out, "nothing was deleted: the apply did not converge. %d object(s) that stack %s no longer declares stay until it does (`tink plan` lists them)\n", n, first.Stack)
		}
		return applied
	}
	if !deleteData {
		printKept(out, first) // with --delete-data the data is not kept: what still stays is said once the data's own list is known
	}

	progress := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	// remove deletes one list after its own question, and says how it ended.
	remove := func(heading, question string, objects []resolve.Undeclared) error {
		printDeletions(out, first.Stack, heading, objects, files)
		switch askToDelete(cmd, yes, fmt.Sprintf(question, len(objects))) {
		case answeredNo:
			fmt.Fprintln(out, "nothing was deleted")
			return notDeleted(len(objects), first.Stack, "the answer was no")
		case notAsked:
			fmt.Fprintln(out, "nothing was deleted: there is no terminal to ask on, and --yes was not given")
			return notDeleted(len(objects), first.Stack, "run `tink plan apply --yes` to delete them without being asked")
		}
		res, err := removeObjects(ctx, server, objects, progress)
		if err != nil {
			fmt.Fprintf(out, "deleting stopped: %d deleted, %d left (the next apply lists what is left and goes on):\n", len(res.Deleted), len(res.Left))
			for _, u := range res.Left {
				fmt.Fprintf(out, "  left: %s\n", u.Address)
			}
			return err
		}
		fmt.Fprintf(out, "deleted %d object(s) that stack %s no longer declares\n", len(res.Deleted), first.Stack)
		return nil
	}

	if len(first.Delete) > 0 {
		if err := remove("no longer declared, to delete", "Delete these %d object(s)?", first.Delete); err != nil {
			return err
		}
	}
	if !deleteData {
		return nil
	}
	// The data has a list and a question of its own, read from the server again now that the first list is gone: what is on it is the data,
	// and what could only go once the data has (a bridge a virtual machine was on, a project that held a volume).
	all, err := planRemoval(server, resources, true)
	if err != nil {
		return err
	}
	printKept(out, all)
	if len(all.Delete) == 0 {
		return nil
	}
	return remove("--delete-data: data, and what can only go with it, to delete", "Delete these %d object(s)? Data that is deleted cannot be brought back.", all.Delete)
}
