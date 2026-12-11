package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jmigpin/editor/core/fswatcher"
	"github.com/jmigpin/editor/core/lsproto"
	"github.com/jmigpin/editor/core/toolbarparser"
	"github.com/jmigpin/editor/ui"
	"github.com/jmigpin/editor/util/drawutil"
	"github.com/jmigpin/editor/util/fontutil"
	"github.com/jmigpin/editor/util/imageutil"
	"github.com/jmigpin/editor/util/iout/iorw"
	"github.com/jmigpin/editor/util/osutil"
	"github.com/jmigpin/editor/util/uiutil/event"
	"github.com/jmigpin/editor/util/uiutil/widget"
	"golang.org/x/image/font"
)

const editorName = "Editor"

type Editor struct {
	UI                *ui.UI
	HomeVars          *HomeVars
	Watcher           fswatcher.Watcher
	RowReopener       *RowReopener
	GoDebug           *GoDebugManager
	LSProtoMan        *lsproto.Manager
	InlineComplete    *InlineComplete
	Plugins           *Plugins
	EEvents           *EEvents // editor events (used by plugins)
	FsCaseInsensitive bool     // filesystem

	dndh         *DndHandler
	ifbw         *InfoFloatBoxWrap
	erowInfos    map[string]*ERowInfo // use ed.ERowInfo*() to access
	preSaveHooks []*PreSaveHook

	zipSessionsFile bool
	windowTitle     string

	sessionAutoSaver *SessionAutoSaver
}

func RunEditor(opt *Options) error {
	ed := &Editor{}
	ed.erowInfos = map[string]*ERowInfo{}
	ed.ifbw = NewInfoFloatBox(ed)

	// TODO: osx can have a case insensitive filesystem
	ed.FsCaseInsensitive = runtime.GOOS == "windows"

	ed.HomeVars = NewHomeVars()
	ed.RowReopener = NewRowReopener(ed)
	ed.dndh = NewDndHandler(ed)
	ed.GoDebug = NewGoDebugManager(ed)
	ed.InlineComplete = NewInlineComplete(ed)
	ed.EEvents = NewEEvents()

	if err := ed.init(opt); err != nil {
		return err
	}

	go ed.fswatcherEventLoop()
	ed.uiEventLoop() // blocks

	return nil
}

//----------

func (ed *Editor) init(opt *Options) error {
	// fs watcher + gwatcher
	w, err := fswatcher.NewFsnWatcher()
	if err != nil {
		return err
	}
	ed.Watcher = fswatcher.NewGWatcher(w)

	ed.zipSessionsFile = opt.ZipSessionsFile

	if err := ed.setupTheme(opt); err != nil {
		return err
	}

	// user interface
	winOpt := &event.WindowOptions{
		Rect:           image.Rect(0, 0, 600, 400), // default size
		StartMaximized: opt.StartMaximized,
		WMClass:        editorName,
	}
	ui0, err := ui.NewUI(editorName, winOpt)
	if err != nil {
		return err
	}
	ed.UI = ui0
	ed.UI.OnError = ed.Error
	ed.sessionAutoSaver = NewSessionAutoSaver(ed)
	ed.setupUIRoot()

	// TODO: ensure it has the window measure
	ed.EnsureOneColumn()

	// setup plugins
	setupInitialRows := true
	err = ed.setupPlugins(opt)
	if err != nil {
		ed.Error(err)
		setupInitialRows = false
	}

	if setupInitialRows {
		// enqueue setup initial rows to run after UI has window measure
		ed.UI.RunOnUIGoRoutine(func() {
			ed.setupInitialRows(opt)
		})
	}

	ed.initLSProto(opt)
	ed.initPreSaveHooks(opt)

	return nil
}

func (ed *Editor) initLSProto(opt *Options) {
	// language server protocol manager
	ed.LSProtoMan = lsproto.NewManager(ed.Message)
	for _, reg := range opt.LSProtos.regs {
		ed.LSProtoMan.Register(reg)
	}

	// NOTE: argument for not having auto-registration: don't auto add since the lsproto server could have issues, and auto-adding doesn't allow the user to have a choice to using directly some other option (like a plugin)
	// NOTE: unlikely to be using a plugin for golang since gopls is fairly stable now, allow auto registration at least for ".go" if not present

	// auto setup gopls if there is no handler for ".go" files
	_, err := ed.LSProtoMan.LangManager("a.go")
	if err != nil { // no registration exists
		s := lsproto.GoplsRegistration(false, false, false)
		reg, err := lsproto.NewRegistration(s)
		if err != nil {
			panic(err)
		}
		_ = ed.LSProtoMan.Register(reg)
	}
}

