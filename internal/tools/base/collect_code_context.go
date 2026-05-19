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

const collectSnippetLimit = 8000

type CollectCodeContextTool struct {
	workDir      string
	allowedRoots []string
}

type collectCodeContextArgs struct {
	ProjectPath    string   `json:"projectPath"`
	TargetClass    string   `json:"targetClass"`
	TargetMethod   string   `json:"targetMethod"`
	Module         string   `json:"module,omitempty"`
	ExpectedTables []string `json:"expectedTables,omitempty"`
}

type collectCodeContextResult struct {
	Target                collectTarget       `json:"target"`
	Files                 collectFiles        `json:"files"`
	Snippets              collectSnippets     `json:"snippets"`
	SuggestedTestLocation suggestedTestTarget `json:"suggestedTestLocation"`
	Warnings              []string            `json:"warnings,omitempty"`
}

type collectTarget struct {
	ProjectPath  string `json:"projectPath"`
	TargetClass  string `json:"targetClass"`
	TargetMethod string `json:"targetMethod"`
	Module       string `json:"module,omitempty"`
}

type collectFiles struct {
	InterfaceFile      string   `json:"interfaceFile,omitempty"`
	ImplementationFile string   `json:"implementationFile,omitempty"`
	ApplicationFile    string   `json:"applicationFile,omitempty"`
	DTOFiles           []string `json:"dtoFiles,omitempty"`
	MapperFiles        []string `json:"mapperFiles,omitempty"`
	ExistingTestFiles  []string `json:"existingTestFiles,omitempty"`
	RelatedFiles       []string `json:"relatedFiles,omitempty"`
}

type collectSnippets struct {
	InterfaceMethod      string            `json:"interfaceMethod,omitempty"`
	ImplementationMethod string            `json:"implementationMethod,omitempty"`
	DTOs                 map[string]string `json:"dtos,omitempty"`
	Mappers              map[string]string `json:"mappers,omitempty"`
	ExistingTests        map[string]string `json:"existingTests,omitempty"`
}

type suggestedTestTarget struct {
	Module     string `json:"module,omitempty"`
	TestClass  string `json:"testClass,omitempty"`
	TestMethod string `json:"testMethod,omitempty"`
	TestFile   string `json:"testFile,omitempty"`
}

func NewCollectCodeContextTool(workDir string, allowedRoots []string) *CollectCodeContextTool {
	return &CollectCodeContextTool{workDir: workDir, allowedRoots: allowedRoots}
}

func (t *CollectCodeContextTool) Name() string {
	return "collect_code_context"
}

func (t *CollectCodeContextTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        t.Name(),
		Description: "根据项目路径、目标类和目标方法，收集生成单测所需的接口、实现、DTO 和已有测试上下文。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"projectPath": map[string]interface{}{
					"type":        "string",
					"description": "Java 项目根目录，必须位于允许的工作目录下。",
				},
				"targetClass": map[string]interface{}{
					"type":        "string",
					"description": "目标类全限定名或简单类名，例如 com.xxx.UserService。",
				},
				"targetMethod": map[string]interface{}{
					"type":        "string",
					"description": "目标方法名，例如 saveUser。",
				},
				"module": map[string]interface{}{
					"type":        "string",
					"description": "可选。优先搜索的 Maven 模块名，例如 entry。",
				},
				"expectedTables": map[string]interface{}{
					"type":        "array",
					"description": "可选。目标文档中明确要求校验的数据表名，用于优先收集对应 Mapper。",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
			},
			"required": []string{"projectPath", "targetClass", "targetMethod"},
		},
	}
}

