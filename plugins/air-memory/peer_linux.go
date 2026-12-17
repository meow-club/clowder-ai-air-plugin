package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func processImage(pid int) string {
	name, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	return name
}

func clientProcess(client, port, parent int, mcp bool) int {
	tcp, e := os.ReadFile("/proc/net/tcp")
	if e != nil {
		return 0
	}
	tuple := fmt.Sprintf("0100007F:%04X 0100007F:%04X 01 ", client, port)
	var inode string
	for line := range strings.SplitSeq(string(tcp), "\n") {
		if strings.Contains(line, tuple) {
			fields := strings.Fields(line)
			if len(fields) > 9 {
				inode = fields[9]
			}
			break
		}
	}
	if inode == "" || inode == "0" {
		return 0
	}
	owns := func(pid int) bool {
		dir := fmt.Sprintf("/proc/%d/fd", pid)
		fds, _ := os.ReadDir(dir)
		for _, fd := range fds {
			name, _ := os.Readlink(filepath.Join(dir, fd.Name()))
			if name == "socket:["+inode+"]" {
				return true
			}
		}
		return false
	}
	if owns(parent) {
		return parent
	}
	if mcp {
		entries, _ := os.ReadDir("/proc")
		for _, entry := range entries {
			pid, e := strconv.Atoi(entry.Name())
			if e == nil && filepath.Base(processImage(pid)) == "clowder" && owns(pid) {
				return pid
			}
		}
	}
	return 0
}
