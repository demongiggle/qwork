// Package achievements tracks optional, local web UI progress. It has no
// dependencies on chat, file handling, model providers or permissions.
package achievements

import "time"

type Event struct {
	Action string `json:"action"`
	Key    string `json:"key"` // opaque digest of the turn, file or revision
}

// Stable action IDs are also the persisted counter names.
var points = map[string]int{
	"chat": 5, "upload": 5, "drop": 5, "theme": 5, "model": 5,
	"pdf": 10, "xlsx": 10, "docx": 10, "ask": 15, "ask_pdf": 25,
	"web_search": 10, "web_fetch": 10, "followup": 15, "nested": 30, "deep": 30,
	"generate_docx": 30, "edit_docx": 30, "generate_svg": 30,
	"mermaid": 15, "widget": 30, "save": 20, "version": 30, "restore": 30,
	"save_tool": 60, "restore_tool": 30, "publish_pdf": 30, "publish_xlsx": 30,
	"visualize": 60, "report": 60,
}

var levels = []struct {
	start int
	title string
}{
	{0, "Newcomer"}, {100, "Explorer"}, {300, "Apprentice"}, {600, "Practitioner"},
	{1000, "Specialist"}, {1500, "Professional"}, {2200, "Expert"},
	{3200, "Master"}, {4500, "Grandmaster"}, {6000, "Legend"},
}

type milestone struct {
	id, category, title, hint, counter string
	target, bonus                      int
}

// IDs are stable even when wording or qualifying actions change.
var milestones = []milestone{
	{"hello", "Other", "Hello World", "Receive your first reply.", "chat", 1, 20},
	{"courier", "Documents", "Special Delivery", "Send a file with a message.", "upload", 1, 20},
	{"drop", "Documents", "Drop Zone", "Drag a file into chat and send it.", "drop", 1, 20},
	{"reader", "Documents", "Bookworm", "Preview 10 different documents.", "previews", 10, 50},
	{"sheets", "Documents", "Grid Explorer", "Preview an Excel workbook.", "xlsx", 1, 20},
	{"word", "Documents", "Page Turner", "Preview a Word document.", "docx", 1, 20},
	{"pdf", "Documents", "Fine Print", "Preview a PDF.", "pdf", 1, 20},
	{"eye", "Documents", "Eagle Eye", "Use Ask to send a selection from a PDF.", "ask_pdf", 1, 50},
	{"focus", "Documents", "In Focus", "Use Ask on 5 different documents.", "selections", 5, 60},
	{"author", "Documents", "Author", "Generate a Word document.", "generate_docx", 1, 40},
	{"editor", "Documents", "Editor", "Edit 10 different Word documents.", "edit_docx", 10, 80},
	{"publisher", "Documents", "Publisher", "Save a PDF to Vault.", "publish_pdf", 1, 40},
	{"ledger", "Documents", "Bookkeeper", "Save a workbook to Vault.", "publish_xlsx", 1, 40},
	{"archive", "Documents", "Archivist", "Save your first file to Vault.", "save", 1, 30},
	{"collector", "Documents", "Collector", "Save 20 files to Vault.", "save", 20, 100},
	{"revision", "Documents", "Second Draft", "Save a new version in Vault.", "version", 1, 40},
	{"time", "Documents", "Time Traveler", "Restore a previous file version.", "restore", 1, 50},
	{"search", "Analysis", "Scout", "Complete a web search.", "web_search", 1, 20},
	{"sources", "Analysis", "Researcher", "Fetch web pages in 5 replies.", "web_fetch", 5, 50},
	{"vector", "Analysis", "Illustrator", "Create an SVG graphic.", "generate_svg", 1, 40},
	{"diagram", "Analysis", "Flow Designer", "Receive a Mermaid diagram.", "mermaid", 1, 30},
	{"widget", "Analysis", "Interactive", "Receive an interactive widget.", "widget", 1, 40},
	{"analyst", "Analysis", "Data Analyst", "Send a spreadsheet and receive an SVG in the same turn.", "visualize", 1, 100},
	{"report", "Analysis", "Report Builder", "Send a spreadsheet and save a PDF to Vault in the same turn.", "report", 1, 150},
	{"tool", "Tools", "Maker", "Save a reusable tool.", "save_tool", 1, 60},
	{"smith", "Tools", "Toolsmith", "Save 5 distinct tools.", "save_tool", 5, 150},
	{"workshop", "Tools", "Workshop", "Save 10 distinct tools.", "save_tool", 10, 200},
	{"repair", "Tools", "Restorer", "Restore a tool version.", "restore_tool", 1, 50},
	{"branch", "Other", "New Direction", "Get a reply in a follow-up.", "followup", 1, 30},
	{"depth", "Other", "Branch Master", "Reach 3 levels of follow-ups.", "depth", 3, 100},
	{"palette", "Other", "Personal Touch", "Save a different theme.", "theme", 1, 10},
	{"model", "Other", "Switch Gears", "Switch your chat model or provider.", "model", 1, 10},
	{"explore", "Other", "Explorer", "Try 20 different features.", "features", 20, 200},
}

