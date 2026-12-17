package main

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Manifest v2 currently sends no shared secret. For bundled mode only, bind
// hook traffic to the launching process and MCP to its sibling CLI. A plain
// loopback connection with forged X-Clowder-* headers is never an identity.
func parentVerifier(port int) func(string, bool) bool {
	parent := os.Getppid()
	path := processImage(parent)
	if parent <= 1 || !filepath.IsAbs(path) {
		return nil
	}
	cli := "clowder"
	if runtime.GOOS == "windows" {
		cli += ".exe"
	}
	expected := filepath.Join(filepath.Dir(path), cli)
	return func(remote string, mcp bool) bool {
		ip, p, e := net.SplitHostPort(remote)
		if e != nil || ip != "127.0.0.1" {
			return false
		}
		client, e := strconv.Atoi(p)
		if e != nil {
			return false
		}
		pid := clientProcess(client, port, parent, mcp)
		if pid <= 1 {
			return false
		}
		image := processImage(pid)
		if pid == parent {
			return path == image
		}
		if !mcp {
			return false
		}
		if runtime.GOOS == "windows" {
			return strings.EqualFold(image, expected)
		}
		return image == expected
	}
}
