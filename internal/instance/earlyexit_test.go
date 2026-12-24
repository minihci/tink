package instance

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// exitFake is a server whose one instance has this status and config, and this console log.
type exitFake struct {
	incus.InstanceServer
	status string
	config map[string]string
	log    string
	logErr error
}

func (f *exitFake) GetInstance(name string) (*api.Instance, string, error) {
	return &api.Instance{Name: name, Status: f.status, InstancePut: api.InstancePut{Config: f.config}}, "", nil
}

func (f *exitFake) GetInstanceConsoleLog(string, *incus.InstanceConsoleLogArgs) (io.ReadCloser, error) {
	if f.logErr != nil {
		return nil, f.logErr
	}
	return io.NopCloser(strings.NewReader(f.log)), nil
}

func TestStillRunningIsNilForARunningInstance(t *testing.T) {
	if err := StillRunning(&exitFake{status: "Running"}, "app", false, 0, nil); err != nil {
		t.Errorf("err = %v", err)
	}
}

// With no redactor given, the values to redact are the instance's own: whoever starts an instance it did not build (the restart after a file) has no
// config at hand, and the console must not print a password for that.
func TestStillRunningRedactsWithTheInstancesOwnConfig(t *testing.T) {
	f := &exitFake{
		status: "Stopped",
		config: map[string]string{"environment.DB_PASSWORD": "hunter2-hunter2", "environment.TZ": "Etc/UTC"},
		log:    "connecting with hunter2-hunter2\nTZ is Etc/UTC\n",
	}
	err := StillRunning(f, "app", false, 0, nil)
	var exited *Exited
	if !errors.As(err, &exited) {
		t.Fatalf("err = %v, want an *Exited", err)
	}
	if exited.Error() != "app stopped straight after it started: the process exited" {
		t.Errorf("the one-line error is %q", exited.Error())
	}
	d := exited.Detail()
	if strings.Contains(d, "hunter2-hunter2") || !strings.Contains(d, "TZ is Etc/UTC") {
		t.Errorf("the detail must redact the secret-looking value and nothing else:\n%s", d)
	}
	if !strings.HasPrefix(d, "app stopped straight after it started (status Stopped); the last lines of its console log:\n  connecting with ") {
		t.Errorf("the detail starts with what happened, then the indented lines:\n%s", d)
	}
}

func TestExplainSaysWhenThereIsNoLog(t *testing.T) {
	got := Explain(&exitFake{logErr: api.StatusErrorf(http.StatusNotFound, "not found")}, "app", "app did not start", nil)
	if len(got) != 1 || got[0] != "app did not start; it has no console log to show" {
		t.Errorf("got %q", got)
	}
}
