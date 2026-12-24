package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/minihci/tink/internal/alert"
	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/incusconf"
)

// alertsStore is the helper's alerts file as the commands use it (helper.Installer).
type alertsStore interface {
	Alerts(project, name string) (alert.Config, helper.Found, error)
	SetAlerts(project, name string, change func(alert.Config) alert.Config) (alert.Config, helper.Found, error)
	TestAlerts(project, name string) (string, error)
}

func newHelperAlertsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "alerts",
		Short: "Have the helper tell you when a copy fails or it cannot put something back, and notice when it stops",
		Long: `The helper's daemon sends one message to a webhook when something it keeps goes wrong, and one when that is right again: a copy that has failed since
its last success, a volume with a copy policy that it cannot copy, a declared object it cannot put back or start. They are the states that make
"tink helper status" say degraded. A message is a few lines of text: the name you gave the server, each thing's address, its state and the reason.

It also asks for a heartbeat address every few minutes for as long as it runs and can write its status. A service that expects that request and tells you
when it stops coming is how a helper that is down, a host that is off or a network that is cut gets noticed: the webhook cannot say any of those.

Both addresses usually contain a token, so they are kept in one file in the helper that only root reads, and are never printed, logged or put into
the status document. "set" writes them, "show" says which are set (not what they are), "clear" removes them and "test" has the helper send a test
message and a ping from where it runs. See docs/alerts.md.`,
	}
	cmd.AddCommand(newHelperAlertsSetCmd(), newHelperAlertsShowCmd(), newHelperAlertsClearCmd(), newHelperAlertsTestCmd())
	return cmd
}

// alertsSetOptions is what `tink helper alerts set` was given. The Given fields tell an address that was not mentioned from one that was.
type alertsSetOptions struct {
	Project, Helper              string
	Webhook, Heartbeat           string
	WebhookGiven, HeartbeatGiven bool
	Format, Every, Name          string
}

func newHelperAlertsSetCmd() *cobra.Command {
	var socket string
	var o alertsSetOptions
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Set the webhook, the heartbeat address, or both",
		Long: `set writes what is given into the helper's alerts file and keeps what is not: setting a heartbeat address later does not remove the webhook.

  --webhook URL     where a message is posted. With --format text (the default) the message is the request's body, as plain text, which is what ntfy and
                    the like take; with --format json it is {"text": "..."}, which the incoming webhooks of chat services take.
  --heartbeat URL   an address that is asked for (GET) every --every (5m by default, 1m at least) while the daemon runs and can write its status.
  --name NAME       what a message calls this server (default: the server's own name).

An address on the command line is in your shell's history and, for a moment, in the process list: $TINK_ALERT_WEBHOOK and $TINK_ALERT_HEARTBEAT are read
when the flag is not given. The helper must be able to reach both addresses from its own network. The daemon reads the file within seconds; nothing is
restarted. Check with "tink helper alerts test".`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.WebhookGiven, o.HeartbeatGiven = cmd.Flags().Changed("webhook"), cmd.Flags().Changed("heartbeat")
			if v := os.Getenv("TINK_ALERT_WEBHOOK"); v != "" && !o.WebhookGiven {
				o.Webhook, o.WebhookGiven = v, true
			}
			if v := os.Getenv("TINK_ALERT_HEARTBEAT"); v != "" && !o.HeartbeatGiven {
				o.Heartbeat, o.HeartbeatGiven = v, true
			}
			server, err := incusapi.Connect(socket)
			if err != nil {
				return fmt.Errorf("connecting to incus: %w", err)
			}
			serverName := func() string {
				if srv, _, err := server.GetServer(); err == nil {
					return srv.Environment.ServerName
				}
				return ""
			}
			return runAlertsSet(cmd.OutOrStdout(), &helper.Installer{Server: server, Out: cmd.OutOrStdout()}, o, serverName)
		},
	}
	bindHelperSelector(cmd, &socket, &o.Project, &o.Helper)
	cmd.Flags().StringVar(&o.Webhook, "webhook", "", "the address a message is posted to (or $TINK_ALERT_WEBHOOK)")
	cmd.Flags().StringVar(&o.Heartbeat, "heartbeat", "", "the address that is asked for while the daemon runs (or $TINK_ALERT_HEARTBEAT)")
	cmd.Flags().StringVar(&o.Format, "format", "", "how a message is posted: text (the body is the message) or json ({\"text\": \"...\"})")
	cmd.Flags().StringVar(&o.Every, "every", "", "how often the heartbeat address is asked for (default 5m, at least 1m)")
	cmd.Flags().StringVar(&o.Name, "name", "", "what a message calls this server (default: the server's own name)")
	return cmd
}

