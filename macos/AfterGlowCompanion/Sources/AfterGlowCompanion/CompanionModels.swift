import CryptoKit
import Darwin
import Foundation

struct APIEnvelope<T: Decodable>: Decodable {
    let ok: Bool
    let data: T?
    let error: APIErrorDetail?
}

struct APIErrorDetail: Decodable {
    let code: String?
    let message: String?
}

struct PassiveCheckinData: Decodable {
    let status: String
    let last_alive_utc: String?

    /// The server deduplicates multiple successful check-ins on the same day.
    func receiptText(previous: String?) -> String {
        guard let current = PulseSnapshot.parseUTC(last_alive_utc),
              let previous = PulseSnapshot.parseUTC(previous) else {
            return "已收到回执，请刷新查看最新期限。"
        }
        if current <= previous { return "已有报平安记录，本次未延长倒计时。" }
        return "已记录日常续期，本人复核期限不变。"
    }
}

struct CompanionEnvConfig: Equatable {
    var url: String = ""
    var consoleURL: String = ""
    var agentToken: String = ""
    var passiveToken: String = ""
    var ownerSignPub: String = ""
    var webhookSecret: String = ""
    var allowedRoots: String = ""
    var reminderDays: Int = 15
    var reminderHour: Int = 10
    var extraKeys: [(String, String)] = []

    static func == (lhs: CompanionEnvConfig, rhs: CompanionEnvConfig) -> Bool {
        lhs.url == rhs.url &&
        lhs.consoleURL == rhs.consoleURL &&
        lhs.agentToken == rhs.agentToken &&
        lhs.passiveToken == rhs.passiveToken &&
        lhs.ownerSignPub == rhs.ownerSignPub &&
        lhs.webhookSecret == rhs.webhookSecret &&
        lhs.allowedRoots == rhs.allowedRoots &&
        lhs.reminderDays == rhs.reminderDays &&
        lhs.reminderHour == rhs.reminderHour &&
        lhs.extraKeys.elementsEqual(rhs.extraKeys, by: ==)
    }

