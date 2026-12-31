package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const (
	defaultWait = time.Minute
	pinShown    = 16 // characters of a key
)

var enrollCommand = &command{
	name:  "enroll",
	usage: []string{"- | @FILE | LINK [options]", "--clipboard [options]"},
	short: "Connect this computer to a server with an enrollment link",
	long: `With "-" the command reads the link from the terminal or from standard input, with "@FILE" from a file. White space around the link is ignored. A link that is written on the command line works too, but every user of this computer can read it in the process list.

The command shows the addresses and the start of the key of the server, and asks before it goes on. It reads the answer from the terminal, also when the link comes from standard input. Without a terminal it needs "--yes".

A computer that is connected to the same server already keeps its enrollment, and the command succeeds; management tools can repeat it. A server that does not accept this computer any more accepts it again with a new link. Another server needs "--replace", and the old one stays in use until the new one works. A server is the same one only when the link has a key or an address that this computer trusts already, so a link that was made after the key of the server was replaced at once needs "--replace" too.

The exit code is 0 when this computer is connected, 1 when the enrollment was refused, 3 when it was not finished in time (it goes on by itself), and 4 when the service does not run.`,
	admin: true,
	flags: func(fs *flag.FlagSet, o *options) {
		fs.BoolVar(&o.yes, "yes", false, "do not ask")
		fs.BoolVar(&o.replace, "replace", false, "leave the present server for this one")
		fs.BoolVar(&o.clipboard, "clipboard", false, "read the link from the clipboard")
		fs.StringVar(&o.name, "name", "", "show this `NAME` at the server instead of the host name")
		fs.StringVar(&o.code, "code", "", "the removal `CODE`, when --replace leaves a protected group")
		fs.DurationVar(&o.wait, "wait", defaultWait, "wait this `TIME` for the result (default 1m); 0s does not wait")
	},
	run:      enroll,
	examples: []string{"sudo kudurru-agent enroll -", "sudo kudurru-agent enroll @link.txt --yes --name reception"},
}

func enroll(ctx context.Context, c *call) error {
	if err := c.max(1); err != nil {
		return err
	}
	from := ""
	if len(c.args) == 1 {
		from = c.args[0]
	}
	if (from == "") == !c.opts.clipboard {
		return fail(ExitUsage, "%s", c.cmd.synopsis())
	}
	if !c.opts.clipboard {
		return c.enrollWith(ctx, from)
	}
	// Whoever started this from the icon may see no terminal, so the result is shown in a
	// box as well.
	err := c.enrollWith(ctx, from)
	if c.Box != nil && !errors.Is(err, errDeclined) {
		text := "This computer is connected to the server."
		if err != nil {
			text = ipc.PlainText(c.explain(err).Error(), 1000, true)
		}
		_, _ = c.Box("Kudurru Agent", text, false)
	}
	return err
}

func (c *call) enrollWith(ctx context.Context, from string) error {
	if _, err := c.status(ctx); err != nil {
		return err // before anybody looks for a link
	}
	text, b, err := c.readLink(ctx, from)
	if err != nil {
		return err
	}
	if err := c.agree(ctx, b); err != nil {
		return err
	}
	return c.join(ctx, text)
}

// readLink gets the link from where the command line says.
func (c *call) readLink(ctx context.Context, from string) (string, deviceproto.Bundle, error) {
	text, err := "", error(nil)
	switch {
	case c.opts.msi:
		text = from // the property is the link itself; nobody is there to paste one
	case from == "":
		if c.Clipboard == nil {
			return "", deviceproto.Bundle{}, fail(ExitFailed, "this system has no clipboard that this command can read; use \"%s enroll -\"", Name)
		}
		text, err = c.Clipboard()
	case from == "-":
		if c.Typed {
			c.warnf("Paste the enrollment link and press Enter:\n")
		}
		text, err = readText(ctx, c.Stdin, true)
	case strings.HasPrefix(from, "@"):
		var f *os.File
		if f, err = os.Open(from[1:]); err == nil { //nolint:gosec // G304: the file that the caller names, read with his rights
			text, err = readText(ctx, f, false)
			_ = f.Close()
		}
	default:
		c.warnf("Warning: every user of this computer can read a link on the command line. Use \"%s enroll -\" and paste it.\n", Name)
		text = from
	}
	if err != nil {
		return "", deviceproto.Bundle{}, fmt.Errorf("the link cannot be read: %w", err)
	}
	b, err := deviceproto.ParseBundle(strings.TrimSpace(text))
	switch {
	case errors.Is(err, deviceproto.ErrBundleNewer):
		return "", b, fail(ExitFailed, "this link needs a newer agent; update the agent")
	case err != nil && strings.TrimSpace(text) == "":
		return "", b, fail(ExitFailed, "there is no link")
	case err != nil:
		return "", b, err // it quotes nothing
	}
	return text, b, nil
}

// Declined is what the program writes after a question that was answered with No.
const Declined = "canceled; nothing was changed"

var errDeclined = errors.New(Declined)

