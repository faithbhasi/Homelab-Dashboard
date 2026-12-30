package checks

import (
	"bytes"
	"sync"
)

// MaxOutput is how much output of one command on a machine is kept. An apt list or an upgrade log is far smaller.
const MaxOutput = 4 << 20

// Buf collects stdout and stderr of a command into one buffer, up to MaxOutput; the rest is read and dropped, so the
// command does not hang. The two streams are copied by separate goroutines, and io.Copy would call
// bytes.Buffer.ReadFrom on both at once, where the empty one can reset the length after the other filled it and
// silently drop output. Only Write is offered here, behind a lock, so that cannot happen.
type Buf struct {
	mu  sync.Mutex
	b   bytes.Buffer
	cut bool
}

func (l *Buf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	keep := min(len(p), MaxOutput-l.b.Len())
	l.b.Write(p[:keep])
	l.cut = l.cut || keep < len(p)
	return len(p), nil
}

// Cut reports whether output was dropped.
func (l *Buf) Cut() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cut
}

func (l *Buf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cut {
		return l.b.String() + "\n(output cut off after 4 MB)\n"
	}
	return l.b.String()
}
