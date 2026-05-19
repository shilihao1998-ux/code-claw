package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"go-tiny-claw/internal/config"
	"go-tiny-claw/internal/schema"
)

const (
	defaultMiniMaxBaseURL = "https://api.minimaxi.com"
	defaultMiniMaxModel   = "MiniMax-M2.7"
)

type MiniMaxProvider struct {
	apiKey     string
	baseURL    string
	model      string
	httpClient *http.Client
}

func (p *MiniMaxProvider) Name() string {
	return "MiniMax/" + p.model
}

type minimaxRequest struct {
	Model    string           `json:"model"`
	Messages []minimaxMessage `json:"messages"`
	Tools    []minimaxTool    `json:"tools,omitempty"`
	Stream   bool             `json:"stream"`
}

type minimaxMessage struct {
	Role       string            `json:"role"`
	Content    string            `json:"content,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`
	ToolCalls  []minimaxToolCall `json:"tool_calls,omitempty"`
}

type minimaxTool struct {
	Type     string              `json:"type"`
	Function minimaxToolFunction `json:"function"`
}

type minimaxToolFunction struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Parameters  interface{} `json:"parameters,omitempty"`
}

type minimaxToolCall struct {
	ID       string                  `json:"id,omitempty"`
	Type     string                  `json:"type"`
	Function minimaxToolCallFunction `json:"function"`
	Index    int                     `json:"index,omitempty"`
}

type minimaxToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type minimaxResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content          string            `json:"content"`
			Role             string            `json:"role"`
			ReasoningContent string            `json:"reasoning_content"`
			ToolCalls        []minimaxToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	BaseResp struct {
		StatusCode int    `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
	} `json:"base_resp"`
}

func NewMiniMaxProvider(cfg config.MiniMaxConfig) (*MiniMaxProvider, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("缺少 minimax.apiKey 配置")
	}

	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = defaultMiniMaxBaseURL
	}

	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = defaultMiniMaxModel
	}

	return &MiniMaxProvider{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   model,
		httpClient: &http.Client{
			Timeout: 120 * time.Second,
		},
	}, nil
}

func (p *MiniMaxProvider) Generate(ctx context.Context, messages []schema.Message, availableTools []schema.ToolDefinition) (*schema.Message, error) {
	reqBody := minimaxRequest{
		Model:    p.model,
		Messages: buildMiniMaxMessages(messages),
		Tools:    buildMiniMaxTools(availableTools),
		Stream:   false,
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("序列化 MiniMax 请求失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/text/chatcompletion_v2", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("创建 MiniMax 请求失败: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 MiniMax 失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取 MiniMax 响应失败: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("MiniMax HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed minimaxResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 MiniMax 响应失败: %w; 原始响应: %s", err, string(body))
	}

	if parsed.BaseResp.StatusCode != 0 {
		return nil, fmt.Errorf("MiniMax 返回错误: %s", parsed.BaseResp.StatusMsg)
	}

	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("MiniMax 响应中没有 choices")
	}

	content := parsed.Choices[0].Message.Content
	result := &schema.Message{
		Role:    schema.RoleAssistant,
		Content: content,
	}

	result.ToolCalls = parseToolCalls(parsed.Choices[0].Message.ToolCalls)
	if len(result.ToolCalls) == 0 {
		result.ToolCalls, result.Content = parseToolCallsFromText(content)
	}

	return result, nil
}

func buildMiniMaxMessages(history []schema.Message) []minimaxMessage {
	output := make([]minimaxMessage, 0, len(history))
	knownToolCallIDs := map[string]bool{}
	for _, msg := range history {
		content := strings.TrimSpace(msg.Content)
		if content == "" && len(msg.ToolCalls) == 0 {
			continue
		}

		mm := minimaxMessage{Content: content}
		if msg.ToolCallID != "" {
			if !knownToolCallIDs[msg.ToolCallID] {
				continue
			}
			mm.Role = "tool"
			mm.ToolCallID = msg.ToolCallID
		} else {
			mm.Role = string(msg.Role)
		}
		if len(msg.ToolCalls) > 0 {
			mm.ToolCalls = buildAssistantToolCalls(msg.ToolCalls)
			for _, call := range msg.ToolCalls {
				if call.ID != "" {
					knownToolCallIDs[call.ID] = true
				}
			}
		}
		output = append(output, mm)
	}

	return output
}

func buildMiniMaxTools(tools []schema.ToolDefinition) []minimaxTool {
	if len(tools) == 0 {
		return nil
	}
	output := make([]minimaxTool, 0, len(tools))
	for _, tool := range tools {
		output = append(output, minimaxTool{
			Type: "function",
			Function: minimaxToolFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.InputSchema,
			},
		})
	}
	return output
}

func buildAssistantToolCalls(toolCalls []schema.ToolCall) []minimaxToolCall {
	output := make([]minimaxToolCall, 0, len(toolCalls))
	for idx, call := range toolCalls {
		output = append(output, minimaxToolCall{
			ID:   call.ID,
			Type: "function",
			Function: minimaxToolCallFunction{
				Name:      call.Name,
				Arguments: string(call.Arguments),
			},
			Index: idx,
		})
	}
	return output
}

func parseToolCalls(toolCalls []minimaxToolCall) []schema.ToolCall {
	if len(toolCalls) == 0 {
		return nil
	}
	result := make([]schema.ToolCall, 0, len(toolCalls))
	for idx, tc := range toolCalls {
		if strings.TrimSpace(tc.Function.Name) == "" {
			continue
		}
		args := json.RawMessage(tc.Function.Arguments)
		if len(args) == 0 {
			args = []byte(`{}`)
		}
		id := tc.ID
		if strings.TrimSpace(id) == "" {
			id = fmt.Sprintf("minimax_tool_%d", idx+1)
		}
		result = append(result, schema.ToolCall{
			ID:        id,
			Name:      tc.Function.Name,
			Arguments: args,
		})
	}
	return result
}

func parseToolCallsFromText(content string) ([]schema.ToolCall, string) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil, content
	}

	nameRe := regexp.MustCompile(`tool\s*=>\s*"([^"]+)"`)
	argsRe := regexp.MustCompile(`args\s*=>\s*\{(?s)(.*)\}`)
	kvRe := regexp.MustCompile(`--([A-Za-z0-9_]+)\s+"([^"]*)"`)

	nameMatch := nameRe.FindStringSubmatch(trimmed)
	argsMatch := argsRe.FindStringSubmatch(trimmed)
	if len(nameMatch) < 2 || len(argsMatch) < 2 {
		return nil, content
	}

	argsMap := map[string]string{}
	for _, m := range kvRe.FindAllStringSubmatch(argsMatch[1], -1) {
		if len(m) == 3 {
			argsMap[m[1]] = m[2]
		}
	}

	argsJSON, err := json.Marshal(argsMap)
	if err != nil {
		return nil, content
	}

	return []schema.ToolCall{
		{
			ID:        "minimax_text_tool_1",
			Name:      nameMatch[1],
			Arguments: argsJSON,
		},
	}, ""
}
