# Stand Reminder 多源活动检测技术方案

> 对应任务书：`ACTIVITY_TRACKING_REQUIREMENTS.md`
> 状态：第一阶段设计输出，随实施进度更新。

## 1. 现有架构分析

### 1.1 模块现状

| 模块 | 文件 | 职责 |
|---|---|---|
| 活动检测 | `internal/activity/activity_windows.go` | 仅 `GetLastInputInfo` + `GetTickCount64` 计算 idle |
| 提醒引擎 | `internal/reminder/engine.go` | `Update(idle) UpdateResult` 状态机：active/paused/idle/idle_reset/reminder_triggered |
| 应用主循环 | `internal/app/app.go` | 单 goroutine `Run()`：轮询 idle → 引擎 → 写库 → 通知；Web/托盘通过 `Snapshot` 共享状态 |
| 存储 | `internal/stats/store.go` | modernc.org/sqlite（纯 Go，无 CGO），`activity_sessions`（work/break/idle/paused 四类区间）+ `app_events`，会话合并（1 秒内相邻同状态合并） |
| 桌面控制中心 | `internal/web/`、`desktop/` | Tauri 内嵌 HTML/CSS/JS + zh/en locale，Go 与桌面壳通过本地命名管道通信，无 HTTP 服务 |
| 托盘 | `internal/tray/windows.go` | Shell_NotifyIcon |
| 配置 | `internal/config/config.go` | 5 个字段，存于 SQLite `app_settings` |

### 1.2 已确认的缺陷（对应任务书第 12 节）

1. **32 位回绕**：`activity_windows.go:48` 用 64 位 `now` 减 32 位 `last`，回绕后 `now < last` 被误判为"刚有输入"（返回 0 空闲），且 `GetTickCount64` 超过 49.7 天后 `last`（32 位）与 `now`（64 位）根本不在同一数值空间。修复：将 64 位 tick 截断到 32 位再模减（参考 aw-watcher-afk、Toki）。
2. **固定 interval 累计**：`engine.go:82` 无条件 `accumulated += checkInterval`，实际 tick 间隔可能大于 checkInterval（休眠恢复、系统卡顿、GC），导致累计偏慢；反之循环体耗时也会漂移。
3. **休眠恢复**：`app.go Run()` 休眠唤醒后 `time.Sleep(interval)` 照常执行，无任何补偿；休眠期间的时间不会计入工作（幸运正确），但唤醒后第一个 tick 的 idle 值会把休眠时长当作空闲，间接触发 idle_reset——需要显式的 suspend/resume 事件处理。
4. **ReminderTriggered 周期不计工作**：触发提醒后 accumulated 清零，到用户响应期间工作时长丢失。
5. **锁屏未处理**：锁屏时 `GetLastInputInfo` 停止更新 → idle 增长 → 走 idle_reset 路径，恰好不计工作，但依赖巧合且无法区分"锁屏"与"离开"。
6. **并发**：`App.mu` 保护 Snapshot，但 `engine.Update` 在锁外调用，`UpdateConfig` 重建 engine 与 `Run` 循环中的 `engine` 引用存在竞态窗口（读取在锁内、调用在锁外，engine 替换后旧引用仍被使用一轮）。
7. **API 失败即视为活跃**：`IdleDuration` 出错时 `Run` 直接跳过本轮（不计时不通知）——符合任务书要求，但回绕误判等效于"失败判活跃"。

## 2. 参考项目研究结论

| 项目 | 许可证 | 实际阅读的源码 | 借鉴内容 |
|---|---|---|---|
| Focusd (MIT) | ✅ 可复用思想 | `system/idle_windows.go`、`system/window.go`、`system/session_windows.go`、`core/tracker.go` | uint32 减法防回绕；`OpenInputDesktop` 锁屏检测；孤儿会话恢复（active session 持久化 + 启动恢复 + 午夜切割）；persistInterval 30s 批量持久化；UWP `ApplicationFrameHost` 解析 |
| Toki (MIT) | ✅ 可复用思想 | `platform/win/pump.rs`、`window.rs`、`idle.rs`、`audio.rs`、`toki-core/tracker.rs` | 事件泵（专用线程+隐藏窗口+消息循环，非 message-only 窗口）；`EVENT_SYSTEM_FOREGROUND`/`EVENT_OBJECT_NAMECHANGE` 逐事件挂钩（不挂区间，避免 LOCATIONCHANGE 洪水）；HWND→进程缓存；`IAudioSessionManager2` 按可执行路径匹配音频豁免 + audio cap；会话状态机（noise floor 吸收、close_unaccounted 回溯 last_input、音频持有期 silence 不切断） |
| aw-watcher-afk (MPL-2.0) | 仅思想 | `afk_watcher_afk/windows.py` | 回绕精确处理：模 2^32 减法 + dwTime 超前 60s 内视为新鲜输入 |
| aw-watcher-window (MPL-2.0) | 仅思想 | — | 前台窗口轮询兜底 |
| RikkaTracker (AGPL-3.0) | **仅思想，不复制代码** | README/结构 | 应用状态六分类（Foreground Interactive/Passive/Idle、Background Media/Running、Stopped） |

