---
name: java-db-verify-mapper
description: 规定 Java 项目中需要数据库验收时，如何通过 MyBatis Mapper 查询数据库并输出 DB 验证 marker。
---

# 使用场景

当 Check workflow 或用户明确要求数据库验收，并且目标接口属于新增、修改、删除、保存、提交、配置变更等会影响数据库状态的操作时，使用这个技能。

默认架构中，Java 单测 workflow 只负责生成/运行单测并输出接口返回结果；数据库验收属于后续 Check workflow。

只有用户明确要求“把数据库校验写进单测代码”时，才在 Java 单测里注入 Mapper 并输出 DB marker。

如果当前步骤是 `java_maven_unit_test_workflow` 的初次单测生成，不要使用本技能生成 Mapper 注入、Example 查询或 DB marker。

# 核心原则

- 增删改类接口执行成功后，如果 Check workflow 需要数据库验收，并且能从代码上下文可靠确认 Mapper、实体和查询条件，应添加数据库验证。
- 不要因为方法名是 `save` / `update` / `delete` 就默认把数据库校验写进单测；默认由 Check workflow 负责最终验收。
- 如果无法可靠确认 Mapper、实体、Example 或查询条件，不要编造 DB 验证逻辑。
- 不要使用 `JdbcTemplate` 作为默认验库方式。
- 优先通过项目已有 MyBatis Mapper 查询数据库。
- 查询逻辑应运行在项目 Spring 测试上下文内，或由后续专门的 Check/DB 验证步骤执行。
- 只有实际执行了数据库查询时，验库结果才通过 DB marker 输出，遵循 `result-marker-contract` 技能。

# Mapper 查找规则

优先从以下位置寻找 Mapper：

```text
infrastructure/src/main/java/**/infrastructure/repository/db/
**/repository/db/
**/mapper/
```

常见命名规律：

```text
表名驼峰 + Mapper
业务前缀 + 表名驼峰 + Mapper
```

如果已有测试类已经注入了相关 Mapper，应优先复用。

# 查询方式

如果项目使用 tkMyBatis Example，优先使用 `tk.mybatis.mapper.entity.Example` 构造查询条件。对于保存/新增类接口，推荐按 `id DESC` 查询最新一条记录：

```java
Example example = new Example(XxxEntity.class);
example.setOrderByClause("id DESC");
List<Xxx> records = xxxMapper.selectByExample(example);
```

如果使用 `Example`，必须补齐 `import tk.mybatis.mapper.entity.Example;`。

如果项目已有 Mapper 自定义查询方法，可以优先复用已有方法。

# 注入方式

Mapper 注入方式应与项目已有测试保持一致：

```java
@Autowired
private XxxMapper xxxMapper;
```

不要手动 new Mapper。

如果测试类没有对应 Mapper 字段，应在测试类中新增注入字段。

# DB 验证输出

数据库查询结果必须通过日志输出 DB marker：

```java
log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", records);
```

如果只查到单条记录：

```java
log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", record);
```

推荐 DB check 方法模板：

```java
@Autowired
private XxxMapper xxxMapper;

@Test
public void xxxDbFallbackCheck() {
    Example example = new Example(XxxEntity.class);
    example.setOrderByClause("id DESC");
    List<XxxEntity> records = xxxMapper.selectByExample(example);
    if (records != null && !records.isEmpty()) {
        log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT={}", JSON.toJSONString(records.get(0)));
    } else {
        log.info("TEST_HARNESS_AGENT_DB_VERIFY_RESULT=null");
    }
}
```

# 输出建议

- DB check 只负责查询并输出数据库实际结果，不要使用 `Assert` 或任何断言。
- 新增/保存：输出查询到的记录列表，查不到也输出空列表或明确说明。
- 修改：输出目标记录的当前字段值。
- 删除：输出目标记录是否存在，或状态字段当前值。
- 是否符合目标文档由后续 Check 比对逻辑判断。

# 失败处理

如果 Mapper、实体、Example 或表字段无法确认，不要随意编造。

可以先生成接口调用和接口返回 marker；验库缺失时在测试日志或 WorkflowResult 中说明缺少 DB 验证依据。
