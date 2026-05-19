package workflow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// RunContext is the short-lived memory for one workflow execution.
// It lets later steps use facts observed in earlier steps without relying on
// the model to guess or reconstruct them from noisy Maven logs.
type RunContext struct {
	ProjectPath      string            `json:"projectPath,omitempty"`
	TargetClass      string            `json:"targetClass,omitempty"`
	TargetMethod     string            `json:"targetMethod,omitempty"`
	TestClass        string            `json:"testClass,omitempty"`
	TestMethod       string            `json:"testMethod,omitempty"`
	Module           string            `json:"module,omitempty"`
	InterfaceResults []string          `json:"interfaceResults,omitempty"`
	DBVerifyResults  []string          `json:"dbVerifyResults,omitempty"`
	QueryHints       []RunContextHint  `json:"queryHints,omitempty"`
	TestCode         string            `json:"testCode,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

type RunContextHint struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Source   string `json:"source"`
	Priority int    `json:"priority"`
}

type RunContextSource struct {
	TestCode string
}

func BuildRunContext(result *Result) *RunContext {
	return BuildRunContextWithSource(result, RunContextSource{})
}

func BuildRunContextWithSource(result *Result, source RunContextSource) *RunContext {
	if result == nil {
		return nil
	}
	runCtx := &RunContext{
		InterfaceResults: append([]string{}, result.InterfaceResults...),
		DBVerifyResults:  append([]string{}, result.DBVerifyResults...),
		Metadata:         map[string]string{},
	}
	if result.Target != nil {
		runCtx.ProjectPath = result.Target["projectPath"]
		runCtx.TargetClass = result.Target["targetClass"]
		runCtx.TargetMethod = result.Target["targetMethod"]
		runCtx.Module = result.Target["module"]
	}
	if result.Test != nil {
		runCtx.ProjectPath = firstNonEmpty(runCtx.ProjectPath, result.Test.ProjectPath)
		runCtx.TestClass = result.Test.TestClass
		runCtx.TestMethod = result.Test.TestMethod
		runCtx.Module = firstNonEmpty(runCtx.Module, result.Test.Module)
		if result.Test.ReusedExisting {
			runCtx.Metadata["testSource"] = "existing"
		} else if result.Test.GeneratedNewTest {
			runCtx.Metadata["testSource"] = "generated"
		}
	}
	runCtx.TestCode = compactJavaTestCodeForContext(source.TestCode)
	runCtx.QueryHints = extractRunContextHints(result.InterfaceResults, source.TestCode)
	if len(runCtx.Metadata) == 0 {
		runCtx.Metadata = nil
	}
	if runCtx.isEmpty() {
		return nil
	}
	return runCtx
}

func (c *RunContext) PromptText() string {
	if c == nil {
		return "暂无本次 workflow 上下文。"
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "暂无本次 workflow 上下文。"
	}
	return string(data)
}

func (c *RunContext) isEmpty() bool {
	return c.ProjectPath == "" &&
		c.TargetClass == "" &&
		c.TargetMethod == "" &&
		c.TestClass == "" &&
		c.TestMethod == "" &&
		c.Module == "" &&
		len(c.InterfaceResults) == 0 &&
		len(c.DBVerifyResults) == 0 &&
		len(c.QueryHints) == 0 &&
		c.TestCode == ""
}

func extractRunContextHints(interfaceResults []string, testCode string) []RunContextHint {
	seen := map[string]bool{}
	var hints []RunContextHint
	add := func(name, value, source string) {
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if name == "" || value == "" || len(value) > 240 {
			return
		}
		if !isUsefulQueryHintName(name) {
			return
		}
		key := strings.ToLower(name) + "=" + value
		if seen[key] {
			return
		}
		seen[key] = true
		hints = append(hints, RunContextHint{
			Name:     name,
			Value:    value,
			Source:   source,
			Priority: queryHintPriority(name),
		})
	}

	for i, item := range interfaceResults {
		source := fmt.Sprintf("interfaceResults[%d]", i)
		var decoded interface{}
		if err := json.Unmarshal([]byte(strings.TrimSpace(item)), &decoded); err == nil {
			collectHintsFromJSON(decoded, "", source, add)
			continue
		}
		collectHintsFromText(item, source, add)
	}
	collectHintsFromJavaSetters(testCode, "testCode", add)

	sort.SliceStable(hints, func(i, j int) bool {
		if hints[i].Priority == hints[j].Priority {
			return hints[i].Name < hints[j].Name
		}
		return hints[i].Priority > hints[j].Priority
	})
	if len(hints) > 20 {
		return hints[:20]
	}
	return hints
}

func compactJavaTestCodeForContext(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	lines := strings.Split(code, "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, ".set") ||
			strings.Contains(trimmed, "RpcContext.getContext().setAttachment") ||
			strings.Contains(trimmed, "TEST_HARNESS_AGENT_INTERFACE_RESULT") {
			kept = append(kept, trimmed)
		}
	}
	text := strings.Join(kept, "\n")
	if len(text) > 4000 {
		return text[:4000] + fmt.Sprintf("\n...[已截断，原始长度=%d]...", len(text))
	}
	return text
}

func collectHintsFromJSON(value interface{}, path string, source string, add func(name, value, source string)) {
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, child := range typed {
			nextPath := key
			if path != "" {
				nextPath = path + "." + key
			}
			collectHintsFromJSON(child, nextPath, source, add)
		}
	case []interface{}:
		for _, child := range typed {
			collectHintsFromJSON(child, path, source, add)
		}
	case string:
		add(lastPathSegment(path), typed, source)
	case float64:
		add(lastPathSegment(path), formatJSONNumber(typed), source)
	case bool:
		add(lastPathSegment(path), fmt.Sprintf("%t", typed), source)
	}
}

func formatJSONNumber(value float64) string {
	if value == float64(int64(value)) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func collectHintsFromText(text string, source string, add func(name, value, source string)) {
	re := regexp.MustCompile(`(?i)\b([A-Za-z][A-Za-z0-9_]*(?:id|code|name|flowCode|externalCode|rightsName|groupType|groupName))\b\s*[=:]\s*["']?([^"',\s}]+)`)
	for _, match := range re.FindAllStringSubmatch(text, -1) {
		if len(match) >= 3 {
			add(match[1], match[2], source)
		}
	}
}

func collectHintsFromJavaSetters(code string, source string, add func(name, value, source string)) {
	code = strings.TrimSpace(code)
	if code == "" {
		return
	}

	setterRe := regexp.MustCompile(`\.\s*set([A-Z][A-Za-z0-9_]*)\s*\(\s*"([^"]+)"\s*\)`)
	for _, match := range setterRe.FindAllStringSubmatch(code, -1) {
		if len(match) >= 3 {
			add(lowerFirst(match[1]), match[2], source)
		}
	}

	attachmentRe := regexp.MustCompile(`setAttachment\s*\(\s*"([^"]+)"\s*,\s*"([^"]+)"\s*\)`)
	for _, match := range attachmentRe.FindAllStringSubmatch(code, -1) {
		if len(match) >= 3 {
			add(match[1], match[2], source)
		}
	}
}

func isUsefulQueryHintName(name string) bool {
	lower := strings.ToLower(name)
	usefulParts := []string{
		"id",
		"code",
		"externalcode",
		"flowcode",
		"rightscode",
		"rightsname",
		"groupname",
		"grouptype",
		"name",
	}
	for _, part := range usefulParts {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return false
}

func queryHintPriority(name string) int {
	lower := strings.ToLower(name)
	switch {
	case lower == "id" || strings.HasSuffix(lower, ".id"):
		return 100
	case strings.Contains(lower, "externalcode"):
		return 90
	case strings.Contains(lower, "flowcode"):
		return 85
	case strings.Contains(lower, "rightscode"):
		return 80
	case strings.Contains(lower, "code"):
		return 75
	case strings.Contains(lower, "rightsname"):
		return 60
	case strings.Contains(lower, "groupname") || strings.Contains(lower, "grouptype"):
		return 50
	case strings.Contains(lower, "name"):
		return 40
	default:
		return 10
	}
}

func lastPathSegment(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	parts := strings.Split(path, ".")
	return parts[len(parts)-1]
}

func lowerFirst(value string) string {
	if value == "" {
		return ""
	}
	return strings.ToLower(value[:1]) + value[1:]
}
