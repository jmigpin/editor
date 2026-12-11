package internalcmds

import (
	"slices"
	"strings"
	"testing"

	"github.com/jmigpin/editor/core/toolbarparser"
)

func TestOpenFilePos(t *testing.T) {
	tests := []struct {
		src      string
		filename string
		line     int
		column   int
		offset   int
	}{
		{"a/b.txt", "a/b.txt", 0, 0, -1},
		{"a/b.txt:12:3", "a/b.txt", 12, 3, -1},
		{"a file.txt", "a file.txt", 0, 0, -1},
	}

	for _, tt := range tests {
		fp := openFilePos(tt.src)
		if fp.Filename != tt.filename {
			t.Fatalf("%q: filename: got %q, want %q", tt.src, fp.Filename, tt.filename)
		}
		if fp.Line != tt.line {
			t.Fatalf("%q: line: got %d, want %d", tt.src, fp.Line, tt.line)
		}
		if fp.Column != tt.column {
			t.Fatalf("%q: column: got %d, want %d", tt.src, fp.Column, tt.column)
		}
		if fp.Offset != tt.offset {
			t.Fatalf("%q: offset: got %d, want %d", tt.src, fp.Offset, tt.offset)
		}
	}
}

func TestParseOpenOptions(t *testing.T) {
	tests := []struct {
		src             string
		rowMode         bool
		rowForceNew     bool
		externalMode    bool
		filemanagerMode bool
		terminalEmuMode bool
		path            string
		args            []string
	}{
		{src: "Open a/b.txt", rowMode: true, path: "a/b.txt"},
		{src: "Open -rowForceNew a/b.txt", rowMode: true, rowForceNew: true, path: "a/b.txt"},
		{src: "Open -row -rowForceNew a/b.txt", rowMode: true, rowForceNew: true, path: "a/b.txt"},
		{src: "Open -rowForceNew=false a/b.txt", rowMode: true, path: "a/b.txt"},
		{src: "Open -external a/b.txt", externalMode: true, path: "a/b.txt"},
		{src: "Open -external", externalMode: true},
		{src: "Open -filemanager a file.txt", filemanagerMode: true, path: "a file.txt"},
		{src: "Open -filemanager", filemanagerMode: true},
		{src: "Open -terminalemu a/b top -o x", terminalEmuMode: true, path: "a/b", args: []string{"top", "-o", "x"}},
		{src: "Open -terminalemu", terminalEmuMode: true},
	}

	for _, tt := range tests {
		part := parseOpenPart(t, tt.src)
		opts, err := parseOpenOptions(part)
		if err != nil {
			t.Fatalf("%q: %v", tt.src, err)
		}
		if opts.rowMode != tt.rowMode {
			t.Fatalf("%q: row mode: got %v, want %v", tt.src, opts.rowMode, tt.rowMode)
		}
		if opts.rowForceNew != tt.rowForceNew {
			t.Fatalf("%q: rowForceNew: got %v, want %v", tt.src, opts.rowForceNew, tt.rowForceNew)
		}
		if opts.externalMode != tt.externalMode {
			t.Fatalf("%q: external mode: got %v, want %v", tt.src, opts.externalMode, tt.externalMode)
		}
		if opts.filemanagerMode != tt.filemanagerMode {
			t.Fatalf("%q: filemanager mode: got %v, want %v", tt.src, opts.filemanagerMode, tt.filemanagerMode)
		}
		if opts.terminalEmuMode != tt.terminalEmuMode {
			t.Fatalf("%q: terminalemu mode: got %v, want %v", tt.src, opts.terminalEmuMode, tt.terminalEmuMode)
		}
		if opts.path != tt.path {
			t.Fatalf("%q: path: got %q, want %q", tt.src, opts.path, tt.path)
		}
		if len(opts.args) != len(tt.args) {
			t.Fatalf("%q: args: got %v, want %v", tt.src, opts.args, tt.args)
		}
		for i := range opts.args {
			if opts.args[i] != tt.args[i] {
				t.Fatalf("%q: args: got %v, want %v", tt.src, opts.args, tt.args)
			}
		}
	}
}

