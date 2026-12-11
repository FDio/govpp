// Copyright (c) 2026 Cisco and/or its affiliates.
// SPDX-License-Identifier: Apache-2.0

package oneway

import (
	"context"
	"errors"
	"testing"

	"go.fd.io/govpp/api"
)

func TestOneWayStreamLifecycle(t *testing.T) {
	openErr := errors.New("cannot open stream")
	sendErr := errors.New("cannot send request")
	closeErr := errors.New("cannot close stream")
	tests := []struct {
		name      string
		openErr   error
		sendErr   error
		closeErr  error
		wantErr   error
		wantSend  int
		wantClose int
	}{
		{name: "success", wantSend: 1, wantClose: 1},
		{name: "open_error", openErr: openErr, wantErr: openErr},
		{name: "send_error", sendErr: sendErr, wantErr: sendErr, wantSend: 1, wantClose: 1},
		// Different errors reveal whether cleanup hides the send failure.
		{name: "send_and_close_error", sendErr: sendErr, closeErr: closeErr,
			wantErr: sendErr, wantSend: 1, wantClose: 1},
		{name: "close_error", closeErr: closeErr, wantErr: closeErr, wantSend: 1, wantClose: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request := &SendEvent{}
			stream := &oneWayStream{t: t, sendErr: tt.sendErr, closeErr: tt.closeErr}
			conn := &oneWayConnection{stream: stream, openErr: tt.openErr}

			err := NewServiceClient(conn).SendEvent(ctx, request)
			// Callers need the original failure, not a later cleanup error.
			if err != tt.wantErr {
				t.Errorf("error = %v, want the original error %v", err, tt.wantErr)
			}
			if conn.openCalls != 1 || conn.receivedCtx != ctx {
				t.Errorf("NewStream calls = %d, context forwarded = %v",
					conn.openCalls, conn.receivedCtx == ctx)
			}
			if stream.sendCalls != tt.wantSend {
				t.Errorf("SendMsg calls = %d, want %d", stream.sendCalls, tt.wantSend)
			}
			if tt.wantSend != 0 && stream.request != request {
				t.Error("SendMsg did not receive the original request")
			}
			// The caller has no stream handle, so this method must release it.
			if stream.closeCalls != tt.wantClose {
				t.Errorf("Close calls = %d, want %d", stream.closeCalls, tt.wantClose)
			}
		})
	}
}

// oneWayConnection lets us test allocation failure without a real VPP.
type oneWayConnection struct {
	api.Connection
	receivedCtx context.Context
	stream      *oneWayStream
	openErr     error
	openCalls   int
}

func (c *oneWayConnection) NewStream(ctx context.Context, _ ...api.StreamOption) (api.Stream, error) {
	c.openCalls++
	c.receivedCtx = ctx
	if c.openErr != nil {
		return nil, c.openErr
	}
	return c.stream, nil
}

// oneWayStream makes send and close fail separately to detect a hidden send error.
type oneWayStream struct {
	api.Stream
	t          *testing.T
	sendErr    error
	closeErr   error
	request    api.Message
	sendCalls  int
	closeCalls int
}

func (s *oneWayStream) SendMsg(request api.Message) error {
	if s.closeCalls != 0 {
		s.t.Error("stream was closed before sending the request")
	}
	s.sendCalls++
	s.request = request
	return s.sendErr
}

func (s *oneWayStream) Close() error {
	s.closeCalls++
	return s.closeErr
}
