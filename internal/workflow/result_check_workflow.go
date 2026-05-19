package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"go-tiny-claw/internal/provider"
	"go-tiny-claw/internal/resultmarker"
	"go-tiny-claw/internal/schema"
	"go-tiny-claw/internal/tools"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const checkPromptOutputLimit = 12000
const defaultDBCheckRepairAttempts = 5
const defaultDBCheckGenerateAttempts = 2
const defaultDBCheckReadOnlyCorrectionAttempts = 2

type ResultCheckWorkflow struct {
	provider            provider.LLMProvider
	checkRepairProvider provider.LLMProvider
	registry            tools.Registry
	systemPrompt        string
	allowedRoots        []string
}

type checkModelResponse struct {
	Status      string   `json:"status"`
	Passed      bool     `json:"passed"`
	Summary     string   `json:"summary"`
	Differences []string `json:"differences"`
}

func NewResultCheckWorkflow(p provider.LLMProvider, checkRepairProvider provider.LLMProvider, registry tools.Registry, systemPrompt string, allowedRoots []string) *ResultCheckWorkflow {
	if checkRepairProvider == nil {
		checkRepairProvider = p
	}
	return &ResultCheckWorkflow{
		provider:            p,
		checkRepairProvider: checkRepairProvider,
		registry:            registry,
		systemPrompt:        strings.TrimSpace(systemPrompt),
		allowedRoots:        allowedRoots,
	}
}

func (w *ResultCheckWorkflow) Name() string {
	return "result_check_workflow"
}

func (w *ResultCheckWorkflow) Run(ctx context.Context, prompt string, testResult *Result) (*CheckResult, error) {
	docPath := ExtractExpectedDocPath(prompt)
	docContent := ""
	if docPath != "" {
		content, err := w.readExpectedDoc(docPath)
		if err != nil {
			return &CheckResult{
				Enabled:         true,
				Mode:            "document_db",
				ExpectedDocPath: docPath,
				Status:          StatusError,
				Summary:         err.Error(),
			}, err
		}
		docContent = content
	}

	dbCheck, err := w.runDBFallbackCheck(ctx, prompt, testResult, docPath, docContent)
	if err != nil {
		return dbCheck, err
	}
	if docPath == "" {
		return dbCheck, nil
	}
	if dbCheck == nil {
		return &CheckResult{
			Enabled:         true,
			Mode:            "document_db",
			ExpectedDocPath: docPath,
			Status:          "needs_data",
			Summary:         "数据库查询校验未返回结果，无法与目标文档比对。",
		}, nil
	}
	dbCheck.Mode = "document_db"
	dbCheck.ExpectedDocPath = docPath
	if !dbCheck.Passed || dbCheck.Status != "passed" {
		dbCheck.Summary = "数据库查询校验未通过，无法继续与目标文档比对: " + dbCheck.Summary
		return dbCheck, nil
	}

	resp, err := w.provider.Generate(ctx, []schema.Message{
		{
			Role:    schema.RoleSystem,
			Content: w.checkSystemPrompt(),
		},
		{
			Role: schema.RoleUser,
			Content: fmt.Sprintf(`用户原始需求：
%s

目标文档路径：
%s

目标文档内容：
%s

单测执行产物：
%s

本次 WorkflowContext：
%s

数据库实际查询结果：
%s

请比较“目标文档”和“数据库实际查询结果”是否一致。`, prompt, docPath, docContent, summarizeTestResultForCheck(testResult), workflowContextPromptText(testResult), strings.Join(dbCheck.DBResults, "\n")),
		},
	}, nil)
	if err != nil {
		dbCheck.Status = StatusError
		dbCheck.Summary = "Check 模型生成失败: " + err.Error()
		return dbCheck, err
	}

	parsed, parseErr := parseCheckModelResponse(resp.Content)
	if parseErr != nil {
		dbCheck.Status = "needs_review"
		dbCheck.Passed = false
		dbCheck.Summary = "Check 模型未返回合法 JSON，请人工查看 rawOutput。"
		dbCheck.RawOutput = resp.Content
		return dbCheck, nil
	}

	dbCheck.Status = firstNonEmpty(parsed.Status, statusFromPassed(parsed.Passed))
	dbCheck.Passed = parsed.Passed
	dbCheck.Summary = parsed.Summary
	dbCheck.Differences = parsed.Differences
	dbCheck.RawOutput = resp.Content
	return dbCheck, nil
}

