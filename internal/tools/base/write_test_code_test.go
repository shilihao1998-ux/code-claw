package base

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareJavaSnippetExtractsAndInfersImports(t *testing.T) {
	code := `
import com.alibaba.fastjson.JSON;

@Test
public void sampleTest() {
    Result<String> result = service.call();
    log.info("TEST_HARNESS_AGENT_INTERFACE_RESULT={}", JSON.toJSONString(result));
}`

	cleaned, imports := prepareJavaSnippet(code)
	if strings.Contains(cleaned, "import ") {
		t.Fatalf("expected imports to be stripped from snippet, got:\n%s", cleaned)
	}
	assertContains(t, imports, "import com.alibaba.fastjson.JSON;")
	assertContains(t, imports, "import org.junit.Test;")
}

func TestEnsureJavaImportsAddsMissingImportsAfterExistingImports(t *testing.T) {
	content := `package demo;

import java.time.LocalDateTime;

public class DemoTest {
}`

	output := ensureJavaImports(content, []string{
		"import java.util.List;",
		"import com.alibaba.fastjson.JSON;",
	})

	if !strings.Contains(output, "import com.alibaba.fastjson.JSON;") || !strings.Contains(output, "import java.util.List;") {
		t.Fatalf("expected missing imports to be inserted, got:\n%s", output)
	}
	if strings.Index(output, "import java.time.LocalDateTime;") > strings.Index(output, "import com.alibaba.fastjson.JSON;") {
		t.Fatalf("expected missing imports to be inserted after existing imports, got:\n%s", output)
	}
}

func TestInferProjectJavaImportsFindsProjectClasses(t *testing.T) {
	projectPath := t.TempDir()
	reqFile := filepath.Join(projectPath, "api/src/main/java/com/zto/demo/req/SaveMemberBenefitReq.java")
	respFile := filepath.Join(projectPath, "api/src/main/java/com/zto/demo/resp/SaveMemberBenefitResp.java")
	if err := os.MkdirAll(filepath.Dir(reqFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(respFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reqFile, []byte("package com.zto.demo.req;\npublic class SaveMemberBenefitReq {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(respFile, []byte("package com.zto.demo.resp;\npublic class SaveMemberBenefitResp {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	imports := inferProjectJavaImports(
		projectPath,
		"com.zto.demo.test",
		"package com.zto.demo.test;\npublic class DemoTest {}",
		"SaveMemberBenefitReq req = new SaveMemberBenefitReq();\nSaveMemberBenefitResp resp = result.getData();",
	)

	assertContains(t, imports, "import com.zto.demo.req.SaveMemberBenefitReq;")
	assertContains(t, imports, "import com.zto.demo.resp.SaveMemberBenefitResp;")
}

func TestSplitJavaMemberFieldsExtractsAutowiredField(t *testing.T) {
	code := `@Test
public void dbCheck() {
    Example example = new Example(DemoEntity.class);
}

@Autowired
private DemoMapper demoMapper;`

	methodCode, fields := splitJavaMemberFields(code)
	if strings.Contains(methodCode, "demoMapper") {
		t.Fatalf("expected mapper field to be removed from method code, got:\n%s", methodCode)
	}
	assertContains(t, fields, "@Autowired\nprivate DemoMapper demoMapper;")
}

func TestEnsureJavaMemberFieldsAddsFieldBeforeClassEnd(t *testing.T) {
	content := `package demo;

public class DemoTest {
    @Test
    public void dbCheck() {
    }
}`

	output := ensureJavaMemberFields(content, []string{"@Autowired\nprivate DemoMapper demoMapper;"})
	if !strings.Contains(output, "private DemoMapper demoMapper;") {
		t.Fatalf("expected field to be inserted, got:\n%s", output)
	}
	if strings.Index(output, "private DemoMapper demoMapper;") > strings.LastIndex(output, "}") {
		t.Fatalf("expected field before class end, got:\n%s", output)
	}
}

func assertContains(t *testing.T, values []string, expected string) {
	t.Helper()
	for _, value := range values {
		if value == expected {
			return
		}
	}
	t.Fatalf("expected %q in %v", expected, values)
}
