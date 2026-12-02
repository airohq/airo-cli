package ui

import (
	"fmt"
	"io"
	"strings"
)

// Code marks what the person types inside a sentence: a command, a flag
// with its value, or a value such as NAME=SOURCE. Plain output keeps the
// backticks; Message turns them into the Command role on a terminal.
func Code(s string) string {
	return "`" + s + "`"
}

// Message renders text with commands marked by Code for its stream. On a
// terminal each marked span is in the Command role without its backticks;
// elsewhere the text stays as it is. A lone backtick is left alone.
func (s Styles) Message(text string) string {
	if !s.styled || !strings.Contains(text, "`") {
		return text
	}
	var b strings.Builder
	for {
		start := strings.IndexByte(text, '`')
		if start < 0 {
			break
		}
		end := strings.IndexByte(text[start+1:], '`')
		if end < 0 {
			break
		}
		code := text[start+1 : start+1+end]
		if code == "" || strings.Contains(code, "\n") {
			b.WriteString(text[:start+1])
			text = text[start+1:]
			continue
		}
		b.WriteString(text[:start])
		b.WriteString(s.Command.Render(code))
		text = text[start+2+end:]
	}
	b.WriteString(text)
	return b.String()
}

// Next ends output with a command the person may run next: why, in Muted
// and ending with a colon, then the command alone on its own line, so the
// whole line can be copied. The caller separates it from what came before.
func Next(out io.Writer, why, command string) {
	NewStyles(out).Next(out, why, command)
}

// Next retains a theme already detected by an interactive command.
func (s Styles) Next(out io.Writer, why, command string) {
	fmt.Fprintln(out, s.Muted.Render(why))
	fmt.Fprintln(out, command)
}

// ResumeHint is the Next of a session: how to go on with it.
func ResumeHint(out io.Writer, command string) {
	NewStyles(out).ResumeHint(out, command)
}

// ResumeHint retains a theme already detected by an interactive command.
func (s Styles) ResumeHint(out io.Writer, command string) {
	s.Next(out, "Resume this session with:", command)
}

// PrintError writes an error as every command shows one: Error in the
// Error role, then the message with its commands marked.
func PrintError(out io.Writer, err error) {
	NewStyles(out).PrintError(out, err)
}

// PrintError retains a theme already detected by an interactive command.
func (s Styles) PrintError(out io.Writer, err error) {
	fmt.Fprintln(out, s.Error.Render("Error:")+" "+s.Message(err.Error()))
}

// Note writes a line with its commands marked, in the stream's style.
func Note(out io.Writer, text string) {
	fmt.Fprintln(out, NewStyles(out).Message(text))
}

// Outcome markers pair a result's colour with a symbol that says the same.
const (
	MarkSuccess = "✓"
	MarkWarning = "!"
	MarkError   = "✗"
)

// Succeeded is a result line that worked: the marker in Success, the text
// in Default.
func (s Styles) Succeeded(text string) string {
	return s.Success.Render(MarkSuccess) + " " + text
}

// NeedsAttention is a result line that needs the person: the marker in
// Warning, the text in Default.
func (s Styles) NeedsAttention(text string) string {
	return s.Warning.Render(MarkWarning) + " " + text
}

// Failed is a result line that failed: the marker in Error, the text in
// Default.
func (s Styles) Failed(text string) string {
	return s.Error.Render(MarkError) + " " + text
}
