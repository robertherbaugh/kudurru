package cli

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

var errNoTerminal = errors.New("there is no terminal to ask on")

// readText returns what r holds: with line set up to the end of the first line that is not
// empty, else everything, at most a little more than a link may be long. A person can
// interrupt it.
func readText(ctx context.Context, r io.Reader, line bool) (string, error) {
	type result struct {
		b   []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		var out []byte
		one := make([]byte, 1)
		for len(out) <= 2*deviceproto.MaxBundleBytes {
			// One byte at a time, so that nothing of the next line is lost.
			n, err := r.Read(one)
			if out = append(out, one[:n]...); err != nil {
				if errors.Is(err, io.EOF) {
					err = nil
				}
				done <- result{out, err}
				return
			}
			if line && n == 1 && one[0] == '\n' && strings.TrimSpace(string(out)) != "" {
				break
			}
		}
		done <- result{out, nil}
	}()
	select {
	case got := <-done:
		return decode(got.b), got.err
	case <-ctx.Done():
		return "", errCanceled
	}
}

var errCanceled = errors.New("canceled")

// decode also reads UTF-16 with a byte order mark: ">" of Windows PowerShell writes files
// that way.
func decode(b []byte) string {
	if len(b) < 2 || b[0] != 0xff || b[1] != 0xfe {
		return string(b)
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 2; i+1 < len(b); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(b[i:]))
	}
	return string(utf16.Decode(units))
}

// question asks on the terminal, whatever the standard input is. An action of a package
// never asks: Windows Installer gives it a console that nobody sees, so it would wait
// forever, and every other installation with it.
func (c *call) question(ctx context.Context, text string) (string, error) {
	if c.Terminal == nil || c.opts.msi || c.opts.packaged {
		return "", errNoTerminal
	}
	t, err := c.Terminal()
	if err != nil {
		return "", errNoTerminal
	}
	defer func() { _ = t.Close() }()
	if _, err := io.WriteString(t, text); err != nil {
		return "", errNoTerminal
	}
	var line []byte
	one := make(chan error, 1)
	go func() {
		b := make([]byte, 1)
		for len(line) < 1000 {
			n, err := t.Read(b)
			if n == 0 || err != nil {
				one <- errNoTerminal // an end without an answer is no answer
				return
			}
			if b[0] == '\n' || b[0] == '\r' {
				break
			}
			line = append(line, b[0])
		}
		one <- nil
	}()
	select {
	case err := <-one:
		return strings.TrimSpace(string(line)), err
	case <-ctx.Done():
		return "", errCanceled
	}
}

// confirm asks yes or no; only a yes is one.
func (c *call) confirm(ctx context.Context, text string) (bool, error) {
	a, err := c.question(ctx, text+" [y/N] ")
	a = strings.ToLower(a)
	return a == "y" || a == "yes", err
}

// withCode calls f with the code of the command line and asks for the removal code on the
// terminal when the group of this computer is protected (5.12).
func (c *call) withCode(ctx context.Context, f func(code string) error) error {
	code := c.opts.code
	for {
		err := f(code)
		if codeOf(err) != ipc.CodeCodeNeeded && codeOf(err) != ipc.CodeCodeWrong || c.opts.code != "" {
			return err
		}
		if codeOf(err) == ipc.CodeCodeNeeded {
			c.warnf("The administrator of your server protects this agent.\n")
		} else {
			c.warnf("That code is wrong.\n")
		}
		typed, asked := c.question(ctx, "Removal code: ")
		if errors.Is(asked, errCanceled) {
			return asked
		}
		if asked != nil || typed == "" {
			return err
		}
		code = typed
	}
}

func codeOf(err error) string {
	if r := (*ipc.Refusal)(nil); errors.As(err, &r) {
		return r.Code
	}
	return ""
}
