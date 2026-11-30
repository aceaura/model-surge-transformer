<section class="cover">
  <div class="eyebrow">MODELSURGE / ARCHITECTURE DESIGN</div>
  <h1>model-surge-transformer<br>详细设计文档</h1>
  <div class="subtitle">从旧 ModelSurge 与 model-surge-agent 提取 Canonical IR、四协议编解码、流式状态机、结构约束与有损诊断，形成可独立维护、默认进程内嵌入的转换内核。</div>
  <div class="decision"><strong>核心决策：</strong>独立仓库不等于独立生产网络跳。Relay 负责选择目标，Agent 负责传输与重试，Transformer 只负责协议语义；每次尝试从原始 IR 克隆并重新编码，首个成功解码事件后禁止换目标。</div>
  <div class="meta">
    <div><strong>文档版本</strong>1.1 / 代码分析基线 + 开源平台调研</div>
    <div><strong>日期</strong>2026-11-30</div>
    <div><strong>参考实现一</strong>aura-trash/ModelSurge · 109ff61 + 工作区改动</div>
    <div><strong>参考实现二</strong>model-surge-agent · b1b7d32</div>
    <div><strong>目标语言</strong>Go / Canonical IR / SSE</div>
    <div><strong>交付性质</strong>设计文档；不含 Transformer 实现代码</div>
  </div>
</section>

[TOC]

# 文档说明与执行结论

## 结论先行

<span class="badge badge-design">目标设计</span> `model-surge-transformer` 应建设为一个**独立 Go module 的纯协议转换内核**，由 Agent 或 Relay 进程内引用。独立仓库用于隔离版本、测试和发布，不建议在首阶段再插入一个必须跨网络调用的 Transformer 微服务。

本设计的六项关键结论如下。

1. **以 Canonical IR 为唯一协议交汇点。** 请求与响应都执行“协议 ↔ IR”，禁止 Anthropic、Chat Completions、Responses、Gemini 之间两两直转，也禁止同协议原始 body/SSE 旁路。
2. **先选目标，再编码。** Relay 返回 `Target.Protocol` 后，Transformer 才知道目标方言；因此响应方向是 `upstream → transform → relay/agent`，请求方向是 `agent/relay → transform → upstream`。在现有数据面中，Relay 是控制面，真正执行 HTTP 的仍是 Agent。
3. **每次尝试都是独立编码。** 从入口解码得到的原始 `ir.Request` 深克隆，写入目标的 native model 后重新编码。不得把上一目标的 wire body 或已被上一目标 Shape 修改的 IR 用于下一次尝试。
4. **committed 是不可逆边界。** 首个上游事件成功解码后，响应协议与目标即锁定；之后只能继续当前流、尽力关闭块并给出流内错误，不得拼接另一上游的内容。
5. **兼容性采用“显式有损降级”，不是假装无损。** 工具 ID、推理签名、Responses 服务端状态、托管工具、媒体、logprobs、多候选与用量口径都必须有能力声明、动作和诊断；严格模式可拒绝有损转换。
6. **迁移代码而不是迁移整个旧服务。** IR、Codec、流式状态机、Schema 方言、矩阵测试进入新仓；Dispatch、Policy、账号、凭据、PG/Redis、Outbox、管理面和公共 HTTP 留在集成方。

2026-11-30 补充：第 15 章对 7 个主流开源转换平台（LiteLLM、new-api、Bifrost、claude-code-router、Portkey、Agent Router、uni-api）的调研对比支持上述决策——没有现成平台同时满足 Canonical IR、显式有损诊断、Go 进程内嵌入与 committed 归属分离；选型结论、复用策略与替代路径见 §15.5。

<div class="figure"><img src="assets/01-core-architecture.svg" alt="Transformer 核心架构"><div class="caption">图 1　核心架构：先选目标，再按目标协议编码；响应经 IR 回到客户端协议</div></div>

## 事实与建议的阅读约定

本文用三类标签区分陈述性质。

| 标签 | 含义 | 使用方式 |
|---|---|---|
| <span class="badge badge-fact">代码事实</span> | 可由参考代码或已执行测试直接证明 | 给出文件、行号、符号或测试命令 |
| <span class="badge badge-design">目标设计</span> | 对新仓库的建议契约，并非现有能力声明 | 给出接口、不变式与验收方法 |
| <span class="badge badge-risk">边界风险</span> | 协议语义无法通用保真或跨目标重试受限 | 明确降级、拒绝或会话约束 |

行号以“参考代码基线”所列工作区为准。旧 ModelSurge 有未提交改动，因此本文同时记录 HEAD 与工作区状态；涉及新增字段的描述只代表当前工作区，不倒推为 HEAD 已发布行为。

## 来源命名限制

用户所称“原来的 aura-agent”在可访问的本机目录、`aceaura` 组织仓库列表和 GitHub 同名搜索中均未发现对应同源仓库；现有代码与 Git 历史也未出现 `aura-agent` 模块名。本文因此将此前对话中明确检查的 `aceaura/model-surge-agent` 作为第二参考实现，但**不声称已经证明二者存在仓库改名关系**。

这项限制只影响来源称谓，不影响对现存 `model-surge-agent` 代码的事实分析。若后续出现另一份独立的 aura-agent 源码，应增加第三基线重新比对，而不是把本文的代码引用自动套用到它。

## 参考代码与验证基线

| 基线 | 本地位置 | 版本与状态 | 本文用途 |
|---|---|---|---|
| 旧 ModelSurge | `W:\github.com\aura-trash\ModelSurge` | `main`；HEAD `109ff61fb25888e4e5c0f7609a301c16872ea545`；工作区含 IR、Gemini、Responses 未提交改动 | 字段保真面、事件模型、同族 opaque 回写、完整转发与调度协作 |
| 现 Agent | `W:\github.com\aceaura\model-surge-agent` | HEAD `b1b7d328e43dbf8bfb8a03060a4e30dd81eb2f92`；检查时工作区干净 | 清晰的 Codec 注册、Capabilities、Shape、参数覆盖、交叉矩阵与 committed 实现 |
| 当前 Relay | `W:\github.com\aceaura\model-surge-relay` | HEAD `2a77ca24c2804cc85c4a05c2fe7cb670c3d67075`；检查时工作区干净 | 只用于协议枚举、候选过滤和部署接入前置分析，不作为转换代码来源 |

<span class="badge badge-fact">本地代码引用</span> 全文引用统一使用 `【旧】`、`【新】`、`【Relay】` 前缀加仓库内相对路径和行号。前缀对应的本地绝对根目录如下；例如 `【旧】agent/ir/types.go:939-958` 表示 `W:\github.com\aura-trash\ModelSurge\agent\ir\types.go` 的第 939–958 行。

| 引用前缀 | 本地绝对根目录 |
|---|---|
| `【旧】` | `W:\github.com\aura-trash\ModelSurge` |
| `【新】` | `W:\github.com\aceaura\model-surge-agent` |
| `【Relay】` | `W:\github.com\aceaura\model-surge-relay` |

旧 ModelSurge 工作区的跟踪文件差异为 8 个文件、约 180 行新增与 36 行删除，另有 Gemini/Responses 测试和 API 文档未跟踪。设计提取不能把“工作区存在的 R111 类字段保真”误写成“HEAD `109ff61` 已包含”。

已执行的转换相关测试均直接检查退出码，未通过管道掩盖失败。

```bash
cd W:/github.com/aura-trash/ModelSurge/agent
GOTOOLCHAIN=go1.25.5 GOPROXY=https://goproxy.cn,direct \
  go test -mod=readonly ./ir ./proto/... ./relay -count=1

cd W:/github.com/aceaura/model-surge-agent/backend
GOTOOLCHAIN=go1.25.5 GOPROXY=https://goproxy.cn,direct \
  go test -mod=readonly ./ir ./codec/... ./pipeline ./paramover -count=1
```

| 测试范围 | 结果 | 证明范围 |
|---|---|---|
| 旧 `ir`、公共 `proto`、Anthropic、Gemini、OpenAI Chat、OpenAI Responses、`relay` | 全部 `ok` | 当前工作区的单元与协议转换逻辑自洽 |
| 新 `ir`、公共 `codec`、四个协议包、`ratelimit`、`schemadialect` | 全部 `ok` | 请求/响应/流式/结构约束与错误映射测试通过 |
| 新 `pipeline` | `ok`，约 39.4 秒 | 重试、流桥、传输边界等单元测试通过 |
| 新 `paramover` | `ok` | 原生 wire body 参数覆盖规则通过 |

这些测试没有调用真实 Anthropic、OpenAI 或 Gemini 厂商端点，因此不能替代真实上游兼容性验收。

# 1. 建设目标与范围

## 1.1 要解决的问题

同一策略分组若允许多种 Upstream 协议，仅做 URL、鉴权和模型名改写并不足以转发。客户端发来的是一种消息模型、工具模型和流式事件序列，目标上游要求的可能完全不同。Transformer 的职责是把这件事从“每个转发服务各写一套”收敛为一个可测试的公共内核。

<span class="badge badge-design">目标设计</span> 首阶段协议矩阵如下。

| 协议 | 客户端入站 | Upstream 出站 | 说明 |
|---|---:|---:|---|
| Anthropic Messages | 支持 | 支持 | 结构化 system、内容块、工具与推理签名是核心承载 |
| OpenAI Chat Completions | 支持 | 支持 | 工具调用以 index 关联，参数为字符串增量 |
| OpenAI Responses | 支持 | 支持 | output item、response event 与服务端会话状态不能简化成 Chat |
| Gemini Generate Content | 不支持 | 支持 | 作为目标出站；function call ID、thought signature 与 Schema 方言需专门处理 |

注册表应允许未来增加协议而不修改核心编排；但 Codex、Kiro、额外厂商协议和 Gemini 入站不属于首阶段实现范围，不能用“未来可扩展”代替当前验收。

## 1.2 功能范围

新仓库拥有以下能力：

- Canonical IR 的请求、响应、内容块、事件、工具、媒体、推理、usage、错误与 opaque 表达。
- IR 的深克隆、事件聚合、终止原因与用量合并、同族原文槽位保留。
- 入站与出站 Codec、协议注册表、能力声明、Schema 方言与目标结构规整。
- 上游 SSE 到 IR Event 的有状态解码，IR Event 到客户端 SSE 的有状态编码。
- 非流式响应解码、由统一事件聚合生成非流式响应、完整 JSON 上游的兜底转换。
- 参数范围与互斥处理、目标协议原生 defaults/overrides 的通用应用器。
- 结构化有损诊断、严格/兼容转换策略、协议原生错误解析与客户端错误渲染。
- 纯内存 Stream Bridge 和可复用测试矩阵；不直接执行外部 HTTP。

## 1.3 明确非目标

以下内容不得被“独立 Transformer”之名吸入新仓：

| 非目标 | 责任归属 | 原因 |
|---|---|---|
| 选择 Upstream、策略排序、权重、配额与熔断 | Relay / Upstream | 需要运行态与业务配置，不是协议语义 |
| 保存下游、上游、API Key、模型映射 | Relay / Upstream | 属控制面与持久化 |
| 实际 HTTP 连接、代理、重定向、DNS、超时与取消 | Agent | 属传输执行，必须和 committed/计费边界一致 |
| 注入上游凭据或管理账号 token | Agent / Upstream | 避免纯转换库接触长期秘密 |
| 结果上报、Outbox、请求流水、管理前端 | Agent / Relay | 属可靠性与观测系统 |
| 自动上下文压缩、摘要模型选择 | Agent / Relay | 会改变请求语义并引入额外调度 |
| 无条件全字段无损 | 不可作为承诺 | 各协议存在真实语义差集，应显式拒绝或降级 |

## 1.4 成功标准

首阶段完成不以“代码能编译”为准，而以以下可观察结果为准：

1. 三种入站 × 四种出站的请求、响应、流式与错误矩阵可重复执行，新增协议自动进入通用矩阵。
2. 同协议路径也经过 IR；同族原文槽位与 opaque 可回写，跨族不支持的原文不伪装成已保真。
3. 工具调用在多轮、多分片、交叉文本、乱序首帧与 EOF 下仍满足目标协议开合和 ID 配对约束。
4. 每次重试使用原始 IR 的新克隆；测试能证明上一目标的参数覆盖与 Shape 不污染下一目标。
5. committed 后没有换目标路径，所有终止路径都有协议合法终帧或明确流内错误。
6. 所有有损动作有稳定代码、字段路径、源/目标协议和可聚合诊断，不仅是一段不可检索的自由文本。
7. 新仓不 import Relay、Agent store、Replay、PG/Redis、Flutter 或具体账号实现。

# 2. 架构选型

## 2.1 为什么不是协议两两直转

三种入站与四种出站若分别直转，请求和响应方向很快形成 N² 组合；每个组合还要维护流式状态、工具配对、推理、媒体、usage 与错误，测试无法共享。Canonical IR 把新增协议成本降为“该协议 ↔ IR”的一组双向适配器。

IR 不是把所有字段塞进一个超大 DTO 就自然成立。它必须同时表达：

- **规范语义**：文本、工具、媒体、推理、终止与用量的公共含义。
- **来源族信息**：签名、opaque、Responses item 原始形态等只能在同族安全回写的内容。
- **事件进度**：块开始、增量、结束、响应终态，以及流式 index 的映射依据。
- **缺省与显式零值的差异**：不能把缺省伪造成 `null`、`false`、空对象或空字符串。

## 2.2 为什么转换发生在目标确定之后

目标协议、native model、上游参数默认值和覆盖项都属 Target。没有 Target 就提前转换，会带来三类错误：

1. 入口协议被误当成出口协议，混合协议组仍然无法工作。
2. 运维配置的 `generationConfig`、`reasoning`、`thinking` 等原生字段不知道应作用在哪一种 wire body 上。
3. 失败后换到另一协议时，只能在上一个目标的 body 上补丁式修改，残留字段和重复计费风险都更高。

因此推荐顺序固定为：

```text
Decode inbound → original IR → Dispatch target
→ Clone original IR → Set native model → Encode target
→ Apply target-native defaults/overrides → Execute HTTP
```

## 2.3 独立仓库与部署形态不是一回事

| 方案 | 优点 | 代价 | 结论 |
|---|---|---|---|
| 独立 Go module，进程内嵌入 | 无新增网络跳；类型安全；可共享上下文取消；测试与版本独立 | 集成方升级需显式更新 module 版本 | **首阶段默认** |
| 独立 sidecar / 微服务 | 可独立扩缩容和多语言调用 | 请求与 SSE 多一跳；认证、背压、取消、重试与故障域翻倍 | 仅确有独立部署需求时增加适配器 |
| 继续把 Codec 留在 Agent 内 | 迁移最少 | Relay/其他服务难复用；协议发布与数据面发布耦合 | 不满足新项目建设目标 |
| 各协议两两直转 | 个别高频路径可少一次中间表示 | N² 状态机与测试；公共语义漂移 | 不采用 |

