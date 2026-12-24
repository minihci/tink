package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
)

type refresher struct {
	changed bool
	err     error
	calls   int
}

func (r *refresher) Refresh(incus.InstanceServer) (bool, error) {
	r.calls++
	return r.changed, r.err
}

func TestAnApplySaysWhenItRewroteTheDaemonsRulesAndWhenItCouldNot(t *testing.T) {
	var out bytes.Buffer
	keepNarrowingCurrent(&out, nil, &refresher{})
	if out.Len() != 0 {
		t.Errorf("nothing to rewrite, nothing said: %q", out.String())
	}
	keepNarrowingCurrent(&out, nil, &refresher{changed: true})
	if !strings.Contains(out.String(), "narrowed certificate") || !strings.Contains(out.String(), "tink daemon authz plan --rules") {
		t.Errorf("a rewrite is said, with the command that lists the rules: %q", out.String())
	}
	out.Reset()
	keepNarrowingCurrent(&out, nil, &refresher{err: errors.New("not authorized")})
	if got := out.String(); !strings.HasPrefix(got, "warning:") || !strings.Contains(got, "not authorized") || !strings.Contains(got, "tink daemon authz apply") {
		t.Errorf("a failure is a warning that says what to run: %q", got)
	}
}
