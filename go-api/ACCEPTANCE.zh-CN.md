# Dify 1.21.1 Go 后端验收记录

验证基线为 `langgenius/dify@59bbccaa06b23ffe56217a00dce158bc640de818` 和 Graphon 0.10.0。下文单后端容器新装和升级使用本分支 `b6420d832db` 的 Go API、worker 和配套 Web。新装和从数据库副本升级都跑过，结果适用于下述测试环境。生产切换仍需核对本地数据、在途任务和所用外部服务。

## 先启动一套新环境

准备好 Docker、Compose 2.35 及以上版本、OpenSSL 和镜像仓库访问权限，在干净的仓库根目录执行下列命令。已有数据请直接阅读[升级步骤](../docker/README.md#upgrade-from-1211)。

```sh
cd docker
./init-env
docker compose config --quiet
docker compose up -d --build
docker compose ps --all
docker compose exec -T api wget -qO- http://127.0.0.1:5001/readyz
```

确认 `init_permissions` 和 `migrate` 均以 0 退出，API 就绪后打开 [安装页](http://localhost/install)。备份新生成的 `.env`、`envs/core-services/api-worker.env`、`envs/core-services/dify-agent.env` 和数据卷。安装完成后还需要配置模型插件、凭据和默认模型。

- Go 主服务提供 HTTP、SSE 和工作流执行。Worker 从 PostgreSQL 领取任务并轮询调度，Redis 保存临时状态。部署不依赖原 Python 主 API、Celery、独立 Graphon 服务或转发到旧服务的代理。
- 现有 Web 仍是前端。访客状态检查改用 `/api/passport/status`，发布时要一起重建 Web 和 API。独立 Agent 后端、插件守护进程和沙箱保留各自的运行时。需要新 Agent 时使用上面的完整部署，[`go-api/compose.yaml`](compose.yaml) 适合精简验收。
- 主库为 PostgreSQL。旧版知识库的解析、索引、召回和维护由 Go 负责。KnowledgeFS 保持独立部署，按[锁定的接口](knowledge-fs-contract/README.md)接入。移除及暂缓的能力以[范围清单](spec/FORBIDDEN_SCOPE.yaml)为准，人工输入保留 v1。

## 在 1.21.1 副本上切换

先按[迁移前提](migrations/README.md)和[切换与回滚手册](README.md#rehearse-an-upgrade-and-rollback)演练。保留原来的签名密钥、密码 pepper、租户密钥、对象存储、插件数据和向量索引。不能用新安装的密钥覆盖旧密钥。

1. 暂停写入和调度，保留可恢复的原环境及一致备份。核对原 broker、Redis 数据库、键前缀和队列配置，排空排队、已领取和未确认的任务。
2. 在副本上显式执行迁移的 `upgrade` 和 `check`。保持 API 与常驻 worker 停止，先检查暂停的工作流，再导入并复查。逐条处理尚未接管的暂停记录和未结束的运行。
3. 只向隔离的验收环境放行。用旧账号、旧密钥和旧文件复跑[浏览器与升级验收](internal/acceptance/web/README.md#upgrade-a-populated-copy)，重启后再次验证。核对数据库中等待接管的索引任务和外部副作用。
4. 回滚前停止新写入，核对 Go 已接收的请求、队列、计费及第三方调用，再恢复配套快照或切回保留的旧环境。直接替换镜像无法撤销已产生的数据和外部操作。

## 按工作区灰度上线

需要逐批切换时，先看[双后端部署和回切手册](../docker/dual-backend.md)。这条路径要求完整的 1.21.1 数据库副本（Alembic `2c85aed4013a`）。新装 Go 空库缺少 Python 需要的表。两种部署的迁移命令不能混用。

1. 先用 `coexist` 和 `check-coexist` 验证副本。两端共享数据库、Redis、文件、插件和原密钥，Go 暂缓接管旧任务。双跑期间仅由 Python 的 Celery Beat 发起定时调度。
2. 工作区所有者或管理员在「工作区设置 → 工作区版本」切换。选项保存在 PostgreSQL，优先于百分比灰度。未手动选择的工作区按灰度比例分配。未命中灰度、无法识别工作区或路由查询失败时，新请求进入 Python。业务请求失败后不会再投递给另一端。
3. 先核对待审批数量，在原后端处理在途任务。切换不会迁移暂停的执行状态。用同一账号、同一个 API Key 和访客会话执行[跨版本验收](internal/acceptance/web/README.md#dual-workspace-switch)，同时检查另一工作区的密钥。
4. 单个工作区可切回经典版。紧急情况下在应用使用的 Redis 库将 `engine_route:kill_switch` 设为 `python`，有前缀时按部署手册补上。解除后恢复原选择。回切仅影响新请求，已经写入的数据及外部调用需另外核对。

### 2027-01-01 双后端实测

在用 1.21.1 全部迁移创建的隔离 PostgreSQL 16 数据库上，通过真实 Nginx 连接原版 Python API、Celery worker、Go API 和 worker。Web 使用本分支生产构建，通过同一网关访问两端。部署配置测试 33 项、真实 Nginx 搭配测试上游的网关测试 6 项通过。`python3 scripts/check_openspec_coverage.py` 核对了 `workspace-engine-selection` 的 12 个场景，均已关联自动化测试。未在生产环境放量。

| 验收内容 | 观察结果 |
| --- | --- |
| 工作区隔离和回切 | 使用同一账号管理两个工作区。主工作区切换两次，登录态、访客会话和已发布工作流调用正常。对照工作区的 API Key 在默认和 100% 灰度两轮分别保持走 Python 和 Go。旧设置页跨工作区写入返回 409。紧急回切和解除均生效，清除路由缓存后从 PostgreSQL 恢复选择。 |
| 待审批流程 | 在 Python 发布含人工输入 v1 的工作流。两端分别用同一个密钥发起一次运行，设置页均显示待审批数加一。取消切换，在原后端提交审批，两次执行均成功，计数均恢复。尚未处理的审批不能随流量直接转到另一端。 |
| 在途请求 | 网关测试中，先在 Go 测试上游打开 SSE，切换后发起的请求只到 Python，原流继续收到 Go 的结束事件。两个上游各收到一次请求。 |
| 新旧工作流互通 | 经典版建图，新版改提示词和模型参数，试跑显示 3 个步骤及 7 个 token。切回经典版能重新打开并运行。保存冲突返回 409，保留本地修改。签名 Ollama 插件连接本地固定响应服务，token 数量仅用于检验统计。 |
| 编辑中途切换 | 管理员切换版本后，已打开的编辑器在刷新工作区能力时会提示先保存再重新加载。断网重连后，新版保留未保存的提示词，能保存到 Python，刷新进入经典版后可读回。反向切换时，Go 能接收原画布的离页保存。仅更新图时保留单独保存的配置和会话变量，草稿版本过期仍返回 409。 |
| 工作流与对话流 | 在原编辑器从空白创建 Workflow 和 Chatflow，自动保存后发布，再切回经典版检查完整图、草稿 hash 和变量标签。Chatflow 保留 `sys.query` 和 `sys.files`。两端都能试跑从经典版复制并编辑的三步工作流。 |
| 草稿和发布版本隔离 | 在新版把输出字段从 `echo` 改成 `reply`。保存并刷新后，编辑器读到新字段，原密钥仍只返回旧字段。发布后，新版和切回后的经典版都只返回新字段。 |
| Agent 输出分支 | 两端运行同一组 Agent 编辑、输出变量和分支场景，覆盖打开节点面板、分支调整、撤销和重新加载。 |
| 旧知识库 | 使用同一个知识库密钥和同一个工作流密钥，在两端核对经济模式及 Weaviate 高质量模式的召回结果、分段 ID 和引用。Go 修改分段后，Python 能读到新内容。删除后两端均无旧结果。向量库密钥漏配时就绪检查仍成功，补齐密钥后通过重试接口恢复索引。 |
| 画布显示与交互 | 在双后端中，新版沿用 1.21.1 工作流编辑器。逻辑节点统一为 184 × 64，默认只显示图标和标题。主线、分支和合流自动排布，连线沿水平和垂直方向走。点击普通节点打开原配置面板，试跑时在原追踪面板查看输入、输出和用量。 |
| 容器与保存 | 点击迭代或循环打开子图弹窗。可在弹窗内使用原面板编辑，已用模板、变量赋值和在连线上插入节点验证容器归属。主画布拖动位置只记在当前浏览器，弹窗内的临时位置关闭后重排。普通配置编辑保留经典版坐标、视口、连线和未知字段，插入节点时在经典版预留空间。 |

### 2027-01-02 External Agents 和队列归属

本轮后端为 `3bc53a9825b5`，Web 为 `1f0508b48ab8`。共存部署复用原版 17 张 External Agents 表，增加 `go_agent_call_jobs`。新装和共存两种方式都通过了数据库校验。[双后端手册](../docker/dual-backend.md#external-agents)说明了功能开关和队列归属。

- **旧知识库**　在隔离环境停止两端 Worker，通过 Go 的 Service API 创建经济模式知识库并提交文本。确认 `go_knowledge_jobs` 出现待处理的 `ingest`，再把工作区切回 Python。只启动 Go Worker 后，文档完成索引。Celery 仍处于停止状态时，通过同一个知识库密钥检索，命中刚写入的文档。
- **浏览器**　未加测试配置的 Go 进程与经典版共用测试库。用现有 Web 按 Go → Python → Go 切换，同一个外部 Agent 的列表、概览和监控都能读取。另测了功能开关、工作区设置、已发布应用、Service API 和待审批任务恢复。[运行说明](internal/acceptance/web/README.md#dual-workspace-switch)
- **发布镜像**　在测试机用相同的 Linux amd64 镜像、隔离网络、空库和临时社区版账号验证。匿名调用 `/console/api/external-agents/capabilities` 返回 401，安装并登录后功能、能力、列表均返回 200。能力响应为 `enabled=true`、`a2a-1.0.1`、`HTTP+JSON`。未调用测试服的业务 Agent。

使用固定版本的 [External Agents 验收脚本](https://github.com/langgenius/dify/tree/59bbccaa06b23ffe56217a00dce158bc640de818/api/tests/e2e_tests/external_agents) 驱动 Go HTTP 接口和 Worker。下表统计各脚本报告的检查项，包含重复的登录和初始化步骤。合计 177 项通过。

| 范围 | 通过项 | 重点 |
| --- | ---: | --- |
| 概览、连接和角色 | 18 + 11 + 25 | 连接验证不发业务消息、凭证保护、跨工作区访问控制、取消和幂等 |
| 文件和结构化输出 | 32 + 28 | 文件数量和字节边界、签名预览、离开页面后拒绝迟到的文件、输出映射和异常分支 |
| 产品流程、DSL、容器和工作流 | 11 + 8 + 6 + 10 | 单节点调试、复制、跨工作区重绑、并行迭代、嵌套循环、暂停恢复和 Chatflow 上下文 |
| 超时和官方 SDK | 6 + 11 | 真实等待 60 秒，确认取消后才带原文件重试。与 A2A SDK 1.3.0 测试服务验证发送、流式响应和轮询 |
| 前端反馈接口 | 11 | 页面状态、引用计数、文件刷新与撤销、重试统计 |

测试时用临时 Go 构建覆盖将 A2A 出站连接限定到两个本机 HTTPS 测试服务，校验测试 CA。发布镜像从已提交源码单独构建，未包含该覆盖。工作流和前端反馈脚本等测试服务收到第一次消息后再统计新增请求，避免把异步到达的首条消息算成重复发送。前端反馈脚本跳过了裁剪范围内的 Phoenix 配置检查。保留的追踪配置、交付和重试另有 [Go 测试](internal/app/transport/external_observability_test.go)。

### 原项目 E2E 在两端的结果

在同一隔离工作区使用同一网关和同一组预置数据，两端均运行原项目的三个套件。按 Cucumber 报告逐项对照，场景名和标签集合一致。主套件覆盖登录、访客运行、试跑、首次发布、导出再导入和 Agent 配置。下表及单后端表格沿用运行器的统计口径，步骤数包含每个场景的 4 个测试钩子。

| 运行方式 | 主套件 | 预置模型、工具与知识库 | WCAG A 和 AA 自动扫描 | 去重后通过场景 |
| --- | ---: | ---: | ---: | ---: |
| 双后端中的经典版 | 86/86，938 步 | 23/23，281 步 | 42/42，462 步 | 151 |
| 双后端中的新版 | 86/86，938 步 | 23/23，281 步 | 42/42，462 步 | 151 |

[两端的运行命令](internal/acceptance/web/README.md#original-cucumber-checks-on-a-running-gateway)相同。原先依赖经典画布的 8 个场景已全部恢复，覆盖模板编辑、发布生效时机和 Agent 相关操作。另有 12 个外部模型场景、1 个 Cloud 模板目录场景仅做步骤绑定检查。模型下游使用本地固定响应，WCAG 自动扫描不能替代人工无障碍验收。同一场景跨部署重复执行，数量不累加。

## 单后端验证

### 运行环境与用户流程

在隔离的 Linux/arm64 容器中分别运行由干净源码构建的 API、worker 和 Web，连接 PostgreSQL 16、Redis 7、Qdrant、Plugin Daemon 0.6.17 和签名的 Ollama 插件。模型用本地可重复的响应。当时用 Compose 2.39.4 验证配置渲染，32 项部署配置测试通过。加入双后端检查后本轮通过 33 项。干净目录中的 `./init-env` 创建了三个权限为 `0600` 的配置文件，再次执行会拒绝覆盖它们。此机没有可用的 Docker daemon，容器由 Apple Container 启动，未实跑完整的 `docker compose up`。

| 验收内容 | 观察结果 |
| --- | --- |
| 空库安装 | Web 创建账号并登录，选工作区，安装签名插件，设置模型，编辑并发布工作流，创建密钥。用独立客户端检查 SSE 和运行历史。重启后同一密钥可用，两次各记录 7 个测试 token。 |
| 存量应用与人工审批 | 在原版通过 Service API 运行工作流，让它停在审批节点，随后在同一应用发布另一个版本。迁移检查先识别 1 条旧暂停，两次导入分别接管 1 条、0 条。用旧任务 ID 重连，使用原表单凭证审批后返回 `approve`，重复提交及重启后重试均为 412。数据库只有一条已提交表单，旧版本没有调用模型，新版本两次调用各记录 7 个 token。 |
| 旧版知识库 | 经济和高质量模式分别验证上传、预览、索引、API 与工作流召回、编辑后引用和删除。升级副本中，worker 接管等待的文档。两份文档都能用旧数据集密钥检索，保留原有文档和分段 ID。 |
| 任务与重启 | 用原版 Kombu 向隔离的 Redis 写入 4 条消息。排队和领取未确认两个阶段都拒绝切换，确认后复查通过。另测过 worker 单独接管索引、断线重连、重复投递、并发停止与恢复、拒绝跨工作区访问和用量结算。 |
| 现有 Web | 原项目 E2E 使用本分支 Web 生产构建、Go API 和 worker。插件下载曾出现 502，补齐下载重试后复跑通过。最新结果见下表。 |

### 2027-01-01 原项目端到端回归

按[仓库 E2E 说明](../e2e/AGENTS.md#commands)使用原 Cucumber 运行器，分别在已有数据和新的应用数据库、Redis、文件目录上运行。新库由运行器创建管理员。使用本机 PostgreSQL 和 Redis、独立插件进程、容器内的 Sandbox 和 Weaviate。中间件在运行前单独准备，未运行 Docker 自动重置流程。两轮结果一致。

| 测试范围 | 通过场景 | 通过步骤 |
| --- | ---: | ---: |
| Chromium 主套件 | 86/86 | 938 |
| 预置模型、工具与知识库 | 23/23 | 281 |
| 独立 WCAG A 和 AA 自动扫描 | 42/42 | 462 |
| WebKit 键盘导航复验 | 4/4 | 33 |

预置数据使用本地模型响应及测试插件。重复准备 Agent 引用工作流时会读取当前草稿 hash，遇到并发冲突会报错。WebKit 复验的是主套件中的 4 个场景。按场景去重，独立 Go 通过 151 个。原项目共 164 个场景均通过步骤绑定检查，其中 12 个需要外部模型、1 个需要 Cloud 模板目录，这 13 个未执行。以上结果不包含真实外部模型和工具调用。

### 后端与 Graphon

从仓库根目录执行 `make test-all`，或从 `go-api/` 执行 `make verify-slice SLICE=S14`。本次使用 Go 1.25.4、uv、PostgreSQL 服务端工具、Redis 和 `golangci-lint` 2.8.0。`make lint` 在安装完整检查器时通过，未安装时会回退到 `go vet` 和架构检查。具体见[验证说明](README.md#verification)。2027-01-01 使用 `GOFLAGS="-p=3 -timeout=40m" ./harness/verify_slice.sh S14` 通过 S14 及全部前置检查。81 个 Go 测试包在关闭测试缓存并启用竞态检测后通过，27 个健康检查和接口对照用例全部通过。另行执行的完整静态检查报告 0 个问题。上轮按 CI 的方式合并 Go 测试进程与独立命令进程的数据，语句覆盖率为 69.1%，本轮未重测覆盖率。浏览器和外部服务测试需单独运行。

在 `go-api/` 下可单独复跑以下检查。前两条分别对照引擎行为、通过 HTTP 调用已发布的 Workflow 和 Chatflow。第三条检查路由、后台任务和部署。最后一条核对 KnowledgeFS 的锁定接口，不需要启动外部服务。

```sh
go test -race -count=1 -timeout=30m ./internal/workflow/parity
go test -race -count=1 -timeout=30m -run '^Test(Workflow|Chatflow)GraphonBranch$' ./internal/workflow ./internal/conversation
go test -race -count=1 -timeout=30m -run '^Test(RetainedSurfaceCoverage|WorkerReconciliation|FreshStartAndUpgrade|GoOnlyDeployment|PublishedAppJourney|LegacyKnowledgeJourney)$' ./internal/acceptance
go test -count=1 ./knowledge-fs-contract
```

- **接口**　[1.21.1 清单](internal/acceptance/testdata/surface/routes.tsv)共 1,754 个方法与路径组合。对保留的 1,391 个组合分别在 Community、Cloud、Enterprise 配置下发出探测请求，并核对 154 个 OpenAPI 目录操作。探测能发现未注册的路由、错误的方法和异常响应，无法证明每个接口的全部业务分支。
- **后台任务**　[任务清单](internal/acceptance/testdata/surface/workers.tsv)共 141 项，116 项由 Go worker 处理，2 项交给外部 KnowledgeFS 执行，3 项内联写入，1 项在进程内执行，4 项只需在切换前排空，15 项移除或暂缓。[调度清单](internal/acceptance/testdata/surface/schedules.tsv)共 55 项，分别有 33 项归 Go worker、21 项归外部执行器、1 项排除。双后端并行期间，共享定时任务由 Python 统一调度，Go worker 消费自己提交的任务。原有 79 个可直接执行的维护命令保留 78 个，排除了随旧应用模式移除的专用插件安装命令。详见[维护命令核对](internal/acceptance/reference/README.md#maintenance-commands)。
- **工作流**　API 与 worker 使用同一套进程内 Go 引擎。Graphon 0.10.0 的 59 个对照样本全部核对，覆盖 6 个编译拒绝、45 个执行路径、4 个中止边界和 4 个暂停恢复样本。四个中止样本中，Go 都少执行一次旧引擎在中止后仍然发起的调用。旧引擎没有将这次调用计为执行步骤。恢复旧格式的暂停记录时，Go 避免重发已发送的文本前缀。见[差异说明](internal/workflow/parity/README.md)。
- **性能**　[引擎基准](benchmarks/graphon/README.md)中，五类工作负载各自运行两套引擎，每组预热 20 次、采样 500 次。[记录的 5,000 次采样](benchmarks/graphon/results.json)没有失败。测量不含模型、网络和数据库时间，无法推导线上请求延迟。

`openspec validate --specs --strict` 通过 49 份规格。含历史变更的 `openspec validate --all` 通过 72 项。加上 `--strict` 后有 1 项失败，`refactor-website-crawl-slice` 的 4 条需求描述超过 500 字符，在本轮起点 `d14464bc367` 可复现。

`python3 scripts/check_openspec_coverage.py --report` 按测试标记统计了 12 个已登记能力的 748 个场景，其中 431 个已覆盖、184 个部分覆盖、133 个未覆盖，包含 Web 和外部服务负责的场景，例如授权页的工作区切换和 Enterprise 写入账号时的地址规范化。该统计反映测试覆盖范围，不能据此推断功能通过率。

### 可选的 KnowledgeFS 执行器

在本次独立 PostgreSQL 数据库上，先启用 `vector` 扩展再运行 KnowledgeFS 迁移。生产模式的外部执行器还需要与外部服务一致的文档编译、持久删除和密钥配置，见[配置及联调命令](README.md#optional-knowledgefs-background-jobs)。这些前提仅适用于本次验证的外部服务部署。

单独用锁定版本的 Node 执行器做了三轮空队列测试。每轮顺序执行文档调度、删除调度、来源调度和再次文档调度。四次调用使用同一进程，单次任务结束后可继续使用，队列退出后进程被回收。

## 上线前仍要核对的部分

| 范围 | 已知限制与验证边界 |
| --- | --- |
| KnowledgeFS | 使用[锁定版本](knowledge-fs-contract.lock.json) `3d3d05b9` 的独立 TypeScript 服务、PostgreSQL 和 Elasticsearch 验证了 worker、导入、切换和分段游标。21 项外部操作中有 18 项在这套配置上成功，`fts.backfill`、`source.legacy-sync` 和 `upload.cleanup` 需要额外开关或条件。已写入的上传会话换授权重复创建时可能返回 409。失败查询入库在该版本遇到 PostgreSQL 参数类型冲突，相关请求返回 503。启用前应按[外部服务联调说明](README.md#optional-knowledgefs-background-jobs)检查实际部署版本。 |
| 创作者平台 | 接收端 `419d630` 要求压缩包中含 `manifest.json`，而 1.21.1 和 Go 导出的是 `manifest.yaml`。该接收端会拒绝两种导出。确认接收端支持现有格式后再启用发布。 |
| 沙箱 | ARM64 上的 `langgenius/dify-sandbox:0.2.15` 通过了普通代码与模板流程。禁网 Python 请求返回 `operation not permitted`，会影响邮件的 Jinja 替换、生成模板的语法检查、生成 Python 节点的签名解析。三处均保留禁网要求。在使用这些能力前要用目标环境实测，健康检查无法验证它们。 |
| 可访问性 | 修正搜索及资源卡片的可访问名称、浅色背景下的文字对比度，并在弹窗完全显示后测量。原先失败的 13 个场景本轮均通过。自动扫描仍有需要人工核对的项目，包括隐藏区域的焦点、对比度和名称。完整的键盘、读屏及 WCAG 符合性需人工验证。 |
| 商业服务与云厂商 | Cloud 和 Enterprise 使用隔离服务及协议测试，未以生产账户实际扣费。Cloud 的不同套餐共享执行池。对象存储、向量库、邮件、遥测和第三方模型中，有些只通过本地实例、模拟服务或 SDK 夹具验证。部署前需在实际租户和区域核对权限、访问策略、限流、真实计费和投递。 |

知识库 MCP 的 `browse` 路径按 1.21.1 实际行为限制在 `/knowledge` 下。[产品规格](../openspec/specs/knowledge-agent-access/spec.md)还列出了 `/sources` 和 `/evidence`，固定版本的接口会拒绝这两个根路径。

本地实测覆盖了多种独立向量库，详见[向量迁移与复验](README.md#migrate-legacy-knowledge-vectors)。尚未用真实云租户验证的服务包括 Relyt、Upstash、Vastbase、Hologres、AnalyticDB、阿里云 RDS、MyScale、ClickZetta、华为云 CSS、Lindorm、TableStore、百度、VikingDB 和腾讯云。云对象存储也需要在目标环境复验，尤其要确认独占写入、权限和签名下载链接的行为。

以上为本地验收。旧服务可从固定版本单独导出，用于[重建对照数据](README.md#reproduce-the-1211-reference)。
