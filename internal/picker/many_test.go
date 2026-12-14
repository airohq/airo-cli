package picker

import (
	"bufio"
	"bytes"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var events = []Item{{Name: "mention", Note: "Mentions of the app"}, {Name: "thread", Note: "The rest of a thread"}, {Name: "dm", Note: "Direct messages"}}

func key(code rune) tea.KeyPressMsg {
	if code == ' ' {
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	return tea.KeyPressMsg{Code: code}
}

func TestManyChecksWithSpace(t *testing.T) {
	m := &checklist{label: "Events", items: events, other: "Write a custom filter", checked: make([]bool, 3)}
	view := m.View().Content
	for _, want := range []string{"› [ ] mention  Mentions of the app", "  [ ] dm       Direct messages", "      Write a custom filter…", "Space check"} {
		if !strings.Contains(view, want) {
			t.Errorf("view %q lacks %q", view, want)
		}
	}
	m.Update(key(' '))
	m.Update(key(tea.KeyDown))
	m.Update(key(tea.KeyDown))
	m.Update(key(' '))
	if view := m.View().Content; !strings.Contains(view, "[x] mention") || !strings.Contains(view, "› [x] dm") {
		t.Fatal(view)
	}
	m.Update(key(tea.KeyEnter))
	if !m.done || !slices.Equal(m.chosen, []int{0, 2}) || m.isOther || m.View().Content != "? Events › mention, dm" {
		t.Fatal(m.chosen, m.View().Content)
	}
}

func TestManyEnterTakesTheCursorWhenNothingIsChecked(t *testing.T) {
	m := &checklist{items: events, checked: make([]bool, 3)}
	m.Update(key(tea.KeyDown))
	m.Update(key(tea.KeyEnter))
	if !slices.Equal(m.chosen, []int{1}) {
		t.Fatal(m.chosen)
	}
}

func TestManyOther(t *testing.T) {
	m := &checklist{label: "Events", items: events, other: "Write a custom filter", checked: make([]bool, 3)}
	m.Update(key(' '))
	for range 5 {
		m.Update(key(tea.KeyDown))
	}
	if !strings.Contains(m.View().Content, "›     Write a custom filter…") {
		t.Fatal(m.View().Content)
	}
	m.Update(key(tea.KeyEnter))
	if !m.isOther || m.chosen != nil || m.View().Content != "? Events › Write a custom filter" {
		t.Fatal(m.chosen, m.View().Content)
	}
}

// A disabled item is shown with its reason, and neither Space nor Enter
// takes it.
func TestManyDisabledItemCannotBeChosen(t *testing.T) {
	items := []Item{{Name: "github", Note: "all tools"}, {Name: "slack", Note: "all tools", Disabled: "people only"}}
	m := &checklist{label: "MCPs", items: items, checked: make([]bool, 2)}
	if view := m.View().Content; !strings.Contains(view, "   -  slack   not available: people only. all tools") {
		t.Fatal(view)
	}
	m.Update(key(tea.KeyDown))
	m.Update(key(' '))
	if m.checked[1] || !strings.Contains(m.View().Content, "slack cannot be chosen: people only") {
		t.Fatal(m.checked, m.View().Content)
	}
	m.Update(key(tea.KeyEnter))
	if m.done || m.chosen != nil {
		t.Fatal("Enter took a disabled item", m.chosen)
	}
	m.Update(key(tea.KeyUp))
	m.Update(key(tea.KeyEnter))
	if !m.done || !slices.Equal(m.chosen, []int{0}) {
		t.Fatal(m.chosen)
	}

	var out bytes.Buffer
	p := &checklist{label: "MCPs", items: items, checked: make([]bool, 2)}
	chosen, _, err := p.plain(t.Context(), bufio.NewReader(strings.NewReader("1,2\n1\n")), &out)
	if err != nil || !slices.Equal(chosen, []int{0}) {
		t.Fatal(chosen, err)
	}
	for _, want := range []string{"  1. github (all tools)\n", "  -. slack (not available: people only)\n", "slack cannot be chosen: people only."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("plain %q lacks %q", out.String(), want)
		}
	}
}

// A list longer than the terminal shows the part that holds the cursor.
func TestManyScrollsALongList(t *testing.T) {
	m := &checklist{label: "Events", items: events, other: "Write a custom filter", checked: make([]bool, 3)}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 6})
	view := m.View().Content
	if !strings.Contains(view, "› [ ] mention") || !strings.Contains(view, "thread") || strings.Contains(view, "dm") ||
		strings.Contains(view, "Write a custom filter") || !strings.Contains(view, "1–2 of 4, 0 checked") {
		t.Fatal(view)
	}
	if lines := strings.Count(view, "\n") + 1; lines > 6 {
		t.Fatalf("%d lines on a terminal of 6: %q", lines, view)
	}
	m.Update(key(' '))
	for range 3 {
		m.Update(key(tea.KeyDown))
	}
	view = m.View().Content
	if strings.Contains(view, "mention") || !strings.Contains(view, "[ ] dm") ||
		!strings.Contains(view, "›     Write a custom filter…") || !strings.Contains(view, "3–4 of 4, 1 checked") {
		t.Fatal(view)
	}
	for range 3 {
		m.Update(key(tea.KeyUp))
	}
	if view = m.View().Content; !strings.Contains(view, "› [x] mention") || !strings.Contains(view, "1–2 of 4") {
		t.Fatal(view)
	}
	// A terminal with room shows every row and no count.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	if view = m.View().Content; !strings.Contains(view, "Write a custom filter") || strings.Contains(view, " of 4") {
		t.Fatal(view)
	}
}

