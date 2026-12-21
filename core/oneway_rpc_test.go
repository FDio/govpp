// Copyright (c) 2026 Cisco and/or its affiliates.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"testing"

	"go.fd.io/govpp/adapter/mock"
	"go.fd.io/govpp/binapi/memclnt"
)

func TestOneWayRPCReleasesChannelOnSendError(t *testing.T) {
	rpcs := []struct {
		name string
		call func(memclnt.RPCService) error
	}{
		{"MemclntReadTimeout", func(client memclnt.RPCService) error {
			return client.MemclntReadTimeout(context.Background(), &memclnt.MemclntReadTimeout{})
		}},
		{"MemclntRxThreadSuspend", func(client memclnt.RPCService) error {
			return client.MemclntRxThreadSuspend(context.Background(), &memclnt.MemclntRxThreadSuspend{})
		}},
		{"RxThreadExit", func(client memclnt.RPCService) error {
			return client.RxThreadExit(context.Background(), &memclnt.RxThreadExit{})
		}},
		{"TracePluginMsgIds", func(client memclnt.RPCService) error {
			return client.TracePluginMsgIds(context.Background(), &memclnt.TracePluginMsgIds{})
		}},
	}

	for _, rpc := range rpcs {
		t.Run(rpc.name, func(t *testing.T) {
			// One leaking method must not make unrelated cases fail.
			sendErr := errors.New("transport send failed")
			transport := &oneWayFailingAdapter{VppAdapter: mock.NewVppAdapter(), err: sendErr}
			conn, err := Connect(transport)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(conn.Disconnect)
			client := memclnt.NewServiceClient(conn)

			// A Close call alone does not prove that the ID became available again.
			state := func() (int, int) {
				conn.channelsLock.RLock()
				active := len(conn.channels)
				conn.channelsLock.RUnlock()
				conn.channelIdPool.lock.Lock()
				free := len(conn.channelIdPool.ids)
				conn.channelIdPool.lock.Unlock()
				return active, free
			}
			activeBefore, freeBefore := state()

			// Small leaks add up and can eventually block unrelated RPC calls.
			for i := 0; i < 8; i++ {
				// Releasing resources must not hide the original transport failure.
				if err := rpc.call(client); err != sendErr {
					t.Fatalf("error = %v, want the original transport error %v", err, sendErr)
				}
				active, free := state()
				// Both counts must recover; checking only Close could miss a leak.
				if active != activeBefore || free != freeBefore {
					t.Fatalf("after call %d: active channels = %d (want %d), free IDs = %d (want %d)",
						i+1, active, activeBefore, free, freeBefore)
				}
			}
		})
	}
}

// Fail only sending so the real allocation and cleanup paths stay under test.
type oneWayFailingAdapter struct {
	*mock.VppAdapter
	err error
}

func (a *oneWayFailingAdapter) SendMsg(_ uint32, _ []byte) error {
	return a.err
}
