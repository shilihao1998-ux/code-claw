package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"go-tiny-claw/internal/provider"
	"go-tiny-claw/internal/repair"
	"go-tiny-claw/internal/resultmarker"
	"go-tiny-claw/internal/schema"
	"go-tiny-claw/internal/tools"
	"path/filepath"
	"regexp"
	"strings"
)

type JavaMavenUnitTestWorkflow struct {
	provider     provider.LLMProvider
	registry     tools.Registry
	systemPrompt string
	repair       repair.Provider
	maxRepairs   int
}

type javaTestTarget struct {
	ProjectPath  string
	TargetClass  string
	TargetMethod string
	Module       string
}

type collectContextResult struct {
	Files struct {
		ExistingTestFiles []string `json:"existingTestFiles"`
	} `json:"files"`
	Snippets struct {
		ExistingTests map[string]string `json:"existingTests"`
	} `json:"snippets"`
	SuggestedTestLocation struct {
		Module     string `json:"module"`
		TestClass  string `json:"testClass"`
		TestMethod string `json:"testMethod"`
		TestFile   string `json:"testFile"`
	} `json:"suggestedTestLocation"`
}

type writeTestCodeToolArgs struct {
	ProjectPath string `json:"projectPath"`
	TestFile    string `json:"testFile"`
	TestClass   string `json:"testClass"`
	TestMethod  string `json:"testMethod"`
	Mode        string `json:"mode"`
	Code        string `json:"code"`
}

func NewJavaMavenUnitTestWorkflow(p provider.LLMProvider, r tools.Registry, systemPrompt string, repairProvider repair.Provider, maxRepairs int) *JavaMavenUnitTestWorkflow {
	if maxRepairs < 0 {
		maxRepairs = 0
	}
	return &JavaMavenUnitTestWorkflow{
		provider:     p,
		registry:     r,
		systemPrompt: systemPrompt,
		repair:       repairProvider,
		maxRepairs:   maxRepairs,
	}
}

func (w *JavaMavenUnitTestWorkflow) Name() string {
	return "java_maven_unit_test_workflow"
}

func (w *JavaMavenUnitTestWorkflow) Match(prompt string) bool {
	lower := strings.ToLower(prompt)
	if strings.Contains(lower, "go test") || strings.Contains(lower, "pytest") || strings.Contains(lower, "python") {
		return false
	}
	if !IsJavaTestIntent(prompt) {
		return false
	}
	target := parseJavaTestTarget(prompt)
	return target.ProjectPath != "" && target.TargetClass != "" && target.TargetMethod != ""
}

