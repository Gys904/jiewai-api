# 使用 API 操控 & 扩展 Jiewai API
> 欢迎提交 PR 在此放上你的拓展项目。

例如，虽然 Jiewai API 本身没有直接支持支付，但是你可以通过系统扩展的 API 来实现支付功能。

又或者你想自定义渠道管理策略，也可以通过 API 来实现渠道的禁用与启用。

## 鉴权

管理端接口使用 `/api/admin`，用户端和站点公开接口仍使用 `/api`。模型调用接口路径不变。

管理 API 支持通过登录会话 Cookie 或系统访问令牌鉴权，并检查当前账号权限。在线升级需要 Root 登录会话。注册不会自动生成令牌。登录后，在「个人资料」的「系统访问令牌」中点击「添加令牌」，将生成的令牌放入 `Authorization` 请求头。

下面的示例使用管理员的系统访问令牌测试 ID 为 `1` 的渠道。

```http
GET /api/admin/channel/test/1 HTTP/1.1
Host: localhost:3000
Authorization: Bearer SYSTEM_ACCESS_TOKEN
```

启用 Turnstile 后，`POST /api/user/login`、`POST /api/user/register`、`GET /api/verification` 和 `GET /api/reset_password` 的每次请求（包括重试）都需要通过 `X-Turnstile-Token` 请求头提交一个新 token。不要将 token 放入 URL。注册流程发完邮件验证码后，需要刷新验证控件再提交注册。

### 在线升级

管理员可通过 `GET /api/admin/system/releases?check=1` 查看当前运行版本和发布摘要。该接口不读取安装清单，不包含安装任务。Root 登录会话可通过 `GET /api/admin/system/update?check=1` 同时检查可安装版本和当前任务；不带 `check=1` 时只读本地状态和已有发布信息。发布检查失败时会明确提示，不表示已经是最新版本。

`POST /api/admin/system/update` 接收 `version`、`request_id` 和 `previous_job_id`。`version` 必须是当前检查到的可安装正式版；`request_id` 是预先保存的随机 32 位小写十六进制标识；`previous_job_id` 是检查时看到的最新任务 ID，没有则传空字符串。HTTP 202 表示任务已保存，同一请求标识对应 `job.id`，不代表升级成功。重复提交当前已保存的同标识、同目标请求只返回该任务；上一任务已变化时拒绝创建。若没有收到回复，通过状态接口查找这个任务，不自动重新安装。

兼容号不同或需要数据库迁移时，使用手动镜像升级。回退只切换程序，不回滚业务数据库。

### 第三方登录

仅支持 GitHub 和 Google。先在后台设置公开站点地址（例如 `https://api.example.com`，不带子路径），再在各自的 OAuth 应用注册后台显示的完整回调地址。GitHub 的回调路径为 `/oauth/github`，Google 为 `/oauth/google`。填好对应的 Client ID 和 Client Secret 后再启用。公网使用 HTTPS；本机开发可用 HTTP 回环地址。

登录页和个人资料从同一站点发起授权：`POST /api/oauth/<provider>/start` 接收 `{ "intent": "login" }` 或 `{ "intent": "bind" }`；`provider` 只能是 `github` 或 `google`。个人资料绑定需要当前登录会话，不能用系统访问令牌发起。回调页通过 `POST /api/oauth/<provider>` 提交 `code` 和 `state`。授权只能完成一次；失败后重新发起。

首次第三方登录遵循站点的注册开关。不会按第三方邮箱自动合并账号或设置找回邮箱；需要找回密码的用户应在个人资料验证并绑定自己的邮箱。

### 站内聊天

`/chat` 仅使用浏览器的登录会话，不创建或使用 API 密钥。管理员先配置站点的「外部访问地址」，再为用户分组发布已定价、声明支持文字输入和文字输出的模型。首版接入 OpenAI 和 OpenAI 兼容渠道的文字流式回复。

`GET /api/chat/models` 返回当前账号可用的模型别名；`POST /api/chat/completions` 从配置的同源站点接收模型和纯文字对话，返回 SSE。对话按所选模型价格从账号余额预扣和结算。聊天历史只保存在当前浏览器；发送时会把本轮上下文交给服务端和所选上游处理。公网 `/v1` 的鉴权、额度和结算方式不变。

站内聊天使用兼容号 5 的账本约定。旧测试实例须统一更换匹配镜像后再使用站内聊天，不要在同一个账本上同时运行不同兼容号的程序。

## 请求格式与响应格式

