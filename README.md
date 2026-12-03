# MyOTA —— 车联网 OTA 灰度发布平台

一个模拟车联网 OTA（Over-The-Air）升级的完整示例项目，覆盖从**应用开发**到**部署**、**灰度发布**、**可观测性**、**告警**、**混沌演练**的完整链路。

> 技术栈：Go · Kubernetes · MySQL · Helm · Prometheus · Grafana · Alertmanager

---

## 一、为什么做这个项目

汽车 OTA 升级的核心难点不是"怎么传文件"，而是**怎么安全地分批推送、出问题时能立刻停下**。

一次错误的版本推给 100 万台车，可能导致大面积车辆无法启动。所以真实的车企 OTA 必须有：

- **灰度分批**：1% → 5% → 10% → 50% → 100%
- **失败率熔断**：某批次失败率超标就自动暂停
- **可观测性**：实时知道升级成功率
- **告警**：出问题主动通知，而不是等人发现

本项目用最小的实现，把这些能力都跑通一遍。

---

## 二、架构

```
                    ┌──────────────────────┐
   车端模拟器 ──────▶│   ota-server (API)    │──────▶ MySQL
  （1000 台车）      │   Go + database/sql   │        （任务数据）
                    └──────────┬───────────┘
                               │ /metrics
                               ▼
                    ┌──────────────────────┐
                    │     Prometheus       │
                    │  （SD 自动发现 Pod）   │
                    └──────────┬───────────┘
                               │
                ┌──────────────┼──────────────┐
                ▼                             ▼
        ┌──────────────┐            ┌──────────────┐
        │   Grafana    │            │  Alertmanager│
        │  （看板）     │            │  （告警通知）  │
        └──────────────┘            └──────────────┘

                    ┌──────────────────────┐
   ┌───────────┐    │  ota-controller      │
   │  灰度控制器 │───▶  （直接读 MySQL 判断） │
   └───────────┘    └──────────────────────┘
```

---

## 三、核心功能

| 组件 | 功能 |
|---|---|
| **ota-server** | 任务创建、进度上报、状态查询、健康检查、Prometheus 指标 |
| **ota-simulator** | 模拟 N 台车并发上报升级结果（可配置失败率） |
| **ota-controller** | 按批次推进发布，失败率超阈值自动熔断暂停 |

### API 一览

| 方法 | 路径 | 说明 |
|---|---|---|
| `POST` | `/api/v1/tasks` | 创建升级任务 |
| `GET` | `/api/v1/tasks` | 列出所有任务 |
| `GET` | `/api/v1/tasks/{id}` | 查询任务详情 |
| `POST` | `/api/v1/tasks/{id}/progress` | 上报升级进度 |
| `GET` | `/healthz` | 存活探针（不查依赖） |
| `GET` | `/readyz` | 就绪探针（检查数据库） |
| `GET` | `/metrics` | Prometheus 指标 |

---

## 四、关键设计

### 1. 无状态服务设计

应用本身不保存业务数据，所有状态在 MySQL：

```
Pod A ─┐
       ├──▶ MySQL（共享数据）
Pod B ─┘
```

**效果**：多副本查询结果一致，Pod 任意重建数据不丢。

### 2. 探针分离（避免依赖倒灌）

| 端点 | 检查内容 | 失败后果 |
|---|---|---|
| `/healthz` | 进程是否存活 | 重启容器 |
| `/readyz` | 数据库是否可连 | **仅摘流量，不重启** |

**为什么拆开**：如果 liveness 也查数据库，MySQL 抖动会导致全体 Pod 重启，形成雪崩。

实测：健康检查 3µs，就绪检查 100µs。

### 3. 灰度发布与熔断

```
批次：10% → 30% → 50% → 100%
每批完成后计算失败率
  ├── ≤ 5%  → 进入下一批
  └── > 5%  → 更新任务为 paused，终止发布
```

