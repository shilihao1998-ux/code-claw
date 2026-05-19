package base

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go-tiny-claw/internal/schema"
)

type JavaMavenUnitTestTool struct {
	workDir         string
	mavenPath       string
	javaHome        string
	settingsPath    string
	localRepository string
	logRoot         string
	offline         bool
	allowedRoots    []string
}

type javaMavenUnitTestArgs struct {
	ProjectPath string `json:"projectPath"`
	TestClass   string `json:"testClass"`
	TestMethod  string `json:"testMethod"`
	Module      string `json:"module"`
}

func NewJavaMavenUnitTestTool(workDir, mavenPath, javaHome, settingsPath, localRepository, logRoot string, offline bool, allowedRoots []string) *JavaMavenUnitTestTool {
	return &JavaMavenUnitTestTool{
		workDir:         workDir,
		mavenPath:       mavenPath,
		javaHome:        javaHome,
		settingsPath:    settingsPath,
		localRepository: localRepository,
		logRoot:         logRoot,
		offline:         offline,
		allowedRoots:    allowedRoots,
	}
}

func (t *JavaMavenUnitTestTool) Name() string {
	return "java_maven_unit_test"
}

func (t *JavaMavenUnitTestTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        t.Name(),
		Description: "使用 JDK8、离线 Maven 本地仓库，运行单个 Java Maven 测试方法并返回完整日志。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"projectPath": map[string]interface{}{
					"type":        "string",
					"description": "Java Maven 项目根目录。",
				},
				"testClass": map[string]interface{}{
					"type":        "string",
					"description": "测试类名，不带包名。",
				},
				"testMethod": map[string]interface{}{
					"type":        "string",
					"description": "测试方法名。",
				},
				"module": map[string]interface{}{
					"type":        "string",
					"description": "Maven 模块名，例如 entry。",
				},
			},
			"required": []string{"projectPath", "testClass", "testMethod", "module"},
		},
	}
}

func (t *JavaMavenUnitTestTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input javaMavenUnitTestArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	input.ProjectPath = strings.TrimSpace(input.ProjectPath)
	input.TestClass = strings.TrimSpace(input.TestClass)
	input.TestMethod = strings.TrimSpace(input.TestMethod)
	input.Module = strings.TrimSpace(input.Module)

	if input.ProjectPath == "" || input.TestClass == "" || input.TestMethod == "" || input.Module == "" {
		return "", fmt.Errorf("projectPath、testClass、testMethod、module 均不能为空")
	}

	projectPath, err := filepath.Abs(input.ProjectPath)
	if err != nil {
		return "", fmt.Errorf("解析项目路径失败: %w", err)
	}
	if err := ensureAllowedProjectPath(projectPath, t.workDir, t.allowedRoots); err != nil {
		return "", err
	}
	if stat, err := os.Stat(projectPath); err != nil || !stat.IsDir() {
		return "", fmt.Errorf("项目路径不存在或不是目录: %s", projectPath)
	}

	scriptPath := filepath.Join(t.workDir, "scripts", "run_java_maven_unit_test.sh")
	if _, err := os.Stat(scriptPath); err != nil {
		return "", fmt.Errorf("未找到单测执行脚本: %s", scriptPath)
	}

	cmd := exec.CommandContext(ctx, "bash", scriptPath, projectPath, input.TestClass, input.TestMethod, input.Module)
	env := os.Environ()
	if t.mavenPath != "" {
		env = append(env, "MVN_CMD="+t.mavenPath)
	}
	if t.javaHome != "" {
		env = append(env, "JAVA_HOME="+t.javaHome)
	}
	if t.settingsPath != "" {
		env = append(env, "MAVEN_SETTINGS_PATH="+t.settingsPath)
	}
	if t.localRepository != "" {
		env = append(env, "MAVEN_LOCAL_REPOSITORY="+t.localRepository)
	}
	if t.logRoot != "" {
		env = append(env, "HARNESS_LOG_ROOT="+t.logRoot)
	}
	if t.offline {
		env = append(env, "MAVEN_OFFLINE=true")
	}
	cmd.Env = env
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("Java Maven 单测执行失败: %v\n%s", err, string(output)), nil
	}

	return fmt.Sprintf("Java Maven 单测执行成功\n%s", string(output)), nil
}
