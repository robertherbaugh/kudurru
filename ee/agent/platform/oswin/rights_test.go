package oswin

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const (
	users          = "S-1-5-32-545"
	authenticated  = "S-1-5-11"
	everyone       = "S-1-1-0"
	somebody       = "S-1-5-21-1111111111-2222222222-3333333333-1001"
	allAppPackages = "S-1-15-2-1"
	readExecute    = 0x1200a9
	modify         = 0x1301bf
	fullControl    = 0x1f01ff
)

// The rights that Windows 11 gives to these folders. The numbers are those of icacls.
func root() object {
	return object{Path: `C:\`, Folder: true, Owner: sidTrustedInstaller, Allows: []entry{
		{sidAdministrators, 0x3, fullControl}, {sidSystem, 0x3, fullControl}, {users, 0x3, readExecute},
		{authenticated, 0xb, modify}, {authenticated, 0x0, mayAddFolder},
	}}
}

func programFiles() object {
	return object{Path: `C:\Program Files`, Folder: true, Owner: sidTrustedInstaller, Allows: []entry{
		{sidTrustedInstaller, 0x0, fullControl}, {sidTrustedInstaller, 0xa, mayAll}, {sidSystem, 0x0, modify}, {sidSystem, 0xb, mayAll},
		{sidAdministrators, 0x0, modify}, {sidAdministrators, 0xb, mayAll}, {users, 0x0, readExecute}, {users, 0xb, 0xa0000000},
		{sidCreatorOwner, 0xb, mayAll}, {allAppPackages, 0x0, readExecute},
	}}
}

func agentFolder() object {
	return object{Path: `C:\Program Files\Kudurru Agent`, Folder: true, Owner: sidAdministrators, Allows: []entry{
		{sidTrustedInstaller, 0x10, fullControl}, {sidSystem, 0x10, fullControl}, {sidAdministrators, 0x13, fullControl}, {users, 0x10, readExecute}, {sidCreatorOwner, 0x1b, mayAll},
	}}
}

func program() object {
	return object{Path: `C:\Program Files\Kudurru Agent\kudurru-agent.exe`, Owner: sidSystem, Allows: []entry{{sidSystem, 0x10, fullControl}, {sidAdministrators, 0x10, fullControl}, {users, 0x10, readExecute}}}
}

func TestCheckProgram(t *testing.T) {
	good := func() []object { return []object{program(), agentFolder(), programFiles(), root()} }
	if err := checkProgram(good()); err != nil {
		t.Fatalf("a normal installation: %v", err)
	}
	allow := func(i int, e entry) func([]object) {
		return func(p []object) { p[i].Allows = append(p[i].Allows, e) }
	}
	for name, change := range map[string]func([]object){
		"the program is writable":                 allow(0, entry{users, 0, mayAddFile}),
		"the program can be replaced":             allow(0, entry{somebody, 0, mayDelete}),
		"the program is a link":                   func(p []object) { p[0].Link = true },
		"the program belongs to a user":           func(p []object) { p[0].Owner = somebody },
		"files can be added beside it":            allow(1, entry{authenticated, 0, mayAddFile}),
		"folders can be added beside it":          allow(1, entry{authenticated, 0, mayAddFolder}),
		"its folder belongs to a user":            func(p []object) { p[1].Owner = somebody },
		"its folder is a junction":                func(p []object) { p[1].Link = true },
		"its folder has no access list":           func(p []object) { p[1].NoList = true },
		"what is in the folder can be deleted":    allow(1, entry{everyone, 0, mayDeleteChild}),
		"the rights of the folder can be changed": allow(1, entry{users, 0, mayWriteDAC}),
		"the owner can be changed":                allow(2, entry{users, 0, mayWriteOwner}),
		"Program Files can be written":            allow(2, entry{users, 0, mayWrite}),
		"Program Files is open":                   allow(2, entry{everyone, 0, mayAll}),
		"files can be added to Program Files":     allow(2, entry{users, 0, mayAddFile}),
		"the maximum is allowed":                  allow(2, entry{users, 0, mayMaximum}),
		"the disk can be emptied":                 allow(3, entry{authenticated, 0, mayDeleteChild}),
		"a file is in the way":                    func(p []object) { p[2].Folder = false },
		"a folder is in the place of the program": func(p []object) { p[0].Folder = true },
	} {
		p := good()
		change(p)
		if checkProgram(p) == nil {
			t.Errorf("accepted although %s", name)
		}
	}
	// These change nothing for a user.
	for name, change := range map[string]func([]object){
		"an entry for what is below":   allow(2, entry{users, 0xb, mayAll}),
		"the rights of the owner":      allow(1, entry{sidOwnerRights, 0, fullControl}),
		"a user may add a folder to C": allow(3, entry{users, 0x2, mayAddFolder}),
	} {
		p := good()
		change(p)
		if err := checkProgram(p); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if checkProgram(nil) == nil || checkProgram(good()[:2]) == nil {
		t.Error("an incomplete path was accepted")
	}
}

func TestCheckState(t *testing.T) {
	for name, c := range map[string]struct {
		o  object
		ok bool
	}{
		"made by an administrator":  {object{Folder: true, Owner: sidAdministrators}, true},
		"made by SYSTEM, too open":  {object{Folder: true, Owner: sidSystem, Allows: []entry{{users, 0x3, modify}}}, true}, // corrected afterwards
		"made by a user":            {object{Folder: true, Owner: somebody}, false},
		"a junction":                {object{Folder: true, Link: true, Owner: sidAdministrators}, false},
		"a file":                    {object{Owner: sidAdministrators}, false},
		"belongs to CREATOR OWNER":  {object{Folder: true, Owner: sidCreatorOwner}, false},
		"belongs to nobody we know": {object{Folder: true}, false},
	} {
		if err := checkState(c.o); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !strings.Contains(stateRights, "D:P") || strings.Count(stateRights, "(") != 2 {
		t.Error("others than SYSTEM and the administrators have rights in the state folder")
	}
}

// TestTakeOver: a user who sees the setup of a folder that he can write to adds a file at
// the last moment.
func TestTakeOver(t *testing.T) {
	shut, planted := false, false
	folder := func() object {
		o := object{Folder: true, Owner: sidAdministrators, Allows: []entry{{sidAdministrators, 0x3, fullControl}}}
		if !shut {
			o.Allows = append(o.Allows, entry{users, 0x3, modify})
		}
		return o
	}
	try := func() error {
		return takeOver(folder(), func() error {
			if planted {
				return errForeignState
			}
			return nil
		}, func() error {
			planted, shut = planted || !shut, true
			return nil
		})
	}
	for i := range 3 {
		if err := try(); !errors.Is(err, errForeignState) {
			t.Errorf("try %d: the file of the user is part of the state: %v", i, err)
		}
	}
	planted = false // deleted by an administrator
	if err := try(); err != nil {
		t.Error(err)
	}
	if err := takeOver(object{Folder: true, Owner: somebody}, func() error { return nil }, func() error {
		t.Error("the folder of a user was changed")
		return nil
	}); err == nil {
		t.Error("took the folder of a user")
	}
	bad := errors.New("access denied")
	if err := takeOver(folder(), func() error { return nil }, func() error { return bad }); !errors.Is(err, bad) {
		t.Errorf("hides that the folder is still open: %v", err)
	}
}

func TestTrustedFile(t *testing.T) {
	looked := ""
	good := func(p string) error { looked = p; return nil }
	for path, want := range map[string]bool{
		`C:\Program Files\Other DNS\dns.exe`: true,
		`\\192.0.2.1\share\dns.exe`:          false,
		`\\?\UNC\server\share\dns.exe`:       false,
		`\Device\Mup\server\share\dns.exe`:   false,
		`dns.exe`:                            false,
		``:                                   false,
	} {
		looked = ""
		if got := trustedFile(path, good); got != want {
			t.Errorf("%s: %v", path, got)
		}
		if !want && looked != "" {
			t.Errorf("%s was opened", path)
		}
	}
	if trustedFile(`C:\Users\x\dns.exe`, func(string) error { return errors.New("a user can change it") }) {
		t.Error("the file of a user is trusted")
	}
}

func TestParents(t *testing.T) {
	for path, want := range map[string][]string{
		`C:\Program Files\Kudurru Agent\kudurru-agent.exe`: {`C:\Program Files\Kudurru Agent`, `C:\Program Files`, `C:\`},
		`D:\x`:             {`D:\`},
		`\\server\share\x`: nil,
		`relative\x`:       nil,
		``:                 nil,
	} {
		if got := parents(path); !slices.Equal(got, want) {
			t.Errorf("%s: %q", path, got)
		}
	}
}
