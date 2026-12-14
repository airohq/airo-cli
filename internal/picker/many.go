package picker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/airohq/airo-cli/internal/ui"
)

// Item is a choice with a short note on what it is.
type Item struct {
	Name, Note string
	// Disabled says why the item cannot be chosen, such as "people
	// only". The item stays in the list, so a person sees that it exists
	// and why it is not offered.
	Disabled string
}

// Many lets a person check any number of items, with Space, and confirm
// them with Enter. Enter with nothing checked takes the item under the
// cursor. other, if not empty, is a last row that stands for an answer
// the items do not hold, such as writing one's own; choosing it returns
// other true and no items. Cancelling returns neither.
func Many(ctx context.Context, in io.Reader, out io.Writer, label string, items []Item, other string) (chosen []int, isOther bool, err error) {
	if len(items) == 0 {
		return nil, false, errors.New("no choices available")
	}
	m := &checklist{label: label, items: items, other: other, checked: make([]bool, len(items)), palette: ui.NewPalette(out)}
	if !ui.Styled(out) {
		chosen, isOther, err = m.plain(ctx, bufio.NewReader(in), out)
		if answer := m.answer(chosen, isOther); answer != "" {
			fmt.Fprintf(out, "? %s › %s\n", label, answer)
		}
		return chosen, isOther, err
	}
	_, err = tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out), tea.WithContext(ctx),
		tea.WithColorProfile(m.palette.Profile)).Run()
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	return m.chosen, m.isOther, err
}

type checklist struct {
	label   string
	items   []Item
	other   string
	checked []bool
	cursor  int
	// visible is how many rows the terminal has room for, and top the
	// first of them. Zero shows every row.
	visible, top int
	palette      ui.Palette
	hint         string
	done         bool
	chosen       []int
	isOther      bool
}

// rows counts the items and the other row.
func (m *checklist) rows() int {
	if m.other != "" {
		return len(m.items) + 1
	}
	return len(m.items)
}

func (m *checklist) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, tea.RequestForegroundColor)
}

func (m *checklist) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		m.palette.Profile = msg.Profile
	case tea.BackgroundColorMsg:
		m.palette.Background = msg.Color
	case tea.ForegroundColorMsg:
		m.palette.Foreground = msg.Color
	case tea.WindowSizeMsg:
		// The question, the count, a hint and the keys take four lines.
		// A terminal of fewer than five still gets one row, and loses the
		// question.
		m.visible = max(1, msg.Height-4)
		m.scroll()
	case tea.KeyPressMsg:
		defer m.scroll()
		m.hint = ""
		switch msg.String() {
		case "esc", "ctrl+c", "ctrl+d":
			m.done = true
			return m, tea.Quit
		case "up", "k":
			m.cursor = max(0, m.cursor-1)
		case "down", "j":
			m.cursor = min(m.rows()-1, m.cursor+1)
		case "space", " ", "x":
			if m.cursor < len(m.items) {
				if why := m.items[m.cursor].Disabled; why != "" {
					m.hint = ui.Text(m.items[m.cursor].Name) + " cannot be chosen: " + line(why)
				} else {
					m.checked[m.cursor] = !m.checked[m.cursor]
				}
			} else {
				m.hint = "Enter writes your own; it replaces the checked items"
			}
		case "enter":
			if m.cursor == len(m.items) {
				m.isOther = true
			} else {
				for i, c := range m.checked {
					if c {
						m.chosen = append(m.chosen, i)
					}
				}
				if len(m.chosen) == 0 {
					if why := m.items[m.cursor].Disabled; why != "" {
						m.hint = ui.Text(m.items[m.cursor].Name) + " cannot be chosen: " + line(why)
						return m, nil
					}
					m.chosen = []int{m.cursor}
				}
			}
			m.done = true
			return m, tea.Quit
		}
	}
	return m, nil
}

// window returns the rows to show: all of them, or the part of a list
// longer than the terminal that holds the cursor. A list one row longer
// than the window still fits: its last row takes the line of the count.
func (m *checklist) window() (start, end int) {
	if m.visible <= 0 || m.rows() <= m.visible+1 {
		return 0, m.rows()
	}
	return m.top, m.top + m.visible
}

// scroll moves the window so it holds the cursor.
func (m *checklist) scroll() {
	if m.visible <= 0 {
		return
	}
	m.top = min(m.top, m.cursor)
	m.top = max(m.top, m.cursor-m.visible+1)
	m.top = max(0, min(m.top, m.rows()-m.visible))
}

// answer is the choice as the line after the question shows it.
func (m *checklist) answer(chosen []int, isOther bool) string {
	if isOther {
		return ui.Text(m.other)
	}
	names := make([]string, 0, len(chosen))
	for _, i := range chosen {
		names = append(names, ui.Text(m.items[i].Name))
	}
	return strings.Join(names, ", ")
}

