package core

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"go.fd.io/govpp/adapter"
	"go.fd.io/govpp/adapter/mock"
	"go.fd.io/govpp/api"
)

type failingStatsAdapter struct {
	adapter.StatsAPI
	attempts int
}

func (a *failingStatsAdapter) Connect() error {
	a.attempts++
	return errors.New("socket unavailable")
}

func (*failingStatsAdapter) Disconnect() error { return nil }

func TestDisconnectDuringStatsRetryDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := new(failingStatsAdapter)
		conn, events, err := AsyncConnectStats(a, 3, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		start := time.Now()
		conn.Disconnect()
		if time.Since(start) != 0 || a.attempts != 1 {
			t.Fatalf("disconnect took %v, connect attempts %d", time.Since(start), a.attempts)
		}
		if event, ok := <-events; ok {
			t.Fatalf("unexpected event: %v", event)
		}
	})
}

// A connection may succeed just as Disconnect cancels the attempt.
type lateStatsAdapter struct {
	adapter.StatsAPI
	started   chan struct{}
	connected bool
}

func (a *lateStatsAdapter) ConnectContext(ctx context.Context) error {
	close(a.started)
	<-ctx.Done()
	a.connected = true
	return nil
}

func (a *lateStatsAdapter) Disconnect() error {
	a.connected = false
	return nil
}

func TestDisconnectJoinsPendingStatsConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &lateStatsAdapter{started: make(chan struct{})}
		conn, events, err := AsyncConnectStats(a, 1, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		<-a.started
		conn.Disconnect()
		if a.connected {
			t.Fatal("adapter still connected after disconnect")
		}
		if event, ok := <-events; ok {
			t.Fatalf("unexpected event: %v", event)
		}
	})
}

type blockingLegacyStats struct {
	mock.StatsAdapter
	release   chan struct{}
	connected bool
}

func (a *blockingLegacyStats) Connect() error {
	<-a.release
	a.connected = true
	return nil
}

func (a *blockingLegacyStats) Disconnect() error {
	a.connected = false
	return nil
}

func TestDisconnectReturnsDuringLegacyStatsConnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &blockingLegacyStats{release: make(chan struct{})}
		conn, events, err := AsyncConnectStats(a, 1, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		conn.Disconnect()
		close(a.release)
		if event, ok := <-events; ok {
			t.Fatalf("unexpected event: %v", event)
		}
		if a.connected {
			t.Fatal("late legacy connection left open")
		}
	})
}

type exclusiveStatsAdapter struct {
	mock.StatsAdapter
	connected bool
}

func (a *exclusiveStatsAdapter) ConnectContext(context.Context) error {
	if a.connected {
		return errors.New("stats connection already active")
	}
	a.connected = true
	return nil
}

func (a *exclusiveStatsAdapter) Disconnect() error {
	a.connected = false
	return nil
}

func (a *exclusiveStatsAdapter) PrepareDir(patterns ...string) (*adapter.StatDir, error) {
	if !a.connected {
		return nil, adapter.ErrStatsDisconnected
	}
	return a.StatsAdapter.PrepareDir(patterns...)
}

func TestFailedStatsConnectionLeavesActiveSessionOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := new(exclusiveStatsAdapter)
		a.MockDir(&adapter.StatDir{})
		first, events, err := AsyncConnectStats(a, 1, time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		defer first.Disconnect()
		if event := <-events; event.State != Connected {
			t.Fatalf("first connection: %v", event)
		}
		second, events, err := AsyncConnectStats(a, 1, time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if event := <-events; event.State != Failed {
			t.Fatalf("second connection: %v", event)
		}
		second.Disconnect()
		if err := first.GetSystemStats(new(api.SystemStats)); err != nil {
			t.Fatalf("reading stats through first connection: %v", err)
		}
	})
}

func TestRepeatedDisconnectLeavesReplacementOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := new(exclusiveStatsAdapter)
		connect := func() *StatsConnection {
			t.Helper()
			conn, events, err := AsyncConnectStats(a, 1, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if event, ok := <-events; !ok || event.State != Connected {
				t.Fatalf("expected connected event, got %v (open: %v)", event, ok)
			}
			return conn
		}
		first := connect()
		first.Disconnect()
		second := connect()
		defer second.Disconnect()

		first.Disconnect()
		if !a.connected {
			t.Fatal("repeated disconnect closed replacement connection")
		}
	})
}

type blockingHeartbeatStats struct {
	exclusiveStatsAdapter
	reading chan struct{}
	stopped chan struct{}
	release chan struct{}
}

func (a *blockingHeartbeatStats) ListStats(...string) ([]adapter.StatIdentifier, error) {
	select {
	case <-a.reading:
	default:
		close(a.reading)
	}
	<-a.stopped
	if a.release != nil {
		<-a.release
	}
	return nil, adapter.ErrStatsDisconnected
}

func (a *blockingHeartbeatStats) Disconnect() error {
	err := a.exclusiveStatsAdapter.Disconnect()
	select {
	case <-a.stopped:
	default:
		close(a.stopped)
	}
	return err
}

func TestDisconnectUnblocksStatsHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &blockingHeartbeatStats{reading: make(chan struct{}), stopped: make(chan struct{})}
		conn, _, err := AsyncConnectStats(a, 1, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		<-a.reading
		conn.Disconnect()
	})
}

func TestDisconnectLeavesConcurrentReplacementOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &blockingHeartbeatStats{
			reading: make(chan struct{}),
			stopped: make(chan struct{}),
			release: make(chan struct{}),
		}
		first, _, err := AsyncConnectStats(a, 1, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		<-a.reading
		done := make(chan struct{})
		go func() {
			first.Disconnect()
			close(done)
		}()
		<-a.stopped
		select {
		case <-done:
			t.Fatal("disconnect returned before the heartbeat finished")
		default:
		}

		// The adapter has been released, but the old worker is still in ListStats.
		second, events, err := AsyncConnectStats(a, 1, time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		defer second.Disconnect()
		if event := <-events; event.State != Connected {
			t.Fatalf("replacement connection: %v", event)
		}
		close(a.release)
		<-done
		if !a.connected {
			t.Fatal("first disconnect closed the replacement connection")
		}
	})
}