func (t *CollectCodeContextTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	_ = ctx

	var input collectCodeContextArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	input.ProjectPath = strings.TrimSpace(input.ProjectPath)
	input.TargetClass = strings.TrimSpace(input.TargetClass)
	input.TargetMethod = strings.TrimSpace(input.TargetMethod)
	input.Module = strings.TrimSpace(input.Module)
	input.ExpectedTables = normalizeExpectedTables(input.ExpectedTables)

	if input.ProjectPath == "" || input.TargetClass == "" || input.TargetMethod == "" {
		return "", fmt.Errorf("projectPath、targetClass、targetMethod 均不能为空")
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

	simpleName := simpleJavaClassName(input.TargetClass)
	result := collectCodeContextResult{
		Target: collectTarget{
			ProjectPath:  projectPath,
			TargetClass:  input.TargetClass,
			TargetMethod: input.TargetMethod,
			Module:       input.Module,
		},
		Snippets: collectSnippets{
			DTOs:          map[string]string{},
			Mappers:       map[string]string{},
			ExistingTests: map[string]string{},
		},
	}

	javaFiles, testFiles, err := collectJavaFiles(projectPath, input.Module)
	if err != nil {
		return "", err
	}

	result.Files.InterfaceFile = findFileByBase(javaFiles, simpleName+".java")
	result.Files.ImplementationFile = findImplementationFile(javaFiles, simpleName)
	result.Files.ApplicationFile = findApplicationFile(javaFiles)

	if result.Files.InterfaceFile == "" {
		result.Warnings = append(result.Warnings, "未定位到目标接口/类文件: "+simpleName+".java")
	}
	if result.Files.ImplementationFile == "" {
		result.Warnings = append(result.Warnings, "未定位到实现类文件，已仅返回接口和测试上下文")
	}
	if result.Files.ApplicationFile == "" {
		result.Warnings = append(result.Warnings, "未定位到 Application 启动类，测试位置将回退到入参 module 或 entry")
	}

	result.Snippets.InterfaceMethod = snippetForMethod(result.Files.InterfaceFile, input.TargetMethod)
	result.Snippets.ImplementationMethod = snippetForMethod(result.Files.ImplementationFile, input.TargetMethod)

	dtoNames := extractDTOTypeNames(result.Snippets.InterfaceMethod + "\n" + result.Snippets.ImplementationMethod)
	result.Files.DTOFiles = findFilesByTypeNames(javaFiles, dtoNames)
	for _, file := range result.Files.DTOFiles {
		result.Snippets.DTOs[file] = readSnippet(file, collectSnippetLimit)
	}

	mapperNames := extractMapperTypeNames(readSnippet(result.Files.ImplementationFile, collectSnippetLimit) + "\n" + result.Snippets.ImplementationMethod)
	result.Files.MapperFiles = mergeUniqueStrings(
		findMapperFilesByTableHints(javaFiles, input.ExpectedTables),
		findMapperFiles(javaFiles, mapperNames, input.TargetMethod, simpleName, dtoNames),
	)
	for _, file := range result.Files.MapperFiles {
		result.Snippets.Mappers[file] = readSnippet(file, collectSnippetLimit)
	}

	result.Files.ExistingTestFiles = findExistingTests(testFiles, simpleName, input.TargetMethod)
	for _, file := range result.Files.ExistingTestFiles {
		result.Snippets.ExistingTests[file] = readSnippet(file, collectSnippetLimit)
	}

	result.Files.RelatedFiles = findRelatedFiles(javaFiles, simpleName, input.TargetMethod, result.Files)
	result.SuggestedTestLocation = suggestTestLocation(projectPath, input.Module, input.TargetMethod, result.Files)

	out, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", fmt.Errorf("序列化上下文结果失败: %w", err)
	}

	return string(out), nil
}

func ensureAllowedProjectPath(projectPath, workDir string, allowedRoots []string) error {
	absWorkDir, _ := filepath.Abs(workDir)
	roots := []string{absWorkDir}
	roots = append(roots, allowedRoots...)
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err == nil {
			root = absRoot
		}
		if isPathInside(projectPath, root) {
			return nil
		}
	}
	return fmt.Errorf("projectPath 不在允许范围内: %s", projectPath)
}

func isPathInside(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func simpleJavaClassName(className string) string {
	className = strings.TrimSpace(className)
	if className == "" {
		return ""
	}
	parts := strings.Split(className, ".")
	return parts[len(parts)-1]
}

func collectJavaFiles(projectPath, module string) ([]string, []string, error) {
	searchRoots := []string{projectPath}
	if module != "" {
		moduleRoot := filepath.Join(projectPath, module)
		if stat, err := os.Stat(moduleRoot); err == nil && stat.IsDir() {
			searchRoots = append([]string{moduleRoot}, searchRoots...)
		}
	}

	seen := map[string]bool{}
	var javaFiles []string
	var testFiles []string
	for _, root := range searchRoots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "target" || name == ".idea" {
					return filepath.SkipDir
				}
				return nil
			}
			if seen[path] || !strings.HasSuffix(path, ".java") {
				return nil
			}
			seen[path] = true
			javaFiles = append(javaFiles, path)
			if strings.Contains(path, string(filepath.Separator)+"src"+string(filepath.Separator)+"test"+string(filepath.Separator)+"java"+string(filepath.Separator)) {
				testFiles = append(testFiles, path)
			}
			return nil
		})
		if err != nil {
			return nil, nil, fmt.Errorf("扫描项目文件失败: %w", err)
		}
	}

	sort.Strings(javaFiles)
	sort.Strings(testFiles)
	return javaFiles, testFiles, nil
}

