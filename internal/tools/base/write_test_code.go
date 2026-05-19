package base

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go-tiny-claw/internal/schema"
)

type WriteTestCodeTool struct {
	workDir      string
	allowedRoots []string
}

type writeTestCodeArgs struct {
	ProjectPath string `json:"projectPath"`
	TestFile    string `json:"testFile"`
	TestClass   string `json:"testClass,omitempty"`
	TestMethod  string `json:"testMethod,omitempty"`
	Mode        string `json:"mode"`
	Code        string `json:"code"`
}

func NewWriteTestCodeTool(workDir string, allowedRoots []string) *WriteTestCodeTool {
	return &WriteTestCodeTool{workDir: workDir, allowedRoots: allowedRoots}
}

func (t *WriteTestCodeTool) Name() string {
	return "write_test_code"
}

func (t *WriteTestCodeTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        t.Name(),
		Description: "安全写入 Java 单测代码。只能写入 Application 启动类所在模块的 src/test/java 下的 .java 文件，支持创建完整测试类或向已有测试类追加/替换单个测试方法。append_method/replace_method 会自动提取并补齐常见 import。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"projectPath": map[string]interface{}{
					"type":        "string",
					"description": "Java 项目根目录。",
				},
				"testFile": map[string]interface{}{
					"type":        "string",
					"description": "测试文件路径。可以是绝对路径，也可以是相对 projectPath 的路径，但必须位于 src/test/java 下。",
				},
				"testClass": map[string]interface{}{
					"type":        "string",
					"description": "测试类名。创建完整测试类时建议提供。",
				},
				"testMethod": map[string]interface{}{
					"type":        "string",
					"description": "测试方法名。append_method/replace_method 模式必须提供。",
				},
				"mode": map[string]interface{}{
					"type":        "string",
					"description": "写入模式：create_class、append_method、replace_method。",
				},
				"code": map[string]interface{}{
					"type":        "string",
					"description": "要写入的 Java 代码。create_class 传完整类代码；append_method/replace_method 传完整 @Test 方法代码。",
				},
			},
			"required": []string{"projectPath", "testFile", "mode", "code"},
		},
	}
}

func (t *WriteTestCodeTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	_ = ctx

	var input writeTestCodeArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	input.ProjectPath = strings.TrimSpace(input.ProjectPath)
	input.TestFile = strings.TrimSpace(input.TestFile)
	input.TestClass = strings.TrimSpace(input.TestClass)
	input.TestMethod = strings.TrimSpace(input.TestMethod)
	input.Mode = strings.TrimSpace(input.Mode)
	input.Code = strings.TrimSpace(input.Code)

	if input.ProjectPath == "" || input.TestFile == "" || input.Mode == "" || input.Code == "" {
		return "", fmt.Errorf("projectPath、testFile、mode、code 均不能为空")
	}

	projectPath, err := filepath.Abs(input.ProjectPath)
	if err != nil {
		return "", fmt.Errorf("解析项目路径失败: %w", err)
	}
	if err := ensureAllowedProjectPath(projectPath, t.workDir, t.allowedRoots); err != nil {
		return "", err
	}

	testFile, err := resolveTestFilePath(projectPath, input.TestFile)
	if err != nil {
		return "", err
	}
	if err := ensureJavaTestFile(projectPath, testFile); err != nil {
		return "", err
	}

	switch input.Mode {
	case "create_class":
		return createTestClass(testFile, input.Code)
	case "append_method":
		if input.TestMethod == "" {
			return "", fmt.Errorf("append_method 模式必须提供 testMethod")
		}
		return appendTestMethod(projectPath, testFile, input.TestMethod, input.Code)
	case "replace_method":
		if input.TestMethod == "" {
			return "", fmt.Errorf("replace_method 模式必须提供 testMethod")
		}
		return replaceTestMethod(projectPath, testFile, input.TestMethod, input.Code)
	default:
		return "", fmt.Errorf("未知 mode: %s，请使用 create_class、append_method 或 replace_method", input.Mode)
	}
}

