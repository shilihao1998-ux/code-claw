---
name: result-marker-contract
description: 规定测试代码如何输出接口返回值，以及在明确需要时如何输出数据库验证结果，以便 TestHarness Agent 从日志中提取结构化结果。
---

# 使用场景

当测试代码需要把接口返回值或其他验收数据传回 TestHarness Agent 时，使用这个技能。

# 核心原则

- 所有语言都必须输出稳定 marker。
- TestHarness Agent 只解析 marker，不依赖具体日志框架。
- marker 后面应该跟可读、可比对的结果内容。
- 如果结果是对象，优先输出 JSON 字符串；如果暂时无法 JSON 化，可以输出对象的 `toString` 或格式化文本。

# 接口返回结果 Marker

统一使用：

```text
TEST_HARNESS_AGENT_INTERFACE_RESULT=
```

Java 推荐使用 fastjson 输出稳定 JSON 字符串：

```java
log.info("TEST_HARNESS_AGENT_INTERFACE_RESULT={}", JSON.toJSONString(result));
```

如果当前测试类没有引入 JSON，请添加：

```java
import com.alibaba.fastjson.JSON;
```

如果接口返回 `void`：

```java
log.info("TEST_HARNESS_AGENT_INTERFACE_RESULT=void");
```

Go 推荐：

```go
t.Logf("TEST_HARNESS_AGENT_INTERFACE_RESULT=%+v", result)
```

Python 推荐：

```python
logging.info("TEST_HARNESS_AGENT_INTERFACE_RESULT=%s", result)
```

# 数据库验证结果 Marker

统一使用：

```text
TEST_HARNESS_AGENT_DB_VERIFY_RESULT=
```

仅当用户明确要求“在单测中执行数据库校验”，或专门的 Check/DB 验证步骤已经实际查询到数据库数据时，才输出数据库验证 marker。

Java 推荐：

```java
log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", dbRecord);
```

Go 推荐：

```go
t.Logf("TEST_HARNESS_AGENT_DB_VERIFY_RESULT=%+v", dbRecord)
```

Python 推荐：

```python
logging.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT=%s", db_record)
```

# 输出要求

- 新生成或修改的测试，成功路径必须输出接口返回 marker。
- 已有测试如果没有 marker，可以直接运行，但 TestHarness Agent 将无法提取接口返回结果。
- 增删改类接口默认不在单测生成阶段输出 DB 验证 marker；结果验收由 `result_check_workflow` 单独执行。
- 只有当用户明确要求“把数据库校验写进单测代码”时，新生成或修改的测试才需要额外输出 DB 验证 marker。
- 不要把 marker 写在注释里，必须通过测试运行日志实际输出。
- Java 项目优先使用 `log.info`，不要使用 `System.out.println`。
