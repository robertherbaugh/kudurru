// Package cli is the command line of the Kudurru Agent (dev-docs/device-agent.md 11.8).
//
// A command talks to the service over package ipc. What it needs from the operating system
// comes in as an Env, so that everything here runs in tests. The service never sees a path:
// the command reads and writes files with the rights of whoever started it (11.10, rule 3).
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/internal/version"
)

// Name is the name of the program.
const Name = "kudurru-agent"

// The exit codes.
const (
	ExitOK         = 0
	ExitFailed     = 1
	ExitUsage      = 2
	ExitOther      = 3 // status: not protected; enroll: not finished yet
	ExitNotRunning = 4
)

// Env is what a command knows of the machine and of the person in front of it.
type Env struct {
	GOOS   string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Typed says that a person types the standard input.
	Typed bool
	// Terminal opens the terminal of the person, whatever the standard input is. An answer
	// is only read from there.
	Terminal func() (io.ReadWriteCloser, error)
	// Clipboard returns the text of the clipboard.
	Clipboard func() (string, error)
	// Box shows a message box of this process, and asks yes or no when question is set
	// (11.10, rule 7). nil means that the system has none; the terminal then does.
	Box func(title, text string, question bool) (bool, error)
	// Dial opens an endpoint of the service (ipc.Dial).
	Dial func(ctx context.Context, admin bool) (net.Conn, error)
	// Admin reports whether the command runs with administrator rights.
	Admin func() bool
	// Homes are the home folders in which doctor looks for the settings of browsers.
	Homes []string
	// System is the part of the commands that works without a running service.
	System System
}

// System carries out what needs the operating system. Every method but Run needs
// administrator rights.
type System interface {
	// Run is the service itself. It returns when the system or an administrator ends it.
	Run(ctx context.Context) error
	// Install puts the program and the state folder in their places, checks owner and
	// rights (11.10, rules 1 and 2), and registers and starts the service. It returns the
	// place of the program.
	Install(ctx context.Context, o InstallOptions) (program string, err error)
	// Allowed checks the removal code of a protected group without the service. It is a
	// *ipc.Refusal when the code is missing or wrong.
	Allowed(ctx context.Context, code string) error
	// Stop ends the service and keeps the system from starting it again before the next
	// boot. A service that does not run or does not exist is a success.
	Stop(ctx context.Context) error
	// Restore undoes the journal. The service does not run.
	Restore(ctx context.Context, code string) error
	// Uninstall undoes the journal, leaves the server, and removes the files, the service
	// and the program. The service does not run.
	Uninstall(ctx context.Context, o UninstallOptions) error
}

// InstallOptions are the options of install.
type InstallOptions struct {
	// Preview is what macOS asks for in this release (14.1).
	Preview bool
	// Packaged says that an installer has put the program in its place and starts the
	// service. Link is then stored for the service, which uses it when it starts; Reenroll
	// lets it replace an enrollment. Without Packaged, Link is empty.
	Packaged bool
	Link     string
	Reenroll bool
	Code     string // the removal code, for Reenroll
	// HideTray and AllowServer are the properties HIDE_TRAY and ALLOW_SERVER of the MSI
	// package (15.2).
	HideTray, AllowServer bool
}

// UninstallOptions are the options of uninstall.
type UninstallOptions struct {
	Code string
	// KeepState leaves the enrollment for a later installation.
	KeepState bool
	// Packaged leaves the program and the registration of the service to the package that
	// is being removed.
	Packaged bool
	// Unattended asks for no removal code (11.9).
	Unattended bool
}

// command is one entry of the command line. The help text and the page of the
// documentation are made from the same fields.
type command struct {
	name  string
	usage []string // the arguments, one synopsis per line
	short string   // a sentence without a full stop
	long  string   // paragraphs; quotes stand around what is typed, and around nothing else
	admin bool     // needs administrator rights, always
	flags func(*flag.FlagSet, *options)
	run   func(context.Context, *call) error
	// examples are complete lines.
	examples []string
}

// options are the flags of all commands.
type options struct {
	json, watch, yes, replace, clipboard bool
	preview, keepState, msi, packaged    bool
	name, code, link, bundle             string
	reenroll, hideTray, allowServer      string // properties of the MSI package, often empty
	wait, trace                          time.Duration
}

// call is one run of a command.
type call struct {
	*Env
	cmd   *command
	flags *flag.FlagSet
	args  []string
	opts  options
}

// exit ends the program with a code. message is printed when it is not empty.
type exit struct {
	code    int
	message string
}

func (e *exit) Error() string { return e.message }

func fail(code int, format string, args ...any) error {
	return &exit{code: code, message: fmt.Sprintf(format, args...)}
}

