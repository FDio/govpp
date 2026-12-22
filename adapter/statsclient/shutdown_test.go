package statsclient

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ftrvxmtrx/fd"
)

func TestCancelMissingStatsSocket(t *testing.T) {
	client := NewStatsClient(filepath.Join(t.TempDir(), "absent"))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		result := make(chan error, 1)
		go func() { result <- client.ConnectContext(ctx) }()
		synctest.Wait()
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("ConnectContext returned %v", err)
		}
		if err := client.ConnectContext(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("retry on the same client returned %v", err)
		}
	})
}

func listenStatsSocket(t *testing.T) *net.UnixListener {
	t.Helper()
	// Use a short path to fit the Unix socket address on all supported systems.
	dir, err := os.MkdirTemp("/tmp", "govpp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "stats.sock")
	listener, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: path, Net: "unixpacket"})
	if errors.Is(err, syscall.EPROTONOSUPPORT) {
		t.Skipf("unixpacket unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func startStatsHandshake(t *testing.T, listener *net.UnixListener, connect func() error) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- connect() }()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	return result
}

func awaitStatsResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stats operation")
		return nil
	}
}

func TestCancelReceiveSegmentFile(t *testing.T) {
	listener := listenStatsSocket(t)
	conn, err := net.DialUnix("unixpacket", nil, listener.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close() // Keep the socket open without sending a descriptor.

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		file, err := receiveSegmentFile(ctx, conn)
		if file != nil {
			file.Close()
		}
		result <- err
	}()
	cancel()
	if err := awaitStatsResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("receiveSegmentFile returned %v", err)
	}
}

func TestCancelStatsHandshake(t *testing.T) {
	listener := listenStatsSocket(t)
	client := NewStatsClient(listener.Addr().String())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := startStatsHandshake(t, listener, func() error { return client.ConnectContext(ctx) })
	cancel()
	if err := awaitStatsResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("ConnectContext returned %v", err)
	}
}

func TestDisconnectDuringStatsHandshake(t *testing.T) {
	listener := listenStatsSocket(t)
	client := NewStatsClient(listener.Addr().String())
	result := startStatsHandshake(t, listener, client.Connect)
	stopped := make(chan error, 2)
	for range 2 {
		go func() { stopped <- client.Disconnect() }()
	}
	for range 2 {
		if err := awaitStatsResult(t, stopped); err != nil {
			t.Fatal(err)
		}
	}
	if err := awaitStatsResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("Connect returned %v", err)
	}
}

func connectStatsSegment(t *testing.T, listener *net.UnixListener, connect func() error) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "segment")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(4096); err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{2}, 0); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- connect() }()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := fd.Put(peer, file); err != nil {
		t.Fatal(err)
	}
	if err := awaitStatsResult(t, result); err != nil {
		t.Fatal(err)
	}
}

func TestCancelAfterConnectKeepsStatsMonitorRunning(t *testing.T) {
	listener := listenStatsSocket(t)
	addr := listener.Addr().(*net.UnixAddr)
	client := NewStatsClient(addr.Name)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connectStatsSegment(t, listener, func() error { return client.ConnectContext(ctx) })
	cancel()
	t.Cleanup(func() {
		if err := client.Disconnect(); err != nil {
			t.Error(err)
		}
	})

	// A VPP restart must still trigger a reconnect after the dial context expires.
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.ListenUnix("unixpacket", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if err := replacement.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := replacement.AcceptUnix()
	if err != nil {
		t.Fatalf("no reconnect after canceling the dial context: %v", err)
	}
	defer peer.Close()
}

func TestDisconnectDuringStatsReconnect(t *testing.T) {
	listener := listenStatsSocket(t)
	path := listener.Addr().String()
	client := NewStatsClient(path, SetSocketRetryTimeout(time.Hour))
	connectStatsSegment(t, listener, client.Connect)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for client.isConnected() {
		if time.Now().After(deadline) {
			t.Fatal("monitor did not begin reconnecting")
		}
		time.Sleep(time.Millisecond)
	}
	result := make(chan error, 1)
	go func() { result <- client.Disconnect() }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect still waiting for socket to reappear")
	}
}
