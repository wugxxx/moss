# Moss 迁移到 MyGo：体积评估与迁移方案

Status: Proposal（评估结论，未实施）
Date: 2026-12-11
范围：只做测量与需求评估，未改动任何现有代码

## 1. 结论先行

- 安装包大，**100% 来自 Electron 运行时**，与 Moss 的业务代码无关。Electron 版 `.app` 实测 **275 MB**，其中 `Electron Framework.framework` 占 **249 MB**；Moss 自己的前端产物（`app.asar`）只有 **19 MB**，而其中 **18 MB 是一个未子集化的中文字体**。
- MyGo（`github.com/egoist/mygo`，本机已装 CLI 0.7.4，最新 Go 模块 0.11.1）用**同一份前端产物**实测：`.app` **27.9 MB**、dmg **13.4 MB**；把那个 18 MB 字体去掉后 `.app` **9.9 MB**、dmg **3.2 MB**。
- 渲染层可以原样复用：Moss 的渲染层本就不碰 Node/Electron API，只通过 `window.mossDesktop` 这个异步桥通信（25 处调用点）。`docs/architecture.md` 当初就把 Electron 定义为"可替换的宿主适配器"。
- 真正的迁移成本不在窗口/tray，而在 **`packages/local-db` 的同步 SQL 层**：它直接用 `node:sqlite` 的同步 API（1807 行、62 处 SQL 调用），WebView 里没有 Node，必须改成异步或改写成 Go。
- **推荐：直接迁移，但分阶段**。先做一次 1 天的字体子集化（对 Electron 和 MyGo 都有收益，单独就能让下载包从 125 MB 降到约 112 MB），同时按第 7 节的两步走 MyGo 迁移；不建议把精力花在 Electron 深度瘦身上，它的下限仍在 110 MB 量级，解决不了"太大"这件事。

## 2. 现状实测：安装包体积与构成

测量环境：macOS 26.7.3 / arm64 / Node 24 / Electron 45.0.0 / electron-builder 26.18.0。

| 形态                              | 磁盘占用                                                            | 用户下载                          |
| --------------------------------- | ------------------------------------------------------------------- | --------------------------------- |
| Electron 版 `Moss.app`（arm64）   | **275 MB**                                                          | 压缩后约 **125 MB**（见下方说明） |
| — `Contents/Frameworks`           | 251 MB                                                              |                                   |
| —　`Electron Framework.framework` | **249 MB**（可执行文件 196 MB + Resources 34 MB + Libraries 18 MB） |                                   |
| — `Contents/Resources`            | 24 MB                                                               |                                   |
| —　`app.asar`                     | **19 MB**（其中 `dist/fonts/cang-er-jin-kai-w04.ttf` **18 MB**）    |                                   |
| —　`LICENSES.chromium.html`       | 5.3 MB                                                              |                                   |

前端业务产物（`dist/` 去掉字体后）合计约 **0.6 MB**：`main.js` 297 KB、`main.css` 97 KB、Charter woff2 4 个约 61 KB、`focus-stats.js` 84 KB、tray 产物约 22 KB。也就是说**用户 99% 的下载量都是 Chromium + Node 运行时**。

关于下载体积的说明：本机连不上 GitHub，`electron-builder` 的 dmg/zip 步骤需要下载 `app-builder-bin` 的平台二进制，因此 dmg 未能生成。用系统 `zip -9` 实测同一份 `.app` 得到 **125 MB**，dmg（zlib，与 zip 同级）通常略小，按 **110–125 MB** 记。装上后占盘 275 MB。

## 3. MyGo 是什么

- Go 写的跨平台桌面框架（`github.com/egoist/mygo`），前端就是普通 Web 页面：开发期连 Vite dev server，构建期把 `frontendDist` **嵌进 Go 二进制**，由 `mygo://localhost`（Windows 上是 `http://mygo.localhost`）提供，macOS 用系统 WKWebView、Windows 用 WebView2、Linux 用 WebKitGTK，无需 cgo。
- 一个项目 = Go 主程序 + TypeScript 前端，Go 方法通过 `mygo generate` 生成**类型化 TS 客户端**给页面临时调用，另有事件（`mygo.NewEvent`）单向推送到页面。
- 构建产物：macOS 得到签名 `.app` + `.dmg`（可公证），Windows 得到 `.exe` + NSIS 安装包，Linux 得到可执行文件 + `.desktop` + `.tar.gz` + `.deb` + PKGBUILD；支持一条命令跨平台交叉编译。
- 版本状态：**仍是 0.x / beta**（Go 模块最新 0.11.1；npm 上 `mygo-cli` 已发到 `1.0.0-beta.10`；本机 CLI 是 0.7.4）。CLI 与 Go 模块版本必须对齐——实测把 0.7.4 的 CLI 配 0.11.1 的模块直接编译失败，必须钉版本。这是本次评估里**最需要被决策层看到的单点风险**。

