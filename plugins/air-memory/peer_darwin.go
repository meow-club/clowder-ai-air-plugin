package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func systemOutput(cmd string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	b, e := exec.CommandContext(ctx, cmd, args...).Output()
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func processImage(pid int) string {
	return systemOutput("/bin/ps", "-p", strconv.Itoa(pid), "-o", "comm=")
}

func clientProcess(client, port, parent int, mcp bool) int {
	args := []string{"-nP", "-a", "-iTCP@127.0.0.1:" + strconv.Itoa(port), "-sTCP:ESTABLISHED", "-Fpn"}
	if !mcp {
		args = append(args, "-p", strconv.Itoa(parent))
	}
	tuple := fmt.Sprintf("n127.0.0.1:%d->127.0.0.1:%d", client, port)
	pid := 0
	for line := range strings.SplitSeq(systemOutput("/usr/sbin/lsof", args...), "\n") {
		if strings.HasPrefix(line, "p") {
			pid, _ = strconv.Atoi(line[1:])
		}
		if line == tuple {
			return pid
		}
	}
	return 0
}