func (w *JavaMavenUnitTestWorkflow) Run(ctx context.Context, prompt string) (*Result, error) {
	result := NewResult(w.Name(), "java_maven_unit_test")
	target := parseJavaTestTarget(prompt)
	result.Target = map[string]string{
		"projectPath":  target.ProjectPath,
		"targetClass":  target.TargetClass,
		"targetMethod": target.TargetMethod,
		"module":       target.Module,
	}
	if target.ProjectPath == "" || target.TargetClass == "" || target.TargetMethod == "" {
		err := fmt.Errorf("Java 单测 workflow 需要项目路径、目标类和目标方法")
		result.AddStep("parse_target", StatusError, err.Error())
		result.Finish(StatusError, err.Error())
		return result, err
	}
	result.AddStep("parse_target", StatusSuccess, "已解析项目路径、目标类和目标方法")

	fmt.Printf("[Workflow:%s] 启动 Java Maven 单测流程\n", w.Name())
	fmt.Println("[Workflow] Step 1/4: 收集 Java 代码上下文")
	collectOutput, collectResult, err := w.collectContext(ctx, target)
	if err != nil {
		result.AddStep("collect_code_context", StatusError, err.Error())
		result.Finish(StatusError, err.Error())
		return result, err
	}
	result.AddStep("collect_code_context", StatusSuccess, "已收集接口、实现、DTO 和已有测试上下文")

	runArgs, hasExistingTest := existingRunnableTest(target, collectResult)
	var writtenTestCode string
	if hasExistingTest {
		fmt.Printf("[Workflow] Step 2/4: 已发现已有测试方法 %s#%s，跳过生成，直接运行。\n", runArgs.TestClass, runArgs.TestMethod)
		result.AddStep("prepare_test", StatusSuccess, "已发现已有目标测试方法，跳过生成")
	} else {
		fmt.Println("[Workflow] Step 2/4: 未发现已有目标测试方法，让模型生成并写入单测代码")
		writeArgs, err := w.generateAndWriteTest(ctx, prompt, collectOutput)
		if err != nil {
			result.AddStep("generate_and_write_test", StatusError, err.Error())
			result.Finish(StatusError, err.Error())
			return result, err
		}
		writtenTestCode = writeArgs.Code
		runArgs, err = w.resolveRunArgs(target, collectResult, writeArgs)
		if err != nil {
			result.AddStep("resolve_test_args", StatusError, err.Error())
			result.Finish(StatusError, err.Error())
			return result, err
		}
		result.AddStep("generate_and_write_test", StatusSuccess, "已生成并写入 Java 单测代码")
	}

	fmt.Println("[Workflow] Step 3/4: 运行 Maven 单测")
	testRun, err := w.runMavenTestWithRepair(ctx, runArgs)
	if err != nil {
		result.AddStep("run_maven_test", StatusError, err.Error())
		result.Finish(StatusError, err.Error())
		return result, err
	}
	result.AddStep("run_maven_test", stepStatus(testRun.Passed), testRun.Message)
	result.Test = &TestResult{
		ProjectPath:      runArgs.ProjectPath,
		TestClass:        runArgs.TestClass,
		TestMethod:       runArgs.TestMethod,
		Module:           runArgs.Module,
		ReusedExisting:   hasExistingTest,
		GeneratedNewTest: !hasExistingTest,
		Passed:           testRun.Passed,
		Output:           testRun.Output,
	}
	result.Repair = &RepairResult{
		Enabled:  w.repair != nil && w.maxRepairs > 0,
		Attempts: testRun.RepairAttempts,
	}
	if w.repair != nil {
		result.Repair.Provider = w.repair.Name()
	}
	result.InterfaceResults = resultmarker.Extract(testRun.Output)
	result.DBVerifyResults = resultmarker.ExtractDBVerify(testRun.Output)
	result.RunContext = BuildRunContextWithSource(result, RunContextSource{
		TestCode: firstNonEmpty(writtenTestCode, existingTestCodeForRun(collectResult, runArgs)),
	})

	fmt.Println("[Workflow] Step 4/4: 输出测试结果")
	fmt.Println(formatTestOutputForConsole(testRun.Output))
	if testRun.Passed {
		if !isDBCheckRun(runArgs.TestClass, runArgs.TestMethod, testRun.Output) {
			resultmarker.Print(testRun.Output)
		}
		if len(result.DBVerifyResults) > 0 {
			resultmarker.PrintDBVerify(testRun.Output)
		}
		result.AddStep("extract_interface_result", StatusSuccess, fmt.Sprintf("捕获到 %d 个接口返回结果", len(result.InterfaceResults)))
		result.Finish(StatusSuccess, "Java Maven 单测通过")
	} else {
		result.AddStep("extract_interface_result", StatusFailed, "单测未通过，跳过接口返回结果提取")
		result.Finish(StatusFailed, "Java Maven 单测失败")
	}
	return result, nil
}

type testRunResult struct {
	Output         string
	Passed         bool
	Message        string
	RepairAttempts int
}