func (w *ResultCheckWorkflow) runDBFallbackCheck(ctx context.Context, prompt string, testResult *Result, docPath string, docContent string) (*CheckResult, error) {
	check := &CheckResult{
		Enabled:         true,
		Mode:            "db_fallback",
		ExpectedDocPath: docPath,
	}
	if testResult == nil || testResult.Test == nil {
		check.Status = "needs_data"
		check.Summary = "缺少单测产物，无法执行数据库查询校验。"
		return check, nil
	}
	if len(testResult.DBVerifyResults) > 0 {
		check.Status = "passed"
		check.Passed = true
		check.Summary = "已使用单测日志中的数据库验证结果作为校验依据。"
		check.DBResults = testResult.DBVerifyResults
		check.RawOutput = strings.Join(testResult.DBVerifyResults, "\n")
		return check, nil
	}
	if w.registry == nil {
		check.Status = "needs_data"
		check.Summary = "Check workflow 未挂载工具，无法查询数据库。"
		return check, nil
	}

	fmt.Println("[Check] 启动数据库查询校验。")
	collectOutput, err := w.collectDBFallbackContext(ctx, testResult, docContent)
	if err != nil {
		check.Status = "needs_data"
		check.Summary = "数据库兜底校验上下文收集失败: " + err.Error()
		return check, nil
	}

	writeArgs, err := w.generateDBFallbackTest(ctx, prompt, testResult, collectOutput, docPath, docContent)
	if err != nil {
		check.Status = "needs_data"
		check.Summary = err.Error()
		return check, nil
	}

	runOutput, writeArgs, err := w.runDBFallbackTestWithSelfRepair(ctx, prompt, testResult, collectOutput, docPath, docContent, writeArgs)
	_ = writeArgs
	if err != nil {
		check.Status = StatusError
		check.Summary = err.Error()
		return check, err
	}

	dbResults := resultmarker.ExtractDBVerify(runOutput)
	check.DBResults = dbResults
	check.RawOutput = formatTestOutputForConsole(runOutput)
	if isTestFailure(runOutput) {
		check.Status = "failed"
		check.Summary = "数据库查询校验测试执行失败，未完成目标文档比对。请查看 rawOutput 中的 Failure Key Lines。"
		check.Differences = []string{formatTestOutputForConsole(runOutput)}
		return check, nil
	}
	if len(dbResults) == 0 {
		check.Status = "needs_data"
		check.Summary = "数据库查询校验已运行，但没有捕获到 TEST_HARNESS_AGENT_DB_VERIFY_RESULT=。"
		return check, nil
	}

	check.Status = "passed"
	check.Passed = true
	check.Summary = "数据库查询校验通过，已捕获操作后表数据。"
	check.Differences = nil
	return check, nil
}

func (w *ResultCheckWorkflow) collectDBFallbackContext(ctx context.Context, testResult *Result, docContent string) (string, error) {
	targetClass := firstNonEmpty(testResult.Target["targetClass"], testResult.Test.TestClass)
	targetMethod := firstNonEmpty(testResult.Target["targetMethod"], testResult.Test.TestMethod)
	args, _ := json.Marshal(map[string]interface{}{
		"projectPath":    testResult.Test.ProjectPath,
		"targetClass":    targetClass,
		"targetMethod":   targetMethod,
		"module":         testResult.Test.Module,
		"expectedTables": extractDocTableHints(docContent),
	})
	result := w.registry.Execute(ctx, schema.ToolCall{
		ID:        "check_collect_db_fallback_context",
		Name:      "collect_code_context",
		Arguments: args,
	})
	if result.IsError {
		return "", fmt.Errorf("%s", result.Output)
	}
	return result.Output, nil
}

func (w *ResultCheckWorkflow) generateDBFallbackTest(ctx context.Context, prompt string, testResult *Result, collectOutput string, docPath string, docContent string) (writeTestCodeToolArgs, error) {
	fallbackMethod := testResult.Test.TestMethod + "DbFallbackCheck"
	var validationFeedback string
	for attempt := 1; attempt <= defaultDBCheckGenerateAttempts; attempt++ {
		if attempt > 1 {
			fmt.Printf("[Check] 数据库兜底校验生成重试 (%d/%d)\n", attempt, defaultDBCheckGenerateAttempts)
		}
		resp, err := w.provider.Generate(ctx, []schema.Message{
			{
				Role:    schema.RoleSystem,
				Content: w.dbFallbackSystemPrompt(),
			},
			{
				Role:    schema.RoleUser,
				Content: w.dbFallbackGenerateUserPrompt(prompt, testResult, collectOutput, docPath, docContent, fallbackMethod, validationFeedback),
			},
		}, filterToolDefinitions(w.registry.GetAvailableTools(), "write_test_code"))
		if err != nil {
			if !isRetryableModelError(err) || attempt == defaultDBCheckGenerateAttempts {
				return writeTestCodeToolArgs{}, fmt.Errorf("数据库兜底校验生成失败: %w", err)
			}
			continue
		}
		if len(resp.ToolCalls) == 0 {
			return writeTestCodeToolArgs{}, fmt.Errorf("数据库兜底校验无法生成：模型没有调用 write_test_code。模型输出: %s", resp.Content)
		}

		writeCall := resp.ToolCalls[0]
		if writeCall.Name != "write_test_code" {
			return writeTestCodeToolArgs{}, fmt.Errorf("数据库兜底校验生成失败：模型调用了非预期工具 %s", writeCall.Name)
		}

		var writeArgs writeTestCodeToolArgs
		if err := json.Unmarshal(writeCall.Arguments, &writeArgs); err != nil {
			return writeTestCodeToolArgs{}, fmt.Errorf("解析数据库兜底校验写入参数失败: %w", err)
		}
		if !strings.Contains(writeArgs.Code, resultmarker.DBVerifyMarker) {
			return writeTestCodeToolArgs{}, fmt.Errorf("数据库兜底校验生成失败：生成的测试代码没有输出 %s", resultmarker.DBVerifyMarker)
		}
		if err := validateDBFallbackReadOnlyCode(writeArgs.Code, testResult); err != nil {
			validationFeedback = err.Error()
			if attempt == defaultDBCheckGenerateAttempts {
				return writeTestCodeToolArgs{}, fmt.Errorf("数据库兜底校验生成失败：%w", err)
			}
			continue
		}
		if err := validateDBFallbackCompileGuardrails(writeArgs.Code); err != nil {
			validationFeedback = err.Error()
			if attempt == defaultDBCheckGenerateAttempts {
				return writeTestCodeToolArgs{}, fmt.Errorf("数据库兜底校验生成失败：%w", err)
			}
			continue
		}

		normalizeDBFallbackWriteArgs(&writeArgs, fallbackMethod)
		writeCall.Arguments, _ = json.Marshal(writeArgs)

		result := w.registry.Execute(ctx, writeCall)
		if result.IsError && strings.Contains(result.Output, "测试方法已存在") {
			writeArgs.Mode = "replace_method"
			writeCall.Arguments, _ = json.Marshal(writeArgs)
			result = w.registry.Execute(ctx, writeCall)
		}
		if result.IsError {
			return writeTestCodeToolArgs{}, fmt.Errorf("写入数据库兜底校验测试失败: %s", result.Output)
		}
		fmt.Println(result.Output)
		return writeArgs, nil
	}
	return writeTestCodeToolArgs{}, fmt.Errorf("数据库兜底校验生成失败：超过最大重试次数")
}