**决策**：全部自行实现（Go 原生，仅用 `golang.org/x/sys/windows` + `syscall`），不引入任何参考项目的代码文本；Toki 的 Rust 实现和 aw-watcher 的 Python 实现仅作行为规格参照。本项目 MIT/用户自有许可，与 AGPL 无兼容性问题，故 RikkaTracker 完全不接触源码。

### 2.1 Windows API 选型

| 功能 | API | 实现要点 |
|---|---|---|
| 输入空闲 | `GetLastInputInfo` + `GetTickCount64` | 64→32 位截断模减；dwTime 超前 ≤60s 视为 0 空闲 |
| 前台应用 | `GetForegroundWindow`/`GetWindowThreadProcessId`/`QueryFullProcessImageNameW`(PROCESS_QUERY_LIMITED_INFORMATION)/`GetWindowTextW`/`GetClassNameW` | UWP 用 `EnumChildWindows` 解析真实进程；HWND 缓存；显示名取 FileDescription |
| 前台切换事件 | `SetWinEventHook(EVENT_SYSTEM_FOREGROUND, WINEVENT_OUTOFCONTEXT|WINEVENT_SKIPOWNPROCESS)` | 专用线程 + 隐藏 popup 窗口 + GetMessage 循环；回调只做"解析+去重+投递"；1s 低频轮询兜底 |
| 锁屏/会话 | `WTSRegisterSessionNotification(WM_WTSSESSION_CHANGE)` | WTS_SESSION_LOCK/UNLOCK/LOGOFF |
| 休眠/唤醒 | `WM_POWERBROADCAST`（PBT_APMSUSPEND/PBT_APMRESUMEAUTOMATIC/PBT_APMRESUMESUSPEND） | 同一隐藏窗口接收；另挂 `RegisterPowerSettingNotification(GUID_MONITOR_POWER_ON)` 检测屏幕开关 |
| 关机 | `WM_ENDSESSION` | 刷会话落库 |
| 媒体播放 | WinRT `GlobalSystemMediaTransportControlsSessionManager` | **降级策略**：RoInitialize 失败或接口不可用时该源标记 invalid，不影响其他源。Go 侧用 com 支持（自行声明 vtable，不引第三方 WinRT 封装；若复杂度超预期则 v1 先实现"音频豁免"替代媒体检测，媒体检测列为后续增强） |
| 音频活动 | `IAudioSessionManager2`/`IAudioSessionEnumerator`/`IAudioSessionControl2`/`IAudioMeterInformation` | 仅查状态+峰值，不录音；只在空闲越过阈值后查询（零开销）；按 exe 路径匹配前台应用；可选模块，失败静默降级 |
| 进程路径 | `QueryFullProcessImageNameW` | 不需要管理员权限 |

**WinRT 媒体检测的务实决策**：纯 Go 调用 `GlobalSystemMediaTransportControlsSessionManager` 需要手写 WinRT activation + 事件订阅，复杂且脆弱（modernc 系无现成绑定）。方案：
- **音频会话检测（WASAPI）先行**：覆盖"视频/会议/音乐正在出声"这一主场景，实现成本低、可靠。
- **媒体传输检测**作为增强：若 WASAPI 音量峰值检测已满足验收场景（前台看视频识别被动使用），媒体 API 推迟到独立提交。设计上 `ActivitySnapshot.MediaPlaying` 字段保留，由音频源填充（`AudioActive && 前台应用==音频进程`）。

## 3. 数据库迁移方案

现有库保留，`user_version` 从 0 迁移：

```
PRAGMA user_version = 1:
  applications (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    app_key TEXT NOT NULL UNIQUE,          -- 小写 exe 名（或包 ID），长期标识
    name TEXT NOT NULL,                    -- FileDescription 显示名
    executable_path TEXT,
    package_id TEXT,
    category TEXT DEFAULT '',
    created_at, updated_at
  )
  application_sessions (
    id, application_id FK, pid,
    started_at, ended_at, duration_ms,
    activity_type CHECK (foreground_interactive|foreground_passive|foreground_idle|background_media|background_running),
    source, confidence, created_at
  ) + idx(app_id, started_at), idx(started_at)
  activity_sessions: 增加 detection_mode 列（ALTER TABLE，默认 'classic'）
  app_meta (key TEXT PRIMARY KEY, value TEXT)   -- 存未完成会话快照（崩溃恢复）
  app_settings 增加: detection_mode, idle_threshold_seconds, media_compensation,
                     media_compensation_cap_minutes, app_tracking_enabled,
                     audio_detection_enabled, excluded_apps, data_retention_days,
                     record_window_titles
```