func (w *JavaMavenUnitTestWorkflow) runMavenTestWithRepair(ctx context.Context, runArgs javaMavenRunArgs) (testRunResult, error) {
	testOutput, err := w.runMavenTest(ctx, runArgs)
	if err != nil {
		return testRunResult{}, err
	}
	if ok, reason := validateBusinessInterfaceRun(testOutput, runArgs); ok {
		return testRunResult{Output: testOutput, Passed: true, Message: "首次运行通过，接口返回正常"}, nil
	} else if w.repair == nil || w.maxRepairs == 0 {
		return testRunResult{Output: testOutput, Passed: false, Message: reason + "，未启用自动修复"}, nil
	}

	lastReason := interfaceRunFailureReason(testOutput, runArgs)
	var repairSession repair.Session
	if sessionProvider, ok := w.repair.(repair.SessionProvider); ok {
		repairSession = sessionProvider.NewSession()
		fmt.Printf("[Workflow] 已创建连续修复会话，后续 %d 次修复共享上下文。\n", w.maxRepairs)
	}

	for attempt := 1; attempt <= w.maxRepairs; attempt++ {
		fmt.Printf("[Workflow] 单测未满足通过条件，开始自动修复 (%d/%d)，修复器: %s\n", attempt, w.maxRepairs, w.repair.Name())
		fmt.Printf("[Workflow] 修复原因: %s\n", lastReason)
		req := repair.Request{
			ProjectPath: runArgs.ProjectPath,
			Language:    "java",
			TestCommand: mavenTestCommand(runArgs),
			ErrorLog:    buildInterfaceRepairLog(lastReason, testOutput),
			Attempt:     attempt,
			MaxAttempts: w.maxRepairs,
		}
		if repairSession != nil {
			_, err = repairSession.Repair(ctx, req)
		} else {
			_, err = w.repair.Repair(ctx, req)
		}
		if err != nil {
			return testRunResult{Output: testOutput, Passed: false, Message: "自动修复失败", RepairAttempts: attempt}, fmt.Errorf("自动修复失败: %w", err)
		}

		fmt.Printf("[Workflow] 自动修复完成，重新运行 Maven 单测 (%d/%d)\n", attempt, w.maxRepairs)
		testOutput, err = w.runMavenTest(ctx, runArgs)
		if err != nil {
			return testRunResult{}, err
		}
		if ok, reason := validateBusinessInterfaceRun(testOutput, runArgs); ok {
			return testRunResult{Output: testOutput, Passed: true, Message: fmt.Sprintf("自动修复后第 %d 次重跑通过，接口返回正常", attempt), RepairAttempts: attempt}, nil
		} else {
			lastReason = reason
		}
	}

	return testRunResult{Output: testOutput, Passed: false, Message: "自动修复次数用尽后仍未满足接口返回正常: " + lastReason, RepairAttempts: w.maxRepairs}, nil
}

func validateBusinessInterfaceRun(output string, runArgs javaMavenRunArgs) (bool, string) {
	if isTestFailure(output) {
		return false, "Maven 单测执行失败"
	}
	if isDBCheckRun(runArgs.TestClass, runArgs.TestMethod, output) {
		return true, ""
	}
	results := resultmarker.ExtractInterface(output)
	if len(results) == 0 {
		return false, "接口单测未捕获到 " + resultmarker.InterfaceMarker
	}
	for _, result := range results {
		if ok, reason := isInterfaceResultSuccess(result); !ok {
			return false, reason
		}
	}
	return true, ""
}

func interfaceRunFailureReason(output string, runArgs javaMavenRunArgs) string {
	_, reason := validateBusinessInterfaceRun(output, runArgs)
	if strings.TrimSpace(reason) == "" {
		return "接口返回未满足成功条件"
	}
	return reason
}