func findFileByBase(files []string, base string) string {
	for _, file := range files {
		if filepath.Base(file) == base {
			return file
		}
	}
	return ""
}

func findImplementationFile(files []string, simpleName string) string {
	if file := findFileByBase(files, simpleName+"Impl.java"); file != "" {
		return file
	}
	needle := "implements " + simpleName
	for _, file := range files {
		if strings.Contains(readSnippet(file, collectSnippetLimit), needle) {
			return file
		}
	}
	return ""
}

func findApplicationFile(files []string) string {
	for _, file := range files {
		if filepath.Base(file) != "Application.java" {
			continue
		}
		content := readSnippet(file, collectSnippetLimit)
		if strings.Contains(content, "class Application") || strings.Contains(content, "@SpringBootApplication") {
			return file
		}
	}
	return ""
}

func snippetForMethod(file, methodName string) string {
	if file == "" {
		return ""
	}
	contentBytes, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	content := string(contentBytes)
	idx := strings.Index(content, methodName+"(")
	if idx < 0 {
		return readSnippet(file, collectSnippetLimit)
	}

	start := findMethodStart(content, idx)
	end := findMethodEnd(content, idx)
	if end <= start {
		end = lineWindowEnd(content, idx, 8)
	}

	snippet := strings.TrimSpace(content[start:end])
	if len(snippet) > collectSnippetLimit {
		snippet = snippet[:collectSnippetLimit] + "\n...[snippet truncated]..."
	}
	return snippet
}

func findMethodStart(content string, methodIndex int) int {
	lineStart := strings.LastIndex(content[:methodIndex], "\n")
	if lineStart < 0 {
		lineStart = 0
	}
	start := lineStart
	linesBefore := strings.Split(content[:lineStart], "\n")
	for i := len(linesBefore) - 1; i >= 0 && i >= len(linesBefore)-8; i-- {
		line := strings.TrimSpace(linesBefore[i])
		if strings.HasPrefix(line, "@") || strings.HasPrefix(line, "public ") || strings.HasPrefix(line, "private ") || strings.HasPrefix(line, "protected ") {
			start = len(strings.Join(linesBefore[:i], "\n"))
			if i > 0 {
				start++
			}
		}
	}
	return start
}

