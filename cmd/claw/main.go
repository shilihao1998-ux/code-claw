// cmd/claw/main.go
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"go-tiny-claw/internal/config"
	promptcontext "go-tiny-claw/internal/context"
	"go-tiny-claw/internal/engine"
	"go-tiny-claw/internal/provider"
	"go-tiny-claw/internal/repair"
	runrecord "go-tiny-claw/internal/runrecord"
	"go-tiny-claw/internal/tools"
	"go-tiny-claw/internal/tools/base"
	"go-tiny-claw/internal/workflow"
	"io"
	"log"
	"os"
	"strings"
)

const fallbackPrompt = "请说明你想让我处理的任务；如果要生成或运行 Java 单测，请提供项目路径、目标类和目标方法。"

type cliOptions struct {
	Prompt   string
	ChatMode bool
	WebMode  bool
	WebAddr  string
}

type runtimeInfo struct {
	ModelName       string
	RepairName      string
	CheckRepairName string
	LoadedSkills    []promptcontext.Skill
	SkillLoadMode   string
	PrintedStartup  bool
}

func main() {
	workDir, err := os.Getwd()
	if err != nil {
		log.Fatalf("获取当前工作目录失败: %v", err)
	}

	cfg, err := config.Load(workDir)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	llmProvider, err := newLLMProvider(cfg)
	if err != nil {
		log.Fatalf("初始化模型 Provider 失败: %v", err)
	}

	promptBuild := promptcontext.NewPromptComposer(workDir, cfg.Agent.SystemPrompt).BuildWithMetadata()
	systemPrompt := promptBuild.Message.Content

	registry := newDefaultRegistry(workDir, cfg)
	eng := engine.NewAgentEngine(llmProvider, registry, workDir, systemPrompt, false)
	repairProvider := newRepairProvider(cfg, llmProvider, registry)
	checkRepairProvider, err := newCheckRepairLLMProvider(cfg, llmProvider)
	if err != nil {
		log.Fatalf("初始化 Check 修复模型失败: %v", err)
	}
	info := runtimeInfo{
		ModelName:       llmProvider.Name(),
		CheckRepairName: checkRepairProvider.Name(),
		LoadedSkills:    promptBuild.Skills,
		SkillLoadMode:   "全量注入 System Prompt",
	}
	if repairProvider != nil {
		info.RepairName = repairProvider.Name()
	}
	javaUnitTestWorkflow := workflow.NewJavaMavenUnitTestWorkflow(llmProvider, registry, systemPrompt, repairProvider, cfg.Repair.MaxAttempts)
	resultCheckWorkflow := workflow.NewResultCheckWorkflow(llmProvider, checkRepairProvider, registry, systemPrompt, allowedRootsWithWorkDir(workDir, cfg.Project.AllowedRoots))
	testHarnessWorkflow := workflow.NewTestHarnessWorkflow(javaUnitTestWorkflow, resultCheckWorkflow)
	codeImplementationWorkflow := workflow.NewCodeImplementationWorkflow(llmProvider, registry, systemPrompt, cfg.Workflow.Implementation.MaxTurns)
	router := workflow.NewRouter(
		workflow.NewAgentOrchestratorWorkflow(codeImplementationWorkflow, testHarnessWorkflow),
	)

	options, err := userPrompt(cfg.Agent.DefaultPrompt)
	if err != nil {
		log.Fatalf("读取用户输入失败: %v", err)
	}

	printStartupInfo(info)
	if options.WebMode {
		if err := runWeb(context.Background(), workDir, options.WebAddr, info, allowedRootsWithWorkDir(workDir, cfg.Project.AllowedRoots)); err != nil {
			log.Fatalf("Web Console 启动失败: %v", err)
		}
		return
	}
	if options.ChatMode {
		runChat(context.Background(), eng, router, cfg.Agent.DefaultPrompt, info)
		return
	}

	if err := runTask(context.Background(), eng, router, options.Prompt, info); err != nil {
		log.Fatalf("引擎运行崩溃: %v", err)
	}
}

func newLLMProvider(cfg *config.AppConfig) (provider.LLMProvider, error) {
	return newNamedLLMProvider(cfg, cfg.Agent.Provider)
}

func newNamedLLMProvider(cfg *config.AppConfig, name string) (provider.LLMProvider, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "minimax":
		return provider.NewMiniMaxProvider(cfg.MiniMax)
	case "deepseek":
		return provider.NewDeepSeekProvider(cfg.DeepSeek)
	default:
		return nil, fmt.Errorf("未知模型 provider=%q，请使用 minimax 或 deepseek", name)
	}
}

