# 公共 API：个人访问令牌（PAT）设计

状态：后端已实现（第 3.1–3.8 节，见文末“实现说明”）；前端设置页未做。对应长期计划决策 D10（公共 API 的 scope 与限流）。
编写日期：2026-12-28。基于 `origin/main` `1aed5fa2` 的代码现状。

## 1. 目标与非目标

目标：让第三方工具和自有浏览器扩展用一个可撤销、只带必要权限的令牌调用 API，不使用登录会话。

非目标：OAuth 授权码流程（`internal/platform/oauthprovider` 已有登录用途，不在此复用）；对匿名用户开放写接口；开放社区治理、管理员、私信接口。

## 2. 现状

- `internal/middleware/auth.go` 的 `credentialFromRequest`：有 `Authorization: Bearer` 就按 `KindAPI` 查 `auth_sessions`，否则读 cookie 按 `KindWeb`。
- `KindAPI` 会话由移动端登录签发，拥有用户的全部权限，没有 scope 概念。有效期 30 天（`authsession.TTL`）。
- `authsession.CreateAtVersion` 对同一用户只保留 10 个活跃会话（`MaxActiveSessions`），超出的最旧会话会被撤销。`auth_version` 变化（改密码）会撤销所有旧版本会话。
- CSRF 只校验 `KindWeb`，Bearer 请求不需要。
- `authsession.List` 返回用户全部未撤销会话，没有按 kind 过滤。
- 限流：`platform/ratelimit` 的 `Allow(key, limit, duration)`，Redis 计数，Redis 不可用时回退本地窗口。
- 审计：`platform/audit.Record(db, Entry{ActorID, Action, EntityType, EntityID, Reason, Metadata})` 写 `audit_logs`。

直接把现有 `KindAPI` 当公共令牌用不可行：它无 scope，会占用 10 个会话名额并挤掉手机登录。

## 3. 方案

### 3.1 令牌形态

- 格式 `atp_` + 32 字节随机数的 base64url。前缀让服务端在查库前就能区分令牌类型。
- 只存 `authsession.Hash(token)`（SHA-256）。明文只在创建响应中出现一次。
- 展示用 `token_prefix`（`atp_` 后 6 位）。
- 有效期必选：30 / 90 / 365 天。不提供永不过期。
- 每用户最多 10 个有效 PAT。

### 3.2 存储

沿用计划的做法：扩展 `auth_sessions`。

- `KindPAT = "pat"`。
- 新增列 `scopes text[] not null default '{}'`、`name varchar(64) not null default ''`、`token_prefix varchar(12) not null default ''`。迁移是加列，不改既有行。
- `credentialFromRequest`：Bearer 值以 `atp_` 开头走 `KindPAT`，其余走 `KindAPI`。
- 必须同时修改三处，否则会出现回归：
  1. `CreateAtVersion` 的活跃会话计数与淘汰只统计 `kind <> 'pat'`，PAT 既不占名额也不被挤掉。
  2. `List`（设备列表）排除 `pat`，PAT 在单独的“访问令牌”列表里管理。
  3. `RevokeUserExcept`（“退出其他设备”）不撤销 PAT，避免用户退出其他设备时扩展突然失效。改密码仍通过 `auth_version` 撤销全部 PAT。

备选：单独建 `personal_access_tokens` 表。隔离更干净，但要复制过期、撤销、最近使用时间、`auth_version` 的逻辑。选择扩展表，是因为上面三处改动比重做一套生命周期小。

### 3.3 Scope 清单

| scope | 允许 | 对应路由（现有） |
| --- | --- | --- |
| `feed:read` | 读订阅、时间线、文章、稍后阅读列表 | `GET /feed/subscriptions`、`/feed/timeline`、`/feed/items/:id`、`/feed/reading-list` |
| `feed:write` | 订阅、取消订阅、标记已读 | `POST /feed/subscriptions/auto-add`、`/subscriptions/resolve`、`DELETE /subscriptions/:id`、`POST /feed/timeline/mark-read` |
| `readlater:write` | 加入或移除稍后阅读 | `POST /feed/reading-list`、`DELETE /feed/reading-list/:target_type/:id` |
| `clip:write` | 保存网页与划线摘录（见浏览器扩展文档，需新接口） | 新增 |
| `clip:read` | 读自己的摘录 | 新增 `GET /clippings` |
| `content:read` | 读自己的公开内容与进度 | `GET /content/progress/...`、`/content/continue` |

不提供任何管理员、社区治理、私信、账号设置、令牌管理的 scope。PAT 不能创建或撤销其他 PAT。

### 3.4 Scope 强制：默认拒绝

PAT 只能访问显式登记的路由。做法是一张集中的路由表 `internal/platform/pat/scopes.go`：`"METHOD /api/v1/feed/subscriptions" -> "feed:read"`。`AuthMiddleware` 解析出 `KindPAT` 后用 `c.FullPath()` 查表：不在表内返回 403 `pat.route_not_allowed`，scope 不足返回 403 `pat.scope_missing`。

这样新增路由时不会因为忘记配置而被 PAT 访问。路由表有一个测试：遍历 `router` 的全部路由，断言不在表内的路由对 PAT 全部返回 403，防止有人把管理员路由加进表里（表里出现 `/admin` 前缀则测试失败）。

