package osdarwin

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Label is the name of the daemon.
const Label = "io.kudurru.agent"

const (
	plistFile = "/Library/LaunchDaemons/" + Label + ".plist"
	domain    = "system"
	job       = domain + "/" + Label

	stops = 20 * time.Second // how long the daemon may need to put DNS back

	// The icon has a job in the session of every person who logs in. Its application has
	// the same name.
	iconLabel = Label + ".icon"
	iconPlist = "/Library/LaunchAgents/" + iconLabel + ".plist"
	// The settings of macOS list a job by the file of its program.
	appProgram = "Kudurru Agent"
	appIcon    = "icon" // the file with the picture, without its extension
)

const (
	plistHead = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`
	plistEnd = `</dict>
</plist>
`
)

func escaped(text string) (string, error) {
	var out strings.Builder
	err := xml.EscapeText(&out, []byte(text))
	return out.String(), err
}

// plist is what launchd reads. It starts the daemon at every boot and again after it has
// ended, at once: a closed group has no DNS meanwhile. A lower priority than that of the
// programs of the user would slow down all of them. The umask is 022, in decimal: every user
// has to reach the socket for the status, in a folder that the daemon makes at each start.
// Whatever is private gets its mode when it is made.
func plist(program string) (string, error) {
	name, err := escaped(program)
	if err != nil {
		return "", err
	}
	return plistHead + `	<key>Label</key>
	<string>` + Label + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + name + `</string>
		<string>run</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>1</integer>
	<key>ExitTimeOut</key>
	<integer>` + fmt.Sprint(int(stops.Seconds())) + `</integer>
	<key>ProcessType</key>
	<string>Interactive</string>
	<key>Umask</key>
	<integer>18</integer>
` + plistEnd, nil
}

// sessionPlist is the job of the icon. launchd starts it once in each session with a
// desktop, without the window, and leaves it alone when the person ends it.
func sessionPlist(program string) (string, error) {
	name, err := escaped(program)
	if err != nil {
		return "", err
	}
	return plistHead + `	<key>Label</key>
	<string>` + iconLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + name + `</string>
		<string>icon</string>
	</array>
	<key>LimitLoadToSessionType</key>
	<string>Aqua</string>
	<key>RunAtLoad</key>
	<true/>
	<key>ProcessType</key>
	<string>Interactive</string>
` + plistEnd, nil
}

// infoPlist describes the application. LSUIElement keeps it out of the Dock. A second start
// in one session goes to the one that runs, which then opens its window; macOS needs no key
// for that. LSMultipleInstancesProhibited would keep a second person out who is logged in.
func infoPlist(version string) (string, error) {
	v, err := escaped(version)
	if err != nil {
		return "", err
	}
	return plistHead + `	<key>CFBundleIdentifier</key>
	<string>` + iconLabel + `</string>
	<key>CFBundleName</key>
	<string>Kudurru Agent</string>
	<key>CFBundleExecutable</key>
	<string>` + appProgram + `</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleIconFile</key>
	<string>` + appIcon + `</string>
	<key>CFBundleShortVersionString</key>
	<string>` + v + `</string>
	<key>CFBundleVersion</key>
	<string>` + v + `</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSHighResolutionCapable</key>
	<true/>
` + plistEnd, nil
}

// daemon starts and stops the job of launchd.
type daemon struct {
	run  runner
	wait func(context.Context, time.Duration) error // tests do not wait
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (d daemon) loaded(ctx context.Context) bool {
	_, err := d.run(ctx, launchctl, "print", job)
	return err == nil
}

// start loads the job, which starts it. launchd may still be busy with the old one.
func (d daemon) start(ctx context.Context) error {
	// Somebody may have switched it off, and that outlives the file.
	if _, err := d.run(ctx, launchctl, "enable", job); err != nil {
		return fmt.Errorf("the service cannot be switched on: %w", err)
	}
	var err error
	for range 10 {
		if _, err = d.run(ctx, launchctl, "bootstrap", domain, plistFile); err == nil || d.loaded(ctx) {
			return nil
		}
		if wait := d.wait(ctx, time.Second); wait != nil {
			return wait
		}
	}
	return fmt.Errorf("the service does not start: %w", err)
}

// stop unloads the job. launchd ends the process, after a while by force, and loads the
// job again at the next boot. A job that is not loaded is a success.
func (d daemon) stop(ctx context.Context) error {
	if !d.loaded(ctx) {
		return nil
	}
	_, err := d.run(ctx, launchctl, "bootout", job)
	for range int(stops.Seconds()) + 10 {
		if !d.loaded(ctx) {
			return nil
		}
		if wait := d.wait(ctx, time.Second); wait != nil {
			return wait
		}
	}
	return errors.Join(errors.New("the service does not stop"), err)
}

// session is where launchd has the jobs of a person who is logged in at the screen.
func session(uid uint32) string { return fmt.Sprintf("gui/%d", uid) }

// showIcon starts the job of the icon for a person, in place of an old one.
func (d daemon) showIcon(ctx context.Context, uid uint32) error {
	d.endIcon(ctx, uid)
	var err error
	for range 10 {
		if _, err = d.run(ctx, launchctl, "bootstrap", session(uid), iconPlist); err == nil {
			return nil
		}
		if wait := d.wait(ctx, time.Second); wait != nil {
			return wait
		}
	}
	return fmt.Errorf("the icon does not start before the next login: %w", err)
}

// endIcon unloads the job for the person at the screen and ends the program for everybody,
// also one that somebody has opened. An error says only that there was none.
func (d daemon) endIcon(ctx context.Context, uid uint32) {
	if uid != 0 {
		_, _ = d.run(ctx, launchctl, "bootout", session(uid)+"/"+iconLabel)
	}
	_, _ = d.run(ctx, killall, appProgram)
}
