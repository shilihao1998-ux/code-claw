package workflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	StatusSuccess = "success"
	StatusFailed  = "failed"
	StatusError   = "error"
)

type Result struct {
	RunID            string                `json:"runId,omitempty"`
	Workflow         string                `json:"workflow"`
	Kind             string                `json:"kind"`
	Status           string                `json:"status"`
	Message          string                `json:"message,omitempty"`
	StartedAt        string                `json:"startedAt"`
	FinishedAt       string                `json:"finishedAt,omitempty"`
	Target           map[string]string     `json:"target,omitempty"`
	Steps            []StepResult          `json:"steps,omitempty"`
	Implementation   *ImplementationResult `json:"implementation,omitempty"`
	Test             *TestResult           `json:"test,omitempty"`
	Repair           *RepairResult         `json:"repair,omitempty"`
	Check            *CheckResult          `json:"check,omitempty"`
	RunContext       *RunContext           `json:"runContext,omitempty"`
	InterfaceResults []string              `json:"interfaceResults,omitempty"`
	DBVerifyResults  []string              `json:"dbVerifyResults,omitempty"`
}

type StepResult struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type TestResult struct {
	ProjectPath      string `json:"projectPath"`
	TestClass        string `json:"testClass"`
	TestMethod       string `json:"testMethod"`
	Module           string `json:"module"`
	ReusedExisting   bool   `json:"reusedExisting"`
	GeneratedNewTest bool   `json:"generatedNewTest"`
	Passed           bool   `json:"passed"`
	Output           string `json:"output,omitempty"`
}

type ImplementationResult struct {
	Enabled        bool                      `json:"enabled"`
	Passed         bool                      `json:"passed"`
	Summary        string                    `json:"summary,omitempty"`
	ChangedFiles   []string                  `json:"changedFiles,omitempty"`
	NextTestTarget *ImplementationTestTarget `json:"nextTestTarget,omitempty"`
	RawOutput      string                    `json:"rawOutput,omitempty"`
}

type ImplementationTestTarget struct {
	ProjectPath  string `json:"projectPath,omitempty"`
	TargetClass  string `json:"targetClass,omitempty"`
	TargetMethod string `json:"targetMethod,omitempty"`
	Module       string `json:"module,omitempty"`
}

type RepairResult struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider,omitempty"`
	Attempts int    `json:"attempts"`
}

type CheckResult struct {
	Enabled         bool     `json:"enabled"`
	Mode            string   `json:"mode,omitempty"`
	ExpectedDocPath string   `json:"expectedDocPath,omitempty"`
	DBResults       []string `json:"dbResults,omitempty"`
	Status          string   `json:"status,omitempty"`
	Passed          bool     `json:"passed"`
	Summary         string   `json:"summary,omitempty"`
	Differences     []string `json:"differences,omitempty"`
	RawOutput       string   `json:"rawOutput,omitempty"`
}

func NewResult(workflowName, kind string) *Result {
	return &Result{
		Workflow:  workflowName,
		Kind:      kind,
		Status:    StatusSuccess,
		StartedAt: time.Now().Format(time.RFC3339),
	}
}

func (r *Result) AddStep(name, status, message string) {
	r.Steps = append(r.Steps, StepResult{
		Name:    name,
		Status:  status,
		Message: message,
	})
}

func (r *Result) Finish(status, message string) {
	r.Status = status
	r.Message = message
	r.FinishedAt = time.Now().Format(time.RFC3339)
}

func PrintResult(result *Result) {
	if result == nil {
		return
	}
	data, err := json.MarshalIndent(compactResultForPrint(result), "", "  ")
	if err != nil {
		fmt.Printf("[WorkflowResult] 序列化失败: %v\n", err)
		return
	}
	fmt.Println("[WorkflowResult]")
	fmt.Println(string(data))
}

func CompactResult(result *Result) *Result {
	return compactResultForPrint(result)
}

func compactResultForPrint(result *Result) *Result {
	if result == nil {
		return nil
	}
	clone := *result
	if result.Target != nil {
		clone.Target = map[string]string{}
		for key, value := range result.Target {
			clone.Target[key] = value
		}
	}
	if result.Steps != nil {
		clone.Steps = append([]StepResult{}, result.Steps...)
	}
	if result.Implementation != nil {
		implementation := *result.Implementation
		implementation.RawOutput = compactLongText(implementation.RawOutput, 1200)
		implementation.ChangedFiles = compactStringSlice(implementation.ChangedFiles, 1200)
		clone.Implementation = &implementation
	}
	if result.Test != nil {
		test := *result.Test
		test.Output = compactWorkflowOutput(test.Output)
		clone.Test = &test
	}
	if result.Repair != nil {
		repair := *result.Repair
		clone.Repair = &repair
	}
	if result.Check != nil {
		check := *result.Check
		check.RawOutput = compactLongText(check.RawOutput, 1200)
		check.Differences = compactStringSlice(check.Differences, 1200)
		clone.Check = &check
	}
	if result.RunContext != nil {
		runContext := *result.RunContext
		runContext.TestCode = compactLongText(runContext.TestCode, 1200)
		clone.RunContext = &runContext
	}
	clone.InterfaceResults = compactStringSlice(result.InterfaceResults, 1200)
	clone.DBVerifyResults = compactStringSlice(result.DBVerifyResults, 1200)
	return &clone
}

func compactStringSlice(values []string, limit int) []string {
	if values == nil {
		return nil
	}
	output := make([]string, 0, len(values))
	for _, value := range values {
		output = append(output, compactLongText(value, limit))
	}
	return output
}

func compactLongText(value string, limit int) string {
	if value == "" || limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit] + fmt.Sprintf("...[已截断，原始长度=%d]", len(value))
}

func compactWorkflowOutput(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}

	sections := []string{
		extractNamedSectionForPrint(output, "Test Summary"),
		extractNamedSectionForPrint(output, "Failure Key Lines"),
		extractNamedSectionForPrint(output, "Result Markers"),
	}
	var kept []string
	for _, section := range sections {
		if strings.TrimSpace(section) != "" {
			kept = append(kept, strings.TrimSpace(section))
		}
	}
	if len(kept) == 0 {
		return compactLongText(output, 1200)
	}
	return compactLongText(strings.Join(kept, "\n\n"), 2000)
}

func extractNamedSectionForPrint(output, sectionName string) string {
	lines := strings.Split(output, "\n")
	var section []string
	inSection := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		isHeader := strings.HasPrefix(trimmed, "========== ") && strings.HasSuffix(trimmed, " ==========")
		if isHeader && strings.Contains(trimmed, sectionName) {
			inSection = true
			section = append(section, line)
			continue
		}
		if inSection && isHeader {
			break
		}
		if inSection {
			section = append(section, line)
		}
	}
	return strings.TrimSpace(strings.Join(section, "\n"))
}
