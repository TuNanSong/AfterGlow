import Foundation

/// All companion requests use the configured origin. A redirect isn't a pulse receipt.
private final class SameOriginSession: NSObject, URLSessionTaskDelegate {
    func urlSession(
        _ session: URLSession, task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        completionHandler(nil)
    }
}

enum CompanionConnectionError: LocalizedError {
    case invalidResponse
    case rejected
    case redirected
    case throttled
    case unavailable(Int)
    case offline
    case timedOut
    case unexpectedDevice
    case configurationChanged

    var errorDescription: String? {
        switch self {
        case .invalidResponse: return "未收到有效状态，请核对控制台地址与版本。"
        case .rejected: return "连接凭据已失效，请回网页生成新的配对码。"
        case .redirected: return "地址发生跳转，请从最终的控制台网址重新生成配对码。"
        case .throttled: return "刷新太频繁，请稍后重试。"
        case .unavailable(let status): return "控制台暂时不可用（HTTP \(status)），请稍后重试。"
        case .offline: return "无法连接控制台，请检查网络和服务是否运行。"
        case .timedOut: return "连接超时，请检查网络后重试。"
        case .unexpectedDevice: return "配对码与控制台资料不符，请核对网址并重新生成。"
        case .configurationChanged: return "本机配置已变更，请重新读取后再试。"
        }
    }
}

enum CompanionConnection {
    typealias Transport = (URLRequest) async throws -> (Data, URLResponse)

    static let session: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.httpCookieStorage = nil
        config.urlCache = nil
        config.timeoutIntervalForResource = 15
        return URLSession(configuration: config, delegate: SameOriginSession(), delegateQueue: nil)
    }()

    static func pulse(
        for config: CompanionEnvConfig,
        transport: Transport = { try await session.data(for: $0) }
    ) async throws -> PulseSnapshot {
        guard config.isConfigured,
              let base = URL(string: config.url.trimmingCharacters(in: .whitespacesAndNewlines)),
              let url = URL(string: "/api/v1/agent/pulse", relativeTo: base)?.absoluteURL else {
            throw PairingCodeError.unsafeURL
        }
        var request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 12)
        request.setValue("Bearer \(config.agentToken)", forHTTPHeaderField: "Authorization")
        request.setValue("AfterGlowCompanion/\(AGTheme.appVersion)", forHTTPHeaderField: "User-Agent")
        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await transport(request)
        } catch let error as URLError where error.code == .timedOut {
            throw CompanionConnectionError.timedOut
        } catch {
            throw CompanionConnectionError.offline
        }
        guard let http = response as? HTTPURLResponse else {
            throw CompanionConnectionError.invalidResponse
        }
        switch http.statusCode {
        case 200..<300: break
        case 300..<400: throw CompanionConnectionError.redirected
        case 401, 403: throw CompanionConnectionError.rejected
        case 429: throw CompanionConnectionError.throttled
        default: throw CompanionConnectionError.unavailable(http.statusCode)
        }
        guard let envelope = try? JSONDecoder().decode(APIEnvelope<PulseSnapshot>.self, from: data),
              envelope.ok, let snapshot = envelope.data,
              !snapshot.agent_id.isEmpty, !snapshot.status.isEmpty,
              ["EXECUTOR", "COMPANION"].contains(snapshot.agent_role),
              PulseSnapshot.parseUTC(snapshot.server_time_utc) != nil else {
            throw CompanionConnectionError.invalidResponse
        }
        if !config.ownerSignPub.isEmpty && config.ownerSignPub != snapshot.owner_sign_pub_b64url {
            throw CompanionConnectionError.unexpectedDevice
        }
        return snapshot
    }
}

/// A pasted code is a proposed connection. Don't replace the saved configuration until
/// this exact proposal has returned its own authenticated, compatible pulse.
struct PairingProposal {
    let config: CompanionEnvConfig
    let expectedRole: String?

