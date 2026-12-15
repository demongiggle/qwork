// Package version defines the tags accepted by release tooling and qwork.
package version

import (
	"cmp"
	"regexp"
	"strconv"
)

type Version struct {
	Series [3]uint64
	RC     uint64 // zero denotes stable
}

var tagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-rc\.([1-9][0-9]*))?$`)

func Parse(tag string) (Version, bool) {
	var v Version
	parts := tagPattern.FindStringSubmatch(tag)
	if parts == nil {
		return v, false
	}
	for i, p := range parts[1:] {
		if p == "" {
			break
		}
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return Version{}, false
		}
		if i == 3 {
			v.RC = n
		} else {
			v.Series[i] = n
		}
	}
	return v, true
}

func (v Version) Compare(w Version) int {
	for i, n := range v.Series {
		if c := cmp.Compare(n, w.Series[i]); c != 0 {
			return c
		}
	}
	if v.RC == 0 && w.RC != 0 {
		return 1
	}
	if w.RC == 0 && v.RC != 0 {
		return -1
	}
	return cmp.Compare(v.RC, w.RC)
}
