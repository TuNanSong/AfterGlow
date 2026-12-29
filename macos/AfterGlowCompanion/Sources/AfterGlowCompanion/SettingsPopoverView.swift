import AppKit
import SwiftUI

struct SettingsPopoverView: View {
    @ObservedObject var store: CompanionStore
    var onBack: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            // Airy native macOS navigation bar — borderless back button, generous vertical breathing room
            ZStack {
                HStack {
                    Button(action: onBack) {
                        HStack(spacing: 3.5) {
                            Image(systemName: "chevron.left")
                                .font(.system(size: 12, weight: .medium))
                            Text("返回")
                                .font(.system(size: 13))
                        }
                        .foregroundColor(AGTheme.inkSecondary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 5)
                        .contentShape(Capsule())
                    }
                    .buttonStyle(AGPressableButtonStyle(pressedScale: 0.95, hoverOpacity: 1.0))
                    .agHoverHighlight(cornerRadius: 8)
                    .accessibilityLabel("返回主面板")
                    .help("返回主面板")

                    Spacer()
                }

                Text("设置")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundColor(AGTheme.ink)
            }
            .padding(.horizontal, 14)
            .padding(.top, 18)
            .padding(.bottom, 13)

            Rectangle()
                .fill(AGTheme.border)
                .frame(height: 0.5)

            ScrollView(.vertical, showsIndicators: true) {
                VStack(alignment: .leading, spacing: 16) {
                    // Group 1: Daily companion switches
                    settingsSection(title: "日常守护") {
                        toggleCardRow(
                            icon: "power",
                            title: "开机自动启动",
                            subtitle: "登录 Mac 后安静常驻菜单栏",
                            isOn: Binding(
                                get: { store.prefs.launchAtLogin },
                                set: { store.setLaunchAtLogin($0) }
                            )
                        )
                        rowDivider
                        toggleCardRow(
                            icon: "clock.arrow.circlepath",
                            title: "使用 Mac 时自动续期",
                            subtitle: store.envConfig.passiveToken.isEmpty
                                ? "需先在网页配置中签发续期令牌"
                                : "仅在检测到解锁且正在使用时尝试，每天最多一次",
                            isOn: Binding(
                                get: { store.prefs.autoPassiveKeepalive && !store.envConfig.passiveToken.isEmpty },
                                set: { newVal in
                                    store.updateTogglePreference { $0.autoPassiveKeepalive = newVal }
                                }
                            ),
                            disabled: store.envConfig.passiveToken.isEmpty
                        )
                        rowDivider
                        toggleCardRow(
                            icon: "bell.badge",
                            title: "自动同步 Apple 提醒事项",
                            subtitle: store.remindersAuth == .authorized
                                ? "按控制台状态更新报平安提醒"
                                : "需要提醒事项权限，可在主面板授权",
                            isOn: Binding(
                                get: { store.prefs.syncAppleReminders },
                                set: { newVal in
                                    store.updateTogglePreference { $0.syncAppleReminders = newVal }
                                }
                            )
                        )
                    }

                    // Group 2: AI Assistant MCP Integration (Antigravity / Cursor / Codex)
                    settingsSection(title: "AI 助手接入（MCP）") {
                        ForEach(Array(store.mcpTargets.enumerated()), id: \.element.id) { idx, target in
                            if idx > 0 {
                                rowDivider
                            }
                            HStack(spacing: 10) {
                                ZStack {
                                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                                        .fill(target.isRegistered ? AGTheme.successSoft : AGTheme.surfaceSubtle)
                                        .frame(width: 26, height: 26)
                                    Image(systemName: "chevron.left.forwardslash.chevron.right")
                                        .font(.system(size: 11))
                                        .foregroundColor(target.isRegistered ? AGTheme.success : AGTheme.inkMuted)
                                }

                                VStack(alignment: .leading, spacing: 2.5) {
                                    Text(target.name)
                                        .font(.system(size: 13))
                                        .foregroundColor(AGTheme.ink)
                                    Text(target.isRegistered ? "已接入 · 仅含基础连接令牌" : (target.isInstalledDir ? "检测到配置目录，可一键写入" : "未检测到目录，点击自动创建"))
                                        .font(.system(size: 11))
                                        .foregroundColor(AGTheme.inkMuted)
                                }
                                Spacer()
                                Button {
                                    store.registerMCP(for: target)
                                } label: {
                                    Text(target.isRegistered ? "更新" : "写入")
                                        .font(.system(size: 12))
                                        .foregroundColor(AGTheme.ink)
                                        .padding(.horizontal, 11)
                                        .padding(.vertical, 4.5)
                                        .background(AGTheme.surfaceSubtle)
                                        .clipShape(Capsule())
                                }
                                .buttonStyle(AGPressableButtonStyle(pressedScale: 0.94))
                                .disabled(!store.isVerifiedConnected || store.isPairing)
                                .help(store.isVerifiedConnected ? "写入该客户端的连接配置" : "请先连接控制台")
                            }
                            .padding(.horizontal, 12)
                            .padding(.vertical, 9.5)
                            .agHoverHighlight()
                        }
                    }

                    // Group 3: High-risk whitelist cleanup safety lock
                    settingsSection(title: "高危保护 · 白名单清理安全锁") {
                        VStack(alignment: .leading, spacing: 8) {
                            HStack(spacing: 10) {
                                ZStack {
                                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                                        .fill(store.prefs.armedCleanup ? AGTheme.dangerSoft : AGTheme.successSoft)
                                        .frame(width: 26, height: 26)
                                    Image(systemName: store.prefs.armedCleanup ? "lock.open.fill" : "lock.shield.fill")
                                        .font(.system(size: 11.5))
                                        .foregroundColor(store.prefs.armedCleanup ? AGTheme.danger : AGTheme.success)
                                }

                                VStack(alignment: .leading, spacing: 2.5) {
                                    Text("允许正式交接时清理指定目录")
                                        .font(.system(size: 13))
                                        .foregroundColor(store.prefs.armedCleanup ? AGTheme.danger : AGTheme.ink)
                                    Text(
                                        store.prefs.armedCleanup
                                            ? "已解锁（平时绝不动文件，仅交接期生效）"
                                            : "默认锁定（平时与自检均绝不删文件）"
                                    )
                                    .font(.system(size: 11))
                                    .foregroundColor(AGTheme.inkMuted)
                                    .fixedSize(horizontal: false, vertical: true)
                                }

                                Spacer()

                                Toggle("允许正式交接时清理指定目录", isOn: Binding(
                                    get: { store.prefs.armedCleanup },
                                    set: { store.setArmedCleanup($0) }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                                .controlSize(.small)
                                .tint(AGTheme.danger)
                                .accessibilityHint("开启前须验证触控ID或系统密码并二次确认")
                            }

                            Text("开启前强制验证触控ID / 系统密码并二次确认，关闭无需验证。")
                                .font(.system(size: 11))
                                .foregroundColor(AGTheme.warmText)
                                .padding(.leading, 36)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 10)
                    }

                    // Group 4: Diagnostics & Maintenance
                    settingsSection(title: "连接与维护") {
                        actionRow(
                            icon: "heart.text.square",
                            title: store.isSyncingCycle ? "正在执行本机自检…" : "立即上报本机状态",
                            buttonTitle: "运行",
                            disabled: store.isSyncingCycle || !store.envConfig.isConfigured
                        ) {
                            Task { await store.runCompanionCycleOnce(silent: false) }
                        }
                        rowDivider
                        actionRow(
                            icon: "qrcode",
                            title: "重新配对 / 欢迎引导页",
                            buttonTitle: "打开"
                        ) {
                            store.onRequestOpenWelcome?()
                        }
                        rowDivider
                        actionRow(
                            icon: "folder",
                            title: "打开本机日志目录",
                            buttonTitle: "查看"
                        ) {
                            store.openLogsFolder()
                        }
                    }
                }
                .padding(.horizontal, 18)
                .padding(.vertical, 16)
            }
        }
    }

