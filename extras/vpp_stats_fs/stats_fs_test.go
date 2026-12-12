package main

import (
	"context"
	"testing"

	"github.com/hanwen/go-fuse/v2/fs"
	"go.fd.io/govpp/adapter"
)

func TestPopulateDirCounterDirectoryCollision(t *testing.T) {
	cases := []struct {
		name    string
		entries []string
		want    map[string]string
	}{
		{
			name:    "ordinary paths stay unchanged",
			entries: []string{"/sys/heartbeat", "/if/names", "/if/rx", "/err/node/error packets", "/node/clocks"},
			want: map[string]string{
				"sys/heartbeat":          "/sys/heartbeat",
				"if/names":               "/if/names",
				"if/rx":                  "/if/rx",
				"err/node/error_packets": "/err/node/error packets",
				"node/clocks":            "/node/clocks",
			},
		},
		{
			name:    "literal basename wins normalization collision",
			entries: []string{"/plugin/error_packets", "/plugin/error packets"},
			want: map[string]string{
				"plugin/error_packets":       "/plugin/error_packets",
				"plugin/error_packets.value": "/plugin/error packets",
			},
		},
		{
			name:    "shared prefix",
			entries: []string{"/if/rx", "/if/rx/0"},
			want:    map[string]string{"if/rx.value": "/if/rx", "if/rx/0": "/if/rx/0"},
		},
		{
			name:    "existing suffixes",
			entries: []string{"/if/rx", "/if/rx/0", "/if/rx.value", "/if/rx.value.1", "/if/rx.value.2/packets"},
			want: map[string]string{
				"if/rx.value.3":         "/if/rx",
				"if/rx/0":               "/if/rx/0",
				"if/rx.value":           "/if/rx.value",
				"if/rx.value.1":         "/if/rx.value.1",
				"if/rx.value.2/packets": "/if/rx.value.2/packets",
			},
		},
		{
			name:    "nested collisions",
			entries: []string{"/if", "/if/rx", "/if/rx/0"},
			want:    map[string]string{"if.value": "/if", "if/rx.value": "/if/rx", "if/rx/0": "/if/rx/0"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Run both orders to ensure the mapping is independent of VPP's index order.
			for _, reverse := range []bool{false, true} {
				root := &dirNode{}
				fs.NewNodeFS(root, &fs.Options{OnAdd: func(context.Context) {}})
				stats := &adapter.StatDir{Epoch: 42}
				for i := range tc.entries {
					if reverse {
						i = len(tc.entries) - 1 - i
					}
					stats.Entries = append(stats.Entries, adapter.StatEntry{StatIdentifier: adapter.StatIdentifier{Name: []byte(tc.entries[i])}})
				}
				if status := populateDir(context.Background(), &root.Inode, nil, stats, "/"); status != 0 {
					t.Fatal(status)
				}
				if root.epoch != stats.Epoch {
					t.Fatalf("epoch = %d, want %d", root.epoch, stats.Epoch)
				}
				assertStatsTree(t, &root.Inode, "", tc.want)
			}
		})
	}
}

func TestPopulateDirRefresh(t *testing.T) {
	root := &dirNode{}
	fs.NewNodeFS(root, &fs.Options{OnAdd: func(context.Context) {}})
	stats := &adapter.StatDir{Epoch: 1, Entries: []adapter.StatEntry{
		{StatIdentifier: adapter.StatIdentifier{Name: []byte("/if/rx")}},
	}}
	if status := populateDir(context.Background(), &root.Inode, nil, stats, "/"); status != 0 {
		t.Fatal(status)
	}
	stats.Epoch++
	stats.Entries = append(stats.Entries, adapter.StatEntry{StatIdentifier: adapter.StatIdentifier{Name: []byte("/if/rx/0")}})
	if status := populateDir(context.Background(), &root.Inode, nil, stats, "/"); status != 0 {
		t.Fatal(status)
	}
	assertStatsTree(t, &root.Inode, "", map[string]string{"if/rx.value": "/if/rx", "if/rx/0": "/if/rx/0"})
	stats.Epoch++
	stats.Entries = stats.Entries[:1]
	if status := populateDir(context.Background(), &root.Inode, nil, stats, "/"); status != 0 {
		t.Fatal(status)
	}
	assertStatsTree(t, &root.Inode, "", map[string]string{"if/rx": "/if/rx"})
}

func TestPopulateSubdirectory(t *testing.T) {
	root := &dirNode{}
	fs.NewNodeFS(root, &fs.Options{OnAdd: func(context.Context) {}})
	stats := &adapter.StatDir{Epoch: 42}
	for _, name := range []string{"/if", "/if/rx", "/if/rx/0", "/if2/rx"} {
		stats.Entries = append(stats.Entries, adapter.StatEntry{StatIdentifier: adapter.StatIdentifier{Name: []byte(name)}})
	}
	if status := populateDir(context.Background(), &root.Inode, nil, stats, "/if"); status != 0 {
		t.Fatal(status)
	}
	assertStatsTree(t, &root.Inode, "", map[string]string{"rx.value": "/if/rx", "rx/0": "/if/rx/0"})
}

func assertStatsTree(t *testing.T, root *fs.Inode, prefix string, want map[string]string) {
	t.Helper()
	got := make(map[string]string)
	var visit func(*fs.Inode, string)
	visit = func(node *fs.Inode, prefix string) {
		for name, child := range node.Children() {
			full := prefix + name
			switch ops := child.Operations().(type) {
			case *dirNode:
				visit(child, full+"/")
			case *statNode:
				got[full] = ops.name
			default:
				t.Fatalf("unexpected node type %T", ops)
			}
		}
	}
	visit(root, prefix)
	if len(got) != len(want) {
		t.Fatalf("tree = %v, want %v", got, want)
	}
	for file, stat := range want {
		if got[file] != stat {
			t.Errorf("%s maps to %q, want %q", file, got[file], stat)
		}
	}
}
