//go:build !unix

package gpu

import "os"

func tryExclusiveLock(f *os.File) error {
	_ = f
	return ErrLockUnsupported
}

func unlockFile(f *os.File) error {
	_ = f
	return nil
}
