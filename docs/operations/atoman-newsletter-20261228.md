# Newsletter 订阅收件

用户在“订阅”里得到一个专属地址 `<10 位随机>@nl.atoman.org`。发往该地址的 newsletter 会变成该用户的私有订阅文章，其他人看不到。

## 组成

- 独立子域 `nl.atoman.org`：只收信，与 `atoman.org` 的用户邮箱完全隔离。
- Stalwart 专用账号：该子域的 catch-all 全部投递到这一个账号，后端不为每个用户创建账号或别名。
- `newsletter_worker`：oneshot，由 `atoman-newsletter.timer` 每 2 分钟触发，读取专用账号收件箱里未读邮件，转成订阅文章后标记已读。
- 接口：`GET/POST /api/v1/feed/newsletter`、`POST /api/v1/feed/newsletter/reset`（需要 `NEWSLETTER_ENABLED=1`，否则返回 503）。
- `GET /api/v1/feed/newsletter` 返回 `{address, senders: [{source_id, title, unsubscribe_url}]}`。`senders` 是用户仍在订阅的 newsletter 来源；`unsubscribe_url` 取自最近一封邮件 List-Unsubscribe 头里的第一个 https 链接（存于 `newsletter_senders` 表），没有时为空字符串。后端不会替用户访问这个链接。
- 阅读进度：newsletter 条目只有订阅了该来源的用户可以读写进度（`content_progress`，`content_type=feed_item`）。

## 上线步骤

1. DNS（Cloudflare，灰色云朵）：`nl` 的 MX 指向 `mail.atoman.org`（优先级 10）；`nl` 的 TXT 为 `v=spf1 -all`。
2. Stalwart：新增域 `nl.atoman.org`，创建专用账号（例如 `newsletter`），为该域设置 catch-all 投递到这个账号，并为该账号生成 API key。
3. `/etc/atoman-mail/newsletter.env`（权限 0600，属主 root，不进仓库），包含：
   - `NEWSLETTER_STALWART_ACCOUNT_ID`：专用账号的 JMAP 账号 ID
   - `NEWSLETTER_STALWART_API_KEY`：该账号的 API key
   - `NEWSLETTER_DOMAIN=nl.atoman.org`
4. `/etc/atoman/backend.env` 增加 `NEWSLETTER_DOMAIN=nl.atoman.org` 和 `NEWSLETTER_ENABLED=1`，重启 `atoman-backend` 后接口才可用。
5. 部署带有 `newsletter_worker` 的后端版本，把 `scripts/ops/systemd/atoman-newsletter.{service,timer}` 安装到 `/etc/systemd/system/`，执行 `systemctl daemon-reload` 与 `systemctl enable --now atoman-newsletter.timer`。

## 验收

1. 在设置里创建收件地址，用该地址订阅一个真实 newsletter（或从另一个邮箱发一封测试邮件）。
2. 5 分钟内，订阅流里出现该来源和文章。
3. 用另一个账号访问同一篇文章的链接，应返回“不存在”。
4. 重置地址后，向旧地址发信不再产生文章。

## 行为说明

- 同一发件人域名对应一个来源，每个用户各自一份。
- 用户取消订阅后，该发件人的新邮件被丢弃，已收的文章和稍后阅读保留。
- 超过 2MB 的邮件、没有发件人或正文清洗后为空的邮件会被丢弃并标记已读。数据库等可重试错误不标记已读，下一轮重试。
- 目前不支持：退订链接（`List-Unsubscribe`）的展示、对 newsletter 文章的评分、阅读进度同步。
- 私有来源的文章被排除在探索、推荐、公开 RSS、搜索和首页之外；公开读取接口、稍后阅读和内容反馈都要求当前用户是订阅者。
