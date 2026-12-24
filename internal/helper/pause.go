package helper

import (
	"time"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/instant"
)

// The pause.
//
// A person who changes something by hand on purpose (debugging a limit, trying a firewall rule) needs the daemon to leave it for a while. Stopping
// the daemon would do it and would also stop the backups, so there is a pause instead: `tink daemon pause --for 1h` writes one key, PauseKey, holding
// the instant the pause ends, in the place the daemon keeps its status document (its status volume, or its instance for a helper that publishes
// there). The daemon reads it on every pass. While it holds the daemon still compares, reports and copies; what it does not do is write anything back
// or start anything (internal/drift).
//
// The pause ends by itself, on purpose: a pause somebody forgot would quietly switch off what the daemon is for. So a duration is required, there is
// a maximum (MaxPause), and a stored end that is further ahead than the maximum is not a pause at all, so a hand-written far date cannot be a pause
// that never ends. It is not a stamp and not part of any stack; `plan apply` is the operator's own act and does not honour it.
const (
	// PauseKey is the config key of the pause, beside the status document.
	PauseKey = MarkerKey + ".pause"
	// MaxPause is the longest pause.
	MaxPause = 24 * time.Hour
)

// PauseValue is what is stored for a pause that ends at end.
func PauseValue(end time.Time) string { return instant.Format(end) }

// PausedUntil reads a stored pause at now: the instant it ends, and the zero time when there is no pause (nothing stored, a value that is not an
// instant, an end that has passed, or one further ahead than MaxPause).
func PausedUntil(value string, now time.Time) time.Time {
	if value == "" {
		return time.Time{}
	}
	end, err := instant.Parse(value)
	if err != nil || !end.After(now) || end.After(now.Add(MaxPause)) {
		return time.Time{}
	}
	return end
}

// PauseTooLong says a stored pause is an instant further ahead than any pause is: one that PausedUntil ignores for that reason, which the daemon says
// in its log.
func PauseTooLong(value string, now time.Time) bool {
	end, err := instant.Parse(value)
	return err == nil && end.After(now.Add(MaxPause))
}

// PausedUntil is the end of the pause this helper's daemon is under at now, the zero time when it is under none. Find read the key from where the
// helper keeps its status document.
func (f Found) PausedUntil(now time.Time) time.Time { return PausedUntil(f.Config[PauseKey], now) }

// Paused is the end of the pause the document says its daemon read, if it still holds at now.
func (s Status) Paused(now time.Time) time.Time {
	if s.PausedUntil.IsZero() || !s.PausedUntil.After(now) {
		return time.Time{}
	}
	return s.PausedUntil.Time
}

// Pause writes a pause that ends at end for the helper f, where its daemon reads it.
func Pause(s incus.InstanceServer, f Found, end time.Time) error {
	return writePause(s, f, PauseValue(end))
}

// Resume ends the pause of the helper f now, by removing the key.
func Resume(s incus.InstanceServer, f Found) error { return writePause(s, f, "") }

// writePause sets the pause key, or removes it when value is empty, on the helper's status volume or, for a helper that publishes on its instance, on
// the instance.
func writePause(s incus.InstanceServer, f Found, value string) error {
	cfg := map[string]string{PauseKey: value}
	if f.StatusVolume == "" {
		return incusapi.PatchInstanceConfig(s, f.Project, f.Name, cfg)
	}
	pool, volume, err := ParseStatusVolume(f.StatusVolume)
	if err != nil {
		return err
	}
	return incusapi.MergeVolumeConfig(s, f.Project, pool, volume, cfg)
}
