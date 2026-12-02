package ui

import (
	"bytes"
	"errors"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// A marked command keeps its backticks in plain output, and on a terminal
// takes the Command role in their place.
func TestMessageMarksCommands(t *testing.T) {
	const text = "delete it with `airo trigger delete a`, or pick another `--name`"
	if got := (Styles{}).Message(text); got != text {
		t.Errorf("plain message = %q, want it unchanged", got)
	}
	styled := Palette{Profile: colorprofile.ANSI}.Styles()
	got := styled.Message(text)
	if want := "delete it with airo trigger delete a, or pick another --name"; ansi.Strip(got) != want {
		t.Errorf("styled message reads %q, want %q", ansi.Strip(got), want)
	}
	if got == ansi.Strip(got) {
		t.Errorf("styled message %q has no style", got)
	}
	for _, odd := range []string{"a lone ` backtick", "an empty `` pair", "no marks"} {
		if got := styled.Message(odd); got != odd {
			t.Errorf("styled %q = %q, want it unchanged", odd, got)
		}
	}
}

// The command the person runs next stands alone on the last line.
func TestNextPutsTheCommandOnItsOwnLine(t *testing.T) {
	var out bytes.Buffer
	Next(&out, "It works once it is ready. See why with:", "airo connection describe acme-slack")
	if want := "It works once it is ready. See why with:\nairo connection describe acme-slack\n"; out.String() != want {
		t.Errorf("Next wrote %q, want %q", out.String(), want)
	}
}

func TestPrintError(t *testing.T) {
	var out bytes.Buffer
	PrintError(&out, errors.New("no account: sign in with `airo login`"))
	if want := "Error: no account: sign in with `airo login`\n"; out.String() != want {
		t.Errorf("PrintError wrote %q, want %q", out.String(), want)
	}
	styled := Palette{Profile: colorprofile.ANSI}.Styles()
	out.Reset()
	styled.PrintError(&out, errors.New("sign in with `airo login`"))
	if want := "Error: sign in with airo login\n"; ansi.Strip(out.String()) != want {
		t.Errorf("styled PrintError reads %q, want %q", ansi.Strip(out.String()), want)
	}
}

func TestOutcomeMarkers(t *testing.T) {
	s := Styles{}
	for got, want := range map[string]string{
		s.Succeeded("ready"):          "✓ ready",
		s.NeedsAttention("not ready"): "! not ready",
		s.Failed("could not create"):  "✗ could not create",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