// runAlertsSet is the command with the helper's file handed in. serverName is asked only when the file has no name and none was given.
func runAlertsSet(out io.Writer, store alertsStore, o alertsSetOptions, serverName func() string) error {
	if !o.WebhookGiven && !o.HeartbeatGiven && o.Format == "" && o.Every == "" && o.Name == "" {
		return errors.New("nothing to set: give --webhook URL, --heartbeat URL, or both (and --format, --every, --name to change those)")
	}
	cfg, target, err := store.SetAlerts(o.Project, o.Helper, func(c alert.Config) alert.Config {
		if o.WebhookGiven {
			c.Webhook = o.Webhook
		}
		if o.HeartbeatGiven {
			c.Heartbeat = o.Heartbeat
		}
		if o.Format != "" {
			c.Format = o.Format
		}
		if o.Every != "" {
			c.Every = o.Every
		}
		if o.Name != "" {
			c.Name = o.Name
		}
		if c.Name == "" && serverName != nil {
			c.Name = serverName()
		}
		return c
	})
	if err != nil {
		return err
	}
	printAlerts(out, target, cfg)
	if cfg.Set() {
		fmt.Fprintln(out, "the daemon reads this within seconds; check both addresses from where it runs with: tink helper alerts test")
	}
	return nil
}

// printAlerts says what an alerts file sets, and never the addresses.
func printAlerts(out io.Writer, target helper.Found, cfg alert.Config) {
	fmt.Fprintf(out, "alerts of the helper %s\n", target.Label())
	if !cfg.Set() {
		fmt.Fprintln(out, "  no webhook and no heartbeat address is set: nobody is told when something fails (tink helper alerts set --webhook URL --heartbeat URL)")
		return
	}
	format := "plain text"
	if cfg.Format == alert.FormatJSON {
		format = `JSON ({"text": "..."})`
	}
	if cfg.Webhook != "" {
		fmt.Fprintf(out, "  webhook:    set, %s\n", format)
	} else {
		fmt.Fprintln(out, "  webhook:    not set: no message is sent when something fails")
	}
	if cfg.Heartbeat != "" {
		every := alert.DefaultEvery
		if d, err := time.ParseDuration(cfg.Every); err == nil {
			every = d
		}
		fmt.Fprintf(out, "  heartbeat:  set, pinged every %s\n", shortDuration(every))
	} else {
		fmt.Fprintln(out, "  heartbeat:  not set: a helper that stops is not noticed")
	}
	if cfg.Name != "" {
		fmt.Fprintf(out, "  name:       %q\n", cfg.Name)
	}
}

func newHelperAlertsShowCmd() *cobra.Command {
	var socket, project, name string
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Say which of the two addresses are set, and never what they are",
		Long: `show reads the helper's alerts file and says whether a webhook and a heartbeat address are set, in which format a message is posted and how often
the heartbeat address is asked for. It does not print the addresses: they usually contain a token. Whether messages are getting out is part of the
helper's health: see "tink helper status".`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			server, err := incusapi.Connect(socket)
			if err != nil {
				return fmt.Errorf("connecting to incus: %w", err)
			}
			return runAlertsShow(cmd.OutOrStdout(), &helper.Installer{Server: server}, project, name)
		},
	}
	bindHelperSelector(cmd, &socket, &project, &name)
	return cmd
}

func runAlertsShow(out io.Writer, store alertsStore, project, name string) error {
	cfg, target, err := store.Alerts(project, name)
	if err != nil {
		return err
	}
	printAlerts(out, target, cfg)
	return nil
}

