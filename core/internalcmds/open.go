package internalcmds

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jmigpin/editor/core"
	"github.com/jmigpin/editor/core/toolbarparser"
	"github.com/jmigpin/editor/util/iout/iorw"
	"github.com/jmigpin/editor/util/osutil"
	"github.com/jmigpin/editor/util/parseutil"
	"github.com/jmigpin/editor/util/parseutil/reslocparser"
)

func Open(args *core.InternalCmdArgs) error {
	opts, err := parseOpenOptions(args.Part)
	if err != nil {
		return err
	}
	return openRun(args, opts)
}

func OpenFilemanager(args *core.InternalCmdArgs) error {
	path, err := parseOpenFilemanagerPath(args.Part)
	if err != nil {
		return err
	}
	return openFilemanagerPath(args, path)
}

func OpenExternal(args *core.InternalCmdArgs) error {
	path, err := parseOpenExternalPath(args.Part)
	if err != nil {
		return err
	}
	return openExternalPath(args, path)
}

func OpenTerminalExternal(args *core.InternalCmdArgs) error {
	path, _, err := parseOpenTerminalOptions(args.Part, false)
	if err != nil {
		return err
	}
	return openTerminalPath(args, path)
}

func OpenTerminalEmu(args *core.InternalCmdArgs) error {
	path, shellArgs, err := parseOpenTerminalOptions(args.Part, true)
	if err != nil {
		return err
	}
	return openTerminalEmuPath(args, path, shellArgs)
}

func openRun(args *core.InternalCmdArgs, opts *openOptions) error {
	switch {
	case opts.rowMode:
		return openRowPath(args, opts.path, opts.rowForceNew)
	case opts.externalMode:
		return openExternalPath(args, opts.path)
	case opts.filemanagerMode:
		return openFilemanagerPath(args, opts.path)
	case opts.terminalMode:
		return openTerminalPath(args, opts.path)
	case opts.terminalEmuMode:
		return openTerminalEmuPath(args, opts.path, opts.args)
	default:
		return fmt.Errorf("missing open mode")
	}
}

//----------

type openOptions struct {
	rowMode         bool
	rowForceNew     bool
	externalMode    bool
	filemanagerMode bool
	terminalMode    bool
	terminalEmuMode bool
	path            string
	args            []string
}

func parseOpenOptions(part *toolbarparser.Part) (*openOptions, error) {
	fs := flag.NewFlagSet("Open", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Open [-row] [-rowForceNew] <path>")
		fmt.Fprintln(fs.Output(), "Opens a file or directory in an editor row. Relative paths use the active row's directory or the working directory.")
		fmt.Fprintln(fs.Output(), "Deprecated modes remain available for saved commands; -terminalemu treats its first argument as a path and the rest as command arguments.")
		fs.PrintDefaults()
	}
	opts := &openOptions{}
	fs.BoolVar(&opts.rowMode, "row", false, "open a file or directory in an editor row (files may include :line[:column]); reuse an existing row when suitable (default)")
	fs.BoolVar(&opts.rowForceNew, "rowForceNew", false, "always open a new row (only in row mode)")
	fs.BoolVar(&opts.externalMode, "external", false, "deprecated: use OpenExternal [path or URI]")
	fs.BoolVar(&opts.filemanagerMode, "filemanager", false, "deprecated: use OpenFilemanager [path]")
	fs.BoolVar(&opts.terminalMode, "terminal", false, "deprecated: use OpenTerminalExternal -path <path>")
	fs.BoolVar(&opts.terminalEmuMode, "terminalemu", false, "deprecated: use OpenTerminalEmu -path <path> [command args...]")
	if err := fs.Parse(part.ArgsUnquoted()[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			buf := &bytes.Buffer{}
			fs.SetOutput(buf)
			fs.Usage()
			return nil, core.NewHelpRequestError(fs.Name(), buf.String())
		}
		return nil, err
	}

	if err := openValidateModes(opts); err != nil {
		return nil, err
	}

	remaining := fs.Args()
	if opts.rowMode && len(remaining) == 0 {
		return nil, fmt.Errorf("missing filename")
	}

	if opts.terminalEmuMode {
		if len(remaining) > 0 {
			opts.path = remaining[0]
			opts.args = remaining[1:]
		}
	} else {
		opts.path = strings.Join(remaining, " ")
	}
	return opts, nil
}