若未来提供 `cmd/transformerd`，它也只是公共内核的适配器，不得复制一套转换逻辑。其内部协议必须版本化，且不能改变 committed 与目标选择仍属调用方的事实。

# 3. 责任边界与公共不变式

## 3.1 三个组件各自拥有什么

| 组件 | 拥有 | 不拥有 |
|---|---|---|
| Relay | Policy、候选、目标选择、已试 ID、协议可用性过滤、运行态协作 | 消息内容转换、SSE 状态机、协议原生参数编码 |
| Transformer | IR、协议注册、请求/响应/流转换、Shape、错误归一、诊断 | 选目标、发 HTTP、凭据、重试次数、存储 |
| Agent | 公共 HTTP、Dispatch 客户端、实际上游请求、committed、取消、上报与 Outbox | 私有协议转换分叉、调度策略与账号配置 |

在当前 Agent 架构里，Relay 不位于实际 LLM 响应字节流中；所谓 `upstream → transform → relay → agent` 应理解为职责顺序，而不是强求响应字节再经过 Relay 网络进程。

## 3.2 原始 IR 不可变

<span class="badge badge-design">核心不变式</span> 入口 DecodeRequest 产生的 `originalRequest` 在一个客户端请求生命周期内只读。每次 Attempt 执行：

```go
attemptReq := originalRequest.Clone()
attemptReq.Model = target.NativeModel
body, diagnostics, err := transformer.EncodeRequest(attemptReq, target.Protocol)
body, paramDiagnostics, err := wireparam.Apply(body, target.Defaults, target.Overrides)
```

上述代码是目标接口示意，不代表现有仓库已有完全相同的签名。关键是语义顺序，而不是函数命名。

Clone 必须使嵌套 slice、map、指针、RawMessage、工具输入、媒体和 opaque 原文在后续修改上彼此隔离。现 Agent 对 RawMessage 采用“字节不可变、切片头可复制”的约定；新仓可以沿用该约定或复制字节，但禁止共享后会原地改写的缓冲区。只复制顶层结构会让 Shape、签名清理或参数归一在下一次重试前污染共享历史。

## 3.3 同协议仍走 IR

同协议字节透传看似保真，实际上会形成第二套数据路径：模型映射、目标参数覆盖、结构约束、用量提取、错误归一和测试都会分叉。目标设计只允许一种优化：在 IR/Codec 内保留同族原文槽位，使再编码能够回吐未知字段；不允许在 Agent 外层直接绕过 IR。

## 3.4 上游统一流式

两套参考实现都使用“上游统一请求流式，客户端非流式时聚合”的思路。目标设计继续采用：

```text
客户端 stream=true：上游事件 → IR Event → 客户端事件，逐帧写出
客户端 stream=false：上游事件 → IR Event → Aggregate → 客户端 JSON
上游忽略 stream 返回 JSON：DecodeResponse → EventsFromResponse → 汇入同一后续路径
```

这样非流式与流式共享一套上游解码器；同时必须限制聚合响应大小，并把取消传播到上游 body 关闭，避免非流式请求变成无界内存缓冲。

# 4. 请求、响应与重试时序

<div class="figure"><img src="assets/02-request-response-sequence.svg" alt="请求响应串行时序"><div class="caption">图 2　串行时序：Dispatch 后编码，响应逐事件穿过 IR，重试只发生在 committed 之前</div></div>

## 4.1 请求阶段

1. Agent 按路由识别入站协议，读取并限制请求体，调用 InboundCodec。
2. Transformer 产出原始 IR 与入口诊断；Agent 只提取调度所需的用户模型、入口协议、估算 token 等元数据。
3. Agent 请求 Relay Dispatch；Relay 返回 Target，其中至少含目标 ID、协议、native model、base URL、凭据/头和参数策略。
4. Agent 克隆原始 IR，Transformer 按 `Target.Protocol` 编码，再应用该目标的原生 defaults/overrides。
5. Agent 使用自己的传输配置发出请求。Transformer 不负责拨号、代理、重定向或凭据存储。

纯协议 Endpoint 计算可以留在 OutboundCodec，例如路径、stream 查询参数和协议要求的静态头；但 Authorization、x-api-key、账号伪装头和代理策略由集成方最终控制。

## 4.2 响应阶段

上游响应先按**目标协议**解码，再按**入口协议**编码，二者不能复用同一个 Codec 实例。流式 Decoder/Encoder 都是每次 Attempt 或每次客户端响应独立的有状态对象，不可跨请求共享。

首帧到达不等于可以随意重试。HTTP 首字节、响应头或一个尚未成功解码的 SSE 片段本身不构成提交点；只有尚未向客户端提交响应、且错误分类允许时才能换目标。首个事件成功解码意味着已经建立响应身份、块序号或 output item 序号，继续换目标会破坏这些状态。

## 4.3 Attempt 状态机

<div class="figure"><img src="assets/03-attempt-state-machine.svg" alt="Attempt 状态机"><div class="caption">图 3　Attempt 状态机：Committed 状态不存在返回 AttemptReady 的边</div></div>

状态机中的“可重试”必须同时满足：错误类别允许、Attempt 预算未耗尽、Relay 仍有候选、请求上下文未取消、尚未 committed。HTTP 400 不应一律不可重试，也不应一律换目标；签名或协议字段被某上游拒绝是否可剥离重试，应是显式策略，并记录可能已产生上游费用。

## 4.4 已提交后的失败

committed 后的连接断开、idle timeout、解码错误或上游错误事件只能属于当前流。Agent 应让 Transformer 尽力完成：

- 关闭已打开的文本、推理和工具块。
- 对已开始但参数不完整的工具调用给出明确错误或不完整标记，不伪造成功参数。
- 生成客户端协议认识的 error 事件或终止帧。
- 保留已收到的 usage，并标明终态异常；不得把残缺响应包装成正常 completed。
- 不上报 `retrying` 去换取另一次内容拼接。

# 5. Canonical IR 数据模型

## 5.1 IR 是语义与保真元数据的组合

<span class="badge badge-design">目标设计</span> IR 不应是 Anthropic DTO 的简单改名，也不应只保留四家交集。推荐把每个对象分成三层：

| 层 | 内容 | 转换规则 |
|---|---|---|
| 规范语义层 | 角色、文本、工具调用/结果、媒体、推理、usage、终止原因 | 所有 Codec 尽可能读写；目标不支持时进入诊断 |
| 来源保真层 | 原始 item/part 类型、签名、opaque、未识别字段、显式零值 | 仅按来源族与目标能力安全回写，跨族不得伪造 |
| 流式进度层 | response/item/block/tool index、开始/增量/结束、终态 | 由有状态 Decoder/Encoder 消费，不要求持久化到业务存储 |

“未知字段一律塞进 Raw”与“未知字段一律丢弃”都不可取。前者会诱导跨协议回写非法字段，后者让同协议往返无故丢数据。每个原文槽位必须带来源协议或协议族，并在 Clone 时深复制。

## 5.2 Request 顶层模型

建议按职责分组，而不是持续向一个平铺 struct 追加字段。

| 分组 | 代表字段 | 关键约束 |
|---|---|---|
| 身份 | `Model`、`Stream`、`RequestID` | native model 只在 Attempt 克隆上写；客户端原名另存 |
| 对话 | `Messages`、`System` | system 保留块结构，目标只能接字符串时才降级 |
| 生成参数 | `MaxTokens`、`Temperature`、`TopP`、`TopK`、`StopSequences` | 指针表达缺省与显式零值；范围按目标校验 |
| 推理 | `Thinking`、`Effort`、`BudgetTokens`、隐藏/包含选项 | 不把 effort、budget 和签名混成一个字段 |
| 工具 | `Tools`、`ToolChoice`、并行与允许工具约束 | 无 tools 时不得发出非法 tool_choice |
| 输出约束 | Schema、响应格式、候选数、logprobs | 目标能力不具备时拒绝或诊断 |
| 服务端能力 | 托管工具、container、web search、Responses 会话链 | 不假定可跨 Upstream 或跨协议迁移 |
| 保真与扩展 | `Opaque`、协议族原文、metadata、缓存断点 | 必须有来源和作用域，禁止无差别透传 |

`Stream` 是客户端意图，不应直接决定上游请求；Agent 可在 Attempt 克隆上强制上游流式，同时保留客户端响应模式。

## 5.3 Message 与 Block

`Message.Role` 至少规范化为 user、assistant、system/developer、tool 的语义；各目标如何落位由 Shape 决定。内容使用有序 Block 列表，不能在解码时把文本、推理和工具调用揉成单一字符串。

| Block 类别 | 规范内容 | 跨协议处理重点 |
|---|---|---|
| Text | 文本、缓存控制、引用附件 | 保持增量顺序；引用偏移按 Unicode 语义重算 |
| Image / Media | MIME、base64/data URI/URL、文件名、detail | 目标不支持时给说明性文本或拒绝，不静默丢图 |
| Refusal | 拒绝文本与原因 | 不当作普通 assistant 成功文本混淆 |
| ToolCall | ID、名称、参数原文/对象、签名、来源 index | ID 稳定；参数增量只能追加到同一调用 |
| ToolResult | 对应 ID、内容块、错误状态 | 配对与角色落位按目标修复；孤儿结果不能伪造成功调用 |
| Thinking | 明文推理、summary、预算/effort 相关元数据 | 明文与加密签名分离；异族签名不可互认 |
| RedactedThinking | 加密或遮盖内容、来源族 | 同族保留；异族跳过并报损耗 |
| HostedTool | 服务端工具声明与调用/结果原文 | 只映射语义明确的能力，其余同族 opaque 回写 |
| Citation | URL、标题、位置、来源文本 | 目标无引用模型时按明确策略转为文本或诊断 |
| Opaque | 原始 JSON、来源族、原始类型与路径 | 同族回写，异族默认跳过；绝不猜测语义 |

空块、空 properties、空 content 与显式 `{}` 的含义不同。编码器应避免为了“让 JSON 好看”而伪造空 message、空 tool input 或空响应项。

## 5.4 Response 与 Usage

Response 至少包含响应 ID、对外模型名、上游真实模型名、按序内容块、终止原因、usage、服务端状态与诊断。对外模型名和上游真实模型名分离，避免跨协议后把 native model 泄漏给只认识用户模型的客户端。

Usage 不应只有 input/output 两个整数。推荐保留：

- 输入、输出、总 token，以及缓存创建、缓存读取、不同 TTL 的缓存写入。
- reasoning/thoughts token、候选与服务端工具相关计量（若来源提供）。
- 各字段“精确、估算、缺失”的口径标记。
- 原始 usage 的同族原文槽位，供同协议再编码保留新增字段。

合并规则必须显式：流尾非零字段是否覆盖、零值是否代表真实零、输入是否包含缓存读取，都不能由各协议自行猜测。估算值不得伪装成上游精确账单。

## 5.5 Event 模型

建议事件类型覆盖：response/message 开始、block/item 开始、文本增量、推理增量、签名增量、工具参数增量、引用增量、block/item 结束、usage 更新、终止、错误与保活。

每个事件携带的逻辑定位信息包括 response ID、output index、content index、tool index 与 tool call ID。并不要求所有协议原生都有这些字段；Decoder 负责从上游 index 建立稳定身份，Encoder 再映射成目标协议的序号空间。

<span class="badge badge-risk">边界风险</span> 不能把 Anthropic 的全局 content block index 直接当 OpenAI tool_calls index，也不能把 Responses output_index 当成所有客户端都能理解的稠密块号。它们属于不同序号空间，需要每流状态表。

## 5.6 Clone 的不变量

Clone 后必须同时满足：

1. 修改克隆的模型、System、Message、Block、Tool、Media、Thinking、Opaque 或 RawMessage，不影响原始对象。
2. 原始 nil 与显式空值不被 Clone 擅自改成另一状态。
3. 签名与原文槽位按值复制，不能共享底层可写 byte slice。
4. Clone 不执行目标 Shape；目标规整只发生在编码阶段。
5. 每次 Attempt 的 StreamDecoder 和参数覆盖都拿到独立数据。

建议使用“修改克隆后递归比较原对象”的测试，而不是只测顶层指针不同。

## 5.7 Aggregate 的不变量

事件聚合是流式转非流式的核心，不是简单拼接文本。聚合器应按块类型分别累积文本、推理与工具参数，保留响应 ID、终止原因、usage 和服务端回执，并处理：

- start 自带初始 input 与后续 delta 的重复/占位关系。
- tool arguments 分片拼接和最终 JSON 校验。
- signature 在独立事件与 item.done 中重复出现时的去重。
- finish 先到、usage 后到的时序。
- EOF 时未闭合块与缺失终帧。
- 同一响应里文本、推理、工具和服务端工具交错出现。

异常终止的 Aggregate 结果必须带完成状态，调用方不能只看 `error == nil` 就把它当正常响应。

# 6. Codec 契约、注册表与诊断

## 6.1 入站与出站接口必须分开

入站 Codec 面向客户端：解码客户端请求、编码客户端响应与流、渲染客户端错误。出站 Codec 面向上游：编码目标请求、提供目标 Endpoint 元数据、解码上游响应与流、解析上游错误。

<span class="badge badge-design">目标接口</span> 可沿用两套参考实现已验证的职责划分，再让公共门面返回结构化结果：

```go
type StreamDecoder interface {
    Feed(event, data string) ([]ir.Event, error)
    Finish() ([]ir.Event, error)
}

type InboundCodec interface {
    Name() Protocol
    DecodeRequest(body []byte) (*ir.Request, error)
    NewStreamEncoder(req *ir.Request) StreamEncoder
    EncodeResponse(resp *ir.Response) ([]byte, error)
    RenderError(err *ir.Error) (int, []byte)
}

type OutboundCodec interface {
    Name() Protocol
    Caps() Capabilities
    EncodeRequest(req *ir.Request) ([]byte, error)
    Endpoint(baseURL, nativeModel string, stream bool) Endpoint
    NewStreamDecoder() StreamDecoder
    DecodeResponse(body []byte) (*ir.Response, error)
    DecodeError(status int, header http.Header, body []byte) *ir.Error
}
```

最终代码是否让 `Finish` 同时返回 error、是否把 `http.Header` 换成轻量 Header 类型，可在实现阶段定案；但一旦发布公共接口，就应通过兼容测试稳定语义。纯转换内核若希望完全去除 `net/http` 依赖，可用 `map[string][]string` 或自有 Header 类型替代。

## 6.2 注册表

注册表至少提供按名称获取 Inbound/Outbound、列出方向支持、返回能力快照和迭代通用矩阵测试。注册时应拒绝空名称、重复注册、方向不完整和 nil 构造函数。

