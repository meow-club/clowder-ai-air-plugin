package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var mcpConfigAgents = []string{
	"claude", "codex", "agy", "antigravity", "gemini", "devin", "dsh",
	"pi", "kimi", "grok", "zcode", "codebuddy", "workbuddy", "cursor", "opencode",
}

type airMCPServerConfig struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	Agents    []string          `json:"agents"`
}

type mcpConfigSet struct {
	air         string
	claude      string
	antigravity string
	codex       string
}

func validConfigFormat(format string) bool {
	switch format {
	case "air", "claude", "codex", "antigravity":
		return true
	}
	return false
}

func actorFromEnv() Actor {
	return Actor{Agent: os.Getenv("CLOWDER_AGENT_ID"), Project: os.Getenv("CLOWDER_PROJECT_PATH")}
}

func commandPath() (string, error) {
	bin, e := os.Executable()
	if e != nil {
		return "", e
	}
	return filepath.Abs(bin)
}

// configEnv builds an explicit allowlist. It never copies the process
// environment, so API keys and other credentials cannot leak into configs.
func configEnv(a Actor, dir string, pinIdentity bool) map[string]string {
	env := map[string]string{}
	if dir != "" {
		if abs, e := filepath.Abs(dir); e == nil {
			env["AIR_MEMORY_DATA_DIR"] = abs
		} else {
			env["AIR_MEMORY_DATA_DIR"] = dir
		}
	}
	if v := os.Getenv("AIR_MEMORY_AIR_DB"); strings.TrimSpace(v) != "" {
		env["AIR_MEMORY_AIR_DB"] = v
	}
	if pinIdentity {
		if a.Agent != "" {
			env["CLOWDER_AGENT_ID"] = a.Agent
		}
		if a.Project != "" {
			env["CLOWDER_PROJECT_PATH"] = a.Project
		}
	}
	return env
}

func formatMCPConfig(format string, a Actor, dir string) (string, error) {
	bin, e := commandPath()
	if e != nil {
		return "", e
	}
	switch format {
	case "air":
		// Air injects CLOWDER_AGENT_ID / CLOWDER_TOPIC_ID dynamically per
		// session, so the default config must not pin any identity.
		cfg := airMCPServerConfig{
			Name:      "air-memory",
			Transport: "stdio",
			Command:   bin,
			Args:      []string{"stdio"},
			Env:       configEnv(Actor{}, dir, false),
			Agents:    append([]string(nil), mcpConfigAgents...),
		}
		b, e := json.MarshalIndent(cfg, "", "  ")
		return string(b), e
	case "claude", "antigravity":
		payload := object{"mcpServers": object{"air-memory": object{
			"command": bin,
			"args":    []string{"stdio"},
			"env":     configEnv(a, dir, true),
		}}}
		b, e := json.MarshalIndent(payload, "", "  ")
		return string(b), e
	case "codex":
		env := configEnv(a, dir, true)
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		b.WriteString("[mcp_servers.air-memory]\ncommand = ")
		v, _ := json.Marshal(bin)
		b.Write(v)
		b.WriteString("\nargs = [\"stdio\"]\n[mcp_servers.air-memory.env]\n")
		for _, k := range keys {
			v, _ := json.Marshal(env[k])
			b.WriteString(k + " = ")
			b.Write(v)
			b.WriteByte('\n')
		}
		return b.String(), nil
	default:
		return "", errors.New("usage: air-memory print-mcp-config [air|claude|codex|antigravity]")
	}
}

func mcpConfigs(a Actor, dir string) (mcpConfigSet, error) {
	var out mcpConfigSet
	var e error
	if out.air, e = formatMCPConfig("air", a, dir); e != nil {
		return out, e
	}
	if out.claude, e = formatMCPConfig("claude", a, dir); e != nil {
		return out, e
	}
	if out.antigravity, e = formatMCPConfig("antigravity", a, dir); e != nil {
		return out, e
	}
	if out.codex, e = formatMCPConfig("codex", a, dir); e != nil {
		return out, e
	}
	return out, nil
}

func printMCPConfig(format string, a Actor, dir string, w io.Writer) error {
	if !validConfigFormat(format) {
		return errors.New("usage: air-memory print-mcp-config [air|claude|codex|antigravity]")
	}
	s, e := formatMCPConfig(format, a, dir)
	if e != nil {
		return e
	}
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	_, e = io.WriteString(w, s)
	return e
}
