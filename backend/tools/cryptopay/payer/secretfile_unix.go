//go:build unix

package payer

import (
	"errors"
	"os"
	"syscall"
)

func openNoFollow(path string) (*os.File, error) {
	// O_NONBLOCK: a FIFO planted at the path cannot block the open; the
	// fd is then checked to be a regular file.
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

// checkSecretFile checks the opened file (no TOCTOU between check and read).
func checkSecretFile(f *os.File) error {
	st, err := f.Stat()
	if err != nil {
		return errors.New("cannot stat")
	}
	if !st.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if perm := st.Mode().Perm(); perm != 0o400 && perm != 0o600 {
		return errors.New("mode must be 0400 or 0600")
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("cannot read the file owner")
	}
	if int(sys.Uid) != os.Getuid() {
		return errors.New("must be owned by the payer process user")
	}
	return nil
}