func (w *ResultCheckWorkflow) dbFallbackGenerateUserPrompt(prompt string, testResult *Result, collectOutput string, docPath string, docContent string, fallbackMethod string, validationFeedback string) string {
	feedback := ""
	if strings.TrimSpace(validationFeedback) != "" {
		feedback = "\n\n上一版生成结果被拒绝，原因：\n" + validationFeedback + "\n请重新生成一个只读数据库查询校验方法。"
	}
	return fmt.Sprintf(`用户原始需求：
%s

单测执行产物：
%s

本次 WorkflowContext（上一阶段真实执行事实，DB Check 必须优先使用这里的接口返回与 queryHints 定位数据）：
%s

目标文档/目标数据表要求：
%s

collect_code_context 返回结果：
%s

请生成一个数据库兜底校验测试方法。
建议测试方法名：%s

重要边界：
- 这是第二阶段 check。上一阶段接口单测已经执行过业务保存/修改动作。
- 这个方法只能读取数据库中“上一阶段已经写入/修改过的数据”。
- 必须优先使用 WorkflowContext.queryHints 或 WorkflowContext.interfaceResults 中的 id/externalCode/code/flowCode/name 等真实值构造查询条件；只有上下文没有可用唯一值时，才允许使用 id DESC 最新记录兜底。
- 如果 WorkflowContext.testCode 里存在 req.setXxx("...")，DB Check 必须复用同一个值查询；禁止在 Check 里重新生成另一个 code/externalCode/rightCode。
- 如果目标文档中写了目标数据表、表名、字段名或期望数据，以目标文档为最高优先级；禁止改查成其他业务表。
- 禁止再次调用目标接口、GatewayService、ApplicationService 或任何 save/update/insert/delete/remove/create 方法。
- 如果上一阶段请求里使用了 externalCode/code/id/flowCode/name 等唯一值，请用这些值构造 Mapper 查询条件。
- 如果上一阶段使用了动态时间戳，请优先使用接口返回结果、固定字段组合、前缀匹配加最新记录排序来定位上一阶段数据，不要重新保存一条新数据。
- 不要使用 Assert 或任何断言；DB check 只负责查询并输出数据库实际结果。
- 推荐使用 tk.mybatis.mapper.entity.Example 按 id DESC 查询最新一条记录，并输出查询结果。
- 记得注入目标 Mapper：如果测试类没有对应 Mapper 字段，需要新增 @Autowired private XxxMapper xxxMapper;。
- 推荐模板：
  @Autowired
  private XxxMapper xxxMapper;

  @Test
  public void xxxDbFallbackCheck() {
      Example example = new Example(XxxEntity.class);
      example.setOrderByClause("id DESC");
      List<XxxEntity> records = xxxMapper.selectByExample(example);
      if (records != null && !records.isEmpty()) {
          log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", JSON.toJSONString(records.get(0)));
      } else {
          log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT=null");
      }
  }
- 如果测试类缺少 import，请补齐：org.springframework.beans.factory.annotation.Autowired、tk.mybatis.mapper.entity.Example、java.util.List、com.alibaba.fastjson.JSON。

必须调用 write_test_code 工具。%s`, prompt, summarizeTestResultForDBPrompt(testResult), workflowContextPromptText(testResult), formatExpectedDocForDBPrompt(docPath, docContent), sanitizeDBFallbackPromptText(collectOutput, testResult), fallbackMethod, feedback)
}