    var isConfigured: Bool {
        PairingCodeDecoder.isAllowedServerURL(url) &&
        !agentToken.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    var effectiveConsoleURL: String {
        let c = consoleURL.trimmingCharacters(in: .whitespacesAndNewlines)
        if !c.isEmpty && PairingCodeDecoder.isAllowedServerURL(c) {
            return c
        }
        return url.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Rewrites 127.0.0.1 -> localhost when opening WebAuthn Passkey pages in browser.
    var passkeyFriendlyConsoleURL: String {
        let raw = effectiveConsoleURL
        guard var comps = URLComponents(string: raw) else { return raw }
        if comps.host == "127.0.0.1" {
            comps.host = "localhost"
        }
        return comps.string ?? raw
    }

    var displayHost: String {
        guard let u = URL(string: effectiveConsoleURL), let host = u.host else {
            return effectiveConsoleURL
        }
        if let port = u.port {
            return "\(host):\(port)"
        }
        return host
    }

    /// Stable cryptographic scope fingerprint binding armed safety lock to exact server + token + whitelist roots.
    var armedScopeHash: String {
        let normURL = url.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let tokPrefix = String(agentToken.trimmingCharacters(in: .whitespacesAndNewlines).prefix(24))
        let normRoots = allowedRoots
            .split(separator: ",")
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
            .sorted()
            .joined(separator: ",")
        let material = "\(normURL)\n\(tokPrefix)\n\(normRoots)"
        let digest = SHA256.hash(data: Data(material.utf8))
        return digest.map { String(format: "%02x", $0) }.joined()
    }
}

struct AppPreferences: Codable, Equatable {
    var autoPassiveKeepalive: Bool = true
    var syncAppleReminders: Bool = true
    var armedCleanup: Bool = false
    var armedScopeHash: String = ""
    var launchAtLogin: Bool = false
    var onboardingCompleted: Bool = false
    var lastAlertEpochNotified: Int64 = -1
    var lastStrongWarnDateKey: String = ""
}

struct PairingCodePayload: Decodable {
    let v: Int
    let url: String
    let label: String?
    let role: String?
    let agent_token: String
    let passive_token: String?
    let owner_sign_pub: String?
    let allowed_roots: String?
    let reminder_days: Int?
    let strong_recheck_days: Int?
}

struct PulseSnapshot: Decodable {
    let agent_id: String
    let agent_label: String
    let agent_role: String
    let status: String
    let state_epoch: Int64
    let heartbeat_interval_sec: Int64
    let max_passive_streak_sec: Int64
    let last_alive_utc: String
    let last_active_checkin_utc: String
    let next_deadline_utc: String?
    let owner_sign_pub_b64url: String?
    let next_recommended_checkin_utc: String
    let next_strong_checkin_due_utc: String?
    let server_time_utc: String
    let pending_directive_count: Int64

    var isActive: Bool { status == "ACTIVE" }

    var statusDisplayTitle: String {
        switch status {
        case "UNINITIALIZED": return "控制台尚未初始化"
        case "ACTIVE": return "守护计时中"
        case "WARNING": return "已进入预警期"
        case "GRACE": return "已进入冷静确认期"
        case "VERIFICATION": return "亲友核实中"
        case "OBJECTION_WINDOW": return "最终异议窗口"
        case "PAUSED_ANOMALY": return "安全保护暂停中"
        case "REVIEW_REQUIRED": return "需要人工复核"
        case "RELEASING": return "交接已启动"
        case "RELEASE_SUBMITTED": return "交接已提交"
        default: return "状态待核对"
        }
    }
}

enum PairingCodeError: LocalizedError {
    case tooLong
    case invalidPrefix
    case invalidBase64
    case invalidJSON
    case unsupportedVersion(Int)
    case unsafeURL
    case missingToken

    var errorDescription: String? {
        switch self {
        case .tooLong:
            return "配对码长度异常，请确认只复制了单条配对码"
        case .invalidPrefix:
            return "配对码格式不正确，应以 AGPAIR1: 开头"
        case .invalidBase64:
            return "配对码内容不完整，请回到网页重新复制整段配对码"
        case .invalidJSON:
            return "配对码解析失败，请检查是否多粘了换行或空格"
        case .unsupportedVersion(let v):
            return "不支持的配对码版本（v\(v)），请更新桌面伴侣"
        case .unsafeURL:
            return "请从 HTTPS 控制台或本机地址复制配对码，网址无需路径或参数。"
        case .missingToken:
            return "配对码缺少伴侣连接令牌"
        }
    }
}

enum PairingCodeDecoder {
    private static let maxPairingCodeBytes = 8192

    static func decode(_ raw: String) throws -> PairingCodePayload {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.utf8.count <= maxPairingCodeBytes else {
            throw PairingCodeError.tooLong
        }
        guard trimmed.hasPrefix("AGPAIR1:") else {
            throw PairingCodeError.invalidPrefix
        }
        let b64url = String(trimmed.dropFirst("AGPAIR1:".count))
            .trimmingCharacters(in: .whitespacesAndNewlines)
        var b64 = b64url
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let rem = b64.count % 4
        if rem != 0 {
            b64 += String(repeating: "=", count: 4 - rem)
        }
        guard let data = Data(base64Encoded: b64) else {
            throw PairingCodeError.invalidBase64
        }
        let payload: PairingCodePayload
        do {
            payload = try JSONDecoder().decode(PairingCodePayload.self, from: data)
        } catch {
            throw PairingCodeError.invalidJSON
        }
        guard payload.v == 1 else {
            throw PairingCodeError.unsupportedVersion(payload.v)
        }
        guard isAllowedServerURL(payload.url) else {
            throw PairingCodeError.unsafeURL
        }
        guard !payload.agent_token.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            throw PairingCodeError.missingToken
        }
        return payload
    }

    static func isAllowedServerURL(_ raw: String) -> Bool {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.contains(where: { $0.isWhitespace || $0.isNewline }),
              let comps = URLComponents(string: trimmed),
              comps.url != nil,
              comps.path.isEmpty || comps.path == "/",
              comps.query == nil, comps.fragment == nil,
              comps.port.map({ (1...65535).contains($0) }) ?? true,
              comps.user == nil,
              comps.password == nil,
              let scheme = comps.scheme?.lowercased(),
              let host = comps.host?.lowercased(),
              !host.isEmpty else {
            return false
        }
        if scheme == "https" {
            return true
        }
        if scheme == "http" {
            return host == "127.0.0.1" || host == "localhost" || host == "::1" || host == "[::1]"
        }
        return false
    }

    static func normalizeAllowedRoots(_ raw: String) -> String {
        raw.split(separator: ",")
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
            .map { part in
                if part.hasPrefix("$HOME/") {
                    return "~/" + part.dropFirst("$HOME/".count)
                }
                return part
            }
            .joined(separator: ",")
    }
}

enum AGStorageError: LocalizedError {
    case unsafeDirectory(String)
    case unsafeFile(String)
    case ioFailed(String)

