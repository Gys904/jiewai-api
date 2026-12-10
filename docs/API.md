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

## 其他
### 充值链接上的附加参数
Jiewai API 会在用户点击充值按钮的时候，将用户的信息和充值信息附加在链接上，例如：
`https://example.com?username=root&user_id=1&transaction_id=4b3eed80-55d5-443f-bd44-fb18c648c837`

你可以通过解析链接上的参数来获取用户信息和充值信息，然后调用 API 来为用户充值。