func isInterfaceResultSuccess(result string) (bool, string) {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return false, "接口返回为空"
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, `"success":false`) || strings.Contains(lower, `success=false`) ||
		strings.Contains(lower, `"status":false`) || strings.Contains(lower, `status=false`) {
		return false, "接口返回 success/status=false: " + truncateForMessage(trimmed, 1200)
	}

	statusCode := firstRegexGroup(trimmed, `(?i)"statusCode"\s*:\s*"([^"]+)"`)
	statusCode = firstNonEmpty(statusCode, firstRegexGroup(trimmed, `(?i)\bstatusCode\s*[=:]\s*([A-Za-z0-9_]+)`))
	code := firstRegexGroup(trimmed, `(?i)"code"\s*:\s*"([^"]+)"`)
	code = firstNonEmpty(code, firstRegexGroup(trimmed, `(?i)\bcode\s*[=:]\s*([A-Za-z0-9_]+)`))
	status := firstNonEmpty(statusCode, code)
	if status != "" {
		normalized := strings.ToUpper(strings.TrimSpace(status))
		if normalized == "S000" || normalized == "SYS000" || normalized == "SUCCESS" || normalized == "OK" {
			return true, ""
		}
		if normalized == "S406" && strings.Contains(trimmed, "登录信息无效") || normalized == "S406" && strings.Contains(trimmed, "请重新登录") {
			return false, "接口返回 S406 登录态/token 数据问题: " + truncateForMessage(trimmed, 1200)
		}
		return false, "接口返回状态码非成功: " + truncateForMessage(trimmed, 1200)
	}

	if strings.Contains(lower, `"success":true`) || strings.Contains(lower, `success=true`) {
		return true, ""
	}
	if strings.EqualFold(trimmed, "void") || strings.EqualFold(trimmed, "null") {
		return true, ""
	}
	if strings.Contains(lower, "exception") || strings.Contains(lower, "error") || strings.Contains(lower, "fail") || strings.Contains(trimmed, "失败") || strings.Contains(trimmed, "异常") {
		return false, "接口返回疑似异常: " + truncateForMessage(trimmed, 1200)
	}
	return true, ""
}

func buildInterfaceRepairLog(reason string, output string) string {
	runtimeLogs := extractTestOutputSection(output, "Runtime Key Logs")
	if runtimeLogs == "" {
		runtimeLogs = "未捕获到独立的运行时关键日志，请结合原始测试输出分析。"
	}
	return fmt.Sprintf(`单测未满足 TestHarness 通过条件。

失败原因：
%s

运行时关键日志（优先分析这里的方法异常、业务错误或接口返回）：
%s

要求：
1. Maven 编译和测试必须通过。
2. 接口单测必须输出 %s。
3. 接口返回必须是成功态，例如 statusCode/code 为 S000 或 SYS000，或 success=true。
4. 如果接口返回失败，请根据接口返回内容、请求参数、token/context、测试代码或必要业务代码进行修复。

原始测试输出：
%s`, reason, runtimeLogs, resultmarker.InterfaceMarker, output)
}

func extractTestOutputSection(output string, sectionName string) string {
	output = strings.TrimSpace(output)
	sectionName = strings.TrimSpace(sectionName)
	if output == "" || sectionName == "" {
		return ""
	}

	lines := strings.Split(output, "\n")
	var section []string
	inSection := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "========== ") && strings.Contains(trimmed, sectionName) {
			inSection = true
			section = append(section, line)
			continue
		}
		if inSection && strings.HasPrefix(trimmed, "========== ") {
			break
		}
		if inSection {
			section = append(section, line)
		}
	}
	return strings.TrimSpace(strings.Join(section, "\n"))
}

func truncateForMessage(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit] + fmt.Sprintf("...[truncated len=%d]", len(text))
}

func (w *JavaMavenUnitTestWorkflow) collectContext(ctx context.Context, target javaTestTarget) (string, collectContextResult, error) {
	args, _ := json.Marshal(map[string]string{
		"projectPath":  target.ProjectPath,
		"targetClass":  target.TargetClass,
		"targetMethod": target.TargetMethod,
		"module":       target.Module,
	})
	result := w.registry.Execute(ctx, schema.ToolCall{
		ID:        "workflow_collect_code_context",
		Name:      "collect_code_context",
		Arguments: args,
	})
	if result.IsError {
		return "", collectContextResult{}, fmt.Errorf("collect_code_context 失败: %s", result.Output)
	}

	var parsed collectContextResult
	if err := json.Unmarshal([]byte(result.Output), &parsed); err != nil {
		return "", collectContextResult{}, fmt.Errorf("解析 collect_code_context 结果失败: %w", err)
	}
	return result.Output, parsed, nil
}

