package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"go-tiny-claw/internal/provider"
	"go-tiny-claw/internal/schema"
	"go-tiny-claw/internal/tools"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type CodeImplementationWorkflow struct {
	provider     provider.LLMProvider
	registry     tools.Registry
	systemPrompt string
	maxTurns     int
}

func NewCodeImplementationWorkflow(p provider.LLMProvider, registry tools.Registry, systemPrompt string, maxTurns int) *CodeImplementationWorkflow {
	if maxTurns <= 0 {
		maxTurns = 10
	}
	return &CodeImplementationWorkflow{
		provider:     p,
		registry:     registry,
		systemPrompt: strings.TrimSpace(systemPrompt),
		maxTurns:     maxTurns,
	}
}

func (w *CodeImplementationWorkflow) Name() string {
	return "code_implementation_workflow"
}

func (w *CodeImplementationWorkflow) Match(prompt string) bool {
	return IsCodeImplementationIntent(prompt)
}

func (w *CodeImplementationWorkflow) Run(ctx context.Context, prompt string) (*Result, error) {
	result := NewResult(w.Name(), "code_implementation")
	projectPath := extractProjectPathForImplementation(prompt)
	if projectPath != "" {
		result.Target = map[string]string{"projectPath": projectPath}
	}

	fmt.Printf("[Workflow:%s] 启动代码实现流程\n", w.Name())
	result.AddStep("implementation_start", StatusSuccess, "开始根据需求实现代码")

	messages := []schema.Message{
		{
			Role:    schema.RoleSystem,
			Content: w.implementationSystemPrompt(),
		},
		{
			Role: schema.RoleUser,
			Content: fmt.Sprintf(`用户需求：
%s

项目路径：
%s

请按要求完成代码实现。`, prompt, emptyAsWorkflow(projectPath, "未明确，请先从用户输入中识别或通过工具确认")),
		},
	}

	availableTools := filterToolDefinitions(
		w.registry.GetAvailableTools(),
		"read_file",
		"collect_code_context",
		"edit_file",
		"write_file",
		"write_test_code",
		"bash",
	)

	var finalContent string
	var rawOutput []string
	changedFiles := map[string]bool{}
	for turn := 1; turn <= w.maxTurns; turn++ {
		resp, err := w.provider.Generate(ctx, messages, availableTools)
		if err != nil {
			result.Implementation = &ImplementationResult{
				Enabled:      true,
				Passed:       false,
				Summary:      "代码实现模型生成失败: " + err.Error(),
				ChangedFiles: sortedMapKeys(changedFiles),
				RawOutput:    strings.Join(rawOutput, "\n"),
			}
			result.AddStep("implementation_model", StatusError, err.Error())
			result.Finish(StatusError, "代码实现失败")
			return result, err
		}

		messages = append(messages, *resp)
		if strings.TrimSpace(resp.Content) != "" {
			finalContent = strings.TrimSpace(resp.Content)
			fmt.Printf("[Implementation] %s\n", finalContent)
			rawOutput = append(rawOutput, finalContent)
		}
		if len(resp.ToolCalls) == 0 {
			result.Implementation = &ImplementationResult{
				Enabled:        true,
				Passed:         true,
				Summary:        emptyAsWorkflow(finalContent, "代码实现阶段完成"),
				ChangedFiles:   sortedMapKeys(changedFiles),
				NextTestTarget: extractImplementationTestTarget(finalContent, prompt, projectPath),
				RawOutput:      strings.Join(rawOutput, "\n"),
			}
			result.AddStep("implementation_done", StatusSuccess, result.Implementation.Summary)
			result.Finish(StatusSuccess, "代码实现完成")
			return result, nil
		}

		for i, call := range resp.ToolCalls {
			rememberChangedFile(changedFiles, call)
			toolResult := w.registry.Execute(ctx, call)
			if toolResult.IsError {
				fmt.Printf("[Implementation] 工具 %s 失败: %s\n", call.Name, toolResult.Output)
			} else {
				fmt.Printf("[Implementation] 工具 %s 成功，返回 %d 字节\n", call.Name, len(toolResult.Output))
			}
			rawOutput = append(rawOutput, fmt.Sprintf("[tool:%s] %s", call.Name, truncateWorkflowText(toolResult.Output, 4000)))
			messages = append(messages, schema.Message{
				Role:       schema.RoleUser,
				Content:    truncateWorkflowText(toolResult.Output, 12000),
				ToolCallID: firstNonEmpty(call.ID, fmt.Sprintf("implementation_tool_%d_%d", turn, i)),
			})
		}
	}

	result.Implementation = &ImplementationResult{
		Enabled:      true,
		Passed:       false,
		Summary:      "代码实现阶段超过最大工具调用轮次",
		ChangedFiles: sortedMapKeys(changedFiles),
		RawOutput:    strings.Join(rawOutput, "\n"),
	}
	result.AddStep("implementation_done", StatusFailed, result.Implementation.Summary)
	result.Finish(StatusFailed, result.Implementation.Summary)
	return result, nil
}