## 4. 能不能承接：能力对照

Electron 版 `main.ts`（668 行）+ `preload.ts` + `attachment-store.ts` 用到的主进程能力，逐项对照：

| Moss 现在用的能力                                                          | MyGo 对应                                                                                                                                              | 结论                                                               |
| -------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------ |
| `BrowserWindow` + 窗口位置/尺寸记忆 + 最大化恢复                           | `mygo.NewWindow(WindowOptions{...})`，`StateKey` 内建记忆位置/尺寸/最大化                                                                              | ✅ 直接对应                                                        |
| 单实例锁 + 二次启动唤起窗口                                                | `App.RequestSingleInstanceLock()`                                                                                                                      | ✅ 同名同语义                                                      |
| 菜单栏 tray（模板图标、左键弹自定义高度弹层、右键菜单）                    | `mygo.NewTray`（`IconIsTemplate`、`OnClick`/`OnRightClick`、`SetTitle`）+ `mygo.Flyout{ Tray: ..., FitContent: true, MinHeight/MaxHeight }`            | ✅ 且 `Flyout` 的 `FitContent` 正好替掉现在手写的 `resizeTray` IPC |
| 开机自启（`setLoginItemSettings`）                                         | `App.SetOpenAtLogin` / `App.OpenAtLogin`                                                                                                               | ✅                                                                 |
| `ipcMain.handle` 一系列命令/查询/附件接口                                  | Go 方法 + `mygo generate` 生成类型化 TS；事件用 `mygo.NewEvent`                                                                                        | ✅（接口自动从异步 Promise 变成 await 的 Promise，形状一致）       |
| `node:sqlite`（同步 `DatabaseSync`）                                       | `plugins/sqlite`：预编译 SQLite 库 + purego，Go 侧可直接同步用；页面侧 `@mygo-plugins/sqlite` 是**异步** API；页面里的 `localStorage`/IndexedDB 也可用 | ⚠️ 能力有，但同步语义不再存在——这是主要改造点                      |
| 附件落盘（`node:fs/promises`、sha256、临时文件、`shell.showItemInFolder`） | Go `os`/`crypto/sha256` + `mygo.Shell.ShowItemInFolder`、`mygo.PathUserData`                                                                           | ✅ 需要重写约 200 行                                               |
| 同步 HTTP（`HttpSyncTransport`，`globalThis.fetch`）                       | 页面 fetch 受 CORS 限制；`plugins/fetch` 提供 Go 侧无 CORS 的 `fetch`，也可用 Go `net/http`                                                            | ✅ 两条路都行                                                      |
| 拦截新窗口/外链走系统浏览器、拒绝权限请求                                  | 页面导航与 opener 管控、`mygo.Shell.OpenURL`                                                                                                           | ✅                                                                 |
| 自动更新                                                                   | 现在**没有**（Electron 版未接自动更新）。MyGo 有 `plugins/updater`（Sparkle 式、签名更新、delta）                                                      | ➕ 迁移后是净增能力，但要新增密钥与发布通道                        |
| macOS 签名 / 公证                                                          | `mygo build` 集成 `codesign` + `notarytool`（`macos.signingIdentity`、`macos.notarize`）                                                               | ✅ 但开发机缺 `codesign` 身份，需要 Apple Developer ID             |
| 打包/分发                                                                  | `mygo build`；GitHub Actions 模板                                                                                                                      | ✅ 工具链整体换掉                                                  |

前端侧几乎零改动的证据：`src/core/workspace-client.js` 已经在 `window.mossDesktop` 存在时用 `DesktopWorkspaceClient`，否则用 `BrowserWorkspaceClient`——**渲染层本来就把"宿主"抽象成了一个异步接口**，把 `window.mossDesktop` 换成 MyGo 生成的客户端即可，涉及 25 处调用点、7 个文件。

## 5. 预期收益与代价

实测（同一份前端产物，同一台机器）：