func (w *JavaMavenUnitTestWorkflow) generateAndWriteTest(ctx context.Context, userPrompt, collectOutput string) (writeTestCodeToolArgs, error) {
	resp, err := w.provider.Generate(ctx, []schema.Message{
		{
			Role:    schema.RoleSystem,
			Content: w.generationPrompt(),
		},
		{
			Role: schema.RoleUser,
			Content: fmt.Sprintf(`用户原始需求：
%s

collect_code_context 返回结果：
%s

请现在调用 write_test_code 工具写入单测代码。

本步骤只负责“接口调用单测”：
- 必须输出接口返回 marker。
- 不要注入 Mapper。
- 不要查询数据库。
- 不要输出 TEST_HARNESS_AGENT_DB_VERIFY_RESULT=。
- 结果是否符合目标文档，由后续 result_check_workflow 单独判断。`, userPrompt, stripDBContextForUnitTestGeneration(collectOutput)),
		},
	}, filterToolDefinitions(w.registry.GetAvailableTools(), "write_test_code"))
	if err != nil {
		return writeTestCodeToolArgs{}, fmt.Errorf("生成单测代码失败: %w", err)
	}
	if len(resp.ToolCalls) == 0 {
		return writeTestCodeToolArgs{}, fmt.Errorf("模型没有调用 write_test_code，模型输出: %s", resp.Content)
	}

	writeCall := resp.ToolCalls[0]
	if writeCall.Name != "write_test_code" {
		return writeTestCodeToolArgs{}, fmt.Errorf("模型调用了非预期工具 %s，期望 write_test_code", writeCall.Name)
	}

	var writeArgs writeTestCodeToolArgs
	if err := json.Unmarshal(writeCall.Arguments, &writeArgs); err != nil {
		return writeTestCodeToolArgs{}, fmt.Errorf("解析 write_test_code 参数失败: %w", err)
	}

	result := w.registry.Execute(ctx, writeCall)
	if result.IsError {
		return writeTestCodeToolArgs{}, fmt.Errorf("write_test_code 失败: %s", result.Output)
	}
	fmt.Println(result.Output)
	return writeArgs, nil
}

func (w *JavaMavenUnitTestWorkflow) generationPrompt() string {
	systemPrompt := strings.TrimSpace(w.systemPrompt)
	if systemPrompt == "" {
		return javaUnitTestGenerationPrompt
	}
	return "Project-specific rules from config:\n" + systemPrompt + "\n\n" + javaUnitTestGenerationPrompt
}

func stripDBContextForUnitTestGeneration(collectOutput string) string {
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(collectOutput), &payload); err != nil {
		return collectOutput
	}

	if files, ok := payload["files"].(map[string]interface{}); ok {
		delete(files, "mapperFiles")
	}
	if snippets, ok := payload["snippets"].(map[string]interface{}); ok {
		delete(snippets, "mappers")
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return collectOutput
	}
	return string(data)
}

