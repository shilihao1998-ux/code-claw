package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type webRunRequest struct {
	Prompt string `json:"prompt"`
}

type webRunResponse struct {
	TaskID string `json:"taskId"`
}

type webTaskLogsResponse struct {
	TaskID string   `json:"taskId"`
	Lines  []string `json:"lines"`
	Offset int      `json:"offset"`
	Done   bool     `json:"done"`
	Error  string   `json:"error,omitempty"`
}

type webTask struct {
	id     string
	prompt string
	lines  []string
	done   bool
	err    string
	mu     sync.Mutex
}

type webTaskManager struct {
	workDir string
	tasks   map[string]*webTask
	mu      sync.Mutex
}

type webBrowseEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
}

type webBrowseResponse struct {
	Path    string           `json:"path"`
	Parent  string           `json:"parent,omitempty"`
	Roots   []string         `json:"roots,omitempty"`
	Entries []webBrowseEntry `json:"entries,omitempty"`
}

type webResolveFolderResponse struct {
	Name    string           `json:"name"`
	Matches []webBrowseEntry `json:"matches,omitempty"`
	Message string           `json:"message,omitempty"`
}

type webChoosePathResponse struct {
	Path string `json:"path"`
}

func runWeb(ctx context.Context, workDir string, addr string, info runtimeInfo, allowedRoots []string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = "127.0.0.1:18080"
	}
	allowedRoots = normalizeWebAllowedRoots(allowedRoots)
	taskManager := newWebTaskManager(workDir)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, webIndexHTML(info))
	})
	mux.HandleFunc("/api/browse", func(w http.ResponseWriter, r *http.Request) {
		runWebBrowse(w, r, allowedRoots)
	})
	mux.HandleFunc("/api/resolve-folder", func(w http.ResponseWriter, r *http.Request) {
		runWebResolveFolder(w, r, allowedRoots)
	})
	mux.HandleFunc("/api/choose-folder", func(w http.ResponseWriter, r *http.Request) {
		runWebChooseFolder(w, r, allowedRoots)
	})
	mux.HandleFunc("/api/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		runWebTask(ctx, w, r, taskManager)
	})
	mux.HandleFunc("/api/task/logs", func(w http.ResponseWriter, r *http.Request) {
		runWebTaskLogs(w, r, taskManager)
	})

	server := &http.Server{
		Addr:    addr,
		Handler: mux,
	}
	go func() {
		<-ctx.Done()
		_ = server.Shutdown(context.Background())
	}()

	fmt.Printf("TestHarness Web Console 已启动: http://%s\n", addr)
	fmt.Println("终端功能仍然保留；Web 页面提交任务后会复用现有 -prompt 执行逻辑。")
	return server.ListenAndServe()
}