func parseOpenFilemanagerPath(part *toolbarparser.Part) (string, error) {
	fs := flag.NewFlagSet("OpenFilemanager", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "OpenFilemanager [path]")
		fmt.Fprintln(fs.Output(), "Opens the file manager at the path directory. Without a path, uses the active row's directory or the working directory.")
		fmt.Fprintln(fs.Output(), "Relative paths use the active row's directory or the working directory.")
	}
	if err := parseFlagSetHandleUsageArgs(fs, part.ArgsUnquoted()[1:]); err != nil {
		return "", err
	}
	return strings.Join(fs.Args(), " "), nil
}

func parseOpenExternalPath(part *toolbarparser.Part) (string, error) {
	fs := flag.NewFlagSet("OpenExternal", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "OpenExternal [path or URI]")
		fmt.Fprintln(fs.Output(), "Opens a path or URI with the preferred external application. Without an argument, uses the active row's name.")
		fmt.Fprintln(fs.Output(), "Relative paths use the active row's directory or the working directory.")
	}
	if err := parseFlagSetHandleUsageArgs(fs, part.ArgsUnquoted()[1:]); err != nil {
		return "", err
	}
	return strings.Join(fs.Args(), " "), nil
}

func parseOpenTerminalOptions(part *toolbarparser.Part, emu bool) (string, []string, error) {
	name := part.ArgsUnquoted()[0]
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("path", "", "directory or file path; defaults to the active row's directory or the working directory")
	fs.Usage = func() {
		if emu {
			fmt.Fprintf(fs.Output(), "%s [-path path] [command args...]\n", name)
		} else {
			fmt.Fprintf(fs.Output(), "%s [-path path]\n", name)
		}
		fmt.Fprintln(fs.Output(), "If path names a file, opens its directory. Relative paths use the active row's directory or the working directory.")
		fs.PrintDefaults()
	}
	if err := parseFlagSetHandleUsageArgs(fs, part.ArgsUnquoted()[1:]); err != nil {
		return "", nil, err
	}
	if !emu && len(fs.Args()) > 0 {
		return "", nil, fmt.Errorf("%s: unexpected command arguments", name)
	}
	return *path, fs.Args(), nil
}

func openValidateModes(opts *openOptions) error {
	selectedModes := 0
	for _, mode := range []bool{
		opts.rowMode,
		opts.externalMode,
		opts.filemanagerMode,
		opts.terminalMode,
		opts.terminalEmuMode,
	} {
		if mode {
			selectedModes++
		}
	}
	if selectedModes > 1 {
		return fmt.Errorf("multiple open modes")
	}
	if selectedModes == 0 {
		opts.rowMode = true
	}
	if opts.rowForceNew && !opts.rowMode {
		return fmt.Errorf("-rowForceNew is only supported in row mode")
	}
	return nil
}

//----------

func openRowPath(args *core.InternalCmdArgs, path string, forceNew bool) error {
	if path == "" {
		return fmt.Errorf("missing filename")
	}

	dir, err := openCurrentDirOrWd(args)
	if err != nil {
		return err
	}

	filePos := openFilePos(path)
	filePos.Filename = args.Ed.HomeVars.Decode(filePos.Filename)

	filename, fi, ok := core.FindFileInfo(filePos.Filename, dir)
	if !ok {
		return fmt.Errorf("fileinfo not found: %q", filePos.Filename)
	}
	filePos.Filename = filename

	rowPos := args.Ed.GoodRowPos()
	erow, hasERow := args.ERow()
	if hasERow {
		rowPos = erow.Row.PosBelow()
		if erow.Info.IsDir() && !fi.IsDir() {
			rowPos = args.Ed.GoodRowPosFrom(erow)
		}
	}

	conf := &core.OpenFileERowConfig{
		FilePos:               filePos,
		RowPos:                rowPos,
		ForceNew:              forceNew,
		FlashVisibleOffsets:   true,
		NewIfNotExistent:      true,
		NewIfOffsetNotVisible: true,
		PreferedERow:          erow,
	}
	core.OpenFileERow(args.Ed, conf)
	return nil
}

