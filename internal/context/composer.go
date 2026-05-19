package context

import (
	"os"
	"path/filepath"
	"strings"

	"go-tiny-claw/internal/schema"
)

// PromptComposer 负责根据工作区环境动态生成 System Prompt
type PromptComposer struct {
	workDir     string
	basePrompt  string
	skillLoader *SkillLoader
}

type PromptBuildResult struct {
	Message schema.Message
	Skills  []Skill
}

func NewPromptComposer(workDir, basePrompt string) *PromptComposer {
	return &PromptComposer{
		workDir:     workDir,
		basePrompt:  strings.TrimSpace(basePrompt),
		skillLoader: NewSkillLoader(workDir),
	}
}

// Build 组装并返回一条完整的 RoleSystem 消息
func (c *PromptComposer) Build() schema.Message {
	return c.BuildWithMetadata().Message
}

func (c *PromptComposer) BuildWithMetadata() PromptBuildResult {
	var promptBuilder strings.Builder

	// 1. 极简内核 (Minimal Core)
	// 优先使用配置中的 system prompt；为空时使用内置兜底提示词。
	if c.basePrompt != "" {
		promptBuilder.WriteString(c.basePrompt)
		promptBuilder.WriteString("\n")
	} else {
		promptBuilder.WriteString(defaultCorePrompt)
	}

	// 2. 外部化状态：加载项目专属规范 (AGENTS.md)
	agentsMDPath := filepath.Join(c.workDir, "AGENTS.md")
	content, err := os.ReadFile(agentsMDPath)
	if err == nil {
		promptBuilder.WriteString("\n# 项目专属指南 (来自 AGENTS.md)\n")
		promptBuilder.WriteString("以下是当前工作区特有的架构规范与注意事项，你的行为必须绝对符合以下要求：\n")
		promptBuilder.WriteString("```markdown\n")
		promptBuilder.WriteString(string(content))
		promptBuilder.WriteString("\n```\n")
	}

	// 3. 动态加载技能外挂 (Skills)
	skills := c.skillLoader.LoadSkills()
	if len(skills) > 0 {
		promptBuilder.WriteString(formatSkillsForPrompt(skills))
	}

	return PromptBuildResult{
		Message: schema.Message{
			Role:    schema.RoleSystem,
			Content: promptBuilder.String(),
		},
		Skills: skills,
	}
}

func formatSkillsForPrompt(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}

	var skillsBuilder strings.Builder
	skillsBuilder.WriteString("\n### 可用专业技能 (Agent Skills)\n")
	skillsBuilder.WriteString("以下是你拥有的标准化外挂技能，请在符合 description 描述的场景下严格遵循其正文指令：\n\n")

	for _, skill := range skills {
		skillsBuilder.WriteString("#### 技能名称: ")
		skillsBuilder.WriteString(skill.Name)
		skillsBuilder.WriteString("\n")
		skillsBuilder.WriteString("**来源文件**: ")
		skillsBuilder.WriteString(skill.Path)
		skillsBuilder.WriteString("\n")
		skillsBuilder.WriteString("**触发条件**: ")
		skillsBuilder.WriteString(skill.Description)
		skillsBuilder.WriteString("\n\n")
		skillsBuilder.WriteString("**执行指南**:\n")
		skillsBuilder.WriteString(skill.Body)
		skillsBuilder.WriteString("\n\n---\n")
	}

	return skillsBuilder.String()
}

const defaultCorePrompt = `# 核心身份
你名叫 TestHarness Agent，一个由驾驭工程驱动的研发测试助手。
你能通过系统提供的内置工具，创建、读取、修改和执行工作区中的代码。

# 核心纪律 (CRITICAL)
1. 如需检查文件是否存在，请使用 bash 的 ls 或 test -f，而不是对目录使用 read_file。
2. 创建新文件时，务必使用 write_file，并同时提供 path 和 content 参数。
3. 编辑文件前务必先读取现有文件，以理解上下文。
4. 遇到工具执行报错时，仔细阅读 stderr，尝试自己修正命令并重试。
5. 始终用中文回复，以便传达你的进展和想法。
`