通用测试不得手写一份容易过期的协议名数组；应从注册表取 outboundNames/inboundNames。新增协议后，若缺少工具或推理能力，矩阵应要求它显式声明限制，而不是悄悄跳过。

## 6.3 Capabilities 是行为契约

能力位不能只用于展示管理 UI，它必须驱动编码和测试断言。建议至少覆盖：

| 能力组 | 代表维度 |
|---|---|
| 内容 | 结构化 system、图片输入、音频/视频、文档、多模态输出 |
| 工具 | function tools、并行工具、tool_choice 模式、托管工具、工具结果媒体 |
| 推理 | thinking、effort/budget、签名、加密推理、summary |
| Schema | 方言、允许/剔除关键字、联合 type、strict、响应 Schema |
| 流式 | cache breakpoints 上限、stop 上限、多候选、引用、错误事件 |
| 响应 | logprobs、usage 明细、refusal、服务端工具回执 |
| 会话 | previous_response_id、conversation、background、其他服务端状态 |
| 互斥 | thinking 是否排除 temperature/top_p，其他模型参数互斥 |

能力为零值时必须意味着“不支持/不声明”，不能隐式回落到无限支持。上限为 0 的语义要区分“完全不支持”和“未声明上限”。

## 6.4 结构化 Diagnostics

现有实现的字符串说明便于人工阅读，但新公共契约建议升级为可检索结构：

```go
type Diagnostic struct {
    Code       string
    Severity   Severity
    Stage      Stage
    Path       string
    From       Protocol
    To         Protocol
    Action     Action
    Reason     string
    ItemCount  int
}
```

`Code` 应稳定，例如 `tool.signature.dropped`、`responses.session.unsupported`、`schema.keyword.removed`；`Path` 定位到 `messages[3].content[1]` 或 `tools[2].schema`；`Action` 区分 dropped、rewritten、truncated、synthesized、estimated、rejected。

自由文本 `Reason` 用于人读，指标和聚合只依赖稳定 Code。诊断不得包含 API Key、完整对话、媒体 base64 或加密推理正文。

## 6.5 转换策略

建议提供两种显式模式：

| 模式 | 行为 | 使用场景 |
|---|---|---|
| Compatibility | 执行已登记的降级、替换、截断与说明性文本，返回 Diagnostics | 默认数据面兼容真实客户端 |
| Strict | 遇到语义丢失或身份无法配平即返回 `UnsupportedSemanticError` | 管理面预检、能力验证、高保真需求 |

Schema 大小写化、联合 type 的等价折叠等“换写法但未丢约束”不应一律报有损；剔除 `minLength`、`additionalProperties` 等约束才属于真实损失。坏 JSON Schema 可以降级为空 object Schema 让请求继续，但必须报告替换，Strict 下应拒绝。

# 7. 请求 Shape、Schema 与参数覆盖

## 7.1 Shape 的固定顺序

推荐 Outbound 编码内部按以下顺序执行：

```text
IR 深克隆/只读检查
→ 顶层参数范围与互斥
→ system 与消息角色落位
→ 内容块与媒体转换
→ 工具声明、tool_choice、历史调用配对
→ Schema 方言归一
→ cache breakpoint 与 stop 上限
→ 序列化为目标 wire body
→ defaults → overrides（通用 wireparam）
```

Shape 不应修改传入的原始 IR。defaults 只填缺失字段，overrides 无条件覆盖；二者都必须发生在目标协议编码之后，才能使用目标原生嵌套字段。

## 7.2 System 落位

| 目标承载 | 转换规则 | 必测风险 |
|---|---|---|
| 原生块数组 | 保留文本、媒体、缓存控制与顺序 | 不丢非文本块，不伪造空 system |
| 单一字符串 | 多文本块以空行分隔，媒体转说明性文本 | 防止相邻文本粘连，图片不可静默消失 |
| role=system/developer 消息 | 按目标角色优先级和位置写入 | 不与用户消息错序，不重复注入 |
| systemInstruction / instructions | 使用目标字段与结构 | 空 system 不输出空字符串或空 parts |

## 7.3 工具前置条件

无工具声明时，`tool_choice` 必须丢弃或拒绝并诊断；具名 tool_choice 指向未声明工具时，兼容模式可降为 auto，Strict 应拒绝。合法 auto、none、required 与具名调用应按目标原生形态保留。

Gemini 使用 toolConfig 等自己的字段，测试不能只查字符串 `tool_choice`。同理，停止序列可能位于 `stop_sequences`、`stop` 或 `generationConfig.stopSequences`，应按协议字段取值断言。

## 7.4 JSON Schema 方言

Schema 归一必须递归，且保留原始 `json.RawMessage` 供无方言限制协议逐字透传。至少覆盖：

| 形态 | 兼容动作 | 是否真实有损 |
|---|---|---|
| `$schema`、`$id`、`title` 等目标拒收关键字 | 按目标 Drop 清单剔除 | 视关键字是否影响验证；剔除即记录路径 |
| `additionalProperties` | 目标不允许时剔除 | 是，验证约束减少 |
| `minLength`、`maxLength`、数值/数组边界 | 目标不支持时剔除 | 是 |
| `type: ["string", "null"]` | 折叠成目标可接受表达 | 若语义等价，不应误报丢失 |
| 缺顶层 `type` | 补 `object` 或目标要求类型 | 属结构修复，记录 rewritten |
| 非法/截断 JSON | Compatibility 替换为安全空 object Schema；Strict 拒绝 | 是 |
| 嵌套 `deprecated` 等未知关键字 | 按方言递归清理或保留 | 依目标能力 |

测试既要断言“该丢的键不存在”，也要断言“方言为空的协议 schema 原文仍在”。后者不能只比较重新序列化后的 map，因为键顺序会变化。

## 7.5 Cache、Stop 与推理互斥

- cache breakpoint 数超过目标上限时，从明确优先级保留，不得简单随机截断；数量未超上限不应产生说明。
- 不支持断点的目标清理 cache_control，并只报一条可聚合诊断，避免每个块重复刷屏。
- stop sequences 按目标上限截断；无上限目标全部发出；不支持 stop 的目标明确报告。
- 声明 thinking 与采样参数互斥的目标必须移除 temperature/top_p；未声明互斥的目标不得擅自清除。
- 推理预算必须满足 `budget < max_tokens` 等目标约束；过小预算导致关闭推理时，要区分“客户端未启用”和“被 Shape 关闭”。

## 7.6 Wire 参数覆盖与保留字段

通用 `wireparam` 可以来自现 Agent 的 `paramover` 思路，但配置存储不进入新仓。应用器需支持嵌套路径、对象合并、数组与显式 null 的确定语义，并保护模型、stream 等保留字段不被运维覆盖破坏转换状态。

推荐返回应用轨迹：哪个键由 default 填入、哪个键被 override 覆盖、哪个保留字段拒绝修改。响应日志只记录键路径和动作，不记录完整 body。

# 8. 流式转换与终止不变式

## 8.1 SSE 读取不是按行 split 就结束

目标实现需要正确处理 CRLF、空行分帧、多行 data、event 缺省、注释/keepalive、`[DONE]`、EOF 和事件大小上限。一个网络 Read 可以包含半个事件或多个事件，Feed 的输入应是解析后的 SSE event/data，而不是假定 TCP chunk 与事件对齐。

保活事件可以维持连接，但不能被当成功成语义内容提交给客户端，也不能触发错误的 response 开始。

## 8.2 每条流的独立状态

一次上游流至少维护：响应身份、当前内容块、Anthropic block index、OpenAI tool index、Responses output item、工具 ID/名称/参数缓冲、推理签名、终态和 usage。一次客户端编码流也维护自己的打开块与序号映射。

这些状态不得放在协议包级全局变量；同一 Codec 可并发服务多个请求，但 StreamDecoder/StreamEncoder 必须每流新建。

## 8.3 工具调用配平

工具流是最容易产生“看似有文本、客户端却解析失败”的部分，必须满足：

1. OpenAI 首帧可能只有 index，随后才有 ID、name 和 arguments。名称未齐时缓存参数，不能提前发出不完整的 Anthropic tool_use start。
2. Anthropic `input_json_delta` 必须属于已打开的 tool_use block，并在 block_stop 前结束。
3. Responses function_call item 的 ID、call_id、name 与 arguments 要区分，不能用一个字段同时充当所有身份。
4. Gemini 没有通用 tool call ID 时，可按名称与出现顺序合成稳定 ID；历史 functionResponse 必须能配回同一调用。
5. 文本、推理和工具交错时先关闭不兼容的旧块再开新块，index 单调且映射稳定。
6. EOF 时参数不完整要标错误或不完整，不得把半截 JSON 静默改成 `{}` 并宣称成功。

## 8.4 终止与 Finish

Finish/Finalize 的职责是冲刷合法状态，不是把任何断流伪装成正常结束。应区分：

| 场景 | 允许动作 | 禁止动作 |
|---|---|---|
| 正常上游终帧 | 关闭块、映射 stop reason、写 usage 与客户端终帧 | 重复发送已完成块 |
| finish 已到、usage 未到 | 暂存终止，等待可接受的 usage 终帧或明确超时策略 | 提前终止后又在终帧外补 usage |
| 上游显式 failed | 映射失败状态与错误，尽力关块 | 写正常 completed |
| EOF 缺终帧 | 标异常，按客户端协议给流内错误或异常终止 | 伪造 `stop` / `end_turn` 成功 |
| 客户端取消 | 关闭上游 body，停止转换与计费中的后续消耗 | 再启动一次 failover |

终止原因映射应集中管理，例如 stop/end_turn、length/max_tokens、tool_calls/tool_use、content_filter/refusal 等；未知原因保留原文并诊断，不要全部归为 stop。

## 8.5 非流式聚合与 JSON 兜底

客户端非流式时仍消费同一 IR Event 序列并聚合。若上游忽略 stream=true 返回完整 JSON，OutboundCodec 用 DecodeResponse 解析，再将 Response 转为等价事件序列，使后续客户端流式/非流式编码不另写语义分支。

非流式响应的 Content-Type 必须显式回到 `application/json`，不能沿用上游 SSE。聚合应设置响应体与内容块上限，并在超限时返回确定错误。

## 8.6 流式矩阵必须验证帧形，而不仅是文字

每种客户端协议都有独立终帧与帧结构要求。测试至少需要：

- Anthropic：message_start、content_block_start/delta/stop、message_delta、message_stop 的完整配对。
- Chat Completions：首 chunk role、tool_calls index、最终 finish_reason、usage 与 `[DONE]`。
- Responses：created、output_item/content_part、delta、done、completed/failed/incomplete 的 ID 与 index 一致。
- Gemini 出站：流式 candidate/part 与最终 finish/usage 的合法形态，作为上游输入可被 Decoder 再解码。

断言“输出中包含某段文本”不足以发现块未关、index 漂移、事件重复和终帧缺失。

# 9. 四协议语义映射与有损边界

## 9.1 请求侧对照

| 语义 | Anthropic Messages | Chat Completions | Responses | Gemini 出站 |
|---|---|---|---|---|
| 对话容器 | `messages` + 顶层 `system` | `messages`，system/developer 为角色 | `input` items + `instructions` 等 | `contents` + `systemInstruction` |
| 内容单元 | 有序 content blocks | 字符串或 content parts | 多种 typed items 与 content parts | `parts` |
| 工具声明 | `name/input_schema` | `function.name/parameters` | function 与多类托管工具 | functionDeclarations 与 Schema 方言 |
| 助手工具调用 | `tool_use`，input 为对象 | `tool_calls`，arguments 为字符串 | `function_call` item | `functionCall` part |
| 工具结果 | user 内 `tool_result` | 独立 tool role 消息 | `function_call_output` | `functionResponse` part |
| 推理 | thinking/redacted_thinking + signature | reasoning_content 等厂商方言 | reasoning item / encrypted_content | thought 与 thoughtSignature |
| 停止 | `stop_sequences` | `stop` | 文本与工具终止语义 | `generationConfig.stopSequences` |
| 服务端会话 | 容器/部分服务端能力 | 通常由提供商扩展 | previous_response_id、conversation、store、background 等 | 依具体 Gemini API 形态 |
| 流式单位 | content block 生命周期 | choice delta + tool index | response/output item 事件 | candidate/content/part 增量 |

这张表是定位图，不表示字段可以机械改名。比如 Chat arguments 字符串与 Anthropic input 对象之间需要 JSON 解析、增量配平和非法 JSON 处理；Responses reasoning item 也不能仅改成 thinking 文本就声称保留加密签名。

## 9.2 Anthropic 适配要点

- `max_tokens` 等必填字段在出站时校验；缺省时不能凭空捏造一个看似合理的值而不诊断。
- system 优先保留结构块；文本折叠只发生在目标只能接字符串的方向。
- 流式严格维护 content block 的开合与全局 index；thinking、redacted_thinking、text、tool_use 与 hosted tool 块不能共用一套文本假设。
- thinking signature 和 redacted 内容按协议族保留。异族来源的签名不得回填给 Anthropic，避免上游 400。
- tool_result 的错误状态、媒体内容和 tool_use_id 配对必须保留；孤儿结果进入修复或拒绝路径。

## 9.3 Chat Completions 适配要点

- function schema 包在 function 对象中，工具结果通常需要独立 tool 消息并携带 tool_call_id。
- assistant 多条 tool_calls 以工具自己的 index 空间关联，不能与文本 content index 混用。
- arguments 是字符串，流式增量可直接分片；转为对象应在完整 JSON 可解析后进行。
- 多候选、logprobs 和厂商扩展不能假定其他协议可承载。若 IR 首阶段只保留主候选，必须显式声明并诊断。
- reasoning_content 是常见但非完全统一的扩展；不能据此推定任意 OpenAI 兼容上游都支持同样字段。

## 9.4 Responses 适配要点

- Responses 的 input/output 是 typed item 序列，不是 Chat messages 的另一种包装。message、reasoning、function_call、function_call_output 与托管工具 item 各有身份和状态。
- response.completed/failed/incomplete 必须区分；最终 output 为空时，可在证据充分时从累计 delta 补建，但不得凭空制造 message。
- `previous_response_id`、conversation、background 和其他服务端状态具有上游归属。换到另一 Upstream 后，原状态可能不存在，不能当作普通 prompt 字段迁移。
- 请求 encrypted reasoning 时需要目标支持的 include/状态选项；回程签名可能在独立事件和 item.done 中出现，要去重。
- output_index、item_id、content_index 与 call_id 分别维护，防止流式跳项后序号错位。

## 9.5 Gemini 出站要点

