package working

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

func TestAMarkHoldsUntilItsEndAndNoLonger(t *testing.T) {
	cfg := Mark(nil, t0)
	if !Held(cfg, t0) || !Held(cfg, t0.Add(For-time.Second)) {
		t.Error("a mark holds from when it is written until its end")
	}
	if Held(cfg, t0.Add(For)) || Held(cfg, t0.Add(For+time.Minute)) {
		t.Error("a mark ends by itself: a tink that died must not keep the daemon away for ever")
	}
}

func TestNoMarkAnUnreadableOneAndOneTooFarAheadDoNotHold(t *testing.T) {
	if Held(nil, t0) || Held(map[string]string{"user.note": "x"}, t0) {
		t.Error("no mark, nothing held")
	}
	if Held(map[string]string{Key: "soon"}, t0) {
		t.Error("a value that is not an instant is not a mark")
	}
	far := map[string]string{Key: Value(t0.Add(48 * time.Hour))}
	if Held(far, t0) {
		t.Error("a mark further ahead than tink ever writes was not written by tink, and must not hold")
	}
}

func TestMarkAddsTheKeyToACopyAndClearUnsetsIt(t *testing.T) {
	in := map[string]string{"user.note": "x"}
	out := Mark(in, t0)
	if _, changed := in[Key]; changed {
		t.Error("Mark must not change the map it is given")
	}
	if out["user.note"] != "x" || out[Key] == "" {
		t.Errorf("got %v", out)
	}
	if got := Clear(); len(got) != 1 || got[Key] != "" {
		t.Errorf("Clear is the one key with an empty value, which is how Incus unsets a key in a merge: %v", got)
	}
}
