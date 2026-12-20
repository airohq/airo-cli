package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestChatFilePrompts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "one, two.pdf")
	data := []byte("%PDF-1.7\x00\xff")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	cmd, _, err := root().Find([]string{"chat"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.ParseFlags([]string{"--file", path, "--file", path, "-r", "ctx-1", "read"}); err != nil {
		t.Fatal(err)
	}
	paths, err := cmd.Flags().GetStringArray("file")
	if err != nil || !slices.Equal(paths, []string{path, path}) {
		t.Fatalf("files %q, %v", paths, err)
	}
	files, err := readAttachments(paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "ctx-1"} {
		s, a, _, _ := talk(t, stream(result(submitted), result(completed)))
		s.id = id
		if err := s.once(t.Context(), "read", files...); err != nil {
			t.Fatal(err)
		}
		requests, _ := a.seen()
		msg := requests[0].Params.Message
		if msg.ContextID != id || len(msg.Parts) != 3 || msg.Parts[0].Text != "read" {
			t.Fatalf("message %+v", msg)
		}
		for _, p := range msg.Parts[1:] {
			if p.Filename != "one, two.pdf" || p.MediaType != "application/pdf" || !bytes.Equal(p.Raw, data) {
				t.Errorf("part %+v", p)
			}
		}
	}
	for _, bad := range []string{dir, filepath.Join(dir, "missing")} {
		if got, err := readAttachments([]string{path, bad}); err == nil || len(got) != 0 {
			t.Errorf("allowed partial send: %v %v", got, err)
		}
	}
}

func TestDraftAttachments(t *testing.T) {
	m, _ := testChat(t)
	path := filepath.Join(t.TempDir(), "example file.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	m.input.SetValue("summarize\n" + strings.ReplaceAll(path, " ", `\ `))
	press(m, 'f', tea.ModCtrl)
	if m.input.Value() != "summarize" || len(m.files) != 1 || !strings.Contains(m.View().Content, "example file.txt") {
		t.Fatalf("draft %q, files %v, hint %q", m.input.Value(), m.files, m.hint)
	}
	if cmd := press(m, 'v', tea.ModCtrl); cmd == nil {
		t.Fatal("no clipboard read")
	}
	press(m, tea.KeyEnter, 0)
	if m.active {
		t.Fatal("sent before paste finished")
	}
	m.Update(pasteResult{id: m.pasteID, files: []attachment{{name: "clipboard.png"}}})
	var sent []attachment
	m.run = func(_ context.Context, prompt string, files []attachment) { sent = files }
	press(m, tea.KeyEnter, 0)
	if len(sent) != 2 || len(m.files) != 0 || m.history[0] != "summarize" {
		t.Fatal("attachments not scoped to a single turn")
	}
	press(m, 'v', tea.ModCtrl)
	m.Update(pasteResult{id: m.pasteID, files: []attachment{{name: "draft.png"}}})
	press(m, tea.KeyBackspace, 0)
	if len(m.files) != 0 {
		t.Fatal("backspace did not remove attachment")
	}
}

func TestClipboardSelection(t *testing.T) {
	paths, _, _, err := pasteSelection([]string{"image/png", "text/uri-list"}, func(kind string) ([]byte, error) {
		if kind != "text/uri-list" {
			t.Fatal(kind)
		}
		return []byte("# files\r\nfile:///tmp/one%20two\r\nfile:///tmp/b\r\n"), nil
	})
	if err != nil || !slices.Equal(paths, []string{"/tmp/one two", "/tmp/b"}) {
		t.Fatalf("%v %v", paths, err)
	}
	if _, err := localFileURL("file://remote/tmp/file"); err == nil {
		t.Fatal("accepted remote file")
	}
	m, _ := testChat(t)
	press(m, 'v', tea.ModCtrl)
	press(m, 'c', tea.ModCtrl)
	m.Update(pasteResult{id: m.pasteID, files: []attachment{{name: "old"}}})
	if len(m.files) != 0 {
		t.Fatal("cleared paste arrived late")
	}
	press(m, 'v', tea.ModCtrl)
	m.Update(pasteResult{id: m.pasteID, text: "/tmp/file"})
	if m.input.Value() != "/tmp/file" || len(m.files) > 0 {
		t.Fatal("plain text must stay text")
	}
}

func TestHistoryKeepsAttachmentNamesOutOfPrompt(t *testing.T) {
	task := savedTask("task", "2026-11-17T10:00:00Z", "Read this", "Done")
	task.History[0].Parts = append(task.History[0].Parts, wirePart{Filename: "report.pdf", Raw: []byte("file contents")})
	s, _, _ := savedChat(t, 200, func(listParams) listResult { return listResult{Tasks: []wireTask{task}} })
	turns, err := s.history(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m := turns[0].Messages[0]
	if m.Text != "Read this" || m.Transcript() != "[report.pdf]\nRead this" {
		t.Fatalf("history: %+v", m)
	}
}

func TestAttachmentAboveFormerLimit(t *testing.T) {
	const size = 20<<20 + 1
	path := filepath.Join(t.TempDir(), "large.bin")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	files, err := readAttachments([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(files[0].data) != size {
		t.Fatalf("read %d bytes, want %d", len(files[0].data), size)
	}
}
