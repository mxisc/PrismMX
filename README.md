# PrismMX

**多协议代理节点、轻量 Agent 运维与分层分流规则一体化 Web 控制面板**

`Go 1.23+` · `Vue 3 + TypeScript` · `MySQL / MariaDB` · `Hysteria2 / VLESS REALITY` · `AGPL-3.0 License`

[核心特性](#核心特性) · [界面预览](#界面预览) · [生产部署](#生产部署) · [Agent 构建](#agent-构建) · [开发指南](#开发指南) · [安全与更新](#安全与更新)

PrismMX 采用 **Go 后端 + Vue 3 前端 + MySQL 存储**，面向自建多协议代理节点的个人或小团队，将多节点部署、用户配额与订阅分发、轻量 Agent 实时监控与分层分流规则下发整合在一个控制面中。

## 核心特性

### 多协议节点

- 支持 `Hysteria2`、`VLESS + REALITY + Vision` 与同机双协议共存
- Hysteria2 伪装支持 `proxy` / `string`（零回源 `404`）
- 按节点协议自动输出对应订阅格式

### 轻量 Agent（`prismmx-agent`）

- 首次通过 SSH 一键引导安装，后续常规运维免 SSH
- 采用长轮询任务通道、心跳指标合并上报与 gzip 压缩，降低控制面流量
- 支持变更增量同步与 Agent 自动热升级

### 分层分流规则

- 支持强制 / 用户覆盖 / 推荐三层策略，避免覆盖客户端本地自定义规则
- 支持 Clash Rule Provider 片段导出与批量导入导出
- 订阅与规则接口内置 `ETag` / `304 Not Modified` 缓存校验

### 实时监控与 CPU 保护

- 采集节点 CPU、内存、网络与磁盘监控趋势
- 支持节点采样异常 SMTP 邮件告警
- 可选整机高负载自动限流与负载回落恢复，详见 [配置与边界](docs/cpu-protection.md)

### 用户与运维管理

- 支持用户流量配额、限速、到期控制与分节点用量统计
- 支持自定义站点标题、图标、登录页与管理后台背景图并实时预览
- 内置 RBAC 角色权限、操作审计、登录防爆破、Web 安装向导、Mock 演示与数据定时清理

## 界面预览

| 节点监控 | 控制台总览 |
| :---: | :---: |
| ![节点监控](docs/images/monitor.webp) | ![控制台总览](docs/images/overview.webp) |
| **节点配置** | **流量统计** |
| ![节点配置](docs/images/nodes.webp) | ![流量统计](docs/images/traffic.webp) |
| **用户管理** | **综合配置** |
| ![用户管理](docs/images/users.webp) | ![综合配置](docs/images/settings.webp) |

## 技术栈

- **后端**：Go `1.23+`
- **前端**：Vue 3、TypeScript、Vite、ECharts
- **数据库**：MySQL `5.7+` 或 MariaDB `10.2+`
- **部署**：Linux、systemd、Nginx 或 Caddy 反向代理

## 目录结构

```text
cmd/                    Go 可执行入口（prismmx-panel / prismmx-agent）
internal/panel/         面板后端核心代码
web/                    Vue 3 前端源码
public/                 前端构建产物
config/                 面板配置示例
database/               初始化结构、幂等迁移脚本与变更说明
deploy/systemd/         systemd 服务模板
artifacts/agent/        Linux Agent 预编译二进制产物
docs/                   发布规范、功能说明与 README 预览图（docs/images/）
storage/                运行时数据目录
```

## 生产部署

### 1. 构建前端与面板二进制

```bash
npm ci
npm run build
go build -tags release_embed -o build/panel/prismmx-panel ./cmd/prismmx-panel
```

### 2. 启动服务

```bash
./build/panel/prismmx-panel
```

默认监听 `127.0.0.1:18080`（可通过 `-port 18081` 临时覆盖端口）。首次启动无需手动创建 `config/panel.env`，浏览器打开面板即可按安装向导完成数据库初始化与管理员创建。

### 3. 配置反向代理（HTTPS）

建议通过 Nginx 或 Caddy 将公网 HTTPS 入口反代至面板监听地址。登录校验仅信任本机反向代理传递的协议头：

```nginx
proxy_set_header Host $host;
proxy_set_header X-Forwarded-Proto $scheme;
proxy_pass http://127.0.0.1:18080;
```

### 4. 最小配置示例

参考 `config/panel.env.example`：

```env
BIND_ADDR=127.0.0.1:18080
LOG_LEVEL=DEBUG
ENCRYPTION_KEY=change-this-to-a-random-secret
LOGIN_AES_SEED=change-this-to-a-random-seed

DB_HOST=127.0.0.1
DB_NAME=prismmx
DB_USER=root
DB_PASSWORD=change-me
```

如需节点 Agent、订阅链接或远端回调正常工作，请在安装向导或「综合配置」中填写公网 API 地址（例如 `https://panel.example.com/api`）。

### 5. systemd 服务模板

- `deploy/systemd/prismmx-panel.service`
- `deploy/systemd/prismmx-agent.service`

替换模板中的占位符路径后放到 `/etc/systemd/system/` 并 `systemctl daemon-reload && systemctl enable --now prismmx-panel` 即可。

## Agent 构建

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o artifacts/agent/prismmx-agent-linux-amd64 ./cmd/prismmx-agent
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o artifacts/agent/prismmx-agent-linux-arm64 ./cmd/prismmx-agent
```

首次安装节点需要可用的 SSH 连接，面板会通过 SSH 完成初始安装、配置写入与 Agent 引导；后续日常运维优先通过 Agent 通道执行。

## 开发指南

建议前后端分离启动：

```bash
# 后端（使用 8080 端口，与 Vite 默认代理一致）
go run ./cmd/prismmx-panel -port 8080

# 前端
npm ci
npm run dev
```

如果后端监听在其他地址，可通过环境变量覆盖代理目标：

```bash
VITE_API_TARGET=http://127.0.0.1:18080 npm run dev
```

## 安全与更新

### 安全建议

- 生产环境必须将 `ENCRYPTION_KEY` 与 `LOGIN_AES_SEED` 替换为随机值
- 仅通过 HTTPS 反向代理对外暴露面板入口，不要直接开放后端监听端口
- 节点 SSH 私钥建议通过面板上传管理，避免手动填写服务器本地路径

### 版本更新

- 正式版本通过 GitHub Releases 发布预构建运行包 `prismmx-release.tar.gz`
- 面板支持检查并在线更新包含运行包的正式版本

## 许可证

本项目采用 [GNU AGPL v3.0](LICENSE) 许可证。
