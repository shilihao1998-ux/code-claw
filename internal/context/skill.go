package context

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skill 定义了从 SKILL.md 中解析出的标准化技能结构
type Skill struct {
	Name        string
	Description string
	Path        string
	Body        string // Markdown 正文指令
}

// SkillLoader 负责从本地文件系统中加载并解析符合规范的技能模板
type SkillLoader struct {
	workDir string
}

func NewSkillLoader(workDir string) *SkillLoader {
	return &SkillLoader{workDir: workDir}
}

// LoadAll 扫描本地技能目录，解析所有 SKILL.md，并格式化为字符串准备注入 Context
func (s *SkillLoader) LoadAll() string {
	skills := s.LoadSkills()
	if len(skills) == 0 {
		return ""
	}

	var skillsBuilder strings.Builder
	skillsBuilder.WriteString("\n### 可用专业技能 (Agent Skills)\n")
	skillsBuilder.WriteString("以下是你拥有的标准化外挂技能，请在符合 description 描述的场景下严格遵循其正文指令：\n\n")

	for _, skill := range skills {
		skillsBuilder.WriteString(fmt.Sprintf("#### 技能名称: %s\n", skill.Name))
		skillsBuilder.WriteString(fmt.Sprintf("**来源文件**: %s\n", skill.Path))
		skillsBuilder.WriteString(fmt.Sprintf("**触发条件**: %s\n\n", skill.Description))
		skillsBuilder.WriteString("**执行指南**:\n")
		skillsBuilder.WriteString(skill.Body)
		skillsBuilder.WriteString("\n\n---\n")
	}

	return skillsBuilder.String()
}

func (s *SkillLoader) LoadSkills() []Skill {
	skillFiles := s.findSkillFiles()
	if len(skillFiles) == 0 {
		return nil
	}

	skills := make([]Skill, 0, len(skillFiles))
	for _, path := range skillFiles {
		content, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		skill := parseSkillMD(string(content))
		skill.Path = path
		skills = append(skills, skill)
	}
	return skills
}

func (s *SkillLoader) findSkillFiles() []string {
	roots := []string{
		filepath.Join(s.workDir, ".claw", "skills"),
		filepath.Join(s.workDir, "docs", "skills"),
	}

	seen := map[string]bool{}
	var files []string
	for _, root := range roots {
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() && d.Name() == "SKILL.md" && !seen[path] {
				seen[path] = true
				files = append(files, path)
			}
			return nil
		})
	}
	sort.Strings(files)
	return files
}

// parseSkillMD 极简解析带有 YAML Frontmatter 的 Markdown 内容
func parseSkillMD(content string) Skill {
	skill := Skill{
		Name:        "Unknown Skill",
		Description: "No description provided.",
		Body:        content, // 默认将全量内容作为 body
	}

	// 简单解析 YAML Frontmatter (以 --- 包裹)
	if strings.HasPrefix(content, "---\n") || strings.HasPrefix(content, "---\r\n") {
		parts := strings.SplitN(content, "---", 3)
		if len(parts) == 3 {
			frontmatter := parts[1]
			skill.Body = strings.TrimSpace(parts[2])

			// 逐行提取 metadata
			lines := strings.Split(frontmatter, "\n")
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "name:") {
					skill.Name = strings.TrimSpace(strings.TrimPrefix(line, "name:"))
				} else if strings.HasPrefix(line, "description:") {
					skill.Description = strings.TrimSpace(strings.TrimPrefix(line, "description:"))
				}
			}
		}
	}

	return skill
}