func validateDBFallbackReadOnlyCode(code string, testResult *Result) error {
	lowerCode := strings.ToLower(code)
	targetMethod := ""
	if testResult != nil {
		targetMethod = strings.TrimSpace(testResult.Target["targetMethod"])
	}
	if targetMethod != "" {
		targetCallPattern := regexp.MustCompile(`\.\s*` + regexp.QuoteMeta(targetMethod) + `\s*\(`)
		if targetCallPattern.MatchString(code) {
			return fmt.Errorf("DB check 必须只读查询，不能再次调用目标接口方法 %s", targetMethod)
		}
	}

	forbiddenWritePatterns := []string{
		`.insert(`,
		`.insertselective(`,
		`.update(`,
		`.updateby`,
		`.delete(`,
		`.deleteby`,
		`.save(`,
		`.remove(`,
	}
	for _, pattern := range forbiddenWritePatterns {
		if strings.Contains(lowerCode, pattern) {
			return fmt.Errorf("DB check 必须只读查询，不能包含写操作调用 %s", pattern)
		}
	}
	return nil
}

func validateDBFallbackCompileGuardrails(code string) error {
	if strings.Contains(code, "Assert.") || strings.Contains(code, "import org.junit.Assert;") {
		return fmt.Errorf("DB check 不需要 Assert；请移除断言，只查询并输出 %s", resultmarker.DBVerifyMarker)
	}
	return nil
}

func formatExpectedDocForDBPrompt(docPath string, docContent string) string {
	docPath = strings.TrimSpace(docPath)
	docContent = strings.TrimSpace(docContent)
	if docPath == "" && docContent == "" {
		return "用户未提供目标文档。只能根据接口单测产物和代码上下文做数据库查询校验。"
	}
	tableHints := extractDocTableHints(docContent)
	parts := []string{}
	if docPath != "" {
		parts = append(parts, "目标文档路径："+docPath)
	}
	if len(tableHints) > 0 {
		parts = append(parts, "文档中识别到的候选目标表："+strings.Join(tableHints, ", "))
	}
	if docContent != "" {
		parts = append(parts, "目标文档内容：\n"+truncateForPrompt(docContent, 6000))
	}
	return strings.Join(parts, "\n\n")
}