    private var rowDivider: some View {
        Rectangle()
            .fill(AGTheme.border)
            .frame(height: 0.5)
            .padding(.leading, 48)
    }

    private func settingsSection<Content: View>(title: String, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            Text(title)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundColor(AGTheme.inkMuted)
                .padding(.leading, 3)
            VStack(spacing: 0) {
                content()
            }
            .background(AGTheme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .stroke(AGTheme.border, lineWidth: 0.5)
            )
            .shadow(color: AGTheme.ink.opacity(0.025), radius: 5, x: 0, y: 1.5)
        }
    }

    private func toggleCardRow(
        icon: String,
        title: String,
        subtitle: String,
        isOn: Binding<Bool>,
        disabled: Bool = false
    ) -> some View {
        HStack(spacing: 10) {
            ZStack {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(AGTheme.surfaceSubtle)
                    .frame(width: 26, height: 26)
                Image(systemName: icon)
                    .font(.system(size: 11.5))
                    .foregroundColor(AGTheme.inkSecondary)
            }

            VStack(alignment: .leading, spacing: 2.5) {
                Text(title)
                    .font(.system(size: 13))
                    .foregroundColor(AGTheme.ink)
                Text(subtitle)
                    .font(.system(size: 11))
                    .foregroundColor(AGTheme.inkMuted)
            }
            Spacer()
            Toggle(title, isOn: isOn)
                .labelsHidden()
                .toggleStyle(.switch)
                .controlSize(.small)
                .tint(AGTheme.success)
                .disabled(disabled)
                .accessibilityHint(subtitle)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9.5)
        .opacity(disabled ? 0.52 : 1)
    }

    private func actionRow(
        icon: String,
        title: String,
        buttonTitle: String,
        disabled: Bool = false,
        action: @escaping () -> Void
    ) -> some View {
        HStack(spacing: 10) {
            ZStack {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(AGTheme.surfaceSubtle)
                    .frame(width: 26, height: 26)
                Image(systemName: icon)
                    .font(.system(size: 11.5))
                    .foregroundColor(AGTheme.inkSecondary)
            }
            Text(title)
                .font(.system(size: 13))
                .foregroundColor(AGTheme.ink)
            Spacer()
            Button(action: action) {
                Text(buttonTitle)
                    .font(.system(size: 12))
                    .foregroundColor(AGTheme.ink)
                    .padding(.horizontal, 11)
                    .padding(.vertical, 4.5)
                    .background(AGTheme.surfaceSubtle)
                    .clipShape(Capsule())
            }
            .buttonStyle(AGPressableButtonStyle(pressedScale: 0.94))
            .disabled(disabled)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9.5)
        .agHoverHighlight()
        .opacity(disabled ? 0.52 : 1)
    }
}
