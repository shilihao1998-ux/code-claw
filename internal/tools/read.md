# 工具与执行层

## [registry.go](registry.go)
工具注册与分发接口


工具越多，Agent 越笨大模型提供 
![img.png](../../internal/tools/img.png)
![img.png](../../img/read/img.png)
![img_1.png](../../img/read/img_1.png)
4 个基础工具：
read：读取文件内容（获取环境信息）。
write：创建新文件或完全覆盖文件。
edit：精准的局部代码替换（外科手术式修改。由于其具备多级降级的复杂性，我们将在下一讲专门实现）。
bash：在当前工作区执行任意 Shell 命令（终极执行器）。
YOLO （You Only Live Once）模式：默认全权信任，直接在工作区（WorkDir）中执行。
