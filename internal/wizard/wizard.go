// Package wizard asks for missing create arguments in the terminal.
package wizard

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/airohq/airo-cli/internal/picker"
	"github.com/airohq/airo-cli/internal/ui"
)

type Wizard struct {
	ctx     context.Context
	in      io.Reader
	out     io.Writer
	lines   *bufio.Reader
	header  string
	palette ui.Palette
}

// New returns nil when input, results or questions are redirected. The
// heading appears only if the command actually needs to ask a question.
func New(cmd *cobra.Command, kind, project string) *Wizard {
	return WithHeader(cmd, fmt.Sprintf("Creating %s in project %s", kind, ui.Text(project)))
}

// WithHeader is New for a task other than creating a resource, such as
// adding a skill to an agent.
func WithHeader(cmd *cobra.Command, header string) *Wizard {
	in, out := cmd.InOrStdin(), cmd.ErrOrStderr()
	if !ui.Interactive(in, cmd.OutOrStdout()) || !ui.IsTerminal(out) {
		return nil
	}
	return &Wizard{ctx: cmd.Context(), in: in, out: out, lines: bufio.NewReader(in),
		header: header, palette: ui.NewPalette(out)}
}

// Plain asks on ordinary lines, as on a terminal without styling, so that
// a test can answer.
func Plain(ctx context.Context, in io.Reader, out io.Writer) *Wizard {
	return &Wizard{ctx: ctx, in: in, out: out, lines: bufio.NewReader(in), palette: ui.NewPalette(out)}
}

var errCanceled = errors.New("creation canceled")

// Canceled says whether the person left a question or a choice, with Esc
// or Ctrl+C. Leaving a choice that answers a question may go back to the
// question rather than end the wizard.
func Canceled(err error) bool {
	return errors.Is(err, errCanceled)
}

func (w *Wizard) begin() {
	if w.header != "" {
		fmt.Fprintln(w.out, w.header)
		fmt.Fprintln(w.out)
		w.header = ""
	}
}

func (w *Wizard) Name(args []string) (string, error) {
	if len(args) == 1 {
		if strings.TrimSpace(args[0]) == "" {
			return "", errors.New("NAME cannot be empty")
		}
		return args[0], nil
	}
	if w == nil {
		return "", errors.New("provide NAME as an argument when running without a terminal")
	}
	return w.Required("Name")
}

func (w *Wizard) Required(label string) (string, error) {
	for {
		answer, err := w.ask(label + " (required)")
		if err != nil || answer != "" {
			return answer, err
		}
		fmt.Fprintln(w.out, "Enter a value.")
	}
}

// Suggested is Required with an answer filled in, to keep with Enter or to
// change, such as a name made from earlier answers.
func (w *Wizard) Suggested(label, suggestion string) (string, error) {
	for {
		answer, err := w.Edit(label, suggestion)
		if err != nil || answer != "" {
			return answer, err
		}
		fmt.Fprintln(w.out, "Enter a value.")
	}
}

// Optional asks a question that an empty answer skips.
func (w *Wizard) Optional(label string) (string, error) {
	return w.ask(label + " (Enter to skip)")
}

// Problem says why an answer did not work, before the question is asked
// again.
func (w *Wizard) Problem(err error) {
	fmt.Fprintln(w.out, w.palette.Styles().Message(err.Error()))
}

// Note shows a result of an answer, such as the version it resolved to.
// It holds no command: Next ends with one.
func (w *Wizard) Note(text string) {
	fmt.Fprintln(w.out, w.palette.Styles().Muted.Render(text))
}

// Next ends the wizard with a command the person may run next, as
// ui.Next does.
func (w *Wizard) Next(why, command string) {
	w.palette.Styles().Next(w.out, why, command)
}

// SpinUntilReady shows the wait for a resource, as ui.SpinUntilReady
// does, on the wizard's terminal.
func (w *Wizard) SpinUntilReady(ctx context.Context, subject string, wait func(context.Context, func(string)) error) error {
	return ui.SpinUntilReady(ctx, w.in, w.out, subject, wait)
}

func (w *Wizard) Confirm(label string, def bool) (bool, error) {
	hint := " (y/N)"
	if def {
		hint = " (Y/n)"
	}
	for {
		answer, err := w.ask(label + hint)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(w.out, "Enter y or n.")
	}
}

// Edit asks with the current value filled in, to keep with Enter or to
// change. On a plain terminal the value shows in brackets, and an empty
// answer keeps it.
func (w *Wizard) Edit(label, current string) (string, error) {
	if !ui.Styled(w.out) {
		w.begin()
		fmt.Fprintf(w.out, "? %s [%s] › ", label, ui.Text(current))
		line, err := w.lines.ReadString('\n')
		if errors.Is(err, io.EOF) {
			return "", errCanceled
		}
		if line = strings.TrimSpace(line); line != "" || err != nil {
			return line, err
		}
		return current, nil
	}
	return w.askWith(label, current)
}

func (w *Wizard) Pick(label string, names []string) (string, error) {
	return w.PickLinked(label, names, nil)
}

// PickCurrent is Pick with names[current] marked as the current choice,
// which Enter keeps.
func (w *Wizard) PickCurrent(label string, names []string, current int) (string, error) {
	w.begin()
	input := w.in
	if !ui.Styled(w.out) {
		input = w.lines
	}
	name, err := picker.One(w.ctx, input, w.out, label, names, current)
	if err == nil && name == "" {
		return "", errCanceled
	}
	return name, err
}