func findMethodEnd(content string, methodIndex int) int {
	brace := strings.Index(content[methodIndex:], "{")
	semicolon := strings.Index(content[methodIndex:], ";")
	if brace < 0 || (semicolon >= 0 && semicolon < brace) {
		return lineWindowEnd(content, methodIndex, 2)
	}

	pos := methodIndex + brace
	depth := 0
	for i := pos; i < len(content); i++ {
		switch content[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return lineWindowEnd(content, methodIndex, 16)
}

func lineWindowEnd(content string, index, lines int) int {
	end := index
	for i := 0; i < lines; i++ {
		next := strings.Index(content[end:], "\n")
		if next < 0 {
			return len(content)
		}
		end += next + 1
	}
	return end
}

func extractDTOTypeNames(text string) []string {
	re := regexp.MustCompile(`\b([A-Z][A-Za-z0-9_]*(?:Req|Resp|DTO|VO|BO|Param|Command|Query))\b`)
	seen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			seen[m[1]] = true
		}
	}
	var names []string
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func findFilesByTypeNames(files []string, names []string) []string {
	nameSet := map[string]bool{}
	for _, name := range names {
		nameSet[name+".java"] = true
	}
	var result []string
	for _, file := range files {
		if nameSet[filepath.Base(file)] {
			result = append(result, file)
		}
	}
	return result
}

func extractMapperTypeNames(text string) []string {
	re := regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*Mapper)\b`)
	seen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		if len(m) < 2 {
			continue
		}
		name := upperFirst(m[1])
		if name != "" {
			seen[name] = true
		}
	}
	var names []string
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func upperFirst(value string) string {
	if value == "" {
		return ""
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

func findMapperFiles(files []string, mapperNames []string, methodName, targetSimpleName string, dtoNames []string) []string {
	seen := map[string]bool{}
	var result []string

	for _, file := range findFilesByTypeNames(files, mapperNames) {
		if !seen[file] {
			seen[file] = true
			result = append(result, file)
		}
	}

	hints := mapperSearchHints(methodName, targetSimpleName, dtoNames)
	type scoredFile struct {
		path  string
		score int
	}
	var scored []scoredFile
	for _, file := range files {
		if seen[file] || !isMapperFile(file) {
			continue
		}
		score := mapperFileScore(file, hints)
		if score > 0 {
			scored = append(scored, scoredFile{path: file, score: score})
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return scored[i].path < scored[j].path
		}
		return scored[i].score > scored[j].score
	})

	for _, candidate := range scored {
		if len(result) >= 8 {
			break
		}
		result = append(result, candidate.path)
	}
	return result
}

func isMapperFile(file string) bool {
	base := filepath.Base(file)
	if !strings.HasSuffix(base, "Mapper.java") {
		return false
	}
	normalized := filepath.ToSlash(file)
	return strings.Contains(normalized, "/repository/db/") ||
		strings.Contains(normalized, "/mapper/") ||
		strings.Contains(normalized, "/infrastructure/")
}

func mapperSearchHints(methodName, targetSimpleName string, dtoNames []string) []string {
	seen := map[string]bool{}
	var hints []string
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if len(value) < 4 || seen[value] {
			return
		}
		seen[value] = true
		hints = append(hints, value)
	}

	for _, token := range splitJavaIdentifier(methodName) {
		add(token)
	}
	for _, token := range splitJavaIdentifier(targetSimpleName) {
		add(token)
	}
	for _, name := range dtoNames {
		for _, token := range splitJavaIdentifier(name) {
			add(token)
		}
	}
	return hints
}

func mapperFileScore(file string, hints []string) int {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(file), ".java"))
	content := strings.ToLower(readSnippet(file, 5000))
	score := 0
	for _, hint := range hints {
		if strings.Contains(base, hint) {
			score += 3
		}
		if strings.Contains(content, hint) {
			score++
		}
	}
	if strings.Contains(content, "selectbyexample") || strings.Contains(content, "insert") || strings.Contains(content, "update") {
		score++
	}
	return score
}

func normalizeExpectedTables(tables []string) []string {
	seen := map[string]bool{}
	var result []string
	for _, table := range tables {
		table = strings.Trim(table, "`'\" ，,。；;：:")
		if table == "" {
			continue
		}
		lower := strings.ToLower(table)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		result = append(result, table)
	}
	return result
}

func findMapperFilesByTableHints(files []string, tableHints []string) []string {
	if len(tableHints) == 0 {
		return nil
	}
	type scoredFile struct {
		path  string
		score int
	}
	var scored []scoredFile
	for _, file := range files {
		if !isMapperFile(file) {
			continue
		}
		score := mapperTableHintScore(file, tableHints)
		if score > 0 {
			scored = append(scored, scoredFile{path: file, score: score})
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return scored[i].path < scored[j].path
		}
		return scored[i].score > scored[j].score
	})

	var result []string
	for _, candidate := range scored {
		if len(result) >= 8 {
			break
		}
		result = append(result, candidate.path)
	}
	return result
}

func mapperTableHintScore(file string, tableHints []string) int {
	base := normalizeMapperHint(filepath.Base(file))
	path := normalizeMapperHint(filepath.ToSlash(file))
	content := normalizeMapperHint(readSnippet(file, 5000))
	score := 0
	for _, table := range tableHints {
		tableNorm := normalizeMapperHint(table)
		if tableNorm == "" {
			continue
		}
		if strings.Contains(base, tableNorm) {
			score += 100
		}
		if strings.Contains(path, tableNorm) {
			score += 80
		}
		if strings.Contains(content, tableNorm) {
			score += 40
		}
		tokens := meaningfulTableTokens(table)
		if len(tokens) > 0 && containsAllMapperTokens(base, tokens) {
			score += 70
		}
		if len(tokens) > 0 && containsAllMapperTokens(path, tokens) {
			score += 30
		}
	}
	return score
}

