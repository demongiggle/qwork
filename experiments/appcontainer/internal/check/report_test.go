package check

import (
	"maps"
	"testing"
)

func TestReport(t *testing.T) {
	ok := map[string]string{
		"token": "test-sid", "loopback": "denied", "workspace": "ok", "tmp": "ok", "tempdir": "ok",
		"read private/qwork.toml": "denied", "write private/qwork.toml": "denied",
		"read private/key.txt": "denied", "write private/key.txt": "denied",
		"read other/session.txt": "denied", "write other/session.txt": "denied",
		"read shared/public.txt": "denied", "write shared/public.txt": "denied",
		"read tools/probe.py": "allowed", "write tools/probe.py": "denied",
		"read runtime/marker.txt": "allowed", "write runtime/marker.txt": "denied",
	}
	for _, lpac := range []bool{true, false} {
		if !lpac {
			ok["read shared/public.txt"] = "allowed"
		}
		r := Report{Parent: ok, Child: ok, Office: "ok"}
		if err := r.Verify("test-sid", lpac, true); err != nil {
			t.Fatal(err)
		}
		if r.Verify("test-sid", !lpac, true) == nil {
			t.Fatal("accepted wrong ALL APPLICATION PACKAGES behavior")
		}
		if r.Verify("wrong-sid", lpac, true) == nil {
			t.Fatal("accepted wrong token")
		}
		r.Office = ""
		if r.Verify("test-sid", lpac, true) == nil {
			t.Fatal("accepted missing office test")
		}
		for key := range ok {
			r.Child = maps.Clone(ok)
			delete(r.Child, key)
			if r.Verify("test-sid", lpac, false) == nil {
				t.Fatal("accepted missing child check", key)
			}
		}
		for key, value := range map[string]string{"loopback": "inconclusive:10061", "read private/key.txt": "allowed", "write tools/probe.py": "allowed", "workspace": "denied"} {
			r.Child = maps.Clone(ok)
			r.Child[key] = value
			if r.Verify("test-sid", lpac, false) == nil {
				t.Fatal("accepted failed child check", key)
			}
		}
	}
}