    var errorDescription: String? {
        switch self {
        case .unsafeDirectory(let msg): return "本机配置目录安全检查未通过：\(msg)"
        case .unsafeFile(let msg): return "本机配置文件安全检查未通过：\(msg)"
        case .ioFailed(let msg): return "本机文件读写失败：\(msg)"
        }
    }
}

enum AGConfigStorage {
    private static let maxConfigFileBytes = 64 * 1024

    static var afterglowDir: URL {
        FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".afterglow", isDirectory: true)
    }

    static var envFileURL: URL {
        afterglowDir.appendingPathComponent("companion.env")
    }

    static var claimKeyFileURL: URL {
        afterglowDir.appendingPathComponent("agent-claim-key.txt")
    }

    static var prefsFileURL: URL {
        afterglowDir.appendingPathComponent("app-prefs.json")
    }

    static var logsDirURL: URL {
        afterglowDir.appendingPathComponent("logs", isDirectory: true)
    }

    private static func ensureOwnerDirectory0700(_ dirURL: URL) throws {
        let path = dirURL.path
        var st = stat()
        if lstat(path, &st) == 0 {
            let mode = st.st_mode & S_IFMT
            guard mode == S_IFDIR else {
                throw AGStorageError.unsafeDirectory("\(path) 不是普通目录（拒绝符号链接或文件）")
            }
            guard st.st_uid == getuid() else {
                throw AGStorageError.unsafeDirectory("\(path) 不属于当前用户")
            }
            if (st.st_mode & 0o077) != 0 {
                if chmod(path, 0o700) != 0 {
                    throw AGStorageError.unsafeDirectory("无法将 \(path) 权限收紧为 0700")
                }
            }
        } else if errno == ENOENT {
            if mkdir(path, 0o700) != 0 {
                throw AGStorageError.ioFailed("创建目录 \(path) 失败（errno=\(errno)）")
            }
        } else {
            throw AGStorageError.ioFailed("检查目录 \(path) 失败（errno=\(errno)）")
        }
    }

    static func ensureSecureDirectory() throws {
        try ensureOwnerDirectory0700(afterglowDir)
        try ensureOwnerDirectory0700(logsDirURL)
    }

    /// Strict O_NOFOLLOW + fstat reader matching Go's ReadOwnerOnlySecretFile security invariants.
    static func readOwnerOnlyFile(_ url: URL) throws -> Data {
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW)
        if fd < 0 {
            if errno == ENOENT {
                throw CocoaError(.fileReadNoSuchFile)
            }
            throw AGStorageError.unsafeFile("无法安全打开 \(url.lastPathComponent)（errno=\(errno)）")
        }
        defer { close(fd) }

