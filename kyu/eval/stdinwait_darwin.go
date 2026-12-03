package eval

import (
	"syscall"
	"time"
)

// waitReadable reports whether fd has input ready within timeout. An
// interrupted wait (EINTR, e.g. SIGWINCH on a resize) counts as "not yet".
func waitReadable(fd int, timeout time.Duration) (bool, error) {
	var set syscall.FdSet
	set.Bits[fd/32] |= 1 << (uint(fd) % 32)
	tv := syscall.NsecToTimeval(int64(timeout))
	err := syscall.Select(fd+1, &set, nil, nil, &tv)
	if err == syscall.EINTR {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return set.Bits[fd/32]&(1<<(uint(fd)%32)) != 0, nil
}