| 形态                                               | `.app`      | 下载包          |
| -------------------------------------------------- | ----------- | --------------- |
| MyGo hello world（Vite + TS 空项目）               | 9.4 MB      | dmg 2.9 MB      |
| MyGo + Moss 前端（**去掉 18 MB 字体**）            | **9.9 MB**  | dmg **3.2 MB**  |
| MyGo + Moss 前端（现状，含字体）                   | **27.9 MB** | dmg **13.4 MB** |
| MyGo + Moss 前端 + SQLite 预编译库（估算 +1~2 MB） | ~11–12 MB   | dmg ~4–5 MB     |
| Electron 版现状                                    | 275 MB      | ~125 MB         |

即：**下载体积下降约 10 倍，装到磁盘下降约 23 倍**；配合字体子集化可到 25 倍以上。

失去 / 新增的代价：

- 失去 `node:sqlite` 的同步 API，`packages/local-db` 的 1807 行必须改为异步（或整体改写进 Go）。所有依赖"同步读快照"的地方（`LocalWorkspaceClient.snapshot()`、tray 摘要）要重新设计。
- 失去 Electron 生态：`electron-builder`、`electron-updater`、DevTools、Node API（`node:fs`、`node:crypto` 在页面里都没有）。
- 打包/签名/公证/自动更新的工具链整体换掉，CI 要按 MyGo 重写；更新密钥体系是新的（`mygo keygen`，私钥丢了用户就再也收不到更新）。
- 引入 Go 到技术栈：日常维护（除 UI 外的宿主层）要求团队能读 Go；`go vet`、`CGO_ENABLED=0 go test` 进入 CI。
- Windows 上依赖系统 WebView2 运行时（Win11 自带，Win10 需已安装），不再自带浏览器内核——这是 Electron→系统 WebView 方案的通性取舍。
- 框架本身还是 0.x/beta：小版本就可能有 API 漂移（本次就踩到 CLI/模块版本错配），需要钉版本 + 定期跟随升级。

## 6. 迁移路线与工作量

两条路线，都保留 `packages/{contracts,domain,application,sync-core}` 的 TS 代码不动：

**路线 A（推荐）：Go 做薄宿主，TS 逻辑跑在页面里。**
Go 只负责窗口、tray、单实例、开机自启、SQLite 与文件系统、同步 HTTP；`application/domain/local-db/sync-core` 仍作为 TS 打进前端包，页面内运行。

**路线 B：把数据层也搬进 Go。**
`local-db/repository/outbox/schema/sync` 用 Go 重写到 `plugins/sqlite`，页面只保留 UI 与 contracts。

| 模块                                                                       | 路线 A                                                  | 路线 B                                                    |
| -------------------------------------------------------------------------- | ------------------------------------------------------- | --------------------------------------------------------- |
| Go 宿主骨架（窗口/状态记忆/单实例/tray+flyout/自启/外链策略）              | 4–6 人日                                                | 4–6 人日                                                  |
| 渲染层适配（`window.mossDesktop` → MyGo 客户端、CSP/base、dev 与构建脚本） | 2–3 人日                                                | 2–3 人日                                                  |
| 数据层                                                                     | 6–9 人日（`node:sqlite` 同步→异步改造 + 19 个测试重写） | 18–25 人日（3353 行 TS → Go，含 outbox/sync/schema 迁移） |
| 附件存储 → Go（含 sha256、临时文件、Finder 定位）                          | 2–3 人日                                                | 2–3 人日                                                  |
| 同步 HTTP（fetch 插件或 Go 侧）                                            | 1–2 人日                                                | 2–3 人日                                                  |
| 打包/签名/公证/更新密钥/CI                                                 | 3–4 人日                                                | 3–4 人日                                                  |
| Windows（WebView2、NSIS）、Linux（tray 需 libayatana、deb）验证            | 3–5 人日                                                | 3–5 人日                                                  |
| 测试、typecheck、文档、回归                                                | 3–4 人日                                                | 4–5 人日                                                  |
| **合计**                                                                   | **约 24–36 人日（单人 5–7 周）**                        | **约 38–54 人日（单人 8–11 周）**                         |

路线 A 的风险点集中在一处：`local-db` 的同步 API 改成异步会牵连 `snapshot()` 这类"随取随用"的读路径，需要改成"首次加载 + 事件增量"，否则 tray 摘要与列表刷新会被拖慢。路线 B 听起来更"干净"，但等于把 3353 行业务逻辑重写一遍、并把领域规则分裂成 TS/Go 两份，长期维护成本更高，不推荐首轮做。

主要不确定点：macOS 签名与公证（需要 Apple Developer ID、公证耗时与失败重试）、更新签名的密钥保管、tray 弹层在 macOS 上的行为细节（点击已展开时收起、失焦收起、250 ms 抖动抑制）能否 1:1 还原、Windows 上 WebView2 缺失时的降级提示。