// The view is never taller than a terminal of five lines or more, with
// or without the other row, with the hint, and after the terminal shrinks.
func TestManyFitsTheTerminal(t *testing.T) {
	long := []Item{{Name: "a", Note: "first\nsecond"}, {Name: "b"}, {Name: "c"}, {Name: "d"}, {Name: "e"}, {Name: "f"}}
	for _, other := range []string{"", "Write the names"} {
		m := &checklist{label: "Tools", items: long, other: other, checked: make([]bool, len(long))}
		for _, height := range []int{20, 9, 7, 5} {
			m.Update(tea.WindowSizeMsg{Width: 80, Height: height})
			for range len(long) + 1 {
				m.Update(key(' '))
				view := m.View().Content
				if lines := strings.Count(view, "\n") + 1; lines > height {
					t.Fatalf("other %q: %d lines on a terminal of %d: %q", other, lines, height, view)
				}
				if !strings.Contains(view, "›") || !strings.HasPrefix(view, "? Tools") && height >= 5 {
					t.Fatalf("other %q, height %d: the question or the cursor is gone: %q", other, height, view)
				}
				m.Update(key(tea.KeyDown))
			}
			// The cursor is on the last row when the terminal shrinks.
		}
	}
	// A list one row longer than the window shows every row and no count.
	m := &checklist{label: "Tools", items: long, checked: make([]bool, len(long))}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 9})
	if view := m.View().Content; strings.Contains(view, " of 6") || !strings.Contains(view, "[ ] f") || !strings.Contains(view, "first second") {
		t.Fatal(view)
	}
}

func TestManyCancel(t *testing.T) {
	m := &checklist{items: events, checked: make([]bool, 3)}
	m.Update(key(' '))
	m.Update(key(tea.KeyEscape))
	if !m.done || m.chosen != nil || m.View().Content != "" {
		t.Fatal(m.chosen, m.View().Content)
	}
}

func TestPlainMany(t *testing.T) {
	for _, tt := range []struct {
		input   string
		chosen  []int
		isOther bool
	}{
		{"1, 3\n", []int{0, 2}, false},
		{"\n9\n2 2\n", []int{1}, false},
		{"4\n", nil, true},
		{"1,4\n4\n", nil, true},
		{"q\n", nil, false},
		{"", nil, false},
	} {
		var out bytes.Buffer
		chosen, isOther, err := Many(t.Context(), strings.NewReader(tt.input), &out, "Events", events, "Write a custom filter")
		if err != nil || !slices.Equal(chosen, tt.chosen) || isOther != tt.isOther || !strings.Contains(out.String(), "4. Write a custom filter") || strings.Contains(out.String(), "\x1b") {
			t.Errorf("input %q returned %v, %t, %v; output %q", tt.input, chosen, isOther, err, &out)
		}
	}
}
