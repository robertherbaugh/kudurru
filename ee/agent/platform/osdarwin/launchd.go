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
)

// plist is what launchd reads. It starts the daemon at every boot and again after it has
// ended, at once: a closed group has no DNS meanwhile. A lower priority than that of the
// programs of the user would slow down all of them. The umask is 022, in decimal: every user
// has to reach the socket for the status, in a folder that the daemon makes at each start.
// Whatever is private gets its mode when it is made.
func plist(program string) (string, error) {
	var name strings.Builder
	if err := xml.EscapeText(&name, []byte(program)); err != nil {
		return "", err
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + Label + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + name.String() + `</string>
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
</dict>
</plist>
`, nil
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
