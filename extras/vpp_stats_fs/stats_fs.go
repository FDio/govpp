/*
 * Copyright (c) 2021 Cisco Systems and/or its affiliates.
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at:
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

/*Go-FUSE allows us to define the behaviour of our filesystem by recoding any primitive function we need.
 *The structure of the filesystem is constructed as a tree.
 *Each type of nodes (root, directory, file) follows its own prmitives.
 */
package main

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"go.fd.io/govpp/adapter"
	"go.fd.io/govpp/adapter/statsclient"
)

func updateDir(ctx context.Context, n *fs.Inode, cl *statsclient.StatsClient, dirPath string) syscall.Errno {
	stats, err := cl.PrepareDir(dirPath)
	if err != nil {
		LogMsg(fmt.Sprintf("Listing stats index failed: %v\n", err))
		return syscall.EAGAIN
	}

	return populateDir(ctx, n, cl, stats, dirPath)
}

// populateDir builds directories before files because a counter can also be a
// prefix of another counter. Preserve such values as <name>.value alongside the
// directory, adding a numeric suffix if that filename is already occupied.
func populateDir(ctx context.Context, n *fs.Inode, cl *statsclient.StatsClient, stats *adapter.StatDir, dirPath string) syscall.Errno {
	n.Operations().(*dirNode).epoch = stats.Epoch
	n.RmAllChildren()

	type counterFile struct {
		parent   *fs.Inode
		filename string
		statName string
	}
	var files []counterFile
	prefix := strings.TrimSuffix(dirPath, "/") + "/"
	for _, entry := range stats.Entries {
		name := string(entry.Name)
		// PrepareDir uses a regular expression and can also match the directory
		// itself or sibling prefixes. Only populate descendants of this directory.
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		entryDir, base := filepath.Split(strings.TrimPrefix(name, prefix))
		if base == "" {
			continue
		}
		parent := n
		for _, component := range strings.Split(entryDir, "/") {
			if component == "" {
				continue
			}
			child := parent.GetChild(component)
			if child == nil {
				child = parent.NewInode(ctx, &dirNode{client: cl, epoch: stats.Epoch},
					fs.StableAttr{Mode: fuse.S_IFDIR})
				parent.AddChild(component, child, true)
			}
			parent = child
		}
		files = append(files, counterFile{parent: parent, filename: strings.ReplaceAll(base, " ", "_"), statName: name})
	}

	// Prefer literal basenames over space-normalized names, then sort by stat
	// name so collision resolution does not depend on VPP's stats index order.
	sort.Slice(files, func(i, j int) bool {
		iLiteral := files[i].filename == filepath.Base(files[i].statName)
		jLiteral := files[j].filename == filepath.Base(files[j].statName)
		if iLiteral != jLiteral {
			return iLiteral
		}
		return files[i].statName < files[j].statName
	})
	addFile := func(file counterFile, filename string) {
		child := file.parent.NewPersistentInode(ctx, &statNode{client: cl, name: file.statName}, fs.StableAttr{})
		file.parent.AddChild(filename, child, false)
	}
	var collisions []counterFile
	for _, file := range files {
		if file.parent.GetChild(file.filename) == nil {
			addFile(file, file.filename)
		} else {
			collisions = append(collisions, file)
		}
	}
	// Reserve original filenames before assigning aliases so that native
	// counters named <name>.value (or <name>.value.N) remain accessible.
	for _, file := range collisions {
		filename := file.filename + ".value"
		for suffix := 1; file.parent.GetChild(filename) != nil; suffix++ {
			filename = fmt.Sprintf("%s.value.%d", file.filename, suffix)
		}
		addFile(file, filename)
	}
	return 0
}

