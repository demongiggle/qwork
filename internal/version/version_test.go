package version

import "testing"

func TestOrder(t *testing.T) {
	tags := []string{"v0.0.0-rc.1", "v0.0.0", "v0.4.0-rc.1", "v0.4.0-rc.2", "v0.4.0-rc.10", "v0.4.0", "v0.4.1-rc.1", "v0.10.0", "v1.0.0"}
	for i, a := range tags {
		x, ok := Parse(a)
		if !ok {
			t.Fatal(a)
		}
		for j, b := range tags {
			y, _ := Parse(b)
			if c := x.Compare(y); (c < 0) != (i < j) || (c == 0) != (i == j) {
				t.Errorf("%s vs %s: %d", a, b, c)
			}
		}
	}
	for _, tag := range []string{"", "dev", "v0.1.0-rc", "v0.1.0-rc.0", "v0.1.0-rc.01", "v0.1.0-RC.1", "v0.1.0-rc.1-dirty", "v0.1.0-rc.18446744073709551616"} {
		if _, ok := Parse(tag); ok {
			t.Error(tag)
		}
	}
}