    init(code: String, reminderHour: Int) throws {
        let payload = try PairingCodeDecoder.decode(code)
        let role = payload.role?.uppercased()
        if let role, !["EXECUTOR", "COMPANION"].contains(role) {
            throw CompanionConnectionError.unexpectedDevice
        }
        var next = CompanionEnvConfig()
        next.url = payload.url.trimmingCharacters(in: .whitespacesAndNewlines)
        next.consoleURL = next.url
        next.agentToken = payload.agent_token.trimmingCharacters(in: .whitespacesAndNewlines)
        next.passiveToken = payload.passive_token?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        next.ownerSignPub = payload.owner_sign_pub?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if role == "EXECUTOR", let roots = payload.allowed_roots {
            next.allowedRoots = PairingCodeDecoder.normalizeAllowedRoots(roots)
        }
        if let days = payload.reminder_days, (1...365).contains(days) { next.reminderDays = days }
        next.reminderHour = reminderHour
        config = next
        expectedRole = role
    }

    @MainActor
    func verifyAndSave(
        fetch: (CompanionEnvConfig) async throws -> PulseSnapshot = { try await CompanionConnection.pulse(for: $0) },
        save: (CompanionEnvConfig) throws -> Void
    ) async throws -> PulseSnapshot {
        let snapshot = try await fetch(config)
        try Task.checkCancellation()
        if let expectedRole, expectedRole != snapshot.agent_role {
            throw CompanionConnectionError.unexpectedDevice
        }
        try save(config)
        return snapshot
    }
}

extension PulseSnapshot {
    var releaseStarted: Bool { status == "RELEASING" || status == "RELEASE_SUBMITTED" }

    var strongCheckinDue: Bool {
        guard let deadline = Self.parseUTC(next_strong_checkin_due_utc),
              let now = Self.parseUTC(server_time_utc) else { return false }
        return isActive && deadline <= now
    }

    var allowsStrongCheckin: Bool {
        ["ACTIVE", "WARNING", "GRACE", "VERIFICATION", "OBJECTION_WINDOW", "REVIEW_REQUIRED"].contains(status)
    }

    var actionHint: String {
        if releaseStarted { return "交接已启动，无法通过签到撤回。" }
        if status == "PAUSED_ANOMALY" { return "请登录控制台核查异常并手动恢复。" }
        if strongCheckinDue { return "本人复核已到期，请主动签到。" }
        if isActive { return "日常续期不重置本人复核期限。" }
        if allowsStrongCheckin { return "如本人平安，请尽快主动签到。" }
        return "请打开控制台核对当前状态。"
    }

    static func parseUTC(_ raw: String?) -> Date? {
        guard let raw, !raw.isEmpty else { return nil }
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = formatter.date(from: raw) { return date }
        formatter.formatOptions = [.withInternetDateTime]
        return formatter.date(from: raw)
    }

    func remaining(until raw: String?, elapsed: TimeInterval = 0) -> String? {
        guard let target = Self.parseUTC(raw), let now = Self.parseUTC(server_time_utc) else { return nil }
        let seconds = target.timeIntervalSince(now) - max(0, elapsed)
        if seconds <= 0 { return "已到期" }
        if seconds < 60 { return "不足 1 分钟" }
        if seconds < 3600 { return "约 \(Int((seconds / 60).rounded())) 分钟" }
        if seconds < 86400 { return "约 \(Int((seconds / 3600).rounded())) 小时" }
        return "约 \(Int((seconds / 86400).rounded())) 天"
    }

    func countdownSummary(elapsed: TimeInterval) -> String {
        guard isActive else { return actionHint }
        var parts: [String] = []
        // Older servers omit the effective deadline. Do not reconstruct it from
        // last_alive_utc, which excludes any active travel extension.
        if let daily = remaining(until: next_deadline_utc, elapsed: elapsed) {
            parts.append("日常\(daily)")
        }
        if let strong = remaining(until: next_strong_checkin_due_utc, elapsed: elapsed) {
            parts.append("本人复核\(strong)")
        }
        return parts.isEmpty ? "请在控制台查看报平安期限。" : parts.joined(separator: " · ")
    }
}