- system 进入 systemInstruction，消息进入 contents/parts，model 角色与 assistant 映射。
- functionCall/functionResponse 的 ID 语义不如其他协议统一；合成 ID 必须在本次历史和流式映射中稳定。
- thoughtSignature 属于 Gemini 族签名，不应写入 Anthropic 或 Responses；异族签名进入 Gemini 时同样不能伪造。
- Schema 方言、字段大小写、停止序列和 thinkingConfig 位于目标原生结构，参数覆盖应使用这些原生键。
- Gemini 是首阶段唯一出站-only 协议；公共门面不得因此把它误注册为可用 Inbound。

## 9.6 有损动作总表

| 语义 | Compatibility 建议 | Strict 建议 | 重试/调度附加约束 |
|---|---|---|---|
| 异族推理签名/加密思考 | 丢弃签名，可保留明文推理；记录 dropped | 拒绝需要保留签名的转换 | 换账号/协议可能使历史签名失效 |
| 同族未知 item/part | opaque 原文回写 | 允许 | 原文只能回写同族目标 |
| 跨族未知 item/part | 跳过并记录路径 | 拒绝 | 不得把原文键直接塞给目标 |
| Responses 服务端会话链 | 无通用转换时拒绝或要求客户端改为无状态历史 | 拒绝 | 禁止盲目跨 Upstream failover |
| 托管工具 | 仅映射已建模语义，其余同族 opaque/跨族降级 | 拒绝未建模部分 | 服务端资源可能绑定原账号 |
| 多候选 | 首阶段保留主候选并诊断 | 多候选请求拒绝 | 用量需说明是否只含主候选 |
| logprobs | 无 IR 表达时丢弃并诊断 | 请求 logprobs 时拒绝 | 不得伪造空 logprobs 成功 |
| 不支持媒体 | 说明性文本或明确错误，按媒体策略配置 | 拒绝 | 不可静默删除用户截图/文件 |
| Schema 约束剔除 | 剔除并给字段路径诊断 | 拒绝影响验证语义的剔除 | 重试不能沿用已剔除 Schema 的 IR |
| cache breakpoint 超限 | 按优先级截断并诊断 | 可拒绝或允许显式截断策略 | 缓存损失通常不是语义错误，但影响成本 |
| usage 缺失 | 可估算并标 estimated | 可接受但必须标口径 | 调度计费不得把估算当精确对账 |

“Compatibility”不是一律继续。无法保持工具身份、会话状态或响应完整性时，最安全的兼容行为是明确错误，而不是生成一个结构上貌似成功的响应。

# 10. 错误、用量与可观测性

## 10.1 错误的三段式

推荐错误链路固定为：

```text
上游状态码 / 错误体 / 流内错误事件
→ OutboundCodec.DecodeError 归一为 ir.Error
→ Agent 根据 pre-commit、重试预算和业务规则决定结局
→ InboundCodec.RenderError 按客户端协议输出
```

`ir.Error` 至少含类别、HTTP 状态、协议错误类型、可重试提示、Retry-After、上游 request ID、是否上下文超限、是否流内，以及脱敏后的消息。是否真的换目标由 Agent/Relay 决定，Codec 不自行执行重试。

## 10.2 客户端错误形状

| 入站协议 | 非流式错误外形 | 流式要求 |
|---|---|---|
| Anthropic | 顶层 `type:error` 与 `error.type/message` | 使用客户端可识别的 error 事件，并尽力关闭块 |
| Chat Completions | `error.message/type/code` | 未提交可用 HTTP 错误；已提交用协议可接受错误/终止表达 |
| Responses | `error.type/code/message` | response.failed/error 等事件与最终状态一致 |

状态码分类至少区分 invalid_request、authentication、not_found、rate_limit、context_exceeded、timeout、transport、upstream 与 internal。未映射的上游错误不能默认记成目标鉴权失败并烧掉账号池。

## 10.3 Retry-After 与限流

429 和配额错误需要提取 Retry-After，兼容秒数与 HTTP 日期等合法形式，并保留来源头。Transformer 只返回解析结果；退避、冷却写库和下一目标选择由集成方执行。

错误诊断可记录上游 request ID 和状态，不记录 Authorization、x-api-key、Set-Cookie 或完整错误 body。上游错误原文可能回显请求内容，也需长度限制和敏感信息清理。

## 10.4 Usage 归一与观测指标

每次 Attempt 形成独立 usage 与诊断集合，最终客户端请求再聚合展示。推荐指标：

- 按入站×出站协议统计请求、成功率、首事件时延、流时长和终止原因。
- 按 Diagnostic Code 统计 dropped/rewritten/truncated/estimated 次数，而不是记录每条自由文本。
- 工具调用开始、完成、参数不完整、ID 合成和孤儿结果数量。
- cache breakpoint 保留/裁减数，schema 剔除键种类，签名丢弃数。
- pre-commit 重试数、committed 后断流数、Finalize 补关块数、非正常终帧数。
- 精确/估算/缺失 usage 分开计数，输入/输出/缓存/推理 token 分开记录。

请求流水可记录目标 ID、协议、native model、Attempt 轨迹和诊断代码，但不应记录对话正文、媒体、签名、加密思考或凭据。

# 11. 安全、性能与资源边界

## 11.1 安全边界

Transformer 默认只接收请求体与必要的协议元数据，不需要长期凭据。即使 Endpoint 接口收到 baseURL，也不应把完整带 query secret 的 URL写入诊断或错误。

公共库需要防御：

- 请求体、单个 SSE 事件、data 累积、工具参数、Schema 递归深度和媒体 base64 的无界增长。
- JSON 深层嵌套与循环引用导致的栈或内存问题。
- 压缩请求解压后超限；该限制可由 Agent 入口执行，但库应支持调用方传入预算。
- 错误与诊断泄漏敏感正文、URL 查询参数和凭据头。
- opaque 跨族回写形成字段注入，或把客户端提供的原生字段覆盖到不应当控制的 Target 参数。

## 11.2 性能原则

首阶段优先正确性与可观测性，不以“零分配”作为目标。可安全实施的优化包括：

- 只在 Attempt 开始时 Clone，一次编码内复用该克隆，不在每个 Shape 子步骤重复深拷贝。
- RawMessage 在只读且来源族一致时直接搬运，避免多次 map 解码/编码。
- SSE scanner 复用有界 buffer，但禁止复用仍被事件引用的可写底层数组。
- Diagnostics 按请求聚合重复 Code+Path 模式，设置数量上限并保留溢出计数。
- 非流式聚合同步执行，不额外启动无必要 goroutine；取消由调用方 context 驱动。

基准测试至少覆盖长文本、多工具、大 Schema、多轮历史和高频小 delta。任何字节缓存优化都必须先通过 Clone 与并发竞态测试。

## 11.3 背压与取消

进程内 Bridge 应让调用方逐事件拉取或有界传递，不在 Transformer 内无界堆积 channel。客户端写阻塞或取消时，Agent 能停止读取上游并关闭响应体；转换器不得另起后台 goroutine 继续产出无人消费的事件。

非流式聚合是唯一有意等待完整响应的路径，必须有明确大小和超时预算。Stream Finish 应可重复调用的语义要么明确幂等，要么明确返回已关闭错误，不能依赖调用方“应该不会调用两次”。

# 12. 新仓库模块与公共 API

<div class="figure"><img src="assets/04-module-extraction.svg" alt="模块提取与边界"><div class="caption">图 4　模块提取：转换语义进入新仓，HTTP、调度、存储与凭据留在外部</div></div>

## 12.1 推荐目录

```text
model-surge-transformer/
  go.mod
  ir/
    request.go           请求、消息、块、工具与 Clone
    response.go          响应、事件、usage、终止与聚合
    error.go             规范错误与分类
    opaque.go            来源族、原文槽位与保真规则
  codec/
    codec.go             Inbound / Outbound / Stream 接口
    registry.go          方向注册表与枚举
    capabilities.go      能力与限制声明
    diagnostic.go        结构化损耗与动作
    sse.go               通用有界 SSE 解析工具
    anthropic/
    chatcompletions/
    responses/
    gemini/
    schemadialect/
  shape/
    shape.go             目标结构规整入口
    tools.go             工具前置条件与配对
    params.go            范围、互斥、stop、cache、thinking
  wireparam/
    apply.go             defaults / overrides / reserved fields
  bridge/
    stream.go            纯事件桥与 Finish
    aggregate.go         非流式聚合
    response_events.go   完整 Response 转事件
  transformer.go         稳定公共门面
  internal/
    testmatrix/           可复用矩阵构造与协议帧断言
  docs/
```

`internal/testmatrix` 只放新仓内部测试辅助；若希望其他集成仓复用契约测试，应改为公开的 `testkit` 包，并把它当稳定 API 维护。

## 12.2 公共门面

建议根包只暴露少量高阶入口，具体 IR 与 Codec 仍在子包：

```go
type Transformer struct { /* registry + policy */ }

func New(opts ...Option) (*Transformer, error)
func (t *Transformer) Inbound(name Protocol) (codec.InboundCodec, bool)
func (t *Transformer) Outbound(name Protocol) (codec.OutboundCodec, bool)
func (t *Transformer) DecodeRequest(name Protocol, body []byte) (DecodeResult, error)
func (t *Transformer) EncodeRequest(req *ir.Request, target Target) (EncodeResult, error)
func (t *Transformer) NewBridge(in, out Protocol, req *ir.Request) (*bridge.Stream, error)
```

`Target` 只含转换需要的协议、native model 和参数策略，不含 Relay 的评分、权重、冷却或数据库 ID。Agent 可以把完整 TargetLease 在自己层转换为这个窄结构，避免新仓依赖调度契约。

## 12.3 依赖规则

依赖方向固定为：

```text
protocol implementations → codec contracts → ir
shape / wireparam → ir + codec capabilities
bridge → ir + codec contracts
root transformer → 上述公共包
Agent / Relay → root transformer
```

禁止反向依赖：IR 不 import Codec；Codec 接口不 import Agent；协议包不 import Relay；bridge 不 import store 或 relayclient。Endpoint 所需的 baseURL/nativeModel 通过参数传入，不读取环境变量。

## 12.4 版本与发布

公共接口使用语义化版本。`v0` 阶段允许在变更记录中明确破坏，但每次破坏都需同步契约测试；进入 `v1` 后，协议常量、Diagnostic Code、错误分类和 IR 缺省语义视为兼容契约。

新增协议或字段优先增量扩展。改变 Clone、usage 合并、终止原因或错误分类属于行为变更，即使 Go 函数签名未变，也要在发布说明中列出。

# 13. 测试与质量门禁

## 13.1 测试分层

| 层 | 范围 | 主要发现的问题 |
|---|---|---|
| IR 单元 | Clone、Aggregate、usage、stop、opaque、错误 | 浅复制、缺省被伪造、聚合错序、原文跨族泄漏 |
| 协议单元 | 每协议请求/响应/流/错误 | 字段方言、事件形状、index、签名和边界条件 |
| 交叉矩阵 | 三入站 × 四出站 | 公共语义丢失、同族与跨族行为漂移 |
| Shape 矩阵 | 病态 Schema × 出站；约束 × 出站 | 上游 400、非法 tool_choice、system/cache/stop 形状错误 |
| Bridge 契约 | Feed 分片、Finalize、聚合、JSON 兜底 | 块未关、工具参数错配、终帧缺失、usage 丢失 |
| Attempt 集成 | fake Relay + fake Upstream + 真 Bridge | 重试污染、跨协议 failover、committed 后拼流 |
| 真实上游 |  opt-in 的厂商凭据与小模型调用 | 文档/测试与实际上游行为偏差 |

通用测试从注册表枚举协议。新增协议若不支持工具或推理，应显式登记限制；通用矩阵遇到未声明的不适用项应失败，提醒维护者补齐能力说明。

## 13.2 请求语义矩阵

每个入站构造包含文本、system、工具声明、历史 tool_call/tool_result、推理、媒体、stop、cache 和 usage 相关选项的基底请求，再对每个出站编码并做两类断言：

1. **解码回原 IR 断言语义**：在可行时使用同协议 Inbound 再解码，比较文本、工具、推理与关键参数，而不是只看请求体字符串。
2. **目标原生形状断言**：按目标 DTO 或字段路径检查，确保工具、system、stop、cache 和 generationConfig 等落在正确位置。

两条编码路径若同时存在，例如普通 Encode 与带损耗描述的 Encode，应断言字节一致；损耗描述不能改变 wire body。

## 13.3 Shape 矩阵

现 Agent 的 `【新】backend/codec/shapematrix_test.go` 已给出可迁移范式：Schema 方言、tool_choice 前置条件、system 落位、cache 断点、thinking 与采样互斥、stop 上限均按 Capabilities 分两档断言，而不是把协议名写死成两张清单。

特别值得保留的判据包括：方言为空时 Schema 原文必须透传；只有真实剔除约束才报 tool schema 损耗；无 tools 时不能出现 tool_choice；具名工具缺失时兼容模式降为 auto；多段 system 文本不能以无分隔拼接；空 system 不输出目标字段；超 cache/stop 上限才报裁剪。

## 13.4 流式分片与属性测试

同一逻辑事件序列至少用以下分片方式执行，最终结果应等价：

- 每个完整 SSE 帧一次 Feed。
- 每个网络字节一个片段，再经 SSE parser 组帧。
- 在 JSON 字符串、UTF-8 多字节字符、CRLF、`data:` 多行与 `[DONE]` 前随机切分。
- 工具 ID、name、arguments 以不同先后顺序和分片大小到达。
- finish、usage、signature 与 item.done 以协议允许的不同时序到达。
- 在每个可能位置注入 EOF、显式 failed 和客户端取消。

属性断言不只比较最终文本，还包括：块严格配对、index 单调、tool ID 唯一且结果可配对、终帧至多一次、completed 与 failed 互斥、usage 不被后续零值擦除。

## 13.5 重试隔离测试

构造第一目标为 Anthropic、第二目标为 Gemini/Responses 的混合路径，在第一目标编码后故意失败，然后验证：

- 第二目标不包含第一目标专属字段或参数覆盖残留。
- 原始 IR 的 model、stream、Schema、签名、cache 和工具输入未被第一 Attempt 修改。
- 每次 Attempt 的 native model 和 Endpoint 独立。
- tried IDs 只追加，不清空；达到预算后不再 Dispatch。
- committed 后注入错误不会创建第二目标请求。

这类测试应在 Agent 集成仓与新仓 `testkit` 契约中各有一层：前者验证真实编排，后者为其他调用方提供可复用防线。

## 13.6 Fuzz、并发与变异检查

Fuzz 目标包括各协议 DecodeRequest、DecodeResponse、SSE parser、StreamDecoder.Feed/Finish、Schema 归一和错误解析。崩溃、无限循环、非法 JSON 输出和未受限内存增长都是门禁。

CI 应运行 `go test -race`。本机无 gcc 时可先运行普通测试，但不能据此声明竞态已验证；竞态门禁放在具备 Race 工具链的 CI。

