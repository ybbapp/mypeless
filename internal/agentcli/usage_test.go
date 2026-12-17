package agentcli

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
)

func TestStructuredEvents(t *testing.T) {
	for _, test := range []struct {
		line  string
		kind  LogKind
		value string
	}{
		{`{"type":"thread.started"}`, LogKindSystem, "Session started"},
		{`{"type":"turn.started"}`, LogKindSystem, "Turn started"},
		{`{"type":"item.started","item":{"type":"command_execution","command":"ls -la"}}`, LogKindCommand, "ls -la"},
		{`{"type":"item.updated","item":{"type":"file_change","changes":[{"kind":"update","path":"polish.md"}]}}`, LogKindTool, "update polish.md"},
		{`{"type":"item.completed","item":{"type":"reasoning","text":"plan"}}`, LogKindThinking, "plan"},
		{`{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`, LogKindOutput, "done"},
		{`{"type":"item.started","item":{"type":"mcp_tool_call","tool":"Read","arguments":{"path":"a.md"}}}`, LogKindTool, "Read a.md"},
		{`{"type":"item.started","item":{"type":"web_search","query":"abc"}}`, LogKindTool, "web_search abc"},
		{`{"type":"turn.failed","error":{"message":"failed"}}`, LogKindError, "failed"},
		{`{"type":"error","message":"offline"}`, LogKindError, "offline"},
	} {
		if logs := parseEvent("codex", test.line).logs; len(logs) != 1 || logs[0].Kind != test.kind || logs[0].Text != test.value {
			t.Fatal(test.line, logs)
		}
	}
	exit := parseEvent("codex", `{"type":"item.completed","item":{"type":"command_execution","command":"false","exit_code":1}}`)
	if len(exit.logs) != 2 || exit.logs[1].Kind != LogKindError || exit.logs[1].Text != "exit 1" {
		t.Fatal(exit)
	}
	for _, provider := range []string{"claude", "agy"} {
		tracker := newUsageTracker(provider, "")
		logs := tracker.consume(`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"checking"},{"type":"tool_use","name":"Read","input":{"file_path":"a.md"}},{"type":"tool_use","name":"Bash","input":{"command":"ls"}},{"type":"text","text":"ready"}]}}`)
		logs = append(logs, tracker.consume(`{"type":"content_block_start","content_block":{"type":"tool_use","name":"Edit","input":{"path":"a.md"}}}`)...)
		logs = append(logs, tracker.consume(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`)...)
		logs = append(logs, tracker.consume(`{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":"oops"}]}}`)...)
		logs = append(logs, tracker.consume(`{"type":"result","result":"done","total_cost_usd":0.25,"usage":{"input_tokens":12}}`)...)
		want := []LogEntry{{Kind: LogKindThinking, Text: "checking"}, {Kind: LogKindTool, Text: "Read a.md"}, {Kind: LogKindTool, Text: "Bash: ls"}, {Kind: LogKindOutput, Text: "ready"}, {Kind: LogKindTool, Text: "Edit a.md"}, {Kind: LogKindOutput, Text: "ok"}, {Kind: LogKindError, Text: "oops"}, {Kind: LogKindSystem, Text: "done"}}
		if !slices.Equal(logs, want) || tracker.reported != 0.25 || tracker.byModel[""].InputTokens != 12 {
			t.Fatal(logs, tracker)
		}
	}
	// Real Antigravity (agy) stream-json schema: event=init|step_update|result
	agyTracker := newUsageTracker("agy", "")
	var agyLogs []LogEntry
	for _, line := range []string{
		`{"event":"init","conversation_id":"c1","init":{"cwd":"/Users/evlic/.mypeless","permission_mode":"always-proceed"}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -la"}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","output":"Command exited with code 0.\n\nCommand output:\nok"}}}`,
		`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"view_file","tool_info":{"name":"view_file","parameters":{"AbsolutePath":"/Users/evlic/.mypeless/polish.md"}}}}`,
		`{"event":"step_update","step_update":{"step_index":4,"state":"ACTIVE","step_type":"agent_response","text_delta":"Updated polish.md"}}`,
		`{"event":"step_update","step_update":{"step_index":4,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":3530,"output_tokens":1137,"cache_read_tokens":9157}}}`,
		`{"event":"result","result":{"status":"SUCCESS","duration_seconds":17.29,"usage":{"input_tokens":14893,"output_tokens":1666,"cache_read_tokens":9157}}}`,
	} {
		agyLogs = append(agyLogs, agyTracker.consume(line)...)
	}
	wantAgy := []LogEntry{
		{Kind: LogKindSystem, Text: "Initialized · /Users/evlic/.mypeless"},
		{Kind: LogKindCommand, Text: "ls -la"},
		{Kind: LogKindTool, Text: "view_file /Users/evlic/.mypeless/polish.md"},
		{Kind: LogKindOutput, Text: "Updated polish.md", streamStep: 5},
		{Kind: LogKindSystem, Text: "Completed · 17.3s"},
	}
	if !slices.Equal(agyLogs, wantAgy) {
		t.Fatalf("agy logs mismatch:\ngot:  %#v\nwant: %#v", agyLogs, wantAgy)
	}
	gotAgyUsage := agyTracker.byModel[""]
	if gotAgyUsage.InputTokens != 14893 || gotAgyUsage.OutputTokens != 1666 || gotAgyUsage.CacheReadTokens != 9157 || !gotAgyUsage.InputIncludesCache {
		t.Fatalf("agy usage mismatch: %+v", gotAgyUsage)
	}
}

func TestOutputLine(t *testing.T) {
	for line, want := range map[string]string{
		" plain ": " plain ", `{"type":"ignored"}`: "", `{"item":{"type":"agent_message","text":"done"}}`: "done",
		`{"message":{"content":[{"type":"tool_use","name":"Edit"}]}}`: "Edit",
	} {
		display, usage, _ := parseOutputLine("claude", line)
		if display != want || usage != nil {
			t.Fatal(display, usage)
		}
	}
	_, delta, cost := parseOutputLine("claude", `{"type":"result","usage":{"input_tokens":15,"output_tokens":10,"cache_read_input_tokens":5,"cache_creation_input_tokens":3},"total_cost_usd":0.45}`)
	if delta == nil || delta.InputIncludesCache || delta.InputTokens != 15 || delta.CacheReadTokens != 5 || delta.CacheWriteTokens != 3 || delta.OutputTokens != 10 || cost != 0.45 {
		t.Fatal(delta, cost)
	}
}

func TestHeadlessFormatOverride(t *testing.T) {
	for provider, extra := range map[string]string{"codex": "--json", "claude": "--output-format=json", "agy": "--output-format text"} {
		args, _ := BuildHeadlessCommand(domain.AgentCLIConfig{Provider: provider, ExtraArgs: extra}, Detection{Active: &DetectedAgent{Provider: provider, Path: "agent"}}, "prompt")
		line := strings.Join(args, " ")
		if strings.Count(line, extra) != 1 || strings.Contains(line, "stream-json") || strings.Contains(line, "--verbose") {
			t.Fatal(line)
		}
	}
}

func TestRunnerPricing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		fmt.Fprint(writer, `{"alpha":{"cost":{"input":10,"output":20,"cache_read":1,"cache_write":12}},"bravo":{"cost":{"input":2,"output":4}}}`)
	}))
	defer server.Close()
	for _, test := range []struct {
		provider, extra, stream, model string
		input, read, write, output     int64
		includes                       bool
		usd                            float64
	}{
		{"codex", "-m alpha", `{"type":"item.completed","item":{"type":"agent_message","text":"done"}}
{"type":"turn.completed","usage":{"input_tokens":75,"cached_input_tokens":30,"output_tokens":5}}
{"type":"turn.completed","usage":{"input_tokens":25,"cached_input_tokens":10,"output_tokens":5}}`, "alpha", 100, 40, 0, 10, true, 0.00084},
		{"claude", "", `{"type":"assistant","message":{"model":"alpha","usage":{"input_tokens":30},"content":[{"text":"editing"}]}}
{"type":"result","result":"done","total_cost_usd":5,"usage":{"input_tokens":40,"output_tokens":12},"modelUsage":{"alpha":{"inputTokens":30,"cacheReadInputTokens":40,"cacheCreationInputTokens":5,"outputTokens":10},"bravo":{"inputTokens":10,"outputTokens":2}}}`, "alpha, bravo", 40, 40, 5, 12, false, 0.000628},
		{"agy", "--model=bravo", `{"message":"done","model":"alpha","usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":40},"completion_tokens":10}}`, "alpha", 100, 40, 0, 10, true, 0.00084},
		{"claude", "", `{"type":"result","result":"done","usage":{"input_tokens":50},"total_cost_usd":0.12}`, "", 50, 0, 0, 0, false, 0.12},
	} {
		t.Run(test.provider, func(t *testing.T) {
			runner, cfg, req := scriptRunner(t, "cat <<'END'\n"+test.stream+"\nEND\n")
			runner.catalog = pricing.NewCatalog(filepath.Join(req.WorkDir, "prices.json"), server.Client())
			cfg.PricingSourceURL = server.URL
			cfg.Provider, cfg.ExtraArgs = test.provider, test.extra
			done := make(chan RunState, 1)
			var observed []RunState
			runner.OnUsage = func(state RunState) { observed = append(observed, state) }
			if started, _ := runner.Start(t.Context(), cfg, req, "manual", func(state RunState) { done <- state }); !started {
				t.Fatal("not started")
			}
			final := nextState(t, done)
			records := runner.History()
			if final.Status != "succeeded" || final.LastLine != "done" || strings.Contains(strings.Join(final.LogLines, ""), "{") || len(records) != 1 {
				t.Fatal(final, records)
			}
			usage, cost := records[0].Usage, records[0].Cost
			if len(observed) != 1 || observed[0].Trigger != "manual" || observed[0].Usage == nil || observed[0].Cost == nil || records[0].TokensPerSec != domain.TokenRate(test.output, records[0].DurationMS) {
				t.Fatal(observed, records)
			}
			if usage == nil || usage.Model != test.model || usage.InputTokens != test.input || usage.CacheReadTokens != test.read || usage.CacheWriteTokens != test.write || usage.OutputTokens != test.output || usage.InputIncludesCache != test.includes || *usage != *final.Usage {
				t.Fatal(usage)
			}
			if cost == nil || math.Abs(cost.TotalUSD-test.usd) > 1e-12 || *cost != *final.Cost || (cost.PriceSource == "cli_reported") != (test.model == "") {
				t.Fatal(cost)
			}
		})
	}
}

