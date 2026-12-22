package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Stopping a service cuts the answers it is passing on. So what the system runs is only a keeper, with the gateway or the
// agent itself as a second process. A keeper that is told to stop goes at once, and the next version can start. The second
// process sees that, takes nothing new, and ends when its last answer is written.

// finishWithin is how long the longest answer may still take.
const finishWithin = 30 * time.Minute

const (
	keeping = "INFERYARD_KEEPER" // set in the service files
	kept    = "INFERYARD_KEPT"   // set by a keeper, for the process it keeps
)

// keep runs this program again and stays until that ends or ctx does.
func keep(ctx context.Context, args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	here, us, err := os.Pipe() // closes when we go, however we go
	if err != nil {
		return err
	}
	left, them, err := os.Pipe() // closes when it has let go of what the next one needs
	if err != nil {
		return err
	}
	c := exec.Command(exe, args...)
	c.Env, c.Stdout, c.Stderr = append(os.Environ(), kept+"=1"), os.Stdout, os.Stderr
	c.ExtraFiles = []*os.File{here, them}
	if port := systemdSocket(); port != nil {
		c.ExtraFiles = append(c.ExtraFiles, port)
		defer port.Close()
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // so that what is sent to the keeper's group doesn't reach it
	if err := c.Start(); err != nil {
		return err
	}
	here.Close()
	them.Close()
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
		us.Close()
		left.SetReadDeadline(time.Now().Add(5 * time.Second))
		left.Read(make([]byte, 1))
		return nil
	}
}

// ending is how a process stops: how long its answers may still take, and whom to tell that the next one can start.
type ending struct {
	within time.Duration
	left   func()
	port   *os.File // the gateway's, when the system holds it
}

// underKeeper returns a context that also ends when the keeper goes.
func underKeeper(signalled context.Context) (context.Context, ending) {
	if os.Getenv(kept) == "" {
		return signalled, ending{port: systemdSocket()}
	}
	os.Unsetenv(kept)
	for fd := 3; fd <= 5; fd++ {
		syscall.CloseOnExec(fd) // not for what we run ourselves
	}
	keeper, tell := os.NewFile(3, "keeper"), os.NewFile(4, "tell")
	ctx, stop := context.WithCancel(signalled)
	go func() {
		io.Copy(io.Discard, keeper)
		stop()
	}()
	go func() { // the machine is being shut down
		<-signalled.Done()
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}()
	e := ending{within: finishWithin, left: func() { tell.Close() }}
	var st syscall.Stat_t
	if syscall.Fstat(5, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFSOCK && os.Getenv("LISTEN_FDS") == "1" {
		e.port = os.NewFile(5, "socket")
	}
	return ctx, e
}
