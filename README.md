# PushRSS

PushRSS 是面向个人使用的 RSS 推送服务，支持 Server酱 Max 和 Telegram 推送。

## 技术栈

- **后端**：Go（`net/http`、`database/sql`、`modernc.org/sqlite`、`gofeed`、`go:embed`）
- **前端**：React 19 + Vite 8 + Tailwind CSS 4 + shadcn/ui + i18next（独立于 `web/`，由 `nub` 管理依赖与构建）

## Docker 部署

镜像发布于 `ghcr.io/cab233/pushrss:latest`（`linux/amd64`），已内嵌前端静态资源。`compose.yaml` 示例：

```yaml
services:
  pushrss:
    image: ghcr.io/cab233/pushrss:latest
    restart: unless-stopped
    ports:
      - "127.0.0.1:8000:8000"
    environment:
      PUSHRSS_MASTER_KEY: ${PUSHRSS_MASTER_KEY}
      PUSHRSS_ADMIN_PASSWORD: ${PUSHRSS_ADMIN_PASSWORD}
      PUSHRSS_FETCH_INTERVAL_MINUTES: 30
      PUSHRSS_CHECK_INTERVAL_MINUTES: 1
      DATABASE_PATH: /data/pushrss.db
      HOST: 0.0.0.0
      PORT: "8000"
    volumes:
      - pushrss-data:/data

volumes:
  pushrss-data:
```

在同一目录创建 `.env`，填写以下两项。主密钥通过 `openssl rand -base64 32` 生成，管理密码自行设置：

```dotenv
PUSHRSS_MASTER_KEY=生成的Base64主密钥
PUSHRSS_ADMIN_PASSWORD=自行设置的管理密码
```

启动或更新服务：

```sh
docker compose pull
docker compose up -d
```

浏览器访问 `http://127.0.0.1:8000`。数据库保存在 `pushrss-data` 命名卷中，启动时自动执行迁移。公网访问建议通过宿主机 TLS 反向代理接入；更新时保留数据卷和原主密钥。

## 本地开发与源码构建

前置依赖：Go（1.27+）与 [`nub`](https://nubjs.com/)。

```sh
# 1. 安装前端依赖
nub --cwd web ci

# 2. 创建本地配置并填写 PUSHRSS_MASTER_KEY 与 PUSHRSS_ADMIN_PASSWORD
cp .env.example .env

# 3. 并行启动 Go API (127.0.0.1:8000) 与 Vite 开发服务器（代理 /api 与 /health）
make dev
```

构建内嵌前端的单文件静态二进制并运行：

```sh
make build
./bin/pushrss            # 启动服务（等同于 ./bin/pushrss serve）
./bin/pushrss migrate    # 仅执行数据库迁移
./bin/pushrss backup backups/pushrss.db  # 执行在线一致性备份
```

## 环境变量

| 变量                             | 用途与默认值                                                               |
| -------------------------------- | -------------------------------------------------------------------------- |
| `PUSHRSS_MASTER_KEY`             | 32 字节随机密钥的标准 Base64 编码；用于加密渠道凭据与签名会话              |
| `PUSHRSS_ADMIN_PASSWORD`         | 自行设置的非空管理密码                                                     |
| `PUSHRSS_FETCH_INTERVAL_MINUTES` | 订阅源默认拉取间隔，默认 `30` 分钟；显式设置后同步未自定义周期的已有订阅源 |
| `PUSHRSS_CHECK_INTERVAL_MINUTES` | 订阅源到期扫描间隔，默认 `1` 分钟                                          |
| `DATABASE_PATH`                  | SQLite 路径，默认 `./pushrss.db`；容器固定为 `/data/pushrss.db`            |
| `HOST`                           | 监听地址，默认 `127.0.0.1`；容器固定为 `0.0.0.0`                           |
| `PORT`                           | 监听端口，默认 `8000`                                                      |
| `PUSHRSS_WORKERS`                | 可选；后台并发任务 worker 数量，默认 `4`                                   |
| `PUSHRSS_WEB_DIR`                | 可选；指定外部前端构建目录以覆盖二进制内嵌资源                             |

## 备份与恢复

SQLite 运行中通过 `VACUUM INTO` 生成一致性快照并执行 `PRAGMA integrity_check` 完整性校验。

**本地 / 二进制部署：**

```sh
umask 077
mkdir -p backups
stamp=$(date -u +%Y%m%dT%H%M%SZ)
./bin/pushrss backup "backups/pushrss-$stamp.db"
# 或在源码目录执行：make backup BACKUP_PATH="backups/pushrss-$stamp.db"
cp .env "backups/pushrss-$stamp.env"
```

**Docker 容器在线备份：**

```sh
docker exec pushrss /pushrss backup /data/backup.db
```

恢复时先停止运行中的进程或容器，将备份快照替换回 `DATABASE_PATH`（同时移除旧的 `-wal`/`-shm` 文件），并使用对应的 `PUSHRSS_MASTER_KEY` 重新启动。

## 工程检查与测试

```sh
make verify    # gofmt 检查、go vet、Go 单测、前端 typecheck/test/build 与静态二进制构建
make test      # 运行 Go 后端测试（test-go）与前端测试（test-web）
make e2e       # 构建前端并运行 Playwright 浏览器全流程验收
```
