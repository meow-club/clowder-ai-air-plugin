package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var wantMCPAgents = []string{
	"claude", "codex", "agy", "antigravity", "gemini", "devin", "dsh",
	"pi", "kimi", "grok", "zcode", "codebuddy", "workbuddy", "cursor", "opencode",
}

func printCLIConfig(t *testing.T, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := runMainIO(t.Context(), append([]string{"print-mcp-config"}, args...), strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("print-mcp-config %v: %v (stderr=%q)", args, err, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("print-mcp-config wrote stderr: %q", errOut.String())
	}
	return out.String()
}

func decodeAirConfig(t *testing.T, raw string) airMCPServerConfig {
	t.Helper()
	var cfg airMCPServerConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("invalid Air JSON: %v\n%s", err, raw)
	}
	return cfg
}

type jsonMCPConfig struct {
	MCPServers map[string]struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	} `json:"mcpServers"`
}

func decodeJSONMCPConfig(t *testing.T, raw string) jsonMCPConfig {
	t.Helper()
	var cfg jsonMCPConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("invalid mcpServers JSON: %v\n%s", err, raw)
	}
	return cfg
}

func parseCodexMCPConfig(t *testing.T, raw string) (command string, args []string, env map[string]string) {
	t.Helper()
	env = map[string]string{}
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) == 0 || lines[0] != "[mcp_servers.air-memory]" {
		t.Fatalf("invalid Codex TOML header: %q", raw)
	}
	section := "server"
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if line != "[mcp_servers.air-memory.env]" || section != "server" {
				t.Fatalf("unexpected Codex TOML section %q", line)
			}
			section = "env"
			continue
		}
		key, value, ok := strings.Cut(line, " = ")
		if !ok {
			t.Fatalf("invalid Codex TOML line %q", line)
		}
		if section == "server" {
			switch key {
			case "command":
				if err := json.Unmarshal([]byte(value), &command); err != nil || command == "" {
					t.Fatalf("invalid Codex command %q", value)
				}
			case "args":
				if err := json.Unmarshal([]byte(value), &args); err != nil {
					t.Fatalf("invalid Codex args %q", value)
				}
			default:
				t.Fatalf("unexpected Codex server key %q", key)
			}
			continue
		}
		var decoded string
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			t.Fatalf("invalid Codex env value for %s: %q", key, value)
		}
		if _, exists := env[key]; exists {
			t.Fatalf("duplicate Codex env key %s", key)
		}
		env[key] = decoded
	}
	if command == "" || len(args) == 0 {
		t.Fatalf("incomplete Codex config: %q", raw)
	}
	return command, args, env
}

