# R98 一个渠道：任意客户端格式 → 任意上游端点（2026-12-15）

## 用户原话

「我就是不想建两个渠道啊 叫你规划改。。。除了上游只支持专用端点 有的gemini上游只支持chat、responses、messages 不支持专用端点 我设置了渠道是openai 本地agy打专用端点直接被网关拒绝没有兼容端点不会转换啊。 这不是个大问题吗。」

## 现状（main）

- 上游端点选项只有 chat、responses、messages，且只给 OpenAI 一类渠道用（`common/channel_endpoints.go:21-27`），没有 Gemini 专用端点（`/{version}/models/{model}:generateContent`、`:streamGenerateContent?alt=sse`）。
- 客户端发 Gemini 原生格式（如本地 agy），渠道声明了上游端点但没有 chat 时直接拒绝（`relay/channel_endpoints.go:117-125`）；Key 指定了上游协议时 Gemini 格式一律拒绝（`relay/channel_endpoints.go:58-59`）。
- 端点只能按渠道或 Key 声明，不能按模型声明。同一个上游里有的模型只能走 Gemini 专用端点、有的只能走 chat/responses/messages 时，必须建两个渠道。
- relaykit 已有双向转换器：Gemini ↔ chat、Gemini ↔ messages、Gemini ↔ responses（`relaykit/relayconvert/request_registry.go:70-88`），缺的是网关路由和上游调用。

## 要求

1. 上游端点选项增加 **Gemini 专用端点**，和 chat、responses、messages 并列；OpenAI 渠道可以声明任意组合。
2. 端点可按三级声明，越具体越优先：**模型 > Key > 渠道**。模型级在渠道的模型列表里给每个模型选上游端点；没选的模型继承 Key 或渠道的声明。一个渠道里就能混用“只支持 Gemini 专用端点的模型”和“只支持 chat/responses/messages 的模型”。
3. 任意客户端格式（OpenAI chat、OpenAI responses、Claude messages、Gemini 原生 generateContent/streamGenerateContent）都能打到任意已声明的上游端点：
   - 客户端格式和某个已声明端点相同时，原样转发，不做转换。
   - 不同时按固定优先级挑一个已声明端点并转换，优先级写进设计并可测试。
   - 只有真的无法表达的特性（例如只有 Responses 才有的 compaction）才拒绝，错误信息写明原因和可用端点。
4. Gemini 专用端点的上游调用：地址 `{渠道地址}/{版本}/models/{上游模型名}:generateContent`，流式用 `:streamGenerateContent?alt=sse`；版本沿用按模型的 Gemini 版本设置；认证默认 `x-goog-api-key`，可切换为 `Authorization: Bearer`，请求头覆盖照常生效。
5. 响应和流式事件转换回客户端格式，包括工具调用、思考内容、图片、结束原因、错误。用量（输入/输出/缓存/思考 token）从每种上游响应正确取出，计费结果与同模型直连一致。**改动涉及计费，实现前必须完整读 `.agents/rules/billing.md`。**
6. 渠道测试、模型列表获取对 Gemini 专用端点同样可用。
7. 现有行为不变：未声明端点的旧渠道、Gemini 类型渠道、Anthropic 渠道、透传模式。

## 验收

- 矩阵测试：4 种客户端格式 × 4 种上游端点，流式和非流式，各覆盖文本、工具调用、思考内容；断言上游收到的 URL、请求头、请求体，以及客户端收到的响应和计费 token。
- 回归：OpenAI 渠道只声明 responses 时，Gemini 原生请求（agy 的请求形状）成功；只声明 messages 时同样成功；Key 指定上游协议时 Gemini 原生请求成功。
- 一个渠道里模型 A 走 Gemini 专用端点、模型 B 走 responses，两者都成功，不需要第二个渠道。
- 控制台：渠道编辑的上游端点多选里有 Gemini；模型列表里每个模型可选端点；保存后刷新仍在（Playwright）。
- `relaykit` 改动经 `GOWORK=off go build ./...`；三库 CI。