func newDefaultRegistry(workDir string, cfg *config.AppConfig) tools.Registry {
	registry := tools.NewRegistry()
	registry.Register(base.NewReadFileTool(workDir, cfg.Project.AllowedRoots))
	registry.Register(base.NewWriteFileTool(workDir, cfg.Project.AllowedRoots))
	registry.Register(base.NewEditFileTool(workDir, cfg.Project.AllowedRoots))
	registry.Register(base.NewWriteTestCodeTool(workDir, cfg.Project.AllowedRoots))
	registry.Register(base.NewBashTool(workDir))
	registry.Register(base.NewCollectCodeContextTool(workDir, cfg.Project.AllowedRoots))
	registry.Register(base.NewJavaMavenUnitTestTool(workDir, cfg.Maven.Path, cfg.Java.Home, cfg.Maven.SettingsPath, cfg.Maven.LocalRepository, cfg.Logs.Root, cfg.Maven.Offline, cfg.Project.AllowedRoots))
	return registry
}

func newRepairProvider(cfg *config.AppConfig, p provider.LLMProvider, registry tools.Registry) repair.Provider {
	if !cfg.Repair.Enabled || cfg.Repair.MaxAttempts == 0 {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Repair.Provider)) {
	case "", "llm", "brain", "current", "agent":
		return repair.NewLLMRepairProvider(p, registry)
	case "minimax", "deepseek":
		repairLLM, err := newNamedLLMProvider(cfg, cfg.Repair.Provider)
		if err != nil {
			log.Printf("[Repair] 初始化 repair.provider=%q 失败: %v，回退使用当前大脑模型修复。\n", cfg.Repair.Provider, err)
			return repair.NewLLMRepairProvider(p, registry)
		}
		return repair.NewLLMRepairProvider(repairLLM, registry)
	case "codex", "codex-cli":
		return repair.NewCodexCLIRepairProvider(cfg.Codex.Path)
	default:
		log.Printf("[Repair] 未知 repair.provider=%q，回退使用当前大脑模型修复。\n", cfg.Repair.Provider)
		return repair.NewLLMRepairProvider(p, registry)
	}
}

func newCheckRepairLLMProvider(cfg *config.AppConfig, defaultProvider provider.LLMProvider) (provider.LLMProvider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Repair.CheckProvider)) {
	case "", "llm", "brain", "current", "agent":
		return defaultProvider, nil
	case "minimax", "deepseek":
		return newNamedLLMProvider(cfg, cfg.Repair.CheckProvider)
	case "codex", "codex-cli":
		return nil, fmt.Errorf("repair.checkProvider 暂不支持 codex-cli；DB check 自修复需要可调用 write_test_code 工具的 LLM，请使用 current/minimax/deepseek")
	default:
		return nil, fmt.Errorf("未知 repair.checkProvider=%q，请使用 current、minimax 或 deepseek", cfg.Repair.CheckProvider)
	}
}

func allowedRootsWithWorkDir(workDir string, roots []string) []string {
	output := make([]string, 0, len(roots)+1)
	output = append(output, workDir)
	output = append(output, roots...)
	return output
}

func userPrompt(defaultPrompt string) (cliOptions, error) {
	var prompt string
	var promptFile string
	var readStdin bool
	var useDefault bool
	var chatMode bool
	var webMode bool
	var webAddr string

	flag.StringVar(&prompt, "prompt", "", "本次运行的任务描述。")
	flag.StringVar(&promptFile, "prompt-file", "", "从文件读取本次运行的任务描述。")
	flag.BoolVar(&readStdin, "stdin", false, "从标准输入读取本次运行的任务描述，适合粘贴多行 prompt。")
	flag.BoolVar(&useDefault, "default", false, "强制使用 config/app.json 中的 agent.defaultPrompt。")
	flag.BoolVar(&chatMode, "chat", false, "启动终端交互式聊天模式。")
	flag.BoolVar(&webMode, "web", false, "启动浏览器 Web Console。")
	flag.StringVar(&webAddr, "web-addr", "127.0.0.1:18080", "Web Console 监听地址。")
	flag.Parse()

	if webMode {
		return cliOptions{WebMode: true, WebAddr: strings.TrimSpace(webAddr)}, nil
	}

	if chatMode {
		return cliOptions{ChatMode: true}, nil
	}

	if strings.TrimSpace(prompt) != "" {
		return cliOptions{Prompt: strings.TrimSpace(prompt)}, nil
	}

	if strings.TrimSpace(promptFile) != "" {
		data, err := os.ReadFile(promptFile)
		if err != nil {
			return cliOptions{}, err
		}
		return cliOptions{Prompt: strings.TrimSpace(string(data))}, nil
	}

	if flag.NArg() > 0 {
		return cliOptions{Prompt: strings.TrimSpace(strings.Join(flag.Args(), " "))}, nil
	}

	if readStdin || stdinHasData() {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return cliOptions{}, err
		}
		if text := strings.TrimSpace(string(data)); text != "" {
			return cliOptions{Prompt: text}, nil
		}
	}

	if useDefault {
		return cliOptions{Prompt: configuredOrFallbackPrompt(defaultPrompt)}, nil
	}

	return cliOptions{ChatMode: true}, nil
}