func (ed *Editor) initPreSaveHooks(opt *Options) {
	// auto register "goimports" if no entry exists for the "go" language
	found := false
	for _, r := range opt.PreSaveHooks.regs {
		if r.Language == "go" {
			found = true
			break
		}
	}
	if !found {
		exec := osutil.ExecName("goimports")
		opt.PreSaveHooks.MustSet("go,.go," + exec)
	}

	ed.preSaveHooks = opt.PreSaveHooks.regs
}

//----------

func (ed *Editor) Close() {
	ed.flushAndStopSessionAutoSave()
	ed.LSProtoMan.Stop()
	_ = ed.Watcher.Close()
	ed.UI.AppendEvent(&editorCloseEv{})
}

func (ed *Editor) EnqueueNoOpEvent() {
	// no op, allow layout/schedule funcs to run
	ed.UI.RunOnUIGoRoutine(func() {})
}

//----------

func (ed *Editor) uiEventLoop() {
	defer ed.UI.Close()

	for {
		ev := ed.UI.NextEvent()
		switch t := ev.(type) {
		case error:
			log.Println(t) // in case there is no window yet (TODO: detect?)
			ed.Error(t)
		case *editorCloseEv:
			return
		case *event.WindowClose:
			ed.flushAndStopSessionAutoSave()
			return
		case *event.DndPosition:
			ed.dndh.OnPosition(t)
		case *event.DndDrop:
			ed.dndh.OnDrop(t)
		default:
			//if !ed.handleGlobalShortcuts(ev) {
			//	if !ed.UI.HandleEvent(ev) {
			//		log.Printf("uievloop: unhandled event: %#v", ev)
			//	}
			//}
			h1 := ed.handleGlobalShortcuts(ev)
			h2 := ed.UI.HandleEvent(ev)
			if !h1 && !h2 {
				log.Printf("uievloop: unhandled event: %#v", ev)
			}
		}
		ed.UI.LayoutMarkedAndSchedulePaint()
	}
}

//----------

func (ed *Editor) fswatcherEventLoop() {
	for {
		ev := ed.Watcher.NextEvent()
		if ev == nil {
			return
		}
		switch evt := ev.(type) {
		case error:
			ed.Error(evt)
		case *fswatcher.Event:
			ed.handleWatcherEvent(evt)
		}
	}
}

func (ed *Editor) handleWatcherEvent(ev *fswatcher.Event) {
	info, ok := ed.ERowInfo(ev.Name)
	if ok {
		ed.UI.RunOnUIGoRoutine(func() {
			info.UpdateDiskEvent()
		})
	}
}

//----------

func (ed *Editor) Errorf(f string, a ...any) {
	ed.Error(fmt.Errorf(f, a...))
}
func (ed *Editor) Error(err error) {
	var help *HelpRequestError
	if errors.As(err, &help) {
		ed.Message(help.Display())
		return
	}
	ed.Messagef("error: %v", err)
}

func (ed *Editor) Messagef(f string, a ...any) {
	ed.Message(fmt.Sprintf(f, a...))
}

func (ed *Editor) Message(s string) {
	// ensure newline
	if !strings.HasSuffix(s, "\n") {
		s = s + "\n"
	}

	ed.UI.RunOnUIGoRoutine(func() {
		erow := ed.messagesERow()

		// index to make visible, get before append
		ta := erow.Row.TextArea
		index := ta.Len()

		erow.AppendBytesClearHistory([]byte(s))

		// don't count spaces at the end for closer bottom alignment
		u := strings.TrimRightFunc(s, unicode.IsSpace)
		erow.MakeRangeVisibleAndFlash(index, len(u))
	})
}

//----------

func (ed *Editor) messagesERow() *ERow {
	erow, isNew := ExistingERowOrNewBasic(ed, "+Messages")
	if isNew {
		erow.ToolbarSetStrAfterNameClearHistory(" | Clear")
	}
	return erow
}

