package workflow

import (
	"context"
	"fmt"
	"strings"
)

type AgentOrchestratorWorkflow struct {
	implementation *CodeImplementationWorkflow
	testHarness    *TestHarnessWorkflow
}

func NewAgentOrchestratorWorkflow(implementation *CodeImplementationWorkflow, testHarness *TestHarnessWorkflow) *AgentOrchestratorWorkflow {
	return &AgentOrchestratorWorkflow{
		implementation: implementation,
		testHarness:    testHarness,
	}
}

func (w *AgentOrchestratorWorkflow) Name() string {
	return "agent_orchestrator_workflow"
}

func (w *AgentOrchestratorWorkflow) Match(prompt string) bool {
	return w.needsImplementation(prompt) || w.needsTestHarness(prompt)
}

func (w *AgentOrchestratorWorkflow) Run(ctx context.Context, prompt string) (*Result, error) {
	mode := w.mode(prompt)
	result := NewResult(w.Name(), mode)
	target := parseJavaTestTarget(prompt)
	result.Target = map[string]string{
		"projectPath":     firstNonEmpty(target.ProjectPath, extractProjectPathForImplementation(prompt)),
		"targetClass":     target.TargetClass,
		"targetMethod":    target.TargetMethod,
		"module":          target.Module,
		"expectedDocPath": ExtractExpectedDocPath(prompt),
	}

	fmt.Printf("[Workflow:%s] 启动总编排流程，模式: %s\n", w.Name(), mode)

	if w.needsImplementation(prompt) {
		if w.implementation == nil {
			result.AddStep("run_implementation_task", StatusError, "未初始化代码实现 workflow")
			result.Finish(StatusError, "代码实现 workflow 不可用")
			return result, fmt.Errorf("代码实现 workflow 不可用")
		}
		fmt.Println("[Workflow] Task 0: 执行代码实现")
		implementationResult, err := w.implementation.Run(ctx, prompt)
		result.AddStep("run_implementation_task", statusFromResult(implementationResult, err), messageFromResult(implementationResult, err))
		copyImplementationOutputs(result, implementationResult)
		printImplementationTerminalOutput(result.Implementation)
		if err != nil {
			result.Finish(StatusError, "代码实现任务执行异常")
			return result, err
		}
		if implementationResult == nil || implementationResult.Status != StatusSuccess {
			result.Finish(StatusFailed, "代码实现任务未通过，后续任务已停止")
			return result, nil
		}
	}

	if w.needsTestHarness(prompt) {
		if w.testHarness == nil {
			result.AddStep("run_test_harness_task", StatusError, "未初始化 TestHarness workflow")
			result.Finish(StatusError, "TestHarness workflow 不可用")
			return result, fmt.Errorf("TestHarness workflow 不可用")
		}
		fmt.Println("[Workflow] Task 1: 执行接口单测和结果 Check")
		testPrompt := enrichPromptWithImplementationTarget(prompt, result.Implementation)
		testResult, err := w.testHarness.Run(ctx, testPrompt)
		result.AddStep("run_test_harness_task", statusFromResult(testResult, err), messageFromResult(testResult, err))
		copyTestOutputs(result, testResult)
		if testResult != nil {
			result.Check = testResult.Check
		}
		if err != nil {
			result.Finish(StatusError, "TestHarness 任务执行异常")
			return result, err
		}
		if testResult == nil || testResult.Status != StatusSuccess {
			result.Finish(StatusFailed, "TestHarness 任务未通过")
			return result, nil
		}
	}

	result.Finish(StatusSuccess, orchestratorSuccessMessage(mode))
	return result, nil
}

func enrichPromptWithImplementationTarget(prompt string, implementation *ImplementationResult) string {
	current := parseJavaTestTarget(prompt)
	if implementation == nil || implementation.NextTestTarget == nil {
		return prompt
	}
	target := implementation.NextTestTarget
	projectPath := firstNonEmpty(current.ProjectPath, target.ProjectPath)
	targetClass := firstNonEmpty(current.TargetClass, target.TargetClass)
	targetMethod := firstNonEmpty(current.TargetMethod, target.TargetMethod)
	module := firstNonEmpty(current.Module, target.Module)
	if projectPath == "" || targetClass == "" || targetMethod == "" {
		return prompt
	}

	lines := []string{
		"",
		"========== 自动补全测试目标 ==========",
		"强制项目路径: " + projectPath,
		"强制目标类: " + targetClass,
		"强制目标方法: " + targetMethod,
		"项目路径: " + projectPath,
		"目标类: " + targetClass,
		"目标方法: " + targetMethod,
	}
	if module != "" {
		lines = append(lines, "模块: "+module)
	}
	lines = append(lines, "请使用以上项目路径、目标类和目标方法继续生成或运行接口单测。")
	return strings.TrimSpace(prompt) + "\n" + strings.Join(lines, "\n")
}

func printImplementationTerminalOutput(result *ImplementationResult) {
	if result == nil || !result.Enabled {
		return
	}
	fmt.Println("")
	fmt.Println("========== 代码实现结果 ==========")
	fmt.Printf("是否通过: %t\n", result.Passed)
	fmt.Printf("摘要: %s\n", emptyFinalValue(result.Summary))
	if len(result.ChangedFiles) > 0 {
		fmt.Println("修改文件:")
		for _, file := range result.ChangedFiles {
			fmt.Println("- " + file)
		}
	}
	fmt.Println("==================================")
}

func (w *AgentOrchestratorWorkflow) needsImplementation(prompt string) bool {
	return w.implementation != nil && w.implementation.Match(prompt)
}

func (w *AgentOrchestratorWorkflow) needsTestHarness(prompt string) bool {
	return w.testHarness != nil && w.testHarness.Match(prompt)
}

func (w *AgentOrchestratorWorkflow) mode(prompt string) string {
	implementation := w.needsImplementation(prompt)
	test := w.needsTestHarness(prompt)
	switch {
	case implementation && test:
		return "implementation_then_test"
	case implementation:
		return "implementation_only"
	case test:
		return "test_only"
	default:
		return "unknown"
	}
}

func copyImplementationOutputs(dst, src *Result) {
	if dst == nil || src == nil {
		return
	}
	dst.Implementation = src.Implementation
	for key, value := range src.Target {
		if strings.TrimSpace(value) != "" {
			if dst.Target == nil {
				dst.Target = map[string]string{}
			}
			dst.Target[key] = value
		}
	}
}

func orchestratorSuccessMessage(mode string) string {
	switch mode {
	case "implementation_then_test":
		return "代码实现、接口单测和结果校验完成"
	case "implementation_only":
		return "代码实现完成"
	case "test_only":
		return "接口单测和结果校验完成"
	default:
		return "任务完成"
	}
}
