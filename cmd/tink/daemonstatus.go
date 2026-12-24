package main

import (
	"errors"
	"fmt"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/incusapi"
)

// statusTarget is where `tink daemon run` publishes its status document: a custom volume's config (the helper's default, because a
// volume has no devices, so the right to edit one is not a route to root) or, for a helper installed before there was a status volume,
// the config of an instance. Neither means the daemon publishes nothing.
type statusTarget struct {
	Instance string // --status-instance
	Volume   string // --status-volume
	Pool     string // --status-pool
	Project  string // --status-project: of the instance, or of the volume
	// PoolGiven says --status-pool was given, so that it can be refused without --status-volume (its default is not "given").
	PoolGiven bool
}

// validate refuses the combinations that would publish in two places, or name a pool for no volume.
func (t statusTarget) validate() error {
	if t.Instance != "" && t.Volume != "" {
		return errors.New("--status-instance and --status-volume are two places for the one status document: give one (--status-volume, unless this helper was installed before the status volume existed)")
	}
	if t.PoolGiven && t.Volume == "" {
		return errors.New("--status-pool is the pool of --status-volume, and is meaningless without it")
	}
	return nil
}

// publisher is the publisher for the target, or nil when there is none. The volume form writes the one key and carries every other key
// on the volume through (incusapi.MergeVolumeConfig), and does not write the helper marker: that is on the instance, put there by
// `helper install`, and the helper holds no right to write an instance. Each write, and the one read at startup (Publisher.Load, which seeds the clock of
// the states with what the daemon last said), opens its own connection (connect), so a daemon that
// outlives a restart of Incus publishes again without being restarted.
func (t statusTarget) publisher(connect func() (incus.InstanceServer, error), heartbeat time.Duration) *helper.Publisher {
	switch {
	case t.Volume != "":
		return &helper.Publisher{
			Heartbeat: heartbeat,
			NoMarker:  true,
			Read: func() (string, error) {
				server, err := connect()
				if err != nil {
					return "", err
				}
				return incusapi.VolumeConfigKey(server, t.Project, t.Pool, t.Volume, helper.StatusKey)
			},
			Patch: func(config map[string]string) error {
				server, err := connect()
				if err != nil {
					return err
				}
				return incusapi.MergeVolumeConfig(server, t.Project, t.Pool, t.Volume, config)
			},
		}
	case t.Instance != "":
		return &helper.Publisher{
			Heartbeat: heartbeat,
			Read: func() (string, error) {
				server, err := connect()
				if err != nil {
					return "", err
				}
				return incusapi.InstanceConfigKey(server, t.Project, t.Instance, helper.StatusKey)
			},
			Patch: func(config map[string]string) error {
				server, err := connect()
				if err != nil {
					return err
				}
				return incusapi.PatchInstanceConfig(server, t.Project, t.Instance, config)
			},
		}
	}
	return nil
}

// pauseReader reads the stored pause (helper.PauseKey) from where the status document is kept, which is where `tink daemon pause` writes it: a read of
// an object the daemon already reads, so it needs no further right. It is nil when the daemon publishes nowhere.
func (t statusTarget) pauseReader(connect func() (incus.InstanceServer, error)) func() (string, error) {
	switch {
	case t.Volume != "":
		return func() (string, error) {
			server, err := connect()
			if err != nil {
				return "", err
			}
			return incusapi.VolumeConfigKey(server, t.Project, t.Pool, t.Volume, helper.PauseKey)
		}
	case t.Instance != "":
		return func() (string, error) {
			server, err := connect()
			if err != nil {
				return "", err
			}
			return incusapi.InstanceConfigKey(server, t.Project, t.Instance, helper.PauseKey)
		}
	}
	return nil
}

// driftMode reads --drift: what the daemon does about an object that differs from what was applied to it, and whether it compares at all.
func driftMode(s string) (mode drift.Mode, on bool, err error) {
	switch s {
	case "correct":
		return drift.Correct, true, nil
	case "report":
		return drift.Report, true, nil
	case "off":
		return 0, false, nil
	}
	return 0, false, fmt.Errorf("--drift %q: it is correct, report or off", s)
}

// connectorFor is what opens a connection to Incus on socket (or the remote chosen for this process), as every other command does.
func connectorFor(socket string) func() (incus.InstanceServer, error) {
	return func() (incus.InstanceServer, error) { return incusapi.Connect(socket) }
}
