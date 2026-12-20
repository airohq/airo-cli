package agent

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/airohq/airo-cli/internal/ui"
)

type attachment struct {
	name, mediaType string
	data            []byte
}

func readAttachments(paths []string) ([]attachment, error) {
	var files []attachment
	for _, path := range paths {
		f, err := readAttachment(path)
		if err != nil {
			return nil, fmt.Errorf("attach %q: %w", path, err)
		}
		files = append(files, f)
	}
	return files, nil
}

func readAttachment(path string) (attachment, error) {
	info, err := os.Stat(path)
	if err != nil {
		return attachment{}, err
	}
	if !info.Mode().IsRegular() {
		return attachment{}, errors.New("choose a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return attachment{}, err
	}
	mediaType := mime.TypeByExtension(filepath.Ext(path))
	if mediaType == "" {
		mediaType = http.DetectContentType(data)
	}
	mediaType, _, _ = mime.ParseMediaType(mediaType)
	return attachment{filepath.Base(path), mediaType, data}, nil
}

func fileLabel(name string) string {
	return "[" + strings.Join(strings.Fields(ui.Text(name)), " ") + "]"
}

func fileLabels(files []attachment) string {
	var labels []string
	for _, f := range files {
		labels = append(labels, fileLabel(f.name))
	}
	return strings.Join(labels, " ")
}

func localFileURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || !filepath.IsAbs(u.Path) || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("choose a local file")
	}
	return u.Path, nil
}

// Terminals often quote dropped paths or escape spaces. Never run shell input.
func droppedPath(line string) (string, error) {
	path := strings.TrimSpace(line)
	if len(path) > 1 && (path[0] == '\'' || path[0] == '"') && path[len(path)-1] == path[0] {
		path = path[1 : len(path)-1]
	} else {
		path = strings.ReplaceAll(path, `\ `, " ")
	}
	if strings.HasPrefix(path, "file://") {
		return localFileURL(path)
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	}
	if path == "" {
		return "", errors.New("type or drop a file path on the last line, then press Ctrl-F")
	}
	return path, nil
}

type pasteResult struct {
	id    int
	files []attachment
	text  string
	err   error
}

func pasteClipboard(ctx context.Context) pasteResult {
	paths, image, text, err := clipboardContents(ctx)
	if err != nil {
		return pasteResult{err: err}
	}
	if len(paths) > 0 {
		files, err := readAttachments(paths)
		return pasteResult{files: files, err: err}
	}
	if len(image) > 0 {
		return pasteResult{files: []attachment{{"clipboard.png", "image/png", image}}}
	}
	if text == "" {
		return pasteResult{err: errors.New("clipboard has no files, image or text")}
	}
	return pasteResult{text: text}
}
