# transformer-service 部署说明

形态镜像 `model-surge-relay` / `model-surge-upstream`：Go 后端 + PostgreSQL 16 +
docker-compose（外部命名卷）。**无 Redis**：sibling 的 Redis 服务运行态缓存/冷却，
transformer 内核无运行态协调状态，诊断直写 PG；不引入无用组件。
**无转发面**：服务只承担管理/诊断面与 dry-run 转换预览，不执行任何上游 HTTP，
不拥有调度、凭据与 committed 决策（设计文档 §1.3/§3）。

## 端口

| 组件 | 容器端口 | 宿主映射 | 用途 |
|---|---|---|---|
| backend | 12348 | 127.0.0.1:12348 | 管理/诊断面（admin key 鉴权；/healthz 除外） |
| postgres | 5432 | 127.0.0.1:5434 | 仅本机运维/测试接入 |

管理端 mst_admin 为 Flutter 桌面应用，不由 backend 托管静态资源（镜像 sibling）。

## 外部卷（compose 不会自动创建）

```bash
docker volume create model-surge-transformer-pgsql-config
docker volume create model-surge-transformer-pgsql-data
```

未创建时 compose 报 external volume 不存在；先执行上述命令再 up。

## 启动

```bash
export MST_ADMIN_KEY=$(openssl rand -hex 24)   # 或自选强密钥；缺失则 backend 启动即失败
export MST_PG_PASSWORD=mst                     # 可选，默认 mst
docker compose up -d --build
docker compose ps                              # 等 postgres/backend healthy
curl -s http://127.0.0.1:12348/healthz
```

环境变量：`MST_ADMIN_KEY`（必填）、`MST_PG_DSN`（compose 内自动生成）、
`MST_LISTEN`（默认 :12348）、`MST_DRYRUN_MAX_BODY`（默认 4MiB）、
`MST_MATRIX_TIMEOUT`（默认 120s）、`MST_DIAG_BATCH`/`MST_DIAG_FLUSH_EVERY`。

## 管理端连接

mst_admin 设置页填 base URL `http://127.0.0.1:12348` 与 admin key（默认掩码显示，
眼睛切换揭示）。密钥只存本机 shared_preferences。

## e2e 与真实 PG 测试

```bash
MST_ADMIN_KEY=e2e-key docker compose up -d --build
curl -s -H "X-Admin-Key: e2e-key" http://127.0.0.1:12348/admin/protocols
cd backend && TEST_PG_DSN=postgres://mst:mst@127.0.0.1:5434/mst?sslmode=disable \
  GOTOOLCHAIN=go1.25.5 GOPROXY=https://goproxy.cn,direct go test ./store -count=1 -v
```

store 包测试在无 `TEST_PG_DSN` 时跳过；跳过不算验证，e2e 必须真跑。

## dry-run 不拨号声明

`POST /admin/dryrun` 全程纯内存转换：解码→克隆→编码→wire 参数→可选上游样本
（`upstream_body`/`upstream_sse` 由调用方粘贴）解码→聚合。adminapi 与内核均不
构造上游 HTTP 客户端；adminapi 测试以必失败 transport 证明零拨号。