package engine

import (
	"context"
	"fmt"
	"go-tiny-claw/internal/provider"
	"go-tiny-claw/internal/schema"
	"go-tiny-claw/internal/tools"
	"log"
	"strings"
	"sync"
)

const maxContextChars = 80000

type AgentEngine struct {
	provider       provider.LLMProvider
	registry       tools.Registry
	WorkDir        string
	EnableThinking bool
	systemPrompt   string
}

func NewAgentEngine(p provider.LLMProvider, r tools.Registry, workDir string, systemPrompt string, enableThinking bool) *AgentEngine {
	systemPrompt = strings.TrimSpace(systemPrompt)
	return &AgentEngine{
		provider:       p,
		registry:       r,
		WorkDir:        workDir,
		EnableThinking: enableThinking,
		systemPrompt:   systemPrompt,
	}
}

func (e *AgentEngine) Run(ctx context.Context, userPrompt string) error {
	if strings.TrimSpace(e.systemPrompt) == "" {
		return fmt.Errorf("systemPrompt 不能为空：请通过 main.go 的 PromptComposer 初始化 AgentEngine")
	}

	log.Printf("[Engine] 引擎启动，锁定工作区: %s\n", e.WorkDir)
	log.Printf("[Engine] 慢思考模式 (Thinking Phase): %v\n", e.EnableThinking)

	contextHistory := []schema.Message{
		{
			Role:    schema.RoleSystem,
			Content: e.systemPrompt,
		},
		{
			Role:    schema.RoleUser,
			Content: userPrompt,
		},
	}

	turnCount := 0

	for {
		turnCount++
		log.Printf("\n========== [Turn %d] 开始 ==========\n", turnCount)

		availableTools := e.registry.GetAvailableTools()

		// Phase 1: 慢思考阶段
		if e.EnableThinking {
			log.Println("[Engine][Phase 1] 剥夺工具访问权，强制进入慢思考与规划阶段...")
			thinkResp, err := e.provider.Generate(ctx, contextHistory, nil)
			if err != nil {
				return fmt.Errorf("Thinking 阶段生成失败: %w", err)
			}
			if thinkResp.Content != "" {
				fmt.Printf("🧠 [内部思考 Trace]: \n%s\n", thinkResp.Content)
				contextHistory = append(contextHistory, *thinkResp)
			}
		}

		// Phase 2: 行动阶段
		log.Println("[Engine][Phase 2] 恢复工具挂载，等待模型采取行动...")
		actionResp, err := e.provider.Generate(ctx, contextHistory, availableTools)
		if err != nil {
			return fmt.Errorf("Action 阶段生成失败: %w", err)
		}

		contextHistory = append(contextHistory, *actionResp)

		if actionResp.Content != "" {
			fmt.Printf("🤖 [对外回复]: \n%s\n", actionResp.Content)
		}

		if len(actionResp.ToolCalls) == 0 {
			log.Println("[Engine] 模型未请求调用工具，任务宣告完成。")
			break
		}

		log.Printf("[Engine] 模型请求调用 %d 个工具...\n", len(actionResp.ToolCalls))

		var observationMsgs []schema.Message
		if allReadOnlyToolCalls(actionResp.ToolCalls) && len(actionResp.ToolCalls) > 1 {
			log.Println("[Engine] 本轮工具全部为只读工具，启用并发执行。")
			observationMsgs = e.executeToolCallsConcurrently(ctx, actionResp.ToolCalls)
		} else {
			log.Println("[Engine] 本轮包含副作用工具或仅单个工具，按顺序执行。")
			observationMsgs = e.executeToolCallsSequentially(ctx, actionResp.ToolCalls)
		}

		log.Println("[Engine] 工具执行完毕，开始聚合观察结果 (Observation)...")

		// 按序追加回 Context
		for _, obs := range observationMsgs {
			contextHistory = append(contextHistory, obs)
		}
		beforeTrim := len(contextHistory)
		beforeChars := contextCharCount(contextHistory)
		contextHistory = trimContextHistory(contextHistory, maxContextChars)
		afterChars := contextCharCount(contextHistory)
		if beforeChars != afterChars || beforeTrim != len(contextHistory) {
			log.Printf("[Engine][ContextTrim] 上下文已裁剪: messages %d -> %d, chars %d -> %d\n", beforeTrim, len(contextHistory), beforeChars, afterChars)
		}
	}

	return nil
}

func (e *AgentEngine) executeToolCallsSequentially(ctx context.Context, toolCalls []schema.ToolCall) []schema.Message {
	observationMsgs := make([]schema.Message, 0, len(toolCalls))
	for i, toolCall := range toolCalls {
		log.Printf("  -> [%d] 🛠️ 顺序执行工具: %s\n", i, toolCall.Name)
		observationMsgs = append(observationMsgs, e.executeToolCall(ctx, i, toolCall))
	}
	return observationMsgs
}

func (e *AgentEngine) executeToolCallsConcurrently(ctx context.Context, toolCalls []schema.ToolCall) []schema.Message {
	// 预分配切片以保证结果顺序，并避免多个 goroutine 竞争 append。
	observationMsgs := make([]schema.Message, len(toolCalls))
	var wg sync.WaitGroup

	for i, toolCall := range toolCalls {
		wg.Add(1)
		go func(idx int, call schema.ToolCall) {
			defer wg.Done()
			log.Printf("  -> [Go-%d] 🛠️ 并发执行工具: %s\n", idx, call.Name)
			observationMsgs[idx] = e.executeToolCall(ctx, idx, call)
		}(i, toolCall)
	}

	wg.Wait()
	return observationMsgs
}

func (e *AgentEngine) executeToolCall(ctx context.Context, idx int, call schema.ToolCall) schema.Message {
	result := e.registry.Execute(ctx, call)
	if result.IsError {
		log.Printf("  -> [%d] ❌ 工具执行报错: %s\n", idx, result.Output)
	} else {
		log.Printf("  -> [%d] ✅ 工具执行成功 (返回 %d 字节)\n", idx, len(result.Output))
	}

	return schema.Message{
		Role:       schema.RoleUser,
		Content:    trimToolOutputForContext(call.Name, result.Output),
		ToolCallID: call.ID,
	}
}

func allReadOnlyToolCalls(toolCalls []schema.ToolCall) bool {
	if len(toolCalls) == 0 {
		return false
	}
	for _, toolCall := range toolCalls {
		if !isReadOnlyTool(toolCall.Name) {
			return false
		}
	}
	return true
}

func isReadOnlyTool(name string) bool {
	switch name {
	case "read_file", "collect_code_context":
		return true
	default:
		return false
	}
}
