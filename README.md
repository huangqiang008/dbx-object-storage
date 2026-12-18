# 对象存储 / Object Storage

[![Version](https://img.shields.io/badge/version-1.6.2-blue)](https://github.com/huangqiang008/dbx-object-storage/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-green)](LICENSE)

> DBX 插件：通用对象存储浏览器。一个插件同时支持阿里云 OSS 原生与 S3 兼容协议（MinIO、AWS S3、Cloudflare R2、腾讯 COS、华为 OBS、Backblaze B2 等）。
>
> A DBX plugin — a generic object storage browser for Alibaba Cloud OSS and any S3-compatible service.

## 平台支持

原生后端（Go sidecar）须在各目标平台**本机打包**——DBX 的 `dbx-plugin package` 会按当前平台自动重写 `manifest.json` 的 `entrypoints.backend.executable` 并编译后端，因此不能用单个 `universal` 包覆盖所有平台。已验证 / 规划的 target 命名：

| target | 平台 | 备注 |
|---|---|---|
| `windows-x64` | Windows | 已发布 |
| `darwin-arm64` | macOS Apple Silicon | 二进制需签名；Go 的 ad-hoc 签名默认可用，正式分发建议 Developer ID 签名 + 公证 |
| `darwin-x64` | macOS Intel | Intel 接受未签名 x86_64 |
| `linux-x64` / `linux-arm64` | Linux | 可选，静态链接 ELF |

> 从插件中心安装时，宿主按本机 target 自动选择对应的 `.dbxp`；多平台发布由 `scripts/release.sh` 聚合到 `store-submission/release-candidates.json`。

## 功能特性

- **多协议驱动**：`StorageDriver` 抽象层统一厂商差异——阿里云 OSS 走原生 SDK，其余走 S3 兼容协议（minio-go），新增存储只需实现一个驱动接口。**所有能力双端对等**：只在一侧存在的厂商特性（OSS 的静态网站托管 / 访问日志 / Referer 防盗链等）一律不进接口，避免出现「阿里云能用、S3 不能用」的功能
- **大目录友好**：服务端分页（marker 游标，单页 10–1000 可配）+ 列表虚拟化渲染，百万级目录不卡顿、不爆内存
- **可排序列表**：点表头按名称 / 大小 / 时间升降序，目录恒在前；支持键盘 Tab + Enter 操作。排序在客户端进行（服务端排序对分页外的对象无效）
- **扫描全部并排序（v1.3.0）**：只加载了部分分页时排序是不完整的（客户端排序只作用于已加载条目），列表头部会出现「扫描全部并排序」按钮——一键拉完当前目录全部对象（上限 2 万条防失控，进度可见、可取消）后再排序，结果完整；已达上限会如实标注「结果不含全部对象」
- **大文件上传**：256KB 分片直传 sidecar 暂存，落盘后流式上转（阿里云分片并发 / MinIO 自动 multipart），内存恒定、可中途取消
- **多文件 / 文件夹上传**：一次选多个文件或整个目录（目录按 `webkitRelativePath` 保留层级），**3 路并发上传**（单文件时按字节显示进度，多文件时按项显示），串行上传 N 个文件要 N 轮往返，并发后接近线性缩短
- **上传存储类别**：工具栏下拉选择 标准 / 低频访问 / 归档（归一化枚举，底层按驱动翻译：阿里云 `Standard/IA/Archive`、S3 `STANDARD/STANDARD_IA/GLACIER`），选择结果记入本机存储
- **断点续传**：上传中途崩溃或被取消后，同一文件再次上传自动从断点继续（分片以 `bucket+key+size` 派生的稳定文件名 + 元数据落盘，跨 sidecar 进程可恢复），超时 24h 的残留自动清理
- **预签名分享**：一键生成带有效期的 GET URL（60 秒–7 天），失败自动回退拼接地址
- **公共读链接（永久分享）**：与预签名是两条路径——预签名必然带过期时间（S3 协议上限 7 天），公共读则把对象 ACL 设为 `public-read`，用不带签名、不过期的普通 URL 访问。行操作「公开链接」会先查当前权限：已公开时可选择恢复私有或复制链接，未公开时需二次确认（明示"任何人可永久访问"）。阿里云 OSS 可在线切换；S3 兼容服务受 minio-go 限制不支持在线改 ACL，需在服务商控制台/桶策略配置，插件只负责读取状态与生成链接
- **对象元数据编辑**：详情面板「编辑元数据」可改 Content-Type / Content-Disposition / Cache-Control / 自定义 meta（`x-oss-meta-*` / `x-amz-meta-*` 归一化）与对象标签。对象存储无「原地改元数据」API，两侧统一用「自复制 + MetadataDirective=REPLACE」实现（会刷新 Last-Modified，属协议固有代价）
- **跨桶复制 / 移动**：批量移动复制对话框顶部可选目标存储桶，跨桶时自动切到跨桶接口（阿里云 `CopyObjectTo`、S3 `CopyObject` 的 src/dst 桶分离）；目录复制（保留源）双端均支持
- **文件预览**：图片 / 视频 / 音频 / PDF（iframe）/ HTML（沙箱 iframe 渲染，浏览器式展示，源码可经「编辑」查看）/ 文本 / 代码（highlight.js 高亮）/ Markdown（marked）渲染，超大文件截断保护。代码/Markdown 预览用的 highlight.js 11.9.0（BSD-3-Clause）与 marked 12.0.2（MIT）自 v1.0.0 起**随包本地分发**（`ui/vendor/`，零外联、离线可用），仅当包内资产缺失时才回退 cdnjs；两者都不可用时降级为纯文本。分块读回时写入预分配 `ArrayBuffer`（峰值约为文件大小 1 倍而非 2 倍），Blob URL 在关闭/切换预览时显式 `revokeObjectURL` 释放，避免反复预览大文件撑爆 webview 内存
- **Office / OFD 预览**：doc/docx/rtf/odt、xls/xlsx/ods/dbf、pptx/potx/ppsx、ofd 共 28 个扩展名，经 file-viewer 安全子集（本地 IIFE + 本地 Worker 资产，零外部请求）渲染。授权边界：仅含 Apache-2.0/MIT 组件，已排除 AGPL CAD 与专有水印 ppt 引擎，详见 `ui/THIRD-PARTY-NOTICES.md`
- **3D 模型预览**：obj/stl/ply/off/3ds/glb/gltf/bim/fbx/dae/wrl/3mf/amf 共 13 个扩展名，经 Online3DViewer 安全子集（本地 IIFE，单实例复用）渲染。授权边界：全链 MIT/Apache-2.0、零 WASM、零外部请求；3dm/ifc/step/iges/brep/fcstd（MPL/LGPL 解码器）与 draco 压缩 glTF 刻意不支持。gltf/obj/dae 引用外部资源时单文件预览会缺资源，.glb/.stl/.ply 最稳
- **重命名**：行操作内置改名（后端 copy + delete，对象存储无原生 rename）。目录改名保留目录语义与所在前缀，改名前检测同名冲突避免静默覆盖；目录改名按页流式搬迁（4 路并发复制、每页复制完成后批量删除源对象），不设对象数上限，跨页失败可重跑续传（覆盖写幂等）
- **批量重命名**：多选后可统一施加「前缀 / 后缀 / 正则替换 / 序号」规则（序号插在扩展名前），规则按 正则→前缀→后缀→序号 依次作用。改名前统一预检冲突（新名字之间互撞、撞上已存在对象），避免半改状态
- **批量移动 / 复制**：多选后一键移动/复制到目标目录（桶内目录树选择器，含目标桶下拉可跨桶）。文件 2 路并发 + 进度卡 + 可取消；目录移动走流式搬迁，目录复制保留源对象。目标同名冲突被拒绝而非覆盖（移动/复制前逐个 HEAD 检查）
- **深度搜索**：搜索框 Shift+Enter 触发，以「当前前缀 + 搜索词」递归扫描整个目录树（游标翻页、进度与可取消、结果上限 2 万条防失控），结果为全 key 平铺列表，批量下载/删除/移动照常可用
- **搜索过滤条件**：工具栏漏斗按钮打开过滤面板，可按 大小区间 / 修改时间区间 / 扩展名白名单 / 名称正则 过滤（客户端筛选——服务端列举协议不支持这些条件），目录项不受过滤影响
- **Shift 范围多选**：按住 Shift 勾选可从上次锚点连选到当前行，批量挑选上百项不用点上百次
- **键盘快捷键（v1.3.0，文件管理器惯例）**：↑/↓ 移动高亮行（Shift+↑/↓ 范围连选）、Ctrl+A 全选、Ctrl+F 或 `/` 聚焦搜索、Ctrl+C/X/V 复制/剪切/粘贴对象到当前目录（同桶走 move/copy，跨桶自动切跨桶接口，冲突被拒绝而非覆盖）、空格快速预览、Enter 进入目录/预览/下载、Backspace 向上一级、Delete 删除、F2 重命名。输入框聚焦或弹窗打开时不劫持按键
- **书签 / 最近访问（v1.3.0）**：路径栏星形按钮打开常用位置下拉——「添加书签」记住 桶+前缀（本机存储，上限 20 个，右键删除），「最近访问」自动记录进入过的位置（上限 10 个，跨桶自动重置），常用深目录一键直达
- **预览失败下载兜底（v1.3.0）**：文件类型不支持预览、Office Worker 不可用或加载失败时，失败面板内直接提供「下载该文件」按钮，不用关掉预览再回列表找行操作
- **传输任务中心（v1.4.0）**：工具栏「任务」打开任务历史——批量下载/上传/删除/移动/复制的结果统一记录（时间、桶、成功/失败计数），**落盘本机 sidecar**（`tasks.jsonl`，滚动截断上限 1MB），跨插件重启留存。失败任务可展开逐 key 错误明细；**下载类失败项一键重试**（复用原始落盘目录与相对路径，中断对象由后端断点续传），删除/移动/复制类只记录不提供重试（重复执行有副作用）——上传的会话内重试沿用进度卡「重试失败项」按钮
- **已保存连接**：连接表单以「名称」为键保存/回填/删除多套连接配置；Secret 仅在勾选「记住 Secret」时一并落盘，否则回填后需重输，不绕过默认不存 Secret 的安全语义
- **多选批量**：复选框多选（表头三态全选），批量删除（服务端批量接口，1000 key/请求分块下发 + 进度浮窗 + 可取消）、批量下载（2 路并发、进度浮窗、可取消，单文件失败自动断点续传）
- **目录删除是真删**：对象存储没有实体目录，目录只是分隔符折叠出的逻辑前缀。这里删除目录会先统计对象数并在确认框中明示，再流式递归清空其下全部对象（列举一页删一页，阿里云 `DeleteObjects` / MinIO `RemoveObjects` 批量删），不设数量上限，任意大小目录都能删，不会出现「提示已删除、目录却还在」的假成功
- **本地下载**：sidecar 流式下载到本机（支持任意大小），不占用 webview 内存；下载中断自动保留断点（`.part` + 元数据），重试同一对象从断点续传（etag/size 校验，对象已变化则整段重来）
- **下载保留目录层级**：批量下载按对象 key 的相对路径落盘（自动建子目录），与上传方向（保留 `webkitRelativePath` 层级）对称——往返一趟结构不散，且不同前缀下的同名对象不再互相改名
- **STS 临时凭证**：连接表单可填 STS Token（与临时 AK/SK 成对下发），阿里云走 `oss.SecurityToken`、S3 走 `credentials.SessionToken`；留空即长期密钥，行为不变。Token 与 Secret 同属凭据，只在勾选「记住 Secret」时才落盘
- **AI / MCP 工具**支持 DBX 内置 AI 和外置 `dbx-mcp` server。14 个工具涵盖对象浏览、搜索、分享、管理及本地文件上传和下载。各工具权限见下方「AI / MCP 接入」。
- **体验细节**：中英双语跟随宿主、明暗主题跟随宿主、面包屑导航、名称前缀过滤、图标化文件类型
- **凭据安全**：AccessKeySecret **默认不落盘**，重开需重输；也可勾选「在本机记住 Secret」由用户显式取舍（明文写入本机插件存储，仅本插件可读）。推荐做法是由宿主统一管理连接（`manifest.json` 的 connection-provider 声明 `binding: "secret"`，凭据经 `context.connection.connection_secrets` 下发，由宿主安全托管，无需插件自己存）

## 安装

- **插件商店**：提交 `t8y2/dbx-store` 审核中，通过后可在 DBX 插件商店安装
- **手动安装**：从 [Releases](https://github.com/huangqiang008/dbx-object-storage/releases) 下载对应平台的包：`com.object.browser-x.y.z-windows-x64.dbxp`（Windows）、`com.object.browser-x.y.z-darwin-arm64.dbxp`（macOS Apple Silicon）、`com.object.browser-x.y.z-darwin-x64.dbxp`（macOS Intel）。插件中心会自动按本机架构选择。

## 插件快捷入口（显示 / 隐藏）

1.2.1 起在 `manifest.json` 显式声明了 `command`（`open-workbench` → `com.object.browser.main`）和 `menus`（`appToolbar` + `default_visible: true`，另加 `commandPalette`）。因此插件会出现在 **插件中心 → 设置 → 全局配置 → 显示的插件** 列表里，可像其他插件一样开关显示，并有一个快捷图标一键打开工作台、在命令面板里也能搜到。

**为什么之前没有**：DBX 对声明了 `connection-provider` 的插件，不会自动把它的 workbench 加进插件快捷栏（宿主 `collectPluginShortcuts` 只给「非连接型」插件补 workbench 入口）；连接型插件必须显式声明全局 `command`，宿主才承认这个入口。这是宿主侧设计，不是本插件漏配 UI。

**新建连接入口不受影响**：宿主「新建连接」对话框的插件类型列表来自 `connection-provider` 贡献（`ConnectionDialog.vue` 的 `pluginConnectionProviders` → `listConnectionProviders()`），与 `command` / `menus` 是两条独立的贡献链。已安装详情页里的「+ 新建」按钮同理（`PluginContributionsPanel.vue` 的 `createConnection`）。加快捷入口不会顶掉它。

三个约束：

- `engines.dbx` 为 `>=0.6.57`——v0.6.21 是宿主 `PluginContribution` 枚举加入 `Command` / `Menus` 的版本，v1.6.0 又加了 `mcp` 贡献（2026-09-28 引入、2026-10-27 补齐 call safety），门槛随之抬高。低于门槛的宿主遇到未知 contribution type 会整份 manifest 反序列化失败，**插件被判不兼容，连新建连接里都找不到**。这是为 MCP 接入付出的兼容性代价：宿主的兼容性检查会过滤掉 `compatibility.compatible === false` 插件的全部贡献。
- 插件快捷栏的「显示 / 隐藏」设置面板是 v0.6.24 之后才逐步完善的；0.6.21~0.6.23 的宿主能正常加载插件并使用新建连接，只是没有那个开关。
- 从快捷图标打开时宿主不下发连接上下文，工作台会停在本机记住的连接表单（需点「连接」）；使用宿主托管连接时，请照旧从连接树打开，凭据由宿主注入。

## AI / MCP 接入

插件通过 `mcp` 贡献把对象存储能力暴露给 AI，两条通路：

- **DBX 内置 AI**：插件中心启用本插件后，Agent 模式自动获得工具（前提是连接处于打开状态）。
- **外部 AI 客户端**（codex / Claude Code / openCode 等）：在宿主 **设置 → MCP → Capabilities** 里启用本插件并选定访问上限（read / read & write / full），随后这些工具出现在 `dbx-mcp` server 上，AI 客户端按宿主提供的 MCP 地址接入即可。**未在此处授权的工具不会暴露**，插件中心的总开关也不会自动打开外部通路。

工具按用途分为三组。

| 组 | 工具 | 访问级别 |
|---|---|---|
| browse | `oss_list_buckets` / `oss_list` / `oss_stat` / `oss_read_text` / `oss_search` / `oss_presign` | read，免审批 |
| mutate | `oss_put_text` / `oss_copy` / `oss_set_meta` | write，逐次审批 |
| mutate | `oss_move` / `oss_delete` / `oss_delete_prefix` | full，需确认 |
| transfer | `oss_upload_file` / `oss_download_file` | full，访问本地文件 |

几个使用边界：

- `oss_read_text` 单次最多 64KB、按 UTF-8 返回；二进制对象返回 base64 并标注。`oss_search` 单次只扫 `max_results` 个对象（≤200），时间恒定在一次列举；未扫完返回 `truncated:true` + `next_marker`，把它作为 `marker` 继续调用即可拿全，直到 `truncated:false`。截断页会明确提示「未找到不代表不存在」，避免 AI 误判。已知完整 key 用 `oss_stat`（精确 O(1)）、已知目录用 `oss_list` 指定 prefix，只有模糊关键词才用 `oss_search`。
- 后端拒绝只读连接上的所有云端写操作，包括上传。只读连接可以下载，仍需给工具授予本地文件传输权限。
- 连接级「对象前缀」在驱动层加 / 剥 key，AI 无法用 `../` 或空前缀越出授权子目录。
- 会话按宿主注入的 `connectionId` 隔离。从命令行侧调用时，宿主会在每次调用的 `arguments` 里注入绑定连接 ID 和解析后的 `lifecycle`（含临时密钥），插件据此建会话，不复用也不泄露其他连接的凭据。
- 门槛：需要 DBX >= 0.6.57 才能解析 `mcp` 贡献；老版本宿主会把整份 manifest 判为不兼容。

### 本地文件传输

在外部 MCP 中为 `transfer` 工具组启用 `full` 权限。每次调用传输一个文件，支持二进制。`local_path` 指向 **运行 DBX 插件的机器**，须为用户主目录或系统临时目录内的绝对文件路径。使用 Web 或 Docker 时，路径属于服务器或容器。授权前请核对本地文件、桶名和对象名。

上传示例使用 `oss_upload_file`。默认按本地文件扩展名推断类型，可以指定 `mime`。若同名对象已存在，默认拒绝上传。经用户确认后可传 `"overwrite": true`。同名检查发生在上传前，请避免并发写入同一个 key。

```json
{"path":"reports/december.pdf","local_path":"C:/Users/Alice/Documents/december.pdf"}
```

下载示例使用 `oss_download_file`。省略 `local_path` 时按对象文件名保存到 `~/Downloads`。下载会自动创建缺少的子目录，遇到已有文件会报错，请改用其他文件名。

```json
{"path":"reports/december.pdf","local_path":"C:/Users/Alice/Downloads/report.pdf"}
```

两者的 `path` 均相对连接的对象前缀，省略 `bucket` 使用连接默认桶。成功后返回 `bucket`、`path`、`local_path` 和字节数 `size`。文件内容直接在插件和对象存储之间流式传输。调用同步等待传输完成，大文件可能超过宿主超时，此时请先检查目标是否已写入。

### 外部 AI 客户端配置

外部通路走 DBX 官方的 `@dbx-app/mcp-server`（Rust 二进制，独立分发，装 DBX 不会自动装它）。它读取 DBX 桌面端的连接与授权状态，所以使用前要满足三个前提：**DBX 桌面端正在运行**、**目标 OSS 连接已建立**、**已在设置里授权本插件的工具**。

Claude Code / Cursor / Windsurf（项目根 `.mcp.json`）：

```json
{
  "mcpServers": {
    "dbx": { "command": "npx", "args": ["-y", "@dbx-app/mcp-server"] }
  }
}
```

Codex CLI（`~/.codex/config.toml`，或用 `codex mcp add dbx -- npx -y @dbx-app/mcp-server`）：

```toml
[mcp_servers.dbx]
command = "npx"
args = ["-y", "@dbx-app/mcp-server"]
startup_timeout_sec = 20
```

openCode（`opencode.json`，新版为 `mcp.servers`；旧版直接放在 `mcp` 下）：

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "dbx": { "type": "local", "command": ["npx", "-y", "@dbx-app/mcp-server"] }
    }
  }
}
```

两个常见的坑：

- **Windows 便携版**必须给 MCP server 指数据目录，指向 `DBX.exe` 旁边那个含 `dbx.db` 的 `data` 目录，否则读不到连接和授权状态。在对应配置的 `env`（Codex 用 `[mcp_servers.dbx.env]`）里加 `DBX_DATA_DIR=<绝对路径>`。
- 工具名带前缀：宿主会把 `oss_list` 暴露成类似 `browser__oss_list` 的名字，AI 里按实际发现到的名字调用即可。

装好后在客户端里用 `/mcp`（Codex）或 `opencode mcp list` 确认 server 已连接；列表里应能看到 `oss_*` 工具。DBX Web / Docker 部署改用 `DBX_WEB_URL`（+ 必要时 `DBX_WEB_PASSWORD`），见 DBX 主仓库 README 的 MCP 章节。

## 连接配置

| 字段 | 说明 |
|---|---|
| 存储类型 | `阿里云 OSS` / `腾讯云 COS` / `华为云 OBS` / `AWS S3` / `MinIO` / `Cloudflare R2` / `Wasabi` / `Backblaze B2` / `其他 S3 兼容服务` |
| AccessKeyId / Secret | 访问密钥，建议 RAM 子账号最小权限 |
| 接入点 | 阿里云：`oss-cn-hangzhou.aliyuncs.com`；MinIO：`http://192.168.1.10:9000`（含协议与端口）；R2：`https://<account>.r2.cloudflarestorage.com` |
| Region | 仅 S3 兼容需要时填写，留空自动探测 |
| Path Style | 自建 MinIO 建议勾选（以路径寻址） |
| Bucket | 留空则根目录列出全部存储桶 |
| 对象前缀 | 可选。如 `team/a/`，只访问该子目录。适用于 RAM 子账号仅授权 bucket 内某个文件夹（否则从 bucket 根列举会报 `The bucket you access does not belong to you.`）。所有列举/上传/下载/删除/预览都限制在此前缀内；留空 = 整个 bucket |
| STS Token | 可选。使用 STS 临时凭证时填写（与临时 AK/SK 成对下发）；留空 = 长期密钥 |
| 分页大小 | 每页列取对象数（10–1000，默认 200） |
| 自定义 CA 证书 | 可选。粘贴服务端 CA 的 PEM 文本，用于校验私有 CA 签发的 HTTPS 端点（优先于「跳过校验」） |
| 跳过 TLS 证书校验 | 可选。关闭服务端证书校验，仅用于自签/内网端点；会失去中间人攻击防护，请仅在可信网络使用 |