func runWebBrowse(w http.ResponseWriter, r *http.Request, allowedRoots []string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		writeBrowseJSON(w, webBrowseResponse{
			Roots: rootsForBrowse(allowedRoots),
		})
		return
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		http.Error(w, "invalid path: "+err.Error(), http.StatusBadRequest)
		return
	}
	absPath = filepath.Clean(absPath)
	if !isWebPathAllowed(absPath, allowedRoots) {
		http.Error(w, "path is outside allowed roots: "+absPath, http.StatusForbidden)
		return
	}

	stat, err := os.Stat(absPath)
	if err != nil {
		http.Error(w, "stat path failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !stat.IsDir() {
		writeBrowseJSON(w, webBrowseResponse{
			Path: absPath,
		})
		return
	}

	dirEntries, err := os.ReadDir(absPath)
	if err != nil {
		http.Error(w, "read dir failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	entries := make([]webBrowseEntry, 0, len(dirEntries))
	for _, entry := range dirEntries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") && name != ".mvn" {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && !isUsefulPromptFile(name) {
			continue
		}
		entries = append(entries, webBrowseEntry{
			Name:  name,
			Path:  filepath.Join(absPath, name),
			IsDir: isDir,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	parent := filepath.Dir(absPath)
	if parent == absPath || !isWebPathAllowed(parent, allowedRoots) {
		parent = ""
	}
	writeBrowseJSON(w, webBrowseResponse{
		Path:    absPath,
		Parent:  parent,
		Entries: entries,
	})
}

func writeBrowseJSON(w http.ResponseWriter, resp webBrowseResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func runWebResolveFolder(w http.ResponseWriter, r *http.Request, allowedRoots []string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "name 不能为空", http.StatusBadRequest)
		return
	}
	name = filepath.Base(filepath.Clean(name))
	if name == "." || name == string(filepath.Separator) {
		http.Error(w, "非法文件夹名", http.StatusBadRequest)
		return
	}

	matches := resolveFolderByName(name, allowedRoots, 80)
	message := ""
	switch len(matches) {
	case 0:
		message = "没有在允许目录里找到同名文件夹，请使用本地目录选择器手动选择。"
	case 1:
		message = "已唯一匹配到本地项目路径。"
	default:
		message = "找到多个同名文件夹，请选择一个。"
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(webResolveFolderResponse{
		Name:    name,
		Matches: matches,
		Message: message,
	})
}

func runWebChooseFolder(w http.ResponseWriter, r *http.Request, allowedRoots []string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	script := `POSIX path of (choose folder with prompt "请选择项目文件夹")`
	output, err := exec.Command("osascript", "-e", script).Output()
	if err != nil {
		http.Error(w, "选择项目已取消或打开失败: "+err.Error(), http.StatusBadRequest)
		return
	}

	path := filepath.Clean(strings.TrimSpace(string(output)))
	if path == "" {
		http.Error(w, "未选择项目路径", http.StatusBadRequest)
		return
	}
	if !isWebPathAllowed(path, allowedRoots) {
		http.Error(w, "选择的项目不在允许目录内: "+path, http.StatusForbidden)
		return
	}
	if stat, err := os.Stat(path); err != nil || !stat.IsDir() {
		http.Error(w, "选择的路径不是有效目录: "+path, http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(webChoosePathResponse{Path: path})
}

func resolveFolderByName(name string, roots []string, limit int) []webBrowseEntry {
	nameLower := strings.ToLower(strings.TrimSpace(name))
	if nameLower == "" {
		return nil
	}
	var matches []webBrowseEntry
	for _, root := range roots {
		if len(matches) >= limit {
			break
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			base := d.Name()
			if strings.HasPrefix(base, ".") && base != ".mvn" && path != root {
				return filepath.SkipDir
			}
			if strings.EqualFold(base, nameLower) {
				matches = append(matches, webBrowseEntry{
					Name:  base,
					Path:  path,
					IsDir: true,
				})
				if len(matches) >= limit {
					return filepath.SkipAll
				}
			}
			return nil
		})
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return matches[i].Path < matches[j].Path
	})
	return matches
}

func newWebTaskManager(workDir string) *webTaskManager {
	return &webTaskManager{
		workDir: workDir,
		tasks:   map[string]*webTask{},
	}
}

func runWebTask(ctx context.Context, w http.ResponseWriter, r *http.Request, manager *webTaskManager) {
	var req webRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" {
		http.Error(w, "prompt 不能为空", http.StatusBadRequest)
		return
	}

	task := manager.start(ctx, req.Prompt)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(webRunResponse{TaskID: task.id})
}

func runWebTaskLogs(w http.ResponseWriter, r *http.Request, manager *webTaskManager) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	taskID := strings.TrimSpace(r.URL.Query().Get("id"))
	offset := parseNonNegativeInt(r.URL.Query().Get("offset"))
	if taskID == "" {
		http.Error(w, "task id 不能为空", http.StatusBadRequest)
		return
	}
	task := manager.get(taskID)
	if task == nil {
		http.Error(w, "任务不存在: "+taskID, http.StatusNotFound)
		return
	}
	lines, nextOffset, done, errText := task.snapshot(offset)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(webTaskLogsResponse{
		TaskID: taskID,
		Lines:  lines,
		Offset: nextOffset,
		Done:   done,
		Error:  errText,
	})
}

func (m *webTaskManager) start(ctx context.Context, prompt string) *webTask {
	task := &webTask{
		id:     fmt.Sprintf("task-%d", time.Now().UnixNano()),
		prompt: prompt,
	}
	m.mu.Lock()
	m.tasks[task.id] = task
	m.mu.Unlock()

	go task.run(ctx, m.workDir)
	return task
}

func (m *webTaskManager) get(id string) *webTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tasks[id]
}

