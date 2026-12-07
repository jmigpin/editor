package core

import (
	"errors"
	"flag"
	"strings"
	"testing"
	"time"

	"github.com/jmigpin/editor/core/toolbarparser"
)

func TestParseSessionSavePart(t *testing.T) {
	tests := []struct {
		src   string
		cmd   string
		dest  string
		auto  bool
		quiet bool
	}{
		{"SaveSession aa", "SaveSession", "aa", false, true},
		{"SaveSession -auto aa", "SaveSession", "aa", true, true},
		{"SaveSession -auto -quiet aa", "SaveSession", "aa", true, true},
		{"SaveSession -auto -quiet=false aa", "SaveSession", "aa", true, false},
		{"SaveSessionFile -auto -quiet project.editor_session", "SaveSessionFile", "project.editor_session", true, true},
	}

	for _, test := range tests {
		part := toolbarparser.Parse(test.src).Parts[0]
		target, ok, err := parseSessionSavePart(part)
		if err != nil {
			t.Fatalf("%q: %v", test.src, err)
		}
		if !ok {
			t.Fatalf("%q: not handled", test.src)
		}
		if target.Cmd != test.cmd || target.Dest != test.dest || target.Auto != test.auto || target.Quiet != test.quiet {
			t.Fatalf("%q: got %#v", test.src, target)
		}
	}
}

func TestParseSessionSavePartErrors(t *testing.T) {
	tests := []string{
		"SaveSession",
		"SaveSession -auto",
		"SaveSession -delay 2s aa",
		"SaveSession -bad aa",
		"SaveSession aa bb",
	}

	for _, test := range tests {
		part := toolbarparser.Parse(test).Parts[0]
		if _, _, err := parseSessionSavePart(part); err == nil {
			t.Fatalf("%q: expected error", test)
		}
	}
}

func TestParseSessionSavePartHelpShowsAutoDelay(t *testing.T) {
	part := toolbarparser.Parse("SaveSession -h").Parts[0]
	_, _, err := parseSessionSavePart(part)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("got %v, want flag.ErrHelp", err)
	}
	errStr := err.Error()
	for _, want := range []string{"-auto", "-quiet", sessionAutoSaveDelay.String()} {
		if !strings.Contains(errStr, want) {
			t.Fatalf("help missing %q:\n%v", want, errStr)
		}
	}
	var help *HelpRequestError
	if !errors.As(err, &help) {
		t.Fatalf("got %T, want *HelpRequestError", err)
	}
	if !strings.HasPrefix(help.Display(), "Help requested; SaveSession was not run.\nUsage of SaveSession:\n") {
		t.Fatalf("unexpected help display: %q", help.Display())
	}
}

func TestParseSessionSavePartInvalidFlagIsNotHelp(t *testing.T) {
	part := toolbarparser.Parse("SaveSession -bad destination").Parts[0]
	_, _, err := parseSessionSavePart(part)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		t.Fatalf("got %v, want flag error", err)
	}
	var help *HelpRequestError
	if errors.As(err, &help) {
		t.Fatalf("invalid flag reported as help: %v", err)
	}
}

func TestSaveSessionNameFromPart(t *testing.T) {
	part := toolbarparser.Parse("SaveSession -auto aa").Parts[0]
	got, ok := saveSessionNameFromPart(part)
	if !ok {
		t.Fatalf("not handled")
	}
	if got != "aa" {
		t.Fatalf("got %q, want %q", got, "aa")
	}
}

func TestDeleteSessionNameFromPart(t *testing.T) {
	for _, test := range []struct {
		src     string
		name    string
		errText string
	}{
		{"DeleteSession aa", "aa", ""},
		{"DeleteSession -- -auto", "-auto", ""},
		{"DeleteSession -auto", "", "flag provided but not defined: -auto"},
		{"DeleteSession -auto aa", "", "flag provided but not defined: -auto"},
		{"DeleteSession", "", "missing session name"},
		{"DeleteSession aa bb", "", "too many arguments"},
	} {
		part := toolbarparser.Parse(test.src).Parts[0]
		name, err := deleteSessionNameFromPart(part)
		if test.errText != "" {
			if err == nil || !strings.Contains(err.Error(), test.errText) {
				t.Fatalf("%q: got %v, want %q", test.src, err, test.errText)
			}
		} else if err != nil || name != test.name {
			t.Fatalf("%q: got %q, %v; want %q", test.src, name, err, test.name)
		}
	}
}

func TestPartHasAutoFlag(t *testing.T) {
	tests := []struct {
		src  string
		want bool
	}{
		{"SaveSession aa", false},
		{"SaveSession -auto aa", true},
		{"SaveSessionFile -auto file.editor_session", true},
		{"NewRow", false},
	}

	for _, test := range tests {
		part := toolbarparser.Parse(test.src).Parts[0]
		got := partHasAutoFlag(part)
		if got != test.want {
			t.Fatalf("%q: got %v, want %v", test.src, got, test.want)
		}
	}
}

func TestSessionSaveTargetsString(t *testing.T) {
	targets := []*sessionSaveTarget{
		{Dest: "aa"},
		{Dest: "bb.editor_session"},
	}
	got := sessionSaveTargetsString(targets)
	if got != "aa, bb.editor_session" {
		t.Fatalf("got %q", got)
	}
}

func TestSessionSaveMessage(t *testing.T) {
	targets := []*sessionSaveTarget{
		{Dest: "aa"},
		{Dest: "bb.editor_session"},
	}
	t1 := time.Date(2026, 6, 22, 9, 8, 7, 0, time.Local)
	got := sessionSaveMessage("session auto saved", targets, t1)
	want := "session auto saved 09:08:07: aa, bb.editor_session"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSessionSaveReportTargets(t *testing.T) {
	targets := []*sessionSaveTarget{
		{Dest: "aa"},
		{Dest: "bb.editor_session", Quiet: true},
		{Dest: "cc"},
	}
	got := sessionSaveTargetsString(sessionSaveReportTargets(targets))
	want := "aa, cc"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSessionAutoSaverEarliestDeadline(t *testing.T) {
	sas := NewSessionAutoSaver(nil)
	defer stopSessionAutoSaverTimer(sas)

	sas.schedule(30 * time.Second)
	d1 := sas.deadline
	sas.schedule(5 * time.Second)
	d2 := sas.deadline
	if !d2.Before(d1) {
		t.Fatalf("short trigger did not move deadline earlier")
	}

	sas.schedule(30 * time.Second)
	d3 := sas.deadline
	if !d3.Equal(d2) {
		t.Fatalf("long trigger postponed deadline: %v -> %v", d2, d3)
	}
}

func stopSessionAutoSaverTimer(sas *SessionAutoSaver) {
	sas.mu.Lock()
	defer sas.mu.Unlock()
	sas.stopped = true
	if sas.timer != nil {
		sas.timer.Stop()
	}
}