func (w *CodeImplementationWorkflow) implementationSystemPrompt() string {
	base := `你是 TestHarness Agent 的代码实现阶段。

目标：
- 根据用户需求直接修改项目代码。
- 优先读取相关文件和上下文，不要凭空改。
- 修改完成后进行轻量校验；Java 项目优先尝试 mvn -DskipTests compile 或针对模块 compile。
- 如果用户同时要求跑单测，不要在本阶段跑完整单测；后续 workflow 会负责单测和 DB Check。

工具要求：
- 必须通过工具读写文件，不要只输出建议。
- 修改已有文件优先使用 edit_file。
- 新建文件可以使用 write_file。
- Java 测试代码优先使用 write_test_code。
- 只修改和用户需求直接相关的文件。

输出要求：
- 完成后停止调用工具，并用 2-5 句话总结改了什么、改了哪些文件、是否做了基础校验。
- 如果用户要求“写代码+测试”或“先实现再测试”，最终总结必须额外包含下面三行，供后续测试 workflow 自动拼接目标：
  项目路径: <projectPath>
  目标类: <新增或修改接口的完整类名>
  目标方法: <新增或修改的方法名>`
	if w.systemPrompt == "" {
		return base
	}
	return base + "\n\nProject-specific rules from config:\n" + w.systemPrompt
}

func IsCodeImplementationIntent(prompt string) bool {
	lower := strings.ToLower(prompt)
	keywords := []string{
		"新增功能", "增加功能", "实现功能", "实现一下", "帮我实现", "写代码",
		"改代码", "修改代码", "修改接口", "新增接口", "实现接口", "开发",
		"需求", "先实现", "业务逻辑", "补充逻辑", "完善逻辑",
		"add feature", "implement", "change code", "modify code",
	}
	for _, keyword := range keywords {
		if strings.Contains(lower, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

func extractProjectPathForImplementation(prompt string) string {
	if target := parseJavaTestTarget(prompt); target.ProjectPath != "" {
		return target.ProjectPath
	}
	re := regexp.MustCompile(`/Users/[^\s，,。；;]+`)
	match := re.FindString(prompt)
	if match == "" {
		return ""
	}
	return strings.TrimRight(filepath.Clean(match), ".")
}

func rememberChangedFile(changed map[string]bool, call schema.ToolCall) {
	if changed == nil {
		return
	}
	switch call.Name {
	case "edit_file", "write_file":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(call.Arguments, &args); err == nil && strings.TrimSpace(args.Path) != "" {
			changed[strings.TrimSpace(args.Path)] = true
		}
	case "write_test_code":
		var args struct {
			TestFile string `json:"testFile"`
		}
		if err := json.Unmarshal(call.Arguments, &args); err == nil && strings.TrimSpace(args.TestFile) != "" {
			changed[strings.TrimSpace(args.TestFile)] = true
		}
	}
}

func sortedMapKeys(values map[string]bool) []string {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		if strings.TrimSpace(key) != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func truncateWorkflowText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit] + fmt.Sprintf("...[已截断，原始长度=%d]", len(text))
}

func emptyAsWorkflow(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}

func extractImplementationTestTarget(finalContent string, originalPrompt string, fallbackProjectPath string) *ImplementationTestTarget {
	finalTarget := parseJavaTestTarget(finalContent)
	originalTarget := parseJavaTestTarget(originalPrompt)
	target := javaTestTarget{}
	target.ProjectPath = firstValidProjectRootPath(
		fallbackProjectPath,
		originalTarget.ProjectPath,
		firstAnchoredField(finalContent, []string{"强制项目路径", "最终项目路径", "项目路径", "projectPath"}, `(/[^\s，,。；;]+)`),
		finalTarget.ProjectPath,
	)
	target.TargetClass = firstNonEmpty(
		firstAnchoredField(finalContent, []string{"强制目标类", "最终目标类", "目标类", "接口类", "targetClass"}, `([A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*(?:#[A-Za-z_]\w*)?)`),
		finalTarget.TargetClass,
		originalTarget.TargetClass,
	)
	target.TargetMethod = firstNonEmpty(
		firstAnchoredField(finalContent, []string{"强制目标方法", "最终目标方法", "目标方法", "接口方法", "targetMethod"}, `([A-Za-z_]\w*)`),
		finalTarget.TargetMethod,
		originalTarget.TargetMethod,
	)
	target.Module = firstNonEmpty(
		firstAnchoredField(finalContent, []string{"模块", "module"}, `([A-Za-z0-9_.-]+)`),
		finalTarget.Module,
		originalTarget.Module,
	)
	if strings.Contains(target.TargetClass, "#") {
		parts := strings.SplitN(target.TargetClass, "#", 2)
		target.TargetClass = parts[0]
		if target.TargetMethod == "" {
			target.TargetMethod = parts[1]
		}
	}
	if target.ProjectPath == "" && target.TargetClass == "" && target.TargetMethod == "" && target.Module == "" {
		return nil
	}
	return &ImplementationTestTarget{
		ProjectPath:  target.ProjectPath,
		TargetClass:  target.TargetClass,
		TargetMethod: target.TargetMethod,
		Module:       target.Module,
	}
}

func firstValidProjectRootPath(paths ...string) string {
	for _, path := range paths {
		path = normalizeCandidateProjectRootPath(path)
		if path != "" {
			return path
		}
	}
	return ""
}

func normalizeCandidateProjectRootPath(path string) string {
	path = strings.TrimSpace(path)
	path = strings.Trim(path, "`\"'")
	if path == "" || !filepath.IsAbs(path) {
		return ""
	}
	if strings.Contains(path, "...") || strings.Contains(path, "/src/main/java/") || strings.Contains(path, "/src/test/java/") {
		return ""
	}
	if strings.HasSuffix(path, ".java") || strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".py") || strings.HasSuffix(path, ".xml") {
		return ""
	}
	return strings.TrimRight(filepath.Clean(path), ".")
}
