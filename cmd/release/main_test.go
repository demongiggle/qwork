package main

import "testing"

func TestValidate(t *testing.T) {
	tags := []string{"unrelated", "v0.4.0-rc.2", "v0.3.0", "v0.4.0-rc.1"}
	for _, tag := range []string{"v0.4.0-rc.3", "v0.4.0", "v0.5.0-rc.1"} {
		if err := validate(tag, tags); err != nil {
			t.Error(err)
		}
	}
	for _, tag := range []string{"v0.4.0-rc.2", "v0.4.0-rc.4", "v0.3.1", "v0.5.0-rc.2", "v1.0.0-beta"} {
		if validate(tag, tags) == nil {
			t.Errorf("accepted %s", tag)
		}
	}
}