// describe shows what a person can compare with the dashboard.
func describe(b deviceproto.Bundle) string {
	var s strings.Builder
	s.WriteString("This link connects this computer to a kudurru server, which then answers all its DNS queries.\n\n")
	pinned, public := false, false
	for _, e := range b.Resolve() {
		where := "from everywhere"
		if e.Scope == deviceproto.ScopeLAN {
			where = "in its own network"
		}
		fmt.Fprintf(&s, "  Address: %s (%s)\n", origin(e.DNS), where)
		if !deviceproto.SameOrigin(e.DNS, e.API) {
			// It decides more than the address of the queries: it enrolls and gives the settings.
			fmt.Fprintf(&s, "  Settings: %s\n", origin(e.API))
		}
		pinned, public = pinned || e.Trust == deviceproto.TrustPin, public || e.Trust == deviceproto.TrustWebPKI
	}
	if pinned {
		for _, p := range b.Pins {
			kind, key, _ := strings.Cut(p, "/")
			fmt.Fprintf(&s, "  Key:     %s/%s…\n", kind, key[:min(pinShown, len(key))])
		}
	}
	if public {
		s.WriteString("  Key:     a public certificate authority proves it\n")
	}
	if b.ExpiresAt > 0 {
		at := time.Unix(b.ExpiresAt, 0)
		word := "Expires: "
		if time.Now().After(at) {
			word = "Expired: "
		}
		fmt.Fprintf(&s, "  %s%s\n", word, at.Local().Format("2006-01-02 15:04"))
	}
	return s.String()
}

// origin is the part of an address that says whose it is.
func origin(address string) string {
	if u, err := url.Parse(address); err == nil {
		address = "https://" + u.Host
	}
	return ipc.PlainText(address, 300, false)
}

func (c *call) agree(ctx context.Context, b deviceproto.Bundle) error {
	text := describe(b)
	if c.opts.yes {
		c.printf("%s\n", text)
		return nil
	}
	yes, err := false, error(nil)
	if c.opts.clipboard && c.Box != nil {
		yes, err = c.Box("Kudurru Agent", text+"\nConnect this computer to this server?", true)
	} else {
		yes, err = c.confirm(ctx, text+"\nConnect this computer to this server?")
	}
	switch {
	case errors.Is(err, errNoTerminal):
		return fail(ExitFailed, "%s\nThere is no terminal to ask on; add --yes when the server is the right one.", text)
	case err != nil:
		return err
	case !yes:
		return errDeclined
	}
	return nil
}

// join hands the link to the service and waits for the result.
func (c *call) join(ctx context.Context, link string) error {
	var a ipc.Response
	err := c.withCode(ctx, func(code string) (err error) {
		a, err = c.ask(ctx, ipc.Request{Op: ipc.OpEnroll, Bundle: strings.TrimSpace(link), Name: c.opts.name, Replace: c.opts.replace, Code: code})
		return err
	})
	if err != nil {
		return err
	}
	if a.Code == ipc.CodeAlready {
		c.printf("This computer is connected to this server already. It keeps its enrollment.\n")
		return nil
	}
	if c.opts.wait <= 0 {
		c.printf("The service enrolls this computer now. \"%s status\" shows the result.\n", Name)
		return nil
	}
	return c.follow(ctx)
}

// errDone ends a watch from the inside.
var errDone = errors.New("done")

// follow shows how an enrollment goes on, until it has ended and DNS works.
func (c *call) follow(ctx context.Context) error {
	watching, cancel := context.WithTimeout(ctx, c.opts.wait)
	defer cancel()
	var last ipc.Status
	said := map[string]bool{}
	err := c.stream(watching, ipc.Request{Op: ipc.OpWatch}, func(a ipc.Response) error {
		if a.Status == nil {
			return nil
		}
		last = clean(*a.Status)
		switch {
		case !last.Enrolling && last.EnrollError != "", !last.Enrolling && good(last.State):
			return errDone
		}
		news := ""
		switch {
		case last.SignInURL != "":
			news = fmt.Sprintf("Sign in with your browser: %s\nThe code is %s.", last.SignInURL, last.SignInCode)
		case last.Enrolling && last.EnrollError != "":
			news = last.EnrollError
		case last.State == ipc.StatePending:
			news = last.Message
		}
		if news != "" && !said[news] {
			said[news] = true
			c.printf("%s\n", news)
		}
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return errCanceled
	case errors.Is(err, errDone), watching.Err() != nil:
	case err != nil:
		return err
	}
	switch {
	case last.Enrolling:
		return fail(ExitOther, "The enrollment is not finished. The service goes on with it; \"%s status\" shows the result.", Name)
	case last.EnrollError != "":
		return fail(ExitFailed, "%s", last.EnrollError)
	}
	return c.connected(ctx, last)
}

func good(s ipc.State) bool { return s == ipc.StateProtected || s == ipc.StateTrusted }

// connected prints the result: who protects, and how each address of the server did.
func (c *call) connected(ctx context.Context, s ipc.Status) error {
	c.printf("%s", s.Message)
	if s.Device != "" {
		c.printf(" This computer is %q.", s.Device)
	}
	c.printf("\n")
	if a, err := c.ask(ctx, ipc.Request{Op: ipc.OpDoctor}); err == nil {
		for _, f := range a.Findings {
			if f.Code == platform.FindingEndpoint {
				c.finding(f)
			}
		}
	}
	c.privacy(s)
	if !good(s.State) {
		return fail(ExitOther, "This computer is enrolled. \"%s doctor\" looks for what keeps it from being protected.", Name)
	}
	return nil
}
