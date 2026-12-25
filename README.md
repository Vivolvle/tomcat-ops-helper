# tomcat-ops-helper

通过反向连接远程运维 Windows 和 Linux 上的 Tomcat。

[升级 ngrok](#windows-手动升级-ngrok) · [启动 operator](#启动-operator) · [双平台交付](#双平台交付) · [配置客户机 helper](#配置客户机-helper) · [常用操作](#常用操作) · [常见问题](#常见问题)

## Windows 手动升级 ngrok

`Update available (version ..., Ctrl-U to update)` 提示本机 ngrok 客户端有新版。`Session Status: online` 表示当前隧道已连上，可以等手头的远程操作结束后再升级。`Connect ngrok x Claude` 是可选的 Claude 连接器入口，升级时可以跳过。[ngrok CLI 更新说明](https://ngrok.com/docs/gateway/agent/cli#ngrok-update) · [Claude 连接器说明](https://ngrok.com/changelog/mcp-claude-directory)

1. 在 PowerShell 确认脚本实际使用的程序路径、当前版本和安装来源。

   ```powershell
   Get-Command ngrok.exe -CommandType Application -All | Select-Object -ExpandProperty Source
   ngrok.exe version
   scoop list ngrok
   ```

   本机的路径是 `D:\Scoop\shims\ngrok.exe`，由 Scoop 管理。如果列出多条路径，本项目脚本使用第一条。若第一条来自其他安装方式，用对应的包管理器升级。只有手工下载的独立 `ngrok.exe` 才用 `ngrok.exe update`。

2. 等远程任务结束后，在 ngrok 运行窗口按 `Ctrl+C`。如果是通过 `run-server-ngrok.bat` 启动的，这一步会同时停止 ngrok 和 `server.exe`，客户机 helper 会短暂断开。

3. 在 PowerShell 依次更新 Scoop 的软件清单、升级 ngrok、核对版本。Scoop 安装请用以下命令，跳过 ngrok 窗口提示的 `Ctrl+U`。

   ```powershell
   scoop update
   scoop update ngrok
   ngrok.exe version
   ```

   例如窗口提示 `3.39.16`，升级后版本应为 `3.39.16` 或更新。若 Scoop 提示已是最新版，但版本仍低于提示版本，先复查第 1 步的路径，再用 `scoop info ngrok` 查看软件清单中的版本。如果清单尚未提供新版，可先恢复隧道，等清单更新后再试。

4. 在项目根目录重新运行 `.\run-server-ngrok.bat`。如果原来是单独启动 ngrok，沿用[命令速查](#ngrok-命令速查)里的命令。看到 `Session Status: online` 后，检查 `Forwarding` 是否仍为原域名并指向本机 `8444`，再执行 `Invoke-RestMethod http://127.0.0.1:7777/clients`，确认预期的 helper 已重新连上。

## ngrok 命令速查

**固定公网网址 → 本机 HTTP 服务**。把 `8080` 换成要开放的端口，把 `--url` 后的网址换成你账号下可用的公网地址。

```powershell
ngrok http 127.0.0.1:8080 --url https://my-app.ngrok.dev
```

**本项目的固定网址 → 本机 8444**。这是 [run-server-ngrok.ps1](run-server-ngrok.ps1) 里的命令，适用于 server 已启动、隧道还没开的情况。

```powershell
ngrok http 8444 --url https://lilac-shining-stank.ngrok-free.dev
```

**同时开放其他端口时，请用另一个可用域名。** 省略 `--url` 会使用账号的默认开发域名，可能与正在运行的 helper 隧道冲突。实际公网网址看 ngrok 窗口里的 `Forwarding`。

| 其他场景 | PowerShell 命令 |
|---|---|
| 用默认域名转发到本机前端 | `ngrok http 5173` |
| 指定内网 IP 和端口 | `ngrok http 192.168.1.20:8080 --url https://my-app.ngrok.dev` |
| 本地服务本身使用 HTTPS | `ngrok http https://localhost:9443 --url https://my-app.ngrok.dev` |

只开放允许公网访问的服务。**不要映射本项目的 `7777`**，它是本机 Agent 调用运维命令的 HTTP 接口。更多参数见 [ngrok CLI 文档](https://ngrok.com/docs/gateway/agent/cli#ngrok-http)。

## 双平台交付

在 Windows 项目根目录执行 `build.bat`。脚本构建 Windows 客户端、GUI 和服务端，运行 Windows 测试，再交叉编译静态 Linux 客户端。打包需要 Windows 自带的 tar.exe 和 PowerShell。成功后自动同步并逐文件核对 SHA-256。

| 目标 | 日常复制目录 | 模板包（dist 和 D:\tools 各一份） |
|---|---|---|
| Windows x64 | `D:\tools\helper-client` | `helper-windows-amd64.zip` |
| Linux x86_64 | `D:\tools\helper-client-linux` | `helper-linux-amd64.tar.gz` |

复制目录已有的 config.json 会保留。压缩包仅使用仓库模板，不包含本机凭证或日志。旧版 Windows Server 2012 R2 目录独立维护。客户机上的 helper 由运维人员手工复制和重启。

### Linux 首次运行

1. 用 `uname -m` 确认 x86_64。上传到独立目录，运行 `tar -xzf helper-linux-amd64.tar.gz`，也可以直接复制上表中的目录。
2. 编辑 `config.json`，设置实际的 `server_url`、`token`、唯一的 `client_id`、Tomcat、JDK、日志路径及允许操作的目录。按需参考 config.example.json 增加数据库配置。用 `chmod 600 config.json` 限制读取权限。
3. systemd 管理的实例填写实际 `service_name`（如 `tomcat.service`），确认当前账号可用 systemctl 非交互启停该服务。脚本管理的实例填空字符串，使用 `bin/startup.sh` 和 `bin/shutdown.sh`，确保启动环境已配置 JAVA_HOME，且 tomcat_home 对应 JVM 的 catalina.base。账号须能通过 ps 看到该实例完整命令行。端口查询需要 ss 或 netstat。
4. 执行 `sh start.sh` 前台启动，脚本自动补充 helper 执行权限。需要断开终端后继续运行时，使用下面的后台启动方式。通过 Server 回查 `status`、`validate_config` 和 `list_logs`。服务状态仅代表进程或单元状态，部署后还要验证业务接口。

#### Linux 后台启动、查看与停止

在解压目录执行以下命令。启动后可以关闭 SSH 窗口，控制台输出追加到 `nohup.out`。

```sh
nohup sh start.sh &
```

停止时，先按 `helper` 的命令行查询当前 PID，再执行 `kill`。

```sh
ps -ef | grep '[.]/helper -config ./config.json'  # 第二列是 PID
kill 12345  # 将 12345 换成目标 helper 的实际 PID
```

同一台机器运行多个 helper 时，先用 `readlink /proc/12345/cwd`（替换为实际 PID）确认工作目录对应要停止的实例。停止后再次执行查询，确认该 PID 已退出。

Linux 专项测试可在 Linux 环境用 `go test ./internal/actions -run TestLinuxService` 运行。Windows 构建不会自动启动 WSL。

普通账号可通过 `deploy {"version":"版本号"}` 发布管理员已批准的版本，再用 `task_status` 查询结果。管理员先安装应用专用入口并配置精确的免交互授权。Linux 交付包附带发布脚本和[安装说明](deploy/linux-release.md)。

### Linux 多步命令

`exec {"cmd":"check; apply"}` 返回整段 `sh -c` 的最终退出码。分号或换行会继续执行下一条命令，因此 `false; true` 返回 0。需要前一步成功才继续时，用 `{"cmd":"test -s pending.jar && sha256sum pending.jar"}`。管道的退出码默认取最后一段。

要跟踪每步结果，可用同一个 `exec` 工具提交 `steps`：

```json
{
  "work_dir": "/opt/deploy",
  "steps": [
    {"name": "check", "cmd": "test -s pending.jar", "timeout": 10},
    {"name": "checksum", "cmd": "sha256sum pending.jar", "timeout": 60}
  ]
}
```

每步在同一工作目录新建独立的 Shell，复用现有路径限制、命令检查和审计。步骤名须唯一。每步仍按该段 Shell 的最终退出码判断，失败或超时后其余步骤标记为 `skipped`。默认异步返回任务 ID，也可设 `async:false` 等待结果。整个任务最多运行 30 分钟。用 `task_status {"task_id":"任务ID","offset":0,"limit":10}` 查看分步记录，按 `next_offset` 翻页。记录包含状态、退出码、耗时、输出字节数和是否超过输出上限（`truncated`）。分步记录仅保留这些信息，标准输出和错误内容由 Helper 丢弃；需要逐段查看应用日志时，使用 `read_file` 或 `tail` 读取已有日志。原有单命令 `cmd` 继续返回标准输出和错误。

### Linux sudo 认证

两个操作端脚本均支持 -CredentialKey WM_LINUX_SUDO_PASSWORD 读取本地 .env 的唯一非空键，区分大小写，支持成对引号。-LastLine 仅用于独立密码行。sudo 参数须逐项单行传入，申请票据时即校验。Linux list_logs 返回 permission_denied 时，已有授权可按 sudo_example 列目录，否则需申请目录读取和遍历权限。

需要以现场账号现有的 sudo 权限执行单条命令时，通过 MCP 请求 `sudo_challenge`：

```json
{"sudo_argv":["docker","ps","-a"]}
```

在操作端进程内读取已授权的凭证，使用返回的 Base64 DER 公钥 `public_key_spki` 执行 RSA-OAEP SHA-256 加密（空标签）。调用 `exec` 时提交相同的 `sudo_argv` 和 `work_dir`，并附上 `sudo_ticket` 和 Base64 `sudo_ciphertext`。票据两分钟内一次有效。Helper 只有见到本次 sudo 的认证提示后才把解密后的凭证写入私有管道。MCP 返回命令的标准输出、错误和退出码。该入口沿用现有 sudo 权限，适用于自身无需标准输入的命令。默认超时 60 秒，可设置为 1–240 秒。

PowerShell 7 操作端可用 [invoke-sudo.ps1](deploy/invoke-sudo.ps1) 从本地凭证文件读取唯一的 `密码:` 或 `password:` 字段并完成加密调用。脚本使用本机 MCP HTTP 桥接，现场 Helper 无需更改启动方式。

## 通过 Codex 重新连接 helper

可以直接说「让当前 helper 断开并重新连接，回来后检查配置」。对应工具是 `reconnect_helper`，无参数。它只断开当前 WebSocket，helper 进程和 Tomcat 继续运行。不要调用 `restart`，那个工具会重启 Tomcat。

修改数据库、Tomcat 路径或日志目录后，先调用 `reload_config`，再用 `validate_config` 核对目录和数据库连接状态。通常这两步就够了。需要刷新连接时，等其他命令执行完再单独调用 `reconnect_helper`。收到 `reconnect_accepted` 仅表示已受理，等同一 client_id 重新上线后再调用 `validate_config` 确认。首次重连立即发起，网络异常时按原间隔重试。

重连使用启动时的地址、Token、client_id 和心跳参数。更换这些参数或升级二进制仍需手工重启 helper。

## 架构

```
内网直连    helper ──WSS──▶ server.exe :8443
公网穿透    helper ──WSS──▶ ngrok / Cloudflare ──WS──▶ server.exe 127.0.0.1:8444
本机调用    Agent ──stdio──▶ mcpstdio.exe ──HTTP──▶ server.exe 127.0.0.1:7777
```

`server.exe` 一个进程可以同时接多个 `helper.exe`（不同 `client_id`），
每个 opencode workspace 用 `MCP_CLIENT_ID` 钉到自己的客户机。

## 目录

```
cmd/helper/    customer-side reverse-wss 客户端
cmd/server/    wss 中继 + HTTP bridge
cmd/mcpstdio/  stdio→HTTP 桥（MCP Inspector 用）
cmd/gencert/   自签证书生成器
internal/      protocol / config / execshell / actions / wsclient / wsserver
examples/      各项目的 config.json + opencode.json 样例
bin/           编译产物（helper.exe / server.exe）
certs/         TLS 证书（首次启动前生成）
```

## 一次性准备

```powershell
# 1. 自签证书（仅本地测试用，生产换正式证书）
.\gen-cert.ps1

# 2. 编译
go build -ldflags="-s -w" -o bin\helper.exe .\cmd\helper
go build -ldflags="-s -w" -o bin\server.exe .\cmd\server
go build -ldflags="-s -w" -o bin\mcpstdio.exe .\cmd\mcpstdio
```

## 启动 operator

按客户机能否直接访问 operator 选择一种方式。下列命令都在 operator 项目根目录的 PowerShell 中执行。

| 连接方式 | operator 启动方式 | 客户机 `config.json` 的 `server_url` |
|---|---|---|
| 内网直连 | `.\run-server.ps1` | `wss://ops.example.com:8443/ws` |
| 公网穿透 · ngrok | `.\run-server-ngrok.bat` | `wss://lilac-shining-stank.ngrok-free.dev/ws` |
| 公网穿透 · Cloudflare | `.\run-server.ps1` + 另开终端运行 cloudflared | `wss://xxxx.trycloudflare.com/ws` 或自有域名 |

### 方式一 · 内网直连

```powershell
.\run-server.ps1
```

把 `ops.example.com` 换成客户机可访问、与服务端证书匹配的内网主机名或 IP。`8443` 对应 [server.json](#配置-serverjson) 的 `listen`。

### 方式二 · 公网穿透

ngrok 和 Cloudflare 任选一个。两者都转发到本机 `ws_listen`（默认 `127.0.0.1:8444`，明文 WS）。客户机用公网域名连接，将 `https://` 换成 `wss://` 并在末尾加 `/ws`，无需填写本机端口。

#### ngrok 固定域名

确保 `ngrok.exe` 在 `PATH` 中且已配置账号。要一起启动 server 和 ngrok，运行：

```powershell
.\run-server-ngrok.bat
```

脚本会打开一个独立窗口，启动 `server.exe`，等它监听 `8444` 后再启动 ngrok。在该窗口按 `Ctrl+C` 会同时停止两者。若 server 已在运行，只需按[命令速查](#ngrok-命令速查)单独启动 ngrok。

#### Cloudflare Tunnel

**终端 1** 启动 server。已启动可跳过。

```powershell
.\run-server.ps1
```

**终端 2** 运行 cloudflared。根据是否需要固定域名，选择快速隧道或命名隧道。

```powershell
# A. 快速隧道（URL 随机，每次启动都变；适合测试）
D:\tools\cloudflared.exe tunnel --url http://127.0.0.1:8444
```

输出为 `https://xxxx.trycloudflare.com` 时，客户机填写 `wss://xxxx.trycloudflare.com/ws`。

```powershell
# B. 命名隧道（固定域名；生产用，需要先在 cloudflare 配 tunnel）
D:\tools\cloudflared.exe tunnel login
D:\tools\cloudflared.exe tunnel create helper-ops
D:\tools\cloudflared.exe tunnel route dns helper-ops helper.example.com
D:\tools\cloudflared.exe tunnel run helper-ops
```

命名隧道需将 `helper.example.com` 的源服务配置为 `http://127.0.0.1:8444`，客户机填写 `wss://helper.example.com/ws`。

## 配置 server.json

```json
{
  "listen": ":8443",
  "ws_listen": "127.0.0.1:8444",
  "tls_cert": "D:\\workspace\\ai_workspace\\tomcat-ops-helper\\certs\\server.pem",
  "tls_key":  "D:\\workspace\\ai_workspace\\tomcat-ops-helper\\certs\\server.key",
  "tokens": ["token-A", "token-B"],
  "audit_log": "audit.log",
  "agent_listen": "127.0.0.1:7777"
}
```

**加新客户**：往 `tokens[]` 里 append 一条新 token，然后**重启
server.exe**（tokens 是启动时一次性读入）。已有 helper 不受影响。

## 配置客户机 helper

把 `bin\helper.exe` 跟 `config.json` 一起放到客户机（例如
`D:\bs-esb\helper-client\`），启动：

```powershell
.\run-helper.ps1
```

`config.json` 关键字段：

```json
{
  "server_url":  "wss://helper.example.com/ws",
  "token":       "token-A",
  "client_id":   "shanghai",
  "tomcat_home": "D:\\tomcat",
  "jdk_home":    "D:\\jdk",
  "log_dir":     "D:\\tomcat\\logs",
  "allowed_dirs":["D:\\tomcat","D:\\tomcat\\logs","D:\\workspace"],
  "esb": { "host":"10.0.0.10","port":3306,"user":"esb_app","password":"...","database":"esb" },
  "erp": { "type":"oracle","host":"10.0.0.20","port":1521,"user":"erp_app","password":"...","database":"orcl" },
  "insecure_skip_verify": true
}
```

- `client_id` 全局唯一，两个客户不能重名；不填回退到
  `helper-<hostname>`。
- `esb` 默认 MySQL（`type` 留空），`erp.type` 写 `"oracle"` 或
  `"sqlserver"`。两个 section 都可选——不配就不注册对应 DB 工具。
- `allowed_dirs` 是 `exec.work_dir` 的白名单，配少了 `exec` 会
  返回 `work dir not allowed`。

完整模板见 `examples/shanghai/config.json`。

## opencode agent 配置

operator 本机的每个项目 workspace 里放一份
`.opencode/opencode.json`：

```json
{
  "mcp": {
    "tomcat-helper": {
      "type": "local",
      "command": ["D:\\workspace\\ai_workspace\\tomcat-ops-helper\\bin\\mcpstdio.exe"],
      "enabled": true,
      "environment": {
        "MCP_HTTP_URL":   "http://127.0.0.1:7777",
        "MCP_CLIENT_ID":  "shanghai"
      }
    }
  }
}
```

- `MCP_HTTP_URL`：所有 agent 共用同一个 `127.0.0.1:7777`。
- `MCP_CLIENT_ID`：钉到这台机器对应的 helper。同一台 operator 上跑
  N 个 opencode workspace（N 个项目）就这么并排。
- 只连了一个 helper 时 `MCP_CLIENT_ID` 可省略，多个必填。

完整模板见 `examples/shanghai/opencode.json`。

## 多客户并行（一张表）

| 资源 | 数量 | 说明 |
|------|------|------|
| server.exe | 1 | 一个进程接所有 helper |
| ngrok 或 cloudflared | 直连 0，穿透 1 | 多个 helper 共用一个公网域名，转发到本机 8444 |
| tokens[] | N | 每个客户一条 |
| helper.exe | N（每台客户机一个） | `client_id` 唯一 |
| mcpstdio.exe | N（每个 opencode agent 一个） | `MCP_CLIENT_ID` 唯一 |

## 常用操作

### 健康检查

```powershell
curl.exe -k http://127.0.0.1:7777/health
curl.exe -k http://127.0.0.1:7777/clients
```

### HTTP bridge 调命令

```powershell
curl.exe -k -X POST http://127.0.0.1:7777/command `
  -d '{"action":"status"}'

curl.exe -k -X POST http://127.0.0.1:7777/command `
  -d '{"action":"exec","params":{"cmd":"dir D:\\workspace","work_dir":"D:\\workspace"}}'
```

### MCP 风格

```powershell
curl.exe -k http://127.0.0.1:7777/mcp/tools?client_id=shanghai

curl.exe -k -X POST -H "Content-Type: application/json" `
  http://127.0.0.1:7777/mcp/call `
  -d '{"jsonrpc":"2.0","id":"1","method":"tools/call",
       "params":{"name":"status","client_id":"shanghai"}}'
```

### 下载平台诊断包和附件原件

通过 `platform_diagnostic_export` 按 `biz_id` 导出运行记录，或通过 `platform_artifact_download` 按 `artifact_key` 取附件原件。两项均使用 Helper 已配置的数据库和文件访问权限，调用时只需 ID。见[平台诊断包和附件下载](docs/platform_download.md)。

### 上传文件到客户机（jar / war / 新二进制）

```powershell
$sha = (Get-FileHash .\bin\helper.exe -Algorithm SHA256).Hash.ToLower()

curl.exe -k -X POST `
  -F "file=@.\bin\helper.exe" `
  -F "path=D:\bs-esb\helper-client\helper.exe" `
  -F "sha256=$sha" `
  -F "overwrite=true" `
  http://127.0.0.1:7777/upload
```

上传前在 PowerShell 生成并记录 $id = [guid]::NewGuid().ToString("N")，将上传地址改为 "http://127.0.0.1:7777/upload?upload_id=$id"。另开终端查询 GET /upload/<id>/progress。服务端解析完表单后开始记录 Helper 已接收字节，完成或失败后保留 15 分钟。仅在 verified=true 后使用目标文件。传入 sha256 才会比对源文件哈希。

服务端把文件切成 64 KB 一片，走 `upload_file` 命令推到 helper，
最后一片做 sha256 校验再原子改名。

## 部署新版本 helper.exe

```powershell
go build -ldflags="-s -w" -o bin\helper.exe .\cmd\helper
Get-FileHash bin\helper.exe -Algorithm SHA256

# 通过 /upload 推到客户机（见上）

# 客户机重启
taskkill /F /IM helper.exe
.\run-helper.ps1
```

无 console 版（隐藏窗口）：

```powershell
go build -ldflags="-H windowsgui -s -w" -o bin\helper.exe .\cmd\helper
```

## 测试 / lint

```powershell
go test -count=1 -timeout 60s ./...
go vet ./...
```

## 常见问题

- **`unknown token`**：helper 的 token 不在 `server.json.tokens[]` 里，
  或者 server.exe 启动后追加了 token 没重启。
- **`work dir not allowed`**：`exec.work_dir` 不在 `allowed_dirs` 白名单。
- **`action is required` / `bad request`**：`bin\server.exe` 是旧的，
  重编一次。
- **helper 连不上**：先核对 `server_url` 末尾的 `/ws`。内网直连检查 `8443` 是否可达、证书是否受信且匹配地址。公网穿透检查 ngrok 或 cloudflared 是否运行，公网域名是否正确，是否转发到本机 `8444`。
- **`panic: concurrent write to websocket connection`（2026-11-09 核对）**：旧 helper 的心跳
  `WriteMessage(PingMessage)` 会与命令回包、工具列表等发送并发写同一连接，触发 gorilla/websocket
  的并发写入检查并使 helper 退出。数据库显示 connected 只说明连接器初始化成功，不排除此通信缺陷。
  源码已在 `8d8c61b`（2026-10-29）用统一 `writeMu` 保护全部应用写入及 SetWriteDeadline；
  客户堆栈仍是修复前 heartbeat 直接写入的路径，本机 staging 当时仍为 10 月 28 日构建，需重新构建同步。
  **helper 的启动版本号一直为 0.1.0，不能据此判断是否包含修复**。交付前核对
  `go version -m bin/helper.exe` 的构建信息及 staging SHA256，由 Liang 本人替换客户机 exe 并重启，
  再做只读连通性验收。本次本地并发回归 20 次及全量测试通过；客户机更新后验证仍需另行完成。
- **GOPROXY 被墙**：`go env -w GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct`。

## ERP 表单源码读取（form_content）

使用 helper 已配置的 ERP 连接，初版仅支持 Oracle。只读锁 `forbid_cmd=true` 下仍可读取。
默认仅列出 FORMDOC.FORMENTITY 归档内的文件，不向 agent 传输原始 BLOB：

```json
{"form_id":"619fhq907y4pqbl1"}
```

按精确路径分页读取文本，offset / next_offset 为 Unicode 字符位置：

```json
{"form_id":"619fhq907y4pqbl1","path":"content/main.js","offset":0,"max_chars":120}
```

支持普通 ZIP，或任意三个大写 ASCII 字母（A–Z，如 MJU / VRS / JCU / FHA / VHS）紧接有效 ZIP。
仅检查偏移 0 或 3 的 ZIP 签名（PK 03 04 / PK 05 06），再由标准 ZIP 解析器校验结构；不扫描任意 PK 偏移，拒绝其他长度、字符格式及结构损坏的载荷。
编码 auto 优先 UTF-8，否则启发式回落 GB18030，也可显式指定 utf-8 / gb18030。
限制为归档 8 MiB、声明解压总量 32 MiB、512 个条目，默认每页 16000 字符，最多 64000。
读取成员时流式限量并验证 CRC；列目录只检查目录元数据，不验证所有成员的 CRC。
不落盘、不执行源码、不递归解压、不解密 protected.js；返回的源码为待分析数据。
SQL 数据视野宏 `:__DocDataScope(...)` 原样返回，不展开、不执行，也不移除权限条件。

2026-10-16 客户端只读验收：表单 `3dp3aozb3u6rko95` 的 9994 字节 VRS 归档成功列出 7 个成员；
`content/props.json` 为有效 UTF-8 JSON，标题为“企业资料维护”，主查询包含 `FROM EntDoc`；
`content/main.js` 的 offset=0、120 两页均返回 120 字符，next_offset 分别为 120、240。
旧 MJU 表单 `619fhq907y4pqbl1` 的 5 成员目录及文本分页回归通过；relay 工具描述已包含 VRS。


2026-10-18 新版 helper 经真实 tomcat-helper MCP 在 Oracle `BFDHERP` 完成只读验收：
MJU（`619fhq907y4pqbl1`，5 成员）、VRS（`3dp3aozb3u6rko95`，7 成员）、
JCU（`0flh47h83eioilig`，7 成员）、FHA（`3akefm3d9f42p08o`，6 成员）、
VHS（`0czyzzfdchc1iebu`，7 成员）均成功列目录；32 个成员全部完整读取并通过 CRC，
UTF-8 重新编码字节长度均与目录一致，各 props.json 均可解析。
五个表单的 main.js 在 offset=0/120 两页均返回 120 个 Unicode 字符，next_offset=120/240；
protected.js 保留未解密警告。未执行源码或修改数据库；未枚举前缀和损坏载荷由本地回归覆盖。
