# 平台运行记录和附件下载

客户报告异常时，取得 `bizId` 或 `artifactKey` 即可从现场 Helper 拉取证据。两项工具均无需集成平台登录令牌，通过已有的 Helper 运维连接执行。

| 工具 | 调用参数 | 返回内容 |
| --- | --- | --- |
| `platform_diagnostic_export` | `{"biz_id":"123456789"}` | 指定 CHAT 会话的任务、步骤和用户及助手消息，写入 `tasks.jsonl`、`steps.jsonl`、`messages.jsonl`。 `manifest.json` 记录各项行数、来源和导出时间。 |
| `platform_artifact_download` | `{"artifact_key":"a_1234567890abcdef"}` | 尚未过期的本地附件原件。返回文件名、类型、字节数、SHA-256 和可识别的来源 `input`、`delivery` 或 `unknown`。 |

运行记录可跨发起人查询，同一个 `bizId` 下的任务都会导出。这个 ZIP 包含数据库中的运行证据。查某个附件的原文件时使用附件工具。

## Helper 一次性配置

- 两项工具都复用现有 `esb` 连接。该连接应指向集成平台数据库，建议使用已授权的只读账号。工具执行固定的 SELECT。
- 附件存储为 `local` 时，将 Helper 配置的 `artifact_upload_root` 指向平台的 `jeecg.path.upload`，目录还须位于现有 `allowed_dirs` 内。MinIO 和 OSS 需要部署方提供可读的本地存储挂载。
- Helper 核对索引中的存储键、有效期和字节数。普通账号遇到 Linux 文件权限拒绝时，状态改为 `sudo_required`，返回只绑定该原件路径、大小和工作目录的单次票据。已有 sudo 权限通过票据确认后，由安装在 `/usr/bin/python3` 的系统解释器执行固定只读程序，逐级拒绝符号链接并流式读取普通文件。此路径无需调整 Helper 系统账号的目录权限。

## 保存到 Codex 本机

两项调用均返回 `handle`。可用 `platform_download_status {"handle":"<handle>"}` 查询进度，或直接调用接收脚本等待文件。文件完成后暂存 15 分钟，单文件上限 256 MiB。每类运行记录超过 5,000 行时导出失败并提示，以免把部分记录当成完整证据。

```powershell
.\deploy\receive-platform-download.ps1 -ClientId <helper-id> -Handle <handle> -OutputPath 'D:\diagnostics\run.zip'
```

Linux 附件返回 `sudo_required` 时，状态回包的 `receive_help` 会给出接收模板。在操作者本机的 Helper Client 仓库根目录用 PowerShell 7 按原附件键取件。脚本默认从本机凭据文件读取带 `password` 或 `密码` 标签的密码行。密码位于文件最后一个非空行时，加上 `-LastLine`。

```powershell
.\deploy\receive-platform-download.ps1 -ClientId <helper-id> -ArtifactKey <artifact-key> `
    -SudoCredentialFile 'D:\local\linux-credential.txt' -LastLine -OutputPath 'D:\diagnostics\attachment.pdf'
```

脚本只在 Helper 返回 `sudo_required` 时读取凭据，并用单次票据公钥在本机加密。sudo 拒绝、失效票据、文件缺失或字节数不符都会终止取件。一个票据只使用一次。

脚本用本机 Bridge 分块接收，校验总大小和 SHA-256 后才保存最终文件。运行记录可核对 ZIP 清单和逐类行数，附件可用同一原件的已知大小和摘要对照。句柄可以读取导出内容，按文件本身的敏感程度保管。