//----------

func (ed *Editor) ReadERowInfo(name string) *ERowInfo {
	return readERowInfoOrNew(ed, name)
}

func (ed *Editor) ERowInfo(name string) (*ERowInfo, bool) {
	k := ed.ERowInfoKey(name)
	info, ok := ed.erowInfos[k]
	return info, ok
}

func (ed *Editor) ERowInfos() []*ERowInfo {
	// stable list
	keys := []string{}
	for k := range ed.erowInfos {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	u := make([]*ERowInfo, len(ed.erowInfos))
	for i, k := range keys {
		u[i] = ed.erowInfos[k]
	}
	return u
}

func (ed *Editor) ERowInfoKey(name string) string {
	if ed.FsCaseInsensitive {
		return strings.ToLower(name)
	}
	return name
}

func (ed *Editor) SetERowInfo(name string, info *ERowInfo) {
	k := ed.ERowInfoKey(name)
	ed.erowInfos[k] = info
}

func (ed *Editor) DeleteERowInfo(name string) {
	k := ed.ERowInfoKey(name)
	delete(ed.erowInfos, k)
}

//----------

func (ed *Editor) ERows() []*ERow {
	w := []*ERow{}
	for _, info := range ed.ERowInfos() {
		for _, e := range info.ERows {
			w = append(w, e)
		}
	}
	return w
}

//----------

func (ed *Editor) GoodRowPos() *ui.RowPos {
	return ed.UI.GoodRowPos()
}

func (ed *Editor) GoodRowPosFrom(erow *ERow) *ui.RowPos {
	return ed.UI.GoodRowPosFrom(erow.Row)
}

//----------

func (ed *Editor) ActiveERow() (*ERow, bool) {
	for _, e := range ed.ERows() {
		if e.Row.HasState(ui.RowStateActive) {
			return e, true
		}
	}
	return nil, false
}

//----------

func (ed *Editor) setupUIRoot() {
	ed.setupRootToolbar()
	ed.setupRootMenuToolbar()

	// ui.root select annotation
	ed.UI.Root.EvReg.Add(ui.RootSelectAnnotationEventId, func(ev any) {
		rowPos := ed.GoodRowPos()
		ev2 := ev.(*ui.RootSelectAnnotationEvent)
		ed.GoDebug.SelectAnnotation(rowPos, ev2)
	})
}

func (ed *Editor) setupRootToolbar() {
	tb := ed.UI.Root.Toolbar
	setupToolbarCommenting(tb, toolbarVariableScopeRoot)
	// cmd event
	tb.EvReg.Add(ui.TextAreaCmdEventId, func(ev any) {
		InternalOrExternalCmdFromRootTb(ed, tb)
	})
	// on write
	tb.RWEvReg.Add(iorw.RWEvIdWrite, func(ev0 any) {
		ed.updateERowsToolbarsHomeVars()
		ed.UpdateWindowTitle()
		ed.triggerSessionAutoSaveText("root-toolbar")
	})

	s := "Exit | ListSessions | NewColumn | NewRow | ReopenRow | Reload | OpenFilemanager | OpenTerminalExternal | LsprotoCloseAll | Stop"
	tb.SetStrClearHistory(s)
}

func (ed *Editor) setupRootMenuToolbar() {
	tb := ed.UI.Root.MainMenuButton.Toolbar
	setupToolbarCommenting(tb, toolbarVariableScopeMenu)
	// cmd event
	tb.EvReg.Add(ui.TextAreaCmdEventId, func(ev any) {
		InternalOrExternalCmdFromRootTb(ed, tb)
	})
	tb.SetStrClearHistory(ed.defaultMainMenuText())
}

func (ed *Editor) ResetMainMenu() error {
	return ed.UI.Root.MainMenuButton.Toolbar.SetStrClearPos(ed.defaultMainMenuText())
}

func (ed *Editor) defaultMainMenuText() string {
	w := []string{}

	extra := []string{
		"Find -h",
		"FindFiles -h",
		"GoDebug -h", "GoDebug run -h", "GoDebug connect -h",
		"ListDir -h",
		"Open -h",
		"OpenExternal",
		"OpenFilemanager",
		"OpenTerminalExternal",
		"OpenTerminalEmu",
		"Run -h",
		"SaveSession -h",
		"SortTextLines -h",
	}
	w = append(w, extra...)

	last := []string{"Exit", "Version", "Stop", "Clear"}

	hide := []string{
		"CloseColumn", "CloseRow", // not useful in the list
		"CopyFilePosition",                  // alias CopyPosition
		"Find",                              // using -h
		"FindFiles",                         // using -h
		"GoDebug",                           // using -h
		"GoRename",                          // to be removed, old cmd
		"GotoLine",                          // alias GoToLine
		"ListDir",                           // using -h
		"LSProtoCloseAll",                   // alias LsprotoCloseAll
		"LsprotoCallHierarchyIncomingCalls", // alias LsprotoCallers
		"LsprotoCallHierarchyOutgoingCalls", // alias LsprotoCallees
		"Open",                              // using -h
		"OpenExternal",                      // included above
		"OpenFilemanager",                   // included above
		"OpenTerminal",                      // alias OpenTerminalExternal
		"OpenTerminalEmu",                   // included above
		"OpenTerminalExternal",              // included above
		"Run",                               // using -h
		"SaveSession",                       // using -h
	}
	hide = append(hide, last...) // added in last cmds, hide them now

	for _, ic := range InternalCmds {
		if slices.Contains(hide, ic.Name) {
			continue
		}
		w = append(w, ic.Name)
	}

	// simple sorted list
	sort.Slice(w, func(a, b int) bool { return w[a] < w[b] })

	w = append(w, "\n"+strings.Join(last, " | "))

	return strings.Join(w, "\n")
}

//----------

func (ed *Editor) updateERowsToolbarsHomeVars() {
	tb1 := ed.UI.Root.Toolbar.Str()
	ed.HomeVars.ParseToolbarVars([]string{tb1}, ed.FsCaseInsensitive)
	for _, erow := range ed.ERows() {
		erow.UpdateToolbarNameEncoding()
	}
}

//----------

func (ed *Editor) UpdateWindowTitle() {
	title := ed.windowTitleFromRootToolbar()
	if title == ed.windowTitle {
		return
	}
	ed.windowTitle = title

	req := &event.ReqWindowSetName{Name: title}
	if err := ed.UI.Win.Request(req); err != nil {
		ed.Error(err)
	}
}

func (ed *Editor) windowTitleFromRootToolbar() string {
	name := ed.windowTitleNameFromRootToolbar()
	if name == "" {
		name = ed.windowTitleNameFromWd()
	}
	if name == "" {
		return editorName
	}
	return name + " - " + editorName
}

func (ed *Editor) windowTitleNameFromRootToolbar() string {
	tb := ed.UI.Root.Toolbar
	data := toolbarparser.Parse(tb.Str())

	windowTitleName := ""
	saveSessionName := ""
	for _, part := range data.Parts {
		if len(part.Args) == 0 {
			continue
		}
		switch part.Args[0].String() {
		case "WindowTitle":
			if s := part.FromArgUnquotedString(1); s != "" {
				windowTitleName = s
			}
		case "SaveSession":
			if s, ok := saveSessionNameFromPart(part); ok {
				saveSessionName = s
			}
		}
	}
	if windowTitleName != "" {
		return windowTitleName
	}
	return saveSessionName
}

func (ed *Editor) windowTitleNameFromWd() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	s := filepath.Base(wd)
	if s == "." || s == string(filepath.Separator) {
		return ""
	}
	return s
}