func shouldRequireDBVerify(prompt string, target javaTestTarget) bool {
	text := strings.ToLower(prompt + " " + target.TargetMethod)
	keywords := []string{
		"save", "create", "add", "insert", "update", "modify", "delete", "remove", "submit", "config", "enable", "disable",
		"保存", "新增", "添加", "创建", "修改", "更新", "删除", "移除", "提交", "配置", "启用", "禁用",
	}
	for _, keyword := range keywords {
		if strings.Contains(text, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

type javaMavenRunArgs struct {
	ProjectPath string
	TestClass   string
	TestMethod  string
	Module      string
}

func (w *JavaMavenUnitTestWorkflow) resolveRunArgs(target javaTestTarget, collectResult collectContextResult, writeArgs writeTestCodeToolArgs) (javaMavenRunArgs, error) {
	testClass := firstNonEmpty(writeArgs.TestClass, collectResult.SuggestedTestLocation.TestClass, classNameFromTestFile(writeArgs.TestFile))
	testMethod := firstNonEmpty(writeArgs.TestMethod, collectResult.SuggestedTestLocation.TestMethod)
	module := firstNonEmpty(target.Module, collectResult.SuggestedTestLocation.Module, inferModuleFromTestFile(target.ProjectPath, writeArgs.TestFile), "entry")

	if testClass == "" || testMethod == "" || module == "" {
		return javaMavenRunArgs{}, fmt.Errorf("无法确定单测运行参数: testClass=%q testMethod=%q module=%q", testClass, testMethod, module)
	}
	return javaMavenRunArgs{
		ProjectPath: target.ProjectPath,
		TestClass:   testClass,
		TestMethod:  testMethod,
		Module:      module,
	}, nil
}

func (w *JavaMavenUnitTestWorkflow) runMavenTest(ctx context.Context, runArgs javaMavenRunArgs) (string, error) {
	args, _ := json.Marshal(map[string]string{
		"projectPath": runArgs.ProjectPath,
		"testClass":   runArgs.TestClass,
		"testMethod":  runArgs.TestMethod,
		"module":      runArgs.Module,
	})
	result := w.registry.Execute(ctx, schema.ToolCall{
		ID:        "workflow_java_maven_unit_test",
		Name:      "java_maven_unit_test",
		Arguments: args,
	})
	if result.IsError {
		return "", fmt.Errorf("java_maven_unit_test 执行失败: %s", result.Output)
	}
	return result.Output, nil
}

func existingRunnableTest(target javaTestTarget, collectResult collectContextResult) (javaMavenRunArgs, bool) {
	args, found, _ := existingRunnableTestStatus(target, collectResult)
	return args, found
}

func existingTestCodeForRun(collectResult collectContextResult, runArgs javaMavenRunArgs) string {
	if runArgs.TestClass == "" || runArgs.TestMethod == "" {
		return ""
	}
	for file, snippet := range collectResult.Snippets.ExistingTests {
		if classNameFromTestFile(file) != runArgs.TestClass {
			continue
		}
		if !containsJavaMethod(snippet, runArgs.TestMethod) {
			continue
		}
		return snippet
	}
	return ""
}

func existingRunnableTestStatus(target javaTestTarget, collectResult collectContextResult) (javaMavenRunArgs, bool, bool) {
	for file, snippet := range collectResult.Snippets.ExistingTests {
		testMethod := findExistingTestMethod(snippet, target.TargetMethod)
		if testMethod == "" {
			continue
		}

		testClass := classNameFromTestFile(file)
		if isDBOnlyExistingTest(testClass, testMethod, snippet) {
			continue
		}
		module := firstNonEmpty(target.Module, collectResult.SuggestedTestLocation.Module, inferModuleFromTestFile(target.ProjectPath, file), "entry")
		if testClass == "" || module == "" {
			continue
		}

		return javaMavenRunArgs{
			ProjectPath: target.ProjectPath,
			TestClass:   testClass,
			TestMethod:  testMethod,
			Module:      module,
		}, true, strings.Contains(snippet, resultmarker.DBVerifyMarker)
	}
	return javaMavenRunArgs{}, false, false
}

func isDBOnlyExistingTest(testClass string, testMethod string, snippet string) bool {
	if strings.Contains(snippet, resultmarker.InterfaceMarker) {
		return false
	}
	return isDBCheckRun(testClass, testMethod, snippet)
}

func isDBCheckRun(testClass string, testMethod string, outputOrSnippet string) bool {
	// A test class can be named XxxDbVerifyTest while still containing an
	// interface-call test. Only the method/output should decide whether this run
	// is the DB check phase; otherwise failed interface results may be skipped.
	methodLower := strings.ToLower(testMethod)
	outputLower := strings.ToLower(outputOrSnippet)
	return strings.Contains(methodLower, "dbfallbackcheck") ||
		strings.Contains(methodLower, "dbverify") ||
		strings.Contains(outputOrSnippet, resultmarker.DBVerifyMarker) ||
		strings.Contains(outputLower, strings.ToLower(resultmarker.DBVerifyMarker)) ||
		strings.Contains(methodLower, "数据库兜底") ||
		strings.Contains(methodLower, "数据库查询校验")
}

func findExistingTestMethod(snippet, targetMethod string) string {
	targetMethod = strings.TrimSpace(targetMethod)
	if targetMethod == "" {
		return ""
	}

	candidates := []string{
		targetMethod,
		targetMethod + "Test",
		"test" + upperFirst(targetMethod),
	}
	for _, candidate := range candidates {
		if containsJavaMethod(snippet, candidate) {
			return candidate
		}
	}

	methodRe := regexp.MustCompile(`(?m)(?:public|private|protected)?\s+void\s+([A-Za-z_]\w*)\s*\(`)
	for _, match := range methodRe.FindAllStringSubmatch(snippet, -1) {
		if len(match) >= 2 && strings.Contains(strings.ToLower(match[1]), strings.ToLower(targetMethod)) {
			return match[1]
		}
	}
	return ""
}

func containsJavaMethod(snippet, methodName string) bool {
	if methodName == "" {
		return false
	}
	pattern := fmt.Sprintf(`(?m)(?:public|private|protected)?\s+void\s+%s\s*\(`, regexp.QuoteMeta(methodName))
	return regexp.MustCompile(pattern).MatchString(snippet)
}

func upperFirst(value string) string {
	if value == "" {
		return ""
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

func isTestFailure(output string) bool {
	failureMarkers := []string{
		"Java Maven 单测执行失败",
		"BUILD FAILURE",
		"COMPILATION ERROR",
		"There are test failures",
	}
	for _, marker := range failureMarkers {
		if strings.Contains(output, marker) {
			return true
		}
	}

	nonZeroResultPatterns := []string{
		`Failures:\s*[1-9]\d*`,
		`Errors:\s*[1-9]\d*`,
	}
	for _, pattern := range nonZeroResultPatterns {
		if regexp.MustCompile(pattern).MatchString(output) {
			return true
		}
	}

	return false
}

func formatTestOutputForConsole(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}

	lines := strings.Split(output, "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(kept) > 0 && kept[len(kept)-1] != "" {
				kept = append(kept, "")
			}
			continue
		}
		if shouldDropNoisyTestLine(trimmed) {
			continue
		}
		kept = append(kept, line)
	}

	text := strings.TrimSpace(strings.Join(kept, "\n"))
	if len(text) <= 8000 {
		return text
	}
	return text[:2500] +
		fmt.Sprintf("\n\n[Workflow][LogTrim] 测试日志过长，省略中间部分。原始长度=%d。\n\n", len(text)) +
		text[len(text)-5000:]
}

func shouldDropNoisyTestLine(line string) bool {
	noisyMarkers := []string{
		"zss-worker",
		"ShutdownHook",
		"tellShutdown",
		"DynamicLettuceConnectionFactory",
		"receive offline command",
		"was destroying",
		"Socket closed",
		"attempt to destroy",
		"destroy success",
		"ZSS ShutdownHook success",
		"Shutting down ExecutorService",
		"DefaultModuleContext",
		"DefaultTransportManager",
		"ChannelManager",
		"/data/applogs/cat/",
		"Load registry store file",
		"AbstractDirtiesContextTestExecutionListener",
		"DependencyInjectionTestExecutionListener",
	}
	for _, marker := range noisyMarkers {
		if strings.Contains(line, marker) {
			return true
		}
	}
	return false
}

func mavenTestCommand(runArgs javaMavenRunArgs) string {
	return fmt.Sprintf("mvn test -Dtest=%s#%s -pl %s -am -s ${MAVEN_SETTINGS_PATH:-/tmp/local-maven-settings.xml} -DfailIfNoTests=false",
		runArgs.TestClass,
		runArgs.TestMethod,
		runArgs.Module,
	)
}

func stepStatus(success bool) string {
	if success {
		return StatusSuccess
	}
	return StatusFailed
}

func parseJavaTestTarget(prompt string) javaTestTarget {
	target := javaTestTarget{}
	target.ProjectPath = firstAnchoredField(prompt, []string{"强制项目路径", "最终项目路径", "项目路径", "代码地址", "projectPath"}, `(/[^\s，,。；;]+)`)
	if target.ProjectPath == "" {
		target.ProjectPath = firstRegexGroup(prompt, `(/[^\s，,。；;]+)`)
	}

	target.TargetClass = firstAnchoredField(prompt, []string{"强制目标类", "最终目标类", "目标类", "接口类", "测试类", "testClass"}, `([A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*(?:#[A-Za-z_]\w*)?)`)
	if target.TargetClass == "" {
		target.TargetClass = firstRegexGroup(prompt, `([A-Za-z_]\w*(?:\.[A-Za-z_]\w*){2,}(?:#[A-Za-z_]\w*)?)`)
	}
	if strings.Contains(target.TargetClass, "#") {
		parts := strings.SplitN(target.TargetClass, "#", 2)
		target.TargetClass = parts[0]
		target.TargetMethod = parts[1]
	}

	target.TargetMethod = firstNonEmpty(target.TargetMethod,
		firstAnchoredField(prompt, []string{"强制目标方法", "最终目标方法", "目标方法", "目标接口", "测试方法", "接口方法", "testMethod"}, `([A-Za-z_]\w*)`),
		firstRegexGroup(prompt, `(?:下面的|下的)\s*([A-Za-z_]\w*)`),
	)
	target.Module = firstAnchoredField(prompt, []string{"模块", "module"}, `([A-Za-z0-9_.-]+)`)
	return target
}

func IsJavaTestIntent(prompt string) bool {
	keywords := []string{
		"单测", "单元测试", "跑测试", "运行测试", "测试类", "测试方法",
		"mvn test", "maven test", "testclass", "testmethod", "tests run", "build success",
	}
	lower := strings.ToLower(prompt)
	for _, keyword := range keywords {
		if strings.Contains(lower, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

func firstRegexGroup(text, pattern string) string {
	re := regexp.MustCompile(pattern)
	match := re.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	return strings.TrimSpace(match[1])
}

func firstAnchoredField(text string, labels []string, valuePattern string) string {
	for _, label := range labels {
		pattern := fmt.Sprintf(`(?m)^\s*%s\s*[:：]\s*%s`, regexp.QuoteMeta(label), valuePattern)
		if value := firstRegexGroup(text, pattern); value != "" {
			return value
		}
	}
	return ""
}

func filterToolDefinitions(defs []schema.ToolDefinition, names ...string) []schema.ToolDefinition {
	allowed := map[string]bool{}
	for _, name := range names {
		allowed[name] = true
	}
	filtered := make([]schema.ToolDefinition, 0, len(names))
	for _, def := range defs {
		if allowed[def.Name] {
			filtered = append(filtered, def)
		}
	}
	return filtered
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

func classNameFromTestFile(testFile string) string {
	if testFile == "" {
		return ""
	}
	base := filepath.Base(testFile)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func inferModuleFromTestFile(projectPath, testFile string) string {
	if projectPath == "" || testFile == "" {
		return ""
	}
	rel, err := filepath.Rel(projectPath, testFile)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) > 0 && parts[0] != "src" {
		return parts[0]
	}
	return ""
}

const javaUnitTestGenerationPrompt = `You are a Java unit test generation step inside a deterministic harness workflow.

You must call write_test_code exactly once.

Rules:
- Use the collect_code_context JSON to choose the test file and write mode.
- If suggestedTestLocation.testFile is present, use it.
- If existingTests are present, prefer append_method or replace_method.
- If no existing test class is suitable, use create_class with a full Java test class.
- Always provide testClass and testMethod in the tool arguments so the workflow can run the generated test.
- The generated test must log the target interface return value as a JSON string with this exact marker.
- If the test class uses @Slf4j, prefer:
  log.info("TEST_HARNESS_AGENT_INTERFACE_RESULT={}", JSON.toJSONString(result));
- If JSON is not already imported, add:
  import com.alibaba.fastjson.JSON;
- If the generated code uses Assert.assertXXX(...), add:
  import org.junit.Assert;
- If the target method returns void, log:
  log.info("TEST_HARNESS_AGENT_INTERFACE_RESULT=void");
- If @Slf4j/log is not available, add @Slf4j to the test class instead of using System.out.println.
- Do not add database verification code unless the user explicitly asks for it in the unit test itself. Result checking is handled by a separate check workflow after the test passes.
- Do not call Maven tests. The workflow will run java_maven_unit_test after write_test_code succeeds.
- Do not only explain code in prose. The only required action is write_test_code.`
