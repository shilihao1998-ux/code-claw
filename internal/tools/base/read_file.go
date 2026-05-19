// internal/tools/read_file.go
package base

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go-tiny-claw/internal/schema"
)

// ReadFileTool 实现了读取本地文件内容的工具
type ReadFileTool struct {
	// 将引擎的 WorkDir 注入给工具，限制它只能在此目录及其子目录下操作
	workDir      string
	allowedRoots []string
}

func NewReadFileTool(workDir string, allowedRoots []string) *ReadFileTool {
	return &ReadFileTool{workDir: workDir, allowedRoots: allowedRoots}
}

func (t *ReadFileTool) Name() string {
	return "read_file"
}

// Definition 向大模型清晰地描述这个工具的用途和参数格式
func (t *ReadFileTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        t.Name(),
		Description: "读取指定路径的文件内容。支持工作区相对路径，也支持 allowedRoots 内的绝对路径。",
		// 遵循 JSON Schema 规范定义参数
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "要读取的文件路径，如 cmd/claw/main.go 或 /Users/.../SomeTest.java",
				},
			},
			"required": []string{"path"},
		},
	}
}

// readFileArgs 内部定义用于反序列化的结构体
type readFileArgs struct {
	Path string `json:"path"`
}

func (t *ReadFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	// 1. 延迟解析：将大模型传过来的 JSON 参数解析为强类型结构体
	var input readFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		// 返回 error 会被 Registry 捕获并传给大模型，模型会知道自己 JSON 格式写错了
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	input.Path = strings.TrimSpace(input.Path)
	fullPath, err := resolveAllowedFilePath(t.workDir, t.allowedRoots, input.Path)
	if err != nil {
		return "", err
	}

	info, err := os.Stat(fullPath)
	if err != nil {
		return "", fmt.Errorf("检查文件失败: %w", err)
	}
	if info.IsDir() {
		return directoryReadHint(input.Path, fullPath), nil
	}

	// 3. 执行物理 IO 操作
	file, err := os.Open(fullPath)
	if err != nil {
		return "", fmt.Errorf("打开文件失败: %w", err)
	}
	defer file.Close()

	content, err := io.ReadAll(file)
	if err != nil {
		return "", fmt.Errorf("读取文件内容失败: %w", err)
	}

	// 4. 【核心防线】长度截断保护
	// 为了防止大模型读取几百 MB 的日志文件导致 Context 瞬间爆炸 (OOM)，
	// 我们在工具内部直接进行物理截断。
	const maxLen = 8000
	if len(content) > maxLen {
		truncatedMsg := fmt.Sprintf("%s\n\n...[由于内容过长，已被系统截断至前 %d 字节]...", string(content[:maxLen]), maxLen)
		return truncatedMsg, nil
	}

	return string(content), nil
}

func directoryReadHint(inputPath, fullPath string) string {
	entries, err := os.ReadDir(fullPath)
	lines := []string{
		fmt.Sprintf("read_file 收到的是目录，不是文件: %s", inputPath),
		"read_file 只能读取具体文件内容。",
		"请先用 collect_code_context 收集目标类上下文，或用 bash 执行 rg --files / find 搜索具体文件路径，再对具体文件调用 read_file。",
	}
	if err != nil {
		lines = append(lines, fmt.Sprintf("目录项读取失败: %v", err))
		return strings.Join(lines, "\n")
	}

	const maxEntries = 20
	lines = append(lines, "", "目录下部分条目:")
	for i, entry := range entries {
		if i >= maxEntries {
			lines = append(lines, fmt.Sprintf("...还有 %d 个条目未展示", len(entries)-maxEntries))
			break
		}
		name := entry.Name()
		if entry.IsDir() {
			name = filepath.ToSlash(filepath.Join(name, "/"))
		}
		lines = append(lines, "- "+name)
	}
	return strings.Join(lines, "\n")
}