func openExternalPath(args *core.InternalCmdArgs, path string) error {
	var err error
	path, err = openPathOrCurrentRowName(args, path)
	if err != nil {
		return err
	}
	if osutil.IsKnownURI(path) {
		return osutil.OpenExternal(path)
	}
	filename, _, err := openResolvedPath(args, path)
	if err != nil {
		return err
	}
	return osutil.OpenExternal(filename)
}

func openFilemanagerPath(args *core.InternalCmdArgs, path string) error {
	var err error
	path, err = openPathOrCurrentDir(args, path)
	if err != nil {
		return err
	}

	filename, _, err := openResolvedPath(args, path)
	if err != nil {
		return err
	}
	return osutil.OpenFilemanager(filename)
}

func openTerminalPath(args *core.InternalCmdArgs, path string) error {
	var err error
	path, err = openPathOrCurrentDir(args, path)
	if err != nil {
		return err
	}

	filename, fi, err := openResolvedPath(args, path)
	if err != nil {
		return err
	}
	return osutil.OpenTerminal(openDirname(filename, fi))
}

func openTerminalEmuPath(args *core.InternalCmdArgs, path string, shellArgs []string) error {
	var err error
	path, err = openPathOrCurrentDir(args, path)
	if err != nil {
		return err
	}

	filename, fi, err := openResolvedPath(args, path)
	if err != nil {
		return err
	}
	rowPos := args.Ed.GoodRowPos()
	if erow, ok := args.ERow(); ok {
		rowPos = args.Ed.GoodRowPosFrom(erow)
	}
	return core.StartTerminalEmu(args.Ed, openDirname(filename, fi), rowPos, "", shellArgs)
}

func openResolvedPath(args *core.InternalCmdArgs, path string) (string, os.FileInfo, error) {
	filePos := openFilePos(path)
	filePos.Filename = args.Ed.HomeVars.Decode(filePos.Filename)

	dir, err := openCurrentDirOrWd(args)
	if err != nil {
		return "", nil, err
	}

	filename, fi, ok := core.FindFileInfo(filePos.Filename, dir)
	if !ok {
		return "", nil, fmt.Errorf("fileinfo not found: %q", filePos.Filename)
	}
	return filename, fi, nil
}

func openPathOrCurrentRowName(args *core.InternalCmdArgs, path string) (string, error) {
	if path != "" {
		return path, nil
	}

	erow, err := args.ERowOrErr()
	if err != nil {
		return "", err
	}
	if erow.Info.IsSpecial() {
		return "", fmt.Errorf("can't run on special row")
	}
	return erow.Info.Name(), nil
}

func openPathOrCurrentDir(args *core.InternalCmdArgs, path string) (string, error) {
	if path != "" {
		return path, nil
	}
	return openCurrentDirOrWd(args)
}

func openCurrentDirOrWd(args *core.InternalCmdArgs) (string, error) {
	erow, ok := args.ERow()
	if ok && !erow.Info.IsSpecial() {
		return erow.Info.Dir(), nil
	}
	return os.Getwd()
}

func openDirname(filename string, fi os.FileInfo) string {
	if fi.IsDir() {
		return filename
	}
	return filepath.Dir(filename)
}

func openFilePos(s string) *parseutil.FilePos {
	rd := iorw.NewStringReaderAt(s)
	rl, err := reslocparser.ParseResLoc2(rd, len(s))
	if err == nil && rl.Pos == 0 && rl.End == len(s) {
		fp := reslocparser.ResLocToFilePos(rl)
		fp.Filename = parseutil.RemoveFilenameEscapes(fp.Filename, rl.Escape, rl.PathSep)
		return fp
	}

	filename := parseutil.RemoveFilenameEscapes(s, osutil.EscapeRune, os.PathSeparator)
	return &parseutil.FilePos{
		Filename: filename,
		Offset:   -1,
	}
}
