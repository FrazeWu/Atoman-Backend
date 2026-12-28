# 浏览器扩展设计：稍后阅读、一键订阅、划线摘录

状态：设计，未实现。依赖 `2026-12-28-public-api-pat-design.md` 的令牌与 scope。
编写日期：2026-12-28。基于 `origin/main` `1aed5fa2`。

## 1. 三个功能与现有后端的差距

| 功能 | 现有能力 | 缺口 |
| --- | --- | --- |
| 保存到稍后阅读 | `POST /feed/reading-list` 只接受 `target_type` 为 `feed_item` 或 `post` 且目标已存在（`service_engagement.go` 的 `ToggleReadingList`） | 任意网页 URL 没有对应的 `feed_item`，无法直接加入 |
| 一键订阅当前页 RSS | `POST /feed/subscriptions/resolve` 与 `/subscriptions/auto-add` 已能把 URL 解析为订阅 | 扩展需要发现页面里的 feed 链接，这是扩展端工作，后端够用 |
| 划线摘录到书摘 | 划线只存在于书籍：`book_reading_marks`（`kind` 为 `bookmark` 或 `highlight`，绑定 `revision_id`） | 网页没有书籍版本，不能复用该表 |

结论：订阅无需后端新功能；稍后阅读和划线需要各一个新接口。

## 2. 稍后阅读：保存任意网页

### 2.1 方案：每用户一个私有“已保存网页”来源

`POST /api/v1/feed/saved-pages`，body `{url, title?}`：

1. 校验 URL：仅 `http/https`，拒绝内网与保留地址（复用现有抓取层的 SSRF 防护，需先确认其位置并复用，不另写一套）。
2. 找到或创建该用户的来源，`source_type = saved_page`，`IsPrivate() = true`（`feed_source_kind.go` 现在 `IsPrivate` 恒为 false，本切片与 S3.5 的 Newsletter 共用这个扩展点，先落地者负责改它）。
3. 以规范化 URL 的哈希作为条目 GUID 创建 `feed_item`，同一 URL 重复保存幂等。
4. 异步走现有全文抓取流水线提取正文（`SupportsFullText()` 需要对 `saved_page` 返回 true）。
5. 加入稍后阅读（复用 `ToggleReadingList`，`target_type = feed_item`）。

好处：保存后的网页自动获得阅读器、阅读进度（S3.4，需把 `resolveProgressContent` 对私有来源放开给所有者）、摘要（S3.2，当前只支持 `external_rss`，需放开）。代价：私有来源的可见性检查要覆盖所有读取 `feed_item` 的接口，漏一处就会泄露他人保存的页面。

### 2.2 必须先解决的风险

- 私有条目不能出现在全站搜索、公开推荐、内容守卫队列和管理员内容列表的默认视图里。实现前需列出所有查询 `feed_items` 的位置并逐个加条件，这一步的清单是实现切片的第一个产出。
- 保存的网页版权：只展示给保存者本人，不进入任何公开聚合。

### 2.3 备选

只保存 URL 和标题到稍后阅读，不抓取正文，点击后跳转原页面。实现最小，但放弃了进度和摘要。若 2.2 的清单显示改动面过大，退回这个方案。

## 3. 划线摘录

### 3.1 方案：新表 `web_clippings`

字段：`id`、`user_id`、`feed_item_id`（可空，来自已保存网页或订阅文章时有值）、`page_url`、`page_title`、`quote`（原文，上限 2000 字）、`note`、`color`、`version`、`created_at/updated_at`、软删除。结构参照 `book_reading_marks`，但没有 `revision_id` 与 `anchor_json`，原因是网页内容会变，锚点只保留 `quote` 与前后各 40 字的上下文用于重新定位。

接口：
- `POST /api/v1/clippings`（`clip:write`）
- `GET /api/v1/clippings?feed_item_id=&cursor=`（`clip:read`，加入 PAT scope 清单）
- `PATCH /api/v1/clippings/:id`、`DELETE /api/v1/clippings/:id`

### 3.2 “书摘”的归属需要用户决定

“书摘”现在是书籍模块的概念（`books/note_collections.go`、`note_share_publication.go`）。选项：

1. 摘录独立成“摘录”，只在稍后阅读与文章阅读器中显示。后端最小，不碰书籍模块。
2. 摘录能在书摘合集里与书籍划线一起展示。需要书籍模块读取新表，涉及分享与发布规则，改动面大。

建议先做 1，使用一段时间后再决定是否做 2。

## 4. 扩展本体

- Manifest V3，Chrome 与 Firefox 共用代码（Firefox 用 `browser_specific_settings`）。
- 权限：`activeTab`、`storage`、`contextMenus`；主机权限只声明 Atoman API 域名。不申请 `<all_urls>`。
- 令牌存 `chrome.storage.local`，不用 `sync`（避免令牌被同步到其他设备）。用户在设置页粘贴令牌，不做账号密码登录。
- 功能入口：工具栏按钮（保存当前页）、右键菜单（保存链接、订阅此站点、摘录选中文字）。
- 发现 feed：内容脚本读取 `<link rel="alternate" type="application/rss+xml|atom+xml">`，失败时把当前 URL 交给 `subscriptions/resolve`。
- 代码位置：新建仓库 `Atoman-Extension/`。CLAUDE.md 的工作区约定需同步更新。

## 5. 所需 PAT scope

`readlater:write`（保存网页并加入稍后阅读）、`feed:write`（订阅）、`clip:write` / `clip:read`（摘录）。扩展不需要 `feed:read`。

## 6. 切片估计

1. 保存网页接口与私有来源（含 `feed_items` 查询点清单与泄露测试）：1 周。
2. 摘录表与接口：0.5 周。
3. 扩展本体与商店上架材料：1 周。

商店审核时间不在估计内。

## 7. 需要用户决定

1. 2.1 与 2.3 选哪个。
2. 3.2 摘录是否独立。
3. 是否接受新建 `Atoman-Extension/` 仓库。
