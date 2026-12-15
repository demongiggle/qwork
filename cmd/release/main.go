// Command release validates a proposed release against tags on stdin.
package main

import (
	"bufio"
	"fmt"
	"os"

	"github.com/DemonGiggle/qwork/internal/version"
)

func validate(tag string, tags []string) error {
	next, ok := version.Parse(tag)
	if !ok {
		return fmt.Errorf("invalid release tag %q", tag)
	}
	var lastRC uint64
	for _, old := range tags {
		v, ok := version.Parse(old)
		if !ok {
			continue
		}
		if next.Compare(v) <= 0 {
			return fmt.Errorf("%s must be newer than existing tag %s", tag, old)
		}
		if v.Series == next.Series && v.RC > lastRC {
			lastRC = v.RC
		}
	}
	if next.RC != 0 {
		want := lastRC + 1
		if next.RC != want {
			return fmt.Errorf("expected rc.%d for this series", want)
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: release TAG < previous-tags")
		os.Exit(2)
	}
	var tags []string
	s := bufio.NewScanner(os.Stdin)
	for s.Scan() {
		tags = append(tags, s.Text())
	}
	if err := s.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := validate(os.Args[1], tags); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
