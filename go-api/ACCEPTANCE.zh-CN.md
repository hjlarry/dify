# Dify 1.21.1 Go 后端验收记录

验证基线为 `langgenius/dify@59bbccaa06b23ffe56217a00dce158bc640de818` 和 Graphon 0.10.0。最后一轮新装和升级使用本分支 `b6420d832db` 的 Go API、worker 和配套 Web。新装和从数据库副本升级都跑过，结果适用于下述测试环境。生产切换仍需核对本地数据、在途任务和所用外部服务。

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

## 实际验证

### 运行环境与用户流程

在隔离的 Linux/arm64 容器中分别运行由干净源码构建的 API、worker 和 Web，连接 PostgreSQL 16、Redis 7、Qdrant、Plugin Daemon 0.6.17 和签名的 Ollama 插件。模型用本地可重复的响应。另用 Compose 2.39.4 验证配置渲染，32 项部署配置测试通过。干净目录中的 `./init-env` 创建了三个权限为 `0600` 的配置文件，再次执行会拒绝覆盖它们。此机没有可用的 Docker daemon，容器由 Apple Container 启动，未实跑完整的 `docker compose up`。

| 验收内容 | 观察结果 |
| --- | --- |
| 空库安装 | Web 创建账号并登录，选工作区，安装签名插件，设置模型，编辑并发布工作流，创建密钥。用独立客户端检查 SSE 和运行历史。重启后同一密钥可用，两次各记录 7 个测试 token。 |
| 存量应用与人工审批 | 在原版通过 Service API 运行工作流，让它停在审批节点，随后在同一应用发布另一个版本。迁移检查先识别 1 条旧暂停，两次导入分别接管 1 条、0 条。用旧任务 ID 重连，使用原表单凭证审批后返回 `approve`，重复提交及重启后重试均为 412。数据库只有一条已提交表单，旧版本没有调用模型，新版本两次调用各记录 7 个 token。 |
| 旧版知识库 | 经济和高质量模式分别验证上传、预览、索引、API 与工作流召回、编辑后引用和删除。升级副本中，worker 接管等待的文档。两份文档都能用旧数据集密钥检索，保留原有文档和分段 ID。 |
| 任务与重启 | 用原版 Kombu 向隔离的 Redis 写入 4 条消息。排队和领取未确认两个阶段都拒绝切换，确认后复查通过。另测过 worker 单独接管索引、断线重连、重复投递、并发停止与恢复、拒绝跨工作区访问和用量结算。 |
| 现有 Web | 浏览器主套件 86/86 个场景、938 个步骤通过。预置模型和工具套件 23/23 个场景、281 个步骤通过。插件安装阶段出现过 502。补齐下载重试后，主套件用空缓存和新库复跑通过。该套件未包含云目录、外部模型、外部工具和专项无障碍扫描。 |

### 后端与 Graphon

