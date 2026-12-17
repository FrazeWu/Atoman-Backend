# Atoman Backend

## 简介

Atoman 的 Go 后端服务，负责 API、鉴权、内容数据、后台任务、对象存储和管理能力。

## 功能

- 用户与权限：JWT、OAuth、Turnstile、用户资料、访问控制和后台管理。
- 内容服务：Blog、短话、论坛、辩题、播客、视频和人物时间线。
- Feed / RSS：订阅分组、抓取、全文提取、搜索、阅读状态、收藏和规则。
- 音乐档案库：艺人、专辑、歌曲、歌单、导入、歌词注释和版本治理。
- Studio：频道、内容、数据、互动和发布管理接口。
- 通用能力：点赞评论、通知私信、用户屏蔽、内容保护和 Swagger 文档。

## 技术栈

- Go
- Gin
- GORM
- PostgreSQL
- JWT
- S3 兼容对象存储
- Nginx
- systemd

## 开发

本地 PostgreSQL、Redis 和 MinIO 由本仓库的 `docker-compose.dev.yml` 提供（生产主机基础设施请使用 `docker-compose.prod.yml`，仅包含 PostgreSQL 与 Redis）。

```bash
docker compose -f docker-compose.dev.yml up -d
cp .env.example .env.dev
go run ./cmd/start_server --mode dev
```

`make test` 和 `make test-focused` 默认创建独占、自动分配回环端口的临时 PostgreSQL，结束时只清理本次创建的容器，避免多个 worktree 互相停止测试数据库。显式提供 `TEST_POSTGRES_DSN`（兼容 `TEST_DATABASE_URL`）时复用该测试实例，不会停止它。`make test-postgres-up/down` 仍用于手工管理共享测试实例。

直接执行 `go test` 在未显式设置 `TEST_POSTGRES_DSN` 时，会读取 `.env.dev` 中的测试 DSN，并为每个测试创建和清理独立 schema。需要改用其他实例时设置 `TEST_POSTGRES_DSN`；该变量优先于兼容字段 `TEST_DATABASE_URL`。

常用命令：

```bash
# 内存受限环境：限制 Go 的包级并发。
make build-low-memory

# 只运行受影响包的定向测试；PACKAGE 必填。
make test-focused PACKAGE=./internal/modules/blog TEST_ARGS='-run TestPostRating -count=1'

# 迁移和 API 契约稳定后再执行。
make migrate
make swagger
```

常规构建和完整测试仅在发布前或跨模块变更后运行：

```bash
go build ./...
go test ./...
```

开发环境读取 `.env.dev`，生产环境读取 `.env.prod`。

## IP 归属地

登录记录的城市级归属地使用 MaxMind GeoLite2 City 数据库。生产环境将可读的 `.mmdb` 文件保存到稳定路径，并在 `.env.prod` 设置绝对路径：

```dotenv
GEOIP_DB_PATH=/var/lib/atoman/geoip/GeoLite2-City.mmdb
```

数据库文件更新后无需重启服务，后续请求会自动重新加载。Cloudflare 可用时会在城市库不可用的情况下保留国家代码；要显示城市和地区仍必须配置 GeoLite2 City 数据库。历史登录记录缺少位置时，管理端会按保存的 IP 重新解析。

## 部署

生产环境采用主机进程部署：

- Go 应用构建为主机二进制，由 systemd 管理。
- Nginx 负责反向代理、TLS 和站点入口。
- PostgreSQL 通过 `DATABASE_URL` 指定，支持主机实例和托管实例。
- 对象存储使用 Cloudflare R2。
- Cloudflare 位于公网入口前层并提供 CDN。

```bash
go build -o start_server ./cmd/start_server
./start_server --mode prod
```
## Development service network boundary

The backend Compose file publishes PostgreSQL, Redis and both MinIO ports on the
host loopback interface only. Use an SSH tunnel for remote development; do not
publish the development MinIO console or its sample credentials to the Internet.
The sample MinIO credentials are development-only and must not be reused in a
production object store.

Changing this file does not change an already running container's port bindings.
Apply it in a controlled maintenance window after checking database clients and
backup readiness. Do not use `down -v`: the existing named data volumes must be
preserved. A post-change check must verify actual Docker port bindings, not only
the Compose file. No live database recreation is part of the audit tests.

Deployment rollback restores the API and music worker as one release pair. It
does not undo database migrations; schema changes require their own compatible
rollout and recovery plan. A first installation has no previous binary pair, so
rollback unavailability is explicitly reported rather than claimed as success.
