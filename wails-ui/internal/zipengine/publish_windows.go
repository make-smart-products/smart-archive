package zipengine

import "syscall"

// MoveFileW, unlike os.Rename on Windows, does not replace a destination.
func publishNew(old, new string) error {
	a, err := syscall.UTF16PtrFromString(old)
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(new)
	if err != nil {
		return err
	}
	return syscall.MoveFile(a, b)
}
