package achievements

import (
	"fmt"
	"testing"
	"time"
)

func TestFirstUseReplayAndDailyCap(t *testing.T) {
	p := newProgress()
	now := time.Date(2026, 6, 1, 23, 0, 0, 0, time.Local)
	e := Event{"chat", "first"}
	p.apply([]Event{e, e}, now)
	if p.XP != 35 || !p.Unlocked["hello"] || p.apply([]Event{e}, now) {
		t.Fatal("expected triple first use and one milestone", p)
	}
	for i := range 20 {
		p.apply([]Event{{"chat", fmt.Sprint(i)}}, now)
	}
	if p.XP != 70 || p.ChatXP != 50 {
		t.Fatalf("chat daily cap should exclude milestone bonuses: %+v", p)
	}
	p.apply([]Event{{"chat", "next"}}, now.Add(2*time.Hour))
	if p.XP != 75 || p.ChatXP != 5 {
		t.Fatal("new local day", p)
	}
	p.apply([]Event{{"theme", "a"}, {"model", "a"}, {"theme", "b"}, {"model", "b"}}, now)
	if p.XP != 125 || p.view().Features != 3 {
		t.Fatal("preferences should only score once", p)
	}
}

func TestLevelsAndMilestones(t *testing.T) {
	p := newProgress()
	for i, l := range levels {
		p.XP = l.start
		v := p.view()
		if v.Level != i+1 || v.Start != l.start || v.Title != l.title {
			t.Fatal("level boundary", l)
		}
		if i == len(levels)-1 && v.Next != 0 {
			t.Fatal("expected final level")
		}
		if i > 0 {
			p.XP--
			if p.view().Next != l.start || p.view().Level != i {
				t.Fatal("next level", l)
			}
		}
	}
	p = newProgress()
	for i := range 9 {
		p.apply([]Event{{"pdf", fmt.Sprint(i)}}, time.Time{})
	}
	if p.Unlocked["reader"] {
		t.Fatal("early milestone")
	}
	p.apply([]Event{{"docx", "another"}}, time.Time{})
	if !p.Unlocked["reader"] {
		t.Fatal("mixed previews did not count")
	}
	for _, action := range []string{"followup", "nested", "deep"} {
		p.apply([]Event{{action, "branch"}}, time.Time{})
	}
	if !p.Unlocked["depth"] || p.count("followup") != 3 {
		t.Fatal("follow-up depth")
	}
}

func TestEveryMilestoneReachableAndUnique(t *testing.T) {
	p := newProgress()
	for action := range points {
		for i := range 20 {
			p.apply([]Event{{action, fmt.Sprint(i)}}, time.Time{})
		}
	}
	for _, c := range p.view().Cards {
		if !c.Unlocked || c.Progress != c.Target || c.Target < 1 || c.XP <= 0 {
			t.Errorf("invalid or unreachable: %+v", c)
		}
	}
	if len(p.Unlocked) != len(catalog) || p.apply(nil, time.Now()) {
		t.Fatal("expected one award per milestone including completion")
	}
}

func TestHistoryBounded(t *testing.T) {
	p := newProgress()
	var events []Event
	for i := range 3000 {
		events = append(events, Event{"pdf", fmt.Sprint(i)})
	}
	p.apply(events, time.Time{})
	if len(p.Recent) != 2048 || p.apply(events[2999:], time.Time{}) {
		t.Fatal("expected bounded recent keys")
	}
}
