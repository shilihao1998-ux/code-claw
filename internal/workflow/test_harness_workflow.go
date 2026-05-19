package workflow

import (
	"context"
	"fmt"
	"strings"
)

type TestHarnessWorkflow struct {
	test  *JavaMavenUnitTestWorkflow
	check *ResultCheckWorkflow
}

func NewTestHarnessWorkflow(test *JavaMavenUnitTestWorkflow, check *ResultCheckWorkflow) *TestHarnessWorkflow {
	return &TestHarnessWorkflow{test: test, check: check}
}

func (w *TestHarnessWorkflow) Name() string {
	return "test_harness_workflow"
}

func (w *TestHarnessWorkflow) Match(prompt string) bool {
	if w.test == nil {
		return false
	}
	if w.test.Match(prompt) {
		return true
	}
	return IsJavaTestIntent(prompt) && strings.Contains(prompt, "/")
}

func (w *TestHarnessWorkflow) Run(ctx context.Context, prompt string) (*Result, error) {
	result := NewResult(w.Name(), "unit_test_then_check")
	target := parseJavaTestTarget(prompt)
	result.Target = map[string]string{
		"projectPath":     target.ProjectPath,
		"targetClass":     target.TargetClass,
		"targetMethod":    target.TargetMethod,
		"module":          target.Module,
		"expectedDocPath": ExtractExpectedDocPath(prompt),
	}

	fmt.Printf("[Workflow:%s] 启动 TestHarness 编排流程\n", w.Name())
	fmt.Println("[Workflow] Task 1/2: 执行 Java Maven 单测")
	testResult, err := w.test.Run(ctx, prompt)
	result.AddStep("run_unit_test_task", statusFromResult(testResult, err), messageFromResult(testResult, err))
	copyTestOutputs(result, testResult)
	if err != nil {
		printHarnessTerminalOutputs(result)
		result.Finish(StatusError, "单测任务执行异常")
		return result, err
	}
	if testResult == nil || testResult.Status != StatusSuccess {
		printHarnessTerminalOutputs(result)
		result.Finish(StatusFailed, "单测任务未通过，跳过结果校验任务")
		return result, nil
	}

	fmt.Println("[Workflow] Task 2/2: 执行结果 Check")
	checkResult, err := w.check.Run(ctx, prompt, testResult)
	result.Check = checkResult
	result.AddStep("run_check_task", statusFromCheck(checkResult, err), messageFromCheck(checkResult, err))
	printHarnessTerminalOutputs(result)
	if err != nil {
		result.Finish(StatusError, "结果校验任务执行异常")
		return result, err
	}

	if checkResult == nil || !checkResult.Enabled {
		result.Finish(StatusSuccess, "单测通过；未提供目标文档，已跳过结果校验")
		return result, nil
	}
	if checkResult.Passed && checkResult.Status == "passed" {
		result.Finish(StatusSuccess, "单测通过，结果校验一致")
		return result, nil
	}

	result.Finish(StatusFailed, "单测通过，但结果校验未通过或需要补充数据")
	return result, nil
}

func copyTestOutputs(dst, src *Result) {
	if dst == nil || src == nil {
		return
	}
	dst.Test = src.Test
	dst.Repair = src.Repair
	dst.RunContext = src.RunContext
	dst.InterfaceResults = src.InterfaceResults
	dst.DBVerifyResults = src.DBVerifyResults
	for _, key := range []string{"projectPath", "targetClass", "targetMethod", "module"} {
		if value := src.Target[key]; value != "" {
			dst.Target[key] = value
		}
	}
}

func printHarnessTerminalOutputs(result *Result) {
	if result == nil {
		return
	}
	fmt.Println("")
	fmt.Println("========== 最终核心结果 ==========")
	fmt.Println("1. 单测接口返回结果:")
	if len(result.InterfaceResults) == 0 {
		fmt.Println("未捕获到 TEST_HARNESS_AGENT_INTERFACE_RESULT=。")
	} else {
		for _, item := range result.InterfaceResults {
			fmt.Println(compactFinalOutput(item))
		}
	}

	fmt.Println("")
	fmt.Println("2. 数据库 Check 返回结果:")
	checkResults := result.DBVerifyResults
	if result.Check != nil && len(result.Check.DBResults) > 0 {
		checkResults = result.Check.DBResults
	}
	if len(checkResults) == 0 {
		fmt.Println("未捕获到 TEST_HARNESS_AGENT_DB_VERIFY_RESULT=。")
	} else {
		for _, item := range checkResults {
			fmt.Println(compactFinalOutput(item))
		}
	}

	fmt.Println("")
	fmt.Println("3. 目标核对结果:")
	if result.Check == nil {
		fmt.Println("未执行 Check。")
	} else {
		fmt.Printf("状态: %s\n", emptyFinalValue(result.Check.Status))
		fmt.Printf("是否通过: %t\n", result.Check.Passed)
		fmt.Printf("结论: %s\n", emptyFinalValue(result.Check.Summary))
		if len(result.Check.Differences) > 0 {
			fmt.Println("差异:")
			for _, diff := range result.Check.Differences {
				fmt.Println("- " + compactFinalOutput(diff))
			}
		}
	}
	fmt.Println("==================================")
}

func compactFinalOutput(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "(空)"
	}
	const limit = 2000
	if len(value) <= limit {
		return value
	}
	return value[:limit] + fmt.Sprintf("...[已截断，原始长度=%d]", len(value))
}

func emptyFinalValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "未提供"
	}
	return value
}

func statusFromResult(result *Result, err error) string {
	if err != nil {
		return StatusError
	}
	if result == nil {
		return StatusError
	}
	return result.Status
}

func messageFromResult(result *Result, err error) string {
	if err != nil {
		return err.Error()
	}
	if result == nil {
		return "workflow 未返回结果"
	}
	return result.Message
}

func statusFromCheck(check *CheckResult, err error) string {
	if err != nil {
		return StatusError
	}
	if check == nil {
		return StatusError
	}
	if !check.Enabled {
		return StatusSuccess
	}
	if check.Passed && check.Status == "passed" {
		return StatusSuccess
	}
	return StatusFailed
}

func messageFromCheck(check *CheckResult, err error) string {
	if err != nil {
		return err.Error()
	}
	if check == nil {
		return "check workflow 未返回结果"
	}
	return check.Summary
}
