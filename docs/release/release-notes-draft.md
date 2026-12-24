# Release Notes Draft — v0.5.1

> 草稿，尚未归档。上一版说明见 [v0.5.0.md](v0.5.0.md)。
> 范围：Backend `v0.5.0`（`16e0dd08`）..`HEAD`，共 28 个非合并提交（截至 2026-12-24）。

## 中文

### 主要变更

- **安全加固**：生产 CORS 收紧、Redis 错误日志、Nginx 响应头；SSL 文档对齐 Full (Strict) 源站 TLS。
- **通知**：新增 RFC 8291 / 8292 Web Push 与定时邮件摘要；修正通知跳转链接。
- **搜索**：中日韩多词匹配与回退拆分、结果按相关度分组、接入 Oracle 条目、单字符搜索跳过 Feed 扫描。
- **Feed**：公开来源归档支持分页、搜索与排序；删除冗余搜索文档索引并压缩重复 `reader_html`；推荐来源分类标签本地化。
- **视频**：多码率 HLS 转码 worker 与表结构；worker 以低优先级运行（Nice=10、IO idle）。
- **论坛**：置顶帖在列表中排前；修正分类 `topic_count`。
- **音乐**：上传封面自动缩放压缩；写入路径统一探测并保存歌曲时长。
- **运维**：Postgres `shm_size` 调为 256m；迁移跳过重复索引与回填扫描；WAL 补充导出与静默期看门狗；上传字节配额、站点访问缓冲、5xx 看门狗。
- **博客**：公开频道列表排除空频道。
- **数据库**：包含删除重复索引与 `reader_html` 压缩的迁移，部署前先确认备份新鲜。

## English

### Highlights

- Security hardening (prod CORS, Redis error logging, Nginx headers), Web Push and scheduled email digest, CJK multi-term search ranking with Oracle entries, paginated public source archives, multi-bitrate HLS worker, forum pinned ordering and topic counts, automatic music cover resize, and several operations fixes.
- Database: migrations drop a duplicate index and compact `reader_html`; confirm a fresh backup before deploying.