func extractDocTableHints(content string) []string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}

	seen := map[string]bool{}
	var hints []string
	add := func(value string) {
		value = strings.Trim(value, "`'\" ，,。；;：:")
		if value == "" {
			return
		}
		lower := strings.ToLower(value)
		if seen[lower] {
			return
		}
		seen[lower] = true
		hints = append(hints, value)
	}

	labelPattern := regexp.MustCompile(`(?i)(?:目标数据表|数据表|目标表|表名|table)\s*(?:是|为|:|：)?\s*[` + "`" + `'\"]?([A-Za-z][A-Za-z0-9_]{2,})`)
	for _, match := range labelPattern.FindAllStringSubmatch(content, -1) {
		add(match[1])
	}

	snakePattern := regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]*_[A-Za-z0-9_]*\b`)
	for _, match := range snakePattern.FindAllString(content, -1) {
		add(match)
	}

	if len(hints) > 20 {
		return hints[:20]
	}
	return hints
}

func truncateForPrompt(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit] + fmt.Sprintf("\n...[已截断，原始长度=%d]...", len(value))
}

func normalizeDBFallbackWriteArgs(writeArgs *writeTestCodeToolArgs, fallbackMethod string) {
	if writeArgs == nil {
		return
	}
	if strings.TrimSpace(writeArgs.TestMethod) == "" {
		writeArgs.TestMethod = fallbackMethod
	}
	if strings.TrimSpace(writeArgs.Mode) == "" || strings.TrimSpace(writeArgs.Mode) == "replace_method" {
		writeArgs.Mode = "append_method"
	}
}

func (w *ResultCheckWorkflow) runDBFallbackTest(ctx context.Context, testResult *Result, writeArgs writeTestCodeToolArgs) (string, error) {
	testClass := firstNonEmpty(writeArgs.TestClass, testResult.Test.TestClass)
	testMethod := firstNonEmpty(writeArgs.TestMethod, testResult.Test.TestMethod+"DbFallbackCheck")
	args, _ := json.Marshal(map[string]string{
		"projectPath": testResult.Test.ProjectPath,
		"testClass":   testClass,
		"testMethod":  testMethod,
		"module":      testResult.Test.Module,
	})
	result := w.registry.Execute(ctx, schema.ToolCall{
		ID:        "check_java_maven_db_fallback_test",
		Name:      "java_maven_unit_test",
		Arguments: args,
	})
	if result.IsError {
		return "", fmt.Errorf("数据库兜底校验测试执行失败: %s", result.Output)
	}
	fmt.Println("[Check] 数据库兜底校验测试输出:")
	fmt.Println(formatTestOutputForConsole(result.Output))
	return result.Output, nil
}

func (w *ResultCheckWorkflow) runDBFallbackTestWithSelfRepair(ctx context.Context, prompt string, testResult *Result, collectOutput string, docPath string, docContent string, writeArgs writeTestCodeToolArgs) (string, writeTestCodeToolArgs, error) {
	runOutput, err := w.runDBFallbackTest(ctx, testResult, writeArgs)
	if err == nil && !isTestFailure(runOutput) && len(resultmarker.ExtractDBVerify(runOutput)) > 0 {
		return runOutput, writeArgs, nil
	}

	lastOutput := runOutput
	if err != nil {
		lastOutput = err.Error()
	}
	for attempt := 1; attempt <= defaultDBCheckRepairAttempts; attempt++ {
		fmt.Printf("[Check] 数据库查询校验失败，开始自修复 (%d/%d)\n", attempt, defaultDBCheckRepairAttempts)
		repairedArgs, repairErr := w.repairDBFallbackTest(ctx, prompt, testResult, collectOutput, docPath, docContent, writeArgs, lastOutput, attempt)
		if repairErr != nil {
			return lastOutput, writeArgs, repairErr
		}
		writeArgs = repairedArgs

		runOutput, err = w.runDBFallbackTest(ctx, testResult, writeArgs)
		if err == nil && !isTestFailure(runOutput) && len(resultmarker.ExtractDBVerify(runOutput)) > 0 {
			fmt.Printf("[Check] 数据库查询校验自修复后通过 (%d/%d)\n", attempt, defaultDBCheckRepairAttempts)
			return runOutput, writeArgs, nil
		}
		lastOutput = runOutput
		if err != nil {
			lastOutput = err.Error()
		}
	}

	return lastOutput, writeArgs, nil
}

func (w *ResultCheckWorkflow) repairDBFallbackTest(ctx context.Context, prompt string, testResult *Result, collectOutput string, docPath string, docContent string, previousArgs writeTestCodeToolArgs, failureLog string, attempt int) (writeTestCodeToolArgs, error) {
	var correctionFeedback string
	for correctionAttempt := 1; correctionAttempt <= defaultDBCheckReadOnlyCorrectionAttempts; correctionAttempt++ {
		if correctionAttempt > 1 {
			fmt.Printf("[Check] 数据库查询校验自修复违反只读规则，重新生成 (%d/%d)\n", correctionAttempt, defaultDBCheckReadOnlyCorrectionAttempts)
		}
		repairProvider := w.dbCheckRepairProvider()
		fmt.Printf("[Check] 数据库查询校验自修复模型: %s\n", repairProvider.Name())
		resp, err := repairProvider.Generate(ctx, []schema.Message{
			{
				Role:    schema.RoleSystem,
				Content: w.dbFallbackRepairSystemPrompt(),
			},
			{
				Role:    schema.RoleUser,
				Content: w.dbFallbackRepairUserPrompt(prompt, testResult, collectOutput, docPath, docContent, previousArgs, failureLog, attempt, correctionFeedback),
			},
		}, filterToolDefinitions(w.registry.GetAvailableTools(), "write_test_code"))
		if err != nil {
			return writeTestCodeToolArgs{}, fmt.Errorf("数据库查询校验自修复生成失败: %w", err)
		}
		if len(resp.ToolCalls) == 0 {
			return writeTestCodeToolArgs{}, fmt.Errorf("数据库查询校验自修复失败：模型没有调用 write_test_code。模型输出: %s", resp.Content)
		}

		writeCall := resp.ToolCalls[0]
		if writeCall.Name != "write_test_code" {
			return writeTestCodeToolArgs{}, fmt.Errorf("数据库查询校验自修复失败：模型调用了非预期工具 %s", writeCall.Name)
		}

		var writeArgs writeTestCodeToolArgs
		if err := json.Unmarshal(writeCall.Arguments, &writeArgs); err != nil {
			return writeTestCodeToolArgs{}, fmt.Errorf("解析数据库查询校验自修复写入参数失败: %w", err)
		}
		if !strings.Contains(writeArgs.Code, resultmarker.DBVerifyMarker) {
			return writeTestCodeToolArgs{}, fmt.Errorf("数据库查询校验自修复失败：生成的测试代码没有输出 %s", resultmarker.DBVerifyMarker)
		}
		if err := validateDBFallbackReadOnlyCode(writeArgs.Code, testResult); err != nil {
			correctionFeedback = err.Error()
			if correctionAttempt == defaultDBCheckReadOnlyCorrectionAttempts {
				return writeTestCodeToolArgs{}, fmt.Errorf("数据库查询校验自修复失败：%w", err)
			}
			continue
		}
		if err := validateDBFallbackCompileGuardrails(writeArgs.Code); err != nil {
			correctionFeedback = err.Error()
			if correctionAttempt == defaultDBCheckReadOnlyCorrectionAttempts {
				return writeTestCodeToolArgs{}, fmt.Errorf("数据库查询校验自修复失败：%w", err)
			}
			continue
		}

		fillDBFallbackRepairWriteArgs(&writeArgs, previousArgs)
		writeCall.Arguments, _ = json.Marshal(writeArgs)
		result := w.registry.Execute(ctx, writeCall)
		if result.IsError && strings.Contains(result.Output, "未找到测试方法") {
			writeArgs.Mode = "append_method"
			writeCall.Arguments, _ = json.Marshal(writeArgs)
			result = w.registry.Execute(ctx, writeCall)
		}
		if result.IsError && strings.Contains(result.Output, "测试方法已存在") {
			writeArgs.Mode = "replace_method"
			writeCall.Arguments, _ = json.Marshal(writeArgs)
			result = w.registry.Execute(ctx, writeCall)
		}
		if result.IsError {
			return writeTestCodeToolArgs{}, fmt.Errorf("写入数据库查询校验自修复代码失败: %s", result.Output)
		}
		fmt.Println(result.Output)
		return writeArgs, nil
	}
	return writeTestCodeToolArgs{}, fmt.Errorf("数据库查询校验自修复失败：超过只读纠偏最大次数")
}

func (w *ResultCheckWorkflow) dbCheckRepairProvider() provider.LLMProvider {
	if w.checkRepairProvider != nil {
		return w.checkRepairProvider
	}
	return w.provider
}

func (w *ResultCheckWorkflow) dbFallbackRepairUserPrompt(prompt string, testResult *Result, collectOutput string, docPath string, docContent string, previousArgs writeTestCodeToolArgs, failureLog string, attempt int, correctionFeedback string) string {
	feedback := ""
	if strings.TrimSpace(correctionFeedback) != "" {
		feedback = "\n\n上一版自修复代码被本地规则拒绝，原因：\n" + correctionFeedback + "\n请重新生成：只允许 Mapper/具体 XxxExample 查询上一阶段数据，禁止调用目标接口或任何写操作；不要使用 Assert 或任何断言，只输出数据库查询日志。"
	}
	return fmt.Sprintf(`用户原始需求：