//----------

func (ed *Editor) setupInitialRows(opt *Options) {
	if opt.SessionFilename != "" {
		if err := OpenSessionFromFile(ed, opt.SessionFilename); err != nil {
			ed.Error(err)
		}
		return
	}

	if opt.SessionName != "" {
		OpenSessionFromString(ed, opt.SessionName)
		return
	}

	// cmd line filenames to open
	if len(opt.Filenames) > 0 {
		col := ed.UI.Root.Cols.FirstChildColumn()
		for _, filename := range opt.Filenames {
			// try to use absolute path
			u, err := filepath.Abs(filename)
			if err == nil {
				filename = u
			}

			info := ed.ReadERowInfo(filename)
			if len(info.ERows) == 0 {
				rowPos := ui.NewRowPos(col, nil)
				_, err := NewLoadedERow(info, rowPos)
				if err != nil {
					ed.Error(err)
				}
			}
		}
		return
	}

	if opt.StartTerminalEmu {
		dir, err := os.Getwd()
		if err == nil {
			if err := StartTerminalEmu(ed, dir, ed.GoodRowPos(), opt.EmuExec, opt.EmuExecArgs); err != nil {
				ed.Error(err)
			}
		}
		return
	}

	// open current directory
	dir, err := os.Getwd()
	if err == nil {
		// create a second column (one should exist already)
		_ = ed.NewColumn()

		// open directory
		info := ed.ReadERowInfo(dir)
		cols := ed.UI.Root.Cols
		rowPos := ui.NewRowPos(cols.LastChildColumn(), nil)
		_ = NewLoadedERowOrNewBasic(info, rowPos)
	}
}

