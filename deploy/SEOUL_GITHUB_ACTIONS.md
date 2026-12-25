# 首尔正式发布

仅 `DomenLee/gptplusch-sub2api` 的 `main` 发布。PR 必须先通过受保护分支的全部检查。合并或手动重跑 `main` 后，`docker-image.yml` 构建 GHCR 完整 SHA 镜像，把本次构建的 digest 和 SHA 交给首尔；不允许回退到东京目标。`shell` 使用 Ubuntu 运行原有脚本及首尔测试。仅 Apple 测试在 Linux 使用 BSD stat 参数映射及 JSON 字段解析适配；macOS 仍使用系统命令。

## 独立配置（管理员安装，非应用发布）

- `seoul-production` 环境仅允许 `branch: main`。变量 `SEOUL_HOST=43.166.9.150`、`SEOUL_PORT=22`、`SEOUL_USER=sub2api-seoul-deploy`。仅在该环境配置 `SEOUL_SSH_PRIVATE_KEY` 与经可信管理连接核实的 `SEOUL_SSH_KNOWN_HOSTS`。禁止使用管理密钥或东京密钥。退役旧 `VULTR_HOST`，防止历史工作流误发。
- 专用系统用户无 Docker 权限，主目录、授权文件均由 root 管理，公钥强制 `restrict,command="/usr/local/bin/sub2api-seoul-command"`。将 `seoul-ssh-command.sh` 安装至该路径；sudoers 仅允许 `/usr/bin/systemctl` 的 `^start sub2api-seoul-release@[0-9a-f]{40}-[0-9a-f]{64}[.]service$` 参数。先校验 `visudo`。不得赋予任意 systemctl 或交互权限。
- 将 `seoul_release.py` 和只复用公共工具函数的 `vultr_rollout.py` 放到 `/usr/local/lib/sub2api-seoul/`；`sub2api-seoul-release@.service` 放到 `/etc/systemd/system/`。全部 root 所有，`systemd-analyze verify`、`systemctl daemon-reload` 后独立核验。不启动东京控制器或定时器，不同步服务器源码。更新守卫需单独核验后安装。

## 验收与恢复

服务在独占锁内复核远端 `main`、数据库迁移树、GHCR 摘要、镜像来源、版本和运行配置。涉及数据库迁移需要另行审核。`/opt/sub2api-seoul/release-backups/<UTC>-<SHA前12位>/` 为仅 root 可读的本机备份，含数据库、旧 Compose、镜像信息、校验清单、候选配置和状态，不得上传到仓库。定期检查容量。

仅重建 Compose 项目 `sub2api-seoul` 的 `sub2api`，切换期间可能短暂中断请求。核验真实版本、提交、健康、首尔 HTTPS 入口、启动日志以及数据库、缓存和网关未重启。SSH 断开不取消 systemd 作业；重试前先核对 `journalctl -u 'sub2api-seoul-release@*'` 和备份状态。重复部署同一镜像只校验，不重建。

若启动或验收失败，守卫保留失败日志，原子恢复原配置和本地旧镜像并再次验收，状态为 `rolled-back`，发布标记失败。并发修改或回退失败时立即人工复核；不要覆盖新写入。禁止自动回灌数据库。已成功版本的功能撤回须通过回退 PR 重新发布，不得指派旧 SHA 或切回东京。
