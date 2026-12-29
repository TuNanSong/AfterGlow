import AppKit
import Darwin
import EventKit
import Foundation
import LocalAuthentication
import UserNotifications

enum RemindersAuthState: Equatable {
    case authorized
    case writeOnly
    case notDetermined
    case denied

    var label: String {
        switch self {
        case .authorized: return "已授权"
        case .writeOnly: return "需升级完全权限"
        case .notDetermined: return "待授权"
        case .denied: return "未开启"
        }
    }
}

struct MCPClientTarget: Identifiable, Sendable {
    let id: String
    let name: String
    let configURL: URL
    var isInstalledDir: Bool
    var isRegistered: Bool
}

@MainActor
final class CompanionStore: ObservableObject {
    @Published var envConfig: CompanionEnvConfig
    @Published var prefs: AppPreferences
    @Published var pulse: PulseSnapshot?
    @Published var connectionError: String?
    @Published var configWarning: String?
    @Published private(set) var isLoading = false
    @Published private(set) var isPairing = false
    @Published private(set) var isCheckingIn = false
    @Published var isSyncingCycle = false
    @Published var actionFeedback: String?
    @Published var actionFeedbackIsError = false
    @Published var remindersAuth: RemindersAuthState = .notDetermined
    @Published var mcpTargets: [MCPClientTarget] = []
    @Published var passiveTokenRejected = false

    private lazy var eventStore = EKEventStore()
    private let readPulse: (CompanionEnvConfig) async throws -> PulseSnapshot
    private var backgroundTimer: Timer?
    private var fastPollTimer: Timer?
    private var fastPollGeneration = 0
    private var armedRequestGeneration = 0
    private var feedbackGeneration = 0
    private var activeHelperProcess: Process?
    private var wakeObserver: NSObjectProtocol?
    private var lastPulseFetchAt: Date?
    private var configurationGeneration = 0
    private var reloadGeneration = 0
    private var pendingNotification: String?

    var onRequestOpenWelcome: (() -> Void)?

    /// The designated initializer has no side effects. App startup owns the disk, timer
    /// and notification work, while tests can drive the same UI from synthetic data.
    init(
        configuration: CompanionEnvConfig,
        preferences: AppPreferences,
        readPulse: @escaping (CompanionEnvConfig) async throws -> PulseSnapshot
    ) {
        self.envConfig = configuration
        self.prefs = preferences
        self.readPulse = readPulse
    }

    convenience init() {
        let loaded = AGConfigStorage.loadEnvConfigStrict()
        self.init(
            configuration: loaded.config,
            preferences: AGConfigStorage.loadPreferences(),
            readPulse: { try await CompanionConnection.pulse(for: $0) }
        )
        self.configWarning = loaded.warning
        self.prefs.launchAtLogin = Self.isLaunchAgentInstalled()
        reconcileArmedScope()
        refreshRemindersAuthStatus()
        refreshMCPTargets()
        startBackgroundSchedule()
        observeSystemWake()
        if envConfig.isConfigured {
            Task { await refreshPulse() }
        }
    }

    private func reconcileArmedScope() {
        if prefs.armedCleanup && (!envConfig.isConfigured || prefs.armedScopeHash != envConfig.armedScopeHash) {
            prefs.armedCleanup = false
            prefs.armedScopeHash = ""
            try? AGConfigStorage.savePreferences(prefs)
        }
    }