func resolveTestFilePath(projectPath, testFile string) (string, error) {
	if filepath.IsAbs(testFile) {
		return filepath.Clean(testFile), nil
	}
	return filepath.Join(projectPath, testFile), nil
}

func ensureJavaTestFile(projectPath, testFile string) error {
	if !isPathInside(testFile, projectPath) {
		return fmt.Errorf("testFile 必须位于 projectPath 下: %s", testFile)
	}
	normalized := filepath.ToSlash(testFile)
	if !strings.Contains(normalized, "/src/test/java/") {
		return fmt.Errorf("testFile 必须位于 src/test/java 下: %s", testFile)
	}
	if !strings.HasSuffix(testFile, ".java") {
		return fmt.Errorf("testFile 必须是 .java 文件: %s", testFile)
	}
	return nil
}

func createTestClass(testFile, code string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(testFile), 0755); err != nil {
		return "", fmt.Errorf("创建测试目录失败: %w", err)
	}
	if err := os.WriteFile(testFile, []byte(ensureTrailingNewline(code)), 0644); err != nil {
		return "", fmt.Errorf("写入测试类失败: %w", err)
	}
	return fmt.Sprintf("成功创建测试类: %s", testFile), nil
}

func appendTestMethod(projectPath, testFile, testMethod, methodCode string) (string, error) {
	contentBytes, err := os.ReadFile(testFile)
	if err != nil {
		return "", fmt.Errorf("读取测试文件失败: %w", err)
	}
	content := string(contentBytes)
	if methodExists(content, testMethod) {
		return "", fmt.Errorf("测试方法已存在: %s，请改用 replace_method", testMethod)
	}
	methodCode, requestedImports := prepareJavaSnippet(methodCode)
	methodCode, memberFields := splitJavaMemberFields(methodCode)
	importSource := methodCode + "\n" + strings.Join(memberFields, "\n")
	requestedImports = append(requestedImports, inferJavaImports(importSource)...)
	requestedImports = append(requestedImports, inferProjectJavaImports(projectPath, javaPackageName(content), content, importSource)...)

	insertAt := strings.LastIndex(content, "}")
	if insertAt < 0 {
		return "", fmt.Errorf("测试文件中未找到 class 结束的 }")
	}

	insertBlock := ""
	if len(memberFields) > 0 {
		insertBlock += "\n\n" + indentJavaBlock(missingJavaMemberFields(content, memberFields))
	}
	insertBlock += "\n\n" + indentMethod(methodCode)
	newContent := strings.TrimRight(content[:insertAt], "\n") + insertBlock + "\n" + content[insertAt:]
	newContent = ensureJavaImports(newContent, requestedImports)
	if err := os.WriteFile(testFile, []byte(ensureTrailingNewline(newContent)), 0644); err != nil {
		return "", fmt.Errorf("写入测试方法失败: %w", err)
	}
	return fmt.Sprintf("成功追加测试方法: %s#%s", testFile, testMethod), nil
}

func replaceTestMethod(projectPath, testFile, testMethod, methodCode string) (string, error) {
	contentBytes, err := os.ReadFile(testFile)
	if err != nil {
		return "", fmt.Errorf("读取测试文件失败: %w", err)
	}
	content := string(contentBytes)

	start, end, ok := findJavaMethodRange(content, testMethod)
	if !ok {
		return "", fmt.Errorf("未找到测试方法: %s，请改用 append_method", testMethod)
	}
	methodCode, requestedImports := prepareJavaSnippet(methodCode)
	methodCode, memberFields := splitJavaMemberFields(methodCode)
	importSource := methodCode + "\n" + strings.Join(memberFields, "\n")
	requestedImports = append(requestedImports, inferJavaImports(importSource)...)
	requestedImports = append(requestedImports, inferProjectJavaImports(projectPath, javaPackageName(content), content, importSource)...)

	newContent := strings.TrimRight(content[:start], "\n") + "\n" + indentMethod(methodCode) + "\n" + strings.TrimLeft(content[end:], "\n")
	newContent = ensureJavaMemberFields(newContent, memberFields)
	newContent = ensureJavaImports(newContent, requestedImports)
	if err := os.WriteFile(testFile, []byte(ensureTrailingNewline(newContent)), 0644); err != nil {
		return "", fmt.Errorf("替换测试方法失败: %w", err)
	}
	return fmt.Sprintf("成功替换测试方法: %s#%s", testFile, testMethod), nil
}