func newHelperAlertsClearCmd() *cobra.Command {
	var socket, project, name string
	var webhook, heartbeat bool
	cmd := &cobra.Command{
		Use:   "clear",
		Short: "Remove the webhook, the heartbeat address, or both",
		Long: `clear removes both addresses, or only the one named with --webhook or --heartbeat. Messages that were waiting to be delivered to a webhook that is
removed are dropped.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			server, err := incusapi.Connect(socket)
			if err != nil {
				return fmt.Errorf("connecting to incus: %w", err)
			}
			return runAlertsClear(cmd.OutOrStdout(), &helper.Installer{Server: server}, project, name, webhook, heartbeat)
		},
	}
	bindHelperSelector(cmd, &socket, &project, &name)
	cmd.Flags().BoolVar(&webhook, "webhook", false, "remove only the webhook")
	cmd.Flags().BoolVar(&heartbeat, "heartbeat", false, "remove only the heartbeat address")
	return cmd
}

// runAlertsClear removes the webhook, the heartbeat address, or (with neither named) both.
func runAlertsClear(out io.Writer, store alertsStore, project, name string, webhook, heartbeat bool) error {
	both := !webhook && !heartbeat
	cfg, target, err := store.SetAlerts(project, name, func(c alert.Config) alert.Config {
		if webhook || both {
			c.Webhook, c.Format = "", ""
		}
		if heartbeat || both {
			c.Heartbeat, c.Every = "", ""
		}
		return c
	})
	if err != nil {
		return err
	}
	printAlerts(out, target, cfg)
	return nil
}

func newHelperAlertsTestCmd() *cobra.Command {
	var socket, project, name string
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Have the helper send a test message and ping the heartbeat address",
		Long: `test runs inside the helper, because that is where the daemon sends from: an address this machine reaches and the helper does not is the mistake it
finds. It posts one message that says it is a test to the webhook, asks for the heartbeat address once, and says which of the two worked. It fails when
either did not, with the reason and without the address.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			server, err := incusapi.Connect(socket)
			if err != nil {
				return fmt.Errorf("connecting to incus: %w", err)
			}
			out, err := (&helper.Installer{Server: server}).TestAlerts(project, name)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), out)
			return nil
		},
	}
	bindHelperSelector(cmd, &socket, &project, &name)
	return cmd
}

// defaultAlertsFile is where the daemon looks for its alerts file when it is not told: beside the Incus client configuration, which in the helper is
// the config volume. It is "" when that directory cannot be found, and then there are no alerts.
func defaultAlertsFile() string {
	conf, err := incusconf.Load()
	if err != nil || conf.ConfigDir == "" {
		return ""
	}
	return filepath.Join(conf.ConfigDir, alert.FileName)
}

func newDaemonTestAlertsCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "test-alerts",
		Short: "Send a test message to the webhook and ping the heartbeat address (what `tink helper alerts test` runs in the helper)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" {
				file = defaultAlertsFile()
			}
			return runDaemonTestAlerts(cmd.OutOrStdout(), file)
		},
	}
	cmd.Flags().StringVar(&file, "alerts", "", "the alerts file (default: "+alert.FileName+" beside the Incus client configuration)")
	return cmd
}

// runDaemonTestAlerts sends the test and says what worked. Its error names which of the two failed and why, never the address.
func runDaemonTestAlerts(out io.Writer, file string) error {
	tried, err := alert.Test(file)
	if err != nil {
		return err
	}
	for _, what := range tried {
		switch what {
		case "webhook":
			fmt.Fprintln(out, "the webhook took the test message")
		case "heartbeat":
			fmt.Fprintln(out, "the heartbeat address answered")
		}
	}
	return nil
}

// alertsLine is the line of `tink helper status` about alerts, from the status document, which holds no address.
func alertsLine(a *alert.Status) string {
	if a == nil || (!a.Webhook && !a.Heartbeat && a.Reason == "") {
		return "none set (tink helper alerts set)"
	}
	var line string
	switch {
	case a.Webhook && a.Heartbeat:
		line = "a webhook and a heartbeat address are set"
	case a.Webhook:
		line = "a webhook is set, no heartbeat address"
	case a.Heartbeat:
		line = "a heartbeat address is set, no webhook"
	default:
		line = a.Reason
	}
	if a.Undelivered > 0 {
		line += fmt.Sprintf("; %d %s waiting", a.Undelivered, pluralWord(a.Undelivered, "message"))
	}
	return line
}

// shortDuration is a duration without its zero parts: 5m, not 5m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func pluralWord(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// daemonNotifier is the notifier `tink daemon run` gives its status loop. A problem is one message however its reason changes, with one exception: the
// reason that says the daemon has stopped trying to start an instance (drift.GaveUp) is said once more, because the first message said it tries again.
func daemonNotifier(path string) *alert.Notifier {
	return &alert.Notifier{Path: path, Final: drift.GaveUp}
}
