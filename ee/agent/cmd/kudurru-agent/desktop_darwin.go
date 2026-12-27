package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
)

func setDesktop(env *cli.Env) {
	if t, err := terminal(); err == nil {
		_ = t.Close()
		env.Clipboard = func() (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), clipboardLimit)
			defer cancel()
			cmd := exec.CommandContext(ctx, pbpaste)
			cmd.Env = []string{}
			out, err := cmd.Output()
			return clipped(string(out), err)
		}
		return
	}
	// The icon has started this program with administrator rights (11.10, rule 7 of
	// dev-docs/device-agent.md).
	person, err := atScreen()
	env.Clipboard = func() (string, error) {
		if err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(context.Background(), clipboardLimit)
		defer cancel()
		return clipped(runAs(ctx, person, pbpaste))
	}
	env.Box = func(title, text string, question bool) (bool, error) {
		switch {
		case !question:
			return false, nil // the icon waits for the end of this program and shows what it wrote
		case err != nil:
			return false, err
		}
		return ask(person, title, text)
	}
}

// The parts of the system that this program runs, by absolute path and with an empty
// environment (11.10, rule 4).
const (
	launchctl = "/bin/launchctl"
	sudo      = "/usr/bin/sudo"
	pbpaste   = "/usr/bin/pbpaste"
	osascript = "/usr/bin/osascript"

	clipboardLimit = 5 * time.Second
)

// atScreen is the number of the person whose desktop is on the screen.
func atScreen() (string, error) {
	info, err := os.Stat("/dev/console")
	if err != nil {
		return "", err
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok || s.Uid == 0 || !isAdmin() {
		return "", errors.New("nobody is logged in at the screen")
	}
	return strconv.FormatUint(uint64(s.Uid), 10), nil
}

// runAs runs a program in the session of the person at the screen, and with their rights
// only. macOS starts a program that gets administrator rights from osascript outside of
// that session, where it has neither a clipboard nor a screen.
func runAs(ctx context.Context, person, program string, args ...string) (string, error) {
	line := append([]string{"asuser", person, sudo, "-u", "#" + person, program}, args...)
	cmd := exec.CommandContext(ctx, launchctl, line...) //nolint:gosec // G204: the constants of this file and a number; the texts of ask are arguments
	cmd.Env = []string{}
	out, err := cmd.Output()
	return string(out), err
}

func clipped(text string, err error) (string, error) {
	if err != nil {
		return "", errors.New("the clipboard cannot be read")
	}
	return text, nil
}

// question is AppleScript. The text is an argument and never a part of it (11.10, rule 9).
// The first choice is No.
const question = `on run argv
activate
display dialog (item 2 of argv) with title (item 1 of argv) buttons {"No", "Yes"} default button "No" cancel button "No" with icon caution
end run`

// ask shows a question in the session of the person. Only a clear yes is one: No and the
// key Esc end the script with an error.
func ask(person, title, text string) (bool, error) {
	out, err := runAs(context.Background(), person, osascript, "-e", question, title, text)
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		if strings.HasSuffix(strings.TrimSpace(string(exit.Stderr)), "(-128)") {
			return false, nil
		}
		return false, errors.New("the question cannot be shown; connect this computer in a terminal, with \"enroll -\"")
	}
	return err == nil && strings.TrimSpace(out) == "button returned:Yes", err
}
