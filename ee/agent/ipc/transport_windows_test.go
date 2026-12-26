package ipc

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func wine() bool {
	return windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil
}

// TestPipes needs an administrator: nobody else can make the pipes. That a normal user
// cannot use the admin pipe is in package systemtest, which has one.
func TestPipes(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		if l, err := Listen(false); err == nil && !wine() {
			_ = l.Close()
			t.Error("a normal user has taken the place of the service")
		}
		t.Skip("only an administrator can make the pipes")
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, admin := range []bool{true, false} {
		if _, err := Dial(t.Context(), admin); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("no service: %v", err)
		}
		l, err := Listen(admin)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Listen(admin); !errors.Is(err, ErrRunning) {
			t.Errorf("a second service: %v", err)
		}
		if wine() {
			_ = l.Close()
			continue // it connects a client to the instance that only keeps the name
		}
		users := make(chan string, 1)
		go func() {
			c, err := l.Accept()
			if err != nil {
				users <- err.Error()
				return
			}
			defer func() { _ = c.Close() }()
			who, err := User(c)
			if err != nil {
				who = err.Error()
			}
			// The thread has its own identity again.
			if token := windows.GetCurrentThreadToken(); token != 0 {
				if _, err := token.GetTokenUser(); err == nil {
					who += " and the thread still has it"
				}
			}
			users <- who
		}()
		var c net.Conn
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if c, err = Dial(ctx, admin); err != nil {
			t.Fatal(err)
		}
		if who := <-users; who != me.User.Sid.String() {
			t.Errorf("admin %v: the caller is %q", admin, who)
		}
		cancel()
		_, _ = c.Close(), l.Close()
	}
	if _, err := User(nil); err == nil {
		t.Error("no connection has a user")
	}
}
