package engine

import (
	"fmt"
	"go-tiny-claw/internal/schema"
	"strings"
)

const (
	defaultToolOutputLimit = 12000
	codeContextLimit       = 30000
	testOutputLimit        = 18000
	bashOutputLimit        = 16000
	tailLineLimit          = 180
)

var importantOutputMarkers = []string{
	"BUILD SUCCESS",
	"BUILD FAILURE",
	"Tests run:",
	"Failures:",
	"Errors:",
	"COMPILATION ERROR",
	"There are test failures",
	"Caused by:",
	"Exception",
	"ERROR",
	"FAILURE",
	"TEST_HARNESS_AGENT_INTERFACE_RESULT=",
	"TEST_HARNESS_AGENT_DB_VERIFY_RESULT=",
	"GO_TINY_CLAW_INTERFACE_RESULT=",
}

func trimToolOutputForContext(toolName, output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return output
	}

	switch toolName {
	case "collect_code_context":
		return trimMiddle(output, codeContextLimit)
	case "java_maven_unit_test":
		return trimLogOutput(output, testOutputLimit)
	case "bash":
		return trimLogOutput(output, bashOutputLimit)
	default:
		return trimMiddle(output, defaultToolOutputLimit)
	}
}

func trimLogOutput(output string, limit int) string {
	if len(output) <= limit {
		return output
	}

	lines := strings.Split(output, "\n")
	important := collectImportantLines(lines)
	tail := lastLines(lines, tailLineLimit)

	combined := strings.TrimSpace(strings.Join(append(important, tail...), "\n"))
	if combined == "" {
		combined = lastChars(output, limit)
	}
	if len(combined) > limit {
		combined = lastChars(combined, limit)
	}

	return fmt.Sprintf("[ContextTrim] 工具输出过长，已裁剪。原始长度=%d，保留关键行和最后 %d 行。\n%s", len(output), tailLineLimit, combined)
}

func collectImportantLines(lines []string) []string {
	var result []string
	seen := map[string]bool{}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		for _, marker := range importantOutputMarkers {
			if strings.Contains(trimmed, marker) {
				result = append(result, line)
				seen[trimmed] = true
				break
			}
		}
	}
	return result
}

func lastLines(lines []string, limit int) []string {
	if len(lines) <= limit {
		return lines
	}
	return lines[len(lines)-limit:]
}

func trimMiddle(output string, limit int) string {
	if len(output) <= limit {
		return output
	}
	if limit <= 200 {
		return lastChars(output, limit)
	}

	headLen := limit / 3
	tailLen := limit - headLen - 120
	if tailLen < 0 {
		tailLen = limit / 2
	}

	return output[:headLen] +
		fmt.Sprintf("\n\n[ContextTrim] 内容过长，省略中间部分。原始长度=%d，限制=%d。\n\n", len(output), limit) +
		output[len(output)-tailLen:]
}

func lastChars(output string, limit int) string {
	if len(output) <= limit {
		return output
	}
	return output[len(output)-limit:]
}

func trimContextHistory(history []schema.Message, maxChars int) []schema.Message {
	if maxChars <= 0 || contextCharCount(history) <= maxChars || len(history) <= 4 {
		return pruneOrphanToolMessages(history)
	}

	system := history[0]
	firstUser := schema.Message{}
	for _, msg := range history[1:] {
		if msg.Role == schema.RoleUser && msg.ToolCallID == "" {
			firstUser = msg
			break
		}
	}

	kept := []schema.Message{system}
	if firstUser.Content != "" {
		firstUser.Content = trimMiddle(firstUser.Content, 8000)
		kept = append(kept, firstUser)
	}

	for i := len(history) - 1; i >= 1; i-- {
		candidate := append([]schema.Message{}, history[i:]...)
		next := append(append([]schema.Message{}, kept...), candidate...)
		if contextCharCount(next) <= maxChars {
			return pruneOrphanToolMessages(next)
		}
	}

	if len(history) > 0 {
		last := history[len(history)-1]
		last.Content = trimMiddle(last.Content, maxChars/2)
		kept = append(kept, last)
	}
	return pruneOrphanToolMessages(kept)
}

func pruneOrphanToolMessages(history []schema.Message) []schema.Message {
	if len(history) == 0 {
		return history
	}

	knownToolCallIDs := map[string]bool{}
	pruned := make([]schema.Message, 0, len(history))
	for _, msg := range history {
		if msg.ToolCallID != "" {
			if !knownToolCallIDs[msg.ToolCallID] {
				continue
			}
			pruned = append(pruned, msg)
			continue
		}

		pruned = append(pruned, msg)
		for _, call := range msg.ToolCalls {
			if call.ID != "" {
				knownToolCallIDs[call.ID] = true
			}
		}
	}
	return pruned
}

func contextCharCount(history []schema.Message) int {
	total := 0
	for _, msg := range history {
		total += len(msg.Content)
		for _, call := range msg.ToolCalls {
			total += len(call.Name) + len(call.Arguments)
		}
	}
	return total
}