## 7. 明确推荐与下一步

**推荐：直接迁移，走路线 A，分三步验收。**

1. **第 0 步（1 天，独立收益）**：字体子集化。`dist/fonts/cang-er-jin-kai-w04.ttf` 18 MB 是当前包里除 Electron 外唯一的大件，子集到实际用到的字符（或改用 woff2 + 按 unicode-range 拆分）可压到数百 KB。这一步对 Electron 和 MyGo 都成立，先做。
2. **第 1 步（3–5 天，spike，可丢弃）**：MyGo 外壳跑通。把现有 `dist/` 原样塞进 MyGo 项目（`frontendDist: "dist"`，`buildCommand` 直通），写 200 行 Go 复刻窗口 + tray + flyout 弹层 + 单实例 + 自启，数据先用 Node 侧导出的静态 JSON 灌进页面。
   验收：`mygo build` 产出的 dmg ≤ 20 MB；主界面、tray 弹层、深浅色、点击外部收起都与现在一致；三端能编译。
3. **第 2 步（2–3 周）**：数据层落到 `plugins/sqlite`。先把 `packages/local-db` 抽出 `DatabaseSync` 适配层，改成异步接口，跑通现有 19 个测试；再在 MyGo 壳里接上附件存储与同步 HTTP。
   验收：离线建/改/完成任务的读写与现在一致；附件保存/定位/清理可用；同步状态与重试可用；`npm run lint`、`npm run typecheck`、`npm test` 全绿。
4. **第 3 步（1 周）**：分发。签名 + 公证 + 更新密钥 + CI 三端产物，灰度给内部用户，保留 Electron 版一个版本周期作为回退。

若第 1 步 spike 就撞到 WKWebView 渲染差异或 tray 行为无法还原，就地止损，回到 Electron 只做第 0 步，损失 3–5 天。

## 8. 备选方案：Electron 瘦身能压到多少

| 手段                                              | 预计收益                                                         | 代价                     |
| ------------------------------------------------- | ---------------------------------------------------------------- | ------------------------ |
| 字体子集化（18 MB → 数百 KB）                     | 下载 −13 MB（125 → 112），磁盘 −18 MB                            | 无，日常也该做           |
| 只出 dmg（去掉 zip）                              | 分发份数减半，单包不变                                           | 无                       |
| 按架构分开出包（现状已是 arm64/x64 分开）         | 已经是分开的                                                     | 无                       |
| 精简 locales / `LICENSES.chromium.html`（5.3 MB） | 下载 −4 MB 左右                                                  | 多语言与法务风险，不建议 |
| asar 压缩、去 devDependencies                     | 已经做了（`files` 只含 `dist`、`dist-electron`、`package.json`） | 已无空间                 |
| 换 Electron 版本                                  | 新版 Chromium 只会更大                                           | —                        |
| **合计下限**                                      | **约 110 MB 下载 / 250 MB 磁盘**                                 | 仍比 MyGo 大 20 倍以上   |

结论：Electron 的体积下限由 Chromium + Node 决定，任何配置层面优化都动不了那 249 MB 的 `Electron Framework.framework`。要让"安装包太大"这个问题消失，只能换运行时。

## 9. 本次测量产生的产物与限制

产物（均在 gitignore 内，可随时删除）：

- `release/mac-arm64/Moss.app`：275 MB，`npm run pack` 产物，用于实测体积与构成。
- `release/builder-debug.yml`：electron-builder 调试产物。
- `/tmp/moss-measure.zip`：对 `Moss.app` 用 `zip -9` 压缩，125 MB，作为下载体积的上界。
- `/tmp/mygo-probe/`：MyGo 探针工程（`mygo init` 生成 + 拷入 `dist/`），产出 `Probe.app` 27.9 MB / 9.9 MB、`probe-0.1.0-arm64.dmg` 13.4 MB / 3.2 MB、`Probe.exe` 10.1 MB。

限制：

- 本机到 GitHub 不可达，`electron-builder` 的 dmg/zip 目标需要下载 `app-builder-bin` 平台二进制，因此 **dmg 未生成**，下载体积用 zip 实测值代替；`npm run dist` 在本机会失败，这属于环境问题而非项目配置问题。
- 同理 `plugins/sqlite` 的预编译库（托管在 GitHub Releases）未能下载，SQLite 带来的体积增量按 1–2 MB 估算。
- 未改动任何现有代码；`docs/mygo-migration-evaluation.md` 是本仓库唯一新增文件。
