// Command tink is a convergence tool for Incus: a person declares a workload in a file, and tink makes Incus match it.
// See the repo README; this file is intentionally just argument wiring: every capability's real logic lives in its
// own internal package under internal/.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the helper runs in images with no zoneinfo of their own, and its schedules are evaluated in a named zone

	"github.com/spf13/cobra"

	"github.com/minihci/tink/internal/alert"
	"github.com/minihci/tink/internal/backuprun"
	"github.com/minihci/tink/internal/daemon"
	"github.com/minihci/tink/internal/dockerrun"
	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/finding"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/jobs"
	"github.com/minihci/tink/internal/resolve"
)

func main() {
	if err := execute(newRootCmd(), os.Stdout, os.Stderr); err != nil {
		var ec *exitCodeError
		if errors.As(err, &ec) {
			os.Exit(ec.code)
		}
		os.Exit(1)
	}
}

// exitCodeError ends the process with a particular status, which `tink helper status --check` uses to say 0, 1 or 2 to a monitor.
// A silent one has already said what it had to say on standard output, so it prints nothing more.
type exitCodeError struct {
	code   int
	msg    string
	silent bool
}

func (e *exitCodeError) Error() string { return e.msg }

// execute runs root with everything it prints, and the final error, passed through the redactor,
// which scrubs any secret tink has decrypted. The writers are line-buffered, so they are flushed
// before returning: main's os.Exit would skip a defer.
func execute(root *cobra.Command, stdout, stderr io.Writer) error {
	out, errw := redactor.Writer(stdout), redactor.Writer(stderr)
	root.SetOut(out)
	root.SetErr(errw)
	err := root.Execute()
	if err != nil {
		var ec *exitCodeError
		if !errors.As(err, &ec) || !ec.silent {
			fmt.Fprintln(errw, err)
		}
	}
	out.Flush()
	errw.Flush()
	return err
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "tink",
		Short: "Tink is not Kubernetes",
		Long: `tink is a convergence tool for Incus: you declare a workload in a file,
and tink makes Incus match it and keeps it matching.`,
		SilenceUsage: true,
		// execute prints the error (through the secret redactor); cobra printing it too said everything twice
		SilenceErrors: true,
		// Choose the server once for the whole invocation: --remote, else $TINK_REMOTE, else the local daemon.
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			name, _ := cmd.Flags().GetString("remote")
			if !cmd.Flags().Changed("remote") {
				if env := os.Getenv("TINK_REMOTE"); env != "" {
					name = env
				}
			}
			incusapi.UseRemote(name)
		},
	}
	root.PersistentFlags().String("remote", "", "Incus remote (from the Incus client configuration) to manage instead of the local daemon; also $TINK_REMOTE")

	root.AddCommand(newRunCmd())
	root.AddCommand(newPlanCmd())
	root.AddCommand(newExportCmd())
	root.AddCommand(newComposeCmd())
	root.AddCommand(newOldImportCmd())
	root.AddCommand(newSecretCmd())
	root.AddCommand(newVolBackupCmd())
	root.AddCommand(newRemoteCmd())
	root.AddCommand(newHelperCmd())
	root.AddCommand(newDaemonCmd())
	root.AddCommand(newVersionCmd())

	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print tink's build version",
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), buildVersion())
			return nil
		},
	}
}

// buildVersion reads Go's own embedded VCS metadata (available whenever
// this binary was built with `go build` inside a git checkout) rather than
// relying on -ldflags injected by a release script that doesn't exist yet.
// injectedVersion is the release version, compiled in with `-ldflags "-X main.injectedVersion=v1.2.3"` by the release workflow. A
// build in a container has no .git, so Go's embedded VCS metadata is empty there and two such builds could not be told apart;
// this is what the helper image reports, and what `tink helper install` uses to pick the image that matches the binary.
var injectedVersion string

