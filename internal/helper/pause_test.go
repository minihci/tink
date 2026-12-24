package helper

import (
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/instant"
)

func TestAPauseIsReadOnlyWhileItHoldsAndNeverPastTheMaximum(t *testing.T) {
	if PauseKey != "user.tink.outcome.helper.pause" {
		t.Errorf("the pause sits beside the status document: %s", PauseKey)
	}
	now := t0
	end := now.Add(time.Hour)
	if got := PausedUntil(PauseValue(end), now); !got.Equal(end) {
		t.Errorf("a pause that holds is read with its end: %v", got)
	}
	for name, value := range map[string]string{
		"nothing stored":            "",
		"ended":                     PauseValue(now.Add(-time.Second)),
		"ends now":                  PauseValue(now),
		"not an instant":            "forever",
		"further than the maximum":  PauseValue(now.Add(MaxPause + time.Minute)),
		"a hand-written far future": "2099-01-01T00:00:00Z",
	} {
		if got := PausedUntil(value, now); !got.IsZero() {
			t.Errorf("%s is no pause: %v", name, got)
		}
	}
	if got := PausedUntil(PauseValue(now.Add(MaxPause)), now); got.IsZero() {
		t.Error("the maximum itself is a pause")
	}
}

func TestFindReadsThePauseFromWhereTheStatusDocumentIs(t *testing.T) {
	until := PauseValue(t0.Add(time.Hour))
	var reads []string
	s := volServer{
		all: []api.Instance{
			// the instance's own pause key is not the daemon's: the daemon reads its volume
			helperAt("tink-helper", "helper", "Running", map[string]string{MarkerKey: "1", StatusVolumeKey: "fast/helper-status", PauseKey: "2099-01-01T00:00:00Z"}),
			helperAt("old", "helper", "Running", map[string]string{MarkerKey: "1", PauseKey: until}),
		},
		vols:  map[string]map[string]string{"tink-helper/fast/helper-status": {PauseKey: until}},
		reads: &reads,
	}
	got, err := Find(s)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	for _, f := range got {
		if end := f.PausedUntil(t0); !end.Equal(t0.Add(time.Hour)) {
			t.Errorf("%s: the pause is read from where the helper keeps its document: %v", f.Label(), end)
		}
	}

	s.vols["tink-helper/fast/helper-status"] = map[string]string{}
	got, _ = Find(s)
	for _, f := range got {
		if f.Project == "tink-helper" && !f.PausedUntil(t0).IsZero() {
			t.Error("a pause key left on the instance of a helper with a status volume is not a pause")
		}
	}
}

func TestADocumentSaysThePauseItsDaemonReadAndAReaderDropsOneThatEnded(t *testing.T) {
	st := fresh(func(s *Status) { s.PausedUntil = instant.At(t0.Add(time.Hour)) })
	text, err := Encode(*st)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(text)
	if err != nil || !back.PausedUntil.Equal(t0.Add(time.Hour)) {
		t.Fatalf("paused-until round-trips: %v %v", back.PausedUntil, err)
	}
	if !strings.Contains(text, `"paused-until":`) {
		t.Errorf("the field is paused-until: %s", text)
	}
	if got := back.Paused(t0); !got.Equal(t0.Add(time.Hour)) {
		t.Errorf("a pause that holds: %v", got)
	}
	if got := back.Paused(t0.Add(2 * time.Hour)); !got.IsZero() {
		t.Errorf("a pause that ended is not said again: %v", got)
	}
	plain, _ := Encode(*fresh(nil))
	if strings.Contains(plain, "paused-until") {
		t.Errorf("a daemon that is not paused says nothing about it: %s", plain)
	}
}
