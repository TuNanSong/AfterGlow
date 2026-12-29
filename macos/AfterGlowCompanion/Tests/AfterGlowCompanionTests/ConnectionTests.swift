import Foundation
import XCTest
@testable import AfterGlowCompanion

/// Tests use only in-memory synthetic data, injected transports, and in-memory writes.
/// Use the inert initializer so tests never open EventKit, macOS preferences or another app.
final class ConnectionTests: XCTestCase {
    private func pairingCode(
        role: String = "COMPANION",
        url: String = "https://sample.invalid",
        token: String = "example-device"
    ) throws -> String {
        let fields: [String: Any] = [
            "v": 1, "role": role, "url": url, "agent_token": token, "owner_sign_pub": "example-owner",
            "allowed_roots": " $HOME/演练, ~/Photo ", "reminder_days": 15, "passive_token": "example-passive",
        ]
        let raw = try JSONSerialization.data(withJSONObject: fields)
        return "AGPAIR1:" + raw.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    private func response(
        role: String = "COMPANION", stage: String = "ACTIVE", owner: String = "example-owner",
        now: String = "2026-12-01T10:00:00.000Z", effectiveDeadline: String? = "2027-01-10T10:00:00Z"
    ) throws -> Data {
        var body: [String: Any] = [
            "agent_id": "synthetic-device", "agent_label": "离线模拟", "agent_role": role,
            "status": stage, "state_epoch": 7, "heartbeat_interval_sec": 86400,
            "max_passive_streak_sec": 60 * 86400, "owner_sign_pub_b64url": owner,
            "last_alive_utc": "2026-12-01T09:00:00Z", "last_active_checkin_utc": "2026-12-01T09:00:00Z",
            "next_recommended_checkin_utc": "2026-12-01T21:00:00Z",
            "next_strong_checkin_due_utc": "2027-01-30T09:00:00Z",
            "server_time_utc": now, "pending_directive_count": 0,
        ]
        body["next_deadline_utc"] = effectiveDeadline
        return try JSONSerialization.data(withJSONObject: ["ok": true, "data": body])
    }

    private func snapshot(stage: String = "ACTIVE", deadline: String? = "2027-01-10T10:00:00Z") throws -> PulseSnapshot {
        let result = try JSONDecoder().decode(
            APIEnvelope<PulseSnapshot>.self,
            from: response(stage: stage, effectiveDeadline: deadline)
        )
        return try XCTUnwrap(result.data)
    }

    private func stub(_ data: Data, status: Int = 200) -> CompanionConnection.Transport {
        { request in
            let url = try XCTUnwrap(request.url)
            XCTAssertEqual(url.absoluteString, "https://sample.invalid/api/v1/agent/pulse")
            XCTAssertEqual(request.httpMethod, "GET")
            XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer example-device")
            XCTAssertEqual(request.cachePolicy, .reloadIgnoringLocalCacheData)
            let response = try XCTUnwrap(HTTPURLResponse(
                url: url, statusCode: status, httpVersion: "HTTP/1.1", headerFields: nil
            ))
            return (data, response)
        }
    }

    func testWebCodeNormalizesRoleAndRoots() throws {
        let basic = try PairingProposal(code: " \(try pairingCode())\n", reminderHour: 14)
        XCTAssertTrue(basic.config.isConfigured)
        XCTAssertEqual(basic.config.displayHost, "sample.invalid")
        XCTAssertEqual(basic.config.reminderHour, 14)
        XCTAssertEqual(basic.config.allowedRoots, "")
        XCTAssertEqual(basic.config.webhookSecret, "")
        let executor = try PairingProposal(code: pairingCode(role: "EXECUTOR"), reminderHour: 10)
        XCTAssertEqual(executor.config.allowedRoots, "~/演练,~/Photo")
    }

    func testOnlySupportedOriginsCanBeSaved() throws {
        for url in ["https://sample.invalid/", "http://localhost:8090/", "http://127.0.0.1:8090", "http://[::1]:8080"] {
            let proposal = try PairingProposal(code: pairingCode(url: url), reminderHour: 10)
            XCTAssertTrue(proposal.config.isConfigured)
        }
        for url in ["http://sample.invalid", "https://sample.invalid/admin", "https://sample.invalid?preview", "https://sample.invalid#section", "https://sample.invalid:65536"] {
            XCTAssertThrowsError(try PairingProposal(code: pairingCode(url: url), reminderHour: 10))
        }
        XCTAssertThrowsError(try PairingProposal(code: "AGPAIR1:unfinished", reminderHour: 10))
        XCTAssertThrowsError(try PairingProposal(code: pairingCode(token: ""), reminderHour: 10))
        XCTAssertThrowsError(try PairingProposal(code: pairingCode(role: "UNKNOWN"), reminderHour: 10))
    }

    func testLocalPasskeyAddressKeepsTheConfiguredPort() throws {
        let proposal = try PairingProposal(code: pairingCode(url: "http://127.0.0.1:8090"), reminderHour: 10)
        XCTAssertEqual(proposal.config.passkeyFriendlyConsoleURL, "http://localhost:8090")
        XCTAssertEqual(proposal.config.url, "http://127.0.0.1:8090")
    }

    @MainActor
    func testProposalRequiresItsOwnVerifiedResponseBeforeOneWrite() async throws {
        let proposal = try PairingProposal(code: pairingCode(), reminderHour: 10)
        var writes = [CompanionEnvConfig]()
        let result = try await proposal.verifyAndSave(fetch: { candidate in
            XCTAssertEqual(writes.count, 0)
            return try await CompanionConnection.pulse(for: candidate, transport: stub(response()))
        }, save: { writes.append($0) })
        XCTAssertEqual(writes, [proposal.config])
        XCTAssertEqual(result.agent_id, "synthetic-device")
    }

    @MainActor
    func testRejectedOrUnavailableConnectionKeepsPriorConfiguration() async throws {
        let proposal = try PairingProposal(code: pairingCode(), reminderHour: 10)
        let old = try PairingProposal(code: pairingCode(url: "https://previous.invalid"), reminderHour: 10).config
        var saved = old
        let body = try response()
        let cases: [CompanionConnection.Transport] = [
            stub(body, status: 301), stub(body, status: 401), stub(body, status: 403),
            stub(body, status: 429), stub(body, status: 503), stub(Data("<html>".utf8)),
            stub(Data(#"{"ok":false,"error":{"message":"example-device"}}"#.utf8)),
            stub(try response(role: "EXECUTOR")), stub(try response(owner: "other-owner")),
            stub(try response(now: "")),
            { _ in throw URLError(.timedOut) }, { _ in throw URLError(.notConnectedToInternet) },
        ]
        for transport in cases {
            do {
                _ = try await proposal.verifyAndSave(fetch: { config in
                    try await CompanionConnection.pulse(for: config, transport: transport)
                }, save: { saved = $0 })
                XCTFail("Incompatible or unsuccessful pulse cannot authorize a local write")
            } catch {
                XCTAssertFalse(error.localizedDescription.contains("example-device"))
            }
            XCTAssertEqual(saved, old)
        }
    }

    @MainActor
    func testStorageFailureIsNotReportedAsPairingSuccess() async throws {
        let proposal = try PairingProposal(code: pairingCode(), reminderHour: 10)
        do {
            _ = try await proposal.verifyAndSave(fetch: { _ in try snapshot() }, save: { _ in
                throw AGStorageError.ioFailed("模拟磁盘错误")
            })
            XCTFail("Save failure must surface")
        } catch {
            XCTAssertTrue(error.localizedDescription.contains("模拟磁盘错误"))
        }
    }

    @MainActor
    func testClosingPairingBeforeReceiptNeverWrites() async throws {
        let proposal = try PairingProposal(code: pairingCode(), reminderHour: 10)
        let task = Task { @MainActor in
            try await proposal.verifyAndSave(fetch: { _ in
                withUnsafeCurrentTask { $0?.cancel() }
                return try self.snapshot()
            }, save: { _ in XCTFail("Cancelled pairing must not persist anything") })
        }
        do {
            _ = try await task.value
            XCTFail("Expected cancellation")
        } catch is CancellationError {}
    }

    func testEffectiveTravelDeadlineComesFromServerAndLegacyServerHasNoGuessedDeadline() throws {
        let current = try snapshot()
        XCTAssertTrue(current.countdownSummary(elapsed: 0).contains("日常约 40 天"))
        XCTAssertTrue(current.countdownSummary(elapsed: 86400).contains("日常约 39 天"))
        let old = try snapshot(deadline: nil)
        XCTAssertFalse(old.countdownSummary(elapsed: 0).contains("日常"))
        XCTAssertTrue(old.countdownSummary(elapsed: 0).contains("本人复核"))
    }

    func testShortRemainingWindowsUseServerTimeToAvoidDayScaleRounding() throws {
        let sample = try snapshot()
        XCTAssertEqual(sample.remaining(until: "2026-12-01T10:00:00Z"), "已到期")
        XCTAssertEqual(sample.remaining(until: "2026-12-01T10:00:59Z"), "不足 1 分钟")
        XCTAssertEqual(sample.remaining(until: "2026-12-01T10:11:00Z", elapsed: 60), "约 10 分钟")
        XCTAssertEqual(sample.remaining(until: "2026-12-01T13:00:00Z"), "约 3 小时")
        XCTAssertNil(sample.remaining(until: ""))
    }

    func testPostReleaseAndAnomalyNeverOfferFalseRecovery() throws {
        for stage in ["RELEASING", "RELEASE_SUBMITTED", "PAUSED_ANOMALY", "UNINITIALIZED", "UNRECOGNIZED"] {
            let sample = try snapshot(stage: stage)
            XCTAssertFalse(sample.allowsStrongCheckin)
            XCTAssertFalse(sample.countdownSummary(elapsed: 0).contains("日常"))
            XCTAssertNotEqual(sample.statusDisplayTitle, stage)
            if sample.releaseStarted { XCTAssertTrue(sample.actionHint.contains("无法通过签到撤回")) }
        }
        for stage in ["ACTIVE", "WARNING", "GRACE", "VERIFICATION", "OBJECTION_WINDOW", "REVIEW_REQUIRED"] {
            let sample = try snapshot(stage: stage)
            XCTAssertTrue(sample.allowsStrongCheckin)
            XCTAssertNotEqual(sample.statusDisplayTitle, stage)
        }
    }

    @MainActor
    func testOfflineRefreshNeverLeavesAHealthyStatusOnScreen() async throws {
        let config = try PairingProposal(code: pairingCode(), reminderHour: 10).config
        let valid = try snapshot()
        var count = 0
        let store = CompanionStore(configuration: config, preferences: AppPreferences()) { _ in
            count += 1
            if count == 1 { return valid }
            throw CompanionConnectionError.offline
        }
        await store.refreshPulse()
        XCTAssertTrue(store.isVerifiedConnected)
        XCTAssertTrue(store.canCheckInPassively)
        XCTAssertEqual(store.passiveAvailability, .enabled)
        await store.refreshPulse()
        XCTAssertFalse(store.isVerifiedConnected)
        XCTAssertFalse(store.canCheckInPassively)
        XCTAssertNil(store.pulse)
        XCTAssertEqual(store.passiveAvailability, .offline)
        XCTAssertEqual(store.statusDetail, CompanionConnectionError.offline.localizedDescription)
        XCTAssertFalse(store.isLoading)
    }

    @MainActor
    func testOldReceiptCannotReplaceNewServerState() async throws {
        let old = try PairingProposal(code: pairingCode(), reminderHour: 10).config
        let next = try PairingProposal(code: pairingCode(url: "https://second.invalid"), reminderHour: 10).config
        let active = try snapshot()
        let warning = try snapshot(stage: "WARNING")
        let started = expectation(description: "Old connection is in flight")
        var oldRequest: CheckedContinuation<PulseSnapshot, Never>?
        let store = CompanionStore(configuration: old, preferences: AppPreferences()) { config in
            if config == old {
                return await withCheckedContinuation {
                    oldRequest = $0
                    started.fulfill()
                }
            }
            return warning
        }
        let request = Task { @MainActor in await store.refreshPulse() }
        await fulfillment(of: [started], timeout: 2)
        let oldReply = try XCTUnwrap(oldRequest)
        XCTAssertTrue(store.isLoading)
        store.replaceConfiguration(next, warning: nil)
        await store.refreshPulse()
        XCTAssertEqual(store.pulse?.status, "WARNING")
        oldReply.resume(returning: active)
        await request.value
        XCTAssertEqual(store.pulse?.status, "WARNING")
        XCTAssertEqual(store.passiveAvailability, .unavailable)
        XCTAssertFalse(store.canCheckInPassively)
        XCTAssertFalse(store.isLoading)
    }

    @MainActor
    func testActiveButOverdueNeedsStrongCheckin() async throws {
        let config = try PairingProposal(code: pairingCode(), reminderHour: 10).config
        let data = try response(now: "2027-01-30T09:00:00Z")
        let receipt = try XCTUnwrap(JSONDecoder().decode(APIEnvelope<PulseSnapshot>.self, from: data).data)
        let store = CompanionStore(configuration: config, preferences: AppPreferences()) { _ in receipt }
        await store.refreshPulse()
        XCTAssertTrue(receipt.strongCheckinDue)
        XCTAssertTrue(receipt.allowsStrongCheckin)
        XCTAssertEqual(store.passiveAvailability, .checkinRequired)
        XCTAssertFalse(store.canCheckInPassively)
    }

    func testRepeatedPassiveReceiptsDoNotPromiseANewExtension() {
        let previous = "2026-12-01T10:00:00Z"
        let repeated = PassiveCheckinData(status: "ACTIVE", last_alive_utc: previous)
        XCTAssertTrue(repeated.receiptText(previous: previous).contains("未延长"))
        let fresh = PassiveCheckinData(status: "ACTIVE", last_alive_utc: "2026-12-02T10:00:00Z")
        XCTAssertTrue(fresh.receiptText(previous: previous).contains("本人复核期限不变"))
        XCTAssertFalse(fresh.receiptText(previous: nil).contains("已记录"))
    }
}
