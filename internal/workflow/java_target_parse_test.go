package workflow

import (
	"strings"
	"testing"
)

func TestParseJavaTestTargetIgnoresInstructionText(t *testing.T) {
	prompt := `任务类型：先实现再测试。

项目路径：/Users/shilihao/Documents/txsh/tuxi-txsh-member

需求描述：帮我在 MemberApolloConfigGatewayService 下面新增一个接口，查询所有配置信息。

测试目标拼接：如果目标类或目标方法未填写，请在实现完成后根据新增/修改的接口自动整理项目路径、目标类和目标方法，并把它们作为后续单测目标。

结果校验：执行 DB Check，数据库实际结果需要和目标文档一致。`

	target := parseJavaTestTarget(prompt)
	if target.ProjectPath != "/Users/shilihao/Documents/txsh/tuxi-txsh-member" {
		t.Fatalf("project path mismatch: %q", target.ProjectPath)
	}
	if target.TargetClass != "" {
		t.Fatalf("instruction text should not produce target class, got %q", target.TargetClass)
	}
	if target.TargetMethod != "" {
		t.Fatalf("instruction text should not produce target method, got %q", target.TargetMethod)
	}
}

func TestExtractImplementationTestTargetPrefersExplicitSummaryFields(t *testing.T) {
	summary := `所有任务已完成。

1. application/.../MemberApolloConfigApplicationService.java — 在接口中新增 String queryAllConfig() 方法声明。
2. entry/src/test/.../MemberApolloConfigGatewayServiceTest.java — 新增 queryAllConfigTest。

以下为后续单测 workflow 拼接目标：

项目路径: /Users/shilihao/Documents/txsh/tuxi-txsh-member
目标类: com.zto.tuxi.txsh.member.gateway.pc.MemberApolloConfigGatewayService
目标方法: queryAllConfig`

	target := extractImplementationTestTarget(summary, "", "")
	if target == nil {
		t.Fatal("expected target")
	}
	if target.TargetClass != "com.zto.tuxi.txsh.member.gateway.pc.MemberApolloConfigGatewayService" {
		t.Fatalf("target class mismatch: %q", target.TargetClass)
	}
	if target.TargetMethod != "queryAllConfig" {
		t.Fatalf("target method mismatch: %q", target.TargetMethod)
	}
}

func TestExtractImplementationTestTargetPrefersPromptProjectRootOverSummaryFilePath(t *testing.T) {
	originalPrompt := `任务类型：先实现再测试。
项目路径：/Users/shilihao/Documents/txsh/tuxi-txsh-member
需求描述：新增接口。`
	summary := "修改了 `/src/main/java/.../MemberApolloConfigApplicationService.java`\n" +
		"目标类: com.zto.tuxi.txsh.member.gateway.pc.MemberApolloConfigGatewayService\n" +
		"目标方法: queryAllConfig"

	target := extractImplementationTestTarget(summary, originalPrompt, "/Users/shilihao/Documents/txsh/tuxi-txsh-member")
	if target == nil {
		t.Fatal("expected target")
	}
	if target.ProjectPath != "/Users/shilihao/Documents/txsh/tuxi-txsh-member" {
		t.Fatalf("project path should use prompt root, got %q", target.ProjectPath)
	}
	if target.TargetMethod != "queryAllConfig" {
		t.Fatalf("target method mismatch: %q", target.TargetMethod)
	}
}

func TestNormalizeCandidateProjectRootPathRejectsSourceFileFragments(t *testing.T) {
	invalid := []string{
		"/src/main/java/.../MemberApolloConfigApplicationService.java`",
		"/Users/me/project/src/main/java/com/example/Foo.java",
		"/Users/me/project/pom.xml",
		"src/main/java/com/example/Foo.java",
	}
	for _, path := range invalid {
		if got := normalizeCandidateProjectRootPath(path); got != "" {
			t.Fatalf("expected invalid path %q to be rejected, got %q", path, got)
		}
	}

	if got := normalizeCandidateProjectRootPath("`/Users/me/project`"); got != "/Users/me/project" {
		t.Fatalf("expected cleaned project root, got %q", got)
	}
}

func TestEnrichPromptWithImplementationTargetForcesParsedTarget(t *testing.T) {
	prompt := `任务类型：先实现再测试。
项目路径：/Users/shilihao/Documents/txsh/tuxi-txsh-member
测试目标拼接：如果目标类或目标方法未填写，请自动整理。
结果校验：执行 DB Check。`
	implementation := &ImplementationResult{
		NextTestTarget: &ImplementationTestTarget{
			ProjectPath:  "/Users/shilihao/Documents/txsh/tuxi-txsh-member",
			TargetClass:  "com.zto.tuxi.txsh.member.gateway.pc.MemberApolloConfigGatewayService",
			TargetMethod: "queryAllConfig",
		},
	}

	enriched := enrichPromptWithImplementationTarget(prompt, implementation)
	if !strings.Contains(enriched, "强制目标类: com.zto.tuxi.txsh.member.gateway.pc.MemberApolloConfigGatewayService") {
		t.Fatalf("missing forced target block:\n%s", enriched)
	}
	target := parseJavaTestTarget(enriched)
	if target.TargetClass != "com.zto.tuxi.txsh.member.gateway.pc.MemberApolloConfigGatewayService" {
		t.Fatalf("target class mismatch: %q", target.TargetClass)
	}
	if target.TargetMethod != "queryAllConfig" {
		t.Fatalf("target method mismatch: %q", target.TargetMethod)
	}
}