        var st = stat()
        guard fstat(fd, &st) == 0 else {
            throw AGStorageError.ioFailed("读取文件属性失败")
        }
        guard (st.st_mode & S_IFMT) == S_IFREG else {
            throw AGStorageError.unsafeFile("\(url.lastPathComponent) 必须是普通文件")
        }
        guard st.st_uid == getuid() else {
            throw AGStorageError.unsafeFile("\(url.lastPathComponent) 不属于当前用户")
        }
        guard (st.st_mode & 0o077) == 0 else {
            throw AGStorageError.unsafeFile("\(url.lastPathComponent) 权限过宽（请执行 chmod 600 \(url.path)）")
        }
        guard st.st_size <= maxConfigFileBytes else {
            throw AGStorageError.unsafeFile("\(url.lastPathComponent) 超出 64 KiB 安全上限")
        }

        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: false)
        return try handle.readToEnd() ?? Data()
    }

    /// Atomic POSIX O_CREAT|O_EXCL|O_NOFOLLOW (0600) + fsync + rename().
    /// Works identically whether targetURL already exists or not, and NEVER follows a symlink at targetURL.
    static func writeFileAtomically0600(_ data: Data, to targetURL: URL) throws {
        try ensureSecureDirectory()
        let dir = targetURL.deletingLastPathComponent()
        let tmpURL = dir.appendingPathComponent(".\(targetURL.lastPathComponent).\(UUID().uuidString).tmp")
        let fd = open(tmpURL.path, O_CREAT | O_EXCL | O_WRONLY | O_NOFOLLOW, 0o600)
        if fd < 0 {
            throw AGStorageError.ioFailed("创建临时文件失败（errno=\(errno)）")
        }
        var closed = false
        defer {
            if !closed { close(fd) }
        }
        do {
            try data.withUnsafeBytes { rawBuf in
                guard let base = rawBuf.baseAddress else { return }
                var remaining = rawBuf.count
                var offset = 0
                while remaining > 0 {
                    let written = Darwin.write(fd, base.advanced(by: offset), remaining)
                    if written <= 0 {
                        throw AGStorageError.ioFailed("写入失败（errno=\(errno)）")
                    }
                    remaining -= written
                    offset += written
                }
            }
            guard fchmod(fd, 0o600) == 0, fsync(fd) == 0 else {
                throw AGStorageError.ioFailed("本机文件未能保存（errno=\(errno)）")
            }
            let closeResult = close(fd)
            closed = true
            guard closeResult == 0 else {
                throw AGStorageError.ioFailed("本机文件保存失败（errno=\(errno)）")
            }

            // Refuse if target is a symlink or owned by another user before rename
            var targetStat = stat()
            if lstat(targetURL.path, &targetStat) == 0 {
                if (targetStat.st_mode & S_IFMT) == S_IFLNK || targetStat.st_uid != getuid() {
                    unlink(tmpURL.path)
                    throw AGStorageError.unsafeFile("目标文件 \(targetURL.lastPathComponent) 是符号链接或属主异常")
                }
            }

            if rename(tmpURL.path, targetURL.path) != 0 {
                let errCode = errno
                unlink(tmpURL.path)
                throw AGStorageError.ioFailed("原子替换失败（errno=\(errCode)）")
            }
        } catch {
            unlink(tmpURL.path)
            throw error
        }
    }

    static func loadEnvConfigStrict() -> (config: CompanionEnvConfig, warning: String?) {
        var cfg = CompanionEnvConfig()
        let data: Data
        do {
            data = try readOwnerOnlyFile(envFileURL)
        } catch let err as CocoaError where err.code == .fileReadNoSuchFile {
            return (cfg, nil)
        } catch {
            return (cfg, error.localizedDescription)
        }
        guard let raw = String(data: data, encoding: .utf8) else {
            return (cfg, "companion.env 编码无效")
        }
        for rawLine in raw.components(separatedBy: .newlines) {
            var line = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
            if line.isEmpty || line.hasPrefix("#") { continue }
            if line.hasPrefix("export ") {
                line = String(line.dropFirst("export ".count)).trimmingCharacters(in: .whitespaces)
            }
            guard let eq = line.firstIndex(of: "=") else { continue }
            let key = String(line[..<eq]).trimmingCharacters(in: .whitespaces)
            var val = String(line[line.index(after: eq)...]).trimmingCharacters(in: .whitespaces)
            if val.count >= 2 && val.hasPrefix("'") && val.hasSuffix("'") {
                val = String(val.dropFirst().dropLast()).replacingOccurrences(of: "'\\''", with: "'")
            } else if val.count >= 2 && val.hasPrefix("\"") && val.hasSuffix("\"") {
                val = String(val.dropFirst().dropLast())
            }
            switch key {
            case "AFTERGLOW_URL": cfg.url = val
            case "AFTERGLOW_CONSOLE_URL": cfg.consoleURL = val
            case "AFTERGLOW_AGENT_TOKEN": cfg.agentToken = val
            case "AFTERGLOW_PASSIVE_TOKEN": cfg.passiveToken = val
            case "AFTERGLOW_OWNER_SIGN_PUB": cfg.ownerSignPub = val
            case "AFTERGLOW_WEBHOOK_SECRET": cfg.webhookSecret = val
            case "AFTERGLOW_ALLOWED_ROOTS": cfg.allowedRoots = PairingCodeDecoder.normalizeAllowedRoots(val)
            case "AFTERGLOW_REMINDER_DAYS": if let n = Int(val), n > 0 { cfg.reminderDays = n }
            case "AFTERGLOW_REMINDER_HOUR": if let n = Int(val), (7...22).contains(n) { cfg.reminderHour = n }
            default:
                if key.hasPrefix("AFTERGLOW_") || key == "TANDEM_BIN" {
                    cfg.extraKeys.append((key, val))
                }
            }
        }
        if !cfg.url.isEmpty && !PairingCodeDecoder.isAllowedServerURL(cfg.url) {
            return (CompanionEnvConfig(), "companion.env 中的服务器地址不是安全的 HTTPS 或本机回环地址，已拒绝加载")
        }
        return (cfg, nil)
    }

    static func saveEnvConfig(_ cfg: CompanionEnvConfig) throws {
        guard PairingCodeDecoder.isAllowedServerURL(cfg.url) else {
            throw PairingCodeError.unsafeURL
        }
        func quote(_ s: String) -> String {
            let cleaned = s.replacingOccurrences(of: "\r", with: "").replacingOccurrences(of: "\n", with: "")
            return "'\(cleaned.replacingOccurrences(of: "'", with: "'\\''"))'"
        }
        var lines: [String] = [
            "# AfterGlow Mac 桌面伴侣配置（权限 0600，仅本机使用）",
            "AFTERGLOW_URL=\(quote(cfg.url))",
            "AFTERGLOW_CONSOLE_URL=\(quote(cfg.effectiveConsoleURL))",
            "AFTERGLOW_AGENT_TOKEN=\(quote(cfg.agentToken))",
        ]
        if !cfg.passiveToken.isEmpty {
            lines.append("AFTERGLOW_PASSIVE_TOKEN=\(quote(cfg.passiveToken))")
        }
        if !cfg.ownerSignPub.isEmpty {
            lines.append("AFTERGLOW_OWNER_SIGN_PUB=\(quote(cfg.ownerSignPub))")
        }
        if !cfg.webhookSecret.isEmpty {
            lines.append("AFTERGLOW_WEBHOOK_SECRET=\(quote(cfg.webhookSecret))")
        }
        if !cfg.allowedRoots.isEmpty {
            lines.append("AFTERGLOW_ALLOWED_ROOTS=\(quote(PairingCodeDecoder.normalizeAllowedRoots(cfg.allowedRoots)))")
        }
        lines.append("AFTERGLOW_REMINDER_DAYS='\(cfg.reminderDays)'")
        lines.append("AFTERGLOW_REMINDER_HOUR='\(cfg.reminderHour)'")
        for (k, v) in cfg.extraKeys {
            lines.append("\(k)=\(quote(v))")
        }
        let content = lines.joined(separator: "\n") + "\n"
        try writeFileAtomically0600(Data(content.utf8), to: envFileURL)
    }

    static func loadPreferences() -> AppPreferences {
        guard let data = try? readOwnerOnlyFile(prefsFileURL),
              let prefs = try? JSONDecoder().decode(AppPreferences.self, from: data) else {
            return AppPreferences()
        }
        return prefs
    }

    static func savePreferences(_ prefs: AppPreferences) throws {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        let data = try encoder.encode(prefs)
        try writeFileAtomically0600(data, to: prefsFileURL)
    }
}
