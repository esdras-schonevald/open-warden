package config

import "testing"

func TestDefaults(t *testing.T) {
	c := &Config{Model: "m"}
	c.Defaults()
	if c.Run.Timeout <= 0 || c.Run.ToolTimeout <= 0 || c.Run.ToolRetries <= 0 || c.Run.PollInterval <= 0 || c.Run.OutputHeadroom <= 0 {
		t.Fatalf("defaults not applied: %+v", c.Run)
	}
	if !c.Run.Auto() {
		t.Fatal("auto-approve should default to true")
	}
	if c.StateFile == "" {
		t.Fatal("state file default missing")
	}
}

func TestLimitsFor(t *testing.T) {
	l := &Limits{RPM: 10, TPM: 100, Models: map[string]*Limits{
		"m": {RPM: 2},
	}}
	got := l.For("m")
	if got.RPM != 2 || got.TPM != 100 {
		t.Fatalf("override merge wrong: %+v", got)
	}
	got = l.For("m#high")
	if got.RPM != 2 || got.TPM != 100 {
		t.Fatalf("variant should use base model limits: %+v", got)
	}
}

func TestHasModel(t *testing.T) {
	c := &Config{}
	if c.HasModel() {
		t.Fatal("empty config should not report a model")
	}
	c.Model = "x"
	if !c.HasModel() {
		t.Fatal("model should be detected")
	}
}

func TestEconomyDefaults(t *testing.T) {
	balanced := &Economy{}
	balanced.Defaults()
	if balanced.Mode != "balanced" || !balanced.On() {
		t.Fatalf("balanced mode not applied: %+v", balanced)
	}
	if balanced.ToolOutput.MaxLines != 200 || balanced.Compaction.KeepTokens != 8000 ||
		balanced.Compaction.Buffer != 16000 ||
		balanced.MaxOutputTokens == nil || *balanced.MaxOutputTokens != DefaultMaxOutputTokens {
		t.Fatalf("balanced defaults wrong: %+v", balanced)
	}
	disabled := map[string]bool{}
	for _, tool := range balanced.DisableTools {
		disabled[tool] = true
	}
	for _, want := range []string{"question", "execute", "experimental_image_generate", "generate_image", "generate_video"} {
		if !disabled[want] {
			t.Fatalf("balanced should disable %s: %+v", want, balanced.DisableTools)
		}
	}
	if balanced.InputCompaction != "balanced" {
		t.Fatalf("balanced input compaction: %q", balanced.InputCompaction)
	}
	if balanced.CodeMode != "" {
		t.Fatalf("codemode must stay mode-dependent, got %q", balanced.CodeMode)
	}
	agg := &Economy{Mode: "aggressive"}
	agg.Defaults()
	if agg.ToolOutput.MaxLines != 100 || agg.Compaction.KeepTokens != 4000 ||
		*agg.MaxOutputTokens != DefaultMaxOutputTokens {
		t.Fatalf("aggressive defaults wrong: %+v", agg)
	}
	relaxed := &Economy{Mode: "relaxed"}
	relaxed.Defaults()
	if relaxed.Compaction.KeepTokens != 16000 || relaxed.Compaction.Buffer != 32000 {
		t.Fatalf("relaxed defaults wrong: %+v", relaxed)
	}
	generous := &Economy{Mode: "generous"}
	generous.Defaults()
	if generous.Compaction.KeepTokens != 32000 || generous.Compaction.Buffer != 64000 {
		t.Fatalf("generous defaults wrong: %+v", generous)
	}
	off := &Economy{Mode: "off"}
	off.Defaults()
	if off.On() || off.OutputCap() != DefaultMaxOutputTokens || off.ToolOutput != nil {
		t.Fatalf("off should keep the hard output default: %+v", off)
	}
	if off.InputCompaction != "off" {
		t.Fatalf("off input compaction: %q", off.InputCompaction)
	}
	custom := 0
	zero := &Economy{Mode: "balanced", MaxOutputTokens: &custom}
	zero.Defaults()
	if zero.OutputCap() != 0 {
		t.Fatal("explicit zero cap should be preserved")
	}
}

func TestEconomyValidate(t *testing.T) {
	c := &Config{Model: "x", Economy: Economy{Mode: "invalid"}}
	if err := c.Validate(); err == nil {
		t.Fatal("invalid economy mode must fail validation")
	}
	c.Economy.Mode = "off"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"balanced", "aggressive", "relaxed", "generous"} {
		c.Economy.Mode = mode
		if err := c.Validate(); err != nil {
			t.Fatalf("mode %s should validate: %v", mode, err)
		}
	}
	c.Economy.InputCompaction = "invalid"
	if err := c.Validate(); err == nil {
		t.Fatal("invalid input_compaction must fail validation")
	}
	for _, mode := range []string{"off", "lossless", "balanced", "aggressive"} {
		c.Economy.InputCompaction = mode
		if err := c.Validate(); err != nil {
			t.Fatalf("input_compaction %s should validate: %v", mode, err)
		}
	}
	c.Economy.CodeMode = "invalid"
	if err := c.Validate(); err == nil {
		t.Fatal("invalid codemode must fail validation")
	}
	for _, mode := range []string{"", "off", "full", "repl"} {
		c.Economy.CodeMode = mode
		if err := c.Validate(); err != nil {
			t.Fatalf("codemode %q should validate: %v", mode, err)
		}
	}
}

func TestParseTokens(t *testing.T) {
	cases := map[string]Tokens{
		"64000": 64000,
		"64K":   64000,
		"64k":   64000,
		"2M":    2000000,
		"2048":  2048,
		"0":     0,
	}
	for input, want := range cases {
		got, err := ParseTokens(input)
		if err != nil || got != want {
			t.Fatalf("ParseTokens(%q) = %d, %v; want %d", input, got, err, want)
		}
	}
	for _, invalid := range []string{"-1", "abc", "1G"} {
		if _, err := ParseTokens(invalid); err == nil {
			t.Fatalf("ParseTokens(%q) should fail", invalid)
		}
	}
}

func TestMCPValidate(t *testing.T) {
	enabled := true
	c := &Config{Model: "x", MCP: &MCP{Servers: map[string]MCPServer{
		"local":    {Command: []string{"npx", "server"}},
		"remote":   {URL: "https://mcp.example"},
		"explicit": {Transport: "local", Command: []string{"cmd"}},
		"off":      {URL: "https://mcp.example", Enabled: &enabled},
	}}}
	c.Defaults()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.MCP.Servers["bad"] = MCPServer{URL: "https://x", Command: []string{"cmd"}}
	if err := c.Validate(); err == nil {
		t.Fatal("ambiguous mcp server must fail")
	}
	delete(c.MCP.Servers, "bad")
	c.MCP.Servers["bad"] = MCPServer{Transport: "local"}
	if err := c.Validate(); err == nil {
		t.Fatal("local without command must fail")
	}
	delete(c.MCP.Servers, "bad")
	c.MCP.Servers["bad"] = MCPServer{Transport: "remote"}
	if err := c.Validate(); err == nil {
		t.Fatal("remote without url must fail")
	}
	delete(c.MCP.Servers, "bad")
	c.MCP.Servers["bad"] = MCPServer{Transport: "carrier-pigeon"}
	if err := c.Validate(); err == nil {
		t.Fatal("invalid transport must fail")
	}
}