func commands() []*command {
	return []*command{
		installCommand, enrollCommand, statusCommand, pauseCommand, resumeCommand, doctorCommand, uninstallCommand, restoreCommand,
		{name: "run", short: "Run the service in the foreground", long: "The system starts this command. By hand it is only useful to look for a defect.", run: runService},
		{name: "version", short: "Print the version", run: printVersion},
	}
}

// Main runs the command line and returns the exit code.
func Main(ctx context.Context, env *Env, args []string) int {
	err := dispatch(ctx, env, args)
	if err == nil {
		return ExitOK
	}
	code, text := ExitFailed, "error: "+err.Error()
	if e := (*exit)(nil); errors.As(err, &e) {
		if code, text = e.code, e.message; text == "" {
			return code
		}
	}
	// The text can hold the words of the system or of the service.
	_, _ = fmt.Fprintf(env.Stderr, "%s\n", ipc.PlainText(text, 2000, true))
	return code
}

func dispatch(ctx context.Context, env *Env, args []string) error {
	if len(args) == 0 || args[0] == "help" && len(args) == 1 || isHelp(args[0]) {
		return overview(env.Stdout)
	}
	if args[0] == "help" {
		args = []string{args[1], "-h"}
	}
	if args[0] == "--version" {
		args[0] = "version"
	}
	for _, c := range commands() {
		if c.name != args[0] {
			continue
		}
		call := &call{Env: env, cmd: c}
		call.flags = c.flagSet(&call.opts)
		rest, err := parse(call.flags, args[1:])
		if errors.Is(err, flag.ErrHelp) {
			return c.help(env.Stdout)
		}
		if err != nil {
			return fail(ExitUsage, "%v\n%s", err, c.synopsis())
		}
		call.args = rest
		if c.admin && env.Admin != nil && !env.Admin() {
			return call.needsAdmin()
		}
		return call.explain(c.run(ctx, call))
	}
	return fail(ExitUsage, "there is no command %q; %s help lists them", ipc.PlainText(args[0], 40, false), Name)
}

func isHelp(s string) bool { return s == "-h" || s == "-help" || s == "--help" }

func (c *command) flagSet(o *options) *flag.FlagSet {
	fs := flag.NewFlagSet(c.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if c.flags != nil {
		c.flags(fs, o)
	}
	return fs
}

// parse also accepts flags after the arguments, as in "enroll LINK --yes".
func parse(fs *flag.FlagSet, args []string) (rest []string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		if n := len(args) - fs.NArg(); n > 0 && args[n-1] == "--" {
			return append(rest, fs.Args()...), nil
		}
		rest, args = append(rest, fs.Arg(0)), fs.Args()[1:]
	}
}

func (c *command) synopsis() string {
	usage := c.usage
	if len(usage) == 0 {
		usage = []string{""}
	}
	lines := make([]string, len(usage))
	for i, u := range usage {
		lines[i] = strings.TrimSpace(Name + " " + c.name + " " + u)
	}
	return "usage: " + strings.Join(lines, "\n       ")
}

func overview(w io.Writer) error {
	var b strings.Builder
	b.WriteString("Kudurru Agent keeps the DNS of this computer on its owner's server.\n\n")
	for _, c := range commands() {
		fmt.Fprintf(&b, "  %-10s %s\n", c.name, c.short)
	}
	fmt.Fprintf(&b, "\n%s <command> --help says more about a command.\n", Name)
	_, err := io.WriteString(w, b.String())
	return err
}

