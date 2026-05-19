---
name: java-spring-dubbo-test-style
description: 规定 Java Spring/Dubbo 项目生成单测时的测试类结构、环境参数、服务注入、RpcContext 和请求构造风格。
---

# 使用场景

当为 Java Spring / Dubbo 项目生成或补充单测代码时，使用这个技能。

# 测试类结构

优先使用以下测试类风格：

```java
@Slf4j
@RunWith(SpringRunner.class)
@SpringBootTest(classes = Application.class)
public class XxxTest {
}
```

如果项目已有测试类，请优先沿用已有测试类的注解、包名和依赖注入方式。

# 环境参数

对于 txsh 类项目，测试类中通常需要包含静态初始化块：

```java
static {
    System.setProperty("env", "fat");
    System.setProperty("console.log", "true");
    System.setProperty("app.secret", "<APP_SECRET_FROM_LOCAL_CONFIG>");
    System.setProperty("registry.registe", "false");
    System.setProperty("dubbo.registry", "false");
}
```

如果已有测试类已经包含这些配置，不要重复添加。真实 `app.secret` 应从本地私有配置或目标项目已有测试中读取，不要提交到公共仓库。

# 服务注入

- 如果现有测试使用 Dubbo `@Reference`，新增测试也优先使用 `@Reference`。
- 如果现有测试使用 Spring `@Autowired`，新增测试应沿用 `@Autowired`。
- 不要在不了解项目依赖图的情况下手动 new gateway / application service。

示例：

```java
@Reference
private XxxGatewayService xxxGatewayService;
```

# RpcContext

调用 gateway 接口前，如果项目需要用户上下文，应设置 RpcContext attachment：

```java
RpcContext.getContext().setAttachment("x-token", "...");
RpcContext.getContext().setAttachment("target.namespace", "txsh");
```

如果已有测试类已经有可复用 token 或 helper 方法，应优先复用。

# 请求对象构造

- 请求对象应直接在测试方法里构造。
- 优先使用 setter 设置字段。
- 字段值应来自用户输入、需求文档、已有测试或代码上下文。
- 不要编造明显无效的业务主键。

示例：

```java
XxxReq req = new XxxReq();
req.setCode("xxx");
req.setName("xxx");
Result<XxxResp> result = xxxGatewayService.query(req);
log.info("TEST_HARNESS_AGENT_INTERFACE_RESULT={}", JSON.toJSONString(result));
```

# 断言与日志

- 至少验证接口调用不会抛异常。
- 如果接口返回对象包含成功码，应断言成功码。
- 如果使用 `Assert.assertXXX(...)`，必须添加 `import org.junit.Assert;`。
- 接口返回结果输出必须遵循 `result-marker-contract` 技能。
- 接口返回结果必须使用 `JSON.toJSONString(result)` 输出；如测试类没有引入 JSON，请添加 `import com.alibaba.fastjson.JSON;`。
- 不要使用 `System.out.println` 打印结果，优先使用 `log.info`。