## 开发

```bash
# 本地调试宿主（热加载 ui/，Go 后端自动构建）
dbx-plugin dev --path .

# 打包（产出 dist/*.dbxp + artifact 元数据，未签名候选包）
# 必须在目标平台本机执行；DBX 会按当前平台重写 executable 并编译后端
dbx-plugin package
```

#### file-viewer 预览资源重建（仅在升级或增删格式时）

`ui/fileviewer/` 与 `ui/o3dv/` 下的 IIFE 由 `vendor/`（gitignore 的构建工具目录）生成，**不随仓库提交的业务代码变动**；若需升级引擎或增删渲染器/导入器：

```bash
cd vendor
npm install                                    # 按 package.json 锁定的安全子集（禁装 preset-*/renderer-cad/renderer-ppt）

# file-viewer（Office/OFD）
npx file-viewer-copy-assets ../ui/fileviewer/assets   # 拷贝运行资产后须按 ui/THIRD-PARTY-NOTICES.md 第三节剪枝
node_modules/.bin/esbuild entry.js --bundle --format=iife --global-name=FileViewerSDK \
  --outfile=../ui/fileviewer/viewer.iife.js --target=es2020 --minify --metafile=bundle-meta.json

# Online3DViewer（3D；源码在 vendor/o3dv-src/，含授权补丁：摘除 rhino3dm/web-ifc/occt
# 导入器并把全部 CDN URL 改为包内死路径，构建后必须 grep 校验零 jsdelivr 字符串）
node_modules/.bin/esbuild o3dv-src/engine/main.js --bundle --format=iife --global-name=OV \
  --outfile=../ui/o3dv/o3dv.iife.js --target=es2020 --minify --metafile=o3dv-meta.json
```

