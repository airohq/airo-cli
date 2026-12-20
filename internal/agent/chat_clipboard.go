package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	goruntime "runtime"
	"slices"
	"strings"
	"time"
)

// Read Finder file references before image previews. Use AppKit through JXA
// so the release builds still work without cgo.
const macPasteboard = `
ObjC.import('AppKit')
function run() {
 const board = $.NSPasteboard.generalPasteboard
 const items = board.pasteboardItems
 const paths = []
 for (let i=0; i<items.count; i++) {
   const value = items.objectAtIndex(i).stringForType($.NSPasteboardTypeFileURL)
   if (value && !value.isNil()) paths.push(ObjC.unwrap(value))
 }
 if (paths.length) return JSON.stringify({paths:paths})
 const png = board.dataForType($.NSPasteboardTypePNG)
 if (png && !png.isNil()) return JSON.stringify({png:ObjC.unwrap(png.base64EncodedStringWithOptions(0))})
 const tiff = board.dataForType($.NSPasteboardTypeTIFF)
 if (tiff && !tiff.isNil()) {
   const bitmap = $.NSBitmapImageRep.imageRepWithData(tiff)
   const data = bitmap.representationUsingTypeProperties($.NSBitmapImageFileTypePNG, {})
   return JSON.stringify({png:ObjC.unwrap(data.base64EncodedStringWithOptions(0))})
 }
 return JSON.stringify({text:ObjC.unwrap(board.stringForType($.NSPasteboardTypeString))})
}`

func clipboardContents(ctx context.Context) (paths []string, image []byte, text string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if goruntime.GOOS == "darwin" {
		data, err := clipboardOutput(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", macPasteboard)
		if err != nil {
			return nil, nil, "", err
		}
		var v struct {
			Paths []string
			PNG   []byte
			Text  string
		}
		err = json.Unmarshal(data, &v)
		if err != nil {
			return nil, nil, "", err
		}
		for _, raw := range v.Paths {
			path, err := localFileURL(raw)
			if err != nil {
				return nil, nil, "", err
			}
			paths = append(paths, path)
		}
		return paths, v.PNG, v.Text, nil
	}
	var read func(string) ([]byte, error)
	var targets string
	if _, err := exec.LookPath("wl-paste"); err == nil && os.Getenv("WAYLAND_DISPLAY") != "" {
		targets = "--list-types"
		read = func(kind string) ([]byte, error) {
			if kind == targets {
				return clipboardOutput(ctx, "wl-paste", targets)
			}
			return clipboardOutput(ctx, "wl-paste", "--no-newline", "--type", kind)
		}
	} else if _, err := exec.LookPath("xclip"); err == nil {
		targets = "TARGETS"
		read = func(kind string) ([]byte, error) {
			return clipboardOutput(ctx, "xclip", "-selection", "clipboard", "-out", "-target", kind)
		}
	} else {
		return nil, nil, "", errors.New("clipboard unavailable: install wl-clipboard or xclip, or use Ctrl-F with a path")
	}
	types, err := read(targets)
	if err != nil {
		return nil, nil, "", err
	}
	return pasteSelection(strings.Fields(string(types)), read)
}

func pasteSelection(types []string, read func(string) ([]byte, error)) ([]string, []byte, string, error) {
	for _, kind := range []string{"text/uri-list", "image/png", "text/plain;charset=utf-8", "UTF8_STRING", "text/plain"} {
		if !slices.Contains(types, kind) {
			continue
		}
		data, err := read(kind)
		if err != nil {
			return nil, nil, "", err
		}
		switch kind {
		case "text/uri-list":
			var paths []string
			for line := range strings.SplitSeq(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if !strings.HasPrefix(line, "file:") {
					return nil, nil, string(data), nil
				}
				path, err := localFileURL(line)
				if err != nil {
					return nil, nil, "", err
				}
				paths = append(paths, path)
			}
			return paths, nil, "", nil
		case "image/png":
			return nil, data, "", nil
		default:
			return nil, nil, string(data), nil
		}
	}
	return nil, nil, "", nil
}

func clipboardOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	data, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return nil, errors.New("could not read the clipboard: use Ctrl-F with a path")
	}
	return data, nil
}
