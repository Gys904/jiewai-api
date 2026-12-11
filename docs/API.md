# 使用 API 操控 & 扩展 Jiewai API
> 欢迎提交 PR 在此放上你的拓展项目。

例如，虽然 Jiewai API 本身没有直接支持支付，但是你可以通过系统扩展的 API 来实现支付功能。

又或者你想自定义渠道管理策略，也可以通过 API 来实现渠道的禁用与启用。

## 鉴权

管理 API 支持通过登录会话 Cookie 或系统访问令牌鉴权。登录后，在「个人资料」的「系统访问令牌」中点击「添加令牌」，将生成的令牌放入 `Authorization` 请求头。

下面的示例使用管理员的系统访问令牌测试 ID 为 `1` 的渠道。

```http
GET /api/channel/test/1 HTTP/1.1
Host: localhost:3000
Authorization: Bearer SYSTEM_ACCESS_TOKEN
```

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
**POST** `/api/topup`
```json
{
  "user_id": 1,
  "amount": "10.00",
  "remark": "充值 10.00"
}
```

`amount` 是使用站点计价单位的正十进制字符串，最多 8 位小数。旧整数点数 `quota` 不再接受。管理员通过 `PUT /api/user/` 提交 `balance` 是设置当前可用余额，`POST /api/topup` 则是在现有余额上增加金额。两者不是同一操作。

用户数据返回 `balance`、`spent_amount`，令牌使用 `remaining_amount`、`spent_amount` 和独立的 `unlimited_quota` 标记，兑换码金额为 `amount`。消费日志和统计也用 `amount`。这些金额字段均使用十进制字符串；令牌数和请求数仍为整数。

## 渠道代理

渠道代理路径为 `/v1/jiewai-api/proxy/:channelid/*target`。其中 `:channelid` 是渠道 ID，`*target` 是要转发到上游的路径。请求使用在「令牌」页面生成的 API 令牌鉴权。

## 上下文区间计价

Root 可以通过 `GET /api/option/model_prices` 读取价格，通过 `PUT /api/option/model_prices` 保存。每条价格按渠道类型和映射后的上游模型名共享。支持区间的价格行会返回 `supports_context_pricing`。按 Token 计费的聊天、Responses 和受支持的原生文本生成可使用区间，按次计费期间原区间配置会保留。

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