//----------

func (ed *Editor) setupTheme(opt *Options) error {
	drawutil.WrapLineRune = rune(opt.WrapLineRune)
	drawutil.WrapLineIndentTabs = opt.WrapLineIndentTabs
	drawutil.WrapWordLimit = opt.WrapWordLimit
	drawutil.CursorHalfHit = opt.CursorHalfHit
	if err := ui.SetTextAreaCursor(opt.TextCursor); err != nil {
		return err
	}
	fontutil.TabWidth = opt.TabWidth
	fontutil.CarriageReturnRune = rune(opt.CarriageReturnRune)
	ui.ScrollBarLeft = opt.ScrollBarLeft
	ui.ScrollBarWidth = opt.ScrollBarWidth
	ui.ShadowsOn = opt.Shadows

	// color theme
	if _, ok := ui.ColorThemeCycler.GetIndex(opt.ColorTheme); !ok {
		return fmt.Errorf("unknown color theme: %v\n", opt.ColorTheme)
	}
	ui.ColorThemeCycler.CurName = opt.ColorTheme

	// color comments
	if opt.CommentsColor != 0 {
		ui.TextAreaCommentsColor = imageutil.RgbaFromInt(opt.CommentsColor)
	}

	// color strings
	if opt.StringsColor != 0 {
		ui.TextAreaStringsColor = imageutil.RgbaFromInt(opt.StringsColor)
	}

	toolbarVarFgColor = opt.ToolbarVarFgColor
	toolbarVarBgColor = opt.ToolbarVarBgColor

	// font options
	fopts := &fontutil.DefaultFaceOptions
	fopts.SetDPI(opt.DPI)
	fopts.SetSize(opt.FontSize)
	switch opt.FontHinting {
	case "none":
		fopts.SetHinting(font.HintingNone)
	case "vertical":
		fopts.SetHinting(font.HintingVertical)
	case "full":
		fopts.SetHinting(font.HintingFull)
	default:
		return fmt.Errorf("unknown font hinting: %v\n", opt.FontHinting)
	}

	// font theme
	primary := "regular"
	foundPrimary := false

	for _, s := range opt.Fonts.Fonts {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}

		// internal names
		if _, ok := ui.FontThemeCycler.GetIndex(s); ok {
			if !foundPrimary {
				primary = s
				foundPrimary = true
			}
			continue
		}

		// font filenames
		err := ui.AddUserFont(s)
		if err != nil {
			log.Print(err)
			continue
		}
		if !foundPrimary {
			primary = ui.FontThemeCycler.CurName // AddUserFont sets CurName to the font name
			foundPrimary = true
		}
	}

	ui.FontThemeCycler.CurName = primary

	// fallback fonts
	for _, s := range opt.FallbackFonts.Fonts {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		b, err := os.ReadFile(s)
		if err != nil {
			log.Print(err)
			continue
		}
		f, err := fontutil.FontsMan.Font(b, s)
		if err != nil {
			log.Print(err)
			continue
		}
		fontutil.FontsMan.AddFallbackFont(f)
	}

	return nil
}

//----------

func (ed *Editor) setupPlugins(opt *Options) error {
	ed.Plugins = NewPlugins(ed)
	a := strings.Split(opt.Plugins, ",")
	for _, s := range a {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		err := ed.Plugins.AddPath(s)
		if err != nil {
			return err
		}
	}
	return nil
}

//----------

func (ed *Editor) EnsureOneColumn() {
	if ed.UI.Root.Cols.ColsLayout.Spl.ChildsLen() == 0 {
		_ = ed.NewColumn()
	}
}