func configuredOrFallbackPrompt(defaultPrompt string) string {
	defaultPrompt = strings.TrimSpace(defaultPrompt)
	if defaultPrompt != "" {
		return defaultPrompt
	}
	return fallbackPrompt
}

func stdinHasData() bool {
	stat, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (stat.Mode() & os.ModeCharDevice) == 0
}

func runTask(ctx context.Context, eng *engine.AgentEngine, router *workflow.Router, prompt string, info runtimeInfo) error {
	run, err := runrecord.NewRunRecord(eng.WorkDir)
	if err != nil {
		return fmt.Errorf("创建 RunRecord 失败: %w", err)
	}
	fmt.Printf("[RunRecord] runId: %s\n", run.ID)
	fmt.Printf("[RunRecord] artifacts: %s\n", run.ArtifactsDir)
	if err := run.SavePrompt(prompt); err != nil {
		log.Printf("[RunRecord] 保存 prompt 失败: %v\n", err)
	}
	_ = run.AppendEvent("task_started", "任务开始", map[string]string{"prompt": prompt})

	printTaskInfo(router, prompt, info)
	if wf := router.Match(prompt); wf != nil {
		log.Printf("[WorkflowRouter] 命中 workflow: %s\n", wf.Name())
		result, err := wf.Run(ctx, prompt)
		if result != nil {
			result.RunID = run.ID
			saveRunWorkflowArtifacts(run, result)
		}
		workflow.PrintResult(result)
		if err != nil {
			_ = run.AppendEvent("task_failed", err.Error(), nil)
		} else if result != nil {
			_ = run.AppendEvent("task_finished", result.Message, map[string]string{"status": result.Status})
		}
		return err
	}
	log.Println("[WorkflowRouter] 未命中确定性 workflow，回退到通用 Agent Loop。")
	printWorkflowMissHint(prompt)
	if workflow.IsJavaTestIntent(prompt) {
		err := fmt.Errorf("检测到这是 Java 测试任务，但未能进入 TestHarness workflow。请确认输入同时包含项目路径、测试类/目标类、测试方法/目标方法")
		_ = run.AppendEvent("workflow_miss", err.Error(), nil)
		return err
	}
	err = eng.Run(ctx, prompt)
	if err != nil {
		_ = run.AppendEvent("agent_loop_failed", err.Error(), nil)
		return err
	}
	_ = run.AppendEvent("agent_loop_finished", "通用 Agent Loop 执行完成", nil)
	return nil
}

func saveRunWorkflowArtifacts(run *runrecord.RunRecord, result *workflow.Result) {
	if run == nil || result == nil {
		return
	}
	if err := run.SaveWorkflowResult(workflow.CompactResult(result)); err != nil {
		log.Printf("[RunRecord] 保存 workflow-result.json 失败: %v\n", err)
	}
	if result.Implementation != nil {
		if strings.TrimSpace(result.Implementation.Summary) != "" {
			if err := run.SaveArtifact("implementation-summary.md", result.Implementation.Summary+"\n"); err != nil {
				log.Printf("[RunRecord] 保存 implementation-summary.md 失败: %v\n", err)
			}
		}
		if len(result.Implementation.ChangedFiles) > 0 {
			if err := run.SaveArtifact("changed-files.json", mustMarshalPretty(result.Implementation.ChangedFiles)); err != nil {
				log.Printf("[RunRecord] 保存 changed-files.json 失败: %v\n", err)
			}
		}
		if strings.TrimSpace(result.Implementation.RawOutput) != "" {
			if err := run.SaveArtifact("implementation-output.log", result.Implementation.RawOutput); err != nil {
				log.Printf("[RunRecord] 保存 implementation-output.log 失败: %v\n", err)
			}
		}
	}
	if result.Test != nil && strings.TrimSpace(result.Test.Output) != "" {
		if err := run.SaveArtifact("unit-test-output.log", result.Test.Output); err != nil {
			log.Printf("[RunRecord] 保存 unit-test-output.log 失败: %v\n", err)
		}
	}
	if result.Check != nil && strings.TrimSpace(result.Check.RawOutput) != "" {
		if err := run.SaveArtifact("db-check-output.log", result.Check.RawOutput); err != nil {
			log.Printf("[RunRecord] 保存 db-check-output.log 失败: %v\n", err)
		}
	}
	if len(result.InterfaceResults) > 0 {
		if err := run.SaveArtifact("interface-results.json", mustMarshalPretty(result.InterfaceResults)); err != nil {
			log.Printf("[RunRecord] 保存 interface-results.json 失败: %v\n", err)
		}
	}
	dbResults := result.DBVerifyResults
	if result.Check != nil && len(result.Check.DBResults) > 0 {
		dbResults = result.Check.DBResults
	}
	if len(dbResults) > 0 {
		if err := run.SaveArtifact("db-check-results.json", mustMarshalPretty(dbResults)); err != nil {
			log.Printf("[RunRecord] 保存 db-check-results.json 失败: %v\n", err)
		}
	}
}