// PickLinked is Pick with a web page for each name, which a click on the
// name opens in a terminal that knows hyperlinks.
func (w *Wizard) PickLinked(label string, names, pages []string) (string, error) {
	w.begin()
	input := w.in
	if !ui.Styled(w.out) {
		input = w.lines
	}
	name, err := picker.Linked(w.ctx, input, w.out, label, names, pages, -1)
	if err == nil && name == "" {
		return "", errCanceled
	}
	return name, err
}

// Option is a choice with a short note on what it is, which the picker
// shows beside the name.
type Option struct {
	Name, Note string
	// Disabled says why PickMany does not let the option be chosen. It is
	// shown in the list all the same.
	Disabled string
}

// label is the option as the picker shows it.
func (o Option) label() string {
	if o.Note == "" {
		return o.Name
	}
	return o.Name + " (" + o.Note + ")"
}

// PickOption is Pick for options with notes, and returns the chosen name.
func (w *Wizard) PickOption(noun string, options []Option) (string, error) {
	labels := make([]string, 0, len(options))
	byLabel := make(map[string]string, len(options))
	for _, o := range options {
		labels = append(labels, o.label())
		byLabel[o.label()] = o.Name
	}
	chosen, err := w.Pick(noun, labels)
	return byLabel[chosen], err
}

// PickMany lets the person check any number of options, and returns their
// names. other, if not empty, is a last row for an answer of their own,
// such as "Write a custom filter"; choosing it returns isOther true.
func (w *Wizard) PickMany(label string, options []Option, other string) (names []string, isOther bool, err error) {
	w.begin()
	input := w.in
	if !ui.Styled(w.out) {
		input = w.lines
	}
	items := make([]picker.Item, 0, len(options))
	for _, o := range options {
		items = append(items, picker.Item{Name: o.Name, Note: o.Note, Disabled: o.Disabled})
	}
	chosen, isOther, err := picker.Many(w.ctx, input, w.out, label, items, other)
	if err != nil {
		return nil, false, err
	}
	if len(chosen) == 0 && !isOther {
		return nil, false, errCanceled
	}
	for _, i := range chosen {
		names = append(names, options[i].Name)
	}
	return names, isOther, nil
}

func (w *Wizard) ask(label string) (string, error) {
	w.begin()
	if !ui.Styled(w.out) {
		fmt.Fprintf(w.out, "? %s › ", label)
		line, err := w.lines.ReadString('\n')
		if errors.Is(err, io.EOF) {
			return "", errCanceled
		}
		return strings.TrimSpace(line), err
	}
	return w.askWith(label, "")
}

// askWith asks on a styled terminal, with value filled in.
func (w *Wizard) askWith(label, value string) (string, error) {
	return w.inputLine(label, value, false)
}

// Secret keeps the value out of both the live question and the final line.
// Each character shows as a star, so that the person sees that a paste
// arrived and how long it is.
func (w *Wizard) Secret(label string) (string, error) {
	return w.inputLine(label+" (hidden)", "", true)
}

func (w *Wizard) inputLine(label, value string, secret bool) (string, error) {
	w.begin()
	m := &question{input: textinput.New(), label: label, palette: w.palette}
	if secret {
		m.input.EchoMode = textinput.EchoPassword
	}
	m.input.Prompt = ""
	m.input.SetValue(value)
	m.input.CursorEnd()
	_, err := tea.NewProgram(m, tea.WithContext(w.ctx), tea.WithInput(w.in), tea.WithOutput(w.out),
		tea.WithColorProfile(w.palette.Profile)).Run()
	w.palette = m.palette
	if err != nil {
		return "", err
	}
	if !m.answered {
		return "", errCanceled
	}
	if secret {
		return m.input.Value(), nil
	}
	return strings.TrimSpace(m.input.Value()), nil
}

// Read theme replies and keystrokes together, as chat does, so the first
// question is editable even in a terminal that never reports its colours.
type question struct {
	input    textinput.Model
	label    string
	palette  ui.Palette
	answered bool
}

func (q *question) Init() tea.Cmd { return tea.Batch(q.input.Focus(), tea.RequestBackgroundColor) }

func (q *question) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		q.palette.Background = msg.Color
	case tea.ColorProfileMsg:
		q.palette.Profile = msg.Profile
	case tea.KeyPressMsg:
		switch msg.String() {
		case "enter":
			q.answered = true
			return q, tea.Quit
		case "ctrl+c", "esc", "ctrl+d":
			return q, tea.Quit
		}
	}
	var cmd tea.Cmd
	q.input, cmd = q.input.Update(msg)
	return q, cmd
}

func (q *question) View() tea.View {
	prefix := q.palette.Styles().Accent.Render("?") + " " + q.label + " › "
	if q.answered && q.input.EchoMode == textinput.EchoPassword {
		return tea.NewView(prefix + strings.Repeat(string(q.input.EchoCharacter), utf8.RuneCountInString(q.input.Value())))
	}
	if q.answered {
		return tea.NewView(prefix + ui.Text(q.input.Value()))
	}
	return tea.NewView(prefix + q.input.View())
}
