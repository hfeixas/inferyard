package agent

import (
	"errors"
	"math/rand/v2"
	"net/http"
	"syscall"
	"time"
)

// eager asks again when a server drops a new connection before it has looked at it. Many proxies are written in Python,
// whose web server lets five new connections wait and has the system reset the rest: of sixteen requests at once, a
// fifth are lost. The server isn't down, and it never saw them.
type eager struct{ http.RoundTripper }

const (
	unseen = 250 * time.Millisecond // a reset later than this may be of a request that was being worked on
	tries  = 8
)

func (e eager) RoundTrip(r *http.Request) (*http.Response, error) {
	for try := 1; ; try++ {
		began := time.Now()
		res, err := e.RoundTripper.RoundTrip(r)
		if err == nil || try == tries || r.GetBody == nil || time.Since(began) > unseen || !dropped(err) {
			return res, err
		}
		pause := 10 * time.Millisecond << try
		select { // not all at once again
		case <-r.Context().Done():
			return nil, err
		case <-time.After(pause/2 + rand.N(pause)):
		}
		body, bad := r.GetBody()
		if bad != nil {
			return nil, err
		}
		r = r.Clone(r.Context())
		r.Body = body
	}
}

// dropped says that a connection was cut by the other side's system. When nothing listens there it is refused instead.
func dropped(err error) bool {
	for _, e := range []error{syscall.ECONNRESET, syscall.EPIPE, syscall.ENOTCONN, syscall.EINVAL} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