func (ed *Editor) NewColumn() *ui.Column {
	col := ed.UI.Root.Cols.NewColumn()
	ed.triggerSessionAutoSaveLayout("column-new")
	col.EvReg.Add(ui.ColumnLayoutChangeEventId, func(ev0 any) {
		ed.triggerSessionAutoSaveLayout("column-layout")
	})
	// close
	col.EvReg.Add(ui.ColumnCloseEventId, func(ev0 any) {
		ed.EnsureOneColumn()
		ed.triggerSessionAutoSaveLayout("column-close")
	})
	return col
}

//----------

func (ed *Editor) handleGlobalShortcuts(ev any) (handled bool) {
	switch t := ev.(type) {
	case *event.WindowInput:
		autoCloseInfo := true

		switch t2 := t.Event.(type) {
		case *event.KeyDown:
			m := t2.Mods.ClearLocks()
			switch {
			case m.IsEmpty():
				switch t2.KeySym {
				case event.KSymEscape:
					ed.UI.Root.ActionMenu.Hide()
					ed.GoDebug.CancelAndClear()
					ed.InlineComplete.CancelAndClear()
					ed.cancelERowInfosCmds()
					ed.cancelERowsContentCmds()
					ed.cancelERowsInternalCmds()
					autoCloseInfo = false
					ed.cancelInfoFloatBox()
					return true
				case event.KSymF1:
					autoCloseInfo = false
					ed.toggleInfoFloatBox()
					return true
				}
			}
		}

		if autoCloseInfo {
			ed.UI.Root.ActionMenu.AutoClose(t.Event, t.Point)
			ed.UI.Root.ContextFloatBox.AutoClose(t.Event, t.Point)
			if !ed.ifbw.ui().Visible() {
				ed.cancelInfoFloatBox()
			}
		}
	}
	return false
}

//----------

// example cmds canceled: openfilename, opensession, ...
func (ed *Editor) cancelERowsContentCmds() {
	for _, erow := range ed.ERows() {
		erow.CancelContentCmd()
	}
}

// example cmds canceled: GoDebug, Lsproto*, ...
func (ed *Editor) cancelERowsInternalCmds() {
	for _, erow := range ed.ERows() {
		erow.CancelInternalCmd()
	}
}

// example cmd canceled: presavehooks (goimports, src formatters, ...)
func (ed *Editor) cancelERowInfosCmds() {
	for _, info := range ed.ERowInfos() {
		info.CancelCmd()
	}
}

//----------

func (ed *Editor) cancelInfoFloatBox() {
	ed.ifbw.Cancel()
	cfb := ed.ifbw.ui()
	cfb.Hide()
}

func (ed *Editor) toggleInfoFloatBox() {
	ed.ifbw.Cancel() // cancel previous run

	// toggle
	cfb := ed.ifbw.ui()
	cfb.Toggle()
	if !cfb.Visible() {
		return
	}

	// showInfoFloatBox

	// find ta/erow under pointer
	ta, ok := cfb.FindTextAreaUnderPointer()
	if !ok {
		cfb.Hide()
		return
	}
	erow, ok := ed.NodeERow(ta)
	if !ok {
		cfb.Hide()
		return
	}

	// show util
	show := func(s string) {
		cfb.TextArea.ClearPos()
		cfb.SetStrClearHistory(s)
		cfb.Show()
	}
	showAsync := func(s string) {
		ed.UI.RunOnUIGoRoutine(func() {
			if cfb.Visible() {
				show(s)
			}
		})
	}

	// initial ui feedback at position
	cfb.SetRefPointToTextAreaCursor(ta)
	show("Loading...")

	ed.RunAsyncBusyCursor(cfb, func() {
		// there is no timeout to complete since the context can be canceled manually

		// context based on erow context
		ctx := ed.ifbw.NewCtx(erow.ctx)

		// plugin autocomplete
		showAsync("Loading plugin...")
		err, handled := ed.Plugins.RunAutoComplete(ctx, cfb)
		if handled {
			if err != nil {
				ed.Error(err)
			}
			return
		}

		// lsproto autocomplete
		filename := ""
		switch ta {
		case erow.Row.TextArea:
			if erow.Info.IsDir() {
				filename = ".editor_directory"
			} else {
				filename = erow.Info.Name()
			}
		case erow.Row.Toolbar.TextArea:
			filename = ".editor_toolbar"
		default:
			showAsync("")
			return
		}
		// handle filename
		lang, err := ed.LSProtoMan.LangManager(filename)
		if err != nil {
			showAsync(err.Error()) // err:"no registration for..."
			return
		}
		// ui feedback while loading
		v := fmt.Sprintf("Loading lsproto(%v)...", lang.Reg.Language)
		showAsync(v)
		// lsproto autocomplete
		s, err := ed.lsprotoManAutoComplete(ctx, ta, erow)
		if err != nil {
			ed.Error(err)
			showAsync("")
			return
		}
		showAsync(s)
	})
}

