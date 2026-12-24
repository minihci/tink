package applied

import (
	"strings"
	"testing"
)

// The record also says how an instance was declared to run and whether the resource opts out of correction: the daemon that puts drift back has no
// stack file, so what it needs of the declaration has to be on the object.

func TestTheDeclaredRunStateAndTheOptOutAreInTheRecord(t *testing.T) {
	rec, _ := Build(Input{Config: map[string]string{"limits.cpu": "2"}, Withhold: func(string) bool { return false }, RunState: Stopped, HealNone: "tuned by hand while testing"})
	text := Encode(rec)
	got, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Stopped {
		t.Errorf("state: got %q, want %q", got.State, Stopped)
	}
	if got.Heal == nil || got.Heal.None != "tuned by hand while testing" {
		t.Errorf("heal: got %+v", got.Heal)
	}
	if !got.OptsOut() {
		t.Error("a record with heal.none opts out")
	}
}

func TestARecordThatSaysNeitherEncodesAsItAlwaysDid(t *testing.T) {
	rec, _ := Build(Input{Config: map[string]string{"limits.cpu": "2"}, Withhold: func(string) bool { return false }})
	if text := Encode(rec); strings.Contains(text, "state") || strings.Contains(text, "heal") {
		t.Errorf("a record with no run state and no opt-out must not mention them, so that a record written before they existed is still current: %s", text)
	}
	if rec.OptsOut() {
		t.Error("a record with no heal block does not opt out")
	}
}

// A direction of an ACL that was declared empty ("nothing may come in") is not the same as one that was not declared: the first is a rule list to keep,
// and the record has to say which it was.
func TestAnEmptyDirectionIsRecordedAsEmptyAndAnUndeclaredOneIsNot(t *testing.T) {
	rec, _ := Build(Input{Ingress: []Rule{}, Withhold: func(string) bool { return false }})
	text := Encode(rec)
	if !strings.Contains(text, `"ingress":[]`) || strings.Contains(text, "egress") {
		t.Fatalf("an empty declared direction is written as an empty list and an undeclared one is left out: %s", text)
	}
	got, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ingress == nil {
		t.Error("ingress was declared (empty): it must read back as a list, not as nothing")
	}
	if got.Egress != nil {
		t.Error("egress was not declared: it must read back as nothing")
	}
}