完成后必须按新 bundle 的 metafile 重新生成 `ui/THIRD-PARTY-NOTICES.md`。

### 多平台构建与发布脚本

原生 sidecar 必须逐平台本机打包，以下脚本辅助多平台发布：

- `scripts/release.sh`：在每次 `dbx-plugin package` 后运行，扫描 `dist/` 当前版本的全部 `.dbxp`，计算 sha256/size 并聚合写入 `store-submission/release-candidates.json` 的 `targets`。
- `scripts/sign-macos.sh`：仅 macOS，可选对 `bin/darwin-*/backend` 做 Developer ID 签名 + 公证（消除 Gatekeeper 拦截；`darwin-arm64` 至少需 Go 的 ad-hoc 签名）。签名后再执行 `dbx-plugin package`。
- `scripts/set-target.sh <target>`：后备工具，手动把 `manifest.json` 的 `executable` 指向某平台二进制（仅当所用打包器不自动重写时）。

### 目录结构

```
├── manifest.json          # 插件清单（id / 权限 / 连接表单 / 贡献点）
├── backend/               # Go Sidecar（stdio-jsonl JSON-RPC 2.0）
│   ├── driver.go          #   StorageDriver 抽象 + 连接解析（flexString 宽容解码）
│   ├── driver_aliyun.go   #   阿里云 OSS 原生实现
│   ├── driver_s3.go       #   S3 兼容实现（V1 marker 分页语义对齐阿里云）
│   ├── main.go            #   JSON-RPC 分发
│   ├── rpc_tasks.go       #   传输任务记录落盘（tasks.jsonl，append/list/clear + 滚动截断）
│   └── oss.go             #   RPC handlers（list/read/write/delete/upload/presign/save...）
├── ui/                    # 沙箱 webview 前端（原生 JS，无框架）
│   ├── core.js            #   共享核心层：state / els / invoke / 通用弹窗 / OB.shared 容器
│   ├── tasks.js           #   传输任务中心：任务记录落盘、历史查看、下载失败重试
│   ├── conn.js            #   连接管理：连接表单、已保存连接、只读守卫、配置持久化
│   ├── browse.js          #   浏览：分页虚拟化、排序、多选、文件图标、快捷键、列宽拖拽
│   ├── batch.js           #   批量操作：删除 / 移动 / 复制 / 重命名 + 目标目录树选择器
│   ├── search.js          #   深度搜索与过滤条件
│   ├── meta.js            #   对象详情面板、元数据编辑
│   ├── transfer.js        #   传输：下载（断点续传）、上传（并发/分片/拖拽）、存储类别
│   ├── preview.js         #   预览：图片/音视频/PDF/文本/代码/MD/Office/3D + 在线编辑 + 公共读扫描
│   ├── app.js             #   入口：启动流程（唯一知道全部模块的地方）
│   ├── utils.js           #   纯工具（转义、格式化、base64 互转）——无状态依赖
│   ├── icons.js           #   内嵌 SVG 图标表（lucide 风格）
│   ├── i18n.js            #   zh-CN / en 双语
│   ├── rename_rule.js     #   批量重命名规则计算（纯函数，可单测）
│   ├── fileviewer/        #   file-viewer 安全子集（构建产物，随包分发）
│   │   ├── viewer.iife.js #     IIFE bundle（全局 FileViewerSDK，懒加载）
│   │   └── assets/        #     运行资产（docx/xlsx/pptx Worker，同源本地加载）
│   ├── o3dv/              #   Online3DViewer 安全子集（构建产物，随包分发）
│   │   └── o3dv.iife.js   #     IIFE bundle（全局 OV，懒加载；源码补丁见 vendor/o3dv-src/）
│   ├── THIRD-PARTY-NOTICES.md # 第三方许可声明（随 .dbxp 分发）
│   ├── vendor/            #   marked / highlight.js（随包本地资产，供 MD 与代码预览）
│   ├── licenses/          #   APACHE-2.0 全文
│   └── index.html / styles.css
├── tests/                 # 前端测试与检查（开发期，不随包分发）
│   ├── verify-modules.js  #   模块完整性（导出 / 引用 / 加载顺序）
│   ├── ui-smoke.test.js   #   UI 冒烟测试（最小 DOM stub 加载全部脚本并驱动关键流程）
│   └── rename_rule.test.js #  重命名规则纯函数单测
├── docs/                  # 文档（docs/RELEASE.md = 发布 runbook）
├── vendor/                # file-viewer 构建工具目录（gitignore；entry.js + 锁定依赖）
└── dist/                  # 构建产物（不入库）
```