写入策略：tracker 内存聚合，15~30s 定期 flush；应用会话结束即写一条（切换频率低）；跨日会话在午夜切割；启动时读 `app_meta` 的未完成会话，回溯到 last_heartbeat 持久化时间收尾，不虚增。

## 4. 状态融合策略

```
优先级（高→低）:
suspend(事件驱动) > locked(事件驱动) > screen_off > input recent(<pauseAfter)
  > foreground+audio active(被动) > foreground only(宽松模式计active) > idle/unknown
```

- `ActivityState`: interactive / passive / idle / away / locked / suspended / unknown
- 媒体/音频补偿上限默认 120 分钟（可配 15~240），后台音乐（前台无媒体进程）不补偿，只允许音频豁免把"同一前台应用在出声"的会话延长。
- 检测模式：classic（现行为）/ smart（推荐）/ lenient。均为纯函数策略，输入 ActivitySnapshot 输出"是否计入久坐/是否计入使用时长"，可单测。
- tracker 会话机（借鉴 Toki）：noise floor 5s 吸收；suspend/lock 事件立即收口并回溯到 last_input；音频持有期 silence 不断开但受 cap 限制。

## 5. 工程结构（在现有目录上增量）

```
internal/
  activity/   # 扩展: snapshot.go, fusion.go, foreground_windows.go,
              # winproc_windows.go(消息泵+hook), session_windows.go(锁屏/电源), audio_windows.go
  tracker/    # application.go(应用归并), session.go(会话机), aggregator.go(内存聚合)
  reminder/   # 扩展: 决策函数按模式拆分
  stats/      # 扩展: migrations.go, application.go(应用统计读写)
  app/ config/ notify/ tray/ web/   # 现有模块增量修改
```

## 6. 性能预算

| 项 | 预算 | 手段 |
|---|---|---|
| CPU | <0.5% | 事件驱动；轮询兜底 1s；音频查询仅空闲越过阈值后；无全进程扫描 |
| 内存 | <50MB | HWND 缓存上限 2048 条整体清空；应用表按需加载 |
| DB 写 | 15~30s 批量 | tracker 聚合 flush |
| 前台切换延迟 | <500ms | WinEventHook 即时 + 1s 兜底 |

## 7. 风险

1. **WinEventHook 回调线程安全**：回调在 hook 线程（消息循环内）执行 → channel 投递，无共享可变状态。
2. **modernc.org/sqlite 并发**：现有 Store 已有 mutex；新增写入走同一把锁。
3. **WinRT 媒体**：已决定降级为 WASAPI 主力，风险消除。
4. **Windows 消息循环与托盘并存**：托盘已有自己的窗口/循环（`internal/tray/windows.go`），活动泵独立线程独立窗口，互不干扰。
5. **休眠后 tick 漂移**：泵投递 Suspend/Resume 事件，主循环按 `time.Since(lastTick)` 实测间隔计时，超过 gapFactor×interval 视为不可信，按 last_input 收口。

## 8. 实施阶段

- [x] 阶段 0：阅读现有工程 + 参考项目源码 + 本设计文档
- [x] 阶段 1：基础修复（回绕、tick 实测间隔、ReminderTriggered 计时、并发；休眠恢复由泵事件处理）
- [x] 阶段 2：前台应用检测 + 事件泵 + tracker + DB 迁移 v1 + 会话落库
- [x] 阶段 3：锁屏/电源事件（泵消费端）+ WASAPI 音频源（手写 COM vtable，降级安全）
- [x] 阶段 4：提醒引擎三模式（classic/smart/lenient，DetectPresence 纯函数 + 单测）
- [x] 阶段 5：Web 控制中心升级（/api/app-usage、/api/app-timeline、应用排行+时间轴面板、活动检测设置组、locale 双语）
- [x] 阶段 6：桌面控制中心（Tauri 2 无边框窗口替代浏览器；Toki 风格 rail + 总览/应用/设置三视图；图表/时间轴/统计拆分为独立资源）

**阶段 6 说明**：`internal/desktop` 启动随主程序一起发布的 Tauri 2 独立壳，壳加载同一套本地 HTTP 服务；Tauri 单实例插件负责在托盘再次打开时恢复并聚焦窗口。页面自绘标题栏，`data-tauri-drag-region` 使用系统原生拖动与双击最大化，窗口按钮通过 Tauri Window API 操作；前端调用 `show_main_window` 在初始化结束后显示窗口，初始化失败时也显示错误提示。`/api/*` 不变；前端拆成 `desktop.js`（外壳/状态/设置）、`stats-view.js`（活动统计）、`charts.js`（应用排行/时间轴）、`desktop.css` 等，用 hash 路由在总览、应用、设置间切换。

剩余：长时间运行稳定性实测、真实库切换 smart 模式、界面视觉效果确认。
