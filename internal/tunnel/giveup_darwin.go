package tunnel

import (
	"syscall"
	"time"
)

func giveUpAfter(fd int, d time.Duration) {
	const dropTime = 0x80 // TCP_RXT_CONNDROPTIME, in seconds
	syscall.SetsockoptInt(fd, syscall.IPPROTO_TCP, dropTime, int(d.Seconds()))
}