func (ed *Editor) lsprotoManAutoComplete(ctx context.Context, ta *ui.TextArea, erow *ERow) (string, error) {
	//ta := erow.Row.TextArea
	comps, err := ed.LSProtoMan.TextDocumentCompletionDetailStrings(ctx, erow.Info.Name(), ta.RW(), ta.CursorIndex())
	if err != nil {
		return "", err
	}
	s := "0 results"
	if len(comps) > 0 {
		s = strings.Join(comps, "\n")
	}
	return s, nil
}

//----------

func (ed *Editor) NodeERow(node widget.Node) (*ERow, bool) {
	for p := node.Embed().Parent; p != nil; p = p.Parent {
		if r, ok := p.Wrapper.(*ui.Row); ok {
			for _, erow := range ed.ERows() {
				if r == erow.Row {
					return erow, true
				}
			}
		}
	}
	return nil, false
}

//----------

func (ed *Editor) RunAsyncBusyCursor(node widget.Node, fn func()) {
	ed.RunAsyncBusyCursor2(node, func(done func()) { fn(); done() })
}

// Caller should call done function in the end.
func (ed *Editor) RunAsyncBusyCursor2(node widget.Node, fn func(done func())) {
	set := func(c event.Cursor) {
		ed.UI.RunOnUIGoRoutine(func() {
			node.Embed().Cursor = c
			ed.UI.QueueEmptyWindowInputEvent() // updates cursor tree
		})
	}
	set(event.WaitCursor)
	done := func() {
		set(event.DefaultCursor)
	}
	// launch go routine to allow the UI to update the cursor
	go fn(done)
}

//----------

// setting entries to nil/empty clears the annotations
func (ed *Editor) SetAnnotations(annotator Annotator, ta *ui.TextArea, selIndex int, entries *drawutil.AnnotationGroup) {
	// avoid lockup:
	// godebugstart->inlinecomplete.clear->godebugrestoreannotations
	ed.UI.RunOnUIGoRoutine(func() {
		ed.setAnnotations2(annotator, ta, selIndex, entries)
	})
}
func (ed *Editor) setAnnotations2(annotator Annotator, ta *ui.TextArea, selIndex int, entries *drawutil.AnnotationGroup) {

	restoreGoDebugAnnotations := func() {
		// find erow info from textarea
		for _, erow := range ed.ERows() {
			if erow.Row.TextArea == ta {
				ed.GoDebug.UpdateInfoAnnotations(erow.Info)
			}
		}
	}

	annotation := &Annotation{ta, selIndex, entries}

	switch annotator {
	case AnnotatorGoDebugStart:
		ed.InlineComplete.CancelAndClear()
		annotation.set()
	case AnnotatorGoDebug:
		if ed.InlineComplete.IsOn(ta) {
			return
		}
		annotation.set()
	case AnnotatorInlineComplete:
		annotation.set()
		if !annotation.entries.On() {
			restoreGoDebugAnnotations()
		}
	default:
		panic("todo")
	}
}

func (ed *Editor) AnnotationsOnContentSaved() {
	ed.InlineComplete.CancelAndClear()
}
func (ed *Editor) AnnotationsOnMouseKeyDown() {
	ed.InlineComplete.CancelAndClear()
}
func (ed *Editor) AnnotationsHandled(erow *ERow, ev *ui.TextAreaInlineCompleteEvent) bool {
	return erow.Ed.InlineComplete.Complete(erow, ev)
}

//----------

