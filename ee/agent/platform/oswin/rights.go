package oswin

import (
	"errors"
	"fmt"
	"strings"
)

// Rules 1 and 2 of dev-docs/device-agent.md 11.10: who may change the program, the folder
// of the state and the folders above them. The judgment is here, on plain data;
// folder_windows.go reads owners and access lists.

// The accounts that may.
const (
	sidSystem           = "S-1-5-18"
	sidAdministrators   = "S-1-5-32-544"
	sidTrustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	sidCreatorOwner     = "S-1-3-0"
	sidOwnerRights      = "S-1-3-4"
)

// Access rights of files and folders.
const (
	mayAddFile        = 0x2 // or write the data of a file
	mayAddFolder      = 0x4 // or append to a file
	mayWriteEA        = 0x10
	mayDeleteChild    = 0x40
	mayWriteAttribute = 0x100
	mayDelete         = 0x10000
	mayWriteDAC       = 0x40000
	mayWriteOwner     = 0x80000
	mayMaximum        = 0x2000000
	mayAll            = 0x10000000
	mayWrite          = 0x40000000

	anyChange = mayAddFile | mayAddFolder | mayWriteEA | mayDeleteChild | mayWriteAttribute | mayDelete | mayWriteDAC | mayWriteOwner | mayMaximum | mayAll | mayWrite
)

// inheritOnly is the flag of an entry that does not count for the object itself.
const inheritOnly = 0x8

// entry allows an account something. Entries that forbid are left out: they never make
// anything safe that would not be safe without them.
type entry struct {
	SID   string
	Flags uint8
	Mask  uint32
}

// object is a file or a folder with what its security descriptor says.
type object struct {
	Path   string
	Folder bool
	Link   bool // a reparse point: a junction, a symbolic link
	Owner  string
	NoList bool // without an access list everybody may do everything
	Allows []entry
}

func trusted(sid string) bool {
	return sid == sidSystem || sid == sidAdministrators || sid == sidTrustedInstaller
}

// onlyAdministrators returns an error unless nobody but SYSTEM, the administrators and
// TrustedInstaller can do what mask says to o.
func (o object) onlyAdministrators(mask uint32) error {
	switch {
	case o.Link:
		return fmt.Errorf("%s is a link to another place", o.Path)
	case !trusted(o.Owner):
		return fmt.Errorf("%s does not belong to the administrators of this computer", o.Path)
	case o.NoList:
		return fmt.Errorf("every user can change %s", o.Path)
	}
	for _, e := range o.Allows {
		if e.Flags&inheritOnly != 0 || e.Mask&mask == 0 || trusted(e.SID) || e.SID == sidOwnerRights || e.SID == sidCreatorOwner {
			continue
		}
		return fmt.Errorf("a user without administrator rights can change %s", o.Path)
	}
	return nil
}

// checkProgram judges the program file, its folder and all folders above it, in that
// order. In a folder further up a user may add a folder of another name, as he may in
// the root of every disk of Windows; that changes nothing below the others.
func checkProgram(path []object) error {
	if len(path) < 3 || path[0].Folder {
		return errors.New("the place of the program is not complete")
	}
	for i, o := range path {
		if i > 0 && !o.Folder {
			return fmt.Errorf("%s is not a folder", o.Path)
		}
		mask := uint32(anyChange)
		if i > 1 {
			mask &^= mayAddFolder
		}
		if err := o.onlyAdministrators(mask); err != nil {
			return err
		}
	}
	return nil
}

// errForeignState is why the setup refuses a folder that a user has made before it.
var errForeignState = errors.New("delete this folder, or rename it, and try again")

// checkState judges the folder of the state before its rights are corrected: a folder
// that a user made could hold files that he can still change.
func checkState(o object) error {
	switch {
	case o.Link:
		return fmt.Errorf("%s is a link to another place; %w", o.Path, errForeignState)
	case !o.Folder:
		return fmt.Errorf("%s is not a folder; %w", o.Path, errForeignState)
	case o.Owner != sidSystem && o.Owner != sidAdministrators:
		return fmt.Errorf("%s was made by a user of this computer and not by the agent; %w", o.Path, errForeignState)
	default:
		return nil
	}
}

// stateRights is the security descriptor of the state folder: it belongs to the
// administrators, and they and SYSTEM may do everything in it, nobody else anything. "P"
// keeps the entries of %ProgramData% out, where every user may add files.
const stateRights = "O:BAG:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// trustedFile reports whether the service may open the file of a program that somebody
// else has started, only to show its name. It may not if a user can choose the file: with
// a path such as \\server\share\x.exe Windows would sign in to that server as this
// computer, and any other one would bring its content into a process of LocalSystem.
func trustedFile(path string, check func(program string) error) bool {
	return parents(path) != nil && check(path) == nil
}

// takeOver takes a state folder that is there already: it shuts the folder first and
// looks at the content then, always. The other way round a user could add a file in
// between, and a look at open folders only would trust that file the next time.
func takeOver(o object, content, shut func() error) error {
	if err := checkState(o); err != nil {
		return err
	}
	if err := shut(); err != nil {
		return err
	}
	return content()
}

// parents returns the folders above a path of a disk, nearest first: for
// `C:\Program Files\X\y.exe` they are `C:\Program Files\X`, `C:\Program Files` and `C:\`.
func parents(path string) []string {
	if len(path) < 3 || path[1:3] != `:\` {
		return nil
	}
	var out []string
	for {
		i := strings.LastIndexByte(path, '\\')
		if i <= 2 {
			return append(out, path[:3])
		}
		path = path[:i]
		out = append(out, path)
	}
}
