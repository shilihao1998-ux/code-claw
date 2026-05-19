package repair

import (
	"context"
	"fmt"
	"go-tiny-claw/internal/provider"
	"go-tiny-claw/internal/schema"
	"go-tiny-claw/internal/tools"
	"strings"
)

const maxRepairTurns = 6

type LLMRepairProvider struct {
	provider provider.LLMProvider
	registry tools.Registry
}

type LLMRepairSession struct {
	parent   *LLMRepairProvider
	messages []schema.Message
}

func NewLLMRepairProvider(p provider.LLMProvider, r tools.Registry) *LLMRepairProvider {
	return &LLMRepairProvider{provider: p, registry: r}
}

func (p *LLMRepairProvider) Name() string {
	return "llm_repair/" + p.provider.Name()
}

func (p *LLMRepairProvider) Repair(ctx context.Context, req Request) (*Result, error) {
	return p.NewSession().Repair(ctx, req)
}

func (p *LLMRepairProvider) NewSession() Session {
	return &LLMRepairSession{
		parent: p,
		messages: []schema.Message{
			{
				Role:    schema.RoleSystem,
				Content: repairSystemPrompt,
			},
		},
	}
}

func (s *LLMRepairSession) Repair(ctx context.Context, req Request) (*Result, error) {
	s.messages = append(s.messages, schema.Message{
		Role: schema.RoleUser,
		Content: fmt.Sprintf(`请修复单测失败。

语言: %s
项目路径: %s
修复轮次: %d/%d

测试命令:
%s

原始失败日志:
%s

要求:
1. 直接使用工具读取和修改代码，不要只给建议。
2. 优先修复测试代码；修复 Java 测试方法时优先使用 write_test_code 的 replace_method。
3. 如果这是第 2 次及之后的修复，请结合本会话前面已经做过的修改，避免重复同一个错误。
4. 如果需要 read_file/edit_file/write_file，必须使用项目真实绝对路径，例如 /Users/...，不要使用缺少开头斜杠的 Users/... 影子路径。
5. 修改完成后简单说明改了什么。workflow 会在你返回后自动重新运行测试。`,
			req.Language,
			req.ProjectPath,
			req.Attempt,
			req.MaxAttempts,
			req.TestCommand,
			truncateForPrompt(req.ErrorLog, 20000),
		),
	})

	availableTools := filterRepairTools(s.parent.registry.GetAvailableTools())
	var finalContent string
	for turn := 1; turn <= maxRepairTurns; turn++ {
		resp, err := s.parent.provider.Generate(ctx, s.messages, availableTools)
		if err != nil {
			return nil, fmt.Errorf("修复模型生成失败: %w", err)
		}
		s.messages = append(s.messages, *resp)
		if strings.TrimSpace(resp.Content) != "" {
			finalContent = resp.Content
			fmt.Printf("[Repair:%s] %s\n", s.parent.Name(), resp.Content)
		}
		if len(resp.ToolCalls) == 0 {
			return &Result{Summary: strings.TrimSpace(finalContent), Success: true}, nil
		}

		for i, call := range resp.ToolCalls {
			result := s.parent.registry.Execute(ctx, call)
			if result.IsError {
				fmt.Printf("[Repair:%s] 工具 %s 失败: %s\n", s.parent.Name(), call.Name, result.Output)
			} else {
				fmt.Printf("[Repair:%s] 工具 %s 成功，返回 %d 字节\n", s.parent.Name(), call.Name, len(result.Output))
			}
			s.messages = append(s.messages, schema.Message{
				Role:       schema.RoleUser,
				Content:    result.Output,
				ToolCallID: firstNonEmpty(call.ID, fmt.Sprintf("repair_tool_%d_%d", turn, i)),
			})
		}
	}

	return &Result{Summary: strings.TrimSpace(finalContent), Success: true}, nil
}

func filterRepairTools(defs []schema.ToolDefinition) []schema.ToolDefinition {
	allowed := map[string]bool{
		"read_file":       true,
		"write_file":      true,
		"edit_file":       true,
		"write_test_code": true,
		"bash":            true,
	}
	filtered := make([]schema.ToolDefinition, 0, len(defs))
	for _, def := range defs {
		if allowed[def.Name] {
			filtered = append(filtered, def)
		}
	}
	return filtered
}

func truncateForPrompt(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[len(text)-limit:]
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}

const repairSystemPrompt = `You are a focused code repair agent inside a deterministic harness workflow.

Your job:
- Read the relevant project files.
- Modify files directly using tools.
- Fix the failing unit test or the code required for the unit test to pass.
- Do not ask the user questions.
- Do not stop at analysis when a direct code change is possible.
- When you are done, stop calling tools and summarize the files/logic you changed.

Safety:
- Do not delete unrelated code.
- Prefer minimal changes.
- For Java test code, prefer write_test_code replace_method over generic edit_file.
- When reading or editing files in the target project, use real absolute paths under the provided projectPath.
- Never edit shadow paths like Users/shilihao/... under the harness repository.
- If the failure is caused by missing local environment or unavailable external services, explain that clearly after checking the code.`
