package cli

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"flag"
	"strconv"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

var statusCommand = &command{
	name:  "status",
	usage: []string{"[--json] [--watch]"},
	short: "Show whether this computer is protected, and by what",
	long:  `The exit code is 0 when this computer is protected by its server or by a trusted network, 3 in every other state, and 4 when the service does not run.`,
	flags: func(fs *flag.FlagSet, o *options) {
		fs.BoolVar(&o.json, "json", false, "print JSON")
		fs.BoolVar(&o.watch, "watch", false, "print every change until it is interrupted")
	},
	run:      showStatus,
	examples: []string{"kudurru-agent status", "kudurru-agent status --json --watch"},
}

var pauseCommand = &command{
	name:  "pause",
	usage: []string{"[MINUTES] [--code CODE]"},
	short: "Use the DNS of the network for a while",
	long:  `Without MINUTES the pause takes 5 minutes. The administrator of the server can limit or forbid it, and sees every pause.`,
	flags: func(fs *flag.FlagSet, o *options) {
		fs.StringVar(&o.code, "code", "", "the removal `CODE`, in a protected group")
	},
	run:      pause,
	examples: []string{"kudurru-agent pause 10"},
}

var resumeCommand = &command{
	name: "resume", short: "End a pause", long: "Queries go to the server again at once.",
	run: resume,
}

// notRunning is the state in the JSON output when nobody can be asked.
const notRunning = "not_running"

func showStatus(ctx context.Context, c *call) error {
	if err := c.max(0); err != nil {
		return err
	}
	var last ipc.State
	show := func(s ipc.Status) error {
		last = s.State
		switch {
		case c.opts.json:
			return c.jsonLine(s, c.opts.watch)
		case c.opts.watch:
			c.printf("%s\n", s.Message)
		default:
			c.long(s)
		}
		return nil
	}
	err := error(nil)
	if c.opts.watch {
		err = c.stream(ctx, ipc.Request{Op: ipc.OpWatch}, func(a ipc.Response) error {
			if a.Status == nil {
				return nil
			}
			return show(clean(*a.Status))
		})
		if ctx.Err() != nil && last != "" {
			err = nil // interrupted, as the person wanted
		}
	} else {
		var s ipc.Status
		if s, err = c.status(ctx); err == nil {
			err = show(s)
		}
	}
	switch {
	case errors.Is(err, ipc.ErrNotRunning) && c.opts.json:
		return errors.Join(c.jsonLine(map[string]string{"state": notRunning, "message": "The Kudurru Agent service is not running."}, c.opts.watch), &exit{code: ExitNotRunning})
	case err != nil:
		return err
	case !good(last):
		return &exit{code: ExitOther}
	}
	return nil
}

func (c *call) jsonLine(v any, compact bool) error {
	opts := []json.Options{json.Deterministic(true)}
	if !compact {
		opts = append(opts, jsontext.WithIndent("  "))
	}
	b, err := json.Marshal(v, opts...)
	if err != nil {
		return err
	}
	c.printf("%s\n", b)
	return nil
}

// long is the status for people.
func (c *call) long(s ipc.Status) {
	c.printf("%s\n", s.Message)
	row := func(name, value string) {
		if value != "" {
			c.printf("  %-10s %s\n", name+":", value)
		}
	}
	row("Computer", s.Device)
	row("Address", s.Endpoint)
	if !s.Since.IsZero() {
		row("Since", s.Since.Local().Format("2006-01-02 15:04"))
	}
	if s.Enrolling && s.State != ipc.StatePending {
		row("Enrollment", "under way")
	}
	row("Problem", s.EnrollError)
	if s.State != ipc.StateProtected {
		s.Logging = deviceproto.Logging{} // no name goes to the server now
	}
	c.privacy(s)
}

// privacy prints what the server keeps, and what its administrator wants to say.
func (c *call) privacy(s ipc.Status) {
	if r := ipc.Records(s.Logging); r != "" {
		c.printf("%s\n", r)
	}
	if s.Notice != "" {
		c.printf("Notice of the administrator: %s\n", s.Notice)
	}
}

func pause(ctx context.Context, c *call) error {
	if err := c.max(1); err != nil {
		return err
	}
	minutes := 0
	if len(c.args) == 1 {
		n, err := strconv.Atoi(c.args[0])
		if err != nil || n < 1 {
			return fail(ExitUsage, "MINUTES is a number from 1\n%s", c.cmd.synopsis())
		}
		minutes = n
	}
	var a ipc.Response
	err := c.withCode(ctx, func(code string) (err error) {
		a, err = c.ask(ctx, ipc.Request{Op: ipc.OpPause, Minutes: minutes, Code: code})
		return err
	})
	if err != nil {
		return err
	}
	c.said(a)
	if a.Status != nil && minutes > a.Status.PauseMaxMinutes {
		c.printf("The longest pause here takes %d minutes.\n", a.Status.PauseMaxMinutes)
	}
	return nil
}

func resume(ctx context.Context, c *call) error {
	if err := c.max(0); err != nil {
		return err
	}
	a, err := c.ask(ctx, ipc.Request{Op: ipc.OpResume})
	if err != nil {
		return err
	}
	c.said(a)
	return nil
}

func (c *call) said(a ipc.Response) {
	if a.Status != nil {
		c.printf("%s\n", clean(*a.Status).Message)
	}
}