func methodExists(content, methodName string) bool {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(methodName) + `\s*\(`)
	return re.FindStringIndex(content) != nil
}

func findJavaMethodRange(content, methodName string) (int, int, bool) {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(methodName) + `\s*\(`)
	loc := re.FindStringIndex(content)
	if loc == nil {
		return 0, 0, false
	}

	start := findMethodStart(content, loc[0])
	end := findMethodEnd(content, loc[0])
	if end <= start {
		return 0, 0, false
	}
	return start, end, true
}

func indentMethod(code string) string {
	return indentJavaBlock(code)
}

func indentJavaBlock(code string) string {
	lines := strings.Split(strings.TrimSpace(code), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = "    " + strings.TrimRight(line, " \t")
	}
	return strings.Join(lines, "\n")
}

func splitJavaMemberFields(code string) (string, []string) {
	lines := strings.Split(strings.TrimSpace(code), "\n")
	var kept []string
	var fields []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			kept = append(kept, line)
			continue
		}

		if strings.HasPrefix(trimmed, "@") && i+1 < len(lines) && isJavaFieldDeclaration(strings.TrimSpace(lines[i+1])) {
			fields = append(fields, trimmed+"\n"+strings.TrimSpace(lines[i+1]))
			i++
			continue
		}
		if isJavaFieldDeclaration(trimmed) {
			fields = append(fields, trimmed)
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), uniqueSortedStrings(fields)
}

func isJavaFieldDeclaration(line string) bool {
	re := regexp.MustCompile(`^(public|protected|private)\s+(static\s+|final\s+|static\s+final\s+|final\s+static\s+)?[A-Za-z_][A-Za-z0-9_.$]*(\s*<[^;]+>)?\s+[A-Za-z_][A-Za-z0-9_]*\s*;$`)
	return re.MatchString(strings.TrimSpace(line))
}

func ensureTrailingNewline(content string) string {
	if strings.HasSuffix(content, "\n") {
		return content
	}
	return content + "\n"
}

func prepareJavaSnippet(code string) (string, []string) {
	code = strings.TrimSpace(code)
	imports := extractJavaImports(code)
	imports = append(imports, inferJavaImports(code)...)
	return stripJavaImportLines(code), uniqueSortedStrings(imports)
}

func extractJavaImports(code string) []string {
	re := regexp.MustCompile(`(?m)^\s*import\s+[^;]+;\s*$`)
	matches := re.FindAllString(code, -1)
	imports := make([]string, 0, len(matches))
	for _, match := range matches {
		imports = append(imports, strings.TrimSpace(match))
	}
	return imports
}

func stripJavaImportLines(code string) string {
	re := regexp.MustCompile(`(?m)^\s*import\s+[^;]+;\s*\n?`)
	return strings.TrimSpace(re.ReplaceAllString(code, ""))
}

