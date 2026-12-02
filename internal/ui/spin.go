package ui

import (
	"context"
	"fmt"
	"io"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

// waitWhyMsg is what the wait waits for now.
type waitWhyMsg string

// waitDoneMsg ends the wait.
type waitDoneMsg struct{ err error }

// waitModel is the spinner line while a resource is not ready, as the
// chat's own status line looks (DESIGN.md, Terminal). It leaves no trace.
type waitModel struct {
	subject, why string
	started      time.Time
	spinner      spinner.Model
	styles       Styles
	cancel       context.CancelFunc
	err          error
	done         bool
}

func (m *waitModel) Init() tea.Cmd { return m.spinner.Tick }

func (m *waitModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case waitWhyMsg:
		m.why = string(msg)
	case waitDoneMsg:
		m.err, m.done = msg.err, true
		return m, tea.Quit
	case tea.KeyPressMsg:
		// The wait holds nothing in the cluster, so one Ctrl-C ends it.
		if msg.String() == "ctrl+c" {
			m.cancel()
		}
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *waitModel) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	line := fmt.Sprintf("%s Waiting for %s to become ready: %s · %s",
		m.spinner.View(), Text(m.subject), Text(m.why), time.Since(m.started).Truncate(time.Second))
	return tea.NewView(m.styles.Muted.Render(line))
}

// SpinUntilReady shows "Waiting for SUBJECT to become ready: WHY" with a
// spinner and the elapsed time on errOut while wait runs, and reads Ctrl-C
// from in, which cancels wait's context. wait reports what it waits for.
// The line leaves no trace. Off a styled terminal, wait runs alone.
func SpinUntilReady(ctx context.Context, in io.Reader, errOut io.Writer, subject string, wait func(context.Context, func(string)) error) error {
	if !Styled(errOut) || !IsTerminal(in) {
		return wait(ctx, func(string) {})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	styles := NewStyles(errOut)
	m := &waitModel{subject: subject, why: "asking the cluster", started: time.Now(), cancel: cancel, styles: styles,
		spinner: spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(styles.Muted))}
	p := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(errOut),
		tea.WithoutSignalHandler(), tea.WithColorProfile(colorprofile.ANSI))
	go func() {
		err := wait(ctx, func(why string) { p.Send(waitWhyMsg(why)) })
		p.Send(waitDoneMsg{err})
	}()
	if _, err := p.Run(); err != nil {
		return err
	}
	return m.err
}
