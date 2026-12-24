package helper

import (
	"fmt"
	"io"
	"strings"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/alert"
	"github.com/minihci/tink/internal/incusapi"
)

// alertsPath is the alerts file in the helper: beside its Incus client configuration, on the config volume, so an upgrade that replaces the instance
// keeps it, and it is as private as the helper's key. The daemon reads it at every look, so a change needs no restart.
const alertsPath = configMount + "/" + alert.FileName

// Alerts reads the helper's alerts file, which holds the two addresses: whoever calls this must not print them. No file is the zero Config.
func (in *Installer) Alerts(project, name string) (alert.Config, Found, error) {
	target, err := in.runningHelper(project, name)
	if err != nil {
		return alert.Config{}, Found{}, err
	}
	cfg, err := readAlerts(in.Server.UseProject(target.Project), target.Name)
	return cfg, target, err
}

func readAlerts(scoped incus.InstanceServer, name string) (alert.Config, error) {
	rc, _, err := scoped.GetInstanceFile(name, alertsPath)
	if incusapi.IsNotFound(err) {
		return alert.Config{}, nil
	}
	if err != nil {
		return alert.Config{}, fmt.Errorf("reading the helper's alerts file: %w", err)
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 1<<16))
	if err != nil {
		return alert.Config{}, fmt.Errorf("reading the helper's alerts file: %w", err)
	}
	return alert.Parse(raw)
}

// SetAlerts changes the helper's alerts file: change is given what the file holds now (nothing, when there is none or it cannot be used) and returns
// what it is to hold. A result that names no address removes the file. The file is written for root only.
func (in *Installer) SetAlerts(project, name string, change func(alert.Config) alert.Config) (alert.Config, Found, error) {
	target, err := in.runningHelper(project, name)
	if err != nil {
		return alert.Config{}, Found{}, err
	}
	scoped := in.Server.UseProject(target.Project)
	now, err := readAlerts(scoped, target.Name)
	if err != nil {
		// a file that cannot be used is replaced, not a reason to refuse the command that fixes it
		now = alert.Config{}
	}
	next := change(now)
	if !next.Set() {
		if err := scoped.DeleteInstanceFile(target.Name, alertsPath); err != nil && !incusapi.IsNotFound(err) {
			return alert.Config{}, Found{}, fmt.Errorf("removing the helper's alerts file: %w", err)
		}
		return alert.Config{}, target, nil
	}
	raw, err := next.Marshal()
	if err != nil {
		return alert.Config{}, Found{}, err
	}
	err = scoped.CreateInstanceFile(target.Name, alertsPath, incus.InstanceFileArgs{Content: strings.NewReader(string(raw)), Type: "file", WriteMode: "overwrite", Mode: 0o600})
	if err != nil {
		return alert.Config{}, Found{}, fmt.Errorf("writing the helper's alerts file: %w", err)
	}
	return next, target, nil
}

// TestAlerts has the helper send a test message and ping the heartbeat address, from where the daemon would: an address that this machine reaches and
// the helper does not is the mistake it finds. It returns what the helper printed, which names no address.
func (in *Installer) TestAlerts(project, name string) (string, error) {
	target, err := in.runningHelper(project, name)
	if err != nil {
		return "", err
	}
	code, out, err := incusapi.ExecWithStdin(in.Server.UseProject(target.Project), target.Name, []string{binaryPath, "daemon", "test-alerts"}, strings.NewReader(""), map[string]string{"HOME": "/root"})
	if err != nil {
		return "", fmt.Errorf("running the test in the helper: %w", err)
	}
	out = strings.TrimSpace(out)
	if code != 0 {
		if strings.Contains(out, "unknown command") {
			return "", fmt.Errorf("the tink in %s is older than alerts: `tink helper upgrade` it first", target.Label())
		}
		return "", fmt.Errorf("%s", out)
	}
	return out, nil
}