### 前端模块化约定

UI 曾是单文件 `main.js`（4500+ 行），现已按功能域拆成 10 个模块。改动前先看这三条约定：

1. **必须用经典 `<script src>`，不能用 ES Module。** 宿主把插件 UI 放在
   `sandbox="allow-scripts"`（无 `allow-same-origin`）的 iframe 里，文档 origin 为 `null`；
   `<script type="module">` 的模块图加载走 CORS 语义，null origin 无法通过 → **静默失败**
   （无报错、无事件）。这是实测结论，不要试图"现代化"成 import/export。

2. **跨模块调用一律走 `OB.xxx`。** `core.js` 建立唯一的全局命名空间 `window.OB`，
   各模块是 `(function (OB) { ... })(window.OB)`，把自己对外能力挂到 `OB` 上。
   纯工具（`esc` / `svg` / `$`）由各模块自行从 `window.Utils` / `window.ICONS` 解构，
   不走 `OB`——避免为了一个 helper 引入跨模块依赖。

3. **跨模块共享的可变状态放 `OB.shared`。** 例如 `lastActAt`（操作节流时间戳）、
   `dl`（下载进度浮窗状态）、`pvCurrentItem`（当前预览项）。这些在原单文件里是同一闭包
   内的模块级变量，拆开后必须显式共享，否则各模块各持一份、互不同步。
   初始值由**归属模块**在自身加载时赋值，`core.js` 只声明容器。

