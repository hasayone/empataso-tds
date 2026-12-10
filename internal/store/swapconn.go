package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// swapConn is one ClickHouse connection that can be replaced without changing
// the CH pointer the process already holds.
type swapConn struct {
	mu   sync.Mutex
	c    driver.Conn
	note func(error, time.Duration) bool
}

// newSwapConn wraps conn so a later replace keeps the same CH value.
// conn is the dialed driver connection. The result is that connection.
func newSwapConn(conn driver.Conn) *swapConn {
	return &swapConn{c: conn}
}

func (s *swapConn) current() driver.Conn {
	s.mu.Lock()
	c := s.c
	s.mu.Unlock()
	return c
}

// take removes the connection so the caller can move it. The result is the
// connection, or nil when it was already taken. Closing this wrapper afterwards
// does not close the taken connection.
func (s *swapConn) take() driver.Conn {
	s.mu.Lock()
	c := s.c
	s.c = nil
	s.mu.Unlock()
	return c
}

// replace makes n the connection and closes the previous one.
// n is the new driver connection. The previous connection is closed when it
// is not n. It does not fail.
func (s *swapConn) replace(n driver.Conn) {
	s.mu.Lock()
	old := s.c
	s.c = n
	s.mu.Unlock()
	if old != nil && old != n {
		_ = old.Close()
	}
}

func (s *swapConn) report(err error, started time.Time) {
	if err == nil || s.note == nil {
		return
	}
	s.note(err, time.Since(started))
}

func (s *swapConn) Contributors() []string {
	if c := s.current(); c != nil {
		return c.Contributors()
	}
	return nil
}

func (s *swapConn) ServerVersion() (*driver.ServerVersion, error) {
	c := s.current()
	if c == nil {
		return nil, errors.New("clickhouse: not connected")
	}
	return c.ServerVersion()
}

func (s *swapConn) Select(ctx context.Context, dest any, query string, args ...any) error {
	c := s.current()
	if c == nil {
		return errors.New("clickhouse: not connected")
	}
	started := time.Now()
	err := c.Select(ctx, dest, query, args...)
	s.report(err, started)
	return err
}

func (s *swapConn) Query(ctx context.Context, query string, args ...any) (driver.Rows, error) {
	c := s.current()
	if c == nil {
		return nil, errors.New("clickhouse: not connected")
	}
	started := time.Now()
	rows, err := c.Query(ctx, query, args...)
	s.report(err, started)
	if err != nil {
		return nil, err
	}
	return &noteRows{Rows: rows, note: s.note, started: started}, nil
}

func (s *swapConn) QueryRow(ctx context.Context, query string, args ...any) driver.Row {
	c := s.current()
	if c == nil {
		return failRow{err: errors.New("clickhouse: not connected")}
	}
	started := time.Now()
	return noteRow{Row: c.QueryRow(ctx, query, args...), note: s.note, started: started}
}

// PrepareBatch starts an insert batch on the live connection.
// ctx is the caller context. query is the INSERT statement. opts are driver options.
// The batch gets insert priority, so it is not queued behind a statistics read.
// It returns the batch, or an error when ClickHouse is not connected or the batch
// cannot be prepared. The error text has no secrets.
func (s *swapConn) PrepareBatch(ctx context.Context, query string, opts ...driver.PrepareBatchOption) (driver.Batch, error) {
	c := s.current()
	if c == nil {
		return nil, errors.New("clickhouse: not connected")
	}
	started := time.Now()
	batch, err := c.PrepareBatch(insertCtx(ctx), query, opts...)
	s.report(err, started)
	return batch, err
}

func (s *swapConn) Exec(ctx context.Context, query string, args ...any) error {
	c := s.current()
	if c == nil {
		return errors.New("clickhouse: not connected")
	}
	started := time.Now()
	err := c.Exec(ctx, query, args...)
	s.report(err, started)
	return err
}

func (s *swapConn) AsyncInsert(ctx context.Context, query string, wait bool, args ...any) error {
	c := s.current()
	if c == nil {
		return errors.New("clickhouse: not connected")
	}
	started := time.Now()
	err := c.AsyncInsert(ctx, query, wait, args...)
	s.report(err, started)
	return err
}

func (s *swapConn) Ping(ctx context.Context) error {
	c := s.current()
	if c == nil {
		return errors.New("clickhouse: not connected")
	}
	return c.Ping(ctx)
}

func (s *swapConn) Stats() driver.Stats {
	if c := s.current(); c != nil {
		return c.Stats()
	}
	return driver.Stats{}
}

func (s *swapConn) Close() error {
	c := s.take()
	if c == nil {
		return nil
	}
	return c.Close()
}

// noteRow reports the error of one QueryRow when Scan or Err fails.
type noteRow struct {
	driver.Row
	note    func(error, time.Duration) bool
	started time.Time
}

func (r noteRow) Err() error {
	err := r.Row.Err()
	if err != nil && r.note != nil {
		r.note(err, time.Since(r.started))
	}
	return err
}

func (r noteRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	if err != nil && r.note != nil {
		r.note(err, time.Since(r.started))
	}
	return err
}

func (r noteRow) ScanStruct(dest any) error {
	err := r.Row.ScanStruct(dest)
	if err != nil && r.note != nil {
		r.note(err, time.Since(r.started))
	}
	return err
}

// noteRows reports a later error of a successful Query.
type noteRows struct {
	driver.Rows
	note    func(error, time.Duration) bool
	started time.Time
}

func (r *noteRows) Close() error {
	err := r.Rows.Close()
	if err != nil && r.note != nil {
		r.note(err, time.Since(r.started))
	}
	return err
}

func (r *noteRows) Err() error {
	err := r.Rows.Err()
	if err != nil && r.note != nil {
		r.note(err, time.Since(r.started))
	}
	return err
}

// failRow is a QueryRow result used when no connection is open.
type failRow struct{ err error }

func (r failRow) Err() error           { return r.err }
func (r failRow) Scan(...any) error    { return r.err }
func (r failRow) ScanStruct(any) error { return r.err }
