package resultmarker

import (
	"fmt"
	"strings"
)

const InterfaceMarker = "TEST_HARNESS_AGENT_INTERFACE_RESULT="
const DBVerifyMarker = "TEST_HARNESS_AGENT_DB_VERIFY_RESULT="

var legacyInterfaceMarkers = []string{
	"GO_TINY_CLAW_INTERFACE_RESULT=",
}

func Extract(output string) []string {
	return ExtractInterface(output)
}

func ExtractInterface(output string) []string {
	return extractByMarkers(output, append([]string{InterfaceMarker}, legacyInterfaceMarkers...))
}

func ExtractDBVerify(output string) []string {
	return extractByMarkers(output, []string{DBVerifyMarker})
}

func extractByMarkers(output string, markers []string) []string {
	var results []string
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		value := extractFromLine(line, markers)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		results = append(results, value)
	}
	return results
}

func extractFromLine(line string, markers []string) string {
	for _, marker := range markers {
		idx := strings.Index(line, marker)
		if idx >= 0 {
			return strings.TrimSpace(line[idx+len(marker):])
		}
	}
	return ""
}

func Print(output string) {
	results := ExtractInterface(output)
	if len(results) == 0 {
		fmt.Println("[Workflow] 接口返回结果: 未捕获到。请确认测试方法里按语言规范输出了 " + InterfaceMarker + "...")
		return
	}

	fmt.Println("[Workflow] 接口返回结果:")
	for _, result := range results {
		fmt.Println(result)
	}
}

func PrintDBVerify(output string) {
	results := ExtractDBVerify(output)
	if len(results) == 0 {
		fmt.Println("[Workflow] 数据库校验结果: 未捕获到。增删改类测试请确认输出了 " + DBVerifyMarker + "...")
		return
	}

	fmt.Println("[Workflow] 数据库校验结果:")
	for _, result := range results {
		fmt.Println(result)
	}
}