改完跑这三个检查：

```bash
node tests/verify-modules.js          # 导出完备性 / 有无裸调用的跨模块函数 / 脚本顺序
node --test tests/ui-smoke.test.js    # 加载全部脚本并驱动启动、渲染、排序、多选
node --test tests/rename_rule.test.js # 纯函数单测
```

### 测试

```bash
# 后端单测（含 S3 驱动的内存态集成测试）
cd backend && go test ./...

# 前端：模块完整性（导出/引用/加载顺序）
node tests/verify-modules.js

# 前端：UI 冒烟测试（最小 DOM stub 加载全部脚本，驱动启动/渲染/排序/多选）
node --test tests/ui-smoke.test.js

# 前端：纯函数单测（Node 内置 test runner，零外部依赖）
node --test tests/rename_rule.test.js

# manifest 贡献声明与版本号四处同步校验
node --test tests/manifest.test.js

# 分页累积引擎（扫描全部并排序）单测
node --test tests/scan.test.js
```

### 关键设计

- **分页游标**：S3 V1 `marker` 与阿里云 `marker` 语义对齐（delimiter 场景下可用最后一个 CommonPrefixes 续页），UI 层 token 不透明透传
- **CSP 合规**：沙箱 `img-src 'self' data: blob:`——预览媒体一律分块读取拼 `Blob URL`，不走远程直链
- **Office 预览本地闭环**：file-viewer 的 IIFE（2.3MB）与 Worker 资产全部随包分发，首次预览 Office 文件时才懒加载；资产基址设为包内绝对 URL，渲染全程无外部请求（不回传文件、不依赖 CDN）。宿主 CSP 需放行 `worker-src 'self'`（Worker 为同源普通 JS，无需 `wasm-unsafe-eval`）；关闭/切换/失败预览时调用 `controller.destroy()` 释放 Worker
- **3D 预览同样本地闭环**：Online3DViewer IIFE（1MB，纯 JS 零 WASM）随包分发、懒加载、单实例复用；引擎源码在 `vendor/o3dv-src/` 打了授权补丁（摘除 rhino3dm/web-ifc/occt 导入器、CDN URL 全部改为包内死路径），构建产物经 grep 校验零 jsdelivr / 零运行时 CDN 请求（chevrotain 内嵌的 unpkg diagrams 默认值字符串不参与运行时加载）
- **下载落盘**：webview 沙箱拦截文件下载，改由 sidecar 流式写入本机并返回路径；落盘目录限定在用户主目录或系统临时目录内（`filepath.Rel` 判定，拒绝 `../` 逃逸与同前缀兄弟目录）

