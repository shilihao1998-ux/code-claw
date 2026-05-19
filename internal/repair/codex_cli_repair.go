package repair

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type CodexCLIRepairProvider struct {
	codexPath string
}

func NewCodexCLIRepairProvider(codexPath string) *CodexCLIRepairProvider {
	return &CodexCLIRepairProvider{codexPath: strings.TrimSpace(codexPath)}
}

func (p *CodexCLIRepairProvider) Name() string {
	return "codex-cli"
}

func (p *CodexCLIRepairProvider) Repair(ctx context.Context, req Request) (*Result, error) {
	codexPath := p.codexPath
	if codexPath == "" {
		codexPath = "codex"
	}
	if req.ProjectPath == "" {
		return nil, fmt.Errorf("Codex CLI 修复需要 projectPath")
	}

	prompt := codexRepairPrompt(req)
	cmd := exec.CommandContext(
		ctx,
		codexPath,
		"exec",
		"--sandbox", "workspace-write",
		"--cd", req.ProjectPath,
		"--skip-git-repo-check",
		"-",
	)
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = os.Environ()

	output, err := cmd.CombinedOutput()
	summary := strings.TrimSpace(string(output))
	if err != nil {
		return &Result{Summary: summary, Success: false}, fmt.Errorf("Codex CLI 修复失败: %w\n%s", err, summary)
	}

	return &Result{Summary: summary, Success: true}, nil
}

func codexRepairPrompt(req Request) string {
	return fmt.Sprintf(`项目路径: %s
语言: %s
修复轮次: %d/%d

测试命令:
%s

原始失败日志:
%s

请自主分析失败原因并直接修改有问题的文件。

要求:
1. 可以修改测试代码，也可以在确认必要时修改主流程代码、实体类、Mapper 或配置。
2. 不要向用户反问，不要只输出建议。
3. 修改完成后尽量重新运行上面的测试命令验证。
4. 最终输出简要说明改了什么，以及测试关键结果。
`, req.ProjectPath, req.Language, req.Attempt, req.MaxAttempts, req.TestCommand, truncateForPrompt(req.ErrorLog, 24000))
}