func mustMarshalPretty(value interface{}) string {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "null\n"
	}
	return string(data) + "\n"
}

func printWorkflowMissHint(prompt string) {
	if !strings.Contains(prompt, "/") {
		fmt.Println("[WorkflowRouter] 未命中原因提示: 未识别到项目路径。")
		return
	}
	if !strings.Contains(prompt, "单测") &&
		!strings.Contains(prompt, "单元测试") &&
		!strings.Contains(prompt, "跑测试") &&
		!strings.Contains(prompt, "运行测试") &&
		!strings.Contains(prompt, "测试类") &&
		!strings.Contains(prompt, "测试方法") {
		fmt.Println("[WorkflowRouter] 未命中原因提示: 未识别到测试意图关键词，例如 单测/跑测试/测试类/测试方法。")
		return
	}
	fmt.Println("[WorkflowRouter] 未命中原因提示: 请确认输入里包含项目路径、目标类或测试类、目标方法或测试方法。")
}

func runChat(ctx context.Context, eng *engine.AgentEngine, router *workflow.Router, defaultPrompt string, info runtimeInfo) {
	fmt.Println("TestHarness Agent 已启动，可以反复输入任务。")
	fmt.Println("输入 /default 使用配置里的 defaultPrompt；输入 /help 查看帮助；输入 exit 或 quit 退出。")

	scanner := bufio.NewScanner(os.Stdin)
	for {
		fmt.Printf("\n%s\nprompt> ", fallbackPrompt)
		if !scanner.Scan() {
			fmt.Println()
			return
		}

		text := strings.TrimSpace(scanner.Text())
		switch strings.ToLower(text) {
		case "", "/help":
			fmt.Println("可输入任意任务，例如：帮我生成某个接口的单测。特殊命令：/default, exit, quit")
			continue
		case "exit", "quit", "/exit", "/quit":
			fmt.Println("bye.")
			return
		case "/default":
			text = configuredOrFallbackPrompt(defaultPrompt)
		}

		if err := runTask(ctx, eng, router, text, info); err != nil {
			log.Printf("引擎运行失败: %v\n", err)
		}
	}
}

func printStartupInfo(info runtimeInfo) {
	fmt.Println("========== TestHarness Agent Runtime ==========")
	fmt.Printf("模型: %s\n", emptyAs(info.ModelName, "unknown"))
	if info.RepairName != "" {
		fmt.Printf("自动修复器: %s\n", info.RepairName)
	} else {
		fmt.Println("自动修复器: 未启用")
	}
	fmt.Printf("DB Check 修复模型: %s\n", emptyAs(info.CheckRepairName, emptyAs(info.ModelName, "unknown")))
	fmt.Printf("技能加载模式: %s\n", emptyAs(info.SkillLoadMode, "未配置"))
	fmt.Printf("已加载技能: %s\n", skillNames(info.LoadedSkills))
	fmt.Println("==============================================")
}

func printTaskInfo(router *workflow.Router, prompt string, info runtimeInfo) {
	workflowName := "通用 Agent Loop"
	if wf := router.Match(prompt); wf != nil {
		workflowName = wf.Name()
	}

	fmt.Println("\n========== Task Context ==========")
	fmt.Printf("当前模型: %s\n", emptyAs(info.ModelName, "unknown"))
	fmt.Printf("DB Check 修复模型: %s\n", emptyAs(info.CheckRepairName, emptyAs(info.ModelName, "unknown")))
	fmt.Printf("当前路由: %s\n", workflowName)
	fmt.Printf("当前技能: %s\n", skillNames(info.LoadedSkills))
	fmt.Println("==================================")
}

func skillNames(skills []promptcontext.Skill) string {
	if len(skills) == 0 {
		return "未加载"
	}

	names := make([]string, 0, len(skills))
	for _, skill := range skills {
		name := strings.TrimSpace(skill.Name)
		if name == "" {
			name = "Unknown Skill"
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

func emptyAs(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}
