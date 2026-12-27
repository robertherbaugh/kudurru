package cli

import (
	"context"
	"errors"
	"flag"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// sayPreview is what 14.1 asks for.
const sayPreview = "Preview: for testing, not for managed computers."

// serviceStarts is how long install waits for the service that it has started.
const serviceStarts = 20 * time.Second

var installCommand = &command{
	name:  "install",
	usage: []string{"[--preview] [--link @FILE | -]"},
	short: "Install and start the service",
	long: `The command copies this program to a folder that only an administrator can change, creates the folder for its state and registers the service. The packages for Linux and Windows do that by themselves. It changes no DNS setting; only an enrollment does.

With "--link" the computer is enrolled afterwards, as with "kudurru-agent enroll". On macOS this release is a preview and needs "--preview".`,
	admin: true,
	flags: func(fs *flag.FlagSet, o *options) {
		fs.BoolVar(&o.preview, "preview", false, "install the preview for macOS")
		fs.StringVar(&o.link, "link", "", "enroll with the link in `@FILE`, or with - from standard input")
		fs.BoolVar(&o.yes, "yes", false, "do not ask")
		fs.StringVar(&o.name, "name", "", "show this `NAME` at the server instead of the host name")
		// For the MSI package (15.2). Its properties are often empty.
		fs.BoolVar(&o.msi, "msi", false, "")
		fs.StringVar(&o.reenroll, "reenroll", "", "")
		fs.StringVar(&o.hideTray, "hide-tray", "", "")
		fs.StringVar(&o.allowServer, "allow-server", "", "")
		fs.StringVar(&o.code, "code", "", "")
		o.wait = defaultWait
	},
	run:      install,
	examples: []string{"sudo ./kudurru-agent install", "sudo ./kudurru-agent install --preview --link -"},
}

var uninstallCommand = &command{
	name:  "uninstall",
	usage: []string{"[--code CODE] [--keep-state]"},
	short: "Leave the server, restore the DNS settings and remove the service",
	long: `Afterwards the DNS settings are as they were before the installation, also when the server or the service cannot be reached. The server is told once.

In a protected group the command asks for the removal code, which the administrator of the server knows. A program from a Linux package is removed with the package manager.`,
	admin: true,
	flags: func(fs *flag.FlagSet, o *options) {
		fs.StringVar(&o.code, "code", "", "the removal `CODE`, in a protected group")
		fs.BoolVar(&o.keepState, "keep-state", false, "keep the enrollment for a later installation")
		// For the packages (15). The Linux packages never ask for a code, because a
		// half-removed package is worse (11.9).
		fs.BoolVar(&o.msi, "msi", false, "")
		fs.BoolVar(&o.packaged, "package", false, "")
	},
	run: uninstall,
}

var restoreCommand = &command{
	name:  "restore",
	usage: []string{"[--code CODE]"},
	short: "Restore the DNS settings when the service does not work",
	long: `The command stops the service and undoes every change to the DNS settings of this computer, without the service and without a network. The enrollment stays, and the service protects this computer again when it is started.

In a protected group the command asks for the removal code.`,
	admin: true,
	flags: func(fs *flag.FlagSet, o *options) {
		fs.StringVar(&o.code, "code", "", "the removal `CODE`, in a protected group")
	},
	run: restore,
}

// property reads a property of the MSI package.
func property(s string) bool { return s != "" && s != "0" && !strings.EqualFold(s, "false") }

func install(ctx context.Context, c *call) error {
	if err := c.max(0); err != nil {
		return err
	}
	o := InstallOptions{Preview: c.opts.preview, Packaged: c.opts.msi, HideTray: property(c.opts.hideTray), AllowServer: property(c.opts.allowServer)}
	if c.opts.msi {
		// The installer uses no network, asks nothing and starts the service itself.
		if o.Reenroll, o.Code = property(c.opts.reenroll), c.opts.code; c.opts.link != "" {
			link, _, err := c.readLink(ctx, c.opts.link)
			if err != nil {
				return err
			}
			o.Link = link
		}
		_, err := c.System.Install(ctx, o)
		return err
	}
	if c.GOOS == "darwin" && !c.opts.preview {
		return fail(ExitFailed, "The agent for macOS is a preview. To install it, add --preview.\n%s", sayPreview)
	}
	if c.opts.preview {
		c.printf("%s\n", sayPreview)
	}
	link := ""
	if c.opts.link != "" {
		if c.opts.link != "-" && !strings.HasPrefix(c.opts.link, "@") {
			return fail(ExitUsage, "--link takes @FILE or -, because every user of this computer can read a link on the command line")
		}
		text, b, err := c.readLink(ctx, c.opts.link)
		if err != nil {
			return err
		}
		if err := c.agree(ctx, b); err != nil {
			return err // before anything is installed
		}
		link = text
	}
	program, err := c.System.Install(ctx, o)
	if err != nil {
		return err
	}
	c.printf("The service is installed. It changes no DNS setting before this computer is enrolled.\n")
	if link == "" {
		if c.GOOS == "darwin" {
			c.printf("To enroll it, open \"Kudurru Agent\" in the Applications folder. In a terminal:\n  %s\n", c.asAdmin(quoted(program)+" enroll -"))
			return nil
		}
		// The place of the program is not in the search path of a shell.
		c.printf("To enroll it: %s\n", c.asAdmin(quoted(program)+" enroll -"))
		return nil
	}
	if err := c.awaitService(ctx); err != nil {
		return err
	}
	return c.join(ctx, link)
}

func (c *call) awaitService(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, serviceStarts)
	defer cancel()
	for {
		_, err := c.status(ctx)
		if err == nil || !errors.Is(err, ipc.ErrNotRunning) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func uninstall(ctx context.Context, c *call) error {
	if err := c.max(0); err != nil {
		return err
	}
	o := UninstallOptions{KeepState: c.opts.keepState, Packaged: c.opts.msi || c.opts.packaged, Unattended: c.opts.packaged}
	if !o.Unattended {
		if err := c.withCode(ctx, func(code string) error {
			o.Code = code
			return c.allowed(ctx, code, !o.KeepState)
		}); err != nil {
			return err
		}
	}
	if err := c.System.Stop(ctx); err != nil {
		return err
	}
	if err := c.System.Uninstall(ctx, o); err != nil {
		return err
	}
	c.printf("The Kudurru Agent is removed. The DNS settings of this computer are as they were before.\n")
	if o.KeepState {
		c.printf("Its enrollment was kept.\n")
	}
	return nil
}

func restore(ctx context.Context, c *call) error {
	if err := c.max(0); err != nil {
		return err
	}
	code := ""
	if err := c.withCode(ctx, func(typed string) error {
		code = typed
		return c.allowed(ctx, code, false)
	}); err != nil {
		return err
	}
	if err := c.System.Stop(ctx); err != nil {
		return err
	}
	if err := c.System.Restore(ctx, code); err != nil {
		return err
	}
	c.printf("The DNS settings of this computer are as they were before, and the service is stopped.\nTo start it again: %s\n", startLine(c.GOOS))
	return nil
}

// allowed checks the removal code before anything is stopped: at the service, which then
// leaves its server when leave is set and stops, or in the files when it does not run.
func (c *call) allowed(ctx context.Context, code string, leave bool) error {
	op := ipc.OpStop
	if leave {
		op = ipc.OpLeave
	}
	_, err := c.ask(ctx, ipc.Request{Op: op, Code: code})
	switch {
	case leave && (err == nil || codeOf(err) == ipc.CodeNotEnrolled):
		_, err = c.ask(ctx, ipc.Request{Op: ipc.OpStop, Code: code})
	case errors.Is(err, ipc.ErrNotRunning):
		return c.System.Allowed(ctx, code)
	}
	switch codeOf(err) {
	case ipc.CodeCodeNeeded, ipc.CodeCodeWrong, ipc.CodeCodeLimited:
		return err
	}
	if ctx.Err() != nil {
		return errCanceled
	}
	if err != nil {
		// A service that does not work must not keep anybody from removing it. What it did
		// not do is done from its files.
		c.warnf("The service did not end by itself: %s\n", ipc.PlainText(err.Error(), 500, false))
		return c.System.Allowed(ctx, code)
	}
	return nil
}
