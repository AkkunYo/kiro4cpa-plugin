# kiro4cpa-plugin

中文 | [English](./README.en.md)

[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)（CPA）v8 的 Kiro provider 插件。以原生 c-shared 插件的形式加载，把 Kiro 账号接入 CPA，对外提供 Claude Messages、OpenAI Chat Completions / Responses 接口。

> 非官方项目，与 AWS / Kiro 无关联。请遵守 Kiro 的服务条款。

## 功能

v1.0.11 的协议参考版本为 [kiro.rs v0.9.11](https://github.com/ZyphrZero/kiro.rs/releases/tag/v0.9.11)。模型查询使用已配置的 Kiro IDE 版本；额度查询遇到版本淘汰错误时，用该版本重试。Claude Code 的 ToolSearch 引用在多轮历史中保留，超出格式限制的调用 ID 与对应结果使用相同映射；孤立和重复结果不再发给 Kiro。此前的 v0.9.9 基线包含原生推理和历史签名处理。

升级后默认使用 `kiro.dev` 的推理与管理接口。需要沿用 AWS 域名时设置 `api_domain: amazonaws`，无需重新登录。已验证域名路由与模拟请求，未使用真实账号验证新域名的权限、推理或签名接受情况。

- 浏览器内选择登录方式：Builder ID、Google / GitHub、IAM Identity Center，或导入 Refresh Token / API Key
- 凭据类型：Social（Google / GitHub）、IdC（Builder ID / IAM Identity Center）、External IdP（Entra ID 等）、API Key
- 登录后读取账号邮箱，凭据文件按账号命名；同一账号再次登录会覆盖原文件，不会出现重复账号
- 自动刷新 access token；请求遇到 token 失效时强制刷新一次并重试，刷新结果写回凭据文件
- 刷新时缓存账号可用的模型，并在模型描述中保留 Kiro 提供的计费倍率和单位。临时故障时沿用匹配的缓存。普通账号没有缓存时使用内置列表
- 流式 / 非流式、extended thinking、tool use、图片输入（jpeg / png / gif / webp）
- 流式和非流式响应均保留上游报告的缓存读写量。同一请求的多次用量报告按字段更新，缺失或为空的字段保留原值，明确报告的零会生效
- 支持按请求向 CPA 上报实际 Credits。插件累加 Kiro 的有效 `meteringEvent`，在完整响应结束时上报一次。零消耗会保留，缺少计费事件时不估算
- 通过 CPA QuotaProvider 查询 Kiro 用量额度；免费试用和赠送额度只统计生效中的部分
- 全局 `oauth-excluded-models` 对每个账号都生效，账号自己的禁用列表在此基础上追加
- Kiro 以 403 `User is not authorized to make this call` 拒绝账号时，自动禁用该账号并写入备注
- 上游错误按状态码交给 CPA：401 / 402 / 403 / 429 触发冷却和换号，5xx 报为可重试的 502
- 按凭据限速，并记住 Kiro 报出的月度额度和账号暂停，避免反复打上游

插件只实现 Claude Messages 执行器，OpenAI 格式由 CPA 自行转换。

### 如何查看计费信息

v1.0.19 使用 CPA v8.1.38 SDK。支持 `UsageMeasurements` 的宿主可在用量记录中读取 `kiro4cpa:credits`，面板能否显示取决于其对该字段的支持。旧宿主可忽略新增字段。

若整次响应都没有上报输出 Token 数，插件会按返回内容估算。若缺少未缓存输入 Token 数，插件会从本地输入估算中扣除已上报的缓存读取和写入量，最低为零。上游明确上报的零值会保留。估算值仅供参考，实际 Credits 以 Kiro 的计量事件为准。

模型列表下次成功刷新后，账号缓存会保留 Kiro 返回的 `rateMultiplier` 和 `rateUnit`。模型描述中的 `1.3× Credit` 表示计费倍率。单次请求的实际消耗以 Kiro 返回的计量事件为准。

## 构建

需要 Go 1.26.10 或更高版本和 cgo。项目工具链为 Go 1.26.12。

```bash
make test                # 单元测试
make build-linux-docker  # 用 Docker 交叉编译 bin/linux/amd64/kiro4cpa.so
make build-darwin        # 本机编译 bin/darwin/arm64/kiro4cpa.dylib（需要可用的 Xcode Command Line Tools）
```

`build-linux-docker` 在 `golang:1.26-bookworm` 中用 `gcc-x86-64-linux-gnu` 交叉编译，产物要求 glibc ≥ 2.34。

部署到 CPA 时，动态库文件名决定插件 ID 和版本：必须是 `kiro4cpa-v<版本>.so`（或 `.dylib` / `.dll`），命名成 `kiro4cpa.so` 会让宿主注册成不带版本的 `kiro4cpa`。开发、测试和发布流程见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 安装

### 从插件商店安装

在 CPA 管理面板的插件商店搜索 **Kiro OAuth**（ID `kiro4cpa`）安装即可，商店会按当前系统和架构下载对应的发布包。

插件商店未收录时，可以在 CPA 的 `config.yaml` 里加上本仓库的商店源：

```yaml
plugins:
  enabled: true
  store-sources:
    - "https://raw.githubusercontent.com/AkkunYo/kiro4cpa-plugin/main/registry.json"
```

### 手动安装

从 [Releases](https://github.com/AkkunYo/kiro4cpa-plugin/releases) 下载对应平台的 `kiro4cpa_<版本>_<系统>_<架构>.zip`，按 `checksums.txt` 校验后解压。

1. 把动态库放进 CPA 的插件目录（默认是 CPA 工作目录下的 `plugins/`），按平台分子目录：

   ```
   plugins/linux/amd64/kiro4cpa.so
   ```

2. 在 CPA 的 `config.yaml` 中启用插件：

   ```yaml
   plugins:
     enabled: true
     configs:
       kiro4cpa:
         enabled: true
         # 以下均为可选，括号内为默认值
         # api_domain: kiro           # kiro（默认）或 amazonaws（旧域名）
         # quota_language: zh-CN      # 额度与重新授权提示可选 zh-CN、zh-TW、en
         # image_resize: false        # 开启后在本机有损压缩大图
         # default_region: us-east-1   # 凭据未指定 apiRegion、profileArn 中也没有区域时使用
         # client_version: 1.6.42      # User-Agent 中上报的 Kiro IDE 版本
         # os_version: darwin#24.6.0
         # node_version: 22.22.0
         # min_token_interval: 1s
         # max_token_interval: 2s
         # suspend_cooldown: 1h
   ```

3. 重启 CPA，日志中出现 `plugin registered plugin_id=kiro4cpa` 即加载成功。

登录页跟随面板语言。CPA 的额度查询没有传递界面语言，所有用户共用插件的额度语言。设置 `quota_language: en` 或 `quota_language: zh-TW` 并重载配置即可切换额度标签与提示，默认保留简体中文。用量数值、重置时间及套餐名称不受影响。

源码默认 `api_domain: kiro`：推理发往 `runtime.<region>.kiro.dev`，模型列表、额度与登录身份查询发往 `management.<region>.kiro.dev`。建议使用 `us-east-1` 或 `eu-central-1`；已有 `apiRegion`、Profile ARN 和认证区域配置保持原有优先级，其他区域是否可用由上游决定。Token 刷新地址不受此设置影响。

升级后若需回退，在上述插件配置中设置 `api_domain: amazonaws` 并重载配置或重启 CPA，推理和管理请求都会回到 `q.<region>.amazonaws.com`。重试只在所选域名体系内切换区域，不自动跨域。模型缓存记录来源域；另一域的缓存（含切换前仍在途的查询结果）不会用于后续模型注册，重新解析凭据时安排刷新。已有 Profile ARN 和凭据不会因切换而删除或改写。

## 手动放置凭据文件

一般直接用下方「Web 登录授权」里的登录或导入即可。需要批量迁移或脚本化时，也可以在 CPA 的 `auth-dir` 下为每个账号放一个 JSON 文件，顶层必须有 `"type": "kiro4cpa"`：

```json
{
  "type": "kiro4cpa",
  "authMethod": "social",
  "refreshToken": "<refresh-token>",
  "region": "us-east-1"
}
```

| authMethod | 必填字段 |
|---|---|
| `social` | `refreshToken` |
| `idc`（也接受 `builder-id`、`iam`） | `refreshToken`、`clientId`、`clientSecret` |
| `external_idp`（也接受 `azuread`、`entra`） | `refreshToken`、`clientId`、`tokenEndpoint`（https） |
| `api_key` | `kiroApiKey` |

可选字段：`accessToken`、`expiresAt`、`profileArn`、`authRegion`、`apiRegion`、`machineId`、`email`。已启用的账号缺少 `accessToken` 时，CPA 加载后会安排刷新。

- kiro.rs 的 `credentials.json` 是数组，CPA 不支持数组文件。请把每个元素单独存成一个文件，并补上 `type` 字段。
- 刷新后的 token 和模型列表会写回同一个文件。这个文件等同于账号密码，请限制文件权限，不要提交到版本库。

### 授权失效后如何恢复

定时刷新收到明确的 `invalid_grant` 或 AWS `InvalidGrantException` 时，插件会禁用该账号。如果备注为空，插件会按 `quota_language` 写入重新授权提示，已有备注会保留。错误描述提到该词、限流或服务端临时故障都不会触发这条禁用规则。已禁用账号重新加载时会推迟 24 小时再刷新。

请在官方面板的「登录授权」页重新登录同一账号，或导入有效的新凭据。刷新成功后，插件会清除自己写入的提示。如果账号仍处于禁用状态，请确认凭据有效后手动启用。

## 图片输入与估算

`count_tokens` 只读取图片头部来估算普通消息和工具结果中的图片。估算时将长边按比例限制到 1,568 像素，再按每 750 像素约 1 个 token 计算，最低 1 个。无法读取尺寸时每张按 1,600 个估算。执行时的本地估算会随实际发送尺寸调整。上游返回的用量优先，实际 Credits 仍来自 Kiro 的计费事件。

默认保留原图。遇到大图请求报 `CONTENT_LENGTH_EXCEEDS_THRESHOLD` 时，可设置 `plugins.configs.kiro4cpa.image_resize: true` 并重载配置。插件会尝试把长边超过 1,568 像素或 Base64 超过 400,000 个字符的静态 JPEG、PNG、WebP 压缩成 JPEG。仅在结果更小且符合两项限制时替换原图。压缩可能影响小字和细节，重复图片只在同一请求内复用处理结果。

GIF、动画、带透明像素或 EXIF 的图片以及解码失败的输入均原样转发。单张图的处理上限为 Base64 8 MiB、长边 8,192 像素和 1,200 万像素。每个请求最多尝试处理 8 张不同的图片，累计不超过 2,400 万像素。超过限制时会保留原图，上游仍可能拒绝过大的请求。

## 模型

`/v1/models` 中列出的是 Kiro 自己的模型 ID，例如 `claude-sonnet-4.5`、`claude-haiku-4.5`、`auto`。需要其他写法时，用 CPA 的 `oauth-model-alias` 配置别名，通道名为 `kiro4cpa`：

```yaml
oauth-model-alias:
  kiro4cpa:
    - name: claude-sonnet-4.5
      alias: claude-sonnet-4-5
      fork: true   # 同时保留原 ID
```

账号的「排除模型」支持原始 ID 和 CPA 当前配置的别名，也支持 `*` 通配符。例如 Pro 账号从官方面板选择排除 `claude-sonnet-4-5`，插件会在注册模型前排除该账号对应的 `claude-sonnet-4.5`，其他账号不受影响。禁用的是该账号上的底层模型，因此它的原始 ID 和其他别名也一起禁用；账号级同名别名覆盖通道级映射。全局禁用规则与账号规则叠加，清空账号规则后会恢复未被全局禁用的模型。

## 用量额度

插件实现了 CPA 的 QuotaProvider，可以通过 CPA 管理接口查询某个账号的 Kiro 额度：

```
GET /v0/management/plugins/kiro4cpa/quota?auth_index=<auth-index>
```

管理面板能否展示额度，取决于面板是否支持插件 QuotaProvider。官方 [Cli-Proxy-API-Management-Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center) 支持；部分第三方面板只认内置 provider，不会显示。

## 请求限速

多账号场景下 CPA 自己会换号，但同一个凭据被并发打到 Kiro 时仍会触发上游限流。插件按凭据做节流，并把 Kiro 报出的持续性状态记下来，避免反复打上游：

```yaml
plugins:
  configs:
    kiro4cpa:
      min_token_interval: 1s   # 同一凭据两次请求的最小间隔
      max_token_interval: 2s   # 间隔上限，也是排队等待的上限
      suspend_cooldown: 1h     # 被 Kiro 判定暂停后退出轮换的时长
```

行为说明：

- 间隔在 `min_token_interval` 与 `max_token_interval` 之间随机取值，再叠加 ±30% 抖动，避免多实例同时发起
- 并发请求在 `max_token_interval` 内排队；超过上限时返回 429，交给 CPA 换号，而不是无限等待
- 排队的请求在发送前会再检查一次冷却状态。若账号在等待期间已退出轮换，请求直接返回相应的 402 或 403，交给 CPA 换号。
- 402（月度额度）的冷却截止时间是请求发出后的第一个 UTC 零点。旧请求跨过零点才返回的 402 不会让账号再冷却一天。
- 上游返回 403 且带 `SUSPENDED` 或 `User is not authorized to make this call` 时，退出轮换 `suspend_cooldown`
- 当 Kiro 在 HTTP 200 的 `CONTENT_FILTERED` 拒答详情中明确返回 `Your access to this model is restricted` 时，插件保留本次拒答，不重放请求。仅该账号与实际模型的组合在内存中冷却 15 分钟，映射到同一模型的别名共享冷却。普通内容拒答不会触发此限制。
- Claude Messages 在非流式响应的 `stop_details` 和流式 `message_delta` 的 `delta.stop_details` 中返回过滤后的拒答详情。模型权限不足的类别为 `model_access_restricted`。插件只传递已知类别和固定说明，未知文本替换为通用提示，缺失或无法解析的详情省略。
- 使用流式 `/v1/responses` 时，CPA v8.1.38 会把拒答详情写入 `response.incomplete` 事件的 `response.error`。CPA v8.1.37 只返回 `content_filter` 原因。两版宿主的拒答都保留 `incomplete` 状态。
- 冷却期间若 CPA 再次选中该组合，插件直接返回 `404 model_not_found` 和剩余秒数，由 CPA 决定是否换号。旧版宿主可能忽略重试时间，采用自己的冷却时长。
- 单个凭据文件加 `"disable_cooling": true` 可退出上述全部逻辑，CPA 自身的冷却不受影响

同一账号有多个请求在途时，插件按发出顺序更新冷却状态。较早请求的迟到结果不会覆盖较新请求已确认的状态。流式和非流式请求均在完整响应校验通过后才确认成功。每个请求仍会收到自己的结果，CPA 独立处理换号和 429 退避。

## Web 登录授权

在管理面板「登录授权」页面点击 Kiro 登录，会在新标签页打开插件的登录页 `/v0/resource/plugins/kiro4cpa/connect`，在页面里选择登录方式：

| 方式 | 说明 |
|---|---|
| Builder ID | AWS 设备授权。打开 AWS 页面输入邮箱，确认授权码 |
| Google / GitHub | 打开 Kiro 登录页选择 Google 或 GitHub。登录后浏览器会跳到打不开的 `127.0.0.1:3128` 页面，把地址栏里的完整地址粘贴回登录页 |
| IAM Identity Center | 填写 `https://<目录>.awsapps.com/start` 和 Region，再走 AWS 设备授权 |
| 导入凭据 | 已有 Refresh Token 或 API Key 时直接导入，见下表 |

完成授权后，由 CPA 保存凭据。登录页通过官方宿主状态接口确认保存结果，仅在宿主返回成功后显示“凭据已保存”；保存失败会显示具体错误。原管理面板关闭后，登录页仍可完成保存确认。

Google / GitHub 的完整回调地址必须提交到 **Kiro 登录页**。当前官方面板的通用“提交回调 URL”会丢弃 Kiro 所需的回调路径和 `login_option`，且宿主不会把完整 URL 传给插件，因此暂不支持在该通用输入框中完成 Kiro 回调。

刷新登录页可恢复当前方式、授权链接和设备授权码，并显示剩余时间。管理密钥失效时会停止轮询，重新输入并点击“验证密钥并继续”后恢复；连续三次网络失败也会暂停，可手动重新查询。授权失败或过期时，返回管理面板重新发起登录，以建立新的宿主登录会话。

「导入凭据」支持以下四种类型。

| 凭据类型 | 需要填写 | 从哪里取 |
|---|---|---|
| Social Refresh Token（Google / GitHub） | Refresh Token、Region | Kiro IDE 或 kiro.rs 凭据里的 `refreshToken` |
| Builder ID Refresh Token | Refresh Token、Client ID、Client Secret、Region | AWS SSO 缓存（`~/.aws/sso/cache/`）里的 `refreshToken`，以及同目录 client 注册文件里的 `clientId`、`clientSecret` |
| IAM Identity Center Refresh Token（企业 SSO） | 同 Builder ID，可选填 Profile ARN | 企业 SSO 缓存和对应的客户端注册文件 |
| Kiro API Key | API Key | Kiro 后台生成的 API Key |

企业 SSO 登录和导入会在美东和法兰克福两区查找缺失的 `profileArn`，仅在结果唯一时自动选用。若存在多个配置或查询失败，可在导入时指定 Profile ARN。Region 仍填写登录区域。已识别为企业账号的旧凭据会在下次令牌刷新时重试查找。旧版导入时被识别为 Builder ID 的企业账号需按 IAM Identity Center 重新导入。

导入企业凭据时，插件会在所选 Profile ARN 对应的区域查询用量来验证配置。若 Kiro 拒绝该 ARN，请核对 ARN 和企业账号的分配权限。若提示暂时无法验证，请稍后在管理面板检查额度。为了保留已轮换的令牌，CPA 仍可保存凭据。请分别确认页面上的验证结果和保存状态。

已指定 Profile ARN 的企业账号只在该 Profile 所属区域查询额度和模型，重试时也会保留 ARN。模型缓存与 Profile 和 API 域名绑定。升级后没有绑定信息的旧缓存会在 CPA 重新解析凭据时安排刷新，刷新成功前模型可能暂时不可见。若模型接口明确拒绝该 ARN，插件停止发布该 Profile 的模型，待后续刷新成功后恢复。Token 仍在原登录区域刷新。

Region 默认 `us-east-1`。导入时会校验必填字段，并尝试刷新 OAuth Token 或查询 API Key 的额度。页面分别提示验证成功、凭据失效或暂时无法验证；验证失败仍可将凭据交给 CPA，最终保存结果以管理面板为准。读取账号邮箱失败不阻止导入。

登录页的操作走 CPA 管理接口，需要管理密钥。如果面板登录时勾选了「记住密码」，并且面板和 CPA 用同一个地址打开，登录页会直接读取面板保存的密钥；否则会提示手动输入，输入的密钥不会保存。仅读取官方当前 `enc::v2::` 格式且勾选记住密码的凭据，旧版或明文凭据需重新输入。

登录页沿用官方面板的暖灰、纯白、深色和自动主题，并跟随面板语言选择。当前提供简体中文、繁体中文和英文，其他语言回退到英文；服务端返回的错误详情保留原文。“返回管理面板”会打开官方登录授权页，不依赖新标签页的 `window.opener`。

凭据文件按 `kiro4cpa-<登录方式>-<邮箱>.json` 命名，例如 `kiro4cpa-google-user@example.com.json`。拿不到邮箱时用账号 ID 的 hash，同一账号再次登录会覆盖原文件。

## 可靠性与兼容性

- 执行请求、额度查询和定时刷新共用账号刷新协调器，插件写回按账号串行，定时刷新结果由 CPA 单独保存。插件保存失败时保留最新 Token，后续请求重试保存；每个账号最多保留 64 份旧凭据指纹，超出记录范围的过旧快照返回错误，不重新消耗旧 Token。缓存仅存在于当前进程，无法替代宿主持久化。
- 损坏、截断或无法解析的上游事件会返回错误，流式回答不会以正常 `message_stop` 结束。工具参数按调用 ID 累积，支持交错分片及迟到工具名，输出工具块按顺序排列以兼容 CPA Responses 转换器；非法 JSON、非对象参数或缺少结束标记的非空参数会报错，不替换成空对象。无参数调用允许上游省略结束标记。
- 流式和非流式共用结束原因规则，保留上游截断、上下文溢出和拒答信号，不把 thinking-only 自动判为截断。工具输出途中发生拒答时终止响应。分块到达的 HTTP 错误体在大小限制内读取后再分类，避免漏触发 Token 刷新。
- 末尾连续 user 消息合并为当前轮次，保留图片和工具结果，不插入虚构的 assistant「OK」。工具描述保留客户端要求，不再默认注入 Write/Edit 强制分块及禁止进度说明的提示；仍执行 Kiro 必需的名称长度、描述长度和 Schema 规范化。
- 额度的单位为 Credit；月度、免费试用和赠送额度分别显示用量、上限及官方重置／到期时间。官方面板把桶描述用作行标题，因此不在每行追加查询时间，避免标签过长。认证失败、查询失败与额度耗尽分别处理，失败不伪装成零额度。
- 当前协议转换处理消息、工具定义及结果、Base64 图片和 thinking。`max_tokens`、`temperature`、`top_p`、`top_k`、`stop_sequences`、`tool_choice` 和结构化输出 schema 尚未转发或强制执行，不应依赖这些参数限制输出或强制选用工具。
- 历史 assistant 消息只有工具调用或推理时，保留 `"content":""`，避免 GPT 在后续工具调用前重复输出占位空格。
- Claude 模型优先使用 Kiro 为当前账号和 API 域名声明的 `output_config.effort` 档位，并通过 CPA 的 `Thinking.Levels` 注册。旧账号下次成功刷新模型目录后生效。缺少有效档位时沿用静态规则。请求档位不可用时，插件选取不高于请求的最高可用档位，若全部更高则取最低档。
- 显式 effort 优先于 thinking budget，`thinking: disabled` 优先于两者。Opus 4.6 仅对显式 adaptive 请求发送原生字段。GPT 5.6 sol/terra/luna 和 Grok 4.7 使用 `reasoning.effort`，Grok 的 `max` 映射为 `xhigh`。上游真实 token usage 优先，本地输出估算按累计字符计算，避免分片数量影响结果。
- 实际发送原生 effort 时不再重复注入 thinking 提示；旧模型和 Opus 4.6 enabled 模式保留提示路径。关闭 thinking 后，原生推理不会转为普通正文，即使回复只有推理内容。
- 历史推理使用独立 `reasoningContent` 字段：一个合并的 assistant 轮次仅回传单个带有效非占位签名的 thinking 块，或单个有效 Base64 redacted 块；多块、不完整或无签名内容省略，正文和工具保留。仅在 HTTP 400 明确返回 `THINKING_SIGNATURE_INVALID` 时移除该字段重试一次，与 Token 刷新共用原有一次重试预算。历史签名回传已通过本地协议测试，尚未用真实 Kiro 凭据验证。
- Kiro 不支持 assistant prefill，末尾的 assistant 预填消息会被丢弃；图片 URL、document 等未实现的内容类型也不会传给上游。

## 已知限制

- Builder ID、Google、GitHub 登录已实测；IAM Identity Center、External IdP、API Key 按协议实现
- 发布产物覆盖 linux/amd64、linux/arm64、darwin/amd64、darwin/arm64、windows/amd64；实际跑通过的是 linux/amd64 与 darwin/arm64

## 致谢

协议细节参考了以下 MIT 项目，版权声明见 [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)：

- [hank9999/kiro.rs](https://github.com/hank9999/kiro.rs)、[ZyphrZero/kiro.rs](https://github.com/ZyphrZero/kiro.rs)
- [xiaokui-dev/cliproxyapi-kiro-plugin](https://github.com/xiaokui-dev/cliproxyapi-kiro-plugin)
- [nguyenha935/kiro-cpa-plugin](https://github.com/nguyenha935/kiro-cpa-plugin)

## License

[MIT](LICENSE)
