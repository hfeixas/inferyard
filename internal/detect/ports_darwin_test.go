package detect

import (
	"net"
	"syscall"
	"testing"
)

// A program that closes a connection and then opens a server often gets the same file number for it, so its list of files stays
// as it was.
func TestAServerInThePlaceOfAConnectionIsSeen(t *testing.T) {
	peer, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	home := [4]byte{127, 0, 0, 1}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Connect(fd, &syscall.SockaddrInet4{Addr: home, Port: peer.Addr().(*net.TCPAddr).Port}); err != nil {
		t.Fatal(err)
	}
	var p ports
	p.looks = -uint32(syscall.Getpid()) // so that this process is not due for a fresh look
	p.look(t.Context())

	server, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Bind(server, &syscall.SockaddrInet4{Addr: home}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(server, 1); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Dup2(server, fd); err != nil {
		t.Fatal(err)
	}
	syscall.Close(server)
	name, _ := syscall.Getsockname(fd)
	if _, ok := p.on(t, name.(*syscall.SockaddrInet4).Port); !ok {
		t.Error("it listens, and wasn't seen")
	}
}