// line is text on one line, so a row of the checklist is one line of the
// terminal whatever its name or note holds.
func line(s string) string {
	return strings.Join(strings.Fields(ui.Text(s)), " ")
}

func (m *checklist) View() tea.View {
	s := m.palette.Styles()
	prompt := s.Accent.Render("?") + " " + m.label
	if m.done {
		answer := m.answer(m.chosen, m.isOther)
		if answer == "" {
			return tea.NewView("")
		}
		return tea.NewView(prompt + " › " + answer)
	}
	width := 0
	for _, it := range m.items {
		width = max(width, len([]rune(line(it.Name))))
	}
	var b strings.Builder
	b.WriteString(prompt)
	start, end := m.window()
	for i, it := range m.items {
		if i < start || i >= end {
			continue
		}
		pointer := " "
		if i == m.cursor {
			pointer = s.Accent.Render("›")
		}
		box := "[ ]"
		if m.checked[i] {
			box = s.Accent.Render("[x]")
		}
		name := line(it.Name)
		note := line(it.Note)
		switch {
		case it.Disabled != "":
			// A dash for the box, and the reason before the note.
			box, name = s.Muted.Render(" - "), s.Muted.Render(name)
			note = strings.TrimSuffix("not available: "+line(it.Disabled)+". "+note, ". ")
		case i == m.cursor:
			name = s.Accent.Render(name)
		}
		pad := strings.Repeat(" ", width-len([]rune(line(it.Name))))
		fmt.Fprintf(&b, "\n%s %s %s%s", pointer, box, name, pad)
		if note != "" {
			fmt.Fprintf(&b, "  %s", s.Muted.Render(note))
		}
	}
	if m.other != "" && end == m.rows() {
		pointer, other := " ", ui.Text(m.other)+"…"
		if m.cursor == len(m.items) {
			pointer, other = s.Accent.Render("›"), s.Accent.Render(other)
		}
		fmt.Fprintf(&b, "\n%s     %s", pointer, other)
	}
	if end-start < m.rows() {
		checked := 0
		for _, c := range m.checked {
			if c {
				checked++
			}
		}
		fmt.Fprintf(&b, "\n  %s", s.Muted.Render(fmt.Sprintf("%d–%d of %d, %d checked", start+1, end, m.rows(), checked)))
	}
	if m.hint != "" {
		fmt.Fprintf(&b, "\n  %s", m.hint)
	}
	fmt.Fprintf(&b, "\n%s", s.Muted.Render("↑/↓ move · Space check · Enter confirm · Esc cancel"))
	return tea.NewView(b.String())
}

// A plain terminal takes the numbers of the chosen rows on one line.
func (m *checklist) plain(ctx context.Context, in *bufio.Reader, out io.Writer) ([]int, bool, error) {
	fmt.Fprintf(out, "? %s\n", m.label)
	for i, it := range m.items {
		if it.Disabled != "" {
			// No number: the row cannot be chosen.
			fmt.Fprintf(out, "  -. %s (not available: %s)\n", ui.Text(it.Name), ui.Text(it.Disabled))
			continue
		}
		fmt.Fprintf(out, "  %d. %s", i+1, ui.Text(it.Name))
		if it.Note != "" {
			fmt.Fprintf(out, " (%s)", ui.Text(it.Note))
		}
		fmt.Fprintln(out)
	}
	if m.other != "" {
		fmt.Fprintf(out, "  %d. %s\n", len(m.items)+1, ui.Text(m.other))
	}
	for {
		fmt.Fprint(out, "  Numbers, separated by commas (q to cancel) › ")
		line, err := ui.ReadLine(ctx, in)
		if errors.Is(err, io.EOF) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		line = strings.TrimSpace(line)
		if line == "q" || line == "\x1b" {
			return nil, false, nil
		}
		chosen, isOther, problem := m.parse(line)
		if problem == "" {
			return chosen, isOther, nil
		}
		fmt.Fprintf(out, "  %s\n", problem)
	}
}

func (m *checklist) parse(line string) ([]int, bool, string) {
	var chosen []int
	isOther := false
	for _, f := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' }) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n > m.rows() {
			return nil, false, fmt.Sprintf("Enter numbers from 1 to %d.", m.rows())
		}
		if n == len(m.items)+1 {
			isOther = true
		} else if why := m.items[n-1].Disabled; why != "" {
			return nil, false, fmt.Sprintf("%s cannot be chosen: %s.", ui.Text(m.items[n-1].Name), ui.Text(why))
		} else if !slices.Contains(chosen, n-1) {
			chosen = append(chosen, n-1)
		}
	}
	switch {
	case isOther && len(chosen) > 0:
		return nil, false, fmt.Sprintf("Choose %d alone, or only the others.", len(m.items)+1)
	case !isOther && len(chosen) == 0:
		return nil, false, "Enter at least one number."
	}
	return chosen, isOther, ""
}