### 3.5 限流

按令牌限流，key 用 `pat:<session_id>:<class>`，沿用 `ratelimit.Allow`：

| 类别 | 额度 |
| --- | --- |
| 读 | 120 次 / 分钟 |
| 写 | 30 次 / 分钟 |
| 保存网页（`clip:write`） | 200 次 / 天 |

另设用户级总上限：同一用户所有 PAT 合计读 600 次 / 分钟，防止用 10 个令牌绕开单令牌限制。超限返回 429 与 `Retry-After`。

Redis 不可用时回退本地窗口，多实例下实际额度会放大，这与现有限流行为一致，文档中保留这一点。

### 3.6 审计

写 `audit_logs`：`pat.create`、`pat.revoke`、`pat.expire`（过期不主动写，只在撤销时写）、`pat.scope_denied`（每令牌每小时最多写一条，避免被打满日志）。Metadata 只放令牌 ID、名称、scope、IP 前缀，不放令牌值。

最近使用时间沿用 `last_active_at` 的 5 分钟节流写入。

### 3.7 撤销与失效

- 用户在“设置 → 访问令牌”撤销单个令牌：`RevokeUserSession(userID, id)`。
- 改密码或 `auth_version` 变化：全部撤销（`CreateAtVersion` 现有逻辑已覆盖）。
- 账号停用：`Authenticate` 已按 `is_active` 与 `auth_version` 校验用户，停用后令牌立即失效。
- 令牌疑似泄露：用户撤销后立即生效，没有缓存窗口（认证每次查库，与现有 `KindAPI` 相同）。

### 3.8 管理接口

- `GET /api/v1/auth/tokens`：列表（名称、前缀、scope、创建时间、最近使用、过期时间）。
- `POST /api/v1/auth/tokens`：创建，响应返回一次明文。
- `DELETE /api/v1/auth/tokens/:id`：撤销。
- 这三个接口只接受 `KindWeb` 会话（需要 CSRF），不接受 PAT 和 `KindAPI`。创建时要求重新输入密码。

前端入口放在设置页，文案示例：“访问令牌”“创建令牌”“撤销”，不出现 PAT、scope 字样。

## 4. 风险

- 令牌泄露后到过期前一直有效：用有效期上限、scope 最小化、最近使用时间展示和一键撤销来缓解。
- 路由表与真实路由漂移：靠遍历路由的测试保证。
- 写接口被用于批量垃圾内容：`feed:write` 的订阅操作复用现有订阅上限与自动订阅限流，不绕过。

## 5. 实现切片估计

1. 迁移 + `KindPAT` + 三处会话逻辑修正 + 测试（0.5 周）。
2. 路由表与中间件 + 遍历测试（0.5 周）。
3. 管理接口 + 前端设置页（0.5 周）。
4. 限流与审计（0.25 周）。

## 6. 需要用户决定

1. 有效期上限是否接受 365 天。
2. 创建令牌时是否要求重输密码（建议要）。
3. 是否允许 PAT 读取私有内容（目前 scope 里没有，建议保持）。

## 7. 实现说明（2026-12-29）

用户决定：有效期上限 365 天（只能选 30 / 90 / 365）；创建令牌必须重输密码；不提供读取私有内容的 scope。

- 路由表：`internal/platform/pat/scopes.go`。`clip:write`、`clip:read` 已在 scope 清单中可授予，但对应接口尚未实现，因此不在路由表里。
- 默认拒绝有两层：`middleware.PATRouteGuard()`（在 `RegisterV1RoutesWithNotifications` 里全局挂载，查库前按 `c.FullPath()` 拒绝，覆盖没有鉴权中间件的公开路由和 404）；`AuthMiddleware` / `StableAuthMiddleware` / `OptionalAuthMiddleware` 解析出 `KindPAT` 后再查表、校验 scope、限流。限流每个请求只计一次。
- `internal/app/pat_routes_test.go` 遍历路由器全部路由（在有、无全局 `OptionalAuthMiddleware` 两种配置下），断言不在表内的路由对带全部 scope 的令牌返回 403 `pat.route_not_allowed`，表内条目都真实存在，且表内不含 `/admin`。
- `token_prefix` 存 `atp_` 加随后 6 位（共 10 个字符），便于直接展示。
- 新令牌的 `last_active_at` 置为 1970-01-01，接口返回 `last_used_at: null` 表示从未使用。
- `RevokeUserExcept` 保留当前 `auth_version` 的令牌，撤销旧版本令牌。现有调用方（改密码、设密码、改邮箱）都会先递增 `auth_version`，所以这些操作仍撤销全部令牌。
- 普通会话令牌生成时跳过以 `atp_` 开头的随机值，避免被误路由为 PAT。
- 管理接口错误：非网页会话 403 `pat.web_session_required`；密码错误 401 `auth.password_mismatch`；未设密码 400 `auth.password_not_set`；超过 10 个 409 `pat.limit_reached`；创建尝试每用户 15 分钟 10 次。
- 审计：`pat.create`、`pat.revoke`、`pat.scope_denied`（每令牌每小时最多一条，涵盖 scope 不足与路由不允许）。`pat.expire` 不写。