对关键不变式可做有限变异验证：有意移除 Clone 深复制、committed 判断、工具 PendingArguments 或 Finish 关块，确认对应测试会失败。变异代码必须能编译，存活项先归因，不把“测试变红”当成唯一分析。

## 13.7 真实上游验收

真实上游测试默认跳过，只有显式环境变量和凭据存在时运行。每种目标至少执行：纯文本、带图片、单工具、多工具并行、推理、非流式、流式中断与 429/无效凭据错误样例。

验收记录包括上游 request ID、实际返回协议版本、损耗诊断和用量口径，不保存秘密或完整用户数据。真实端点失败要区分厂商限流、测试代码错误与转换差异，不能简单重试到通过。

# 14. 分阶段实施与切换方案

## 14.1 Phase 0：冻结契约与来源基线

建立 go.mod、目录和注册表，确定 IR 缺省语义、协议常量、Diagnostic Code、错误分类与 Clone 不变式。把两套参考实现的关键单元测试先迁入，保持原测试意图，再改公共命名。

验收：新仓独立 `go test ./ir ./codec/...` 通过；依赖检查证明没有 Agent/Relay/store import；公开协议清单与能力表可生成。

## 14.2 Phase 1：请求与非流式响应

迁移三种入站、四种出站的 DecodeRequest/EncodeRequest、DecodeResponse/EncodeResponse、错误和 Schema 方言，接入 Shape 与 wireparam。暂不做生产切换。

验收：三×四请求矩阵、非流式响应矩阵、错误矩阵、Clone 隔离和参数覆盖全绿；同协议 opaque/显式零值往返通过。

## 14.3 Phase 2：流式状态机与聚合

迁移四协议 StreamDecoder、三协议 StreamEncoder、Finish、Aggregate 和完整 JSON 兜底，建立统一 Bridge。

验收：所有分片与终帧属性通过；工具、推理、引用、usage、stop 和错误流矩阵通过；Fuzz 与 Race 在 CI 通过。

## 14.4 Phase 3：Agent 灰度集成

Agent 通过窄 Target 适配器调用新 module，保留旧实现作短期对照但不为新请求维护双套业务逻辑。可在测试/预发对同一输入运行旧新转换并比较规范化 IR、诊断和帧形。

验收：fake Relay 跨协议重试、pre-commit 失败、committed 断流、Outbox、取消与真实上游 smoke 全通过。灰度只改变 Codec 提供方，不同时引入调度或存储改造。

## 14.5 Phase 4：切换与旧代码退场

按单一功能提交切换 Agent 依赖，观察诊断率、协议错误率、工具配平失败和 committed 断流。稳定后删除 Agent 内重复 IR/Codec，避免长期双源漂移。

回退应回退 module 依赖与适配层，不回滚数据库或调度契约；新 Transformer 不应引入自己的生产数据库，因而不存在数据迁移回滚问题。

## 14.6 可选 Phase 5：独立服务适配器

只有出现非 Go 调用方或独立扩缩容需求时才增加 `cmd/transformerd`。先定义版本化内部 API、认证、SSE 背压、取消、请求大小和诊断传输，再做部署。

该阶段不得改变纯内核契约，也不得让生产 Agent 无条件多走一次网络。独立服务是另一种集成方式，不是默认目标架构。

## 14.7 整体验收清单

- 三种入站、四种出站与方向注册一致，Gemini 不错误暴露为入站。
- 同协议无外层字节旁路，同族保真和跨族降级有测试。
- 原始 IR 不可变，每次 Attempt 重新 Clone、Encode 和应用参数。
- 工具 ID/参数/index、推理签名、opaque、媒体和 Responses 状态均有明确边界。
- 正常、显式失败、EOF、超时、取消与 committed 后错误均产生合法结局。
- Diagnostics 稳定、可聚合、无敏感正文；usage 精确与估算分账。
- 新仓无调度、凭据、PG/Redis、Outbox 和公共 HTTP 耦合。
- 单元、矩阵、Fuzz、Race、Agent 集成和真实上游验收按各自范围通过。

# 15. 开源转换平台调研与选型对比

## 15.1 调研口径与硬约束

本章回答三个问题：业界主流开源协议转换平台有哪些；它们的架构与保真边界相对本设计处于什么位置；是否存在可以直接替代自研内核的现成方案。调研日期为 2026-11-30：仓库元数据（星数、语言、许可证、最近推送、归档状态）取自当日 GitHub API；架构结论以各仓库 README、官方文档与源码为准；性能与失败证据引用独立第三方基准（llm-gateway-bench，2026-11-30 单次运行）与公开 issue。外部结论均给出来源链接，不与本地代码事实混用；星数与开销数字只反映调研当日快照。

选型硬约束直接来自前文设计，而不是通用网关采购标准：

| 编号 | 硬约束 | 设计出处 |
|---|---|---|
| H1 | 三入站（Anthropic / Chat / Responses）× 四出站（+Gemini）协议矩阵 | §1.1 |
| H2 | Canonical IR 为唯一交汇点，同协议也走 IR，禁止两两直转 | §2.1、§3.3 |
| H3 | 流式工具配对、推理签名来源族、Responses typed item 保真 | §8、§9 |
| H4 | 显式有损诊断（稳定 Code/Path/Action）与 Strict/Compatibility 策略 | §6.4、§6.5 |
| H5 | Go 进程内嵌入，生产数据面不新增网络跳 | §2.3 |
| H6 | 转换内核不拥有调度、凭据、重试与 committed 决策 | §3、§10、A.6 |
| H7 | 许可证允许商业闭源集成，维护实体活跃 | §12.4 |

<span class="badge badge-risk">行业风险背景</span> 2026 年独立网关赛道整合明显加速：TensorZero 于 2026-06-12 归档（创始团队承认开源与商业产品均未找到 PMF）；Portkey 被 Palo Alto Networks 收购（2026-05-29 交割）；one-api 约十个月无提交；Envoy AI Gateway 更名 Agent Router 并转入 Agentic AI Foundation。选型必须把维护实体存续与许可证当作一等约束，而不是只看功能表。

## 15.2 候选平台总览