func TestParseOpenOptionsMultipleModes(t *testing.T) {
	part := parseOpenPart(t, "Open -row -external a/b.txt")
	if _, err := parseOpenOptions(part); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseOpenOptionsRowForceNewRequiresRowMode(t *testing.T) {
	for _, src := range []string{
		"Open -external -rowForceNew a/b.txt",
		"Open -filemanager -rowForceNew a/b.txt",
		"Open -terminal -rowForceNew a/b.txt",
		"Open -terminalemu -rowForceNew a/b.txt",
	} {
		part := parseOpenPart(t, src)
		if _, err := parseOpenOptions(part); err == nil || !strings.Contains(err.Error(), "only supported in row mode") {
			t.Fatalf("%q: got %v, want row mode error", src, err)
		}
	}
}

func TestParseOpenOptionsMissingRowPath(t *testing.T) {
	part := parseOpenPart(t, "Open")
	if _, err := parseOpenOptions(part); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseOpenOptionsHelp(t *testing.T) {
	part := parseOpenPart(t, "Open -h")
	_, err := parseOpenOptions(part)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "deprecated: use OpenExternal [path or URI]") || !strings.Contains(err.Error(), "-rowForceNew") || !strings.Contains(err.Error(), "deprecated: use OpenFilemanager [path]") || !strings.Contains(err.Error(), "deprecated: use OpenTerminalExternal") || !strings.Contains(err.Error(), "deprecated: use OpenTerminalEmu") {
		t.Fatalf("missing usage: %v", err)
	}
}

func TestParseOpenFilemanagerPath(t *testing.T) {
	for _, tt := range []struct{ src, want string }{
		{"OpenFilemanager", ""},
		{"OpenFilemanager a/b", "a/b"},
		{"OpenFilemanager a file.txt", "a file.txt"},
		{"OpenFilemanager \"a file.txt\"", "a file.txt"},
	} {
		path, err := parseOpenFilemanagerPath(parseOpenPart(t, tt.src))
		if err != nil || path != tt.want {
			t.Fatalf("%q: got %q, %v; want %q", tt.src, path, err, tt.want)
		}
	}

	_, err := parseOpenFilemanagerPath(parseOpenPart(t, "OpenFilemanager -h"))
	if err == nil || !strings.Contains(err.Error(), "OpenFilemanager [path]") {
		t.Fatalf("missing usage: %v", err)
	}
}

func TestParseOpenExternalPath(t *testing.T) {
	for _, tt := range []struct{ src, want string }{
		{"OpenExternal", ""},
		{"OpenExternal a/b", "a/b"},
		{"OpenExternal a file.txt", "a file.txt"},
		{"OpenExternal \"a file.txt\"", "a file.txt"},
		{"OpenExternal https://example.com/a", "https://example.com/a"},
	} {
		path, err := parseOpenExternalPath(parseOpenPart(t, tt.src))
		if err != nil || path != tt.want {
			t.Fatalf("%q: got %q, %v; want %q", tt.src, path, err, tt.want)
		}
	}

	_, err := parseOpenExternalPath(parseOpenPart(t, "OpenExternal -h"))
	if err == nil || !strings.Contains(err.Error(), "OpenExternal [path or URI]") {
		t.Fatalf("missing usage: %v", err)
	}
}

func TestParseOpenTerminalOptions(t *testing.T) {
	for _, tt := range []struct {
		src     string
		emu     bool
		path    string
		args    []string
		wantErr bool
	}{
		{src: "OpenTerminalExternal"},
		{src: "OpenTerminal"},
		{src: "OpenTerminalExternal -path /tmp", path: "/tmp"},
		{src: "OpenTerminalExternal -path \"a b\"", path: "a b"},
		{src: "OpenTerminalExternal top", wantErr: true},
		{src: "OpenTerminalEmu", emu: true},
		{src: "OpenTerminalEmu top -o x", emu: true, args: []string{"top", "-o", "x"}},
		{src: "OpenTerminalEmu -path /tmp top", emu: true, path: "/tmp", args: []string{"top"}},
		{src: "OpenTerminalEmu -path \"a b\" -- -cmd", emu: true, path: "a b", args: []string{"-cmd"}},
	} {
		path, cmdArgs, err := parseOpenTerminalOptions(parseOpenPart(t, tt.src), tt.emu)
		if tt.wantErr {
			if err == nil {
				t.Fatalf("%q: expected error", tt.src)
			}
			continue
		}
		if err != nil || path != tt.path || !slices.Equal(cmdArgs, tt.args) {
			t.Fatalf("%q: got %q, %v, %v; want %q, %v", tt.src, path, cmdArgs, err, tt.path, tt.args)
		}
	}

	for _, tt := range []struct {
		name string
		emu  bool
	}{
		{"OpenTerminalExternal", false},
		{"OpenTerminalEmu", true},
	} {
		_, _, err := parseOpenTerminalOptions(parseOpenPart(t, tt.name+" -h"), tt.emu)
		if err == nil || !strings.Contains(err.Error(), tt.name+" [-path path]") {
			t.Fatalf("%s: missing usage: %v", tt.name, err)
		}
	}
}

func parseOpenPart(t *testing.T, s string) *toolbarparser.Part {
	t.Helper()
	data := toolbarparser.Parse(s)
	if len(data.Parts) != 1 {
		t.Fatalf("parts: got %d, want 1", len(data.Parts))
	}
	return data.Parts[0]
}
