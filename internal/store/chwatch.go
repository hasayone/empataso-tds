package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

const (
	// ClickHouseContainer is the ClickHouse container this server already runs.
	// Starting it does not create a second server.
	ClickHouseContainer = "emtds-infra-clickhouse-1"
	// chWatchEvery is how often a live client is pinged.
	chWatchEvery = time.Minute
	// chPingWait is the ping budget. A query that is merely slow does not use this.
	chPingWait = 2 * time.Second
	// chRecoverWait bounds one start-and-reconnect attempt.
	chRecoverWait = 20 * time.Second
	// slowQuery is how long a failed query may take before the client checks
	// that ClickHouse still accepts connections. A successful query is never
	// a reason to start the server.
	slowQuery = 15 * time.Second
	// chNoteFresh is how long a liveness decision is reused, so one outage
	// does not start the container once per failed query.
	chNoteFresh = 3 * time.Second
)

// ClickHouse network errors. 209 is a socket timeout, 210 a broken connection.
const (
	chSocketTimeout = 209
	chNetworkError  = 210
)

// CHWatch pings one ClickHouse client and replaces it when the server comes back.
// A successful ping does nothing. A failed ping dials the server: an open port
// means the server is up and only a stale client is replaced; a refused port
// starts the existing container and then opens a client again.
type CHWatch struct {
	Addr   string
	Client *CH
	Open   func(context.Context) (*CH, error)
	Start  func(context.Context) error
	Dial   func(context.Context, string) error
	Every  time.Duration
	Info   func(string, ...any)
	Warn   func(string, ...any)

	mu          sync.Mutex
	checked     time.Time
	down        bool
	warned      bool
}

// Run pings until ctx ends. The first ping waits Every, which is one minute
// when Every is zero. It does not return an error.
func (w *CHWatch) Run(ctx context.Context) {
	if w == nil {
		return
	}
	every := w.Every
	if every <= 0 {
		every = chWatchEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Check(ctx)
		}
	}
}

// Check pings Client once. A nil error does nothing. A ping error dials Addr.
// When the dial succeeds the container is not started and a stale client is
// replaced. When the dial fails Start runs and the client is opened again.
// ctx ends the wait. It does not return an error.
func (w *CHWatch) Check(ctx context.Context) {
	if w == nil || w.Client == nil || ctx.Err() != nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, chPingWait)
	err := w.Client.Ping(pctx)
	cancel()
	if err == nil || ctx.Err() != nil {
		if err == nil {
			w.mu.Lock()
			w.warned = false
			w.mu.Unlock()
		}
		return
	}
	rctx, rcancel := context.WithTimeout(context.Background(), chRecoverWait)
	defer rcancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.afterPing(rctx, err)
	w.checked = time.Now()
}

// Note reports a failed query. err is the query error and elapsed is how long
// it ran. A nil error, a fast query error that is not a connection failure,
// and a failure while the server still accepts connections do not start the
// container: the bool is false and the caller keeps err as a query error.
// The bool is true only when the server was not accepting connections; Start
// was then called and a new client was opened when that succeeded.
func (w *CHWatch) Note(err error, elapsed time.Duration) bool {
	if w == nil || !shouldCheckCH(err, elapsed) {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.checked) < chNoteFresh {
		return w.down
	}
	ctx, cancel := context.WithTimeout(context.Background(), chRecoverWait)
	defer cancel()
	w.down = w.afterQuery(ctx, err)
	w.checked = time.Now()
	return w.down
}

func (w *CHWatch) afterPing(ctx context.Context, err error) {
	if w.serverUp(ctx) {
		// The port is open. A timed-out ping is a slow server, not a dead one:
		// do not start it and do not replace a client that can still talk.
		if IsConnLoss(err) {
			w.reopen(ctx, false)
		}
		w.down = false
		return
	}
	w.startAndReopen(ctx)
	w.down = true
}

func (w *CHWatch) afterQuery(ctx context.Context, err error) bool {
	if w.serverUp(ctx) {
		if IsConnLoss(err) {
			w.reopen(ctx, false)
		}
		w.warned = false
		return false
	}
	w.startAndReopen(ctx)
	return true
}