func inferJavaImports(code string) []string {
	rules := []struct {
		pattern string
		imports []string
	}{
		{`\bJSON\s*\.\s*toJSONString\s*\(`, []string{"import com.alibaba.fastjson.JSON;"}},
		{`\bAssert\s*\.`, []string{"import org.junit.Assert;"}},
		{`@Autowired\b`, []string{"import org.springframework.beans.factory.annotation.Autowired;"}},
		{`\bExample\s+\w+|\bnew\s+Example\s*\(`, []string{"import tk.mybatis.mapper.entity.Example;"}},
		{`\bList\s*<`, []string{"import java.util.List;"}},
		{`@Reference\b`, []string{"import com.alibaba.dubbo.config.annotation.Reference;"}},
		{`\bRpcContext\s*\.`, []string{"import com.alibaba.dubbo.rpc.RpcContext;"}},
		{`@Slf4j\b`, []string{"import lombok.extern.slf4j.Slf4j;"}},
		{`@RunWith\b`, []string{"import org.junit.runner.RunWith;"}},
		{`\bSpringRunner\b`, []string{"import org.springframework.test.context.junit4.SpringRunner;"}},
		{`@SpringBootTest\b`, []string{"import org.springframework.boot.test.context.SpringBootTest;"}},
		{`@Test\b`, []string{"import org.junit.Test;"}},
	}

	var imports []string
	for _, rule := range rules {
		if regexp.MustCompile(rule.pattern).FindStringIndex(code) != nil {
			imports = append(imports, rule.imports...)
		}
	}
	return imports
}

func inferProjectJavaImports(projectPath, currentPackage, existingContent, code string) []string {
	symbols := extractJavaTypeSymbols(code)
	if len(symbols) == 0 {
		return nil
	}

	existingImports := existingJavaImports(existingContent)
	var imports []string
	for _, symbol := range symbols {
		if shouldSkipProjectImportSymbol(symbol) || existingImports[symbol] {
			continue
		}
		importLine := findProjectJavaImport(projectPath, currentPackage, symbol)
		if importLine != "" {
			imports = append(imports, importLine)
		}
	}
	return uniqueSortedStrings(imports)
}

func extractJavaTypeSymbols(code string) []string {
	re := regexp.MustCompile(`\b[A-Z][A-Za-z0-9_]*\b`)
	matches := re.FindAllString(code, -1)
	return uniqueSortedStrings(matches)
}

func shouldSkipProjectImportSymbol(symbol string) bool {
	if symbol == "" {
		return true
	}
	skips := map[string]bool{
		"Assert": true, "Autowired": true, "Boolean": true, "Byte": true, "Character": true,
		"Class": true, "Double": true, "Example": true, "Float": true, "Integer": true,
		"JSON": true, "List": true, "Long": true, "Map": true, "Object": true,
		"Reference": true, "RpcContext": true, "RunWith": true,
		"Set": true, "Short": true, "Slf4j": true, "SpringBootTest": true,
		"SpringRunner": true, "String": true, "Test": true, "Void": true,
	}
	return skips[symbol]
}

func existingJavaImports(content string) map[string]bool {
	existing := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "import ") && strings.HasSuffix(trimmed, ";") {
			name := javaImportSimpleName(trimmed)
			if name != "" {
				existing[name] = true
			}
		}
	}
	return existing
}

func findProjectJavaImport(projectPath, currentPackage, symbol string) string {
	var candidates []string
	_ = filepath.WalkDir(projectPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == "target" || name == ".git" || name == ".idea" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != symbol+".java" {
			return nil
		}
		pkg := javaPackageFromPath(path)
		if pkg == "" || pkg == currentPackage {
			return nil
		}
		candidates = append(candidates, "import "+pkg+"."+symbol+";")
		return nil
	})
	if len(candidates) == 0 {
		return ""
	}
	sort.Strings(candidates)
	return candidates[0]
}

func javaPackageFromPath(path string) string {
	normalized := filepath.ToSlash(path)
	markers := []string{"/src/main/java/", "/src/test/java/"}
	for _, marker := range markers {
		idx := strings.Index(normalized, marker)
		if idx < 0 {
			continue
		}
		rel := normalized[idx+len(marker):]
		rel = strings.TrimSuffix(rel, ".java")
		parts := strings.Split(rel, "/")
		if len(parts) <= 1 {
			return ""
		}
		return strings.Join(parts[:len(parts)-1], ".")
	}
	return ""
}