func (ed *Editor) runPreSaveHooks(ctx context.Context, info *ERowInfo, b []byte) ([]byte, error) {
	ext := filepath.Ext(info.Name())
	for _, h := range ed.preSaveHooks {
		for _, e := range h.Exts {
			if e == ext {
				b2, err := ed.runPreSaveHook(ctx, info, b, h.Cmd)
				if err != nil {
					err2 := fmt.Errorf("presavehook(%v): %w", h.Language, err)
					return nil, err2
				}
				b = b2
			}
		}
	}
	return b, nil
}

func (ed *Editor) runPreSaveHook(ctx context.Context, info *ERowInfo, content []byte, cmd string) ([]byte, error) {
	// timeout for the cmd to run
	timeout := 5 * time.Second
	ctx2, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir := filepath.Dir(info.Name())
	r := bytes.NewReader(content)
	cmd2 := strings.Split(cmd, " ")

	return osutil.RunCmdStdin(ctx2, dir, r, cmd2...)
}

//----------

func (ed *Editor) loadSessions() (*Sessions, error) {
	return ed.loadSessions2()
}
func (ed *Editor) loadSessions2() (*Sessions, error) {
	loadPlain := func() (*Sessions, error) {
		filename := sessionsFilename()
		return newSessionsFromPlain(filename)
	}
	loadZip := func() (*Sessions, error) {
		zipFilename, filename := sessionsZipFilenames()
		return newSessionsFromZip(zipFilename, filename)
	}

	load0, load1 := loadPlain, loadZip
	if ed.zipSessionsFile {
		load0, load1 = loadZip, loadPlain
	}

	ss, err := load0()
	// try to load the other way to allow transition
	if errors.Is(err, os.ErrNotExist) {
		ss2, err2 := load1()
		if errors.Is(err2, os.ErrNotExist) {
			// both non-existent, allow newsessions without error
			ss, err = &Sessions{}, nil
		} else {
			ss, err = ss2, err2
		}
	}

	return ss, err
}

func (ed *Editor) saveSessions(ss *Sessions) error {
	return ed.saveSessions2(ss)
}
func (ed *Editor) saveSessions2(ss *Sessions) error {
	hasPlainFile := func() bool {
		filename := sessionsFilename()
		_, err := os.Stat(filename)
		return err == nil
	}
	hasZipFile := func() bool {
		zipFilename, _ := sessionsZipFilenames()
		_, err := os.Stat(zipFilename)
		return err == nil
	}

	if ed.zipSessionsFile || (hasZipFile() && !hasPlainFile()) {
		zipFilename, filename := sessionsZipFilenames()
		return ss.saveToZip(zipFilename, filename)
	} else {
		filename := sessionsFilename()
		return ss.saveToPlain(filename)
	}
}

//----------
//----------
//----------

type Annotator int

const (
	AnnotatorGoDebug Annotator = iota
	AnnotatorGoDebugStart
	AnnotatorInlineComplete
)

//----------

type Annotation struct {
	ta      *ui.TextArea
	index   int
	entries *drawutil.AnnotationGroup
}

func (anno *Annotation) set() {
	// set annotations (including clear)
	opt := anno.ta.Drawer.TextDrawerOptions()
	opt.Annotations.On = anno.entries.On()
	opt.Annotations.Selected.EntryIndex = anno.index
	opt.Annotations.Entries = anno.entries
	anno.ta.Drawer.TextDrawerOptionsChanged()
	anno.ta.MarkNeedsLayoutAndPaint()
}

//----------

type InfoFloatBoxWrap struct {
	ed   *Editor
	ctx  context.Context
	canc context.CancelFunc
}

func NewInfoFloatBox(ed *Editor) *InfoFloatBoxWrap {
	return &InfoFloatBoxWrap{ed: ed}
}
func (ifbw *InfoFloatBoxWrap) NewCtx(ctx context.Context) context.Context {
	ifbw.Cancel() // cancel previous
	ifbw.ctx, ifbw.canc = context.WithCancel(ctx)
	return ifbw.ctx
}
func (ifbw *InfoFloatBoxWrap) Cancel() {
	if ifbw.canc != nil {
		ifbw.canc()
		ifbw.canc = nil
	}
}
func (ifbw *InfoFloatBoxWrap) ui() *ui.ContextFloatBox {
	return ifbw.ed.UI.Root.ContextFloatBox
}

//----------

type editorCloseEv struct{}