func TestPrintMCPConfigAirAndPinnedFormats(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project with space")
	dir := filepath.Join(t.TempDir(), "data with space")
	fakeAir := filepath.Join(t.TempDir(), "fake air library.db")
	t.Setenv("AIR_MEMORY_DATA_DIR", dir)
	t.Setenv("AIR_MEMORY_AIR_DB", fakeAir)
	t.Setenv("CLOWDER_AGENT_ID", "agent-roundtrip")
	t.Setenv("CLOWDER_PROJECT_PATH", project)
	secrets := []string{"sk-test-secret-value", "embedding-secret-value", "https://secret.invalid/v1"}
	t.Setenv("AIR_MEMORY_API_KEY", secrets[0])
	t.Setenv("AIR_MEMORY_EMBEDDING_KEY", secrets[1])
	t.Setenv("AIR_MEMORY_BASE_URL", secrets[2])
	t.Setenv("AIR_MEMORY_EMBEDDING_URL", secrets[2])
	t.Setenv("AIR_MEMORY_EMBEDDING_MODEL", "embedding-model")
	t.Setenv("OPENAI_API_KEY", secrets[0])
	t.Setenv("CLOWDER_PLUGIN_ID", "air-memory")
	t.Setenv("DATA_DIR", filepath.Join(t.TempDir(), "other-data"))

	bin, err := commandPath()
	if err != nil || !filepath.IsAbs(bin) {
		t.Fatalf("command path is not absolute: %q %v", bin, err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}

	rawAir := printCLIConfig(t)
	if !strings.HasSuffix(rawAir, "\n") || strings.HasSuffix(rawAir, "\n\n") {
		t.Fatalf("Air config must end with exactly one newline: %q", rawAir)
	}
	var airDoc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawAir), &airDoc); err != nil {
		t.Fatalf("Air config is not valid JSON: %v\n%s", err, rawAir)
	}
	for _, key := range []string{"name", "transport", "command", "args", "env", "agents"} {
		if _, ok := airDoc[key]; !ok {
			t.Fatalf("Air config missing %q: %s", key, rawAir)
		}
	}
	if len(airDoc) != 6 {
		t.Fatalf("Air config has unexpected fields: %s", rawAir)
	}
	air := decodeAirConfig(t, rawAir)
	if air.Name != "air-memory" || air.Transport != "stdio" || air.Command != bin ||
		!reflect.DeepEqual(air.Args, []string{"stdio"}) {
		t.Fatalf("unexpected Air config fields: %+v", air)
	}
	if !reflect.DeepEqual(air.Agents, wantMCPAgents) || len(air.Agents) != 15 {
		t.Fatalf("unexpected Air agents: %v", air.Agents)
	}
	wantAirEnv := map[string]string{"AIR_MEMORY_DATA_DIR": absDir, "AIR_MEMORY_AIR_DB": fakeAir}
	if !reflect.DeepEqual(air.Env, wantAirEnv) {
		t.Fatalf("Air env must only contain safe overrides, got %v want %v", air.Env, wantAirEnv)
	}
	for _, secret := range secrets {
		if strings.Contains(rawAir, secret) {
			t.Fatalf("Air config leaked credential %q", secret)
		}
	}
	for _, key := range []string{"CLOWDER_AGENT_ID", "CLOWDER_PROJECT_PATH"} {
		if _, ok := air.Env[key]; ok {
			t.Fatalf("Air config must not pin dynamic identity key %s: %v", key, air.Env)
		}
	}

	wantPinnedEnv := map[string]string{
		"AIR_MEMORY_DATA_DIR":  absDir,
		"AIR_MEMORY_AIR_DB":    fakeAir,
		"CLOWDER_AGENT_ID":     "agent-roundtrip",
		"CLOWDER_PROJECT_PATH": project,
	}
	for _, format := range []string{"claude", "antigravity"} {
		raw := printCLIConfig(t, format)
		for _, secret := range secrets {
			if strings.Contains(raw, secret) {
				t.Fatalf("%s config leaked credential %q", format, secret)
			}
		}
		doc := decodeJSONMCPConfig(t, raw)
		if len(doc.MCPServers) != 1 {
			t.Fatalf("%s config must contain one server: %s", format, raw)
		}
		server, ok := doc.MCPServers["air-memory"]
		if !ok || server.Command != bin || !reflect.DeepEqual(server.Args, []string{"stdio"}) {
			t.Fatalf("unexpected %s server config: %+v", format, server)
		}
		if !reflect.DeepEqual(server.Env, wantPinnedEnv) {
			t.Fatalf("%s env mismatch: got %v want %v", format, server.Env, wantPinnedEnv)
		}
		// Parsing the serialized JSON back into the same model is stable.
		again := decodeJSONMCPConfig(t, raw)
		if !reflect.DeepEqual(again, doc) {
			t.Fatalf("%s JSON round-trip changed config", format)
		}
	}

	rawCodex := printCLIConfig(t, "codex")
	for _, secret := range secrets {
		if strings.Contains(rawCodex, secret) {
			t.Fatalf("codex config leaked credential %q", secret)
		}
	}
	cmd, args, env := parseCodexMCPConfig(t, rawCodex)
	if cmd != bin || !reflect.DeepEqual(args, []string{"stdio"}) || !reflect.DeepEqual(env, wantPinnedEnv) {
		t.Fatalf("unexpected Codex config: cmd=%q args=%v env=%v\n%s", cmd, args, env, rawCodex)
	}
	if !strings.HasPrefix(rawCodex, "[mcp_servers.air-memory]\n") || !strings.Contains(rawCodex, "[mcp_servers.air-memory.env]\n") {
		t.Fatalf("unexpected Codex TOML layout:\n%s", rawCodex)
	}
}

