package tunnel

import (
	"syscall"
	"time"
)

func giveUpAfter(fd int, d time.Duration) {
	const userTimeout = 18 // TCP_USER_TIMEOUT, in milliseconds
	syscall.SetsockoptInt(fd, syscall.IPPROTO_TCP, userTimeout, int(d.Milliseconds()))
}
