# GitHub Actions → Vultr 自动部署（历史记录）

> 仅保留供东京旧环境维护。当前正式发布请使用[首尔发布流程](SEOUL_GITHUB_ACTIONS.md)，禁止将下列东京参数用于首尔。

`main` 是唯一正式集成及生产发布分支。所有改动先通过 Pull Request 合并到 `main`，再由 GitHub Actions 执行版本校验、CI、GHCR 镜像构建和 Vultr 部署。生产只部署 `ghcr.io/domenlee/sub2api:<main 完整提交 SHA>`，不使用 `latest` 部署，也不从 `custom-ui` 发布。

禁止使用本机二进制、工作区打包、SCP 覆盖应用或服务器现场源码构建代替 GitHub 构建部署。`workflow_dispatch` 手动重跑也必须选择 `main`。服务器部署入口再次检查 GitHub 远端 main 最新 SHA，不接受其他分支或已过期的发布提交。

## 版本规范

- `backend/cmd/server/VERSION` 保存标准稳定版本，例如 `0.2.18`；页面展示为 `v0.2.18`。
- 版本必须与本次升级的上游稳定 Release 一致。上游 tag 对应源码的 VERSION 可能滞后一版，合并后应显式校正，不能只依赖构建 checkout 恰好落在 tag 上。
- GitHub 在构建前验证版本只包含 `X.Y.Z`，显式注入 Docker build args `VERSION`、`COMMIT`、`DATE`。
- 功能名、时间戳、分支名、构建号及提交 SHA 不得追加到展示版本；追踪信息保存在独立构建字段与 OCI 标签中。
- `deploy/check-production-release.sh` 和对应测试负责拒绝非 main 来源、版本后缀、标签版本冲突及 checkout SHA 不一致。

## GitHub 仓库配置

仓库 Variables：

| 名称 | 当前值 |
| --- | --- |
| `VULTR_HOST` | `45.77.27.100` |
| `VULTR_PORT` | `22` |
| `VULTR_USER` | `sub2api-deploy` |

仓库 Secrets：

- `VULTR_SSH_PRIVATE_KEY`：专用 Ed25519 部署私钥。
- `VULTR_SSH_KNOWN_HOSTS`：通过现有可信管理连接取得的服务器公钥，格式为 `45.77.27.100 ssh-ed25519 <服务器公钥>`。使用严格主机校验，不在每次部署时临时信任 `ssh-keyscan` 的结果。

私钥仅在 Runner 临时目录中落盘，权限由 `umask 077` 限制；作业结束时删除临时凭据。应用 JWT、TOTP、数据库和 Redis 密钥继续保留在 Vultr 的生产配置中。

## Vultr 部署入口

- 运维目录：`/opt/sub2api`，实际指向 `/opt/sub2api-trial`。
- 生产配置：`compose.production.json`，保留迁移后的数据库、挂载、网络及密钥。
- 专用系统账号：`sub2api-deploy`，无 Docker 组权限。
- SSH 强制命令：`/usr/local/bin/sub2api-deploy-command`，来自 `deploy/vultr-ssh-command.sh`。
- root 部署脚本：`/usr/local/sbin/sub2api-vultr-deploy`，来自 `deploy/vultr-ssh-deploy.sh`。
- 零停机控制器：`/usr/local/lib/sub2api/vultr_rollout.py`；`sub2api-rollout.timer` 每 30 秒恢复路由并检查排空。
- 公钥通过 `restrict,command="/usr/local/bin/sub2api-deploy-command"` 禁止交互终端、端口转发及任意远程命令。
- sudo 仅允许执行上述 root 部署脚本；它只接受本仓库镜像和完整提交 SHA。

服务器脚本由管理员安装，工作流不从 SSH 输入或远程 URL 下载并执行任意脚本。修改部署脚本时，需要同时更新服务器上的对应文件；修改应用代码无需此操作。

## 零停机入口

`deploy/install-vultr-zero-downtime-guard.sh` 独立安装发布守卫，安装前备份旧脚本、NAT 规则和已有状态。安装本身不部署应用，不重载 Caddy，不修改业务开关。首字统计的 `semantic` 设置保持原样。

网络前提：加载 `br_netfilter` 并开启桥接包的 iptables 处理；仅生产出口桥启用 `route_localnet`，配合限定目标端口／原始目的地址的 SNAT。安装保存原值，`guard-backups/<时间>/ROLLBACK_INFRA.sh` 可在尚未应用切流时恢复原守卫、原网络参数并移除专用 NAT 链。已有应用切流时须先回切并排空，再卸载基础设施；不能直接覆盖旧脚本绕过状态。

```sh
sudo bash deploy/install-vultr-zero-downtime-guard.sh
sudo python3 /usr/local/lib/sub2api/vultr_rollout.py status
systemctl status sub2api-rollout.timer
```

