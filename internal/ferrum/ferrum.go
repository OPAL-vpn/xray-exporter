// Package ferrum runs xray client configs on Ferrum, the core inside the Incy
// app, through the ferrum-runner helper process.
package ferrum

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/OPAL-vpn/xray-exporter/internal/xraycfg"
	"github.com/OPAL-vpn/xray-exporter/internal/xrayproc"
)

// ErrUnavailable means Ferrum itself could not run, which says nothing about
// the config.
var ErrUnavailable = errors.New("ferrum is unavailable")

const (
	// startTimeout bounds the runner's replies. Loading the geo files of a large
	// routing block is the slow part.
	startTimeout = 20 * time.Second
	// stopTimeout is how long the runner gets to stop before it is killed.
	stopTimeout = 3 * time.Second
	// tailBytes is how much of Ferrum's log is kept to explain a failure.
	tailBytes = 8 << 10
)

// Core says where Ferrum lives and how to start it.
type Core struct {
	Runner   string // path of the ferrum-runner executable
	Library  string // path of Incy's libxray_ffi.so
	AssetDir string // geoip.dat and geosite.dat
	Upstream xraycfg.Upstream
}

// logLevel is info because Ferrum reports most dropped connections there. Only
// the tail is kept, so the volume does not matter.
const logLevel = "info"

// Instance is one config running in its own process.
type Instance struct {
	SocksPort int
	Version   string

	stdin   io.Closer
	exited  chan struct{}
	log     *tail
	kill    func() error
	stopOne sync.Once
}

// Start runs raw with the exporter's own inbounds and returns once the socks
// inbound accepts. An error that is not ErrUnavailable is Ferrum's verdict on
// the config.
func (c Core) Start(ctx context.Context, raw []byte) (*Instance, error) {
	return xrayproc.RetryPortTaken(func() (*Instance, error) { return c.start(ctx, raw) })
}

func (c Core) start(ctx context.Context, raw []byte) (*Instance, error) {
	ports, err := xrayproc.AllocatePorts()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	injected, err := xraycfg.Inject(raw, ports, c.Upstream, logLevel)
	if err != nil {
		return nil, err
	}

	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer replyRead.Close()

	log := &tail{}
	cmd := exec.Command(c.Runner, c.Library)
	// The library is third-party code: it gets no more of the environment than
	// it needs.
	cmd.Env = []string{"XRAY_LOCATION_ASSET=" + c.AssetDir}
	cmd.ExtraFiles = []*os.File{replyWrite}
	cmd.Stdout = log
	cmd.Stderr = log
	stdin, err := cmd.StdinPipe()
	if err != nil {
		replyWrite.Close()
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	err = cmd.Start()
	replyWrite.Close()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	inst := &Instance{
		SocksPort: ports.Socks,
		stdin:     stdin,
		exited:    make(chan struct{}),
		log:       log,
		kill:      cmd.Process.Kill,
	}
	go func() {
		_ = cmd.Wait()
		close(inst.exited)
	}()

	// Closing the read end unblocks the handshake when the runner hangs.
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	defer context.AfterFunc(ctx, func() { replyRead.Close() })()

	if err := inst.handshake(replyRead, stdin, injected); err != nil {
		inst.Close()
		if ctx.Err() != nil {
			err = fmt.Errorf("no answer from the core: %w", ctx.Err())
		}
		return nil, err
	}
	if err := xrayproc.WaitForSocks(ports.Socks); err != nil {
		inst.Close()
		return nil, err
	}
	return inst, nil
}

// handshake sends the config and reads the runner's replies. A runner that dies
// before reporting its version never loaded the library; one that dies later
// was killed by the config.
func (i *Instance) handshake(replies io.Reader, stdin io.Writer, config []byte) error {
	lines := bufio.NewReader(replies)
	kind, version := readReply(lines)
	if kind != "version" {
		i.waitExit()
		return fmt.Errorf("%w: %s", ErrUnavailable, i.log.last())
	}
	i.Version = version

	// A write error means the runner died; the missing reply reports it.
	_, _ = fmt.Fprintf(stdin, "%d\n", len(config))
	_, _ = stdin.Write(config)

	switch kind, text := readReply(lines); kind {
	case "ok":
		return nil
	case "error":
		return errors.New(text)
	default:
		i.waitExit()
		return fmt.Errorf("the core crashed: %s", i.log.last())
	}
}

func readReply(r *bufio.Reader) (kind, text string) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", ""
	}
	kind, text, _ = strings.Cut(strings.TrimSpace(line), " ")
	return kind, text
}

// waitExit gives the runner stopTimeout to exit by itself, then kills it.
func (i *Instance) waitExit() {
	select {
	case <-i.exited:
	case <-time.After(stopTimeout):
		_ = i.kill()
		<-i.exited
	}
}

// Close stops the core and waits for its process. It is safe to call twice.
func (i *Instance) Close() {
	i.stopOne.Do(func() {
		_ = i.stdin.Close()
		i.waitExit()
	})
}

// LastFailure returns the last failure Ferrum logged, or "".
func (i *Instance) LastFailure() string { return i.log.lastMatching("fail") }

// tail keeps the end of a log.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - tailBytes; extra > 0 {
		t.buf = append(t.buf[:0], t.buf[extra:]...)
	}
	return len(p), nil
}

// last returns the last line, or a placeholder.
func (t *tail) last() string {
	if line := t.lastMatching(""); line != "" {
		return line
	}
	return "no output"
}

// lastMatching returns the last line that contains substr. It skips the hint a
// Rust panic ends with, which hides the message above it.
func (t *tail) lastMatching(substr string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(string(t.buf), "\n")
	for n := len(lines) - 1; n >= 0; n-- {
		line := strings.TrimSpace(lines[n])
		if line != "" && strings.Contains(line, substr) && !strings.HasPrefix(line, "note: run with") {
			return line
		}
	}
	return ""
}