实测：失败率 2% 时四批全部通过；失败率 30% 时第一批即熔断，只影响 11 台车。

### 4. 监控端点抗死

`/metrics` 在数据库不可用时**仍返回 200**，只把 `db_up` 置为 0：

```go
dbUp := 0
if db.Ping() == nil { dbUp = 1 }
fmt.Fprintf(w, "myota_db_up %d\n", dbUp)   // 永远输出
```

**原因**：监控端点必须比被监控的系统活得更久，否则依赖一挂，监控就瞎了。

### 5. 指标从数据源聚合

多副本服务如果在代码里埋点，每个 Pod 的计数器各自独立，聚合结果不准确。

本项目从 MySQL 聚合：

```sql
SELECT status, COUNT(*) FROM tasks GROUP BY status
```

保证任何 Pod 返回的指标都一致。

---

## 五、快速开始

### 前置条件

- k3d / kind / 任意 K8s 集群（1 master + 2 agent）
- Docker
- Helm 3
- kubectl

### 1. 部署数据库

```bash
kubectl apply -f mysql.yaml
kubectl get pods -l app=mysql -w   # 等 mysql-0 Ready
```

### 2. 构建并导入应用镜像

```bash
docker build -t myota-server:v0.4.0 .
k3d image import myota-server:v0.4.0 -c myota
```

### 3. 用 Helm 部署应用

```bash
helm install myota ./chart
kubectl get pods -l app=myota
```

### 4. 部署监控

```bash
docker pull prom/prometheus:v2.51.0
docker pull grafana/grafana:10.4.0
k3d image import prom/prometheus:v2.51.0 grafana/grafana:10.4.0 -c myota

kubectl apply -f monitoring.yaml
kubectl apply -f prometheus-config.yaml
kubectl apply -f alertmanager.yaml

kubectl get pods -l 'app in (prometheus,grafana,alertmanager)'
```

### 5. 访问

```bash
kubectl port-forward svc/grafana 3000:3000       # 看板：http://localhost:3000
kubectl port-forward svc/prometheus 9090:9090    # Prometheus
kubectl port-forward svc/alertmanager 9093:9093  # Alertmanager
```

### 6. 跑一次灰度发布

```bash
# 启动模拟器（失败率 2%）
kubectl run sim --restart=Never --image=myota-tools:v1 -- \
  sh -c "FAIL_RATE=0.02 VEHICLES=100 REPORT_WINDOW_SECONDS=20 simulator"

# 拿到任务 ID
sleep 4
TASK_ID=$(kubectl logs sim | grep -oE 'task-[0-9]+' | head -1)

# 启动控制器
kubectl run ctrl --restart=Never --image=myota-tools:v1 -- \
  sh -c "TASK_ID=$TASK_ID MAX_FAIL_RATE=0.05 controller"

kubectl logs -f ctrl
```

**期望输出**：

```
批次 10% 完成：done=10 success=10 failed=0 失败率=0.0%
批次 10% 通过，进入下一批
批次 30% 完成：done=32 success=31 failed=1 失败率=3.1%
...
所有批次完成，发布成功
```

---

## 六、演练与验证

### 混沌演练：数据库故障

```bash
kubectl scale statefulset mysql --replicas=0
sleep 75

# 观察告警
curl -s localhost:9090/api/v1/rules | jq '.data.groups[].rules[] | {name, state}'
```

**期望**：

```json
{"name": "MyotaDatabaseDown", "state": "firing"}
{"name": "MyotaTargetDown", "state": "inactive"}
```

**同时观察**：

- `kubectl get pods -l app=myota`：Pod 变 `0/1`，但 **RESTARTS 不增长**
- `kubectl get endpoints myota-server-svc`：后端被清空（流量摘除）

恢复：

```bash
kubectl scale statefulset mysql --replicas=1
```

60 秒后告警自动回到 `inactive`。

---

## 七、踩过的坑（面试素材）

### 1. `exec: "/app": is a directory`