func (c *command) help(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s.\n\n%s\n", c.short, c.synopsis())
	if c.long != "" {
		fmt.Fprintf(&b, "\n%s\n", wrap(c.long, 80))
	}
	if f := c.flagHelp(); f != "" {
		fmt.Fprintf(&b, "\nOptions:\n%s", f)
	}
	if len(c.examples) > 0 {
		fmt.Fprintf(&b, "\nExamples:\n  %s\n", strings.Join(c.examples, "\n  "))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// wrap breaks paragraphs into lines for a terminal.
func wrap(s string, width int) string {
	var b strings.Builder
	for i, p := range strings.Split(s, "\n\n") {
		if i > 0 {
			b.WriteString("\n\n")
		}
		column := 0
		for _, word := range strings.Fields(p) {
			switch {
			case column == 0:
			case column+1+len(word) > width:
				b.WriteByte('\n')
				column = 0
			default:
				b.WriteByte(' ')
				column++
			}
			b.WriteString(word)
			column += len(word)
		}
	}
	return b.String()
}

// flagHelp lists the options. One without a description is for installers and is left out.
func (c *command) flagHelp() string {
	var b strings.Builder
	c.flagSet(new(options)).VisitAll(func(f *flag.Flag) {
		if f.Usage == "" {
			return
		}
		arg, usage := flag.UnquoteUsage(f)
		fmt.Fprintf(&b, "  %-18s %s\n", strings.TrimSpace("--"+f.Name+" "+arg), usage)
	})
	return b.String()
}

// max refuses more arguments than the command has.
func (c *call) max(n int) error {
	if len(c.args) > n {
		return fail(ExitUsage, "too many arguments\n%s", c.cmd.synopsis())
	}
	return nil
}

// ask sends one request to the service.
func (c *call) ask(ctx context.Context, r ipc.Request) (ipc.Response, error) {
	var out ipc.Response
	err := c.stream(ctx, r, func(a ipc.Response) error { out = a; return nil })
	return out, err
}

func (c *call) stream(ctx context.Context, r ipc.Request, f func(ipc.Response) error) error {
	conn, err := c.Dial(ctx, r.Op.Admin())
	if err != nil {
		return err
	}
	return ipc.Stream(ctx, conn, r, f)
}

func (c *call) status(ctx context.Context) (ipc.Status, error) {
	a, err := c.ask(ctx, ipc.Request{Op: ipc.OpStatus})
	if err != nil {
		return ipc.Status{}, err
	}
	if a.Status == nil {
		return ipc.Status{}, errors.New("the service sent no status; the command and the service may have different versions")
	}
	return clean(*a.Status), nil
}

// clean removes once more what a terminal could obey (11.10, rule 9).
func clean(s ipc.Status) ipc.Status {
	for _, t := range []*string{&s.Message, &s.Server, &s.Device, &s.Endpoint, &s.SignInURL, &s.SignInCode, &s.EnrollError, &s.Version} {
		*t = ipc.PlainText(*t, 3000, false) // an address may have 2,048 characters
	}
	s.Notice = ipc.PlainText(s.Notice, 2000, true)
	s.Logging.Notice = s.Notice
	if s.Alert != nil {
		s.Alert = &ipc.Alert{ID: s.Alert.ID, Text: ipc.PlainText(s.Alert.Text, 1000, false)}
	}
	return s
}

// explain turns the two errors of ipc.Dial into the next step.
func (c *call) explain(err error) error {
	switch {
	case errors.Is(err, ipc.ErrDenied):
		return c.needsAdmin()
	case errors.Is(err, ipc.ErrNotRunning):
		return fail(ExitNotRunning, "%v.\nTo start it: %s", ipc.ErrNotRunning, startLine(c.GOOS))
	}
	return err
}

func startLine(goos string) string {
	switch goos {
	case "windows":
		return "sc.exe start KudurruAgent (as administrator)"
	case "darwin":
		return "sudo launchctl bootstrap system /Library/LaunchDaemons/io.kudurru.agent.plist"
	default:
		return "sudo systemctl start kudurru-agent"
	}
}

// needsAdmin says the exact line to run, without a link or a code that was in this one.
func (c *call) needsAdmin() error {
	line := Name + " " + c.cmd.name
	c.flags.Visit(func(f *flag.Flag) {
		if f.Usage == "" {
			return
		}
		line += " --" + f.Name
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			return
		}
		value := quoted(f.Value.String())
		if f.Name == "code" || f.Name == "link" && !strings.HasPrefix(f.Value.String(), "@") {
			value, _ = flag.UnquoteUsage(f)
		}
		line += " " + value
	})
	for _, a := range c.args {
		if a != "-" && !strings.HasPrefix(a, "@") && c.cmd.name == "enroll" {
			a = "-" // the link again, but not on the command line
		}
		line += " " + quoted(a)
	}
	if c.GOOS == "windows" {
		return fail(ExitFailed, "This needs administrator rights. Open a terminal with \"Run as administrator\" and run:\n  %s", line)
	}
	return fail(ExitFailed, "This needs administrator rights. Run:\n  %s", c.asAdmin(line))
}

// asAdmin is a line that a person can copy.
func (c *call) asAdmin(line string) string {
	if c.GOOS == "windows" {
		return line + " (as administrator)"
	}
	return "sudo " + line
}

func quoted(s string) string {
	s = ipc.PlainText(s, 300, false)
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./@:") == "" {
		return s
	}
	return "\"" + strings.ReplaceAll(s, "\"", "") + "\""
}

func (c *call) printf(format string, args ...any) { _, _ = fmt.Fprintf(c.Stdout, format, args...) }

func runService(ctx context.Context, c *call) error {
	if err := c.max(0); err != nil {
		return err
	}
	return c.System.Run(ctx)
}

func printVersion(_ context.Context, c *call) error {
	info := version.Get()
	c.printf("%s %s (%s, %s, %s)\n", Name, info.Version, info.Commit, info.Date, info.Platform)
	return nil
}
