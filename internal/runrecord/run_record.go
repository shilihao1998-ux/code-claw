package runrecord

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type RunRecord struct {
	ID           string    `json:"id"`
	WorkDir      string    `json:"workDir"`
	ArtifactsDir string    `json:"artifactsDir"`
	StartedAt    time.Time `json:"startedAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type Event struct {
	Time    string      `json:"time"`
	Type    string      `json:"type"`
	Message string      `json:"message,omitempty"`
	Data    interface{} `json:"data,omitempty"`
}

func NewRunRecord(workDir string) (*RunRecord, error) {
	workDir = strings.TrimSpace(workDir)
	if workDir == "" {
		return nil, fmt.Errorf("workDir 不能为空")
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("解析 workDir 失败: %w", err)
	}

	now := time.Now()
	id := newRunID(now)
	artifactsDir := filepath.Join(absWorkDir, ".test-harness", "runs", id)
	if err := os.MkdirAll(artifactsDir, 0755); err != nil {
		return nil, fmt.Errorf("创建 RunRecord 目录失败: %w", err)
	}

	run := &RunRecord{
		ID:           id,
		WorkDir:      absWorkDir,
		ArtifactsDir: artifactsDir,
		StartedAt:    now,
		UpdatedAt:    now,
	}
	if err := run.WriteJSON("run.json", run); err != nil {
		return nil, err
	}
	return run, nil
}

func (s *RunRecord) SavePrompt(prompt string) error {
	return s.WriteText("prompt.txt", strings.TrimSpace(prompt)+"\n")
}

func (s *RunRecord) SaveWorkflowResult(result interface{}) error {
	return s.WriteJSON("workflow-result.json", result)
}

func (s *RunRecord) SaveArtifact(name string, content string) error {
	name = safeArtifactName(name)
	if name == "" {
		return fmt.Errorf("artifact name 不能为空")
	}
	return s.WriteText(name, content)
}

func (s *RunRecord) AppendEvent(eventType, message string, data interface{}) error {
	if s == nil {
		return nil
	}
	event := Event{
		Time:    time.Now().Format(time.RFC3339),
		Type:    strings.TrimSpace(eventType),
		Message: strings.TrimSpace(message),
		Data:    data,
	}
	line, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("序列化 run event 失败: %w", err)
	}
	path := filepath.Join(s.ArtifactsDir, "events.jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("打开 events.jsonl 失败: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("写入 events.jsonl 失败: %w", err)
	}
	s.UpdatedAt = time.Now()
	return nil
}

func (s *RunRecord) WriteText(name string, content string) error {
	if s == nil {
		return nil
	}
	path := filepath.Join(s.ArtifactsDir, safeArtifactName(name))
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		return fmt.Errorf("写入 artifact %s 失败: %w", name, err)
	}
	s.UpdatedAt = time.Now()
	return nil
}

func (s *RunRecord) WriteJSON(name string, value interface{}) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 artifact %s 失败: %w", name, err)
	}
	return s.WriteText(name, string(data)+"\n")
}

func newRunID(now time.Time) string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return now.Format("20060102-150405")
	}
	return now.Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

func safeArtifactName(name string) string {
	name = strings.TrimSpace(name)
	name = filepath.Clean(name)
	name = strings.TrimPrefix(name, string(filepath.Separator))
	if name == "." || strings.HasPrefix(name, "..") {
		return ""
	}
	return name
}
