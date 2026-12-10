package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// scriptConn is a driver connection whose ping returns pingErr.
type scriptConn struct {
	driver.Conn
	pingErr error
}

func (s *scriptConn) Ping(context.Context) error { return s.pingErr }
func (s *scriptConn) Close() error               { return nil }

func watchClient(pingErr error) *CH {
	return &CH{conn: newSwapConn(&scriptConn{pingErr: pingErr})}
}

func TestClickHouseDockerArgsStartsTheExistingContainer(t *testing.T) {
	got := clickHouseDockerArgs("")
	if len(got) != 2 || got[0] != "start" || got[1] != ClickHouseContainer {
		t.Fatalf("args = %v", got)
	}
	for _, bad := range []string{"down", "rm", "up", "kill", "restart"} {
		for _, arg := range got {
			if arg == bad {
				t.Fatalf("args contain %s: %v", bad, got)
			}
		}
	}
	if clickHouseDockerArgs(" emtds-infra-clickhouse-1 ")[1] != ClickHouseContainer {
		t.Fatal("the configured name is trimmed")
	}
}

func TestIsConnLoss(t *testing.T) {
	if IsConnLoss(nil) || IsConnLoss(&clickhouse.Exception{Code: 62}) || IsConnLoss(&clickhouse.Exception{Code: chTimeoutExceeded}) {
		t.Fatal("a query the server answered is not a connection loss")
	}
	if !IsConnLoss(&clickhouse.Exception{Code: chNetworkError}) || !IsConnLoss(errors.New("dial tcp: connection refused")) {
		t.Fatal("a broken connection must be reported")
	}
}

func TestCHWatchPingSuccessDoesNothing(t *testing.T) {
	starts, opens := 0, 0
	w := &CHWatch{
		Addr:   "clickhouse:9000",
		Client: watchClient(nil),
		Start:  func(context.Context) error { starts++; return nil },
		Open: func(context.Context) (*CH, error) {
			opens++
			return watchClient(nil), nil
		},
		Dial: func(context.Context, string) error { t.Fatal("dial"); return nil },
	}
	w.Check(context.Background())
	if starts != 0 || opens != 0 {
		t.Fatalf("starts=%d opens=%d", starts, opens)
	}
}

func TestCHWatchDownStartsAndReconnects(t *testing.T) {
	starts, opens := 0, 0
	client := watchClient(errors.New("dial tcp: connection refused"))
	w := &CHWatch{
		Addr:   "clickhouse:9000",
		Client: client,
		Start:  func(context.Context) error { starts++; return nil },
		Open: func(context.Context) (*CH, error) {
			opens++
			return watchClient(nil), nil
		},
		Dial: func(context.Context, string) error { return errors.New("connection refused") },
	}
	w.Check(context.Background())
	if starts != 1 || opens != 1 {
		t.Fatalf("starts=%d opens=%d", starts, opens)
	}
	if err := client.Ping(context.Background()); err != nil {
		t.Fatalf("client was not replaced: %v", err)
	}
}

func TestCHWatchLiveServerIsNotStarted(t *testing.T) {
	starts, opens := 0, 0
	w := &CHWatch{
		Addr:   "clickhouse:9000",
		Client: watchClient(context.DeadlineExceeded),
		Start:  func(context.Context) error { starts++; return nil },
		Open: func(context.Context) (*CH, error) {
			opens++
			return watchClient(nil), nil
		},
		Dial: func(context.Context, string) error { return nil },
	}
	w.Check(context.Background())
	if starts != 0 || opens != 0 {
		t.Fatalf("a slow ping of a live server started=%d reopened=%d", starts, opens)
	}
}

func TestCHWatchStaleClientReopensWithoutStart(t *testing.T) {
	starts, opens := 0, 0
	w := &CHWatch{
		Addr:   "clickhouse:9000",
		Client: watchClient(errors.New("read: connection reset by peer")),
		Start:  func(context.Context) error { starts++; return nil },
		Open: func(context.Context) (*CH, error) {
			opens++
			return watchClient(nil), nil
		},
		Dial: func(context.Context, string) error { return nil },
	}
	w.Check(context.Background())
	if starts != 0 || opens != 1 {
		t.Fatalf("starts=%d opens=%d", starts, opens)
	}
}

func TestCHWatchQueryErrorStaysAQueryError(t *testing.T) {
	starts := 0
	w := &CHWatch{
		Addr:   "clickhouse:9000",
		Client: watchClient(nil),
		Start:  func(context.Context) error { starts++; return nil },
		Open:   func(context.Context) (*CH, error) { t.Fatal("reopen"); return nil, nil },
		Dial:   func(context.Context, string) error { return nil },
	}
	long := &clickhouse.Exception{Code: 62, Message: "max query size exceeded"}
	if w.Note(long, 3*time.Millisecond) || starts != 0 {
		t.Fatal("a query that does not fit was treated as a dead database")
	}
	heavy := &clickhouse.Exception{Code: chTimeoutExceeded}
	if w.Note(heavy, time.Minute) || starts != 0 {
		t.Fatal("a slow query of a live server started the container")
	}
}

func TestCHWatchQueryOnADeadServerStartsIt(t *testing.T) {
	starts := 0
	w := &CHWatch{
		Addr:   "clickhouse:9000",
		Client: watchClient(nil),
		Start:  func(context.Context) error { starts++; return nil },
		Open:   func(context.Context) (*CH, error) { return watchClient(nil), nil },
		Dial:   func(context.Context, string) error { return errors.New("connection refused") },
	}
	if !w.Note(errors.New("dial tcp: connection refused"), 0) || starts != 1 {
		t.Fatalf("down=%v starts=%d", false, starts)
	}
	if w.Note(&clickhouse.Exception{Code: chTimeoutExceeded}, time.Minute) != true || starts != 1 {
		t.Fatalf("the fresh decision was not reused, starts=%d", starts)
	}
}
