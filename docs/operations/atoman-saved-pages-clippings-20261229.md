# 保存网页与摘录

后端接口，供浏览器扩展、手机端和第三方工具使用。扩展本体不在本仓库。设计见 `docs/superpowers/specs/2026-12-28-browser-extension-design.md`（2.1 与 3.2 选项 1）。

## 保存网页：`POST /api/v1/feed/saved-pages`

- 请求 `{url, title?}`，返回 `{feed_item_id, title, link, full_text_status, created}`。新保存返回 201，已保存过返回 200。
- 只接受 `http/https`，拒绝带用户名密码的地址；内网、回环和保留地址由抓取层同一个 `service.ValidateFullTextTargetURL` 拒绝，后台抓取还会经过同一个防 SSRF 的连接器与重定向检查。
- 每个用户一个私有来源：`feed_sources.source_type = saved_page`，`source_id` 是所有者的用户 ID，`hash = sha256("saved_page:" + 用户 ID)`。不创建订阅行，所以不出现在订阅列表、订阅时间线和 OPML 里。
- 条目 GUID 是规范化地址的哈希（去掉片段、`utm_*` 参数、`www.`、末尾斜杠，统一为 https），同一网页重复保存返回原条目。标题为空时用域名。
- 正文由现有全文抓取流水线异步提取（`full_text_status = pending`）。一个站点反复失败不会关掉这个来源的全文抓取。
- 保存后自动加入稍后阅读（幂等，不会因为重复保存而移出）。用户可以照常用 `DELETE /api/v1/feed/reading-list/feed_item/:id` 移出。
- 限流：每人每天 200 次（`platform/ratelimit`，Redis 不可用时回退本地窗口）。

## 可见性

- 已保存网页只有所有者能读：`GET /api/v1/feed/items/:id`、阅读器、稍后阅读、收藏、阅读进度（`content_progress`）都检查 `source_id`。订阅关系不授予访问。
- newsletter 与 saved_page 都是私有来源（`SourceKind.IsPrivate()`），被排除在探索（含去重视图）、推荐、公开 RSS、全站搜索、首页、引用搜索、批量订阅和评分之外。
- 暂不支持：已保存网页的摘要、在订阅搜索里搜索已保存网页。

## 摘录：`/api/v1/clippings`

- `POST`：`{feed_item_id?, url?, title?, quote, prefix?, suffix?, note?, color?}`。`feed_item_id` 与 `url` 至少一个；`feed_item_id` 必须是当前用户能读的条目，此时地址和标题默认取自条目。原文与笔记各最多 2000 字，前后文各保留 40 字，颜色为空或 `yellow/green/blue/pink`。每人每天 500 条。
- `GET`：只返回自己的摘录，`feed_item_id` 筛选，`page`/`page_size`（最多 100）分页。
- `DELETE /:id`：软删除自己的摘录，别人的按不存在处理。
- 存于 `web_clippings` 表，与书籍划线互不相关。

## 个人访问令牌 scope

| scope | 接口 |
| --- | --- |
| `readlater:write` | `POST /api/v1/feed/saved-pages` |
| `clip:write` | `POST /api/v1/clippings`、`DELETE /api/v1/clippings/:id` |
| `clip:read` | `GET /api/v1/clippings` |
