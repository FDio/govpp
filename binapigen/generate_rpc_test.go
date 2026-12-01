// Copyright (c) 2026 Cisco and/or its affiliates.
// SPDX-License-Identifier: Apache-2.0

package binapigen

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"go.fd.io/govpp/binapigen/vppapi"
)

func TestGenerateRPCOneWayStreamLifecycle(t *testing.T) {
	// Test the template so regeneration cannot silently bring the leak back.
	out := t.TempDir()
	requestHeader := []vppapi.Field{
		{Name: "_vl_msg_id", Type: "u16"},
		{Name: "client_index", Type: "u32"},
		{Name: "context", Type: "u32"},
	}
	file := vppapi.File{
		Name: "oneway",
		CRC:  "0x00000000",
		Messages: []vppapi.Message{
			{Name: "control_ping", Fields: requestHeader},
			{Name: "control_ping_reply", Fields: []vppapi.Field{
				{Name: "_vl_msg_id", Type: "u16"},
				{Name: "context", Type: "u32"},
			}},
			{Name: "send_event", Fields: requestHeader},
		},
		Service: &vppapi.Service{RPCs: []vppapi.RPC{
			{Request: "send_event", Reply: "null"},
		}},
	}
	gen, err := New(Options{OutputDir: out}, &vppapi.VppInput{
		Schema: vppapi.Schema{Files: []vppapi.File{file}},
	})
	if err != nil {
		t.Fatal(err)
	}
	GenerateAPI(gen, gen.Files[0])
	GenerateRPC(gen, gen.Files[0])
	if err := gen.Generate(); err != nil {
		t.Fatal(err)
	}

	fixture, err := os.ReadFile("testdata/oneway_test.go")
	if err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join(out, "oneway", "oneway_test.go")
	if err := os.WriteFile(fixturePath, fixture, 0600); err != nil {
		t.Fatal(err)
	}

	// Running generated code catches behavior bugs that a text check could miss.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-mod=readonly", "-count=1", "-v",
		filepath.Join(out, "oneway", "oneway.ba.go"),
		filepath.Join(out, "oneway", "oneway_rpc.ba.go"), fixturePath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated one-way RPC tests failed: %v\n%s", err, output)
	}
	t.Logf("generated one-way RPC tests:\n%s", output)
}
