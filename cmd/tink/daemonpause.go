package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/spf13/cobra"

	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/incusapi"
)

func newDaemonPauseCmd() *cobra.Command {
	var socket, instance, project string
	var d time.Duration
	cmd := &cobra.Command{
		Use:   "pause --for DURATION",
		Short: "Have the daemon put nothing back for a while (it still reports, and still copies)",
		Long: `pause tells the daemon to leave the server as it is until the time given has passed: it puts back no setting, device, profile list or firewall
rule that differs from what was applied, and starts no stopped instance. It still compares and reports what differs ("tink helper status",
"tink plan"), and the backup copies still run. It is for changing something by hand on purpose, for a while.

--for is required and is at most 24h: a pause ends by itself, so that a forgotten one does not switch correction off for good. "tink daemon
resume" ends it now. "tink plan apply" is your own act and does not honour a pause.

The pause is one key (user.tink.outcome.helper.pause) where the daemon keeps its status document: on its status volume, or on its instance for a
helper that publishes there.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("for") {
				return fmt.Errorf("tink daemon pause needs --for DURATION (for example --for 1h; at most %s): a pause ends by itself", maxPauseText())
			}
			server, err := incusapi.Connect(socket)
			if err != nil {
				return fmt.Errorf("connecting to incus: %w", err)
			}
			return runDaemonPause(cmd.OutOrStdout(), server, instance, project, d, time.Now())
		},
	}
	cmd.Flags().DurationVar(&d, "for", 0, "how long the pause lasts, for example 30m or 2h (required; at most 24h)")
	pauseFlags(cmd, &socket, &instance, &project)
	return cmd
}

func newDaemonResumeCmd() *cobra.Command {
	var socket, instance, project string
	cmd := &cobra.Command{
		Use:   "resume",
		Short: "End the daemon's pause now",
		Long: `resume takes the pause off, so the daemon corrects again. What was changed by hand during the pause and still differs from what was applied
is put back after the usual two minutes, counted from when the daemon first saw it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			server, err := incusapi.Connect(socket)
			if err != nil {
				return fmt.Errorf("connecting to incus: %w", err)
			}
			return runDaemonResume(cmd.OutOrStdout(), server, instance, project, time.Now())
		},
	}
	pauseFlags(cmd, &socket, &instance, &project)
	return cmd
}

func pauseFlags(cmd *cobra.Command, socket, instance, project *string) {
	cmd.Flags().StringVar(socket, "socket", "", "Incus daemon unix socket path (default: Incus's own resolution)")
	cmd.Flags().StringVar(instance, "instance", "", "the helper instance with this name, when the server has several")
	cmd.Flags().StringVar(project, "project", "", "the helper in this project, when the server has several")
}

func maxPauseText() string { return strings.TrimSuffix(helper.MaxPause.String(), "0m0s") }

// oneHelper finds the helper a pause is for: the only one on the server, or the one --instance and --project pick.
func oneHelper(server incus.InstanceServer, instance, project string) (helper.Found, error) {
	all, err := helper.Find(server)
	if err != nil {
		return helper.Found{}, err
	}
	var found []helper.Found
	for _, f := range all {
		if (instance == "" || f.Name == instance) && (project == "" || f.Project == project) {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return helper.Found{}, errors.New("no helper instance found (tink helper install makes one): there is no daemon to pause")
	case 1:
		return found[0], nil
	}
	labels := make([]string, len(found))
	for i, f := range found {
		labels[i] = f.Label()
	}
	return helper.Found{}, fmt.Errorf("this server has %d helpers (%s): say which with --project or --instance", len(found), strings.Join(labels, ", "))
}

// runDaemonPause is the command with its connection and clock handed in.
func runDaemonPause(out io.Writer, server incus.InstanceServer, instance, project string, d time.Duration, now time.Time) error {
	if d <= 0 || d > helper.MaxPause {
		return fmt.Errorf("--for %s: a pause lasts more than nothing and at most %s", d, maxPauseText())
	}
	f, err := oneHelper(server, instance, project)
	if err != nil {
		return err
	}
	end := now.Add(d)
	if err := helper.Pause(server, f, end); err != nil {
		return fmt.Errorf("pausing the daemon of helper %s: %w", f.Label(), err)
	}
	fmt.Fprintf(out, "helper %s: paused until %s\n", f.Label(), end.Format("2006-01-02 15:04 MST"))
	fmt.Fprintln(out, "  until then the daemon puts nothing back and starts nothing; it still reports what differs, and the backup copies still run")
	fmt.Fprintln(out, "  tink daemon resume ends the pause now")
	return nil
}

// runDaemonResume is the command with its connection and clock handed in.
func runDaemonResume(out io.Writer, server incus.InstanceServer, instance, project string, now time.Time) error {
	f, err := oneHelper(server, instance, project)
	if err != nil {
		return err
	}
	if _, has := f.Config[helper.PauseKey]; !has {
		fmt.Fprintf(out, "helper %s: not paused\n", f.Label())
		return nil
	}
	held := !f.PausedUntil(now).IsZero()
	if err := helper.Resume(server, f); err != nil {
		return fmt.Errorf("resuming the daemon of helper %s: %w", f.Label(), err)
	}
	if held {
		fmt.Fprintf(out, "helper %s: resumed; what still differs from what was applied is put back after the usual two minutes\n", f.Label())
	} else {
		fmt.Fprintf(out, "helper %s: resumed (the pause had already ended; its key is removed)\n", f.Label())
	}
	return nil
}
