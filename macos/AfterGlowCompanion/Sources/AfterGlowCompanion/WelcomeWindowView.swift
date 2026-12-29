import SwiftUI

/// Warm parchment first-launch onboarding window aligned 1:1 with the AfterGlow web brand identity.
struct WelcomeWindowView: View {
    @ObservedObject var store: CompanionStore
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var pairingInput = ""
    @State private var pairingTask: Task<Void, Never>?
    @State private var pairingError: String?
    @State private var editingConnection = false
    @State private var confirmReplacement = false
    @State private var readingConfig = false
    @State private var selectedMCP: MCPClientTarget?
    var onFinish: () -> Void

    private var canSubmitPairing: Bool {
        !store.isPairing && !readingConfig && !pairingInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var proposedHost: String? {
        (try? PairingProposal(code: pairingInput, reminderHour: store.envConfig.reminderHour))?.config.displayHost
    }

    private func submitPairing(confirm: Bool = false) {
        guard canSubmitPairing else { return }
        if store.envConfig.isConfigured && proposedHost != nil && !confirm {
            confirmReplacement = true
            return
        }
        pairingError = nil
        let raw = pairingInput
        pairingTask = Task {
            let result = await store.applyPairingCode(raw)
            guard !Task.isCancelled else { return }
            withAnimation(reduceMotion ? nil : AGTheme.transitionSpring) {
                switch result {
                case .success:
                    pairingInput = ""
                    editingConnection = false
                case .failure(let error):
                    pairingError = error.localizedDescription
                }
            }
        }
    }

    private func readConfiguration() {
        guard !readingConfig, !store.isPairing else { return }
        pairingError = nil
        readingConfig = true
        Task {
            await store.reloadLocalConfigAsync()
            readingConfig = false
            if !store.envConfig.isConfigured && store.configWarning == nil {
                pairingError = "没有读到本机配置。请粘贴配对码，或先运行你下载的配置脚本。"
            }
        }
    }

    private var connectionCard: some View {
        VStack(alignment: .leading, spacing: 11) {
            HStack(spacing: 8) {
                Circle()
                    .fill(store.isVerifiedConnected ? AGTheme.success : AGTheme.warm)
                    .frame(width: 7, height: 7)
                Text(store.isVerifiedConnected
                     ? "已连接 · \(store.envConfig.displayHost)"
                     : (store.envConfig.isConfigured ? "待连接 · \(store.envConfig.displayHost)" : "连接你的控制台"))
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundColor(AGTheme.ink)
                    .lineLimit(1)
                    .truncationMode(.middle)
                Spacer(minLength: 4)
                if store.isVerifiedConnected {
                    Button(editingConnection ? "取消更换" : "更换连接") {
                        editingConnection.toggle()
                        pairingInput = ""
                        pairingError = nil
                    }
                    .buttonStyle(.plain)
                    .font(.system(size: 12))
                    .foregroundColor(AGTheme.warmText)
                    .disabled(store.isPairing)
                }
            }

            if !store.isVerifiedConnected || editingConnection {
                Text("请先在本机或云端启动 AfterGlow 控制台。在网页「Mac 伴侣」中生成配置，复制配对码并粘贴到这里。请勿转发。")
                    .font(.system(size: 12))
                    .foregroundColor(AGTheme.inkSecondary)
                    .fixedSize(horizontal: false, vertical: true)
                HStack(spacing: 8) {
                    SecureField("粘贴 AGPAIR1: 开头的配对码", text: $pairingInput)
                        .textFieldStyle(.plain)
                        .font(.system(size: 12, design: .monospaced))
                        .padding(.horizontal, 11)
                        .padding(.vertical, 9)
                        .background(AGTheme.canvas)
                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .overlay(RoundedRectangle(cornerRadius: 8).stroke(AGTheme.borderStrong, lineWidth: 0.75))
                        .disabled(store.isPairing)
                        .onChange(of: pairingInput) { _ in pairingError = nil }
                        .onSubmit { submitPairing() }
                        .accessibilityLabel("本机配对码")
                    Button { submitPairing() } label: {
                        Text(store.isPairing ? "核对中…" : "验证并连接")
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundColor(.white)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 8.5)
                            .background(canSubmitPairing ? AGTheme.ink : AGTheme.inkMuted)
                            .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                    .buttonStyle(AGPressableButtonStyle())
                    .disabled(!canSubmitPairing)
                }
                if let host = proposedHost {
                    Text("将连接到 \(host) · 核对无误后再连接")
                        .foregroundColor(AGTheme.warmText)
                        .font(.system(size: 11.5))
                        .fixedSize(horizontal: false, vertical: true)
                }
                Button { readConfiguration() } label: {
                    Label(readingConfig ? "读取中…" : (store.envConfig.isConfigured
                        ? "重新读取配置并连接" : "已运行脚本？读取本机配置"), systemImage: "arrow.clockwise")
                        .font(.system(size: 12))
                        .foregroundColor(AGTheme.warmText)
                }
                .buttonStyle(.plain)
                .disabled(readingConfig || store.isLoading || store.isPairing)
            } else if let snapshot = store.pulse {
                Text(snapshot.isActive ? "控制台已确认本机连接。以下设置可以稍后再选。" : snapshot.actionHint)
                    .font(.system(size: 12))
                    .foregroundColor(snapshot.isActive ? AGTheme.inkSecondary : AGTheme.warmText)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if let message = pairingError ?? store.configWarning ?? store.connectionError {
                Text(message)
                    .font(.system(size: 12))
                    .foregroundColor(AGTheme.danger)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
        .padding(14)
        .background(AGTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).stroke(AGTheme.border, lineWidth: 0.5))
        .alert("确认更换本机连接？", isPresented: $confirmReplacement) {
            Button("取消", role: .cancel) {}
            Button("验证并更换") { submitPairing(confirm: true) }
        } message: {
            Text("成功连接 \(proposedHost ?? "新控制台") 后将替换原有配置并重新锁定清理权限。连接失败会保留原配置。")
        }
    }

    var body: some View {
        ZStack {
            AGTheme.canvas.ignoresSafeArea()

            VStack(spacing: 0) {
                ScrollView(.vertical, showsIndicators: false) {
                    VStack(spacing: 18) {
                        // Brand hero matching website top-left BrandLockup 1:1
                        VStack(spacing: 10) {
                            AGArchMark(size: 58, breathing: true)
                            AGBrandWordmark(size: 26, showCompanionSuffix: true)
                            Text("安静守在顶部菜单栏，按时提醒你报平安。")
                                .font(.system(size: 12.5))
                                .foregroundColor(AGTheme.inkSecondary)
                                .multilineTextAlignment(.center)
                        }
                        .padding(.top, 8)

                        connectionCard

                        if store.isVerifiedConnected && !editingConnection {
                            // Side-by-side quick setup cards
                            HStack(spacing: 12) {
                                quickSetupCard(
                                    icon: "bell.badge.fill",
                                    title: "Apple 提醒事项",
                                    subtitle: store.remindersAuth == .authorized
                                        ? (store.prefs.syncAppleReminders ? "同步已开 · 点此暂停" : "点击开启同步")
                                        : (store.remindersAuth == .denied ? "打开系统设置授权" : "点此授权提醒事项"),
                                    highlighted: store.remindersAuth == .authorized && store.prefs.syncAppleReminders
                                ) {
                                    if store.remindersAuth == .authorized {
                                        store.updateTogglePreference { $0.syncAppleReminders.toggle() }
                                    } else {
                                        store.updateTogglePreference { $0.syncAppleReminders = true }
                                        store.requestRemindersAccess()
                                    }
                                }

                                let preferredMCP = store.mcpTargets.first(where: { $0.isRegistered })
                                    ?? store.mcpTargets.first(where: { $0.isInstalledDir })
                                quickSetupCard(
                                    icon: "sparkles",
                                    title: "AI 助手（MCP）",
                                    subtitle: store.anyMCPRegistered
                                        ? "已连接 \(preferredMCP?.name ?? "AI 助手")"
                                        : (preferredMCP.map { "接入 \($0.name)" } ?? "稍后在设置中选择客户端"),
                                    highlighted: store.anyMCPRegistered
                                ) {
                                    selectedMCP = preferredMCP
                                }
                                .disabled(store.anyMCPRegistered || preferredMCP == nil)
                            }

                            // Compact toggle strip
                            HStack(spacing: 12) {
                                welcomeTogglePill(
                                    title: "开机自启",
                                    isOn: Binding(
                                        get: { store.prefs.launchAtLogin },
                                        set: { store.setLaunchAtLogin($0) }
                                    ),
                                    disabled: false
                                )
                                welcomeTogglePill(
                                    title: "使用 Mac 时自动续期",
                                    isOn: Binding(
                                        get: { store.prefs.autoPassiveKeepalive && !store.envConfig.passiveToken.isEmpty },
                                        set: { newVal in store.updateTogglePreference { $0.autoPassiveKeepalive = newVal } }
                                    ),
                                    disabled: store.envConfig.passiveToken.isEmpty
                                )
                            }
                        } else if !store.isVerifiedConnected {
                            Text("连接后可以按需开启 Apple 提醒事项、日常续期或 AI 助手。")
                                .font(.system(size: 11.5))
                                .foregroundColor(AGTheme.inkMuted)
                                .fixedSize(horizontal: false, vertical: true)
                        }

                        if let msg = store.actionFeedback {
                            HStack(alignment: .top, spacing: 6) {
                                Circle()
                                    .fill(store.actionFeedbackIsError ? AGTheme.danger : AGTheme.success)
                                    .frame(width: 6, height: 6)
                                    .padding(.top, 5)
                                Text(msg)
                                    .font(.system(size: 11.5))
                                    .foregroundColor(store.actionFeedbackIsError ? AGTheme.danger : AGTheme.success)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(store.actionFeedbackIsError ? AGTheme.dangerSoft : AGTheme.successSoft)
                            .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                            .transition(.opacity.combined(with: .move(edge: .top)))
                        }
                    }
                    .padding(.horizontal, 24)
                    .padding(.vertical, 18)
                }

                Rectangle().fill(AGTheme.border).frame(height: 0.5)
                VStack(spacing: 8) {
                    Button {
                        if !store.isVerifiedConnected || store.markOnboardingComplete() { onFinish() }
                    } label: {
                        Text(store.isVerifiedConnected ? "开始使用" : "先收进菜单栏，稍后连接")
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundColor(.white)
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 10)
                            .background(AGTheme.ink)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                    }
                    .buttonStyle(AGPressableButtonStyle())
                    .disabled(store.isPairing || readingConfig)

                    Text("AfterGlow 伴侣 \(AGTheme.displayVersion) · 仅在顶部菜单栏安静运行")
                        .font(.system(size: 11))
                        .foregroundColor(AGTheme.inkMuted)
                }
                .padding(.horizontal, 24)
                .padding(.vertical, 14)
                .background(AGTheme.canvas)
            }
        }
        .frame(width: 500, height: 520)
        .preferredColorScheme(.light)
        .animation(reduceMotion ? nil : AGTheme.transitionSpring, value: store.actionFeedback)
        .alert(item: $selectedMCP) { target in
            Alert(
                title: Text("连接 \(target.name)？"),
                message: Text("将控制台地址与本机连接令牌写入 \(target.name) 的 MCP 配置。不含解密钥匙或自动续期令牌。"),
                primaryButton: .default(Text("写入配置")) { store.registerMCP(for: target) },
                secondaryButton: .cancel(Text("取消"))
            )
        }
        .onDisappear {
            pairingTask?.cancel()
            pairingTask = nil
            selectedMCP = nil
            pairingInput = ""
            pairingError = nil
            editingConnection = false
        }
    }

    private func quickSetupCard(
        icon: String,
        title: String,
        subtitle: String,
        highlighted: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 10) {
                ZStack {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(highlighted ? AGTheme.successSoft : AGTheme.warmSoft)
                        .frame(width: 32, height: 32)
                    Image(systemName: icon)
                        .font(.system(size: 13.5))
                        .foregroundColor(highlighted ? AGTheme.success : AGTheme.warmText)
                }

                VStack(alignment: .leading, spacing: 2.5) {
                    Text(title)
                        .font(.system(size: 13))
                        .foregroundColor(AGTheme.ink)
                    Text(subtitle)
                        .font(.system(size: 11))
                        .foregroundColor(AGTheme.inkMuted)
                        .lineLimit(2)
                }
                Spacer(minLength: 4)
            }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(AGTheme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .stroke(highlighted ? AGTheme.successBorder : AGTheme.border, lineWidth: 0.75)
            )
        }
        .buttonStyle(AGPressableButtonStyle(pressedScale: 0.985))
    }

    private func welcomeTogglePill(title: String, isOn: Binding<Bool>, disabled: Bool) -> some View {
        HStack {
            Text(title)
                .font(.system(size: 13))
                .foregroundColor(AGTheme.ink)
            Spacer()
            Toggle(title, isOn: isOn)
                .labelsHidden()
                .toggleStyle(.switch)
                .controlSize(.small)
                .tint(AGTheme.success)
                .disabled(disabled)
        }
        .padding(.horizontal, 13)
        .padding(.vertical, 9.5)
        .background(AGTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke(AGTheme.border, lineWidth: 0.5)
        )
        .opacity(disabled ? 0.52 : 1)
    }
}
