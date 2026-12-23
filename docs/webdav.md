# WebDAV 文件归档

WebDAV 随官方程序内置，更新后直接使用 `.dav`，无需 TPM 安装或本地编译。以下示例使用默认前缀 `.`。

## 配置与上传

在 Telegram 收藏夹依次配置：

```text
.dav config url https://example.com/dav
.dav config user 用户名
.dav config pass 密码
.dav test
```

根地址必须为 HTTPS，不带账号、查询参数或片段。服务器须支持 PROPFIND（含 Depth: 1）、MKCOL、PUT、GET、HEAD、MOVE 和 DELETE；`.dav test` 只读检查根目录，实际上传还需要创建、写入、移动和清理权限。

回复单条图片、视频、语音、文件或整组相册消息发送 `.dav`，归档到 `会话名 (会话ID)/年/月/日/`。保留原文件名（仍会清理非法字符并限制长度），无原文件名时按媒体类型生成 `voice_`、`videonote_`、`sticker_`、`gif_`、`photo_` 等兜底名并尽量补全扩展名。同一归档目录内，会先解析 `PROPFIND` 返回的大小并优先比对本地记录：大小明确不同时跳过下载，大小相同且有匹配记录时直接命中去重；否则完整读取并比较 SHA256。同名同摘要拒绝上传，同名不同摘要使用最小空闲序号，例如 `123pan-3.2.5-arm64 (1).dmg`。最终移动始终禁止覆盖。

### JSON 归档与配对规则

- **带文字的媒体**：配文 JSON 与媒体放在同一目录，命名为 `<媒体最终文件名>.json`（例如 `demo.mp4` → `demo.mp4.json`、`demo (1).mp4` → `demo (1).mp4.json`），目录按名排序时与对应媒体紧挨。
- **整组相册（Media Group）**：所有媒体按消息 ID 顺序归档到同一日期目录；若任一条带文字说明，合并去重后生成一份 `<首个媒体最终文件名>.json`，并在 JSON 中记录 `groupedId` 与 `mediaFiles`。
- **纯文本消息**：归档到 `会话名 (会话ID)/年/月/日/messages/` 子目录，命名为 `<HHMMSS>_<正文前8字>_<消息ID>.json`（时间为北京时间发送时刻；正文清理后为空时退化为 `<HHMMSS>_<消息ID>.json`）。
- **跨天 / 隔天补传**：若该消息或相册的媒体已有归档记录，补传配文 JSON 或续传相册时会复用媒体所在的日期目录。

JSON 包含 `authorId`、`id`、`mediaTypes`、`peerId`、`text`、`timestamp`、`datetime`，有话题或回复关系时额外包含 `threadId`、`replyToId`、`replyToPeerId`。带单个媒体时额外包含 `mediaFile`、`mediaSize`、`mediaSha256`；多图相册包含 `groupedId` 与 `mediaFiles`。`timestamp` 是原消息的 Unix 秒级发送时间，`datetime` 是北京时间（UTC+8）`YYYY-MM-DD HH:mm:ss`。

媒体与 JSON 各有一条成功记录并双向记录 `linked_ids`，可通过 `.dav info 记录ID` 查看关联记录。若媒体成功但 JSON 失败，回复同一消息重试 `.dav` 时仅补传 JSON。纯文本与配文 JSON 始终在内存中直传，不写入本地临时目录。

仅账号本人可用，不能通过 sudo/sure 借用；配置仅限收藏夹，密码和 API Token 不回显并隐藏配置命令。

默认单文件上限为 1024 MiB，`.dav config limit 0` 取消大小上限（可设 0–4096 MiB）。大文件先流式下载到部署目录 `temp/webdav-*`，再流式上传，支持下载百分比和普通 `PUT` 上传速率显示。最多支持 **5 个**上传任务排队（FIFO 串行执行）：`.dav cancel` 取消当前任务，`.dav cancel all` 取消当前并清空排队。单次活动上传时限一小时。

幂等请求（`PROPFIND` / `HEAD` / `OPTIONS` / `MKCOL`）及 `PATCH` 分片遇临时网络错误或 HTTP 429/500/502/503/504 时会自动退避重试最多 3 次。上传写入、大小/SHA256 校验失败或 `MOVE` 被明确拒绝时，会尽力删除本次创建的 `.partial-` 临时文件（若 `MOVE` 发生不确定网络错误则保留，避免误删）。

## CloudDrive 经 CDN 分片上传

在 Telegram 收藏夹配置：

```text
.dav config mode clouddrive
.dav config verify chunked
.dav test
```

- 文件大小 ≤ **80 MB**（含消息 JSON）时跳过 `OPTIONS` 与 `PATCH`，直接走普通单次 `PUT`。
- 文件大小 > **80 MB** 时按 **80 MB** 分片续写（`PUT` 首片 + `PATCH` `X-Update-Range`）。
- `verify` 控制回读 SHA256 校验策略：
  - `chunked`（默认）：仅对多片 `PATCH` 上传回读校验 SHA256。
  - `off`：关闭回读校验，仅核验 `HEAD` 文件大小。
  - `on`：对所有 CloudDrive 媒体上传执行回读 SHA256 校验。

## 查询

```text
.dav list
.dav list 2026-10-04
.dav list here
.dav list 关键词
.dav next
.dav prev
.dav page 3
.dav info 记录ID
```

支持按北京时间日期、`here`（当前会话）或关键词（匹配文件名、会话名、远端路径）筛选，每页十条，图标区分 `📎` 媒体与 `📝` 消息 JSON。列表固定五分钟有效，翻页不续期。

## 旧数据与备份

沿用 `data/webdav-config.json` 和 `data/webdav-records.json`，完全兼容旧记录（`message_<id>.json`、`linked_ids` 为空等）。`.bf` 会备份这两个顶层 JSON 文件；临时文件和云端文件不在备份中。