func TestPrintMCPConfigUsageAndUnsetIdentity(t *testing.T) {
	t.Setenv("AIR_MEMORY_DATA_DIR", t.TempDir())
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	t.Setenv("CLOWDER_AGENT_ID", "")
	t.Setenv("CLOWDER_PROJECT_PATH", "")
	for _, args := range [][]string{{"yaml"}, {"air", "extra"}} {
		var out, errOut bytes.Buffer
		if err := runMainIO(t.Context(), append([]string{"print-mcp-config"}, args...), strings.NewReader(""), &out, &errOut); err == nil {
			t.Fatalf("expected usage error for %v", args)
		}
		if out.Len() != 0 {
			t.Fatalf("usage error wrote stdout: %q", out.String())
		}
	}
	claude := decodeJSONMCPConfig(t, printCLIConfig(t, "claude"))
	env := claude.MCPServers["air-memory"].Env
	if _, ok := env["CLOWDER_AGENT_ID"]; ok {
		t.Fatalf("unset agent should not be pinned: %v", env)
	}
	if _, ok := env["CLOWDER_PROJECT_PATH"]; ok {
		t.Fatalf("unset project should not be pinned: %v", env)
	}
	if env["AIR_MEMORY_AIR_DB"] != "off" {
		t.Fatalf("explicit AIR_MEMORY_AIR_DB=off must be forwarded: %v", env)
	}
}

func TestAPICLIAllFormats(t *testing.T) {
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	t.Setenv("AIR_MEMORY_API_KEY", "sk-api-secret-value")
	s := hybridStore(t)
	a := Actor{Agent: "cli-agent", Project: filepath.Join(t.TempDir(), "cli project")}
	base := testServiceAs(t, s, a)
	post(t, base+"/api/cli", "host", object{}, 401)
	raw := post(t, base+"/api/cli", "owner", object{"agent": a.Agent, "project": a.Project}, 200)
	if bytes.Contains(raw, []byte("sk-api-secret-value")) {
		t.Fatal("CLI endpoint leaked credential")
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("bad /api/cli response: %v %s", err, raw)
	}
	na, err := normalize(a)
	if err != nil {
		t.Fatal(err)
	}
	want, err := mcpConfigs(na, s.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got["air"] != want.air || got["claude"] != want.claude ||
		got["antigravity"] != want.antigravity || got["codex"] != want.codex {
		t.Fatalf("/api/cli mismatch:\n got=%v\n want=%+v", got, want)
	}
	air := decodeAirConfig(t, got["air"])
	if !reflect.DeepEqual(air.Agents, wantMCPAgents) || air.Env["AIR_MEMORY_AIR_DB"] != "off" {
		t.Fatalf("unexpected /api/cli Air config: %+v", air)
	}
	if _, ok := air.Env["CLOWDER_AGENT_ID"]; ok {
		t.Fatalf("/api/cli Air config must remain dynamic: %+v", air)
	}
	claude := decodeJSONMCPConfig(t, got["claude"])
	server := claude.MCPServers["air-memory"]
	if server.Env["CLOWDER_AGENT_ID"] != na.Agent || server.Env["CLOWDER_PROJECT_PATH"] != na.Project {
		t.Fatalf("/api/cli pinned identity mismatch: %+v", server.Env)
	}
}