当前版本采用保留入口实例的双实例方式：原 `sub2api` 容器保留固定地址、Docker DNS 别名、回环端口和计划账号测试任务，同时作为回退实例。它不会被排空逻辑自动停止；候选应用使用独立 Compose 项目、容器名和两个网络 IP，不发布端口，不共享 `sub2api` 别名。通常保留入口实例 + 当前应用；切换窗口内最多再保留一个待排空候选。

`compose.production.json` 保持为入口实例及共享基础服务的配置来源，不改写为不同服务名的候选配置。真实 active 应用以 `/opt/sub2api/zero-downtime.json` 为准；每次候选的可重建 Compose 位于备份目录的 `candidate.json`。禁止用 `docker compose up sub2api` 替代该发布控制器。

### 发布步骤

1. 核验目标为远端 main 最新 SHA，并持有独占发布锁。已有待排空连接时拒绝启动第三个候选；对相同已上线 SHA 重试返回成功。
2. 拒绝与保留入口实例存在数据库迁移目录差异的版本。这条路径只用于相同数据库结构的发布；涉及迁移的上游升级须另行审核兼容性和入口实例更新，不能直接解除检查。
3. 拉取 GitHub 构建的完整 SHA 镜像，核验版本、revision，以及 `org.sub2api.rollout.candidate=1`。此标签表示镜像实现了默认关闭的 `DEPLOYMENT_CANDIDATE` 配置。
4. 备份实际生产数据库、Compose、旧容器、镜像和路由状态。候选启动时开启 `DEPLOYMENT_CANDIDATE=true`，保留其他活跃进程的 Redis 并发槽位，跳过由入口实例执行的计划账号测试；默认普通实例行为不变。
5. 候选健康、真实二进制版本／SHA、启动日志、数据库基础健康通过后，再次核验 main 和生产配置未变化。使用一次 NAT 表事务切换 Caddy 直连、宿主机回环、内部 Docker 调用。只改专用链，不清 conntrack，不重载 Caddy，不修改 filter 防火墙；内部同网段和回环路径有配套 SNAT，避免返回流量绕开连接跟踪。
6. 写入持久化 active 状态，验证全新回环健康请求。已建立的 HTTP keep-alive、SSE 和 WebSocket 继续使用原 TCP 连接；新建连接进入候选。HTTP 请求不等同于新建 TCP 连接，因此版本切换允许短时重叠。
7. 之前的非入口候选至少保留 5 分钟，然后只有在全部入站连接（包括 CLOSE-WAIT、SYN-RECV）排空且再次确认后才停止。观测失败、超时、持续 WebSocket 均保留实例，不以 CI 超时为理由强停。后续发布若仍未排空，会给出具体容器名并停止。

### 恢复与回退

- 状态文件以临时文件、fsync、原子重命名提交。切流提交前中断恢复旧路由；提交后保持新 active。Docker／宿主机重启后的定时恢复不会主动切换已有 TCP 会话；机器本身重启不是无中断保证。
- 新实例失败或切流后的验证失败，自动回到健康的前一实例；前一候选已退出时可使用保留的入口实例。回退也不删除当前候选的已建立连接，等待它们自然完成。
- 手工回退仅管理员执行：

```sh
sudo python3 /usr/local/lib/sub2api/vultr_rollout.py rollback
sudo python3 /usr/local/lib/sub2api/vultr_rollout.py status
journalctl -u sub2api-rollout.service --no-pager -n 50
```

- 自动恢复不会覆盖数据库；失败日志和数据库备份保存在 release-backups。
- 入口实例的 IP/DNS 保持原样是当前零停机路径的前提，不能手工停止它；状态、IP、镜像或容器 ID 漂移会拒绝继续。
- 本机真实网络演练：`docker build -t sub2api-rollout-test -f deploy/tests/Dockerfile.rollout deploy/tests`，然后 `docker run --rm --privileged -v "$PWD/deploy:/fixture:ro" sub2api-rollout-test`。测试容器使用独立网络命名空间，不挂载 Docker socket、不使用 host 网络；5 条入口均验证 SSE 完整、WebSocket 保留、重复恢复和回切。

## 发布验收与失败处理

- PR 的目标分支必须为 main，CI 检查通过后再合并；禁止使用 `[skip ci]` 跳过发布检查。
- main 的 `Build Docker Image` 工作流全部成功后，从控制器 status 读取 active 容器，核对其镜像 tag 与本次 main SHA 相同。
- 检查 `/health`、容器健康、数据库连通性、启动迁移日志、`/api/v1/admin/system/version` 的版本，以及镜像和二进制中的提交信息。
- 升级至 v0.2.18 会执行上游迁移 246。混合分组若提供 Gemini 生图，需确认其「允许当前分组生图」开关；不要自动覆盖业务配置。
- 失败时使用工作流和服务器 release-backups 中的日志定位；服务器脚本自动回滚应用，数据库恢复需要单独确认，不能覆盖新写入。
- 新功能仍默认关闭；上线不等于获准启用 GPT 自动分组或更改既有功能配置。
- 旧 AWS 应用和旧部署锁继续保留，不应解除旧锁或恢复旧站写入。