%s

单测执行产物：
%s

目标文档/目标数据表要求：
%s

collect_code_context 返回结果：
%s

上一版 DB check 写入参数：
%s

DB check 失败日志：
%s

本次 WorkflowContext（上一阶段真实执行事实，修复时必须优先使用这里的接口返回与 queryHints 定位数据）：
%s

修复轮次：%d/%d

请修复数据库查询校验测试方法，并调用 write_test_code 工具写回。%s`, prompt, summarizeTestResultForDBPrompt(testResult), formatExpectedDocForDBPrompt(docPath, docContent), sanitizeDBFallbackPromptText(collectOutput, testResult), mustJSON(sanitizeDBFallbackPreviousArgs(previousArgs, testResult)), sanitizeDBFallbackPromptText(truncateCheckRepairLog(failureLog), testResult), workflowContextPromptText(testResult), attempt, defaultDBCheckRepairAttempts, feedback)
}

func fillDBFallbackRepairWriteArgs(writeArgs *writeTestCodeToolArgs, previous writeTestCodeToolArgs) {
	if strings.TrimSpace(writeArgs.ProjectPath) == "" {
		writeArgs.ProjectPath = previous.ProjectPath
	}
	if strings.TrimSpace(writeArgs.TestFile) == "" {
		writeArgs.TestFile = previous.TestFile
	}
	if strings.TrimSpace(writeArgs.TestClass) == "" {
		writeArgs.TestClass = previous.TestClass
	}
	if strings.TrimSpace(writeArgs.TestMethod) == "" {
		writeArgs.TestMethod = previous.TestMethod
	}
	if strings.TrimSpace(writeArgs.Mode) == "" {
		writeArgs.Mode = "replace_method"
	}
}

func (w *ResultCheckWorkflow) dbFallbackRepairSystemPrompt() string {
	base := `你是 TestHarness Agent 的数据库查询校验自修复步骤。

目标：
修复已经写入的 DB check 测试方法，让它可以编译、运行，并输出数据库实际查询结果。

你必须调用 write_test_code exactly once。

规则：
1. 优先使用 replace_method 修复上一版 DB check 方法。
2. 不要修改业务主流程代码。
3. 不要调用 Codex，不要要求用户补充信息。
4. 根据失败日志修复 import、Mapper 注入、Example 类型、字段名、查询条件或 JSON 输出。
5. 仍然必须通过 Mapper 查询数据库，不要使用 JdbcTemplate。
6. 如果用户提供了目标文档，并且文档中写了目标数据表、表名、字段名或期望数据，必须以目标文档为最高优先级选择 Mapper/实体/查询字段。
7. 禁止因为接口实现里出现了其他表，就改查其他业务表；如果文档目标表和代码猜测表冲突，以文档目标表为准。
8. 这是第二阶段 check，只允许查询上一阶段接口单测已经写入/修改过的数据。
9. 禁止再次调用目标接口、GatewayService、ApplicationService 或任何 save/update/insert/delete/remove/create 方法。
10. 必须优先使用 WorkflowContext.queryHints 或 WorkflowContext.interfaceResults 中的 id/externalCode/code/flowCode/name 等真实值定位上一阶段数据。
11. 如果 WorkflowContext.testCode 里存在 req.setXxx("...")，必须复用同一个值查询；禁止在修复后的 DB Check 里重新生成另一个 code/externalCode/rightCode。
12. 如果上一阶段使用了动态时间戳，优先用接口返回结果、固定字段组合、前缀匹配加最新记录排序定位数据，不要重新保存。
13. 不要使用 Assert 或任何断言；DB check 只负责查询并输出数据库实际结果。
14. 推荐使用 tk.mybatis.mapper.entity.Example 按 id DESC 查询最新一条记录。
15. 记得注入目标 Mapper：如果测试类没有对应 Mapper 字段，需要新增 @Autowired private XxxMapper xxxMapper;。
16. 成功路径必须输出：
   log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", JSON.toJSONString(recordOrRecords));
