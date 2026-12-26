package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

const maxBundle = 32 << 20

var doctorCommand = &command{
	name:  "doctor",
	usage: []string{"[--json] [--bundle FILE]", "--trace TIME"},
	short: "Find out why this computer is not protected",
	long: `The command checks the service, the DNS settings of this computer, the network, every address of the server, the clock, and whether a browser uses a DNS server of its own. It ends with one sentence and one thing to do. It changes nothing.

"--bundle" also writes a file for the administrator of the server, and "--trace" shows every query as it comes. Both need administrator rights. The file holds server addresses, the settings and the end of the log; it holds no name that was looked up, no link and no credential. It is sent nowhere.

The exit code is 0 when nothing is wrong, 3 when something is, and 4 when the service does not run.`,
	flags: func(fs *flag.FlagSet, o *options) {
		fs.BoolVar(&o.json, "json", false, "print JSON")
		fs.StringVar(&o.bundle, "bundle", "", "write a diagnosis bundle to the new zip file `FILE`")
		fs.DurationVar(&o.trace, "trace", 0, "show the queries for this `TIME`, at most 10m")
	},
	run:      doctor,
	examples: []string{"kudurru-agent doctor", "sudo kudurru-agent doctor --bundle kudurru-agent.zip", "sudo kudurru-agent doctor --trace 2m"},
}

func doctor(ctx context.Context, c *call) error {
	if err := c.max(0); err != nil {
		return err
	}
	if (c.opts.bundle != "" || c.opts.trace != 0) && c.Admin != nil && !c.Admin() {
		return c.needsAdmin()
	}
	if c.opts.trace != 0 {
		return c.trace(ctx)
	}
	code := ExitOK
	a, err := c.ask(ctx, ipc.Request{Op: ipc.OpDoctor})
	findings := a.Findings
	switch {
	case errors.Is(err, ipc.ErrNotRunning):
		code = ExitNotRunning
		restore := "sudo " + Name + " restore"
		if c.GOOS == "windows" {
			restore = Name + " restore (as administrator)"
		}
		findings = []platform.Finding{{
			Code: platform.FindingState, Severity: platform.SeverityError, Message: "The Kudurru Agent service is not running.",
			Fix: "Start it: " + startLine(c.GOOS) + ". If names do not resolve and it does not start: " + restore,
		}}
	case err != nil:
		return err
	}
	findings = append(findings, browsers(c.GOOS, c.Homes)...)
	for i := range findings {
		f := &findings[i]
		f.Message, f.Fix, f.Program = ipc.PlainText(f.Message, 1000, false), ipc.PlainText(f.Fix, 1000, false), ipc.PlainText(f.Program, 200, false)
	}
	result, fix, wrong := verdict(findings)
	if wrong && code == ExitOK {
		code = ExitOther
	}
	if c.opts.json {
		if err := c.jsonLine(struct {
			Findings []platform.Finding `json:"findings"`
			Result   string             `json:"result"`
			Fix      string             `json:"fix"`
		}{findings, result, fix}, false); err != nil {
			return err
		}
	} else {
		for _, f := range findings {
			c.finding(f)
		}
		c.printf("\nResult: %s\n", result)
		if fix != "" {
			c.printf("What to do: %s\n", fix)
		}
	}
	if c.opts.bundle != "" && code != ExitNotRunning {
		if err := c.bundle(ctx); err != nil {
			return err
		}
	}
	if code != ExitOK {
		return &exit{code: code}
	}
	return nil
}

// finding prints one line of the diagnosis, and its fix below.
func (c *call) finding(f platform.Finding) {
	word := map[platform.Severity]string{platform.SeverityInfo: "ok", platform.SeverityWarning: "warning", platform.SeverityError: "problem"}[f.Severity]
	if f.Severity == platform.SeverityInfo && f.Fix != "" {
		word = "note"
	}
	c.printf("  %-8s %s\n", word, ipc.PlainText(f.Message, 1000, false))
	if f.Fix != "" {
		c.printf("  %-8s %s\n", "", ipc.PlainText(f.Fix, 1000, false))
	}
}

// verdict is the one sentence and the one fix at the end: the state when it is a bad one,
// else the worst finding, and the first fix among the worst.
func verdict(all []platform.Finding) (result, fix string, wrong bool) {
	for _, s := range []platform.Severity{platform.SeverityError, platform.SeverityWarning} {
		for _, f := range all {
			if f.Severity != s {
				continue
			}
			if wrong = true; result == "" {
				result = f.Message
			}
			if fix == "" {
				fix = f.Fix
			}
		}
	}
	if len(all) > 0 && all[0].Code == platform.FindingState && all[0].Severity != platform.SeverityInfo {
		result = all[0].Message
	}
	if !wrong {
		result = "Everything works."
	}
	return result, fix, wrong
}

// bundle writes the file that the service made. The service does not learn its path.
func (c *call) bundle(ctx context.Context) error {
	var b []byte
	if err := c.stream(ctx, ipc.Request{Op: ipc.OpBundle}, func(a ipc.Response) error {
		if b = append(b, a.Data...); len(b) > maxBundle {
			return errors.New("the diagnosis bundle is too large")
		}
		return nil
	}); err != nil {
		return err
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return errors.New("the service sent a damaged diagnosis bundle")
	}
	// O_EXCL also refuses a link, and nothing is overwritten.
	f, err := os.OpenFile(c.opts.bundle, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(c.opts.bundle))
	}
	// With --json the standard output holds JSON and nothing else.
	c.warnf("\nWritten to %s:\n", ipc.PlainText(c.opts.bundle, 1000, false))
	for _, f := range z.File {
		c.warnf("  %s\n", ipc.PlainText(f.Name, 100, false))
	}
	c.warnf("It was sent nowhere. Look at it before you give it to the administrator of your server.\n")
	return nil
}

func (c *call) trace(ctx context.Context) error {
	minutes := int((c.opts.trace + time.Minute - 1) / time.Minute)
	if c.opts.trace < 0 || minutes > 10 {
		return fail(ExitUsage, "a trace takes 1m to 10m")
	}
	if c.opts.json || c.opts.bundle != "" {
		return fail(ExitUsage, "--trace stands alone\n%s", c.cmd.synopsis())
	}
	c.warnf("Queries of the next %d minutes; Ctrl+C ends it. The names are stored nowhere.\n", minutes)
	err := c.stream(ctx, ipc.Request{Op: ipc.OpTrace, Minutes: minutes}, func(a ipc.Response) error {
		if len(a.Data) > 0 {
			c.printf("%s\n", ipc.PlainText(string(a.Data), 500, false))
		}
		return nil
	})
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (c *call) warnf(format string, args ...any) { _, _ = fmt.Fprintf(c.Stderr, format, args...) }