func TestDocumentUsagePartialPricing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"alpha":{"cost":{"input":2,"output":10,"cache_read":1}}}`)
	}))
	defer server.Close()
	tracker := newUsageTracker("claude", "")
	tracker.consume(`{"type":"result","modelUsage":{"alpha":{"inputTokens":10,"cacheReadInputTokens":20,"outputTokens":3},"unknown":{"inputTokens":4}}}`)
	usage, cost := tracker.estimate(t.Context(), pricing.NewCatalog(filepath.Join(t.TempDir(), "prices"), server.Client()), server.URL)
	event := (RunState{Usage: usage, Cost: cost, AgentProvider: "claude"}).UsageEvent()
	if event.Feature != domain.UsageFeatureMaintenance || event.InputTokens != 34 || event.CacheReadTokens != 20 || event.OutputTokens != 3 || event.LocalFree || event.PricingMatched || event.MatchedPriceID != "alpha" || math.Abs(event.CostUSD-0.00007) > 1e-12 || !cost.Partial {
		t.Fatal(event, cost)
	}
}

func TestGeminiNoteTokens(t *testing.T) {
	tracker := newUsageTracker("gemini", "")
	tracker.consume(`{"modelVersion":"gemini-2.5-flash","usageMetadata":{"promptTokenCount":50,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":3}}`)
	first := tracker.byModel["gemini-2.5-flash"]
	tracker.consume(`{"stats":{"models":{"gemini-2.5-flash":{"tokens":{"prompt":50,"cached":20,"candidates":8,"thoughts":3}}}}}`)
	if got := tracker.byModel["gemini-2.5-flash"]; got != first || got.InputTokens != 50 || got.CacheReadTokens != 20 || got.OutputTokens != 11 || !got.InputIncludesCache {
		t.Fatal(got, first)
	}
}