func (t *webTask) run(ctx context.Context, workDir string) {
	t.appendLine("[Web] 开始执行任务")
	t.appendLine("[Web] 工作目录: " + workDir)
	t.appendLine("[Web] Prompt: " + t.prompt)
	t.appendLine("")

	executable, err := os.Executable()
	if err != nil {
		t.finish("[Web] 获取当前可执行文件失败: " + err.Error())
		return
	}

	cmd := exec.CommandContext(ctx, executable, "-prompt", t.prompt)
	cmd.Dir = workDir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.finish("[Web] 获取 stdout 失败: " + err.Error())
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.finish("[Web] 获取 stderr 失败: " + err.Error())
		return
	}

	if err := cmd.Start(); err != nil {
		t.finish("[Web] 启动任务失败: " + err.Error())
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go streamCommandOutput(stdout, t, &wg)
	go streamCommandOutput(stderr, t, &wg)

	waitErr := cmd.Wait()
	wg.Wait()

	if waitErr != nil {
		t.appendLine("")
		t.finish("[Web] 任务执行失败: " + waitErr.Error())
		return
	}
	t.appendLine("")
	t.finish("[Web] 任务执行完成")
}

func streamCommandOutput(reader io.Reader, task *webTask, wg *sync.WaitGroup) {
	defer wg.Done()

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		task.appendLine(scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		task.appendLine("[Web] 读取任务输出失败: " + err.Error())
	}
}

func (t *webTask) appendLine(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	const maxTaskLogLines = 20000
	if len(t.lines) > maxTaskLogLines {
		t.lines = append([]string{"[Web] 前面的日志过长，已自动裁剪。"}, t.lines[len(t.lines)-maxTaskLogLines:]...)
	}
}

func (t *webTask) finish(message string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if message != "" {
		t.lines = append(t.lines, message)
		if strings.Contains(message, "失败") {
			t.err = message
		}
	}
	t.done = true
}

func (t *webTask) snapshot(offset int) ([]string, int, bool, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if offset < 0 {
		offset = 0
	}
	if offset > len(t.lines) {
		offset = len(t.lines)
	}
	lines := append([]string{}, t.lines[offset:]...)
	return lines, len(t.lines), t.done, t.err
}

func parseNonNegativeInt(value string) int {
	var output int
	for _, ch := range strings.TrimSpace(value) {
		if ch < '0' || ch > '9' {
			return 0
		}
		output = output*10 + int(ch-'0')
	}
	return output
}

func normalizeWebAllowedRoots(roots []string) []string {
	seen := map[string]bool{}
	var output []string
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		absRoot = filepath.Clean(absRoot)
		if seen[absRoot] {
			continue
		}
		seen[absRoot] = true
		output = append(output, absRoot)
	}
	sort.Strings(output)
	return output
}

func rootsForBrowse(roots []string) []string {
	output := make([]string, 0, len(roots))
	for _, root := range roots {
		if stat, err := os.Stat(root); err == nil && stat.IsDir() {
			output = append(output, root)
		}
	}
	return output
}

func isWebPathAllowed(path string, roots []string) bool {
	path = filepath.Clean(path)
	for _, root := range roots {
		if webPathInside(path, root) {
			return true
		}
	}
	return false
}

