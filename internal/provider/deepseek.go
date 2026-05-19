package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go-tiny-claw/internal/config"
	"go-tiny-claw/internal/schema"
)

const (
	defaultDeepSeekBaseURL = "https://api.deepseek.com"
	defaultDeepSeekModel   = "deepseek-v4-flash"
	defaultDeepSeekTimeout = 300 * time.Second
)

type DeepSeekProvider struct {
	apiKey     string
	baseURL    string
	model      string
	httpClient *http.Client
}

func NewDeepSeekProvider(cfg config.DeepSeekConfig) (*DeepSeekProvider, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("缺少 deepseek.apiKey 配置")
	}

	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = defaultDeepSeekBaseURL
	}

	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = defaultDeepSeekModel
	}

	return &DeepSeekProvider{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   model,
		httpClient: &http.Client{
			Timeout: defaultDeepSeekTimeout,
		},
	}, nil
}

func (p *DeepSeekProvider) Name() string {
	return "DeepSeek/" + p.model
}

type deepSeekRequest struct {
	Model    string            `json:"model"`
	Messages []deepSeekMessage `json:"messages"`
	Tools    []deepSeekTool    `json:"tools,omitempty"`
	Stream   bool              `json:"stream"`
}

type deepSeekMessage struct {
	Role             string             `json:"role"`
	Content          string             `json:"content,omitempty"`
	ReasoningContent string             `json:"reasoning_content,omitempty"`
	ToolCallID       string             `json:"tool_call_id,omitempty"`
	ToolCalls        []deepSeekToolCall `json:"tool_calls,omitempty"`
}

type deepSeekTool struct {
	Type     string               `json:"type"`
	Function deepSeekToolFunction `json:"function"`
}

type deepSeekToolFunction struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Parameters  interface{} `json:"parameters,omitempty"`
}

type deepSeekToolCall struct {
	ID       string                   `json:"id,omitempty"`
	Type     string                   `json:"type"`
	Function deepSeekToolCallFunction `json:"function"`
	Index    int                      `json:"index,omitempty"`
}

type deepSeekToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type deepSeekResponse struct {
	Choices []struct {
		Message struct {
			Role             string             `json:"role"`
			Content          string             `json:"content"`
			ReasoningContent string             `json:"reasoning_content"`
			ToolCalls        []deepSeekToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error,omitempty"`
}

func (p *DeepSeekProvider) Generate(ctx context.Context, messages []schema.Message, availableTools []schema.ToolDefinition) (*schema.Message, error) {
	reqBody := deepSeekRequest{
		Model:    p.model,
		Messages: buildDeepSeekMessages(messages),
		Tools:    buildDeepSeekTools(availableTools),
		Stream:   false,
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("序列化 DeepSeek 请求失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("创建 DeepSeek 请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 DeepSeek 失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取 DeepSeek 响应失败: %w", err)
	}

	var parsed deepSeekResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 DeepSeek 响应失败: %w; 原始响应: %s", err, string(body))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if parsed.Error != nil {
			return nil, fmt.Errorf("DeepSeek HTTP %d: %s", resp.StatusCode, parsed.Error.Message)
		}
		return nil, fmt.Errorf("DeepSeek HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("DeepSeek 返回错误: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("DeepSeek 响应中没有 choices")
	}

	msg := parsed.Choices[0].Message
	return &schema.Message{
		Role:             schema.RoleAssistant,
		Content:          msg.Content,
		ReasoningContent: msg.ReasoningContent,
		ToolCalls:        parseDeepSeekToolCalls(msg.ToolCalls),
	}, nil
}

func buildDeepSeekMessages(history []schema.Message) []deepSeekMessage {
	output := make([]deepSeekMessage, 0, len(history))
	knownToolCallIDs := map[string]bool{}
	for _, msg := range history {
		content := strings.TrimSpace(msg.Content)
		reasoningContent := strings.TrimSpace(msg.ReasoningContent)
		if content == "" && reasoningContent == "" && len(msg.ToolCalls) == 0 {
			continue
		}

		ds := deepSeekMessage{
			Content:          content,
			ReasoningContent: reasoningContent,
		}
		if msg.ToolCallID != "" {
			if !knownToolCallIDs[msg.ToolCallID] {
				continue
			}
			ds.Role = "tool"
			ds.ToolCallID = msg.ToolCallID
		} else {
			ds.Role = string(msg.Role)
		}
		if len(msg.ToolCalls) > 0 {
			ds.ToolCalls = buildDeepSeekAssistantToolCalls(msg.ToolCalls)
			for _, call := range msg.ToolCalls {
				if call.ID != "" {
					knownToolCallIDs[call.ID] = true
				}
			}
		}
		output = append(output, ds)
	}
	return output
}

func buildDeepSeekTools(tools []schema.ToolDefinition) []deepSeekTool {
	if len(tools) == 0 {
		return nil
	}
	output := make([]deepSeekTool, 0, len(tools))
	for _, tool := range tools {
		output = append(output, deepSeekTool{
			Type: "function",
			Function: deepSeekToolFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.InputSchema,
			},
		})
	}
	return output
}

func buildDeepSeekAssistantToolCalls(toolCalls []schema.ToolCall) []deepSeekToolCall {
	output := make([]deepSeekToolCall, 0, len(toolCalls))
	for idx, call := range toolCalls {
		output = append(output, deepSeekToolCall{
			ID:   call.ID,
			Type: "function",
			Function: deepSeekToolCallFunction{
				Name:      call.Name,
				Arguments: string(call.Arguments),
			},
			Index: idx,
		})
	}
	return output
}

func parseDeepSeekToolCalls(toolCalls []deepSeekToolCall) []schema.ToolCall {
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
		id := strings.TrimSpace(tc.ID)
		if id == "" {
			id = fmt.Sprintf("deepseek_tool_%d", idx+1)
		}
		result = append(result, schema.ToolCall{
			ID:        id,
			Name:      tc.Function.Name,
			Arguments: args,
		})
	}
	return result
}
