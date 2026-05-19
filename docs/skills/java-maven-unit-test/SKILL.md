---
name: java-maven-unit-test
description: 用配置中的 JDK、Maven、本地仓库和离线模式运行 Java Maven 单测；一次只运行一个测试方法。
---

# 使用场景

当用户提出以下需求时使用这个技能：

- 运行 Java 单元测试
- 运行 Maven 测试
- 运行某一个测试方法
- 在 `project.allowedRoots` 允许范围内的 Java Maven 项目里跑单测

# 必要输入

- `projectPath`：Java Maven 项目根目录
- `testClass`：测试类名，不包含包名
- `testMethod`：单个测试方法名
- `module`：Maven 模块名，常见值是 `entry`

# 运行规则

- 使用 `config/app.json` 里的 `java.home`
- 使用 `config/app.json` 里的 `maven.path`
- 使用 `config/app.json` 里的 `maven.settingsPath`
- 使用 `config/app.json` 里的 `maven.localRepository`
- 使用 `config/app.json` 里的 `maven.offline`
- 跑测试前必须先创建 Maven settings 文件
- 永远一次只运行一个测试方法
- 多个测试必须逐个执行，前一个完成后再执行下一个
- 每个测试都要单独输出结果

# 执行方式

运行测试前，先根据配置创建 Maven settings 文件，写入本地仓库路径和离线模式。

实际执行时应优先使用 `java_maven_unit_test` 工具，不要手写 `bash` 命令替代。

然后执行：

```bash
export JAVA_HOME=${JAVA_HOME}
cd ${PROJECT_PATH}
${MVN_CMD} test -Dtest=${TEST_CLASS}#${TEST_METHOD} -pl ${MODULE} -am -s ${MAVEN_SETTINGS_PATH} -DfailIfNoTests=false
```

# 失败处理边界

如果测试执行失败，例如：

- 编译错误
- Spring Context 加载失败
- Bean 注入失败
- 数据库错误
- RPC / Dubbo 调用错误
- 业务异常
- Maven 构建失败

不要在这个技能里猜测根因。失败后的修复行为遵循 `repair-policy` 技能。

测试代码中的结果输出遵循 `result-marker-contract` 技能。

# 内置脚本

- `scripts/ensure_local_maven_settings.sh`
- `scripts/run_java_maven_unit_test.sh`
