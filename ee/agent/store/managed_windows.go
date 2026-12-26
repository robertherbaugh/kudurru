package store

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const policyKey = `SOFTWARE\Policies\Kudurru\Agent`

// Dir returns the state folder of the system (11.8). It asks the system and not the
// environment, which whoever started the process could have changed.
func Dir() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "Kudurru Agent"), nil
}

// ReadManaged reads the policy from the registry, where only administrators can write
// it. The zero value stands for "none"; with an error or the problem Invalid nothing of
// the policy is used. A value that this agent does not know is ignored here, because
// Group Policy itself may add some.
func ReadManaged() (Managed, Problem, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, policyKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return Managed{}, NoProblem, nil
	}
	if err != nil {
		return Managed{}, Invalid, err
	}
	defer func() { _ = k.Close() }()
	var m Managed
	var errs []error
	text := func(name string, into *string) {
		if v, _, err := k.GetStringValue(name); err == nil {
			*into = v
		} else if !errors.Is(err, registry.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	number := func(name string, set func(uint64)) {
		if v, _, err := k.GetIntegerValue(name); err == nil {
			set(v)
		} else if !errors.Is(err, registry.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	text("EnrollmentLink", &m.EnrollmentLink)
	text("LogLevel", &m.LogLevel)
	number("AllowPause", func(v uint64) { on := v != 0; m.AllowPause = &on })
	number("HideTray", func(v uint64) { m.HideTray = v != 0 })
	number("MaxPauseMinutes", func(v uint64) { n := int(min(v, 24*60)); m.MaxPauseMinutes = &n }) //nolint:gosec // G115: at most a day
	if len(m.EnrollmentLink) > maxManaged || m.LogLevel != "" && m.LogLevel != "info" && m.LogLevel != "debug" {
		errs = append(errs, errManaged)
	}
	if len(errs) > 0 {
		return Managed{}, Invalid, errors.Join(errs...)
	}
	return m, NoProblem, nil
}