func buildVersion() string {
	version := "unknown"
	commit := "unknown"
	buildDate := "unknown"

	if info, ok := debug.ReadBuildInfo(); ok {
		version = info.Main.Version // already carries a +dirty suffix when vcs.modified is true
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				commit = s.Value
			case "vcs.time":
				buildDate = s.Value
			}
		}
	}

	if injectedVersion != "" {
		version = injectedVersion
	}
	return fmt.Sprintf("tink %s (commit %s, built %s, %s)", version, commit, buildDate, runtime.Version())
}

func newRunCmd() *cobra.Command {
	opts := dockerrun.DefaultOptions()
	var noFile bool

	cmd := &cobra.Command{
		Use:   "run [flags] IMAGE [CMD...]",
		Short: "Launch an instance from docker-run-shaped flags, translated onto Incus primitives",
		Long: `run creates an instance from docker-run-shaped flags, translated
onto Incus primitives: the image is created (not started), the config
keys and devices the flags correspond to are applied, then it starts.
See internal/dockerrun/DESIGN.md for the full flag-mapping table and its
deliberate non-goals -- this is not a Docker CLI clone: incus's own
ps/exec/logs/stop/rm are already just as short as their Docker
equivalents, and docker logs specifically has no Incus equivalent to
translate to at all.

Use --dry-run to compute and print the plan without creating or
starting anything.

A run that succeeds writes NAME.yaml in the current directory: the stack
of that one app, named for it. The instance and the volumes the run
created carry that stack's ownership stamps, so "tink plan NAME.yaml" says
no changes, "tink plan apply NAME.yaml" applies an edit of the file, and
the daemon keeps the app as it was last applied. The file is what you
keep; the command line is not. It is never overwritten: a run whose file
exists makes nothing. A value whose variable name looks like a secret is
written as ${secret:NAME}, and the output gives the command that stores
it. --no-file writes none, and so does --rm; the instance then belongs to
no stack.

--incus-config and --incus-device are the escape hatch: Incus's own vocabulary, for anything
the flags above do not say (memory and cpu limits, sysctls, host devices, a tmpfs, privileged...).
They may add to what the flags decide but not override it. See docs/docker-gap-analysis.md for
which Docker flags map to which key or device.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Image = args[0]
			opts.Cmd = args[1:]

			return runAndWrite(cmd, opts, noFile)
		},
	}

	bindRunFlags(cmd, &opts)
	cmd.Flags().BoolVar(&noFile, "no-file", false, "do not write NAME.yaml, and make an instance that belongs to no stack (no ownership stamps, nothing for the daemon to keep)")
	return cmd
}

// bindRunFlags declares tink run's flags on cmd, filling opts. It is its own function so that a test can parse a docker-run-shaped command line with the
// real flag set (cmd/tink/corpus_doors_test.go) instead of a copy of it.
func bindRunFlags(cmd *cobra.Command, opts *dockerrun.Options) {
	cmd.Flags().StringVar(&opts.Socket, "socket", opts.Socket, "Incus daemon unix socket path (default: Incus's own resolution)")
	cmd.Flags().StringVar(&opts.Project, "project", "", "Incus project to create the instance in (default: the daemon's own default project)")
	cmd.Flags().StringVar(&opts.Name, "name", "", "instance name (required)")
	cmd.Flags().StringArrayVarP(&opts.Env, "env", "e", nil, "set an environment variable (KEY=VALUE, repeatable)")
	cmd.Flags().StringArrayVarP(&opts.Publish, "publish", "p", nil, "publish a port via a proxy device: [IP:]HOST[-HOST]:CONTAINER[-CONTAINER][/tcp|/udp] (repeatable)")
	cmd.Flags().StringArrayVarP(&opts.Volume, "volume", "v", nil, "bind-mount an absolute host path (a path on the server, with --remote) or attach a managed volume: SRC:DST[:ro|rw|shift] (repeatable); shift maps ids so the app can write a host path")
	cmd.Flags().StringVar(&opts.Network, "network", "", "NIC device's network")
	cmd.Flags().StringVar(&opts.IP, "ip", "", "static ipv4.address on the NIC device (requires --network)")
	cmd.Flags().StringVar(&opts.Restart, "restart", "", "always|unless-stopped|on-failure|no (boot.autorestart is a plain boolean -- retry counts aren't supported)")
	cmd.Flags().StringVar(&opts.Pool, "pool", opts.Pool, "storage pool a bare -v name:path managed-volume mount attaches in")
	cmd.Flags().StringArrayVar(&opts.Profiles, "profile", nil, "an existing Incus profile to layer in addition (repeatable)")
	cmd.Flags().StringArrayVar(&opts.EnvFile, "env-file", nil, "read KEY=VALUE lines from a file on this machine (repeatable; -e overrides it)")
	cmd.Flags().BoolVar(&opts.Privileged, "privileged", false, "run the container privileged (security.privileged=true): no user-namespace isolation. Not Docker's every-device grant: name devices with --device")
	cmd.Flags().StringVarP(&opts.Memory, "memory", "m", "", "memory limit, as Docker writes it (512m, 1g); becomes limits.memory")
	cmd.Flags().StringVar(&opts.CPUs, "cpus", "", "CPU time limit in CPUs (0.5, 2); becomes a hard limits.cpu.allowance, not the number of CPUs the instance sees")
	cmd.Flags().StringArrayVar(&opts.Device, "device", nil, "pass a host character device through, HOST[:CONTAINER[:rwm]] (a serial adapter, /dev/kvm); for a GPU or a block device use --incus-device (repeatable)")
	cmd.Flags().StringVar(&opts.User, "user", "", "run the process as UID[:GID] (numbers only); volumes created by this run are owned by it")
	cmd.Flags().StringArrayVar(&opts.IncusConfig, "incus-config", nil, "an Incus instance config KEY=VALUE for anything no flag says, e.g. limits.memory=512MiB (repeatable)")
	cmd.Flags().StringArrayVar(&opts.IncusDevice, "incus-device", nil, "an Incus device as 'NAME type=TYPE key=value ...' for anything no flag says, e.g. 'cache type=disk source=tmpfs: path=/cache size=64MiB' (repeatable)")
	cmd.Flags().BoolVar(&opts.Rm, "rm", false, "delete the instance automatically once it stops, for any reason (Incus's own ephemeral flag)")
	cmd.Flags().BoolVar(&opts.VM, "vm", false, "create a virtual machine instead of a container (passes --vm to incus init)")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "compute and print the plan without applying it")
	// Flags stop being recognized once the first positional arg (IMAGE) is
	// seen -- without this, pflag's default interspersed scanning would
	// try to parse a CMD arg that happens to look like "--enable-app" as
	// an unknown flag on `run` itself, rather than passing it through.
	cmd.Flags().SetInterspersed(false)
}

func newPlanCmd() *cobra.Command {
	var flags stackFlags

	cmd := &cobra.Command{
		Use:   "plan [flags] [FILE...]",
		Short: "Show what would change to converge a set of resources declared in YAML",
		Long: fmt.Sprintf(`plan is tink's resolver (the design is in docs/resolver-architecture.md):
a lightweight, tink-native take on the resolver half of that document's
proposed architecture. It computes a dependency graph from each resource's own
Project/Profiles/device sources plus any explicit depends_on, then
reports what "tink plan apply" would do, level by level -- everything in
one level would run concurrently, since nothing in it depends on
anything else in it.

With no FILE given, reads %s from the current directory.

Deliberately stateless: every check queries the Incus daemon directly,
never a separately stored record of what was created last time.

plan only ever reads -- there's no --dry-run flag here because there's
nothing to opt out of. Run "tink plan apply" on the same files to
actually converge.

The files given are the stack. An object on the server that carries both
of the stack's stamps and that none of the files declares is listed as
no longer declared: what "tink plan apply" would delete after asking, and
what it keeps (a storage volume and a virtual machine hold data; a thing
that something else still uses). See docs/ownership.md.

plan ends with a "summary:" line, and its exit status says what it found:
0 no changes, 2 apply would change something (a deletion counts), 3
something is BLOCKED, 1 a failure.

plan also compares the image each instance was built from with the
image its YAML names, by asking the registry what the YAML's reference
resolves to now (--offline skips that). What a difference means is
set per instance by update: report (the default: the instance
is BLOCKED and nothing on it changes), ignore, or rebuild. See
docs/image-updates.md.

An instance's environment.* values may be ${secret:NAME}, read from an
age-encrypted secrets.yaml beside the stack (see "tink secret" and
docs/secrets.md). plan never prints a secret, or the value it replaces.

Every storage-volume should also answer "how is this backed up?" with a
backup: block -- scheduled snapshots, or an explicit none: with a reason.
For now a volume that does not only gets a warning; that will become an
error. A volume can also declare copies to kind: backup-target resources;
plan checks them against 3-2-1 and warns. Copies are run by the helper
(tink helper install): plan notes when a stack declares copies and there is
none, and when the helper is not well. See docs/volume-backup.md and docs/helper.md.

For an instance, profile, storage volume, network or project that already
exists, plan also says what it carries that the stack does not declare (devices,
config keys and, for an instance, profiles), on a line that starts "not in the
stack". They were not put there by this stack, so nothing is changed or removed
because of them; Incus's and tink's own keys are not counted. See docs/plan-extras.md.`, resolve.DefaultFile),
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			stack, err := flags.prepare(cmd, args)
			if err != nil {
				return err
			}
			server, resources, levels := stack.Server, stack.Resources, stack.Levels
			// Planned one dependency level at a time, but a volume's 3-2-1 check needs the
			// backup targets from an earlier level, so hand the options the whole stack.
			ctx, stop := interruptContext(cmd.Context())
			defer stop()
			opts := helperPolicyOptions(server, resolve.NewPlanOptions(flags.offline).WithExtras().ForResources(resources)).WithHelperAuthz(daemon.HelperAuthz{}).WithContext(ctx)
			withExtras := 0
			defer func() { noteExtras(cmd.OutOrStdout(), withExtras) }()
			// whose the declared objects are is not a plan line of any resource (ownership.go): one line after the levels, whatever they said
			stackName, _ := resolve.StackName(resources) // more than one is an error that Levels has reported already
			owned := resolve.NewOwnershipReport(stackName, resolve.AdoptOnApply(resources))
			var count planCount
			for i, level := range levels {
				if err := ctx.Err(); err != nil {
					return fmt.Errorf("plan interrupted: %w", err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "level %d:\n", i)
				plans, err := resolve.PlanWithOptions(server, level, opts)
				if err != nil {
					return err
				}
				for _, p := range plans {
					printPlanned(cmd.OutOrStdout(), p)
					count.add(p.Action)
					owned.Add(p)
					if p.Extras != nil && !p.Extras.Empty() {
						withExtras++
					}
				}
			}
			// what the stack owns on the server and no longer declares: a group of its own, after the levels (remove.go)
			removal, err := planRemoval(server, resources, false)
			if err != nil {
				return err
			}
			printPlannedRemoval(cmd.OutOrStdout(), removal, args)
			count.remove = len(removal.Delete)
			for _, line := range owned.Lines() {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			noteUndeclaredPolicies(cmd.OutOrStdout(), backuprun.ServerEngine{Server: server}, resources)
			noteHelper(cmd.OutOrStdout(), server, time.Now(), resources)
			noteDaemon(cmd.OutOrStdout(), server, time.Now(), resources)
			fmt.Fprintln(cmd.OutOrStdout(), count.summary())
			return count.exit()
		},
	}

	// declared once, here, for `plan apply` and the commands to come under `plan` to inherit
	flags.bind(cmd)
	cmd.AddCommand(newPlanApplyCmd(&flags))
	cmd.AddCommand(newPlanExplainCmd(&flags))
	return cmd
}

// newPlanApplyCmd takes the flags it shares with `plan`, which declares them as persistent flags and so owns them.
func newPlanApplyCmd(flags *stackFlags) *cobra.Command {
	var adopt, yes, deleteData bool
	cmd := &cobra.Command{
		Use:   "apply [flags] [FILE...]",
		Short: "Converge a set of resources declared in YAML to match",
		Long: fmt.Sprintf(`apply computes the same plan "tink plan" would show, then actually
converges: it runs level by level, every resource within one level
concurrently, and only moves to the next level once the current one
finishes entirely.

With no FILE given, reads %s from the current directory.

Deliberately stateless: every check queries the Incus daemon directly at
apply time -- there's no saved plan file from "tink plan" to feed back
in here, so nothing can go stale between the two. If a real workflow
ever needs to apply exactly what a specific "tink plan" run showed,
possibly later or by someone else, that gap is the reason to add one.

apply prints each resource as it finishes, ends with a one-line summary
and exits with status 3 if it left anything BLOCKED or SKIPPED, so an
exit status of 0 means converged. An instance with image drift is only
converged by apply if its YAML says update: rebuild; see
docs/image-updates.md.

After converging, apply lists what the stack owns on the server and none
of the files given declares any more, and asks before it deletes it. The
files given ARE the stack: a file left off the command line makes what
it declares "no longer declared". Only an object with both of the stack's
stamps is ever listed. Storage volumes and virtual machines hold data and
are kept unless --delete-data is given, which asks again with a list of
its own; what something else still uses is kept too. --yes answers the
questions for a script. Without a terminal and without --yes nothing is
deleted and the exit status is 4. Nothing is deleted either when the
apply left anything blocked or failed. See docs/ownership.md.

Every object apply creates for a stack that has a name (a kind: stack document)
carries two stamps from the creation request on: the stack's name in
user.tink.intent.stack and, in user.tink.intent.resource, the object's own address.
One that existed before is not claimed; "tink plan" says how many declared objects
have no stamp, carry stamps made for another resource (a copy?) or lack the resource
stamp, and apply writes the resource stamp an object of this stack lacks, restarting
nothing. --adopt (or "ownership: adopt-on-apply" in the kind: stack document) claims
the declared objects that have no stamp and the copies first, in one pass that writes
those two keys and nothing else: no instance is restarted, whatever its restart: says.
See docs/ownership.md.`, resolve.DefaultFile),
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			stack, err := flags.prepare(cmd, args)
			if err != nil {
				return err
			}
			server, resources := stack.Server, stack.Resources
			// what the helper can read is asked once, before anything is written: a policy it would skip is refused, not applied
			opts := helperPolicyOptions(server, resolve.NewPlanOptions(flags.offline)).WithHelperAuthz(daemon.HelperAuthz{})
			ctx, stop := interruptContext(cmd.Context())
			defer stop()
			// Stamping what exists comes first and is a pass of its own: a stamp is no part of converging, so it can neither restart an instance
			// nor be a "would update". What apply creates afterwards is stamped from birth.
			if stackName, _ := resolve.StackName(resources); adopt || resolve.AdoptOnApply(resources) {
				adopted, err := resolve.Adopt(ctx, server, stack.Levels, stackName, 0)
				if err != nil {
					return fmt.Errorf("adopt: %w (%d object(s) were stamped before it stopped; nothing was applied)", err, len(adopted.Stamped))
				}
				for _, line := range adopted.Lines() {
					fmt.Fprintln(cmd.OutOrStdout(), line)
				}
			}
			// each line is printed as it is known, so a long apply is seen to be working (#318); the list it returns holds the same lines
			out := cmd.OutOrStdout()
			_, err = applyStack(ctx, server, resources, stack.Levels, opts.WithProgress(func(line string) { fmt.Fprintln(out, line) }))
			noteUndeclaredPolicies(out, backuprun.ServerEngine{Server: server}, resources)
			noteHelper(out, server, time.Now(), resources)
			// last, and only when everything above converged: what the stack owns and no longer declares (remove.go)
			err = removeUndeclared(ctx, cmd, server, resources, args, err, yes, deleteData)
			keepNarrowingCurrent(out, server, daemon.HelperAuthz{})
			var blocked *resolve.NotConvergedError
			if errors.As(err, &blocked) {
				return &exitCodeError{code: exitBlocked, msg: err.Error()}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "delete what the stack no longer declares without asking (for a script; without a terminal and without this, nothing is deleted and the exit status is 4)")
	cmd.Flags().BoolVar(&deleteData, "delete-data", false, "also delete the data the stack no longer declares: storage volumes and virtual machines, which are kept otherwise. They are listed on their own and asked about on their own")
	cmd.Flags().BoolVar(&adopt, "adopt", false, "first claim the declared objects that exist and have no ownership stamp (user.tink.intent.stack), or carry stamps made for another resource (copies), writing the owner and resource stamps and restarting nothing; the stack must have a name")
	return cmd
}

// planCount is what a plan found, for its last line and its exit status.
type planCount struct{ create, update, rebuild, deferred, blocked, remove int }

func (c *planCount) add(a resolve.Action) {
	switch a {
	case resolve.ActionCreate:
		c.create++
	case resolve.ActionUpdate:
		c.update++
	case resolve.ActionRebuild:
		c.rebuild++
	case resolve.ActionDeferred:
		c.deferred++
	case resolve.ActionBlocked:
		c.blocked++
	}
}

// summary is the plan's last line: "no changes", or what apply would do. What is kept is not a change.
func (c planCount) summary() string {
	var parts []string
	for _, p := range []struct {
		n    int
		what string
	}{{c.create, "to create"}, {c.update, "to update"}, {c.rebuild, "to rebuild"}, {c.deferred, "deferred"}, {c.remove, "to delete"}, {c.blocked, "blocked"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	if len(parts) == 0 {
		return "summary: no changes"
	}
	return "summary: " + strings.Join(parts, ", ")
}

// exit is the plan's exit status (#296): nil for no changes, exitBlocked when anything is blocked, exitChanges when apply would change something.
// The plan has been printed, so the error says nothing more.
func (c planCount) exit() error {
	switch {
	case c.blocked > 0:
		return &exitCodeError{code: exitBlocked, silent: true}
	case c.create+c.update+c.rebuild+c.deferred+c.remove > 0:
		return &exitCodeError{code: exitChanges, silent: true}
	}
	return nil
}

func actionLabel(a resolve.Action) string {
	switch a {
	case resolve.ActionCreate:
		return "would create"
	case resolve.ActionUpdate:
		return "would update"
	case resolve.ActionRebuild:
		return "would REBUILD"
	case resolve.ActionBlocked:
		return "BLOCKED"
	case resolve.ActionDeferred:
		return "DEFERRED"
	default:
		return "no changes"
	}
}

func printPlanned(w interface{ Write([]byte) (int, error) }, p resolve.PlannedResource) {
	fmt.Fprintf(w, "  %s/%s: %s\n", p.Resource.Kind, p.Resource.Name, actionLabel(p.Action))
	for _, c := range p.Changes {
		fmt.Fprintf(w, "      %s\n", c)
	}
	// The findings are printed in groups, by severity and reason, each in the order it was raised: image drift (a warning with its own reason), then what
	// blocks, then the other warnings, then the notes. A group is the same lines under the same label whatever raised them.
	for _, group := range []struct {
		label string
		of    func() []finding.Finding
	}{{"drift", p.Drift}, {"blocked", p.Blocked}, {"warning", p.Warnings}, {"note", p.Notes}} {
		for _, f := range group.of() {
			fmt.Fprintf(w, "      %s: %s\n", group.label, f.Detail)
		}
	}
	if p.Extras != nil && !p.Extras.Empty() {
		fmt.Fprintf(w, "      %s\n", p.Extras.Describe())
	}
}

func newDaemonCmd() *cobra.Command {
	daemonCmd := &cobra.Command{
		Use:   "daemon",
		Short: "Run the helper's periodic work (the backup scheduler and the job executor)",
	}

	daemonCmd.AddCommand(newDaemonRunCmd())
	daemonCmd.AddCommand(newDaemonEnqueueCmd(), newDaemonJobsCmd(), newDaemonCancelCmd(), newDaemonAuthzCmd())
	daemonCmd.AddCommand(newDaemonPauseCmd(), newDaemonResumeCmd(), newDaemonTestAlertsCmd())
	return daemonCmd
}

func newDaemonRunCmd() *cobra.Command {
	var socket string
	var schedulerInterval time.Duration
	var jobsDir, timezone string
	var statusInstance, statusVolume, statusPool, statusProject string
	var statusHeartbeat time.Duration
	var driftFlag, alertsFile string

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the helper's work (the backup scheduler and the job executor) until stopped",
		Long: `run starts the helper's work and runs it until it receives SIGTERM or SIGINT. --jobs is required: it is the
directory the work is queued in.

A scheduler, every --scheduler-interval, lists the volumes that carry a copy policy (written by "tink plan apply" from
the stack's backup: block) and queues a backup job in --jobs when one of their copies is due (and none is already queued
or running), and an executor runs the queued jobs one at a time, oldest first. There is no stack to keep in step: the
volumes say what to copy. Schedules are evaluated in --timezone (default: this machine's). A failing copy backs off
instead of being retried every tick. Look at the work with "tink daemon jobs".

It also keeps what stacks own as it was applied (--drift). It compares every instance, profile, custom volume, network and network ACL that a
stack owns with the record "tink plan apply" left on it. What differs is reported in the status document, and with --drift correct (the default) a
setting, device, profile list or firewall rule that has differed for two minutes is put back, and a stopped instance that is declared running is
started again (five attempts). A setting that needs a restart is put back only while the instance is stopped. The daemon never deletes, stops or
creates anything, leaves alone what tink itself is working on, and "tink daemon pause --for 1h" has it put nothing back for a while. --drift report
compares and reports only; --drift off does neither.

When the alerts file names a webhook, the daemon posts one message to it when a copy starts failing or a declared object cannot be put back, and one
when that is right again; when it names a heartbeat address, the daemon asks for it every few minutes while it runs and can write its status ("tink
helper alerts set" writes the file; --alerts says where it is). The addresses are never logged.

Each worker is isolated: one that crashes is logged and restarted, and does not stop the others.

With --remote (or $TINK_REMOTE) the daemon manages that server over its API, which is how the helper runs: a client of
its own host.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ro := daemon.RunOptions{}
			zone := time.Local
			if timezone != "" {
				var err error
				if zone, err = time.LoadLocation(timezone); err != nil {
					return fmt.Errorf("--timezone: %w", err)
				}
			}
			target := statusTarget{Instance: statusInstance, Volume: statusVolume, Pool: statusPool, Project: statusProject, PoolGiven: cmd.Flags().Changed("status-pool")}
			if err := target.validate(); err != nil {
				return err
			}
			if jobsDir == "" {
				return fmt.Errorf("tink daemon run needs --jobs: the directory the backup scheduler queues jobs in and the executor runs them from")
			}
			mode, compares, err := driftMode(driftFlag)
			if err != nil {
				return err
			}
			if compares {
				connect := connectorFor(socket)
				ro.Drift = &daemon.DriftOptions{
					Server: drift.Incus{Connect: connect},
					Mode:   mode,
					Pause:  target.pauseReader(connect),
					Watch: func(ctx context.Context, ready func(), handle func(action string)) error {
						server, err := connect()
						if err != nil {
							return err
						}
						return incusapi.WatchLifecycle(ctx, server, ready, handle)
					},
				}
			}
			if publisher := target.publisher(connectorFor(socket), statusHeartbeat); publisher != nil {
				ro.Status = &daemon.StatusOptions{
					Publisher: publisher,
					Version:   buildVersion(),
					Zone:      zone,
					Remotes:   helper.ConfiguredRemotes,
				}
				if alertsFile == "" {
					alertsFile = defaultAlertsFile()
				}
				if alertsFile != "" {
					ro.Status.Alerts = &alert.Notifier{Path: alertsFile}
				}
				// this process is the helper: a missing remote is fixed from outside it, not with a CLI that is not in the container
				incusapi.SetRemoteAdvice("this is the tink helper, which has no incus CLI: from a machine that manages the host, make a trust token on that server (`incus config trust add helper -q`) and run `tink helper remote add %s --token-file -`")
				if jobsDir != "" {
					ro.Status.Store = jobs.Store{Dir: jobsDir}
				}
			}
			if jobsDir != "" {
				// a fresh data volume has no jobs directory yet
				if err := os.MkdirAll(jobsDir, 0o700); err != nil {
					return fmt.Errorf("--jobs: %w", err)
				}
				ro.Helper = &daemon.Helper{
					Store: jobs.Store{Dir: jobsDir},
					Connect: func() (backuprun.Engine, error) {
						server, err := incusapi.Connect(socket)
						if err != nil {
							return nil, err
						}
						return backuprun.ServerEngine{Server: server}, nil
					},
					Zone:              zone,
					Version:           buildVersion(),
					SchedulerInterval: schedulerInterval,
					Redactor:          redactor,
				}
			}
			return daemon.Run(ctx, cmd.OutOrStdout(), ro)
		},
	}

	cmd.Flags().StringVar(&socket, "socket", "", "Incus daemon unix socket path (default: Incus's own resolution)")
	cmd.Flags().StringVar(&jobsDir, "jobs", "", "directory the backup scheduler queues jobs in and the executor runs them from (required)")
	cmd.Flags().StringVar(&timezone, "timezone", "", "time zone schedules are evaluated in, e.g. America/Denver (default: this machine's)")
	cmd.Flags().DurationVar(&schedulerInterval, "scheduler-interval", time.Minute, "how often the scheduler looks for due copies")
	cmd.Flags().StringVar(&statusVolume, "status-volume", "", "publish a status document on this custom volume's config (user.tink.outcome.helper.status), so `tink helper status` and `plan` can see this daemon; the helper's instance points at the volume (user.tink.outcome.helper.status-volume), and the helper holds no right to edit an instance")
	cmd.Flags().StringVar(&statusPool, "status-pool", "default", "the storage pool of --status-volume")
	cmd.Flags().StringVar(&statusInstance, "status-instance", "", "publish a status document on this instance's own config instead (user.tink.outcome.helper.status): the way helpers installed before the status volume do; not with --status-volume")
	cmd.Flags().StringVar(&statusProject, "status-project", "", "the project of --status-volume, or of --status-instance (default: the connection's own)")
	cmd.Flags().StringVar(&driftFlag, "drift", "correct", "what to do about an object a stack owns that differs from what was applied to it: correct (report it, and put it back after two minutes), report (report it only) or off (do not compare)")
	cmd.Flags().StringVar(&alertsFile, "alerts", "", "the alerts file, which names the webhook and the heartbeat address (default: "+alert.FileName+" beside the Incus client configuration; a file that is not there is no alerts)")
	cmd.Flags().DurationVar(&statusHeartbeat, "status-heartbeat", helper.DefaultHeartbeat, "how often the status document is written when nothing in it has changed")
	return cmd
}

// interruptContext is parent that ends on the first Ctrl-C (or SIGTERM). The signal is then handed back to its default action, so a second
// Ctrl-C kills the process at once for a user who does not want to wait for the level in flight to finish.
func interruptContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}