从仓库根目录执行 `make test-all`，或从 `go-api/` 执行 `make verify-slice SLICE=S14`。本次使用 Go 1.25.4、uv、PostgreSQL 服务端工具、Redis 和 `golangci-lint` 2.8.0。`make lint` 在安装完整检查器时通过，未安装时会回退到 `go vet` 和架构检查。具体见[验证说明](README.md#verification)。本次 S14 及依赖检查通过。完整静态检查报告 0 个问题。80 个 Go 测试包在关闭测试缓存并启用竞态检测后通过，27 个健康检查和接口对照用例也全部通过。按 CI 的方式合并 Go 测试进程与独立命令进程的数据，语句覆盖率为 69.1%。浏览器和外部服务测试需单独运行。

在 `go-api/` 下可单独复跑以下检查。前两条分别对照引擎行为、通过 HTTP 调用已发布的 Workflow 和 Chatflow。第三条检查路由、后台任务和部署。最后一条核对 KnowledgeFS 的锁定接口，不需要启动外部服务。

```sh
go test -race -count=1 -timeout=30m ./internal/workflow/parity
go test -race -count=1 -timeout=30m -run '^Test(Workflow|Chatflow)GraphonBranch$' ./internal/workflow ./internal/conversation
go test -race -count=1 -timeout=30m -run '^Test(RetainedSurfaceCoverage|WorkerReconciliation|FreshStartAndUpgrade|GoOnlyDeployment|PublishedAppJourney|LegacyKnowledgeJourney)$' ./internal/acceptance
go test -count=1 ./knowledge-fs-contract
```

- **接口**　[1.21.1 清单](internal/acceptance/testdata/surface/routes.tsv)共 1,754 个方法与路径组合。对保留的 1,359 个组合分别在 Community、Cloud、Enterprise 配置下发出探测请求，并核对 154 个 OpenAPI 目录操作。探测能发现未注册的路由、错误的方法和异常响应，无法证明每个接口的全部业务分支。
- **后台任务**　[任务清单](internal/acceptance/testdata/surface/workers.tsv)共 141 项，110 项由 Go worker 处理，2 项交给外部 KnowledgeFS 执行，3 项内联写入，1 项在进程内执行，4 项只需在切换前排空，21 项移除或暂缓。[调度清单](internal/acceptance/testdata/surface/schedules.tsv)共 55 项，分别有 30 项归 Go worker、21 项归外部执行器、4 项排除。原有 79 个可直接执行的维护命令保留 78 个，排除了随旧应用模式移除的专用插件安装命令。详见[维护命令核对](internal/acceptance/reference/README.md#maintenance-commands)。
- **工作流**　API 与 worker 使用同一套进程内 Go 引擎。Graphon 0.10.0 的 59 个对照样本全部核对，覆盖 6 个编译拒绝、45 个执行路径、4 个中止边界和 4 个暂停恢复样本。四个中止样本中，Go 都少执行一次旧引擎在中止后仍然发起的调用。旧引擎没有将这次调用计为执行步骤。恢复旧格式的暂停记录时，Go 避免重发已发送的文本前缀。见[差异说明](internal/workflow/parity/README.md)。
- **性能**　[引擎基准](benchmarks/graphon/README.md)中，五类工作负载各自运行两套引擎，每组预热 20 次、采样 500 次。[记录的 5,000 次采样](benchmarks/graphon/results.json)没有失败。测量不含模型、网络和数据库时间，无法推导线上请求延迟。

仓库的 OpenSpec 严格格式校验通过 48 项。`python3 scripts/check_openspec_coverage.py --report` 按测试标记统计了 11 个已登记能力的 739 个场景，其中 422 个已覆盖、184 个部分覆盖、133 个未覆盖，包含 Web 和外部服务负责的场景，例如授权页的工作区切换和 Enterprise 写入账号时的地址规范化。该统计反映测试覆盖范围，不能据此推断功能通过率。

### 可选的 KnowledgeFS 执行器

在本次独立 PostgreSQL 数据库上，先启用 `vector` 扩展再运行 KnowledgeFS 迁移。生产模式的外部执行器还需要与外部服务一致的文档编译、持久删除和密钥配置，见[配置及联调命令](README.md#optional-knowledgefs-background-jobs)。这些前提仅适用于本次验证的外部服务部署。

单独用锁定版本的 Node 执行器做了三轮空队列测试。每轮顺序执行文档调度、删除调度、来源调度和再次文档调度。四次调用使用同一进程，单次任务结束后可继续使用，队列退出后进程被回收。

## 上线前仍要核对的部分

| 范围 | 已知限制与验证边界 |
| --- | --- |
| KnowledgeFS | 使用[锁定版本](knowledge-fs-contract.lock.json) `3d3d05b9` 的独立 TypeScript 服务、PostgreSQL 和 Elasticsearch 验证了 worker、导入、切换和分段游标。21 项外部操作中有 18 项在这套配置上成功，`fts.backfill`、`source.legacy-sync` 和 `upload.cleanup` 需要额外开关或条件。已写入的上传会话换授权重复创建时可能返回 409。失败查询入库在该版本遇到 PostgreSQL 参数类型冲突，相关请求返回 503。启用前应按[外部服务联调说明](README.md#optional-knowledgefs-background-jobs)检查实际部署版本。 |
| 创作者平台 | 接收端 `419d630` 要求压缩包中含 `manifest.json`，而 1.21.1 和 Go 导出的是 `manifest.yaml`。该接收端会拒绝两种导出。确认接收端支持现有格式后再启用发布。 |
| 沙箱 | ARM64 上的 `langgenius/dify-sandbox:0.2.15` 通过了普通代码与模板流程。禁网 Python 请求返回 `operation not permitted`，会影响邮件的 Jinja 替换、生成模板的语法检查、生成 Python 节点的签名解析。三处均保留禁网要求。在使用这些能力前要用目标环境实测，健康检查无法验证它们。 |
| 可访问性 | 独立的 WCAG A/AA 扫描中 42 项通过 29 项，失败 13 项。用原版 Web 和本分支 Web 连接同一 Go API 后复测，失败场景和规则相同，涉及可访问名称、对比度和点击目标尺寸。保留原界面样式。 |
| 商业服务与云厂商 | Cloud 和 Enterprise 使用隔离服务及协议测试，未以生产账户实际扣费。Cloud 的不同套餐共享执行池。对象存储、向量库、邮件、遥测和第三方模型中，有些只通过本地实例、模拟服务或 SDK 夹具验证。部署前需在实际租户和区域核对权限、访问策略、限流、真实计费和投递。 |

知识库 MCP 的 `browse` 路径按 1.21.1 实际行为限制在 `/knowledge` 下。[产品规格](../openspec/specs/knowledge-agent-access/spec.md)还列出了 `/sources` 和 `/evidence`，固定版本的接口会拒绝这两个根路径。

本地实测覆盖了多种独立向量库，详见[向量迁移与复验](README.md#migrate-legacy-knowledge-vectors)。尚未用真实云租户验证的服务包括 Relyt、Upstash、Vastbase、Hologres、AnalyticDB、阿里云 RDS、MyScale、ClickZetta、华为云 CSS、Lindorm、TableStore、百度、VikingDB 和腾讯云。云对象存储也需要在目标环境复验，尤其要确认独占写入、权限和签名下载链接的行为。

以上为本地验收。旧服务可从固定版本单独导出，用于[重建对照数据](README.md#reproduce-the-1211-reference)。