管理 API 使用 JSON 格式进行请求和响应。

对于响应体，一般格式如下：
```json
{
  "message": "请求信息",
  "success": true,
  "data": {}
}
```

响应头 `X-Jiewai-Request-Id` 包含请求 ID，可用于在日志中定位该请求。

## API 列表
> 当前 API 列表不全，请自行通过浏览器抓取前端请求

如果现有的 API 没有办法满足你的需求，欢迎提交 issue 讨论。

### 获取当前登录用户信息
**GET** `/api/user/self`

### 为给定用户充值余额
**POST** `/api/admin/topup`
```json
{
  "user_id": 1,
  "amount": "10.00",
  "remark": "充值 10.00"
}
```

`amount` 是使用站点计价单位的正十进制字符串，最多 8 位小数。管理员通过 `PUT /api/admin/user/` 提交 `balance` 是设置当前可用余额，`POST /api/admin/topup` 则是在现有余额上增加金额。两者不是同一操作。

用户数据返回 `balance`、`spent_amount`，令牌使用 `remaining_amount`、`spent_amount` 和独立的 `unlimited_quota` 标记，兑换码金额为 `amount`。消费日志和统计也用 `amount`。这些金额字段均使用十进制字符串；令牌数和请求数仍为整数。

## 渠道代理

渠道代理路径为 `/v1/jiewai-api/proxy/:channelid/*target`。其中 `:channelid` 是渠道 ID，`*target` 是要转发到上游的路径。请求使用在「令牌」页面生成的 API 令牌鉴权。

## 上下文区间计价

Root 可以通过 `GET /api/admin/option/model_prices` 读取价格，通过 `PUT /api/admin/option/model_prices` 保存。每条价格按渠道类型和映射后的上游模型名共享。支持区间的价格行会返回 `supports_context_pricing`。按 Token 计费的聊天、Responses 和受支持的原生文本生成可使用区间，按次计费期间原区间配置会保留。

可以在现有保存请求中追加 `context_tiers`。以下是区间部分的示例，单价沿用模型价格的每百万 Token 单位。

```json
{
  "context_tiers": [
    {
      "min_input_tokens": 200001,
      "input_price": 6,
      "output_price": 24,
      "cache": { "read_price": 0.6 }
    }
  ]
}
```

`min_input_tokens` 为唯一、升序的正整数。达到起始值即使用该档，下一档的起始值不在本档内。低于首档使用基础价。计价覆盖整笔请求，选档用包括缓存读写在内的完整输入 Token 数。输出参与结算，判档只看输入。缺少完整输入用量时会标记估算来源。

每档可覆盖输入、输出和渠道支持的缓存单价。留空继承基础显式单价，基础缓存留空时沿用本档输入价或普通写入价。档内 `fast` 支持独立覆盖，未指定的项目依次使用基础 Fast 显式价和本档有效标准价。价格 `0` 是明确的免费价。

省略 `context_tiers` 会保留已有区间，提交 `[]` 会清空，非空数组会替换，`null` 返回参数错误。价格版本包含区间，请将读取到的 `version` 填入保存请求的 `expected_version` 防止并发覆盖。共享数据库的部署应在全部计费和价格写入节点更新后再启用区间。

计费日志的 `billing.context` 记录 `input_tokens`、`source` 与命中区间的上下界。`min_input_tokens` 包含边界，`max_input_tokens` 不包含边界，省略上界表示末档没有上限。结算继续使用请求开始时保存的价格快照，已确认的账务恢复直接使用已保存金额。

## 中转请求的预扣与恢复

进程中断后，已保存实际费用的请求按保存的金额结算（包括零），已保存退回决定的则继续退回。若预扣租约到期且没有保存结果，未登记发起上游的预扣会退回；已登记发起的由用户承担原预扣金额，不再额外扣费。后者记为「结果未知，按预扣结算」，不填报实际用量，也不计为成功请求。恢复时不会重发上游请求。

发起标记在向上游发送请求前写入数据库，极端情况下可能已登记但请求尚未实际送达。若实际结果或退回决定也未能写入，重启后只能依据已保存的状态处理。

## 其他
### 充值链接上的附加参数
Jiewai API 会在用户点击充值按钮的时候，将用户的信息和充值信息附加在链接上，例如：
`https://example.com?username=root&user_id=1&transaction_id=4b3eed80-55d5-443f-bd44-fb18c648c837`

你可以通过解析链接上的参数来获取用户信息和充值信息，然后调用 API 来为用户充值。