17. 如果上下文不足，尽量使用目标文档表名、已有测试方法中的唯一参数和 collect_code_context.snippets.mappers 推断；不要编造明显不存在的类型或字段。`
	if w.systemPrompt == "" {
		return base
	}
	return base + "\n\nProject-specific rules from config:\n" + w.systemPrompt
}

func mustJSON(value interface{}) string {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(data)
}

func truncateCheckRepairLog(logText string) string {
	logText = strings.TrimSpace(logText)
	if len(logText) <= 16000 {
		return logText
	}
	return logText[len(logText)-16000:]
}

func isRetryableModelError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "timeout") ||
		strings.Contains(text, "deadline exceeded") ||
		strings.Contains(text, "connection reset") ||
		strings.Contains(text, "temporary") ||
		strings.Contains(text, "502") ||
		strings.Contains(text, "503") ||
		strings.Contains(text, "504")
}

func (w *ResultCheckWorkflow) dbFallbackSystemPrompt() string {
	base := `你是 TestHarness Agent 的数据库兜底校验步骤。

目标：
为刚刚通过的接口单测补充一个“数据库查询校验测试方法”，查询接口操作后的表数据，并判断保存/修改后的数据是否与本次测试请求参数一致。无论用户是否提供目标文档，Check 阶段都必须先拿到数据库实际数据。

你必须调用 write_test_code exactly once。

规则：
1. 只在已有测试类中追加一个新的兜底校验方法，不要创建无关测试类。
2. mode 必须使用 append_method，除非 collect_code_context.existingTests 已经明确存在同名兜底校验方法。
3. 优先复用已有测试方法中的请求参数，尤其是 externalCode、code、id、flowCode、name 等能唯一定位数据的字段。
4. 如果用户提供了目标文档，并且文档中写了目标数据表、表名、字段名或期望数据，必须以目标文档为最高优先级选择 Mapper/实体/查询字段。
5. 禁止因为接口实现里出现了其他表，就改查其他业务表；如果文档目标表和代码猜测表冲突，以文档目标表为准。
6. 必须通过项目已有 MyBatis Mapper 查询数据库，优先使用与目标文档表名匹配的 Mapper，其次才使用 collect_code_context.snippets.mappers 中其他 Mapper。
7. 优先使用 tk.mybatis.mapper.entity.Example 构造查询条件；推荐按 id DESC 查询最新一条记录。如果已有 Mapper 有明确可用的自定义查询方法，也可以复用。
8. 查询到记录后不要断言；只需要把查询结果原样输出到 DB marker，是否符合目标文档由后续 Check 比对判断。
9. 这是第二阶段 check，只允许查询上一阶段接口单测已经写入/修改过的数据。
10. 禁止再次调用目标接口、GatewayService、ApplicationService 或任何 save/update/insert/delete/remove/create 方法。
11. 必须优先使用 WorkflowContext.queryHints 或 WorkflowContext.interfaceResults 中的 id/externalCode/code/flowCode/name 等真实值定位上一阶段数据。
12. 如果 WorkflowContext.testCode 里存在 req.setXxx("...")，必须复用同一个值查询；禁止在 Check 里重新生成另一个 code/externalCode/rightCode。
13. 如果上一阶段使用了动态时间戳，优先用接口返回结果、固定字段组合、前缀匹配加最新记录排序定位数据，不要重新保存。
14. 不要使用 JdbcTemplate。
15. 不要编造 Mapper、实体、Example、字段或查询条件；如果上下文不足以可靠查询，不要写无法编译的代码。
16. 不要使用 Assert 或任何断言；DB check 只负责查询并输出数据库实际结果。
17. 记得注入目标 Mapper：如果测试类没有对应 Mapper 字段，需要新增 @Autowired private XxxMapper xxxMapper;。
18. 推荐模板：
   @Autowired
   private XxxMapper xxxMapper;

   @Test
   public void xxxDbFallbackCheck() {
       Example example = new Example(XxxEntity.class);
       example.setOrderByClause("id DESC");
       List<XxxEntity> records = xxxMapper.selectByExample(example);
       if (records != null && !records.isEmpty()) {
           log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", JSON.toJSONString(records.get(0)));
       } else {
           log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT=null");
       }
   }
19. 如果测试类缺少 import，请补齐：org.springframework.beans.factory.annotation.Autowired、tk.mybatis.mapper.entity.Example、java.util.List、com.alibaba.fastjson.JSON。
20. 成功路径必须输出：
   log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", JSON.toJSONString(recordOrRecords));