## 发布流程

概要四步（**完整可执行 runbook——含 gh 安装与认证、逐平台打包签名、tag、Release 命令、发布后自检、已知坑——见 [`docs/RELEASE.md`](docs/RELEASE.md)**）：

1. 更新版本号 —— **四处必须同步改**，漏改会导致状态栏显示旧版本，反而干扰排查：

   | 位置 | 字段 |
   |---|---|
   | `manifest.json` | `version` |
   | `backend/oss.go` | `const pluginVersion` |
   | `ui/core.js` | `OB.BUILD`（模块化后不再是 `ui/main.js`） |
   | `README.md` | 顶部版本徽章 |

   然后在目标平台本机执行 `dbx-plugin package .` 重新打包（原生 sidecar 不支持跨平台打包）
2. 在本仓库根目录运行 `bash scripts/release.sh`，自动扫描 `dist/` 下当前版本的全部 `.dbxp`，聚合 sha256/size 写入 `store-submission/release-candidates.json` 的 `targets`（已含 windows-x64，新增 macOS/Linux 等）
3. 提交、打 tag 并推送：`git tag -a vX.Y.Z` → `git push origin main` → `git push origin vX.Y.Z`
4. 用 `gh release create vX.Y.Z` 创建 GitHub Release，上传各平台的 `.dbxp`、`.artifact.json`、`release-candidates.json`；随后 `dbx-store` 同步 Workflow 自动创建候选 PR → 维护者审核签名 → 进入官方目录