func webPathInside(path string, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isUsefulPromptFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".md") ||
		strings.HasSuffix(lower, ".txt") ||
		strings.HasSuffix(lower, ".json")
}

func webIndexHTML(info runtimeInfo) string {
	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>TestHarness Agent Console</title>
  <style>
    :root {
      --bg: #f4efe5;
      --panel: #fffaf0;
      --ink: #1c201b;
      --muted: #697164;
      --line: #dacfb8;
      --accent: #0f766e;
      --accent-2: #d97706;
      --console: #101513;
      --console-ink: #d7f7df;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      color: var(--ink);
      font-family: ui-serif, Georgia, "Songti SC", "Noto Serif CJK SC", serif;
      background:
        radial-gradient(circle at 12%% 14%%, rgba(15, 118, 110, .16), transparent 28%%),
        radial-gradient(circle at 84%% 10%%, rgba(217, 119, 6, .15), transparent 26%%),
        linear-gradient(135deg, #f8f0df 0%%, #eef3e4 100%%);
    }
    .shell {
      width: min(1180px, calc(100vw - 32px));
      margin: 0 auto;
      padding: 32px 0;
    }
    .hero {
      display: grid;
      grid-template-columns: 1.05fr .95fr;
      gap: 20px;
      align-items: stretch;
      margin-bottom: 20px;
    }
    .card {
      border: 1px solid var(--line);
      background: rgba(255, 250, 240, .82);
      border-radius: 26px;
      box-shadow: 0 22px 70px rgba(55, 48, 36, .12);
      backdrop-filter: blur(12px);
    }
    .intro {
      padding: 28px;
    }
    h1 {
      margin: 0 0 10px;
      font-size: clamp(34px, 5vw, 62px);
      line-height: .95;
      letter-spacing: -0.055em;
    }
    .sub {
      color: var(--muted);
      font-size: 16px;
      line-height: 1.7;
      margin: 0;
    }
    .runtime {
      padding: 22px;
      display: grid;
      align-content: center;
      gap: 12px;
    }
    .pill {
      border: 1px solid var(--line);
      border-radius: 999px;
      padding: 10px 14px;
      background: rgba(255,255,255,.48);
      color: var(--muted);
      font-size: 14px;
      overflow-wrap: anywhere;
    }
    .workspace {
      display: grid;
      grid-template-columns: .9fr 1.1fr;
      gap: 20px;
      min-height: 620px;
    }
    .input {
      padding: 20px;
      display: flex;
      flex-direction: column;
      gap: 14px;
    }
    label {
      font-weight: 700;
      letter-spacing: .04em;
      color: var(--accent);
    }
    .field-grid {
      display: grid;
      grid-template-columns: 1fr 1fr;
      gap: 12px;
    }
    .field {
      display: flex;
      flex-direction: column;
      gap: 6px;
    }
    .field.full {
      grid-column: 1 / -1;
    }
    .field span, .small-label {
      color: var(--muted);
      font-size: 12px;
      font-weight: 800;
      letter-spacing: .06em;
      text-transform: uppercase;
    }
    input {
      width: 100%%;
      border: 1px solid var(--line);
      border-radius: 14px;
      padding: 11px 12px;
      background: rgba(255,255,255,.72);
      color: var(--ink);
      font: 13px/1.45 ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
      outline: none;
    }
    input:focus {
      border-color: var(--accent);
      box-shadow: 0 0 0 4px rgba(15, 118, 110, .12);
    }
    .mode-tabs {
      display: grid;
      grid-template-columns: repeat(3, 1fr);
      gap: 8px;
    }
    .mode-tab {
      border: 1px solid var(--line);
      background: rgba(255,255,255,.56);
      color: var(--muted);
      box-shadow: none;
      border-radius: 16px;
      padding: 10px 12px;
    }
    .mode-tab.active {
      color: white;
      border-color: transparent;
      background: linear-gradient(135deg, var(--accent), #115e59);
      box-shadow: 0 12px 28px rgba(15, 118, 110, .20);
    }
    .drop-zone {
      border: 1px dashed rgba(15, 118, 110, .45);
      border-radius: 18px;
      padding: 14px;
      background: rgba(15, 118, 110, .06);
      color: var(--muted);
      font-size: 13px;
      line-height: 1.6;
    }
    .drop-zone.dragover {
      border-color: var(--accent);
      background: rgba(15, 118, 110, .13);
    }
    .mini {
      padding: 7px 10px;
      font-size: 12px;
      box-shadow: none;
    }
    .candidate-list {
      display: grid;
      gap: 8px;
      margin-top: 10px;
    }
    textarea {
      width: 100%%;
      min-height: 170px;
      resize: vertical;
      border: 1px solid var(--line);
      border-radius: 18px;
      padding: 16px;
      background: rgba(255,255,255,.72);
      color: var(--ink);
      font: 15px/1.65 ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
      outline: none;
    }
    textarea:focus {
      border-color: var(--accent);
      box-shadow: 0 0 0 4px rgba(15, 118, 110, .12);
    }
    .actions {
      display: flex;
      gap: 10px;
      flex-wrap: wrap;
    }
    button {
      border: 0;
      border-radius: 999px;
      padding: 12px 18px;
      cursor: pointer;
      font-weight: 800;
      color: white;
      background: linear-gradient(135deg, var(--accent), #115e59);
      box-shadow: 0 12px 28px rgba(15, 118, 110, .24);
    }
    button.secondary {
      background: #fbf7ec;
      color: var(--ink);
      border: 1px solid var(--line);
      box-shadow: none;
    }
    button:disabled {
      opacity: .58;
      cursor: not-allowed;
    }
    .console-wrap {
      padding: 12px;
      background: #17201d;
      border-radius: 26px;
      border: 1px solid #24332e;
      box-shadow: inset 0 1px 0 rgba(255,255,255,.06), 0 28px 80px rgba(10, 18, 15, .22);
    }
    .console-top {
      display: flex;
      align-items: center;
      gap: 8px;
      padding: 10px 12px 14px;
      color: #9fb8aa;
      font: 13px ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    }
    .dot { width: 10px; height: 10px; border-radius: 50%%; background: #ef4444; }
    .dot:nth-child(2) { background: #f59e0b; }
    .dot:nth-child(3) { background: #22c55e; margin-right: 10px; }
    pre {
      margin: 0;
      min-height: 560px;
      max-height: 72vh;
      overflow: auto;
      white-space: pre-wrap;
      word-break: break-word;
      border-radius: 18px;
      padding: 18px;
      background:
        linear-gradient(rgba(255,255,255,.035) 1px, transparent 1px) 0 0 / 100%% 28px,
        var(--console);
      color: var(--console-ink);
      font: 13px/1.55 ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    }
    @media (max-width: 860px) {
      .hero, .workspace { grid-template-columns: 1fr; }
      textarea { min-height: 260px; }
      pre { min-height: 420px; }
    }
  </style>
</head>
<body>
  <main class="shell">
    <section class="hero">
      <div class="card intro">
        <h1>TestHarness Agent Console</h1>
        <p class="sub">先在本地项目选择器里选项目，再填写类名、方法名和目标文档，页面会自动拼接成终端同款 prompt，并把执行日志实时流到右侧控制台。</p>
      </div>
      <div class="card runtime">
        <div class="pill">模型：%s</div>
        <div class="pill">自动修复器：%s</div>
        <div class="pill">DB Check 修复模型：%s</div>
        <div class="pill">技能：%s</div>
      </div>
    </section>

    <section class="workspace">
      <div class="card input">
        <label>本地项目</label>
        <div id="dropZone" class="drop-zone">
          点击“选择项目”会唤起本机文件夹选择窗口，只读取项目路径，不上传项目文件。
        </div>
        <div class="actions">
          <button id="importFolderBtn" class="secondary" type="button">选择项目</button>
        </div>
        <div id="folderCandidates" class="candidate-list"></div>

        <label>任务类型</label>
        <div class="mode-tabs" role="tablist" aria-label="任务类型">
          <button class="mode-tab" data-mode="code" type="button">只写代码</button>
          <button class="mode-tab active" data-mode="test" type="button">只跑单测</button>
          <button class="mode-tab" data-mode="code_test" type="button">写代码+测试</button>
        </div>

        <div class="field-grid">
          <div class="field full">
            <span>项目地址</span>
            <input id="projectPath" placeholder="/Users/shilihao/Documents/txsh/tuxi-txsh-member" />
          </div>
          <div class="field full">
            <span>需求描述</span>
            <textarea id="requirement" placeholder="只写代码或写代码+测试时填写：例如新增字段校验、修改接口逻辑、补充保存规则等。"></textarea>
          </div>
          <div class="field full">
            <span>目标类</span>
            <input id="targetClass" placeholder="com.zto.tuxi.txsh.member.gateway.pc.MemberRightsConfigGatewayService" />
          </div>
          <div class="field">
            <span>目标方法</span>
            <input id="targetMethod" placeholder="saveMemberBenefit" />
          </div>
          <div class="field">
            <span>目标文档</span>
            <input id="docPath" placeholder="/Users/.../docs/target.md" />
          </div>
        </div>

        <label for="prompt">最终执行内容</label>
        <textarea id="prompt" placeholder="这里会自动拼接，也可以手动修改。"></textarea>
        <div class="actions">
          <button id="composeBtn" class="secondary" type="button">重新拼接</button>
          <button id="runBtn">执行任务</button>
          <button id="clearBtn" class="secondary">清空控制台</button>
        </div>
      </div>

      <div class="console-wrap">
        <div class="console-top">
          <span class="dot"></span><span class="dot"></span><span class="dot"></span>
          <span>live console</span>
        </div>
        <pre id="console">等待执行...</pre>
      </div>
    </section>
  </main>

  <script>
    const projectPathEl = document.getElementById('projectPath');
    const targetClassEl = document.getElementById('targetClass');
    const targetMethodEl = document.getElementById('targetMethod');
    const docPathEl = document.getElementById('docPath');
    const requirementEl = document.getElementById('requirement');
    const promptEl = document.getElementById('prompt');
    const consoleEl = document.getElementById('console');
    const runBtn = document.getElementById('runBtn');
    const clearBtn = document.getElementById('clearBtn');
    const composeBtn = document.getElementById('composeBtn');
    const dropZone = document.getElementById('dropZone');
    const importFolderBtn = document.getElementById('importFolderBtn');
    const folderCandidates = document.getElementById('folderCandidates');
    const modeTabs = Array.from(document.querySelectorAll('.mode-tab'));
    let taskMode = 'test';

    function taskModeLabel() {
      if (taskMode === 'code') return '只写代码';
      if (taskMode === 'code_test') return '写代码+测试';
      return '只跑单测';
    }

    function composePrompt() {
      const projectPath = projectPathEl.value.trim();
      const targetClass = targetClassEl.value.trim();
      const targetMethod = targetMethodEl.value.trim();
      const docPath = docPathEl.value.trim();
      const requirement = requirementEl.value.trim();
      if (!projectPath && !targetClass && !targetMethod && !docPath && !requirement) return;
      const classMethod = targetClass && targetMethod ? targetClass + '#' + targetMethod : targetClass || targetMethod;
      if (taskMode === 'code') {
        promptEl.value = [
          '任务类型：只写代码。',
          projectPath ? '项目路径：' + projectPath : '',
          requirement ? '需求描述：' + requirement : '需求描述：请在这里补充要实现或修改的代码需求。',
          '暂时不需要跑单测。'
        ].filter(Boolean).join('\n\n');
        return;
      }
      if (taskMode === 'code_test') {
        promptEl.value = [
          '任务类型：先实现再测试。',
          projectPath ? '项目路径：' + projectPath : '',
          requirement ? '需求描述：' + requirement : '需求描述：请在这里补充要实现或修改的代码需求。',
          classMethod ? '目标接口：' + classMethod : '',
          '测试目标拼接：如果目标类或目标方法未填写，请在实现完成后根据新增/修改的接口自动整理项目路径、目标类和目标方法，并把它们作为后续单测目标。',
          '测试要求：实现完成后，使用最终确认的项目路径、目标类和目标方法生成或复用接口单测，接口返回必须成功。',
          '结果校验：执行 DB Check，数据库实际结果需要和目标文档一致。',
          docPath ? '目标文档：' + docPath : ''
        ].filter(Boolean).join('\n\n');
        return;
      }
      promptEl.value = [
        '任务类型：只跑单测。',
        '帮我运行一下 ' + projectPath + ' 这个项目的 ' + classMethod + ' 这个方法的单测，',
        docPath ? '结果目标位置在 ' + docPath : ''
      ].filter(Boolean).join('');
    }

    modeTabs.forEach(tab => {
      tab.addEventListener('click', () => {
        taskMode = tab.dataset.mode || 'test';
        modeTabs.forEach(item => item.classList.toggle('active', item === tab));
        composePrompt();
      });
    });

    [projectPathEl, targetClassEl, targetMethodEl, docPathEl, requirementEl].forEach(el => {
      el.addEventListener('input', composePrompt);
    });

    composeBtn.addEventListener('click', composePrompt);

    clearBtn.addEventListener('click', () => {
      consoleEl.textContent = '';
    });

    function setProjectPath(path) {
      projectPathEl.value = path;
      composePrompt();
    }

    function setDocPath(path) {
      docPathEl.value = path;
      composePrompt();
    }

    async function resolveFolderName(folderName) {
      folderName = (folderName || '').trim();
      if (!folderName) {
        dropZone.textContent = '没有识别到文件夹名。';
        return;
      }
      dropZone.textContent = '正在根据文件夹名匹配本地路径：' + folderName;
      folderCandidates.innerHTML = '';
      const resp = await fetch('/api/resolve-folder?name=' + encodeURIComponent(folderName));
      if (!resp.ok) {
        dropZone.textContent = await resp.text();
        return;
      }
      const data = await resp.json();
      if (!data.matches || data.matches.length === 0) {
        dropZone.textContent = data.message || '未找到匹配项目。';
        return;
      }
      if (data.matches.length === 1) {
        setProjectPath(data.matches[0].path);
        dropZone.textContent = '已匹配项目：' + data.matches[0].path;
        return;
      }
      dropZone.textContent = data.message || '找到多个同名项目，请选择一个。';
      data.matches.forEach(match => {
        const item = document.createElement('button');
        item.type = 'button';
        item.className = 'secondary';
        item.textContent = match.path;
        item.onclick = () => {
          setProjectPath(match.path);
          dropZone.textContent = '已选择项目：' + match.path;
          folderCandidates.innerHTML = '';
        };
        folderCandidates.appendChild(item);
      });
    }

    async function chooseProjectFolder() {
      dropZone.textContent = '正在打开本机文件夹选择窗口...';
      folderCandidates.innerHTML = '';
      try {
        const resp = await fetch('/api/choose-folder', {method: 'POST'});
        if (!resp.ok) {
          dropZone.textContent = await resp.text();
          return;
        }
        const data = await resp.json();
        if (!data.path) {
          dropZone.textContent = '没有选择项目路径。';
          return;
        }
        setProjectPath(data.path);
        dropZone.textContent = '已选择项目：' + data.path;
      } catch (err) {
        dropZone.textContent = '打开本机文件夹选择窗口失败：' + err.message;
      }
    }

    importFolderBtn.addEventListener('click', () => {
      chooseProjectFolder();
    });

    dropZone.addEventListener('dragover', event => {
      event.preventDefault();
      dropZone.classList.add('dragover');
    });
    dropZone.addEventListener('dragleave', () => {
      dropZone.classList.remove('dragover');
    });
    dropZone.addEventListener('drop', event => {
      event.preventDefault();
      dropZone.classList.remove('dragover');
      const text = event.dataTransfer.getData('text/plain') || event.dataTransfer.getData('text/uri-list');
      const path = (text || '').trim().split('\n')[0].replace(/^file:\/\//, '');
      if (path.startsWith('/')) {
        setProjectPath(decodeURIComponent(path));
        dropZone.textContent = '已识别路径：' + decodeURIComponent(path);
      } else if (event.dataTransfer.items && event.dataTransfer.items.length > 0) {
        const item = event.dataTransfer.items[0];
        const entry = item.webkitGetAsEntry ? item.webkitGetAsEntry() : null;
        if (entry && entry.isDirectory) {
          resolveFolderName(entry.name);
        } else {
          dropZone.textContent = '浏览器没有提供文件夹路径。请点击“选择项目”唤起本机选择窗口。';
        }
      } else {
        dropZone.textContent = '浏览器没有提供文件夹路径。请点击“选择项目”唤起本机选择窗口。';
      }
    });

    runBtn.addEventListener('click', async () => {
      composePrompt();
      const prompt = promptEl.value.trim();
      if (!prompt) {
        consoleEl.textContent = '请输入任务内容。';
        return;
      }
      runBtn.disabled = true;
      consoleEl.textContent = '';
      try {
        const resp = await fetch('/api/run', {
          method: 'POST',
          headers: {'Content-Type': 'application/json'},
          body: JSON.stringify({prompt})
        });
        if (!resp.ok) {
          consoleEl.textContent = await resp.text();
          return;
        }
        const data = await resp.json();
        if (!data.taskId) {
          consoleEl.textContent = '后端没有返回 taskId。';
          return;
        }
        localStorage.setItem('testHarnessCurrentTaskId', data.taskId);
        await pollTaskLogs(data.taskId, 0);
      } catch (err) {
        consoleEl.textContent += '\n[Web] 请求失败: ' + err.message;
      } finally {
        runBtn.disabled = false;
      }
    });

    async function pollTaskLogs(taskId, offset) {
      let retryCount = 0;
      while (true) {
        try {
          const resp = await fetch('/api/task/logs?id=' + encodeURIComponent(taskId) + '&offset=' + offset);
          if (!resp.ok) {
            throw new Error(await resp.text());
          }
          const data = await resp.json();
          retryCount = 0;
          offset = data.offset || offset;
          localStorage.setItem('testHarnessCurrentTaskOffset', String(offset));
          if (data.lines && data.lines.length > 0) {
            consoleEl.textContent += data.lines.join('\n') + '\n';
            consoleEl.scrollTop = consoleEl.scrollHeight;
          }
          if (data.done) {
            localStorage.removeItem('testHarnessCurrentTaskId');
            localStorage.removeItem('testHarnessCurrentTaskOffset');
            return;
          }
        } catch (err) {
          retryCount += 1;
          consoleEl.textContent += '\n[Web] 日志轮询暂时失败，3 秒后继续重试: ' + err.message + '\n';
          consoleEl.scrollTop = consoleEl.scrollHeight;
          if (retryCount >= 120) {
            consoleEl.textContent += '\n[Web] 连续重试过多，请确认后端服务是否仍在运行。任务如果还在后端执行，刷新页面后可继续查看新日志。\n';
            return;
          }
        }
        await new Promise(resolve => setTimeout(resolve, 1000));
      }
    }
  </script>
</body>
</html>`,
		htmlText(emptyAs(info.ModelName, "unknown")),
		htmlText(emptyAs(info.RepairName, "未启用")),
		htmlText(emptyAs(info.CheckRepairName, emptyAs(info.ModelName, "unknown"))),
		htmlText(skillNames(info.LoadedSkills)),
	)
}

func htmlText(value string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&#34;",
		"'", "&#39;",
	)
	return replacer.Replace(value)
}