    private func observeSystemWake() {
        wakeObserver = NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.didWakeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor in
                guard let self, self.envConfig.isConfigured else { return }
                await self.refreshPulse()
                await self.runCompanionCycleOnce(silent: true)
            }
        }
    }

    func terminateActiveHelper() {
        if let proc = activeHelperProcess, proc.isRunning {
            proc.terminate()
        }
        activeHelperProcess = nil
    }

    // MARK: - Helper Binary Resolution

    static func bundledHelperURL(_ name: String) -> URL? {
        let bundled = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/\(name)")
        if FileManager.default.isExecutableFile(atPath: bundled.path) {
            return bundled
        }
        let appCandidates = [
            URL(fileURLWithPath: "/Applications/AfterGlow Companion.app/Contents/Helpers/\(name)"),
            FileManager.default.homeDirectoryForCurrentUser
                .appendingPathComponent("Applications/AfterGlow Companion.app/Contents/Helpers/\(name)"),
        ]
        for cand in appCandidates where FileManager.default.isExecutableFile(atPath: cand.path) {
            return cand
        }
        return nil
    }

    // MARK: - Pairing & Config Reload

    func replaceConfiguration(_ config: CompanionEnvConfig, warning: String?, force: Bool = false) {
        if force || config != envConfig {
            configurationGeneration += 1
            armedRequestGeneration += 1
            fastPollGeneration += 1
            fastPollTimer?.invalidate()
            fastPollTimer = nil
            terminateActiveHelper()
            isSyncingCycle = false
            isLoading = false
            isCheckingIn = false
            lastPulseFetchAt = nil
            pulse = nil
            connectionError = nil
            passiveTokenRejected = false
            actionFeedback = nil
            pendingNotification = nil
            mcpTargets = []
            envConfig = config
        }
        configWarning = warning
        reconcileArmedScope()
    }

    /// Non-blocking refresh triggered right after opening the menu bar popover so the UI never stutters on click.
    func reloadLocalConfigAsync(throttlePulseSec: TimeInterval = 0) async {
        reloadGeneration += 1
        let request = reloadGeneration
        let loaded = await Task.detached(priority: .userInitiated) {
            AGConfigStorage.loadEnvConfigStrict()
        }.value
        guard request == reloadGeneration else { return }
        replaceConfiguration(loaded.config, warning: loaded.warning)
        refreshRemindersAuthStatus()
        guard envConfig.isConfigured else { return }

        let expectedURL = envConfig.url.trimmingCharacters(in: .whitespacesAndNewlines)
        let expectedToken = envConfig.agentToken.trimmingCharacters(in: .whitespacesAndNewlines)
        let targets = await Task.detached(priority: .userInitiated) {
            CompanionStore.scanMCPTargets(expectedURL: expectedURL, expectedToken: expectedToken)
        }.value
        guard request == reloadGeneration else { return }
        mcpTargets = targets

        if throttlePulseSec > 0, let last = lastPulseFetchAt, isVerifiedConnected,
           (0..<throttlePulseSec).contains(Date().timeIntervalSince(last)) {
            return
        }
        await refreshPulse()
    }

    func applyPairingCode(_ rawCode: String) async -> Result<String, Error> {
        guard !isPairing else { return .failure(CompanionConnectionError.configurationChanged) }
        isPairing = true
        defer { isPairing = false }
        let generation = configurationGeneration
        do {
            let proposal = try PairingProposal(code: rawCode, reminderHour: envConfig.reminderHour)
            let verified = try await proposal.verifyAndSave(fetch: readPulse) { config in
                // A downloaded configuration script could have replaced the old file during verification.
                let disk = AGConfigStorage.loadEnvConfigStrict()
                guard generation == configurationGeneration, disk.warning == nil, disk.config == envConfig else {
                    throw CompanionConnectionError.configurationChanged
                }
                if prefs.armedCleanup {
                    var locked = prefs
                    locked.armedCleanup = false
                    locked.armedScopeHash = ""
                    try AGConfigStorage.savePreferences(locked)
                    prefs = locked
                    terminateActiveHelper()
                }
                try AGConfigStorage.saveEnvConfig(config)
            }
            reloadGeneration += 1
            replaceConfiguration(proposal.config, warning: nil, force: true)
            prefs.lastAlertEpochNotified = -1
            prefs.lastStrongWarnDateKey = ""
            do {
                try AGConfigStorage.savePreferences(prefs)
            } catch {
                setFeedback("连接已保存，但提醒偏好保存失败。请检查本机配置目录。", isError: true)
            }
            refreshMCPTargets()
            acceptPulse(verified)
            if prefs.onboardingCompleted {
                Task { await self.runCompanionCycleOnce(silent: true) }
            }
            return .success("已连接到 \(proposal.config.displayHost)")
        } catch {
            return .failure(error)
        }
    }

    func markOnboardingComplete() -> Bool {
        let firstConnection = !prefs.onboardingCompleted
        var next = prefs
        next.onboardingCompleted = true
        do {
            try AGConfigStorage.savePreferences(next)
            prefs = next
            if isVerifiedConnected {
                requestNotificationPermissionAfterPairing()
                if firstConnection { Task { await self.runCompanionCycleOnce(silent: true) } }
            }
            return true
        } catch {
            setFeedback("无法保存设置，请检查本机配置目录。", isError: true)
            return false
        }
    }

    // MARK: - Pulse & Check-in

    var isVerifiedConnected: Bool {
        envConfig.isConfigured && pulse != nil && connectionError == nil
    }

    enum PassiveAvailability: String {
        case notEnabled = "未开启"
        case rejected = "需重新配对"
        case offline = "待连接"
        case unavailable = "当前不可用"
        case checkinRequired = "需本人签到"
        case enabled = "已开启"
    }

    var passiveAvailability: PassiveAvailability {
        guard !passiveTokenRejected else { return .rejected }
        guard !envConfig.passiveToken.isEmpty, prefs.autoPassiveKeepalive else { return .notEnabled }
        guard isVerifiedConnected, let pulse else { return .offline }
        if !pulse.isActive { return .unavailable }
        return pulse.strongCheckinDue ? .checkinRequired : .enabled
    }

    var canCheckInPassively: Bool {
        isVerifiedConnected && pulse?.isActive == true && pulse?.strongCheckinDue == false &&
            !envConfig.passiveToken.isEmpty &&
            !passiveTokenRejected && !isCheckingIn && !isPairing && !isLoading
    }

    private func acceptPulse(_ snapshot: PulseSnapshot) {
        pulse = snapshot
        lastPulseFetchAt = Date()
        connectionError = nil
        evaluateNotificationsIfNeeded(snapshot)
    }

    func refreshPulse() async {
        guard envConfig.isConfigured else {
            pulse = nil
            connectionError = configWarning
            return
        }
        guard !isLoading else { return }
        let generation = configurationGeneration
        isLoading = true
        defer {
            if generation == configurationGeneration { isLoading = false }
        }
        do {
            let snapshot = try await readPulse(envConfig)
            guard generation == configurationGeneration else { return }
            acceptPulse(snapshot)
        } catch {
            guard generation == configurationGeneration else { return }
            pulse = nil
            connectionError = error.localizedDescription
        }
    }

    /// Scheme A quick action: passive keep-alive (extends regular deadline, NEVER resets strong verification clock).
    func sendQuickPassiveKeepAlive() async {
        guard envConfig.isConfigured else {
            setFeedback("请先完成配对连接", isError: true)
            return
        }
        let passiveTok = envConfig.passiveToken.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !passiveTok.isEmpty else {
            setFeedback("未配置自动续期令牌，请点「本人签到」去网页强签到或在网页重新生成伴侣配置", isError: true)
            return
        }
        guard let base = URL(string: envConfig.url.trimmingCharacters(in: .whitespacesAndNewlines)),
              let endpoint = URL(string: "/api/v1/pulse/passive-checkin", relativeTo: base) else {
            setFeedback("服务器地址无效", isError: true)
            return
        }

        guard canCheckInPassively else { return }
        let previousAlive = pulse?.last_alive_utc
        let generation = configurationGeneration
        isCheckingIn = true
        defer {
            if generation == configurationGeneration { isCheckingIn = false }
        }
        var req = URLRequest(url: endpoint)
        req.httpMethod = "POST"
        req.timeoutInterval = 12
        req.setValue("Bearer \(passiveTok)", forHTTPHeaderField: "Authorization")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")

        do {
            let (data, resp) = try await CompanionConnection.session.data(for: req)
            guard generation == configurationGeneration else { return }
            guard let http = resp as? HTTPURLResponse else {
                setFeedback("续期请求无响应", isError: true)
                return
            }
            let envelope = try? JSONDecoder().decode(APIEnvelope<PassiveCheckinData>.self, from: data)
            switch http.statusCode {
            case 200..<300:
                if let env = envelope, env.ok, let body = env.data, body.status == "ACTIVE" {
                    passiveTokenRejected = false
                    setFeedback(body.receiptText(previous: previousAlive), isError: false)
                } else {
                    setFeedback("本次未确认日常续期，请在控制台核对状态。", isError: true)
                }
                await refreshPulse()
            case 401:
                passiveTokenRejected = true
                setFeedback("自动续期令牌已失效或已吊销，请回网页重新生成伴侣配置", isError: true)
                await refreshPulse()
            case 403:
                setFeedback("已到本人复核期限，请点「本人签到」完成主动签到。", isError: true)
                await refreshPulse()
            case 409:
                setFeedback("当前状态无法日常续期，请核对控制台。", isError: true)
                await refreshPulse()
            case 429:
                setFeedback("请求过于频繁，请稍后再试", isError: true)
            default:
                setFeedback(envelope?.error?.message ?? "续期失败（HTTP \(http.statusCode)）", isError: true)
            }
        } catch {
            guard generation == configurationGeneration else { return }
            setFeedback("暂未收到续期回执，请刷新控制台状态。", isError: true)
        }
    }

    /// Scheme A strong check-in: opens /quick-checkin (rewriting 127.0.0.1 -> localhost for WebAuthn Passkey)
    /// and fast-polls safely with generation guard until last_active_checkin_utc advances.
    func openStrongBiometricCheckin() {
        guard envConfig.isConfigured,
              let base = URL(string: envConfig.passkeyFriendlyConsoleURL),
              let url = URL(string: "/quick-checkin", relativeTo: base) else {
            setFeedback("请先配置安全的控制台网址", isError: true)
            return
        }
        guard NSWorkspace.shared.open(url) else {
            setFeedback("未能打开浏览器，请手动登录控制台。", isError: true)
            return
        }
        setFeedback("已打开快速报平安页，请按网页提示完成签到。", isError: false)
        startFastPollAfterStrongCheckin()
    }

    func openWebConsole() {
        guard envConfig.isConfigured,
              let url = URL(string: envConfig.passkeyFriendlyConsoleURL) else {
            setFeedback("请先完成配对连接", isError: true)
            return
        }
        if !NSWorkspace.shared.open(url) {
            setFeedback("未能打开浏览器，请手动登录控制台。", isError: true)
        }
    }

    private func startFastPollAfterStrongCheckin() {
        fastPollTimer?.invalidate()
        fastPollGeneration += 1
        let gen = fastPollGeneration
        let baselineActiveUTC = pulse?.last_active_checkin_utc
        var remaining = 30

        fastPollTimer = Timer.scheduledTimer(withTimeInterval: 3.0, repeats: true) { [weak self] timer in
            guard let self else {
                timer.invalidate()
                return
            }
            Task { @MainActor in
                guard self.fastPollGeneration == gen else {
                    timer.invalidate()
                    return
                }
                remaining -= 1
                await self.refreshPulse()
                guard self.fastPollGeneration == gen else {
                    timer.invalidate()
                    return
                }
                if self.pulse?.isActive == true,
                   let baseline = PulseSnapshot.parseUTC(baselineActiveUTC),
                   let current = PulseSnapshot.parseUTC(self.pulse?.last_active_checkin_utc),
                   current > baseline {
                    self.setFeedback("控制台已记录新的主动签到。", isError: false)
                    timer.invalidate()
                    self.fastPollTimer = nil
                    await self.runCompanionCycleOnce(silent: true)
                } else if remaining <= 0 {
                    timer.invalidate()
                    self.fastPollTimer = nil
                }
            }
        }
    }

    // MARK: - Background Companion Cycle (Sanitized Env, Non-Deadlocking Pipe, Timeout)

    func startBackgroundSchedule() {
        backgroundTimer?.invalidate()
        backgroundTimer = Timer.scheduledTimer(withTimeInterval: 15 * 60, repeats: true) { [weak self] _ in
            guard let self else { return }
            Task { @MainActor in
                guard self.envConfig.isConfigured else { return }
                await self.runCompanionCycleOnce(silent: true)
            }
        }
    }

    func runCompanionCycleOnce(silent: Bool = false) async {
        guard envConfig.isConfigured else {
            if !silent { setFeedback("请先完成配对连接", isError: true) }
            return
        }
        guard let helperURL = Self.bundledHelperURL("afterglow-companion") else {
            if !silent { setFeedback("未找到内置伴侣引擎，请重新安装 AfterGlow Companion.app", isError: true) }
            await refreshPulse()
            return
        }
        if isSyncingCycle { return }
        let generation = configurationGeneration
        isSyncingCycle = true
        defer {
            if generation == configurationGeneration { isSyncingCycle = false }
        }

        reconcileArmedScope()
        let effectiveArmed = prefs.armedCleanup && prefs.armedScopeHash == envConfig.armedScopeHash

        var args = [
            "run", "--once",
            "--reminder-days", "\(envConfig.reminderDays)",
            "--reminder-hour", "\(envConfig.reminderHour)",
        ]
        if !prefs.onboardingCompleted || !prefs.autoPassiveKeepalive || passiveTokenRejected || envConfig.passiveToken.isEmpty {
            args.append("--enable-passive-checkin=false")
        }
        if !prefs.syncAppleReminders || remindersAuth != .authorized {
            args.append("--enable-reminders=false")
        }
        if FileManager.default.fileExists(atPath: AGConfigStorage.claimKeyFileURL.path) {
            args.append(contentsOf: ["--claim-key-file", AGConfigStorage.claimKeyFileURL.path])
        }
        if !envConfig.allowedRoots.isEmpty {
            args.append("--enable-whitelist-fs")
        }
        if effectiveArmed {
            args.append("--armed")
        }

        // Strict minimal env: NEVER inherit stale AFTERGLOW_* from parent shell so companion.env is always authoritative!
        let parentEnv = ProcessInfo.processInfo.environment
        var childEnv: [String: String] = [:]
        for k in ["PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR", "TERM"] {
            if let v = parentEnv[k] { childEnv[k] = v }
        }
        childEnv["AFTERGLOW_ENV_FILE"] = AGConfigStorage.envFileURL.path
        if let remBin = Self.bundledHelperURL("afterglow-reminders")?.path {
            childEnv["AFTERGLOW_REMINDERS_BIN"] = remBin
        }

        let proc = Process()
        proc.executableURL = helperURL
        proc.arguments = args
        proc.environment = childEnv

        let pipe = Pipe()
        proc.standardOutput = pipe
        proc.standardError = pipe

        // Non-deadlocking bounded async pipe drain (Swift 6 Sendable-safe)
        final class PipeDrainBox: @unchecked Sendable {
            private let lock = NSLock()
            private let cap: Int
            private var data = Data()
            init(cap: Int) { self.cap = cap }
            func append(_ chunk: Data) {
                lock.lock(); defer { lock.unlock() }
                if data.count < cap {
                    let take = min(chunk.count, cap - data.count)
                    data.append(chunk.prefix(take))
                }
            }
        }
        let drainBox = PipeDrainBox(cap: 256 * 1024)
        pipe.fileHandleForReading.readabilityHandler = { handle in
            let chunk = handle.availableData
            if !chunk.isEmpty {
                drainBox.append(chunk)
            }
        }

        activeHelperProcess = proc
        let exitCode: Int32 = await withCheckedContinuation { continuation in
            let resumed = NSLock()
            var didResume = false
            let finish: (Int32) -> Void = { code in
                resumed.lock()
                let shouldResume = !didResume
                didResume = true
                resumed.unlock()
                guard shouldResume else { return }
                pipe.fileHandleForReading.readabilityHandler = nil
                continuation.resume(returning: code)
            }

            proc.terminationHandler = { p in
                finish(p.terminationStatus)
            }

            do {
                try proc.run()
            } catch {
                finish(-1)
                return
            }

            // Hard 120s timeout for routine check cycles (never hang isSyncingCycle forever)
            DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + 120) {
                if proc.isRunning {
                    proc.terminate()
                    finish(-2)
                }
            }
        }
        if activeHelperProcess === proc {
            activeHelperProcess = nil
        }

        guard generation == configurationGeneration else { return }
        if exitCode == 0 {
            // The helper can successfully send a heartbeat even when a reminder write was skipped.
            if !silent { setFeedback("本机心跳已上报。可在网页查看各项同步结果。", isError: false) }
        } else if exitCode == -2 {
            if !silent { setFeedback("本机自检超时，请检查网络并回网页核对状态", isError: true) }
        } else if !silent {
            setFeedback("自检未通过（退出码 \(exitCode)），请核对网络与配对状态", isError: true)
        }
        await refreshPulse()
    }

    // MARK: - Native Apple Reminders (EventKit — Unified Bundle TCC)

    func refreshRemindersAuthStatus() {
        let status = EKEventStore.authorizationStatus(for: .reminder)
        if #available(macOS 14.0, *) {
            switch status {
            case .fullAccess: remindersAuth = .authorized
            case .writeOnly: remindersAuth = .writeOnly
            case .notDetermined: remindersAuth = .notDetermined
            default: remindersAuth = .denied
            }
        } else {
            switch status {
            case .authorized: remindersAuth = .authorized
            case .notDetermined: remindersAuth = .notDetermined
            default: remindersAuth = .denied
            }
        }
    }

    func requestRemindersAccess() {
        if remindersAuth == .denied {
            if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Reminders") {
                NSWorkspace.shared.open(url)
            }
            setFeedback("请在系统设置 → 隐私与安全性 → 提醒事项中勾选 AfterGlow 伴侣", isError: false)
            return
        }
        if #available(macOS 14.0, *) {
            eventStore.requestFullAccessToReminders { [weak self] granted, _ in
                Task { @MainActor in
                    self?.refreshRemindersAuthStatus()
                    if granted {
                        self?.setFeedback("已获得 Apple 提醒事项完全权限 ✓", isError: false)
                        await self?.runCompanionCycleOnce(silent: true)
                    } else {
                        self?.setFeedback("未授予提醒事项权限，可在系统设置 → 隐私与安全性中随时开启", isError: true)
                    }
                }
            }
        } else {
            eventStore.requestAccess(to: .reminder) { [weak self] granted, _ in
                Task { @MainActor in
                    self?.refreshRemindersAuthStatus()
                    if granted {
                        self?.setFeedback("已获得 Apple 提醒事项权限 ✓", isError: false)
                        await self?.runCompanionCycleOnce(silent: true)
                    } else {
                        self?.setFeedback("未授予提醒事项权限，可在系统设置 → 隐私与安全性中随时开启", isError: true)
                    }
                }
            }
        }
    }

    // MARK: - High-Risk Whitelist Cleanup Safety Lock (Scoped + Touch ID + Confirmation + Process Stop)

    func setArmedCleanup(_ wantArmed: Bool) {
        armedRequestGeneration += 1
        let gen = armedRequestGeneration

        if !wantArmed {
            terminateActiveHelper()
            prefs.armedCleanup = false
            prefs.armedScopeHash = ""
            do {
                try AGConfigStorage.savePreferences(prefs)
                setFeedback("已重新锁定安全锁并停止进行中的检查（本机绝不删除任何文件）", isError: false)
            } catch {
                setFeedback("保存安全锁状态失败：\(error.localizedDescription)", isError: true)
            }
            return
        }

        guard envConfig.isConfigured else {
            prefs.armedCleanup = false
            setFeedback("请先完成配对连接再管理安全锁", isError: true)
            return
        }

        let ctx = LAContext()
        ctx.localizedReason = "验证本人身份以解除 AfterGlow 白名单清理安全锁"
        var authErr: NSError?
        guard ctx.canEvaluatePolicy(.deviceOwnerAuthentication, error: &authErr) else {
            prefs.armedCleanup = false
            setFeedback("当前设备无法执行本机身份验证，已保持安全锁锁定", isError: true)
            return
        }

        let targetHost = envConfig.displayHost
        let targetRoots = envConfig.allowedRoots.isEmpty ? "（当前未配置白名单目录）" : envConfig.allowedRoots
        let expectedScopeHash = envConfig.armedScopeHash

        ctx.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: "解除高危白名单清理安全锁前，须确认是你本人操作") { [weak self] ok, _ in
            Task { @MainActor in
                guard let self, self.armedRequestGeneration == gen else { return }
                guard ok else {
                    self.prefs.armedCleanup = false
                    self.setFeedback("已取消身份验证，安全锁保持锁定", isError: false)
                    return
                }
                let alert = NSAlert()
                alert.alertStyle = .critical
                alert.messageText = "确认解除「白名单清理安全锁」？"
                alert.informativeText = """
                目标控制台：\(targetHost)
                生效白名单目录：\(targetRoots)

                平时平安期间绝对不会删除任何文件；但一旦你的账户确认进入最终交接，伴侣将按签名指令对上述指定目录真实执行清理。更换服务器或白名单后安全锁将自动重新锁定。

                如果不确定，建议保持「锁定」。
                """
                alert.addButton(withTitle: "保持锁定（安全）")
                alert.addButton(withTitle: "我已了解，确认解除")
                NSApp.activate(ignoringOtherApps: true)
                let response = alert.runModal()
                guard self.armedRequestGeneration == gen else { return }
                if response == .alertSecondButtonReturn {
                    self.prefs.armedCleanup = true
                    self.prefs.armedScopeHash = expectedScopeHash
                    do {
                        try AGConfigStorage.savePreferences(self.prefs)
                        self.setFeedback("已解除白名单清理安全锁（已绑定当前服务器与白名单，平时绝不动本机文件）", isError: false)
                    } catch {
                        self.prefs.armedCleanup = false
                        self.prefs.armedScopeHash = ""
                        self.setFeedback("保存安全锁状态失败：\(error.localizedDescription)", isError: true)
                    }
                } else {
                    self.prefs.armedCleanup = false
                    self.setFeedback("已保持安全锁锁定", isError: false)
                }
            }
        }
    }

    // MARK: - Launch at Login (0600 LaunchAgent + launchctl bootstrap/bootout)

    static var launchAgentURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/LaunchAgents/io.afterglow.companion.app.plist")
    }

    static func isLaunchAgentInstalled() -> Bool {
        FileManager.default.fileExists(atPath: launchAgentURL.path)
    }

    private func runLaunchctl(_ args: [String]) {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/bin/launchctl")
        proc.arguments = args
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        try? proc.run()
        proc.waitUntilExit()
    }

    func setLaunchAtLogin(_ enabled: Bool) {
        let fm = FileManager.default
        let plistURL = Self.launchAgentURL
        let domain = "gui/\(getuid())"
        if !enabled {
            runLaunchctl(["bootout", "\(domain)/io.afterglow.companion.app"])
            try? fm.removeItem(at: plistURL)
            prefs.launchAtLogin = false
            try? AGConfigStorage.savePreferences(prefs)
            setFeedback("已关闭开机自动启动", isError: false)
            return
        }
        let execPath = Bundle.main.executablePath ?? "/Applications/AfterGlow Companion.app/Contents/MacOS/AfterGlowCompanion"
        let plist: [String: Any] = [
            "Label": "io.afterglow.companion.app",
            "ProgramArguments": [execPath],
            "RunAtLoad": true,
            "KeepAlive": false,
            "ProcessType": "Interactive",
            "Umask": 63,
        ]
        do {
            let dir = plistURL.deletingLastPathComponent()
            if !fm.fileExists(atPath: dir.path) {
                try fm.createDirectory(at: dir, withIntermediateDirectories: true)
            }
            let data = try PropertyListSerialization.data(fromPropertyList: plist, format: .xml, options: 0)
            try AGConfigStorage.writeFileAtomically0600(data, to: plistURL)
            runLaunchctl(["bootout", "\(domain)/io.afterglow.companion.app"])
            runLaunchctl(["bootstrap", domain, plistURL.path])
            prefs.launchAtLogin = true
            try? AGConfigStorage.savePreferences(prefs)
            setFeedback("已开启开机自动启动 ✓", isError: false)
        } catch {
            prefs.launchAtLogin = false
            setFeedback("设置开机自启失败：\(error.localizedDescription)", isError: true)
        }
    }

    func updateTogglePreference(_ update: (inout AppPreferences) -> Void) {
        var next = prefs
        update(&next)
        do {
            try AGConfigStorage.savePreferences(next)
            prefs = next
        } catch {
            setFeedback("保存偏好失败：\(error.localizedDescription)", isError: true)
        }
    }

    // MARK: - Safe Least-Privilege MCP Registration (JSON for Antigravity/Cursor, TOML for Codex)

    nonisolated private static func codexConfigURL() -> URL {
        if let customHome = ProcessInfo.processInfo.environment["CODEX_HOME"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !customHome.isEmpty {
            return URL(fileURLWithPath: customHome).appendingPathComponent("config.toml")
        }
        return FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".codex/config.toml")
    }

    func refreshMCPTargets() {
        guard envConfig.isConfigured else {
            mcpTargets = []
            return
        }
        let expectedURL = envConfig.url.trimmingCharacters(in: .whitespacesAndNewlines)
        let expectedToken = envConfig.agentToken.trimmingCharacters(in: .whitespacesAndNewlines)
        mcpTargets = Self.scanMCPTargets(expectedURL: expectedURL, expectedToken: expectedToken)
    }

    nonisolated private static func scanMCPTargets(expectedURL: String, expectedToken: String) -> [MCPClientTarget] {
        let home = FileManager.default.homeDirectoryForCurrentUser
        let defs: [(String, String, URL)] = [
            ("antigravity", "Antigravity", home.appendingPathComponent(".gemini/antigravity/mcp_config.json")),
            ("cursor", "Cursor", home.appendingPathComponent(".cursor/mcp.json")),
            ("codex", "Codex", Self.codexConfigURL()),
        ]
        return defs.map { (id, name, url) in
            let dirExists = FileManager.default.fileExists(atPath: url.deletingLastPathComponent().path)
            let registered = id == "codex"
                ? Self.checkCodexMCPRegistered(at: url, expectedURL: expectedURL, expectedToken: expectedToken)
                : Self.checkMCPRegistered(at: url, expectedURL: expectedURL, expectedToken: expectedToken)
            return MCPClientTarget(id: id, name: name, configURL: url, isInstalledDir: dirExists, isRegistered: registered)
        }
    }

    nonisolated private static func checkMCPRegistered(at url: URL, expectedURL: String, expectedToken: String) -> Bool {
        guard let data = try? Data(contentsOf: url),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let servers = obj["mcpServers"] as? [String: Any],
              let ag = servers["afterglow"] as? [String: Any],
              let cmd = ag["command"] as? String,
              FileManager.default.isExecutableFile(atPath: cmd),
              let env = ag["env"] as? [String: String],
              let tok = env["AFTERGLOW_AGENT_TOKEN"], !tok.isEmpty else {
            return false
        }
        if !expectedURL.isEmpty, env["AFTERGLOW_URL"] != expectedURL {
            return false
        }
        if !expectedToken.isEmpty, tok != expectedToken {
            return false
        }
        return true
    }

    /// Strips TOML `#` inline comments strictly outside single/double quoted strings.
    nonisolated private static func stripTOMLComment(_ raw: String) -> String {
        var inDouble = false
        var inSingle = false
        var escaped = false
        var out = ""
        for ch in raw {
            if inDouble {
                out.append(ch)
                if escaped {
                    escaped = false
                } else if ch == "\\" {
                    escaped = true
                } else if ch == "\"" {
                    inDouble = false
                }
            } else if inSingle {
                out.append(ch)
                if ch == "'" {
                    inSingle = false
                }
            } else {
                if ch == "#" {
                    break
                } else if ch == "\"" {
                    inDouble = true
                    out.append(ch)
                } else if ch == "'" {
                    inSingle = true
                    out.append(ch)
                } else {
                    out.append(ch)
                }
            }
        }
        return out.trimmingCharacters(in: .whitespaces)
    }

    nonisolated private static func unquoteTOMLString(_ raw: String) -> String {
        let s = Self.stripTOMLComment(raw)
        if s.hasPrefix("\"") && s.hasSuffix("\"") && s.count >= 2 {
            let inner = String(s.dropFirst().dropLast())
            var out = ""
            var i = inner.startIndex
            while i < inner.endIndex {
                let ch = inner[i]
                if ch == "\\" && inner.index(after: i) < inner.endIndex {
                    let nextIdx = inner.index(after: i)
                    switch inner[nextIdx] {
                    case "\"": out.append("\"")
                    case "\\": out.append("\\")
                    case "n": out.append("\n")
                    case "r": out.append("\r")
                    case "t": out.append("\t")
                    default:
                        out.append(ch)
                        out.append(inner[nextIdx])
                    }
                    i = inner.index(after: nextIdx)
                } else {
                    out.append(ch)
                    i = inner.index(after: i)
                }
            }
            return out
        }
        if s.hasPrefix("'") && s.hasSuffix("'") && s.count >= 2 {
            return String(s.dropFirst().dropLast())
        }
        return s
    }

    nonisolated private static func splitTOMLKeyPath(_ raw: String) -> [String] {
        var parts: [String] = []
        var cur = ""
        var inDouble = false
        var inSingle = false
        var escaped = false
        for ch in raw {
            if inDouble {
                cur.append(ch)
                if escaped { escaped = false }
                else if ch == "\\" { escaped = true }
                else if ch == "\"" { inDouble = false }
            } else if inSingle {
                cur.append(ch)
                if ch == "'" { inSingle = false }
            } else if ch == "." {
                let seg = Self.unquoteTOMLString(cur)
                if !seg.isEmpty { parts.append(seg) }
                cur = ""
            } else {
                if ch == "\"" { inDouble = true }
                else if ch == "'" { inSingle = true }
                cur.append(ch)
            }
        }
        let seg = Self.unquoteTOMLString(cur)
        if !seg.isEmpty { parts.append(seg) }
        return parts
    }

    nonisolated private static func parseTOMLHeader(_ strippedLine: String) -> [String]? {
        if strippedLine.hasPrefix("[[") && strippedLine.hasSuffix("]]") && strippedLine.count >= 4 {
            let inner = String(strippedLine.dropFirst(2).dropLast(2))
            let segs = Self.splitTOMLKeyPath(inner)
            return segs.isEmpty ? nil : segs
        }
        if strippedLine.hasPrefix("[") && strippedLine.hasSuffix("]") && strippedLine.count >= 2 {
            let inner = String(strippedLine.dropFirst().dropLast())
            let segs = Self.splitTOMLKeyPath(inner)
            return segs.isEmpty ? nil : segs
        }
        return nil
    }

    private static func isAfterglowTable(_ path: [String]) -> Bool {
        path.count >= 2 && path[0] == "mcp_servers" && path[1] == "afterglow"
    }

    private static func escapeTOMLString(_ raw: String) -> String {
        raw
            .replacingOccurrences(of: "\\", with: "\\\\")
            .replacingOccurrences(of: "\"", with: "\\\"")
            .replacingOccurrences(of: "\n", with: "\\n")
            .replacingOccurrences(of: "\r", with: "\\r")
            .replacingOccurrences(of: "\t", with: "\\t")
    }

    private static func validateTOMLWithPython(_ content: String) -> String? {
        let py = "/usr/bin/python3"
        guard FileManager.default.isExecutableFile(atPath: py) else { return nil }
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: py)
        proc.arguments = ["-c", "import sys\ntry:\n import tomllib\nexcept ImportError:\n sys.exit(0)\ntomllib.loads(sys.stdin.read())"]
        proc.environment = ["PATH": "/usr/bin:/bin", "LANG": "en_US.UTF-8"]
        let inPipe = Pipe()
        let errPipe = Pipe()
        proc.standardInput = inPipe
        proc.standardOutput = Pipe()
        proc.standardError = errPipe
        do {
            try proc.run()
            inPipe.fileHandleForWriting.write(Data(content.utf8))
            try? inPipe.fileHandleForWriting.close()
            proc.waitUntilExit()
            if proc.terminationStatus != 0 {
                let errData = errPipe.fileHandleForReading.readDataToEndOfFile()
                return String(data: errData, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "TOML 语法校验失败"
            }
            return nil
        } catch {
            return nil
        }
    }

    nonisolated private static func checkCodexMCPRegistered(at url: URL, expectedURL: String, expectedToken: String) -> Bool {
        var st = stat()
        guard lstat(url.path, &st) == 0,
              (st.st_mode & S_IFMT) == S_IFREG,
              st.st_uid == getuid(),
              (st.st_mode & 0o077) == 0 else {
            return false
        }
        guard let rawContent = try? String(contentsOf: url, encoding: .utf8) else { return false }
        let normalized = rawContent.replacingOccurrences(of: "\r\n", with: "\n").replacingOccurrences(of: "\r", with: "\n")
        var section: [String] = []
        var command = ""
        var envMap: [String: String] = [:]
        for rawLine in normalized.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = Self.stripTOMLComment(String(rawLine))
            if line.isEmpty { continue }
            if let hdr = Self.parseTOMLHeader(line) {
                section = hdr
                continue
            }
            guard let eq = line.firstIndex(of: "=") else { continue }
            let keyPath = Self.splitTOMLKeyPath(String(line[..<eq]))
            let val = Self.unquoteTOMLString(String(line[line.index(after: eq)...]))
            if section == ["mcp_servers", "afterglow"] && keyPath == ["command"] {
                command = val
            } else if section == ["mcp_servers", "afterglow", "env"] && keyPath.count == 1 {
                envMap[keyPath[0]] = val
            }
        }
        guard !command.isEmpty,
              FileManager.default.isExecutableFile(atPath: command),
              let tok = envMap["AFTERGLOW_AGENT_TOKEN"], !tok.isEmpty else {
            return false
        }
        if !expectedURL.isEmpty, envMap["AFTERGLOW_URL"] != expectedURL {
            return false
        }
        if !expectedToken.isEmpty, tok != expectedToken {
            return false
        }
        return true
    }

    private static func upsertCodexMCPToml(existing: String, command: String, env: [String: String]) throws -> String {
        let normalized = existing.replacingOccurrences(of: "\r\n", with: "\n").replacingOccurrences(of: "\r", with: "\n")
        let lines = normalized.isEmpty ? [] : normalized.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        var kept: [String] = []
        var pendingTrivia: [String] = []
        var currentPath: [String] = []
        var skipping = false

        for rawLine in lines {
            let stripped = Self.stripTOMLComment(rawLine)
            if let hdr = Self.parseTOMLHeader(stripped) {
                if Self.isAfterglowTable(hdr) {
                    // Drop any blank/comment lines that belonged exclusively to a prior afterglow block
                    pendingTrivia.removeAll()
                    currentPath = hdr
                    skipping = true
                    continue
                }
                if skipping {
                    // Preserve leading comments/blank lines right above the next non-afterglow table
                    kept.append(contentsOf: pendingTrivia)
                    pendingTrivia.removeAll()
                    skipping = false
                }
                currentPath = hdr
                kept.append(rawLine)
                continue
            }

            if skipping {
                let trim = rawLine.trimmingCharacters(in: .whitespaces)
                if trim.isEmpty || trim.hasPrefix("#") {
                    pendingTrivia.append(rawLine)
                } else {
                    // Still an active key-value line inside the old afterglow section: discard prior trivia
                    pendingTrivia.removeAll()
                }
                continue
            }

            // Detect inline or dotted definitions of mcp_servers.afterglow that could conflict with appended tables
            if let eq = stripped.firstIndex(of: "=") {
                let keyPath = Self.splitTOMLKeyPath(String(stripped[..<eq]))
                let fullPath = currentPath + keyPath
                if Self.isAfterglowTable(fullPath) {
                    throw NSError(
                        domain: "AfterGlowTOML",
                        code: 1,
                        userInfo: [NSLocalizedDescriptionKey: "现有 config.toml 中包含内联或点分形式的 mcp_servers.afterglow 配置，为避免冲突已中止写入，请手动整理后再试"],
                    )
                }
            }
            kept.append(rawLine)
        }

        while kept.last?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == true {
            kept.removeLast()
        }
        var block: [String] = [
            "[mcp_servers.afterglow]",
            "command = \"\(Self.escapeTOMLString(command))\"",
            "",
            "[mcp_servers.afterglow.env]",
        ]
        for k in env.keys.sorted() {
            if let v = env[k] {
                block.append("\(k) = \"\(Self.escapeTOMLString(v))\"")
            }
        }
        let result = kept.isEmpty
            ? block.joined(separator: "\n") + "\n"
            : kept.joined(separator: "\n") + "\n\n" + block.joined(separator: "\n") + "\n"
        if let errMsg = Self.validateTOMLWithPython(result) {
            throw NSError(
                domain: "AfterGlowTOML",
                code: 2,
                userInfo: [NSLocalizedDescriptionKey: "写入前 TOML 语法自检未通过（已保留原文件）：\(errMsg)"],
            )
        }
        return result
    }

    func registerMCP(for target: MCPClientTarget) {
        guard isVerifiedConnected else {
            setFeedback("请先连接控制台再写入 MCP 配置", isError: true)
            return
        }
        guard let mcpURL = Self.bundledHelperURL("afterglow-mcp") else {
            setFeedback("未找到内置 afterglow-mcp，请重新安装 AfterGlow Companion.app", isError: true)
            return
        }

        // Security invariant: least-privilege env only (NEVER put AGCK1 claim_key or passive_token into IDE config)
        let mcpEnv: [String: String] = [
            "AFTERGLOW_URL": envConfig.url,
            "AFTERGLOW_CONSOLE_URL": envConfig.effectiveConsoleURL,
            "AFTERGLOW_AGENT_TOKEN": envConfig.agentToken,
            "AFTERGLOW_REMINDER_DAYS": "\(envConfig.reminderDays)",
            "AFTERGLOW_REMINDER_HOUR": "\(envConfig.reminderHour)",
        ]

        let fm = FileManager.default
        let dir = target.configURL.deletingLastPathComponent()
        do {
            if !fm.fileExists(atPath: dir.path) {
                try fm.createDirectory(at: dir, withIntermediateDirectories: true)
            }
            let outData: Data
            var st = stat()
            let fileExists = (lstat(target.configURL.path, &st) == 0)
            if fileExists {
                guard (st.st_mode & S_IFMT) == S_IFREG, st.st_uid == getuid() else {
                    setFeedback("拒绝写入：\(target.name) 配置文件是符号链接或属主异常", isError: true)
                    return
                }
            }

            let backupStamp = Int(Date().timeIntervalSince1970)
            if target.id == "codex" {
                var existingText = ""
                if fileExists {
                    let existing = try Data(contentsOf: target.configURL)
                    if !existing.isEmpty {
                        guard let text = String(data: existing, encoding: .utf8) else {
                            setFeedback("Codex 配置文件不是 UTF-8 文本，已中止写入", isError: true)
                            return
                        }
                        existingText = text
                        let backupURL = dir.appendingPathComponent("\(target.configURL.lastPathComponent).afterglow.\(backupStamp).bak")
                        try AGConfigStorage.writeFileAtomically0600(existing, to: backupURL)
                    }
                }
                let updatedToml = try Self.upsertCodexMCPToml(existing: existingText, command: mcpURL.path, env: mcpEnv)
                outData = Data(updatedToml.utf8)
            } else {
                var root: [String: Any] = [:]
                if fileExists {
                    let existing = try Data(contentsOf: target.configURL)
                    if !existing.isEmpty {
                        guard let parsed = try JSONSerialization.jsonObject(with: existing) as? [String: Any] else {
                            setFeedback("\(target.name) 现有配置不是标准 JSON 对象（可能含注释），为防覆盖已有配置已中止写入", isError: true)
                            return
                        }
                        root = parsed
                        let backupURL = dir.appendingPathComponent("\(target.configURL.lastPathComponent).afterglow.\(backupStamp).bak")
                        try AGConfigStorage.writeFileAtomically0600(existing, to: backupURL)
                    }
                }
                var servers = (root["mcpServers"] as? [String: Any]) ?? [:]
                servers["afterglow"] = [
                    "command": mcpURL.path,
                    "env": mcpEnv,
                ]
                root["mcpServers"] = servers
                outData = try JSONSerialization.data(withJSONObject: root, options: [.prettyPrinted, .sortedKeys])
            }

            // Atomic POSIX write (0600, never uses replaceItemAt failure path)
            let tmpURL = dir.appendingPathComponent(".\(target.configURL.lastPathComponent).\(UUID().uuidString).tmp")
            let fd = open(tmpURL.path, O_CREAT | O_EXCL | O_WRONLY | O_NOFOLLOW, 0o600)
            guard fd >= 0 else {
                setFeedback("无法创建临时配置文件（errno=\(errno)）", isError: true)
                return
            }
            var writeErr: Int32 = 0
            outData.withUnsafeBytes { rawBuf in
                guard let base = rawBuf.baseAddress else { return }
                var rem = rawBuf.count
                var off = 0
                while rem > 0 {
                    let n = Darwin.write(fd, base.advanced(by: off), rem)
                    if n < 0 { writeErr = errno; break }
                    rem -= n; off += n
                }
            }
            _ = fsync(fd)
            close(fd)
            if writeErr != 0 || rename(tmpURL.path, target.configURL.path) != 0 {
                unlink(tmpURL.path)
                setFeedback("写入 \(target.name) 配置失败，已保留原文件", isError: true)
                return
            }
            refreshMCPTargets()
            setFeedback("已写入 \(target.name) MCP 配置（重启该 AI 客户端即可对话查状态）", isError: false)
        } catch {
            setFeedback("解析或写入 \(target.name) 配置失败（原文件未改动）：\(error.localizedDescription)", isError: true)
        }
    }

    var anyMCPRegistered: Bool {
        envConfig.isConfigured && mcpTargets.contains { $0.isRegistered }
    }

    // MARK: - Formatting & Notifications

    var statusDetail: String {
        if let reason = configWarning ?? connectionError { return reason }
        guard let snapshot = pulse, let fetched = lastPulseFetchAt else {
            return envConfig.isConfigured ? "正在核对控制台状态…" : "连接后可在菜单栏查看报平安期限。"
        }
        return snapshot.countdownSummary(elapsed: Date().timeIntervalSince(fetched))
    }

    private func requestNotificationPermissionAfterPairing() {
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { [weak self] granted, _ in
            Task { @MainActor in
                guard granted, let self, let snapshot = self.pulse else { return }
                self.evaluateNotificationsIfNeeded(snapshot)
            }
        }
    }

    private func evaluateNotificationsIfNeeded(_ snap: PulseSnapshot) {
        guard prefs.onboardingCompleted else { return }
        let key: String
        let dayKey: String?
        let content = UNMutableNotificationContent()
        if !snap.isActive {
            guard snap.state_epoch != prefs.lastAlertEpochNotified else { return }
            dayKey = nil
            key = "stage-\(snap.state_epoch)"
            content.title = "AfterGlow · \(snap.statusDisplayTitle)"
            content.body = snap.actionHint
        } else {
            guard let due = PulseSnapshot.parseUTC(snap.next_strong_checkin_due_utc),
                  let now = PulseSnapshot.parseUTC(snap.server_time_utc),
                  due.timeIntervalSince(now) <= 3 * 86400,
                  let remaining = snap.remaining(until: snap.next_strong_checkin_due_utc) else { return }
            let day = String(ISO8601DateFormatter().string(from: now).prefix(10))
            guard day != prefs.lastStrongWarnDateKey else { return }
            key = "strong-\(day)"
            dayKey = day
            content.title = "AfterGlow · 本人复核\(remaining)"
            content.body = "请通过菜单栏「本人签到」完成确认，日常续期不会延长本人复核期限。"
        }
        guard pendingNotification != key else { return }
        pendingNotification = key
        let generation = configurationGeneration
        content.sound = .default
        let request = UNNotificationRequest(identifier: "afterglow-\(key)", content: content, trigger: nil)
        UNUserNotificationCenter.current().add(request) { [weak self] error in
            Task { @MainActor in
                guard let self, generation == self.configurationGeneration, self.pendingNotification == key else { return }
                self.pendingNotification = nil
                // Retry on the next refresh if permission was denied or the request failed.
                guard error == nil else { return }
                if let dayKey {
                    self.prefs.lastStrongWarnDateKey = dayKey
                } else {
                    self.prefs.lastAlertEpochNotified = snap.state_epoch
                }
                try? AGConfigStorage.savePreferences(self.prefs)
            }
        }
    }

    func setFeedback(_ message: String, isError: Bool) {
        feedbackGeneration += 1
        let gen = feedbackGeneration
        actionFeedback = message
        actionFeedbackIsError = isError
        if !isError {
            Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: 6_000_000_000)
                guard let self, self.feedbackGeneration == gen else { return }
                self.actionFeedback = nil
            }
        }
    }

    func openLogsFolder() {
        try? AGConfigStorage.ensureSecureDirectory()
        NSWorkspace.shared.open(AGConfigStorage.logsDirURL)
    }
}
