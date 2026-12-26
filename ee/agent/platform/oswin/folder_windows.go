package oswin

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	folderName  = "Kudurru Agent"
	programName = "kudurru-agent.exe"

	// programRights and programFolderRights let everybody read and start the program and
	// only SYSTEM and the administrators change it.
	programFolderRights = "O:BAG:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"
	programRights       = "O:BAG:BAD:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)"
)

// programFolder asks Windows, not the environment, which whoever started the process could
// have changed.
func programFolder() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, folderName), nil
}

func withRights(sddl string) (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

// makeFolder makes a folder with its rights in one step, so that there is no moment at
// which others could add something.
func makeFolder(path, sddl string) error {
	sa, err := withRights(sddl)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		return &fs.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

// openItself opens a file or a folder and not what it may point to.
func openItself(path string, access uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(name, access|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return h, nil
}

// examine reads what the rules of rights.go judge.
func examine(path string, h windows.Handle) (object, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return object{}, &fs.PathError{Op: "stat", Path: path, Err: err}
	}
	o := object{
		Path: path, Folder: info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
		Link: info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0,
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return object{}, fmt.Errorf("the rights of %s cannot be read: %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return object{}, fmt.Errorf("the owner of %s cannot be read: %w", path, err)
	}
	o.Owner = owner.String()
	list, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && list == nil {
		o.NoList = true
		return o, nil
	}
	if err != nil {
		return object{}, fmt.Errorf("the rights of %s cannot be read: %w", path, err)
	}
	for i := range uint32(list.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, i, &ace); err != nil {
			return object{}, fmt.Errorf("the rights of %s cannot be read: %w", path, err)
		}
		const allowed, denied, deniedObject, conditional, deniedConditional, deniedConditionalObject = 0, 1, 6, 9, 10, 12
		switch ace.Header.AceType {
		case allowed, conditional: // a condition is taken as true
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // G103: a structure of the system
			o.Allows = append(o.Allows, entry{SID: sid.String(), Flags: ace.Header.AceFlags, Mask: uint32(ace.Mask)})
		case denied, deniedObject, deniedConditional, deniedConditionalObject:
		default: // unknown, so it may allow anything to anybody
			o.Allows = append(o.Allows, entry{Flags: ace.Header.AceFlags, Mask: anyChange})
		}
	}
	return o, nil
}

func look(path string) (object, error) {
	h, err := openItself(path, 0)
	if err != nil {
		return object{}, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return examine(path, h)
}

// checkPlace judges the installed program and everything above it.
func checkPlace(program string) error {
	var path []object
	for _, p := range append([]string{program}, parents(program)...) {
		o, err := look(p)
		if err != nil {
			return err
		}
		path = append(path, o)
	}
	return checkProgram(path)
}

// InstallProgram implements platform.OS.
func (s *system) InstallProgram(src string) (dst string, err error) {
	folder, err := programFolder()
	if err != nil {
		return "", err
	}
	return installProgram(src, folder, checkPlace)
}

func installProgram(src, folder string, check func(string) error) (_ string, err error) {
	dst := filepath.Join(folder, programName)
	have, err := os.Stat(dst)
	if err == nil {
		if from, err := os.Stat(src); err != nil {
			return "", err
		} else if os.SameFile(have, from) {
			return dst, check(dst)
		}
	}
	made := false
	switch err := makeFolder(folder, programFolderRights); {
	case err == nil:
		made = true
	case !errors.Is(err, fs.ErrExist):
		return "", err
	}
	undo := func() {}
	defer func() {
		if err != nil {
			undo()
			if made {
				_ = os.Remove(folder)
			}
		}
	}()
	fresh := dst + ".new"
	if err := copyProgram(src, fresh); err != nil {
		_ = os.Remove(fresh)
		return "", err
	}
	old := ""
	if have != nil {
		// Windows does not replace a program that runs, but it can get another name.
		if old, err = aside(dst); err != nil {
			return "", errors.Join(err, os.Remove(fresh))
		}
	}
	undo = func() {
		_ = os.Remove(dst)
		_ = os.Remove(fresh)
		if old != "" {
			_ = os.Rename(old, dst)
		}
	}
	if err := os.Rename(fresh, dst); err != nil {
		return "", err
	}
	if err := check(dst); err != nil {
		return "", err
	}
	if old != "" {
		discard(old)
	}
	return dst, nil
}

// aside gives a file a name that no other one has.
func aside(path string) (string, error) {
	for i := range 100 {
		old := fmt.Sprintf("%s.%d.old", path, i)
		if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			continue // a program that still runs
		}
		return old, os.Rename(path, old)
	}
	return "", fmt.Errorf("%s cannot be replaced; restart the computer and try again", path)
}

// discard deletes a file or an empty folder, at the next start of Windows if a program in
// it still runs.
func discard(path string) {
	if err := os.Remove(path); err == nil || errors.Is(err, fs.ErrNotExist) {
		return
	}
	if name, err := windows.UTF16PtrFromString(path); err == nil {
		_ = windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
	}
}

func copyProgram(src, dst string) (err error) {
	in, err := os.Open(src) //nolint:gosec // G304: chosen by an administrator
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	sa, err := withRights(programRights)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return &fs.PathError{Op: "create", Path: dst, Err: err}
	}
	out := os.NewFile(uintptr(h), dst)
	defer func() { err = errors.Join(err, out.Close()) }()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// removeProgram deletes what the agent has put into its folder, and the folder if it is
// empty then. The running program goes at the next start of Windows, under another name:
// the program of an installation before that start has to stay.
func removeProgram(folder string) error {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	others := false
	for _, e := range entries {
		path := filepath.Join(folder, e.Name())
		switch name := strings.ToLower(e.Name()); {
		case name == programName:
			if err := os.Remove(path); err == nil {
				continue
			}
			if path, err = aside(path); err != nil {
				return err
			}
			discard(path)
		case strings.HasPrefix(name, programName+"."):
			discard(path)
		default:
			others = true
		}
	}
	if !others {
		discard(folder)
	}
	return nil
}

// PrepareState implements platform.OS.
func (s *system) PrepareState() error { return prepareState(s.dir) }

func prepareState(dir string) error {
	err := makeFolder(dir, stateRights)
	if err == nil || !errors.Is(err, fs.ErrExist) {
		return err
	}
	// Everything from here on concerns the folder that is open, whatever happens to its
	// name in between.
	h, err := openItself(dir, windows.WRITE_DAC|windows.FILE_LIST_DIRECTORY)
	if err != nil {
		return fmt.Errorf("%w; %w", err, errForeignState)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	o, err := examine(dir, h)
	if err != nil {
		return err
	}
	return takeOver(o, func() error { return checkContent(dir) }, func() error {
		sd, err := windows.SecurityDescriptorFromString(stateRights)
		if err != nil {
			return err
		}
		list, _, err := sd.DACL()
		if err != nil {
			return err
		}
		if err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, list, nil); err != nil {
			return fmt.Errorf("the rights of %s cannot be set: %w", dir, err)
		}
		return nil
	})
}

// checkContent refuses files of others in the state folder, which others may have been able
// to write to until now: whoever owns a file can change its rights again at any time.
func checkContent(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		o, err := look(path)
		if err != nil {
			return err
		}
		if o.Link || !trusted(o.Owner) {
			return fmt.Errorf("%s was put there by a user of this computer; %w", path, errForeignState)
		}
		if o.Folder {
			if err := checkContent(path); err != nil {
				return err
			}
		}
	}
	return nil
}