func javaPackageName(content string) string {
	re := regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z_][A-Za-z0-9_.]*)\s*;`)
	match := re.FindStringSubmatch(content)
	if len(match) < 2 {
		return ""
	}
	return strings.TrimSpace(match[1])
}

func ensureJavaImports(content string, requestedImports []string) string {
	requestedImports = uniqueSortedStrings(requestedImports)
	if len(requestedImports) == 0 {
		return content
	}

	existing := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "import ") && strings.HasSuffix(trimmed, ";") {
			existing[trimmed] = true
		}
	}

	var missing []string
	for _, importLine := range requestedImports {
		if importLine == "" || existing[importLine] || hasJavaSimpleNameImportConflict(existing, importLine) {
			continue
		}
		missing = append(missing, importLine)
	}
	if len(missing) == 0 {
		return content
	}

	lines := strings.Split(content, "\n")
	insertAt := javaImportInsertIndex(lines)
	newLines := make([]string, 0, len(lines)+len(missing)+1)
	newLines = append(newLines, lines[:insertAt]...)
	if insertAt > 0 && strings.TrimSpace(newLines[len(newLines)-1]) != "" {
		newLines = append(newLines, "")
	}
	newLines = append(newLines, missing...)
	if insertAt < len(lines) && strings.TrimSpace(lines[insertAt]) != "" {
		newLines = append(newLines, "")
	}
	newLines = append(newLines, lines[insertAt:]...)
	return strings.Join(newLines, "\n")
}

func ensureJavaMemberFields(content string, fields []string) string {
	missing := missingJavaMemberFields(content, fields)
	if strings.TrimSpace(missing) == "" {
		return content
	}
	insertAt := strings.LastIndex(content, "}")
	if insertAt < 0 {
		return content
	}
	return strings.TrimRight(content[:insertAt], "\n") + "\n\n" + indentJavaBlock(missing) + "\n" + content[insertAt:]
}

func missingJavaMemberFields(content string, fields []string) string {
	var missing []string
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		name := javaFieldName(field)
		if name != "" && javaFieldExists(content, name) {
			continue
		}
		missing = append(missing, field)
	}
	return strings.Join(uniqueSortedStrings(missing), "\n\n")
}

func javaFieldName(field string) string {
	re := regexp.MustCompile(`(?m)\b(public|protected|private)\s+(static\s+|final\s+|static\s+final\s+|final\s+static\s+)?[A-Za-z_][A-Za-z0-9_.$]*(\s*<[^;]+>)?\s+([A-Za-z_][A-Za-z0-9_]*)\s*;`)
	match := re.FindStringSubmatch(field)
	if len(match) < 5 {
		return ""
	}
	return strings.TrimSpace(match[4])
}

func javaFieldExists(content, fieldName string) bool {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(fieldName) + `\s*;`)
	return re.MatchString(content)
}

func javaImportInsertIndex(lines []string) int {
	lastImport := -1
	packageLine := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "package ") && strings.HasSuffix(trimmed, ";") {
			packageLine = i
		}
		if strings.HasPrefix(trimmed, "import ") && strings.HasSuffix(trimmed, ";") {
			lastImport = i
		}
	}
	if lastImport >= 0 {
		return lastImport + 1
	}
	if packageLine >= 0 {
		return packageLine + 1
	}
	return 0
}

func hasJavaSimpleNameImportConflict(existing map[string]bool, candidate string) bool {
	candidateName := javaImportSimpleName(candidate)
	if candidateName == "" {
		return false
	}
	for importLine := range existing {
		if javaImportSimpleName(importLine) == candidateName && importLine != candidate {
			return true
		}
	}
	return false
}

func javaImportSimpleName(importLine string) string {
	importLine = strings.TrimSpace(importLine)
	importLine = strings.TrimPrefix(importLine, "import ")
	importLine = strings.TrimSuffix(importLine, ";")
	importLine = strings.TrimSpace(importLine)
	if strings.HasSuffix(importLine, ".*") || importLine == "" {
		return ""
	}
	parts := strings.Split(importLine, ".")
	return parts[len(parts)-1]
}

func uniqueSortedStrings(values []string) []string {
	seen := map[string]bool{}
	var output []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		output = append(output, value)
	}
	sort.Strings(output)
	return output
}