**原因**：`WORKDIR /app` 创建了目录，`COPY file /app` 把文件复制进了目录，变成 `/app/app`。

**修复**：`COPY` 的目标写完整文件名（`/usr/local/bin/myota-server`）。

### 2. `MYSQL_DATABASE` 环境变量不生效

**原因**：该变量只在数据目录为空时执行初始化。PVC 里有旧数据时会跳过。

**修复**：手动建库，或用 initContainer 管理 schema。

### 3. `go build main.go` 不编译其他文件

**现象**：`undefined: handleMetrics`。

**原因**：`go build main.go` 只编译单个文件。

**修复**：`go build .`（编译整个 package）。

### 4. 指标消失导致告警永不触发

**现象**：MySQL 挂了，`myota_db_up` 指标消失（不是变 0），告警规则 `myota_db_up == 0` 永远匹配不到。

**原因**：`/metrics` 在数据库查询失败时返回 500，Prometheus 抓不到任何指标。

**修复**：
- 监控端点容错（永远返回 200，`db_up` 永远输出）
- 规则加兜底：`absent(myota_db_up) or myota_db_up == 0`

### 5. 状态机终态被覆盖

**现象**：控制器把任务置为 `paused` 后，车端继续上报，服务端把状态改回 `completed`。

**修复**：SQL 用 CASE 保护终态：

```sql
UPDATE tasks SET status = CASE
  WHEN status = 'paused' THEN 'paused'
  WHEN success+failed >= total THEN 'completed'
  ELSE 'upgrading'
END WHERE id=?
```

### 6. Service 摘流量 ≠ 指标抓不到

**现象**：DB 挂了后通过 Service 访问 `/metrics` 返回 000。

**原因**：Pod 变 NotReady 后从 Service 摘除。

**关键**：Prometheus 用 `kubernetes_sd_configs` 直接抓 **Pod IP**，不是 Service —— 所以监控不受影响。

---

## 八、目录结构

```
myota/
├── main.go                  # API 服务
├── metrics.go               # Prometheus 指标
├── go.mod
├── Dockerfile               # 服务端镜像（多阶段构建）
├── Dockerfile.tools         # 模拟器 + 控制器镜像
├── cmd/
│   ├── simulator/main.go    # 车端模拟器
│   └── controller/main.go   # 灰度控制器
├── chart/                   # Helm Chart
│   ├── Chart.yaml
│   ├── values.yaml
│   └── templates/
│       ├── deployment.yaml
│       └── service.yaml
├── mysql.yaml               # MySQL（StatefulSet + PVC + Secret）
├── monitoring.yaml          # Prometheus + Grafana
├── prometheus-config.yaml   # 抓取配置 + 告警规则
├── alertmanager.yaml        # 告警路由
└── dashboard.yaml           # Grafana 看板（声明式）
```

---

## 九、后续改进方向

| 方向 | 说明 |
|---|---|
| **真实通知渠道** | 接钉钉/企业微信 webhook |
| **告警抑制** | 数据库故障时抑制下游症状告警 |
| **持久化 Prometheus** | 目前无 PVC，重启丢历史数据 |
| **GitOps** | 用 Argo CD 管理所有 YAML |
| **多副本数据库** | MySQL 主从 + 读写分离 |
| **混沌自动化** | 用 Chaos Mesh 定期注入故障 |

---

## 十、验证过的数据

| 指标 | 数值 |
|---|---|
| 镜像大小 | 24.2MB（多阶段构建，单阶段 300MB+） |
| 模拟并发 | 1000 台车，并发 20 |
| 灰度批次 | 10% / 30% / 50% / 100% |
| 熔断阈值 | 失败率 > 5% |
| 实测熔断 | 失败率 30% 时第一批即暂停，影响 11 台 |
| 告警延迟 | 抓取 15s + for 30s ≈ 45–60s |
| 数据持久化 | Pod 重建、StatefulSet 重建后数据不丢 |