func (w *CHWatch) serverUp(ctx context.Context) bool {
	if w.Addr == "" {
		return false
	}
	dial := w.Dial
	if dial == nil {
		dial = dialClickHouse
	}
	dctx, cancel := context.WithTimeout(ctx, chPingWait)
	defer cancel()
	return dial(dctx, w.Addr) == nil
}

func (w *CHWatch) startAndReopen(ctx context.Context) {
	started := false
	if w.Start != nil {
		if err := w.Start(ctx); err != nil {
			w.warnOnce("clickhouse start failed", "err", err)
		} else {
			started = true
			w.warned = false
			w.info("clickhouse container start requested")
		}
	}
	w.reopen(ctx, started)
}

func (w *CHWatch) reopen(ctx context.Context, retries bool) {
	if w.Open == nil || w.Client == nil {
		return
	}
	n := 1
	if retries {
		n = 8
	}
	var last error
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			return
		}
		ch, err := w.Open(ctx)
		if err == nil {
			w.Client.Use(ch)
			_ = ch.Close()
			w.warned = false
			w.info("clickhouse client reconnected")
			return
		}
		last = err
		if !retries {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	if last != nil {
		w.warnOnce("clickhouse reconnect failed", "err", last)
	}
}

func (w *CHWatch) info(msg string, args ...any) {
	if w.Info != nil {
		w.Info(msg, args...)
	}
}

func (w *CHWatch) warnOnce(msg string, args ...any) {
	if w.warned || w.Warn == nil {
		w.warned = true
		return
	}
	w.warned = true
	w.Warn(msg, args...)
}

// shouldCheckCH reports whether a failed query should dial ClickHouse.
// A nil error is not checked. A connection failure, a query stopped by its
// limits, and a failure that already took slowQuery are checked. A fast
// query error, including a query that does not fit the length limit, is not.
func shouldCheckCH(err error, elapsed time.Duration) bool {
	if err == nil {
		return false
	}
	if IsConnLoss(err) || IsQueryTooHeavy(err) {
		return true
	}
	return elapsed >= slowQuery
}

// IsConnLoss reports whether err is a broken ClickHouse connection.
// A query the server answered and then rejected is not a connection loss.
// It returns false for a nil error.
func IsConnLoss(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return true
	}
	var ex *clickhouse.Exception
	if errors.As(err, &ex) {
		return ex.Code == chSocketTimeout || ex.Code == chNetworkError
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{
		"connection refused", "connection reset", "broken pipe", "no such host",
		"network is unreachable", "i/o timeout", "driver: bad connection", "clickhouse: ping",
		"clickhouse: not connected",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// dialClickHouse opens a TCP connection to addr and closes it.
// addr is host:port. A nil error means the process accepts connections.
// A refused or timed-out dial is returned as-is.
func dialClickHouse(ctx context.Context, addr string) error {
	c, err := (&net.Dialer{Timeout: chPingWait}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

// clickHouseDockerArgs is the docker invocation that starts the existing
// container and does not create another one. name empty uses ClickHouseContainer.
// The result is the argument list after the docker binary. It does not fail.
func clickHouseDockerArgs(name string) []string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = ClickHouseContainer
	}
	return []string{"start", name}
}

// StartClickHouseContainer starts the ClickHouse container this server already
// runs. The name is EMTDS_CLICKHOUSE_CONTAINER, or ClickHouseContainer when
// that is empty. It runs docker start and does not create a container, compose
// the stack down, or touch another service. It returns the docker error, or an
// error when the docker binary is not on PATH.
func StartClickHouseContainer(ctx context.Context) error {
	args := clickHouseDockerArgs(os.Getenv("EMTDS_CLICKHOUSE_CONTAINER"))
	if _, err := exec.LookPath("docker"); err != nil {
		return fmt.Errorf("clickhouse: docker is not available: %w", err)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clickhouse: start %s: %w", args[len(args)-1], err)
	}
	return nil
}