func getCounterContent(name string, client *statsclient.StatsClient) (content string, status syscall.Errno) {
	content = ""
	statsDir, err := client.PrepareDir("^" + regexp.QuoteMeta(name) + "$")
	if err != nil {
		LogMsg(fmt.Sprintf("Dumping stats on index failed: %v\n", err))
		return content, syscall.EAGAIN
	}
	if len(statsDir.Entries) != 1 {
		return content, syscall.ENOENT
	}
	result := statsDir.Entries[0]
	if result.Data == nil {
		return content, 0
	}

	switch result.Type {
	case adapter.ScalarIndex:
		stats := result.Data.(adapter.ScalarStat)
		content = fmt.Sprintf("%.2f\n", stats)
	case adapter.ErrorIndex:
		stats := result.Data.(adapter.ErrorStat)
		content = fmt.Sprintf("%-16s%s\n", "Index", "Count")
		for i, value := range stats {
			content += fmt.Sprintf("%-16d%d\n", i, value)
		}
	case adapter.SimpleCounterVector:
		stats := result.Data.(adapter.SimpleCounterStat)
		content = fmt.Sprintf("%-16s%-16s%s\n", "Thread", "Index", "Packets")
		for i, vector := range stats {
			for j, value := range vector {
				content += fmt.Sprintf("%-16d%-16d%d\n", i, j, value)
			}
		}
	case adapter.CombinedCounterVector:
		stats := result.Data.(adapter.CombinedCounterStat)
		content = fmt.Sprintf("%-16s%-16s%-16s%s\n", "Thread", "Index", "Packets", "Bytes")
		for i, vector := range stats {
			for j, value := range vector {
				content += fmt.Sprintf("%-16d%-16d%-16d%d\n", i, j, value[0], value[1])
			}
		}
	case adapter.NameVector:
		stats := result.Data.(adapter.NameStat)
		content = fmt.Sprintf("%-16s%s\n", "Index", "Name")
		for i, value := range stats {
			content += fmt.Sprintf("%-16d%s\n", i, string(value))
		}
	default:
		content = fmt.Sprintf("Unknown stat type: %s\n", result.Type)
		//For now, the empty type (file deleted) is not implemented in GoVPP
		return content, syscall.ENOENT
	}
	return content, fs.OK
}

// The dirNode structure represents directories
type dirNode struct {
	fs.Inode
	client *statsclient.StatsClient
	epoch  int64
}

var _ = (fs.NodeOpendirer)((*dirNode)(nil))
var _ = (fs.NodeGetattrer)((*dirNode)(nil))
var _ = (fs.NodeOnAdder)((*dirNode)(nil))

func (dn *dirNode) OnAdd(ctx context.Context) {
	if dn.IsRoot() {
		status := updateDir(ctx, &dn.Inode, dn.client, "/")
		if status != 0 {
			panic(fmt.Sprintf("updateDir errored with %s", status.Error()))
		}
	}
}

func (dn *dirNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mtime = uint64(time.Now().Unix())
	out.Atime = out.Mtime
	out.Ctime = out.Mtime
	return 0
}

func (dn *dirNode) Opendir(ctx context.Context) syscall.Errno {
	status := syscall.Errno(syscall.F_OK)
	sleepTime := 10 * time.Millisecond
	newEpoch, inProgress := dn.client.GetEpoch()
	for inProgress {
		newEpoch, inProgress = dn.client.GetEpoch()
		time.Sleep(sleepTime)
		sleepTime = sleepTime * 2
	}

	//We check that the directory epoch is up to date
	if dn.epoch != newEpoch {
		//directoryPath is the path to the current directory from root
		directoryPath := path.Clean("/" + dn.Path(nil) + "/")
		status = updateDir(ctx, &dn.Inode, dn.client, directoryPath)
	}
	return status
}

// The statNode structure represents counters
type statNode struct {
	fs.Inode
	client *statsclient.StatsClient
	name   string
}

var _ = (fs.NodeOpener)((*statNode)(nil))
var _ = (fs.NodeGetattrer)((*statNode)(nil))

func (fh *statNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mtime = uint64(time.Now().Unix())
	out.Atime = out.Mtime
	out.Ctime = out.Mtime
	// Reads from an open file handle use the snapshot captured by Open. Keep
	// Getattr consistent with that snapshot instead of reporting the live size.
	if opened, ok := f.(*statFH); ok {
		out.Size = uint64(len(opened.data))
		return 0
	}
	content, status := getCounterContent(fh.name, fh.client)
	if status != 0 {
		return status
	}
	out.Size = uint64(len(content))
	return 0
}

// When a file is opened, the correpsonding counter value is dumped and a file handle is created
func (sn *statNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	content, status := getCounterContent(sn.name, sn.client)
	if status == syscall.ENOENT {
		_, parent := sn.Parent()
		parent.RmChild(sn.Path(parent))

	}
	return &statFH{data: []byte(content)}, fuse.FOPEN_DIRECT_IO, status
}

/* The statFH structure aims at dislaying the counters dynamically.
 * It allows the Kernel to read data as I/O without having to specify files sizes, as they may evolve dynamically.
 */
type statFH struct {
	data []byte
}

var _ = (fs.FileReader)((*statFH)(nil))

func (fh *statFH) Read(ctx context.Context, data []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	end := int(off) + len(data)
	if end > len(fh.data) {
		end = len(fh.data)
	}
	if off >= int64(len(fh.data)) {
		return fuse.ReadResultData(nil), fs.OK
	}
	return fuse.ReadResultData(fh.data[off:end]), fs.OK
}

// NewStatsFileSystem creates the fs for the stat segment.
func NewStatsFileSystem(sc *statsclient.StatsClient) (root fs.InodeEmbedder, err error) {
	return &dirNode{client: sc}, nil
}
