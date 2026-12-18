# Linux 受限发布

适用于由普通账号运行 Helper、由 systemd 管理应用的 Linux 主机。一个发布入口绑定一个应用。Helper 接收一个版本号，通过绝对路径调用 `/usr/bin/sudo -n -k -- <发布程序>`，版本号由标准输入传入。发布授权由主机管理员授予，发布时无需输入 sudo 密码。

## 管理员安装

1. 复制 `linux-release.sh` 并将顶部的 `base`、`unit`、`app_health`、`web_health`、`tag` 改成现场实际值。健康 URL 使用本机地址，分别检查实际工作的后端和前端，需返回 HTTP 2xx。若现场目录、服务或健康语义不同，由管理员按同一接口调整脚本后演练。
2. 安装到受保护的绝对路径，例如 `install -o root -g root -m 0755 ./linux-release.sh /usr/local/sbin/example-app-release`。程序、其上级目录、应用目录、systemd unit 和服务启动配置均由管理员控制。systemd 应以应用专用普通账号运行 Java，通过 `current/app/app.jar` 读取后端，静态站点通过 `current/web` 读取前端。日志和其他运行时可写目录位于版本树之外。
3. 使用 `visudo -f /etc/sudoers.d/example-app-release`，将下面的账号和安装路径替换为实际值。末尾的 `""` 将授权限定为无参数调用。保持 sudo 的默认环境清理。

   ```sudoers
   helper-user ALL=(root) NOPASSWD: NOSETENV: /usr/local/sbin/example-app-release ""
   ```

4. 在 Helper 的 `config.json` 设置 `"linux_release_program": "/usr/local/sbin/example-app-release"`。新版可用 `reload_config` 生效，`validate_config` 会显示已加载的入口路径。上线前可由管理员用 `sudo -l -U helper-user` 核对授权，并通过测试应用演练成功、校验失败和回退。Linux 包的默认配置为空。

## 预置版本

管理员或受保护的 CI 先在独立目录完成制品校验和解包，再将批准的版本目录移入 `<base>/releases`。版本包含 `app/app.jar`、`web/index.html` 和实际所需的其他文件。只允许普通文件和目录，整个版本树由 root 所有且组和其他用户不可写。运维可写的上传目录可用作交付中转，由管理员或 CI 将制品校验后纳入受保护目录。checksum 用来校验已批准制品的内容，批准动作由管理员或 CI 完成。

在批准的版本目录中生成清单，保留同一版本的前后端：

```bash
set -o pipefail
find app web -type f -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum -- > SHA256SUMS
```

首次启用前，由管理员将 `<base>/current` 设置为指向 `releases/<已验证版本>` 的相对符号链接，并为该版本准备清单。发布入口对新、旧版本都校验文件和清单。通过应用目录锁串行发布，原子替换 `current` 后重启固定的 systemd 单元。启动或健康检查失败时，恢复原链接、重启旧版并重做健康检查。重复提交已选中的健康版本只复查健康。

## MCP 操作与核对

1. 调用 `deploy {"version":"20261218.1"}`。版本号须以 ASCII 字母或数字开头，余下可使用字母、数字、点、下划线和连字符，最长 64 字符。
2. 使用返回的 `task_id` 调用 `task_status`。收到 `done=true` 后检查 `deploy.error` 和 `deploy.release.outcome`。成功为 `healthy`。已恢复且通过健康检查为 `rolled_back`。`rollback_failed`、`unhealthy` 或 `unknown` 需要先核对当前链接、服务状态和发布记录。任务记录保存在 Helper 进程内。若调用结果丢失，先用 `task_status {}` 按版本查找，再查主机记录。
3. 管理员用 `journalctl -t example-app-release` 核对版本、原版本、阶段和退出码。退出码约定为 0 健康、10 另一次发布持锁、11 校验失败、12 已回退且健康、13 回退未通过、14 切换失败、15 已选中版本不健康。自定义入口沿用同一标准输入及退出码约定。