| 平台（星数） | 仓库 | 语言 | 许可证 | 形态 | 维护状态（2026-11-30） |
|---|---|---|---|---|---|
| LiteLLM · 64.2k | [BerriAI/litellm](https://github.com/BerriAI/litellm) | Python | MIT（enterprise 目录另证） | SDK + Proxy | 当日有推送 |
| new-api · 52.8k | [QuantumNous/new-api](https://github.com/QuantumNous/new-api) | Go | AGPL-3.0 | 单体网关 + 计费面板 | 活跃（11-27） |
| Bifrost · 10.1k | [maximhq/bifrost](https://github.com/maximhq/bifrost) | Go | Apache-2.0 | 网关 + Go SDK | 当日有推送 |
| claude-code-router · 38.4k | [musistudio/claude-code-router](https://github.com/musistudio/claude-code-router) | TypeScript | MIT | 本地控制面 + 桌面端 | 活跃（11-21） |
| Portkey Gateway · 13.5k | [Portkey-AI/gateway](https://github.com/Portkey-AI/gateway) | TypeScript | MIT | 边缘网关 | 活跃（11-20）；公司已被收购 |
| Agent Router · 2.5k | [theagentrouter/agent-router](https://github.com/theagentrouter/agent-router) | Go | Apache-2.0 | Envoy extproc / K8s | 当日有推送；v1.0（2026-06-23） |
| uni-api · 1.3k | [yym68686/uni-api](https://github.com/yym68686/uni-api) | Rust | Apache-2.0 | 单配置轻量网关 | 当日有推送 |

另有一批项目只作参照、不进对比矩阵：one-api（MIT，37.5k，停滞）、TensorZero（Rust，Apache-2.0，已归档）、aisuite / any-llm（Python SDK 库）、OmniRoute（TS，MIT，91.3k，编码代理省 token 路由）、Lazu（AGPL，new-api 血统，0 星厂商自荐）。理由见 §15.3.7。IR 系 SDK 库（pydantic-ai、AI SDK、LangChain v1、Spring AI、eino）单列 §15.3.8。

## 15.3 逐平台优势与劣势

### 15.3.1 LiteLLM：协议面最全，OpenAI Chat 为中间表示

<span class="badge badge-fact">调研事实</span> LiteLLM 同时提供 `/chat/completions`、`/responses`、`/v1/messages` 与 `/generateContent` 入站端点。其 Anthropic 适配器的官方架构文档写明：非 Anthropic 上游走 `LiteLLMAnthropicMessagesAdapter`，执行 `translate_anthropic_to_openai → litellm.completion → translate_openai_response_to_anthropic`（[architecture.md](https://github.com/BerriAI/litellm/blob/main/litellm/llms/anthropic/messages/architecture.md)）。即内部规范形是 OpenAI Chat 格式，Anthropic 与 Responses 都是适配层。服务端会话状态有显式拒绝路径：不支持 thread 的上游在发起任何上游调用之前返回 400 `thread_unsupported_request`（[官方文档](https://docs.litellm.ai/docs/anthropic_unified)）。

优势：协议面最广且已产品化（含 Gemini 入站、Realtime、message threads，超出本设计首阶段）；Python SDK 可进程内嵌入；对服务端状态“调用前显式拒绝”的立场与本设计 §9.6 一致；社区最大、修复最快；MIT 核心许可证商业友好。

劣势：OpenAI Chat 枢纽意味着 Responses typed item、Anthropic thinking/签名在进入 `litellm.completion` 前被压平，正是 §2.1 与 §9 论证的有损面；`drop_params` 类静默降级缺少可聚合的结构化诊断（H4 不满足）；Python 无法嵌入 Go Agent（H5 不满足）；Proxy 的虚拟 key/管理面依赖 Postgres，Router 内置负载均衡与 fallback（H6 不满足）；独立实测单请求开销 6.62ms，为同轮 Bifrost 的约 12 倍；Claude Code 相关翻译问题数量大（[#13373](https://github.com/BerriAI/litellm/issues/13373)，"claude code" 出现在 465 个 issue 中）；官方已在推进 Rust 迁移，架构处于变动期。

### 15.3.2 new-api：四种原生入站齐全，但 AGPL 单体

<span class="badge badge-fact">调研事实</span> README 端点表列出 `/v1/chat/completions`、`/v1/responses`、`/v1/messages`、Gemini `generateContent/streamGenerateContent`，以及 Realtime / Responses WebSocket。源码中 `GeneralOpenAIRequest` 出现在 106 个 Go 文件，各渠道 adaptor 实现 `ConvertClaudeRequest` 等转换入口（如 `relay/channel/*/adaptor.go`、`service/request_converter.go`）：内部枢纽是 OpenAI DTO，按渠道做请求/响应转换。

优势：入站面完整覆盖并超出本设计矩阵（含 Gemini 入站与 WebSocket）；Go 实现；one-api 血统中最活跃的分支；中文生态、密钥分发、计费与管理面板成熟，是“网关产品”意义上的完整方案。

劣势：AGPL-3.0 网络著佐权对商业闭源集成构成实质法律约束（H7 不满足，除非整体开源或另购商业授权）；转换与数据库、计费、管理面耦合在单体中，无法作为纯库 import（H5/H6 不满足）；OpenAI DTO 枢纽与 LiteLLM 同构，有损面相同；Claude Code 流式/工具翻译有公开失败 issue（[#1854](https://github.com/QuantumNous/new-api/issues/1854)）；无结构化有损诊断契约。

### 15.3.3 Bifrost：Go 嵌入最接近，但保真策略是启发式

<span class="badge badge-fact">调研事实</span> Bifrost 提供 Go SDK 进程内嵌入与 OpenAI/Anthropic/Google GenAI 三种 drop-in 入站。其 `BifrostRequest` 是按 API 类型划分的请求联合体（`ChatRequest`、`ResponsesRequest`、`EmbeddingRequest` 等，`core/schemas/bifrost.go`），而不是单一 Canonical IR；Responses 转换按 provider 分文件实现（`core/providers/{openai,gemini,cohere,bedrock}/responses.go`）。关键差异在 `core/encryptedreasoning.go`：它把 OpenAI 的 `encrypted_content` 主动映射进 Anthropic `redacted_thinking.data`、Gemini `thoughtSignature` 与 Bedrock 签名槽，等上游以特定错误字符串（`invalid_encrypted_content` 等标记词表）拒绝后再剥离重试（fail-soft strip）；请求结构内置 `Fallbacks` 字段，failover 由网关自己执行。

优势：唯一同时具备 Go 进程内嵌入、Anthropic 原生入站与 Responses 跨厂商转换的候选（H5 最接近）；Apache-2.0 商业友好；独立实测开销 0.57ms（2026-11-30 同轮最低档之一）；Claude Code→OpenAI 翻译独立测试 3/3 通过；维护活跃。

劣势：跨族签名“先尝试回写、被拒后剥离”与本设计 §9.2/§9.5“异族签名不得回填”直接冲突——它把上游 400 当作正常修复信号，依赖错误字符串词表（脆弱），并产生额外上游调用与潜在费用；无能力声明与结构化诊断，有损行为不可聚合（H4 不满足）；重试/failover 内置于网关，committed 与 SideEffectRisk 决策权无法交给 Agent/Relay（H6 不满足）；Go SDK 仍携带账号、路由与配置体系，不是纯转换内核；自适应负载均衡与集群为企业版功能，开源边界需要持续跟踪。

### 15.3.4 claude-code-router：协议面宽的本地控制面

<span class="badge badge-fact">调研事实</span> v3 形态为本地控制面 + 桌面端 + CLI；README 声明支持 OpenAI Chat/Responses、Anthropic Messages、Gemini GenerateContent/Interactions 等入站；`packages/core` 含 providers、gateway、routing、plugins 等模块，按请求类型路由，BYO-key 模式在独立盘点中零封号报告。

优势：协议面宽、MIT、社区大（38.4k）；transformer/插件化的转换组织方式有参考价值；对编码代理客户端的兼容打磨充分。

劣势：TypeScript/Node 与桌面形态，定位是个人本地路由而非服务端数据面；无法嵌入 Go 进程；转换与账号、profile、路由规则耦合；无有损诊断契约。结论：不作为候选，只作架构与客户端兼容性参照。

### 15.3.5 Portkey Gateway：快，但工具保真有公开失败证据

<span class="badge badge-fact">调研事实</span> 独立实测开销 1.27ms，但同轮 Claude Code→OpenAI 保真测试仅 1/3，且 `/v1/messages` 路径随版本变化、该测试中无稳定路径；仓库最高评论 issue [#980](https://github.com/Portkey-AI/gateway/issues/980) 即 `tool_use` id 丢失；公司被 Palo Alto Networks 收购后，开源网关成为其安全平台的控制面。

优势：TypeScript 网关中性能靠前；MIT；guardrails 与 provider 覆盖广。

劣势：工具身份保真有直接公开失败证据（H3 不合格）；Anthropic 入站路径不稳定；收购后的开源路线图不确定（H7 风险）。结论：不作为候选。

### 15.3.6 Agent Router（原 Envoy AI Gateway）：基础设施层方案

<span class="badge badge-fact">调研事实</span> 仓库由 `envoyproxy/ai-gateway` 迁至 `theagentrouter/agent-router`（旧 URL 重定向，代码、维护者、CRD 与 CLI 不变），转入 Agentic AI Foundation；v1.0 于 2026-06-23 发布，是首个 CNCF 背书的生产级稳定选项。对外只暴露 OpenAI 兼容统一 API；provider 覆盖 OpenAI、Azure、Gemini、Vertex、Bedrock、Mistral、Cohere 等；运行依赖 Envoy Gateway/K8s，另有单机 CLI（`aigw run`）。

优势：基金会治理与生产稳定性承诺；Go、Apache-2.0；凭据、配额、用量归属等平台治理能力成熟。

劣势：只有 OpenAI 入站，无 Anthropic/Responses 原生入站（H1 不满足）；Envoy extproc 部署形态是重网络跳（H5 不满足）；转换是 OpenAI 统一 API 到 provider 的 schema 映射，不是四协议语义内核。结论：适合企业 K8s 统一出口治理，不适合本项目进程内内核。

### 15.3.7 uni-api 与其他参照项目

- **uni-api**：已由 Python 重写为 Rust，Apache-2.0，单配置、无前端，统一转成 OpenAI 格式并做负载均衡。轻量可自托管，但社区小（1.3k），无 Anthropic/Responses 入站保真证据，枢纽架构与 LiteLLM 同构。
- **one-api**：MIT、37.5k 星，但约十个月无提交（最后提交 2025-02-21），只作血统与渠道适配参照，不作候选。
- **TensorZero**：Rust、Apache-2.0，2026-06-12 归档。其“统一推理 API”是自定义 schema 而非四协议转换；代码可 fork 但无维护，归档本身即 H7 反例。
- **aisuite / any-llm**：Python SDK 库（MIT / Apache-2.0），只统一出站调用，无入站协议服务端与跨协议 SSE 状态机；证明“适配器注册表”模式可行，但承载不了本设计的入站矩阵与流式不变式。
- **OmniRoute**：TS、MIT、91.3k 星，编码代理省 token 路由（231+ provider、token 压缩）；免费/OAuth 通道存在 ToS 与封号风险，定位不是企业数据面，不进入对比。
- **Lazu**：AGPL、new-api 血统，声明四种原生协议且“仅在无损时转换，否则 400 指明不支持特性”——理念上最接近本设计 Strict 模式，但 0 星、厂商自荐、无独立运行时验证。它说明严格无损路线有同行者，尚无成熟实现。

### 15.3.8 IR 系 SDK 库：参照系在框架侧，不在网关侧

<span class="badge badge-fact">调研事实</span> §15.3.1–15.3.7 的网关候选或以 OpenAI 格式为枢纽、或按 API 类型分立请求；真正协议中立的 IR 实现存在于 SDK / Agent 框架库中。以下元数据与许可证同样取自 2026-11-30 GitHub API，架构结论以官方 API 文档、发布说明与源码为准。

| 库 | 语言 / 许可证 | IR 形态 | 保真层证据 |
|---|---|---|---|
| pydantic-ai（21.5k） | Python / MIT | `ModelRequest/ModelResponse` + 类型化 parts（Text/Thinking/ToolCall/ToolReturn/File 等） | `ThinkingPart.signature` + `provider_name`（设置 signature/id 时必须标明来源 provider）；`provider_details` 专存“必须回传给 API 的厂商数据” |
| Vercel AI SDK（28.3k） | TypeScript / Apache-2.0 | `LanguageModelV2/V3` provider 规范：text/reasoning/tool-call/tool-result/file/source 等内容 part | 族专属数据走 `providerMetadata`（如 `anthropic.signature`）；`@ai-sdk/{anthropic,openai,google}` 为双向转换器，含流式 part 事件 |
| LangChain v1（150.2k） | Python/JS / MIT | 双层：`message.content` 保留 provider 原生块；`content_blocks` 为标准块（text/reasoning/tool_call/tool_result/citation/server_tool_call 等） | 双层结构与 §5.1 同构；langchain-anthropic/openai/google-genai/aws/ollama 各自实现归一；`@langchain/openai` 处理 Responses item 顺序与 encrypted_content 往返 |
| Spring AI 2.1（9.7k） | Java / Apache-2.0（2026-09 里程碑版） | ChatModel 统一消息 parts | `ReasoningPart`/`ToolCallPart` 携带 OpaquePayload（Anthropic thinking signature、Gemini thought signature）；Responses 每个 item 按序成为一个 part，加密推理原文回传 |
| cloudwego/eino（13.7k）+ eino-ext | Go / Apache-2.0 | `schema.Message` 类型化输入/输出 part（`MessageOutputReasoning`、`ToolCall.Extra`、`MessageStreamingMeta`） | provider 转换实现在 eino-ext 的 `components/model/{openai,claude,gemini,…}`；唯一 Go 选项 |

共同缺口决定了它们不进入 §15.4 硬约束矩阵，也不能替代自研内核：

1. **IR 只存在于“应用代码 ↔ provider”之间。** 没有入站 Codec，不能接收任意客户端的 Anthropic/Chat/Responses wire 请求，H1 的入站侧整体缺失。
2. **没有面向客户端的跨协议 SSE 再编码状态机。** 流式 part 供应用消费，不负责再编码成另一种客户端协议的帧形与终帧，H3 的出站侧缺失。
3. **重试归框架自身**，无 committed / SideEffectRisk 分离（H6 不满足）。
4. **保真层是非类型化逃生舱**（`provider_details` / `providerMetadata` / `Extra`），不是带来源族规则与跨族动作的 opaque 槽位；也无结构化有损诊断（H4 不满足）。pydantic-ai 早期甚至默认不回传 ThinkingPart（替用户省成本），即静默有损的先例。
5. **eino 是 Agent 编排框架**，import 即带入整套框架依赖，违反 §12.3 依赖规则；其转换层只服务出站调用。

<span class="badge badge-design">参照升级</span> 自研内核结论不变，但 IR 设计的参照系应从网关切换到上述库：part 分类学、签名来源约束与 opaque 语义向 pydantic-ai parts、LangChain `content_blocks`、Spring AI OpaquePayload 看齐；eino / eino-ext 作为 Go 侧 IR 字段命名与 provider 包组织的对照。网关候选继续承担差分 oracle 与负样本语料职责（§15.5），两类参照各司其职。跨族签名仍是共同痛点：AI SDK 生态存在 Gemini `thoughtSignature` 到 `providerMetadata.anthropic.signature` 的转换缺陷 issue，与本设计 §9.5 的边界判断互为佐证。

## 15.4 硬约束对比矩阵

✓ = 满足；△ = 部分满足或有公开缺陷证据；✗ = 不满足。开销为独立基准 2026-11-30 单次运行值，只可同轮比较。

| 约束 | LiteLLM | new-api | Bifrost | CCR | Portkey | Agent Router | uni-api | 本设计 |
|---|---|---|---|---|---|---|---|---|
| H1 三入站×四出站 | ✓（超出） | ✓（超出） | ✓（含 GenAI 入站） | ✓ | △（messages 路径不稳） | ✗（仅 OpenAI 入站） | ✗（仅 OpenAI 入站） | ✓（目标契约） |
| H2 Canonical IR | ✗（Chat 枢纽） | ✗（OpenAI DTO 枢纽） | ✗（按类型联合体） | ✗ | ✗ | ✗ | ✗ | ✓ |
| H3 流式/工具/签名保真 | △（#13373 等） | △（#1854） | △（跨族签名启发式） | △ | ✗（#980） | △ | 未验证 | ✓（不变式+矩阵） |
| H4 显式有损诊断 | △（drop_params 静默） | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✓ |
| H5 Go 进程内嵌入 | ✗（Python） | ✗（单体） | ✓（Go SDK） | ✗（TS） | ✗（TS） | ✗（Envoy） | ✗（Rust 服务） | ✓ |
| H6 转换/调度/凭据分离 | ✗ | ✗ | ✗（内置 failover） | ✗ | ✗ | △ | ✗ | ✓ |
| H7 许可证与维护 | ✓ | ✗（AGPL） | ✓ | ✓ | △（收购） | ✓ | ✓ | ✓（自有） |
| 独立实测开销 | 6.62ms | 未测 | 0.57ms | 未测 | 1.27ms | 未测 | 未测 | 进程内，无网络跳 |

矩阵显示：协议矩阵（H1）已被多家产品化，不是稀缺能力；稀缺的是 H2/H4/H5/H6 的组合——没有任何现成平台同时满足，而这三项恰是本设计的立身点。

## 15.5 选型结论与复用策略

<span class="badge badge-design">选型结论</span> **维持 §2.3 决策：自研 Go 纯协议转换内核，进程内嵌入 Agent/Relay。** 调研未发现可整体替代的现成平台，两个最接近的候选各有结构性冲突：

1. LiteLLM、new-api、uni-api、CCR 全部采用“OpenAI 格式为中间表示”。这正是 §2.1 论证反对的架构：Responses typed item、Anthropic 签名与托管工具在 Chat 层被压平。独立盘点亦显示，2025–26 年各大网关最大的 bug 类别正是工具调用/thinking 块/流式翻译损坏——失败证据集中在这类枢纽架构上。
2. Bifrost 是唯一 Go 可嵌入且协议面齐全的候选，但其跨族加密推理“先回写、400 后剥离”策略与内置 failover，分别冲突本设计的签名来源族边界（§9）和 committed/SideEffectRisk 归属（A.6）。采用它意味着重写这两层；重写成本不低于迁移现 Agent 已通过测试的 Codec 主干，还要额外接受无结构化诊断与联合体 schema。

不采用平台不等于不吸收证据。复用与参照策略如下：

| 来源 | 吸收内容 | 进入本设计的途径 |
|---|---|---|
| LiteLLM / Bifrost | 同输入差分对照（规范化语义与帧形） | Phase 3 灰度期作为测试 oracle，钉住版本；不进生产依赖 |
| LiteLLM thread 拒绝路径 | 服务端状态在调用上游前显式 400 | §9.6 Responses 会话链拒绝策略的业界佐证 |
| Bifrost `encryptedreasoning.go` | 各上游拒绝异族签名的错误词表（`invalid_encrypted_content` 等） | §10.1 错误分类与 §13.7 真实上游验收的负样本语料 |
| 公开失败 issue（#13373、#1854、#980） | 工具 id 丢失、流式翻译损坏的真实形态 | §13.4 属性测试与流式矩阵的负例清单 |
| new-api 端点表与渠道注册 | Gemini 入站、Realtime/WebSocket 的能力清单 | 未来扩展核对表；不引入其代码（AGPL） |
| pydantic-ai / LangChain v1 / Spring AI | part 分类学、签名来源约束、OpaquePayload 语义 | §5 IR 字段与 opaque 槽位设计对照；不进生产依赖 |
| eino / eino-ext | Go 侧 `schema.Message` 字段命名与 provider 包组织 | §12.1 IR 包命名对照；不 import 框架本体 |

替代路径仅在自研成本不可接受时触发，且都必须显式接受代价：

| 替代 | 触发条件 | 必须接受的代价 |
|---|---|---|
| Bifrost Go SDK 嵌入 | 愿意放弃 Canonical IR 与独立 committed 归属 | 重写签名边界与重试归属；有损不可聚合；企业版功能边界 |
| LiteLLM sidecar | 出现非 Go 调用方（与 §14.6 Phase 5 一致） | 多一跳网络 + Postgres + Python 运维；Chat 枢纽有损面 |
| new-api 二开 | 接受 AGPL 开源或取得商业授权 | 单体拆分成本高于自研内核 |

<span class="badge badge-fact">可行性结论</span> 业界证据支持本设计可行：三入站×四出站矩阵已被 LiteLLM、new-api、CCR、Bifrost 分别产品化，证明协议语义转换在工程上成立；同时各平台的失败证据集中于工具配对、签名跨族、流式终止与静默有损，恰是本文 §5–§10 建立不变式的位置。自研内核的差异化不是“能转换”，而是**有损可审计、边界可测试、归属可分离**。

## 15.6 调研证据索引

- 仓库元数据：GitHub API `repos/{owner}/{repo}`，2026-11-30 读取（星数、语言、许可证、pushed_at、archived）。
- [LiteLLM /v1/messages 文档](https://docs.litellm.ai/docs/anthropic_unified)；[Anthropic 适配器架构](https://github.com/BerriAI/litellm/blob/main/litellm/llms/anthropic/messages/architecture.md)；[LICENSE（MIT + enterprise 例外）](https://github.com/BerriAI/litellm/blob/main/LICENSE)。
- [new-api README 端点表](https://github.com/QuantumNous/new-api)；源码检索 `GeneralOpenAIRequest`（106 文件）与 `ConvertClaudeRequest`（47 文件）。
- [Bifrost README（Go SDK / drop-in）](https://github.com/maximhq/bifrost)；源码 `core/schemas/bifrost.go`、`core/encryptedreasoning.go`、`core/providers/*/responses.go`。
- [claude-code-router README](https://github.com/musistudio/claude-code-router)；[Portkey #980](https://github.com/Portkey-AI/gateway/issues/980)；[LiteLLM #13373](https://github.com/BerriAI/litellm/issues/13373)；[new-api #1854](https://github.com/QuantumNous/new-api/issues/1854)。
- [Agent Router（原 Envoy AI Gateway）](https://github.com/theagentrouter/agent-router)。
- 独立盘点与实测：[awesome-ai-gateway](https://github.com/cuihuan/awesome-ai-gateway)（行业事件、issue 统计、保真测试）；[llm-gateway-bench overhead.json](https://github.com/cuihuan/llm-gateway-bench/blob/main/data/overhead.json)（2026-11-30 单次运行）。
- [TensorZero 归档](https://github.com/tensorzero/tensorzero)（2026-06-12）；[uni-api](https://github.com/yym68686/uni-api)；[one-api](https://github.com/songquanpeng/one-api)；[aisuite](https://github.com/andrewyng/aisuite)；[any-llm](https://github.com/mozilla-ai/any-llm)；[OmniRoute](https://github.com/cheaper-inference/OmniRoute)；[Lazu](https://github.com/lazu-ai/lazu)。
- IR 系 SDK 库：[pydantic_ai.messages API](https://ai.pydantic.dev/api/messages/)；[LangChain v1 发布说明](https://langchain-doc.cn/v1/python/releases/langchain-v1)；[Spring AI 2.1.0-M1 发布说明](https://spring.io/blog/2026/09/25/spring-ai-2-1-0-M1-available-now/)；[AI SDK Anthropic provider](https://ai-sdk.dev/providers/ai-sdk-providers/anthropic)；[cloudwego/eino](https://github.com/cloudwego/eino) 与 [eino-ext](https://github.com/cloudwego/eino-ext)；[thoughtSignature 转换缺陷 issue](https://github.com/NoeFabris/opencode-antigravity-auth/issues/248)。

# 附录 A. 代码证据与迁移映射

本附录把正文的设计决策落回可复查的代码证据。路径和行号对应“参考代码与验证基线”中的工作区；符号名是主锚点，行号用于快速定位。旧 ModelSurge 的工作区新增字段只作为保真设计参考，不视为 HEAD `109ff61` 已发布能力。当前 Relay 只用于接入前置分析，不作为 Transformer 转换实现的来源。

## A.1 协议方向与名称不能混用

<span class="badge badge-fact">代码事实</span> 两套参考实现不是同一能力矩阵的简单新旧版本。旧 Gemini 与现 Agent Gemini 的注册方向恰好不同，目标“三入站 × 四出站”主要来自现 Agent，而字段保真与旧客户端 Gemini 行为只能作为补充证据。

| 协议/别名 | 旧 ModelSurge 注册方向 | 现 Agent 注册方向 | 新仓首阶段方向 |
|---|---|---|---|
| Anthropic | 入站 + 出站 | 入站 + 出站 | 入站 + 出站 |
| OpenAI Chat | 入站 + 出站，名称为 `openai-chat` | 入站 + 出站，名称为 `chat_completions` | 入站 + 出站，采用 `chat_completions` |
| OpenAI Responses | 入站 + 出站，名称为 `openai-responses` | 入站 + 出站，名称为 `responses` | 入站 + 出站，采用 `responses` |
| Codex | Responses 同族的出站变体 | 无独立协议注册 | 不作为独立协议；如未来需要，按 Responses 同族变体另评 |
| Gemini | **仅入站** | **仅出站** | 仅出站 |

方向注册的直接证据如下：

| 实现 | 文件与符号 | 结论 |
|---|---|---|
| 旧公共注册表 | `【旧】agent/proto/codec.go:796-876`，`Register`、`RegisterInbound`、`GetInbound/GetOutbound` | 入站与出站是两个 registry，包存在不代表双向可用 |
| 旧 Gemini | `【旧】agent/proto/gemini/codec.go:12-17` | 只调用 `RegisterInbound`，没有旧 Gemini 上游 EncodeRequest/StreamDecoder |
| 旧普通候选白名单 | `【旧】agent/relay/forward.go:196-203`，`allowedOutboundProtocol` | 只允许 Anthropic、Chat、Responses、Codex；Gemini lease 会被拒绝 |
| 新 Anthropic | `【新】backend/codec/anthropic/codec.go:269-272` | 注册 Inbound 与 Outbound |
| 新 Chat | `【新】backend/codec/chatcompletions/codec.go:253-256` | 注册 Inbound 与 Outbound |
| 新 Responses | `【新】backend/codec/responses/codec.go:249-252` | 注册 Inbound 与 Outbound |
| 新 Gemini | `【新】backend/codec/gemini/codec.go:214-216` | 只注册 Outbound；其 `decode_stream.go` 是上游响应解码，不是 Gemini 客户端入站能力 |

旧 Replay 服务还可能出现 `kiro` 等名称，但旧 Agent 出口白名单会再次拒绝。由此可见，“调度层能返回协议名”“存在同名目录”“ codec 能解一种方向”是三件不同的事，目标能力表必须以方向注册和可执行路径共同验收。

协议字符串也属于集成契约，不能只改显示名：

| 名称空间 | Chat | Responses | 处理规则 |
|---|---|---|---|
| 旧 ModelSurge | `openai-chat` | `openai-responses` | 迁移实现时映射到新仓规范名 |
| 现 Agent Transformer 内核 | `chat_completions` | `responses` | 新仓首阶段沿用 |
| 当前 Relay 持久化域 | `openai_chat` | `openai_responses` | 跨进程或跨 module 时由窄适配器显式映射 |

当前 Agent 的 `【新】backend/codec/codec.go:1-20` 注释认为协议名与配置中心一致，但当前 Relay `【Relay】backend/domain/domain.go:16-50` 的字面枚举已经不同。不能用该注释证明当前两仓直接兼容，也不能在 Transformer 内放置含糊的全局字符串替换；适配器应对未知值报错并保留审计信息。

## A.2 IR、Clone、聚合与诊断的来源选择

| 主题 | 旧 ModelSurge 证据 | 现 Agent 证据 | 新仓取舍 |
|---|---|---|---|
| 请求/消息/块 | `【旧】agent/ir/types.go:8-92、347-449、728-923`；工具、媒体、推理、opaque 与协议专属槽位丰富 | `【新】backend/ir/types.go:152-168、310-421、694` 起 | 以现 Agent 为结构主干，逐项吸收旧版保真字段；不能整文件覆盖造成第二套缺省语义 |
| 工具双重身份 | `ToolUse.ID` 与 `ItemID` 分开，`【旧】agent/ir/types.go:347-380` | `ToolUse.ItemID` 与调用 ID 分开，`【新】backend/ir/types.go:310-360` | 保留 `call_id` 与 item id 双槽；Caller、Namespace、Async 等旧工作区新增字段须另立迁移用例 |
| 推理来源 | `Thinking.SignatureFrom`、`SignatureGenuineFor`，`【旧】agent/ir/types.go:410-470` | `【新】backend/ir/types.go:415-421` 与 `【新】backend/ir/events.go:43-48` | 签名值和来源族必须一起迁移；synthetic 永远不等于本族真签名 |
| Opaque | `【旧】agent/ir/types.go:125-148`，含 `WireType/Body/From/Item` | `【新】backend/ir/types.go:152-168` | 保留同族原文回写与 Responses item/part 位置差异；跨族不得把原文拼进正文 |
| 引用与媒体 | `【旧】agent/ir/types.go:166-345`，引用 rune 区间、Raw、Data/URL/FileID | `【新】backend/ir/types.go` 中的媒体与引用模型 | 不猜换文件 ID、URL 与 base64；不支持的载体必须诊断或拒绝 |
| Request.Clone | `【旧】agent/ir/types.go:939-958`，JSON 往返；失败返回原指针 | `【新】backend/ir/types.go:940-1040`，显式深拷贝；辅助函数在同文件 `1066-1127` | **采用现 Agent 显式 Clone**。旧失败回退会破坏 Attempt 隔离，不得继承 |
| 流事件 | `【旧】agent/ir/events.go:5-69`，12 类事件 | `【新】backend/ir/events.go:9-48` | 统一事件语义、块 index、签名来源与错误终态 |
| 完整响应投影 | 旧 `relay.EventsFromResponse`，`【旧】agent/relay/forward.go:987-1056` | 新 `ir.ResponseEvents`，`【新】backend/ir/replay.go:12-47` | 放到纯 IR/Bridge，避免依赖 Relay HTTP；签名来源随事件保留 |
| 聚合 | `【旧】agent/ir/response.go:72-264`，原始工具参数累积、Finish 冲刷 | `【新】backend/ir/aggregate.go:97-443`，另含 `UnsafeToClose/HasOpenBlocks` | 采用新版“能否安全关块”判断；保留旧版坏参数不消失与异常 EOF 测试 |
| 请求损耗 | `relay.Diagnose` 与 Notes，`【旧】agent/relay/diagnose.go:82-477` | Codec `LossyEncoder` 等，`【新】backend/codec/codec.go:435-509` | 纯内核返回结构化 Diagnostic；HTTP header、SSE 注释和日志由外层呈现 |

旧 `Request.Clone()` 的 JSON 往返还带来一个特殊约束：IR 可达图中的 nil `json.RawMessage` 若没有正确 `omitempty`，可能被物化成字面量 `null`。旧 `【旧】agent/ir/rawmessage_test.go:47-280` 用反射和显式 null 用例守住该边界。新仓若采用显式 Clone，就不能把“所有 RawMessage 都有 omitempty”误当成深复制正确性的充分条件；应新增可达字段的修改隔离/不可变测试，同时保留 absent、显式 null、非空原文三态的 Codec 测试。

旧 `Aggregator.Finish()` 会保留截断正文和工具参数，但“保留残片”不等于“可伪装成功”。现 Agent `UnsafeToClose` 已把纯文本截断与工具参数未闭合、推理签名缺失区分开。新仓必须保留这个区分：诊断可以保留证据，客户端终帧不能宣称残缺调用已正常完成。

## A.3 请求规整与参数覆盖是两层，不可互换

两套实现的请求处理顺序存在实质差异：

| 层 | 旧 ModelSurge | 现 Agent | 目标设计 |
|---|---|---|---|
| IR 私有副本 | `【旧】agent/relay/forward.go:455-501`，Clone、native model、`Stream=true` | `【新】backend/pipeline/pipeline.go:415-475`，每次 Attempt 从调用请求 Clone | 保留；原始 IR 永不原地 Shape |
| 语义/结构规整 | `【旧】agent/normalize/normalize.go:20-88` 的 `normalize.Strict`，在多个出站 Codec 内执行 | `【新】backend/codec/shape.go:19-45` 的 `ShapeRequest`，按 Capabilities 原地规整副本 | 以新 Shape 为主，补齐旧 normalize 的工具配平、孤儿结果和空内容用例 |
| 账号参数覆盖 | `ir.Overrides.Apply`，`【旧】agent/ir/types.go:960-1005`，作用于 IR | `paramover.Apply`，`【新】backend/paramover/paramover.go:21-60`，作用于目标编码后的 wire body | 采用新版 wire 参数层；旧 IR Overrides 不作为第二套并行覆盖机制 |
| 保留字段 | 各 Codec 与 Overrides 分散约束 | `【新】backend/paramover/paramover.go:63-101` 集中保护 `model/stream/stream_options/alt` | 保留并测试；配置不能改派模型、关闭上游流式或破坏 usage/SSE 开关 |

现 Agent 的 Shape 阶段顺序为 `ensureNonEmptyMessages → moveToolResultMedia → shapeTools → shapeParams → shapeSystem → budgetCache → shapeToolIDs`。其中工具结果媒体迁移在 `【新】backend/codec/shape.go:74-116`，Schema 方言在同文件 `244-290`，tool_choice 前置条件在同文件 `312-335`。对应矩阵测试位于 `【新】backend/codec/shapematrix_test.go:83-500`，覆盖 Schema、tool_choice、system、cache、thinking/采样互斥和 stop 上限。

旧 `normalize` 不能因采用新 Shape 就直接忽略。它表达了合并相邻同角色消息、首 user、user/assistant 交替、空内容占位、孤儿 tool result 降级、tool use/result 配平、无 tools 时清理工具痕迹和 Schema 清洗等历史兼容语义。迁移时应逐条判断：属于目标协议静态约束的进入 Shape；属于有损兼容策略的进入显式 Diagnostic；属于特定旧厂商行为的留在适配层，不能把全套 Strict 隐式套到所有协议。

`paramover.Apply` 的 wire 语义也应原样保留测试：defaults 仅补缺、overrides 强制覆盖；object 递归、数组与标量整体替换；保留键被摘除并产生说明。`decodeObject` 在 `【新】backend/paramover/paramover.go:159-182` 使用 `UseNumber` 并拒绝尾随 JSON 文档，避免大整数 seed 经 float64 改写；重新编码关闭 HTML 转义并移除 Encoder 尾换行，保证请求体字节预算与捕获口径稳定。

## A.4 流式状态机的真实迁移单元

流式正确性主要不在 Codec 接口，而在每个协议有状态的 Decoder/Encoder。以下文件应作为迁移与审查单元，而不是只复制 DTO：

| 协议 | 旧 ModelSurge | 现 Agent | 必须保住的状态与顺序 |
|---|---|---|---|
| Anthropic | `【旧】agent/proto/anthropic/stream_decoder.go:65-244`、`【旧】agent/proto/anthropic/stream_encoder.go:13-317` | `【新】backend/codec/anthropic/decode_stream.go:14-252`、`【新】backend/codec/anthropic/encode_stream.go:15-706` | block index、开块、工具参数、签名、message 终帧与错误后不再正常收尾 |
| Chat Completions | `【旧】agent/proto/openaichat/stream_decoder.go:12-358`、`【旧】agent/proto/openaichat/stream_encoder.go:48-350` | `【新】backend/codec/chatcompletions/decode_stream.go:20-557`、`【新】backend/codec/chatcompletions/encode_stream.go:19-700` | tool index 轨道、新 ID 拆调用、PendingArguments、稠密客户端 index、usage 与 finish |
| Responses | `【旧】agent/proto/openairesponses/stream_decoder.go`、`【旧】agent/proto/openairesponses/stream_encoder.go`；item/part、pending 与 done 回补 | `【新】backend/codec/responses/decode_stream.go:16-850`、`【新】backend/codec/responses/encode_stream.go:18-880` | `(output_index, content_index)` 到 IR index、itemID/callID、参数前缀回补、`*.done → content_part.done → output_item.done` |
| Gemini | 入站客户端 `【旧】agent/proto/gemini/stream_encoder.go`；functionCall 参数到关块一次发出 | 出站上游 `【新】backend/codec/gemini/decode_stream.go:22-640` | 累计文本去重、候选、functionCall、thoughtSignature、引用与终态；两版方向不可混淆 |

公共流接口的证据为：旧 `【旧】agent/proto/codec.go:299-330`，新 `【新】backend/codec/codec.go:22-56`。一次 Feed 可以产生零到多个 IR Event，Finish 必须处理残余状态；编码器 Finish 关闭已开块并补终帧。新仓应为每个状态机建立独立实例，禁止跨 Attempt、跨客户端或跨 goroutine 复用。

Responses 尤其不能简化成“Chat 换一套事件名”。旧 `【旧】agent/proto/openairesponses/missingadded_test.go` 与 `【旧】agent/proto/openairesponses/donebackfill_test.go` 已覆盖缺 added、done 提供身份、参数先到、全量参数只补后缀、分叉 full arguments 不覆盖、refusal 独立寻址、reasoning 正文与签名时序、关块后不再回补等异常序列。现 Agent `【新】backend/codec/responses/encode_stream.go:247-273` 又分别保存 itemID、callID、工具类型与签名。迁移测试必须同时覆盖正常流和畸形流，不能用一条理想 SSE 录屏替代。

Chat 的工具 index 也不是永久身份。旧 `【旧】agent/proto/openaichat/toolindex_test.go:13-109` 验证同一 index 出现新 ID 要拆成新调用，同 ID 的后续片段不能拆。Responses 的 output item、Anthropic block index、Chat tool_calls index 与 Gemini part 属不同序号空间，任何“统一使用上游整数 index”的捷径都会造成错配。

## A.5 SSE、完整 JSON 兜底与终止语义

旧 `【旧】agent/relay/sse.go:31-69` 的 EventReader 是通用 SSE 工具：空行分发、多行 data 用换行拼接、保存 event 名、跳过注释、EOF 分发最后一条有 data 的事件。它虽物理位于 relay 包，但依赖仅是流解析，可抽到新仓内部工具；HTTP body、超时、背压和取消仍由调用方负责。

两套实现都证明 `OutboundCodec.DecodeResponse` 不是死代码：上游忽略 `stream=true` 并返回完整 JSON 时，必须先解成 IR Response，再按客户端需要直接编码或投影成 IR Event。旧路径见 `【旧】agent/relay/forward.go:510-546、909-1056`；新路径见 `【新】backend/pipeline/upstream.go:214-227、368-420、460-469`，其中 `adoptWholeResponse` 使用 `ir.ResponseEvents(decoded)`，后续 read 回放事件且不重复调用 decoder.Finish。

终止处理需区分四种情况：

| 情况 | 转换层动作 | 客户端结果 |
|---|---|---|
| 正常 message stop / `[DONE]` / response.completed | Decoder 排干，Encoder Finish 幂等关块 | 正常终帧与 usage，终帧至多一次 |
| 网络 EOF 或上游缺终止事件 | Decoder Finish 冲刷可确定残余；聚合器判断是否安全关块 | 纯文本可明确降级；残缺工具/签名不得伪装成功 |
| 显式上游错误 | 归一为 IR Error，停止正常 Finish 序列 | 未 committed 可回编排层；committed 后写客户端流内错误 |
| 客户端取消或写失败 | 停止消费并传播取消 | 不追加另一目标，不为“补齐美观”继续发正文 |

旧流式转发在首条成功解码事件后写客户端响应头，见 `【旧】agent/relay/forward.go:629-646`；首帧只是到达、但没有解出 IR 事件时仍未提交。后续单帧畸形在旧路径可跳过并记注记，真正的 IR Error 或客户端编码错误则具有终止语义，见同文件 `651-707、729-738`。新 Bridge 的对应控制点在 `【新】backend/pipeline/bridge.go:75-147、189-278、331-380`，并且心跳在 committed 前不得写出。

## A.6 committed、非流式重试与副作用闸门的历史差异

<span class="badge badge-risk">行为差异</span> 两套实现不能在文档或测试里被写成完全相同的 committed 语义。

| 行为 | 旧 ModelSurge | 现 Agent | 新仓/集成方目标口径 |
|---|---|---|---|
| 流式客户端 | 首个成功解码事件后创建客户端编码器并写响应头，之后不换目标 | 首个非 EvError 事件即 committed，之后不换目标 | 沿用现 Agent；HTTP 首字节或响应头本身不等于已提交内容事件 |
| 非流式客户端 | 聚合期间不写客户端；聚合失败且规范错误可重试时仍可换目标，`【旧】agent/relay/forward.go:758-854` | 虽然尚未写 body，首事件仍 committed，因此不再换目标 | 默认沿用现 Agent，避免另建隐蔽重试分支；如未来放宽必须另做副作用与重复输出评审 |
| 已发请求后的副作用 | 主要由 wrote/错误分类控制 | `SideEffectRisk` 在 Retryable 之前独立判断，`【新】backend/pipeline/pipeline.go:356-384`；`【新】backend/pipeline/upstream.go:70-80` 用 `WroteRequest` 提供证据 | 保留独立闸门；未 committed 不自动等于可安全重试 |
| committed 后错误 | 报告并结束当前流 | 流内错误、尽力关块；不能第二目标拼流 | 作为跨所有适配器的硬不变式 |

因此新 Transformer 只提供错误分类、事件进度和“是否安全关块”等事实，**不自行决定重试**。Agent 或 Relay 的编排层必须同时检查 committed、SideEffectRisk、错误 Retryable、预算与 tried IDs。把重试策略塞进 Codec 会让纯协议测试依赖账号、费用和传输状态，也会绕开重复工具副作用风险。

## A.7 错误、usage、stop 与保真测试的证据锚点

| 主题 | 关键实现 | 必须迁移的测试意图 |
|---|---|---|
| 工具坏参数 | 旧 `【旧】agent/ir/toolinput.go:8-52`；非法 JSON 通过 `_modelsurge_raw_args` 保留并注记 | 不得把截断参数清空成 `{}` 后执行；对象槽与字符串槽分别断言，诊断不泄漏完整参数 |
| HTTP/流错误 | 旧 `【旧】agent/ir/errors.go:3-136`、`【旧】agent/ir/upstreamerror.go:46-139`；新各 Codec `DecodeError` 与 Bridge | 状态分类、RetryAfter、流内错误形状、错误后无正常终帧；上游私有 type 不无条件覆盖规范分类 |
| StopReason | 旧 `【旧】agent/ir/events.go:77-126` 与各协议映射；新 IR/Codec 对应映射 | end/max/tool/refusal/incomplete 矩阵；历史特殊映射如需修改必须作为行为变更，而非静默“修正” |
| Usage | 旧 `【旧】agent/ir/usage.go:5-106`，`TotalInput`、Reasoning 子集、`MergeNonZero`；新聚合与协议 usage | cache 不重复计数、零值不擦除、audio/reasoning/prediction 细分口径、精确与估算分账 |
| 签名 | 旧 `【旧】agent/proto/sigmatrix_test.go:41-185`；新签名来源字段和协议测试 | 同族真签名保留，外族与 synthetic 不进入原生签名槽，流聚合后来源不丢 |
| Opaque | 旧 `【旧】agent/proto/codec.go:554-595`、`【旧】agent/proto/opaqueloss_test.go:52-227` | 同族回写、外族跳过并诊断、Responses item 不产生幽灵 part、Notes 不含原文 Body |
| 媒体/工具结果 | 旧 Anthropic/Responses/Gemini 编解码；新 `【新】backend/codec/shape.go:74-116` | 不生成空 inlineData/base64；ToolResult 媒体迁移的位置合法；不支持附件有明确占位或拒绝 |

旧 ModelSurge 当前工作区新增的 Responses item status、错误 sequence 续号、Message Phase、ResponsesCaller/Namespace/Async、reasoning content 流式编码，以及 Gemini FunctionResponse.parts、parametersJsonSchema 回退等，适合列入后续字段级迁移清单，但必须保留“工作区新增”标记。对应 `【旧】agent/proto/openairesponses/r109_test.go` 的已修改断言与未跟踪 `【旧】agent/proto/openairesponses/r111_test.go`、`【旧】agent/proto/gemini/r111_test.go` 不能被写成 HEAD 已验证事实。

## A.8 可复用、需改造与明确不迁移清单

| 分类 | 代码/机制 | 迁移方式与验收 |
|---|---|---|
| 可直接作为主干 | 现 Agent `ir`、四协议 Codec、Capabilities、Shape、Schema 方言、`paramover`、Aggregate/ResponseEvents | 复制后先跑原测试意图，再改 module 与公共命名；方向矩阵保持三入站四出站 |
| 可抽取为纯工具 | 旧 SSE EventReader、完整 Response→Event、现 Agent 流桥中的纯事件部分 | 去掉 ResponseWriter、HTTP client、日志与传输超时；由调用方传取消和背压 |
| 需字段级合并 | 旧 Opaque/Citation/Media/Hosted tools、Responses 保真字段、旧 normalize 兼容规则、工作区新增保真能力 | 每项先声明缺省、来源族、跨族动作与 Diagnostic，再进入 IR；不得整仓覆盖新 IR |
| 需结构化改造 | 旧 `relay.Diagnose`、ResponseNotes、StreamEncoder.Notes、现 Agent Lossy 接口 | 统一稳定 Code/Stage/Path/From/To/Action/Reason；HTTP header/SSE 注释/日志留外层 |
| 保留在 Agent | 实际 LLM HTTP、Dispatch 客户端、凭据注入、WroteRequest、committed、SideEffectRisk、取消、重试预算、结果上报、Outbox | Transformer 只接收窄 Target 和纯字节/IR；集成测试证明 committed 后无第二请求 |
| 保留在 Relay | Policy、候选、权重、游标、运行态、PG/Redis、上下游 CRUD、管理面、协议持久化枚举 | 新仓不 import 这些包，不保存目标秘密，不接管调度数据库 |
| 不迁移旧服务耦合 | 旧 server、agentstore、Replay 服务、调度/Report、自动压缩、配置装载、SQLite/PostgreSQL、管理 HTTP | 避免“独立 Transformer”变成旧 Monolith 改名；旧 relayv1 契约也不因抽库而恢复 |
| 不作为首阶段能力 | 旧 Codex/Kiro 出口、Gemini 入站、独立微服务、真实厂商账号配置 | 仅在未来单独评审；不得以扩展名或目录占位冒充已实现 |

推荐的物理提取顺序是：先建立新 IR/Codec 契约和方向注册，再迁现 Agent 主干及测试；随后以字段和测试用例为单位吸收旧版保真面；最后接 Shape、wireparam、纯 Bridge 和集成适配器。若先复制旧 Relay/Forwarder，会把 HTTP、凭据、调度和 committed 一并带入，后续很难证明内核纯净。

## A.9 当前 Relay 的接入前置差异

<span class="badge badge-fact">代码事实</span> 本次另核查 `W:\github.com\aceaura\model-surge-relay`，HEAD `2a77ca24c2804cc85c4a05c2fe7cb670c3d67075`，检查时工作区干净。当前实现是独立同协议网关，不是旧 ModelSurge 的 Replay/Dispatch 服务。

| 前置项 | 当前代码证据 | 对混合协议 Transformer 接入的影响 |
|---|---|---|
| 协议枚举 | `【Relay】backend/domain/domain.go:16-50` 只有 `openai_chat/openai_responses/anthropic` | Gemini 出站需要完整的枚举、校验、管理面、模型发现和测试改造，不只是多注册一个 Codec |
| Upstream 持协议 | `【Relay】backend/domain/domain.go:500-511`；Upstream 自有 Protocol、Defaults、Overrides，Policy 没有统一 protocol | 数据模型具备成员异构的基础，但不代表运行时已经允许异构 |
| 同协议过滤 | `【Relay】backend/router/router.go:116-123` 接收入口 protocol；同文件 `172-173` 对 `upstream.Protocol != protocol` 记 `ProtocolMismatch` | 仅抽 Transformer 不会让当前 Relay 自动产生混合协议目标；必须有显式接入变更 |
| 旧 Dispatch 不存在 | `【Relay】backend/gateway/gateway_test.go:556` 起 `TestNoLegacyDispatchOrResultsRoutes` 明确检查 `/v1/dispatch`、`/v1/results` 不存在 | 不能把现 Relay 描述为现成 Dispatch 服务，也不要求新仓恢复旧 relayv1 契约 |
| 协议名差异 | Relay 域值与 Agent Codec 值见 A.1 | 无论进程内嵌入还是跨进程适配，都要有显式、可测试的名称映射 |

这与旧实现形成明确对照：旧 `Scheduler.Select` 在 `【旧】replay/schedule/schedule.go:53-171` 只接收 model、tried 和估算 token，不把入口协议作为候选过滤条件；旧 Agent 再在 `【旧】agent/relay/forward.go:156-203` 按 lease 自带 Protocol 选择 OutboundCodec。因此旧代码可以证明“混合协议目标在旧调度链中可行”，但不能据此推断当前 Relay 已保留该行为。

接入有两条可行路径，公共内核不变：

1. **Relay 进程内嵌入。** 在网关选定 Upstream 后、实际 proxy 编码前调用 Transformer，响应也在同一进程完成 IR 桥接。这最贴近当前 Relay 自己执行上游 HTTP 的形态，但 Relay 需要拥有 committed、取消和副作用闸门的完整实现。
2. **独立目标选择适配器 + Agent 执行。** 由新适配层复用 Relay 的策略/路由能力并返回窄 Target，Agent 继续执行 HTTP 与重试。该适配器是新的集成契约，不是现成旧 Dispatch，也不进入 Transformer 内核。

无论选择哪条路径，都不能只删除 `ProtocolMismatch` 一行。还需同时定义：入口×出口允许矩阵、请求级严格/兼容准入、Responses 服务端状态与推理签名的目标约束、wire 参数来源、目标 native model、committed 后错误处理，以及协议名映射。对带 `previous_response_id`、会话绑定或外族签名等请求，调度前需要把“可转换性事实”作为约束输入；静态协议相同或不同本身不足以决定是否可故障转移。

## A.10 证据到设计再到验收的追踪

| 证据 | 形成的设计结论 | 对应验收 |
|---|---|---|
| 两版 Gemini 注册方向相反 | 不以目录名推断能力；目标矩阵显式声明方向 | 注册表测试拒绝 Gemini Inbound，四协议 Outbound 全部可用 |
| 旧 Clone 失败返回原指针；新版显式 Clone | 每 Attempt 显式深克隆，禁止失败回退共享对象 | 修改第一 Attempt 的嵌套字段后，原始 IR 与第二 Attempt 完全不受影响 |
| 旧 normalize 与新 Shape 都改变请求 | 结构规整是公共转换语义，不是 Relay 附属品 | Shape 矩阵与旧孤儿工具/空内容/角色用例共同通过 |
| 旧 IR Overrides 与新 wire paramover 不同层 | 目标原生 defaults/overrides 只在编码后应用一次 | 嵌套 object、数组替换、保留键、大整数 seed、显式零值测试通过 |
| Responses/Chat 工具状态机含回补与 index 复用 | 不做统一玩具工具模型，逐协议维护状态 | 缺 added、done-only、新 ID 同 index、参数分叉、EOF 与 Finish 测试通过 |
| 旧非流式聚合可重试，新版首事件 committed | 以新版为默认口径并显式记录差异 | 非流式首事件后失败不发第二请求； committed 后无跨上游拼流 |
| 新版 SideEffectRisk 独立于 committed | 转换库不决定重试，编排层先判副作用再判 Retryable | 已完整写请求且副作用未知时，即使未 committed 也不自动换目标 |
| 当前 Relay 同协议过滤且无旧 Dispatch | 新仓只是纯内核；当前 Relay 接入是单独工程 | 适配器契约、协议映射、混合候选与 committed 集成测试独立验收 |
| 两版大量保真与异常流测试 | 迁移测试意图，不只迁移正常示例 | 三入站×四出站、stream/non-stream、错误/EOF/Fuzz/Race 与真实上游分层通过 |

这份追踪表也是实施时的审查入口：任何新增 IR 字段、协议别名或重试分支，都应能反向指出代码证据、目标语义、损耗动作与失败时可见的测试。无法建立这条链的字段，不应仅凭“某协议可能有”进入公共内核。

