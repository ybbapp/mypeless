package agentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
)

func (runner *Runner) PricingStatus(ctx context.Context, source string) (pricing.CatalogStatus, error) {
	return runner.catalog.EnsureLoaded(ctx, source)
}

func (runner *Runner) RefreshPricing(ctx context.Context, source string) (pricing.CatalogStatus, error) {
	return runner.catalog.Refresh(ctx, source)
}

type object = map[string]any

func child(parent object, key string) object { value, _ := parent[key].(object); return value }

func text(parent object, keys ...string) string {
	for _, key := range keys {
		if value, ok := parent[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func number(parent object, keys ...string) int64 {
	for _, key := range keys {
		if value, ok := parent[key].(float64); ok {
			return max(0, int64(value))
		}
	}
	return 0
}

func toolLabel(block object) string {
	name := text(block, "name", "tool", "tool_name", "type")
	for _, input := range []object{child(block, "input"), child(block, "arguments"), child(block, "action"), block} {
		if arg := text(input, "file_path", "path", "command", "pattern", "query", "url"); arg != "" {
			if strings.EqualFold(name, "bash") {
				name += ":"
			}
			return strings.TrimSpace(name + " " + arg)
		}
	}
	return name
}

func eventLogs(event object) []LogEntry {
	var logs []LogEntry
	add := func(kind LogKind, value string) {
		if strings.TrimSpace(value) != "" {
			logs = append(logs, LogEntry{Kind: kind, Text: value})
		}
	}
	blockLog := func(block object) {
		switch text(block, "type") {
		case "command_execution":
			add(LogKindCommand, text(block, "command"))
			if event["type"] == "item.completed" {
				if result := strings.TrimSpace(text(block, "aggregated_output")); result != "" && result != text(block, "command") && len(result) <= 500 {
					add(LogKindOutput, result)
				}
				if code, ok := block["exit_code"].(float64); ok && code != 0 {
					add(LogKindError, fmt.Sprintf("exit %g", code))
				}
			}
		case "file_change":
			changes, _ := block["changes"].([]any)
			for _, raw := range changes {
				change, _ := raw.(object)
				add(LogKindTool, strings.TrimSpace(text(change, "kind")+" "+text(change, "path")))
			}
		case "thinking", "thinking_delta", "reasoning":
			add(LogKindThinking, text(block, "thinking", "text"))
		case "mcp_tool_call", "web_search", "tool_use":
			add(LogKindTool, toolLabel(block))
		case "tool_result":
			if block["is_error"] == true {
				add(LogKindError, text(block, "content", "message", "error"))
				parts, _ := block["content"].([]any)
				for _, part := range parts {
					item, _ := part.(object)
					add(LogKindError, text(item, "text"))
				}
			}
		default:
			add(LogKindOutput, text(block, "text", "content", "name", "tool"))
		}
	}
	switch text(event, "event") {
	case "init":
		initObj := child(event, "init")
		label := "Initialized"
		if cwd := text(initObj, "cwd"); cwd != "" {
			label += " · " + cwd
		}
		add(LogKindSystem, label)
		return logs
	case "step_update":
		step := child(event, "step_update")
		state := strings.ToUpper(text(step, "state"))
		switch text(step, "step_type") {
		case "tool":
			info := child(step, "tool_info")
			params := child(info, "parameters")
			name := text(step, "tool_name")
			if name == "" {
				name = text(info, "name")
			}
			if state == "ACTIVE" || (state == "DONE" && text(info, "output") == "") {
				if name == "run_command" {
					if cmdLine := text(params, "CommandLine", "command"); cmdLine != "" {
						add(LogKindCommand, cmdLine)
						return logs
					}
				}
				target := text(params, "Path", "TargetFile", "AbsolutePath", "DirectoryPath", "SearchPath", "Query", "CommandLine", "file_path", "path", "command", "pattern", "query", "url")
				add(LogKindTool, strings.TrimSpace(name+" "+target))
			} else if state == "DONE" {
				out := strings.TrimSpace(text(info, "output"))
				if strings.Contains(out, "Command exited with code ") && !strings.Contains(out, "Command exited with code 0") {
					first, _, _ := strings.Cut(out, "\n")
					add(LogKindError, first)
				}
			}
		case "thinking", "thought", "agent_response":
			kind := LogKindThinking
			if text(step, "step_type") == "agent_response" {
				kind = LogKindOutput
			}
			if delta := text(step, "text_delta"); delta != "" {
				// Whitespace-only chunks can separate words or paragraphs.
				logs = append(logs, LogEntry{Kind: kind, Text: delta, streamStep: number(step, "step_index") + 1})
			} else {
				add(kind, text(step, "text", "thinking"))
			}
		}
		return logs
	case "result":
		res := child(event, "result")
		status := text(res, "status")
		if status != "" && !strings.EqualFold(status, "SUCCESS") {
			msg := text(res, "error", "message", "response")
			if msg == "" {
				msg = status
			}
			add(LogKindError, msg)
		} else {
			label := "Completed"
			if dur, ok := res["duration_seconds"].(float64); ok && dur > 0 {
				label = fmt.Sprintf("Completed · %.1fs", dur)
			}
			add(LogKindSystem, label)
		}
		return logs
	}
	switch text(event, "type") {
	case "thread.started":
		add(LogKindSystem, "Session started")
	case "turn.started":
		add(LogKindSystem, "Turn started")
	case "turn.failed", "error":
		message := text(child(event, "error"), "message")
		if message == "" {
			message = text(event, "message", "error", "type")
		}
		add(LogKindError, message)
	case "system":
		label := text(event, "message", "subtype")
		if label == "init" || label == "" {
			label = "Initialized"
		}
		if model := text(event, "model"); model != "" {
			label += " · model " + model
		}
		add(LogKindSystem, label)
	case "result":
		kind := LogKindSystem
		if event["is_error"] == true {
			kind = LogKindError
		}
		label := text(event, "result", "message", "subtype")
		if label == "" {
			label = "Result received"
		}
		add(kind, label)
	case "stream_event":
		return eventLogs(child(event, "event"))
	case "tool_result", "thinking", "tool_use", "text":
		blockLog(event)
	default:
		for _, key := range []string{"item", "content_block", "delta", "tool_call"} {
			if part := child(event, key); part != nil {
				blockLog(part)
			}
		}
		message := child(event, "message")
		if message == nil {
			message = event
		}
		blocks, _ := message["content"].([]any)
		for _, raw := range blocks {
			block, _ := raw.(object)
			if event["type"] != "user" || block["type"] == "tool_result" {
				blockLog(block)
			}
		}
		if event["type"] == "user" && event["is_error"] == true && len(logs) == 0 {
			add(LogKindError, text(message, "content", "message", "error"))
		}
		if len(logs) == 0 && event["type"] != "user" {
			add(LogKindOutput, text(message, "result", "text", "message", "content", "tool_name", "status"))
		}
	}
	return logs
}

func tokens(provider, model string, data object) pricing.TokenUsage {
	read := number(data, "prompt_cache_hit_tokens", "cached_input_tokens", "cache_read_input_tokens", "cacheReadInputTokens", "cache_read_tokens", "cachedContentTokenCount", "cached")
	for _, key := range []string{"prompt_tokens_details", "input_tokens_details"} {
		read = max(read, number(child(data, key), "cached_tokens"))
	}
	separateCache := provider == "anthropic" || data["cacheCreationInputTokens"] != nil || data["cache_read_input_tokens"] != nil || data["cacheReadInputTokens"] != nil || data["cache_creation_input_tokens"] != nil
	includes := data["prompt_tokens"] != nil || !separateCache
	output := number(data, "output_tokens", "completion_tokens", "outputTokens", "output")
	if data["candidatesTokenCount"] != nil || data["thoughtsTokenCount"] != nil {
		output = number(data, "candidatesTokenCount") + number(data, "thoughtsTokenCount")
	}
	return pricing.TokenUsage{
		Provider: provider, Model: model, InputIncludesCache: includes,
		InputTokens:      number(data, "input_tokens", "prompt_tokens", "inputTokens", "promptTokenCount", "input"),
		CacheReadTokens:  read,
		CacheWriteTokens: number(data, "cache_creation_input_tokens", "cacheCreationInputTokens", "cache_write_input_tokens", "cache_write_tokens"),
		OutputTokens:     output,
	}
}

func hasTokens(usage pricing.TokenUsage) bool {
	return usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.CacheReadTokens > 0 || usage.CacheWriteTokens > 0
}

func addUsage(total *pricing.TokenUsage, delta pricing.TokenUsage) {
	// Mixed API formats may count cache hits inside or outside the prompt.
	if hasTokens(*total) && total.InputIncludesCache != delta.InputIncludesCache {
		if total.InputIncludesCache {
			total.InputTokens = max(0, total.InputTokens-total.CacheReadTokens)
		}
		if delta.InputIncludesCache {
			delta.InputTokens = max(0, delta.InputTokens-delta.CacheReadTokens)
		}
		delta.InputIncludesCache = false
	}
	total.InputTokens += delta.InputTokens
	total.CacheReadTokens += delta.CacheReadTokens
	total.CacheWriteTokens += delta.CacheWriteTokens
	total.OutputTokens += delta.OutputTokens
	total.InputIncludesCache = delta.InputIncludesCache
	total.Provider = delta.Provider
}

type usageEvent struct {
	logs     []LogEntry
	model    string
	details  []pricing.TokenUsage
	reported float64
	summary  bool
}

func parseEvent(provider, line string) usageEvent {
	raw := strings.TrimSpace(line)
	if !strings.HasPrefix(raw, "{") {
		if strings.HasPrefix(raw, "[") && json.Valid([]byte(raw)) {
			return usageEvent{}
		}
		return usageEvent{logs: []LogEntry{{Kind: LogKindOutput, Text: line}}}
	}
	var event object
	if json.Unmarshal([]byte(raw), &event) != nil {
		return usageEvent{logs: []LogEntry{{Kind: LogKindOutput, Text: line}}}
	}
	parsed := usageEvent{logs: eventLogs(event), summary: event["type"] == "result" || event["event"] == "result"}
	parsed.reported, _ = event["total_cost_usd"].(float64)
	for _, part := range []object{event, child(event, "session"), child(event, "message"), child(event, "payload"), child(event, "usage"), child(event, "result"), child(event, "step_update"), child(event, "init")} {
		if parsed.model = text(part, "model", "model_id", "modelVersion"); parsed.model != "" {
			break
		}
	}
	if parsed.model == "" && event["type"] == "model" {
		parsed.model = text(event, "id", "name")
	}
	// Gemini CLI reports a per-model summary in JSON mode.
	models := child(child(event, "stats"), "models")
	for _, name := range slices.Sorted(maps.Keys(models)) {
		counts := child(child(models, name), "tokens")
		detail := pricing.TokenUsage{Model: name, Provider: "google", InputIncludesCache: true, InputTokens: number(counts, "prompt"), CacheReadTokens: number(counts, "cached"), OutputTokens: number(counts, "candidates") + number(counts, "thoughts")}
		if hasTokens(detail) {
			parsed.details = append(parsed.details, detail)
		}
	}
	if len(parsed.details) > 0 {
		parsed.summary = true
		return parsed
	}
	models = child(event, "modelUsage")
	for _, name := range slices.Sorted(maps.Keys(models)) {
		detail := tokens("anthropic", name, child(models, name))
		if hasTokens(detail) {
			parsed.details = append(parsed.details, detail)
		} else if len(models) == 1 {
			parsed.model = name
		}
	}
	if len(parsed.details) > 0 {
		return parsed
	}
	data := child(event, "usage")
	if data == nil {
		data = child(event, "usageMetadata")
	}
	if data == nil {
		data = child(event, "stats")
	}
	if data == nil {
		data = child(child(event, "message"), "usage")
	}
	if data == nil {
		data = child(child(event, "result"), "usage")
	}
	if data == nil {
		data = child(child(event, "step_update"), "usage")
	}
	switch provider {
	case "codex":
		provider = "openai"
	case "claude":
		provider = "anthropic"
	case "agy", "gemini":
		provider = "google"
	}
	if hint := text(event, "provider"); hint != "" {
		provider = hint
	}
	delta := tokens(provider, parsed.model, data)
	if hasTokens(delta) {
		parsed.details = []pricing.TokenUsage{delta}
	}
	return parsed
}

func parseOutputLine(provider, line string) (string, *pricing.TokenUsage, float64) {
	event := parseEvent(provider, line)
	var display string
	if len(event.logs) > 0 {
		display = event.logs[0].Text
	}
	if len(event.details) == 0 && event.model == "" {
		return display, nil, event.reported
	}
	total := pricing.TokenUsage{Model: event.model}
	var names []string
	for _, detail := range event.details {
		addUsage(&total, detail)
		names = append(names, detail.Model)
	}
	if len(names) > 0 {
		total.Model = strings.Join(names, ", ")
	}
	return display, &total, event.reported
}

type usageTracker struct {
	local           bool
	provider, model string
	reported        float64
	byModel         map[string]pricing.TokenUsage
}

func localTarget(provider, extra string) bool {
	if provider == "omlx" || provider == "ollama" {
		return true
	}
	args := SplitArgs(extra)
	for index, arg := range args {
		key, value, inline := strings.Cut(arg, "=")
		if key == "--oss" && (!inline || value == "true") {
			return true
		}
		if !inline && index+1 < len(args) {
			value = args[index+1]
		}
		if key == "--provider" && (value == "ollama" || value == "omlx") {
			return true
		}
		if key == "-m" || key == "--model" {
			if strings.HasPrefix(value, "ollama/") || strings.HasPrefix(value, "omlx/") {
				return true
			}
		}
	}
	return false
}

func newUsageTracker(provider, extra string) *usageTracker {
	tracker := &usageTracker{provider: provider, byModel: make(map[string]pricing.TokenUsage)}
	tracker.local = localTarget(provider, extra)
	args := SplitArgs(extra)
	for index, arg := range args {
		key, value, inline := strings.Cut(arg, "=")
		if key == "-m" || key == "--model" {
			if inline {
				tracker.model = value
			} else if index+1 < len(args) {
				tracker.model = args[index+1]
			}
		}
	}
	return tracker
}

func (tracker *usageTracker) consume(line string) []LogEntry {
	event := parseEvent(tracker.provider, line)
	if event.model != "" {
		tracker.model = event.model
	}
	if event.reported > 0 {
		tracker.reported = event.reported
	}
	if event.summary && len(event.details) > 0 {
		clear(tracker.byModel)
	}
	for _, detail := range event.details {
		if detail.Model == "" {
			detail.Model = tracker.model
		}
		total := tracker.byModel[detail.Model]
		total.Model = detail.Model
		addUsage(&total, detail)
		tracker.byModel[detail.Model] = total
	}
	return event.logs
}

func (tracker *usageTracker) estimate(ctx context.Context, catalog *pricing.Catalog, source string) (*pricing.TokenUsage, *pricing.CostEstimate) {
	var usage *pricing.TokenUsage
	if len(tracker.byModel) > 0 {
		var status pricing.CatalogStatus
		if !tracker.local {
			status, _ = catalog.EnsureLoaded(ctx, source)
		}
		names := slices.Sorted(maps.Keys(tracker.byModel))
		usage = &pricing.TokenUsage{Model: strings.Join(names, ", ")}
		total := pricing.CostEstimate{PricingMatched: true, LocalFree: true, PriceSource: status.SourceURL}
		var matches []string
		for _, name := range names {
			detail := tracker.byModel[name]
			addUsage(usage, detail)
			price, id, ok := status.Lookup(detail.Provider, name)
			if tracker.local {
				price, id, ok = pricing.ModelPrice{LocalFree: true}, name, true
			}
			if !ok {
				total.PricingMatched = false
				continue
			}
			matches = append(matches, id)
			cost := pricing.Estimate(detail, price)
			total.LocalFree = total.LocalFree && cost.LocalFree
			total.InputUSD += cost.InputUSD
			total.OutputUSD += cost.OutputUSD
			total.CacheReadUSD += cost.CacheReadUSD
			total.CacheWriteUSD += cost.CacheWriteUSD
			total.TotalUSD += cost.TotalUSD
			total.CacheSavingsUSD += cost.CacheSavingsUSD
		}
		if total.PricingMatched || (total.TotalUSD > 0 && tracker.reported == 0) {
			total.Partial = !total.PricingMatched
			total.MatchedModel = strings.Join(matches, ", ")
			return usage, &total
		}
	}
	if tracker.local && tracker.reported > 0 {
		return usage, &pricing.CostEstimate{LocalFree: true, PricingMatched: true}
	}
	if tracker.reported > 0 {
		return usage, &pricing.CostEstimate{PricingMatched: true, TotalUSD: tracker.reported, PriceSource: "cli_reported"}
	}
	return usage, nil
}

// UsageEvent maps a completed Agent run to one ledger entry.
func (state RunState) UsageEvent() domain.UsageEvent {
	record := state.Record()
	event := domain.UsageEvent{CreatedAt: state.FinishedAt, Feature: domain.UsageFeatureMaintenance, Trigger: state.Trigger, Provider: state.AgentProvider, DurationMS: record.DurationMS, TokensPerSec: record.TokensPerSec}
	var usage pricing.TokenUsage
	var cost pricing.CostEstimate
	if state.Usage != nil {
		usage = *state.Usage
		event.Model = usage.Model
	}
	if state.Cost != nil {
		cost = *state.Cost
	}
	pricing.ApplyUsage(&event, usage, cost)
	return event
}