func normalizeMapperHint(value string) string {
	value = strings.ToLower(value)
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func meaningfulTableTokens(table string) []string {
	raw := strings.FieldsFunc(strings.ToLower(table), func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == ' '
	})
	stop := map[string]bool{
		"t": true, "tb": true, "tbl": true, "txsh": true, "tuxi": true,
	}
	var tokens []string
	for _, token := range raw {
		token = strings.TrimSpace(token)
		if len(token) < 3 || stop[token] {
			continue
		}
		tokens = append(tokens, normalizeMapperHint(token))
	}
	return tokens
}

func containsAllMapperTokens(value string, tokens []string) bool {
	for _, token := range tokens {
		if token == "" {
			continue
		}
		if !strings.Contains(value, token) {
			return false
		}
	}
	return true
}

func mergeUniqueStrings(primary []string, secondary []string) []string {
	seen := map[string]bool{}
	var result []string
	for _, item := range append(primary, secondary...) {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		result = append(result, item)
	}
	return result
}

func splitJavaIdentifier(value string) []string {
	if value == "" {
		return nil
	}

	var result []string
	var token strings.Builder
	for i, r := range value {
		isBoundary := i > 0 && r >= 'A' && r <= 'Z' && token.Len() > 0
		if isBoundary {
			result = append(result, strings.ToLower(token.String()))
			token.Reset()
		}
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			token.WriteRune(r)
			continue
		}
		if token.Len() > 0 {
			result = append(result, strings.ToLower(token.String()))
			token.Reset()
		}
	}
	if token.Len() > 0 {
		result = append(result, strings.ToLower(token.String()))
	}
	return result
}

func findExistingTests(testFiles []string, simpleName, methodName string) []string {
	var scored []string
	for _, file := range testFiles {
		content := readSnippet(file, collectSnippetLimit)
		if strings.Contains(content, methodName) || strings.Contains(content, simpleName) {
			scored = append(scored, file)
		}
	}
	sort.Strings(scored)
	if len(scored) > 5 {
		return scored[:5]
	}
	return scored
}

func findRelatedFiles(javaFiles []string, simpleName, methodName string, files collectFiles) []string {
	excluded := map[string]bool{
		files.InterfaceFile:      true,
		files.ImplementationFile: true,
	}
	for _, file := range files.DTOFiles {
		excluded[file] = true
	}
	for _, file := range files.ExistingTestFiles {
		excluded[file] = true
	}

	var result []string
	for _, file := range javaFiles {
		if excluded[file] {
			continue
		}
		base := filepath.Base(file)
		if strings.Contains(base, simpleName) || strings.Contains(readSnippet(file, 3000), methodName) {
			result = append(result, file)
		}
		if len(result) >= 10 {
			break
		}
	}
	return result
}

func suggestTestLocation(projectPath, module, methodName string, files collectFiles) suggestedTestTarget {
	if len(files.ExistingTestFiles) > 0 {
		return suggestedTestTarget{
			Module:     inferModule(projectPath, files.ExistingTestFiles[0]),
			TestClass:  strings.TrimSuffix(filepath.Base(files.ExistingTestFiles[0]), ".java"),
			TestMethod: methodName + "Test",
			TestFile:   files.ExistingTestFiles[0],
		}
	}
	if files.ApplicationFile != "" {
		appModule := inferModule(projectPath, files.ApplicationFile)
		appPackage := inferJavaPackage(files.ApplicationFile)
		testRoot := filepath.Join(projectPath, appModule, "src", "test", "java")
		if appPackage != "" {
			testRoot = filepath.Join(testRoot, filepath.FromSlash(strings.ReplaceAll(appPackage, ".", "/")))
		}
		return suggestedTestTarget{
			Module:     appModule,
			TestMethod: methodName + "Test",
			TestFile:   testRoot,
		}
	}
	if module == "" {
		module = "entry"
	}
	return suggestedTestTarget{
		Module:     module,
		TestMethod: methodName + "Test",
		TestFile:   filepath.Join(projectPath, module, "src", "test", "java"),
	}
}

func inferJavaPackage(file string) string {
	content := readSnippet(file, 2000)
	re := regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z0-9_.]+)\s*;`)
	match := re.FindStringSubmatch(content)
	if len(match) < 2 {
		return ""
	}
	return match[1]
}

func inferModule(projectPath, file string) string {
	rel, err := filepath.Rel(projectPath, file)
	if err != nil {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) > 0 {
		return parts[0]
	}
	return ""
}

func readSnippet(file string, limit int) string {
	if file == "" {
		return ""
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	if len(content) > limit {
		return string(content[:limit]) + "\n...[content truncated]..."
	}
	return string(content)
}