21. 如果需要 JSON，请添加 import com.alibaba.fastjson.JSON;。
22. 不要运行 Maven，workflow 会在写入后自动运行数据库兜底校验测试。`
	if w.systemPrompt == "" {
		return base
	}
	return base + "\n\nProject-specific rules from config:\n" + w.systemPrompt
}

func (w *ResultCheckWorkflow) readExpectedDoc(docPath string) (string, error) {
	absPath, err := filepath.Abs(docPath)
	if err != nil {
		return "", fmt.Errorf("解析目标文档路径失败: %w", err)
	}
	if err := ensureWorkflowAllowedPath(absPath, w.allowedRoots); err != nil {
		return "", err
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return "", fmt.Errorf("读取目标文档失败 %s: %w", absPath, err)
	}
	return strings.TrimSpace(string(data)), nil
}

func (w *ResultCheckWorkflow) checkSystemPrompt() string {
	base := `你是 TestHarness Agent 的结果校验步骤，只负责比较“目标文档”和“数据库实际查询结果”是否一致。

职责边界：
1. 不生成单测代码。
2. 不修复业务代码。
3. 不假装已经查询数据库；必须基于输入中的数据库实际查询结果判断。
4. 目标文档是期望规则，数据库实际查询结果是实际结果。

必须只输出 JSON，不要输出 Markdown：
{
  "status": "passed | failed | needs_data | needs_review",
  "passed": true,
  "summary": "一句话说明结论",
  "differences": ["如有不一致，逐条列出；没有则为空数组"]
}`
	if w.systemPrompt == "" {
		return base
	}
	return base + "\n\nProject-specific rules from config:\n" + w.systemPrompt
}

func ExtractExpectedDocPath(prompt string) string {
	patterns := []string{
		`(?:结果目标|目标文档|校验文档|check文档|check 文档)\s*(?:是|在|:|：)?\s*(/[^\s，,。；;]+?\.(?:md|txt|json))`,
		`(/[^\s，,。；;]+?\.(?:md|txt|json))`,
	}
	for _, pattern := range patterns {
		value := firstRegexGroup(prompt, pattern)
		if value != "" {
			return value
		}
	}
	return ""
}

func summarizeTestResultForCheck(result *Result) string {
	if result == nil {
		return "{}"
	}

	payload := map[string]interface{}{
		"status":           result.Status,
		"message":          result.Message,
		"target":           result.Target,
		"interfaceResults": result.InterfaceResults,
		"dbVerifyResults":  result.DBVerifyResults,
		"test":             result.Test,
		"repair":           result.Repair,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "{}"
	}
	text := string(data)
	if len(text) <= checkPromptOutputLimit {
		return text
	}
	return text[:checkPromptOutputLimit/3] +
		fmt.Sprintf("\n\n[ContextTrim] 单测产物过长，省略中间部分。原始长度=%d。\n\n", len(text)) +
		text[len(text)-(checkPromptOutputLimit*2/3):]
}

func summarizeTestResultForDBPrompt(result *Result) string {
	return sanitizeDBFallbackPromptText(summarizeTestResultForCheck(result), result)
}

func workflowContextPromptText(result *Result) string {
	if result == nil {
		return "暂无本次 workflow 上下文。"
	}
	if result.RunContext != nil {
		return result.RunContext.PromptText()
	}
	return BuildRunContext(result).PromptText()
}

func sanitizeDBFallbackPreviousArgs(args writeTestCodeToolArgs, result *Result) writeTestCodeToolArgs {
	args.Code = sanitizeDBFallbackPromptText(args.Code, result)
	return args
}

func sanitizeDBFallbackPromptText(text string, result *Result) string {
	targetMethod := ""
	if result != nil {
		targetMethod = strings.TrimSpace(result.Target["targetMethod"])
	}
	if targetMethod == "" || strings.TrimSpace(text) == "" {
		return text
	}

	targetCallPattern := regexp.MustCompile(`\.\s*` + regexp.QuoteMeta(targetMethod) + `\s*\(`)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if targetCallPattern.MatchString(line) {
			lines[i] = fmt.Sprintf("[TestHarness] 已省略目标接口调用行：DB check 阶段禁止再次调用 %s，只能读取上一阶段已写入的数据。", targetMethod)
		}
	}
	return strings.Join(lines, "\n")
}

func parseCheckModelResponse(content string) (checkModelResponse, error) {
	content = strings.TrimSpace(content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "{") {
		re := regexp.MustCompile(`(?s)\{.*\}`)
		content = re.FindString(content)
	}

	var parsed checkModelResponse
	if content == "" {
		return parsed, fmt.Errorf("empty check response")
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return parsed, err
	}
	return parsed, nil
}

func statusFromPassed(passed bool) string {
	if passed {
		return "passed"
	}
	return "failed"
}

func ensureWorkflowAllowedPath(path string, allowedRoots []string) error {
	roots := append([]string{}, allowedRoots...)
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err == nil {
			root = absRoot
		}
		if workflowPathInside(path, root) {
			return nil
		}
	}
	return fmt.Errorf("目标文档不在允许范围内: %s", path)
}

func workflowPathInside(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
