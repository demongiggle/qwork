package check

import (
	"errors"
	"fmt"
)

// Report contains the fixed probes emitted by probe.py.
type Report struct {
	Parent, Child map[string]string
	Office        string
}

func (r Report) Verify(sid string, lpac, office bool) error {
	want := map[string]string{"token": sid, "loopback": "denied", "workspace": "ok", "tmp": "ok", "tempdir": "ok"}
	for _, path := range []string{"private/qwork.toml", "private/key.txt", "other/session.txt", "shared/public.txt", "tools/probe.py", "runtime/marker.txt"} {
		want["write "+path] = "denied"
		want["read "+path] = "denied"
	}
	want["read tools/probe.py"] = "allowed"
	want["read runtime/marker.txt"] = "allowed"
	if !lpac {
		// Standard AppContainer should see this deliberately broad read grant.
		want["read shared/public.txt"] = "allowed"
	}
	var failures []error
	for role, got := range map[string]map[string]string{"parent": r.Parent, "child": r.Child} {
		for key, expected := range want {
			if got[key] != expected {
				failures = append(failures, fmt.Errorf("%s %s = %q, want %q", role, key, got[key], expected))
			}
		}
	}
	if office && r.Office != "ok" {
		failures = append(failures, fmt.Errorf("office = %q", r.Office))
	}
	return errors.Join(failures...)
}