## 免责声明 / Disclaimer

- **商标**：本插件为独立第三方开发，与文中提及的各服务厂商（Alibaba Cloud、Tencent Cloud、Huawei Cloud、Amazon Web Services、MinIO、Cloudflare、Wasabi、Backblaze 等）**无隶属、代理、赞助或背书关系**；插件中出现的厂商名与服务名仅用于标识所兼容的存储协议，相关商标归各自权利人所有。
- **数据与凭据**：连接凭据（AccessKeyId / Secret）仅在本机与用户自己的对象存储服务之间使用，插件不向任何第三方上报；Secret 默认不落盘，勾选「在本机记住 Secret」后以明文保存在本机插件存储中，请自行评估。预签名分享链接在有效期内可被任何持有者访问，请勿用于敏感对象；「公开链接」会把对象设为公共读，链接永久有效且任何人可访问，可随时用同一操作恢复私有。
- **运行时外联**：插件默认**零外部请求**——浏览、上传、下载、Office / 3D 预览与 Markdown / 代码高亮全部使用包内资产。仅当包内高亮资产缺失（如被剪枝）时才会回退请求 cdnjs 的 marked / highlight.js。插件无遥测、无数据上报。

## License

[MIT](LICENSE)

### 第三方许可

本插件集成的 file-viewer 安全子集（`ui/fileviewer/`）与 Online3DViewer 安全子集（`ui/o3dv/`）包含 MIT / Apache-2.0 等第三方组件，完整清单、版权声明、授权选择与引擎源码补丁说明见随包分发的 **[`ui/THIRD-PARTY-NOTICES.md`](ui/THIRD-PARTY-NOTICES.md)**（Apache-2.0 全文见 `ui/licenses/APACHE-2.0.txt`）。

授权边界已审查：不含 AGPL；不含专有水印组件（legacy `.ppt` 引擎 `@file-viewer/ppt` 已排除，`renderer-ppt` 因传递依赖该专有引擎一并排除）；3D 侧不含 MPL/LGPL 解码器（web-ifc/occt-import-js 已连同导入器摘除）；`jszip` 选 MIT、`dompurify` 选 Apache-2.0；两个 bundle 均零 jsdelivr / 零运行时 CDN 请求、file-viewer 资产与 O3DV bundle 零 WASM；Go Sidecar 依赖（MIT/BSD-3-Clause/ISC/Apache-2.0）、lucide 图标（ISC）与随包分发的 marked（MIT）/ highlight.js（BSD-3-Clause）已一并列入声明。