// Evaluate the completion bonus after all individual milestones.
var catalog = append(milestones, milestone{
	"master", "Other", "QWork Master", "Unlock every other achievement.", "earned", len(milestones), 500,
})

type progress struct {
	Version  int             `json:"version"`
	XP       int             `json:"xp"`
	Counts   map[string]int  `json:"counts"`
	Unlocked map[string]bool `json:"unlocked"`
	Recent   []string        `json:"recent"`
	Day      string          `json:"day"`
	ChatXP   int             `json:"chatXP"`
}

func newProgress() progress {
	return progress{Version: 1, Counts: map[string]int{}, Unlocked: map[string]bool{}}
}

func (p *progress) count(name string) int {
	c := p.Counts
	switch name {
	case "features":
		return len(c)
	case "previews":
		return c["pdf"] + c["docx"] + c["xlsx"]
	case "selections":
		return c["ask"] + c["ask_pdf"]
	case "earned":
		earned := 0
		for _, m := range milestones {
			if p.Unlocked[m.id] {
				earned++
			}
		}
		return earned
	case "followup":
		return c["followup"] + c["nested"] + c["deep"]
	case "depth":
		if c["deep"] > 0 {
			return 3
		}
		if c["nested"] > 0 {
			return 2
		}
		return min(1, c["followup"])
	default:
		return c[name]
	}
}

func (p *progress) apply(events []Event, now time.Time) bool {
	changed := false
	seen := make(map[string]bool, len(p.Recent))
	for _, key := range p.Recent {
		seen[key] = true
	}
	for _, e := range events {
		base := points[e.Action]
		key := e.Action + "/" + e.Key
		first := p.Counts[e.Action] == 0
		if base == 0 || seen[key] || (!first && (e.Action == "model" || e.Action == "theme")) {
			continue
		}
		changed = true
		seen[key] = true
		p.Recent = append(p.Recent, key)
		if first {
			base *= 3
		}
		if e.Action == "chat" {
			if day := now.Format(time.DateOnly); p.Day != day {
				p.Day = day
				p.ChatXP = 0
			}
			base = min(base, 50-p.ChatXP)
			p.ChatXP += base
		}
		p.Counts[e.Action]++
		p.XP += base
	}
	const limit = 2048
	if len(p.Recent) > limit {
		p.Recent = p.Recent[len(p.Recent)-limit:]
	}
	for _, m := range catalog {
		if !p.Unlocked[m.id] && p.count(m.counter) >= m.target {
			changed = true
			p.Unlocked[m.id] = true
			p.XP += m.bonus
		}
	}
	return changed
}

type Card struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Title    string `json:"title"`
	Hint     string `json:"hint"`
	XP       int    `json:"xp"`
	Progress int    `json:"progress"`
	Target   int    `json:"target"`
	Unlocked bool   `json:"unlocked"`
}

const donateLevel = 4

func (p progress) donateAvailable() bool {
	return p.XP >= levels[donateLevel-1].start
}

type View struct {
	DonateAvailable bool   `json:"donateAvailable"`
	DonateUnlocked  bool   `json:"donateUnlocked,omitempty"`
	XP              int    `json:"xp"`
	Level           int    `json:"level"`
	Title           string `json:"title"`
	Start           int    `json:"start"`
	Next            int    `json:"next"`
	NextTitle       string `json:"nextTitle"`
	Features        int    `json:"features"`
	Tools           int    `json:"tools"`
	Cards           []Card `json:"cards"`
}

func (p progress) view() View {
	v := View{XP: p.XP, Features: p.count("features"), Tools: p.count("save_tool"), DonateAvailable: p.donateAvailable()}
	for i, l := range levels {
		if p.XP < l.start {
			v.Next = l.start
			v.NextTitle = l.title
			break
		}
		v.Level = i + 1
		v.Title = l.title
		v.Start = l.start
	}
	for _, m := range catalog {
		v.Cards = append(v.Cards, Card{m.id, m.category, m.title, m.hint, m.bonus, min(p.count(m.counter), m.target), m.target, p.Unlocked[m.id]})
	}
	return v
}
