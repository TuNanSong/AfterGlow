import SwiftUI

@MainActor
final class PopoverPresentationState: ObservableObject {
    @Published var arrowX: CGFloat = PopoverRootView.popoverWidth / 2.0
}

/// Seamless single-piece bubble + top pointer triangle so arrow and body share ONE exact uniform fill & stroke (zero two-tone seam).
struct AGPopoverBubbleShape: Shape {
    var cornerRadius: CGFloat = 16
    var arrowWidth: CGFloat = 20
    var arrowHeight: CGFloat = 9
    var arrowX: CGFloat

    var animatableData: CGFloat {
        get { arrowX }
        set { arrowX = newValue }
    }

    func path(in rect: CGRect) -> Path {
        let r = min(cornerRadius, rect.width / 2, (rect.height - arrowHeight) / 2)
        let topY = rect.minY + arrowHeight
        let minArrowX = rect.minX + r + arrowWidth / 2 + 4
        let maxArrowX = rect.maxX - r - arrowWidth / 2 - 4
        let cx = min(max(arrowX, minArrowX), maxArrowX)
        let halfW = arrowWidth / 2

        var p = Path()
        // Start right after top-left corner curve on the top edge
        p.move(to: CGPoint(x: rect.minX + r, y: topY))

        // Smooth rounded pointer arrow integrated seamlessly into top edge
        p.addLine(to: CGPoint(x: cx - halfW, y: topY))
        p.addCurve(
            to: CGPoint(x: cx, y: rect.minY),
            control1: CGPoint(x: cx - halfW * 0.42, y: topY),
            control2: CGPoint(x: cx - halfW * 0.22, y: rect.minY)
        )
        p.addCurve(
            to: CGPoint(x: cx + halfW, y: topY),
            control1: CGPoint(x: cx + halfW * 0.22, y: rect.minY),
            control2: CGPoint(x: cx + halfW * 0.42, y: topY)
        )

        // Top-right corner
        p.addLine(to: CGPoint(x: rect.maxX - r, y: topY))
        p.addArc(
            center: CGPoint(x: rect.maxX - r, y: topY + r),
            radius: r,
            startAngle: .degrees(-90),
            endAngle: .degrees(0),
            clockwise: false
        )

        // Bottom-right corner
        p.addLine(to: CGPoint(x: rect.maxX, y: rect.maxY - r))
        p.addArc(
            center: CGPoint(x: rect.maxX - r, y: rect.maxY - r),
            radius: r,
            startAngle: .degrees(0),
            endAngle: .degrees(90),
            clockwise: false
        )

        // Bottom-left corner
        p.addLine(to: CGPoint(x: rect.minX + r, y: rect.maxY))
        p.addArc(
            center: CGPoint(x: rect.minX + r, y: rect.maxY - r),
            radius: r,
            startAngle: .degrees(90),
            endAngle: .degrees(180),
            clockwise: false
        )

        // Top-left corner
        p.addLine(to: CGPoint(x: rect.minX, y: topY + r))
        p.addArc(
            center: CGPoint(x: rect.minX + r, y: topY + r),
            radius: r,
            startAngle: .degrees(180),
            endAngle: .degrees(270),
            clockwise: false
        )
        p.closeSubpath()
        return p
    }
}

struct PopoverRootView: View {
    @ObservedObject var store: CompanionStore
    @ObservedObject var presentation: PopoverPresentationState
    @State private var showingSettings = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    var onClose: () -> Void

    static let popoverWidth: CGFloat = 364
    static let contentHeight: CGFloat = 456
    static let footerHeight: CGFloat = 40
    static let arrowHeight: CGFloat = 9
    static let shadowMargin: CGFloat = 2

    static var bubbleHeight: CGFloat { arrowHeight + contentHeight + 1 + footerHeight }
    static var panelOuterWidth: CGFloat { popoverWidth + shadowMargin * 2 }
    static var panelOuterHeight: CGFloat { bubbleHeight + shadowMargin * 2 }

    private var switchAnimation: Animation {
        reduceMotion ? .easeInOut(duration: 0.14) : AGTheme.transitionSpring
    }

    var body: some View {
        let bubbleShape = AGPopoverBubbleShape(
            cornerRadius: 16,
            arrowWidth: 20,
            arrowHeight: Self.arrowHeight,
            arrowX: presentation.arrowX
        )

        ZStack(alignment: .top) {
            // Unified single-color bubble (arrow + body share exact #F9F6F0 fill; macOS WindowServer renders smooth unclipped shadow)
            bubbleShape
                .fill(AGTheme.canvas)

            // Main content clipped inside the bubble shape below the arrow tip
            VStack(spacing: 0) {
                Color.clear
                    .frame(height: Self.arrowHeight)

                ZStack(alignment: .bottom) {
                    MainPopoverView(store: store, onOpenSettings: {
                        withAnimation(switchAnimation) {
                            showingSettings = true
                        }
                    })
                    .offset(x: showingSettings ? (reduceMotion ? 0 : -Self.popoverWidth * 0.28) : 0)
                    .opacity(showingSettings ? 0 : 1)
                    .allowsHitTesting(!showingSettings)
                    .accessibilityHidden(showingSettings)

                    SettingsPopoverView(store: store) {
                        withAnimation(switchAnimation) {
                            showingSettings = false
                        }
                    }
                    .offset(x: showingSettings ? 0 : (reduceMotion ? 0 : Self.popoverWidth))
                    .opacity(showingSettings ? 1 : 0)
                    .allowsHitTesting(showingSettings)
                    .accessibilityHidden(!showingSettings)

                    // Floating live feedback banner pinned cleanly above footer (never clips footer height)
                    if let msg = store.actionFeedback {
                        HStack(alignment: .top, spacing: 6) {
                            Circle()
                                .fill(store.actionFeedbackIsError ? AGTheme.danger : AGTheme.success)
                                .frame(width: 6, height: 6)
                                .padding(.top, 5)
                            Text(msg)
                                .font(.system(size: 11.5))
                                .foregroundColor(store.actionFeedbackIsError ? AGTheme.danger : AGTheme.success)
                                .lineLimit(3)
                                .fixedSize(horizontal: false, vertical: true)
                                .help(msg)
                            Spacer(minLength: 0)
                            Button { store.actionFeedback = nil } label: {
                                Image(systemName: "xmark")
                                    .frame(width: 20, height: 20)
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel("关闭提示")
                        }
                        .padding(.horizontal, 14)
                        .padding(.vertical, 8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(store.actionFeedbackIsError ? AGTheme.dangerSoft : AGTheme.successSoft)
                        .overlay(
                            Rectangle()
                                .frame(height: 0.5)
                                .foregroundColor(store.actionFeedbackIsError ? AGTheme.dangerBorder : AGTheme.successBorder),
                            alignment: .top
                        )
                        .transition(reduceMotion ? .opacity : .move(edge: .bottom).combined(with: .opacity))
                    }
                }
                .frame(width: Self.popoverWidth, height: Self.contentHeight)
                .clipped()

                Rectangle()
                    .fill(AGTheme.border)
                    .frame(height: 0.5)

                HStack(spacing: 8) {
                    Text("AfterGlow 伴侣 · \(AGTheme.displayVersion)")
                        .font(.system(size: 11))
                        .foregroundColor(AGTheme.inkMuted)

                    Spacer()

                    if showingSettings {
                        Button {
                            NSApp.terminate(nil)
                        } label: {
                            Text("退出伴侣")
                                .font(.system(size: 11.5))
                                .foregroundColor(AGTheme.danger)
                                .padding(.horizontal, 9)
                                .padding(.vertical, 3.5)
                                .background(AGTheme.dangerSoft.opacity(0.9))
                                .clipShape(Capsule())
                        }
                        .buttonStyle(AGPressableButtonStyle(pressedScale: 0.94))
                        .help("退出顶部菜单栏伴侣")
                    } else {
                        Button {
                            withAnimation(switchAnimation) {
                                showingSettings = true
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "gearshape")
                                    .font(.system(size: 11.5))
                                Text("设置")
                                    .font(.system(size: 11.5))
                            }
                            .foregroundColor(AGTheme.inkSecondary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 4)
                            .background(AGTheme.surface)
                            .clipShape(Capsule())
                            .overlay(Capsule().stroke(AGTheme.border, lineWidth: 0.5))
                        }
                        .buttonStyle(AGPressableButtonStyle(pressedScale: 0.94))
                        .accessibilityLabel("设置与本机接入")
                        .help("打开守护偏好、AI 接入与安全锁设置")
                    }
                }
                .padding(.horizontal, 16)
                .frame(height: Self.footerHeight)
                .background(AGTheme.canvas)
            }
            .clipShape(bubbleShape)
            .overlay(
                bubbleShape
                    .stroke(AGTheme.shellBorder, lineWidth: 0.75)
            )
        }
        .frame(width: Self.popoverWidth, height: Self.bubbleHeight)
        .padding(Self.shadowMargin)
        .frame(width: Self.panelOuterWidth, height: Self.panelOuterHeight)
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.18), value: store.actionFeedback)
        .preferredColorScheme(.light)
    }
}

struct MainPopoverView: View {
    @ObservedObject var store: CompanionStore
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    var onOpenSettings: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            headerSection

            if !store.envConfig.isConfigured {
                unconfiguredCard
                connectionSteps
                Spacer(minLength: 0)
            } else {
                primaryActionCard
                selfCheckCard
                Spacer(minLength: 0)
            }
        }
        .padding(.horizontal, 18)
        .padding(.top, 22)
        .padding(.bottom, 14)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }

    private var headerSection: some View {
        HStack(alignment: .center, spacing: 12) {
            AGArchMark(size: 38)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 7) {
                    Text(headerTitle)
                        .font(.system(size: 15.5, weight: .semibold))
                        .foregroundColor(AGTheme.ink)
                    statusInlineDot
                }

                TimelineView(.periodic(from: .now, by: 60)) { _ in
                    Text(store.statusDetail)
                        .font(.system(size: 11.5))
                        .monospacedDigit()
                        .foregroundColor(store.connectionError == nil ? AGTheme.inkMuted : AGTheme.danger)
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                        .help(store.statusDetail)
                }
            }

            Spacer(minLength: 4)

            if store.envConfig.isConfigured {
                Button {
                    Task { await store.refreshPulse() }
                } label: {
                    Image(systemName: "arrow.clockwise")
                        .font(.system(size: 12))
                        .foregroundColor(AGTheme.inkSecondary)
                        .rotationEffect(.degrees((store.isLoading && !reduceMotion) ? 360 : 0))
                        .animation((store.isLoading && !reduceMotion) ? .linear(duration: 0.85).repeatForever(autoreverses: false) : .default, value: store.isLoading)
                        .frame(width: 28, height: 28)
                        .background(AGTheme.surface)
                        .clipShape(Circle())
                        .overlay(Circle().stroke(AGTheme.border, lineWidth: 0.5))
                }
                .buttonStyle(AGPressableButtonStyle(pressedScale: 0.90))
                .disabled(store.isLoading || store.isPairing)
                .accessibilityLabel("刷新状态")
                .help("刷新最新守护倒计时")
            }
        }
    }

    private var statusInlineDot: some View {
        let (label, dotColor, textColor): (String, Color, Color) = {
            if !store.envConfig.isConfigured {
                return ("待配置", AGTheme.inkMuted, AGTheme.inkMuted)
            }
            if store.connectionError != nil {
                return ("离线", AGTheme.danger, AGTheme.danger)
            }
            if let p = store.pulse {
                if p.strongCheckinDue { return ("待复核", AGTheme.warm, AGTheme.warmText) }
                if p.isActive { return ("在线", AGTheme.success, AGTheme.success) }
                return (p.releaseStarted ? "请核对" : "需确认", AGTheme.warm, AGTheme.warmText)
            }
            return ("连接中", AGTheme.inkMuted, AGTheme.inkMuted)
        }()

        return HStack(spacing: 4) {
            Circle()
                .fill(dotColor)
                .frame(width: 5.5, height: 5.5)
            Text(label)
                .font(.system(size: 11))
                .foregroundColor(textColor)
        }
        .padding(.horizontal, 7)
        .padding(.vertical, 2)
        .background(dotColor.opacity(0.10))
        .clipShape(Capsule())
    }

    private var headerTitle: String {
        if store.configWarning != nil { return "配置需要检查" }
        if !store.envConfig.isConfigured { return "尚未配对" }
        if store.connectionError != nil { return "状态暂不可用" }
        return store.pulse?.statusDisplayTitle ?? "正在核对状态…"
    }

    private var unconfiguredCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("连接你的 AfterGlow 控制台")
                .font(.system(size: 13.5, weight: .medium))
                .foregroundColor(AGTheme.ink)
            Text("已有配对码或运行过本机配置脚本？打开连接窗口，按提示核对控制台。")
                .font(.system(size: 12))
                .foregroundColor(AGTheme.inkSecondary)
                .fixedSize(horizontal: false, vertical: true)
            Button {
                store.onRequestOpenWelcome?()
            } label: {
                Text("连接控制台")
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundColor(.white)
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 9)
                    .background(AGTheme.ink)
                    .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
            .buttonStyle(AGPressableButtonStyle())
        }
        .padding(14)
        .background(AGTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke(AGTheme.border, lineWidth: 0.5)
        )
    }

    private var connectionSteps: some View {
        VStack(alignment: .leading, spacing: 11) {
            Text("第一次使用")
                .font(.system(size: 11.5, weight: .medium))
                .foregroundColor(AGTheme.inkMuted)
            ForEach([
                ("1", "在本机或云端启动并初始化控制台。"),
                ("2", "打开网页中的「Mac 伴侣」，生成本机配置并复制配对码。"),
                ("3", "在上方连接窗口粘贴配对码，核对地址后连接。配对码仅供你本人使用。"),
            ], id: \.0) { symbol, text in
                HStack(alignment: .top, spacing: 8) {
                    Text(symbol)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundColor(AGTheme.warmText)
                        .frame(width: 17, height: 17)
                        .background(Circle().fill(AGTheme.warmSoft))
                    Text(text)
                        .foregroundColor(AGTheme.inkSecondary)
                        .lineSpacing(2)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .font(.system(size: 12.5))
            }
        }
        .padding(.horizontal, 5)
        .padding(.vertical, 8)
    }

    /// Unified primary card: concentric 12pt outer card with 8pt buttons and calm integrated console row.
    private var primaryActionCard: some View {
        VStack(spacing: 0) {
            if store.connectionError != nil {
                Button {
                    store.onRequestOpenWelcome?()
                } label: {
                    Label("检查连接或重新配对", systemImage: "link")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundColor(AGTheme.warmText)
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 10)
                        .background(AGTheme.warmSoft)
                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                }
                .buttonStyle(AGPressableButtonStyle())
                .padding(12)
            } else if let pulse = store.pulse, pulse.releaseStarted {
                Label("请在控制台查看交接记录。提交给发信服务后，仍需核对对方是否收到。", systemImage: "envelope")
                    .font(.system(size: 12))
                    .foregroundColor(AGTheme.warmText)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(12)
            } else if let pulse = store.pulse, pulse.allowsStrongCheckin {
                VStack(alignment: .leading, spacing: 8) {
                    HStack(spacing: 8) {
                        Button {
                            store.openStrongBiometricCheckin()
                        } label: {
                            Label("本人签到", systemImage: "touchid")
                                .font(.system(size: 12.5, weight: .medium))
                                .foregroundColor(.white)
                                .frame(maxWidth: .infinity)
                                .padding(.vertical, 9)
                                .background(AGTheme.ink)
                                .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                        }
                        .buttonStyle(AGPressableButtonStyle())
                        .help("在网页上用通行密钥或登录控制台完成主动签到")
                        if pulse.isActive && !pulse.strongCheckinDue && !store.envConfig.passiveToken.isEmpty && !store.passiveTokenRejected {
                            Button {
                                Task { await store.sendQuickPassiveKeepAlive() }
                            } label: {
                                Label(store.isCheckingIn ? "续期中…" : "日常续期", systemImage: "hand.wave")
                                    .font(.system(size: 12.5))
                                    .foregroundColor(AGTheme.ink)
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 9)
                                    .background(AGTheme.surfaceSubtle)
                                    .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                            }
                            .buttonStyle(AGPressableButtonStyle())
                            .disabled(!store.canCheckInPassively)
                            .help("延长日常倒计时，不重置本人复核期限")
                        }
                    }
                    if pulse.isActive {
                        Text(store.passiveTokenRejected ? "续期凭据已失效，请重新配对。" : pulse.actionHint)
                            .font(.system(size: 11))
                            .foregroundColor(store.passiveTokenRejected ? AGTheme.warmText : AGTheme.inkMuted)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.top, 12)
                .padding(.bottom, 10)
            }

            Rectangle()
                .fill(AGTheme.border)
                .frame(height: 0.5)
                .padding(.horizontal, 12)

            Button {
                store.openWebConsole()
            } label: {
                HStack(spacing: 10) {
                    ZStack {
                        RoundedRectangle(cornerRadius: 7, style: .continuous)
                            .fill(AGTheme.warmSoft)
                            .frame(width: 26, height: 26)
                        Image(systemName: "globe")
                            .font(.system(size: 12))
                            .foregroundColor(AGTheme.warmText)
                    }

                    VStack(alignment: .leading, spacing: 1.5) {
                        Text("打开网页控制台")
                            .font(.system(size: 13))
                            .foregroundColor(AGTheme.ink)
                        Text(store.envConfig.displayHost)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundColor(AGTheme.inkMuted)
                            .lineLimit(1)
                    }

                    Spacer()

                    Image(systemName: "arrow.up.right")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundColor(AGTheme.inkMuted)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 9.5)
                .contentShape(Rectangle())
            }
            .buttonStyle(AGPressableButtonStyle(pressedScale: 0.992, hoverOpacity: 1.0))
            .agHoverHighlight(tint: AGTheme.warmSoft.opacity(0.45))
        }
        .background(AGTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke(AGTheme.border, lineWidth: 0.5)
        )
        .shadow(color: AGTheme.ink.opacity(0.03), radius: 6, x: 0, y: 2)
    }

    private var selfCheckCard: some View {
        VStack(alignment: .leading, spacing: 7) {
            Text("本机守护自检")
                .font(.system(size: 11.5, weight: .medium))
                .foregroundColor(AGTheme.inkMuted)
                .padding(.leading, 3)

            VStack(spacing: 0) {
                checkRow(
                    icon: "bell.badge.fill",
                    title: "Apple 提醒事项",
                    status: store.prefs.syncAppleReminders ? store.remindersAuth.label : "同步已关闭",
                    isGood: store.prefs.syncAppleReminders && store.remindersAuth == .authorized,
                    actionTitle: !store.prefs.syncAppleReminders || store.remindersAuth == .authorized
                        ? nil : (store.remindersAuth == .writeOnly ? "升级权限" : "去授权"),
                    showChevron: !store.prefs.syncAppleReminders,
                    action: !store.prefs.syncAppleReminders ? onOpenSettings
                        : (store.remindersAuth == .authorized ? nil : { store.requestRemindersAccess() })
                )
                rowDivider
                checkRow(
                    icon: "sparkles",
                    title: "AI 助手（MCP）",
                    status: store.anyMCPRegistered ? "已接入" : "未写入",
                    isGood: store.anyMCPRegistered,
                    showChevron: true,
                    action: onOpenSettings
                )
                rowDivider
                checkRow(
                    icon: "clock.arrow.circlepath",
                    title: "用电脑自动续期",
                    status: store.passiveAvailability.rawValue,
                    isGood: store.passiveAvailability == .enabled,
                    isWarn: store.passiveAvailability == .rejected || store.passiveAvailability == .checkinRequired,
                    showChevron: true,
                    action: onOpenSettings
                )
                rowDivider
                checkRow(
                    icon: store.prefs.armedCleanup ? "lock.open.fill" : "lock.shield.fill",
                    title: "清理安全锁",
                    status: store.prefs.armedCleanup ? "已解锁" : "已保护",
                    isGood: !store.prefs.armedCleanup,
                    isWarn: store.prefs.armedCleanup,
                    showChevron: true,
                    action: onOpenSettings
                )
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

    private var rowDivider: some View {
        Rectangle()
            .fill(AGTheme.border)
            .frame(height: 0.5)
            .padding(.leading, 48)
    }

    private func checkRow(
        icon: String,
        title: String,
        status: String,
        isGood: Bool,
        isWarn: Bool = false,
        actionTitle: String? = nil,
        showChevron: Bool = false,
        action: (() -> Void)? = nil
    ) -> some View {
        let iconTint = isWarn ? AGTheme.warmText : (isGood ? AGTheme.success : AGTheme.inkMuted)
        let iconBg = isWarn ? AGTheme.warmSoft : (isGood ? AGTheme.successSoft : AGTheme.surfaceSubtle)

        let rowContent = HStack(spacing: 10) {
            ZStack {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(iconBg)
                    .frame(width: 26, height: 26)
                Image(systemName: icon)
                    .font(.system(size: 11.5))
                    .foregroundColor(iconTint)
            }

            Text(title)
                .font(.system(size: 13))
                .foregroundColor(AGTheme.ink)

            Spacer()

            if let actionTitle {
                Text(actionTitle)
                    .font(.system(size: 11.5))
                    .foregroundColor(AGTheme.ink)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 3.5)
                    .background(AGTheme.surfaceSubtle)
                    .clipShape(Capsule())
            } else {
                HStack(spacing: 5) {
                    Circle()
                        .fill(isWarn ? AGTheme.warm : (isGood ? AGTheme.success : AGTheme.inkMuted.opacity(0.5)))
                        .frame(width: 5.5, height: 5.5)
                    Text(status)
                        .font(.system(size: 12))
                        .foregroundColor(isWarn ? AGTheme.warmText : (isGood ? AGTheme.success : AGTheme.inkMuted))
                    if showChevron {
                        Image(systemName: "chevron.right")
                            .font(.system(size: 9.5, weight: .medium))
                            .foregroundColor(AGTheme.inkMuted.opacity(0.6))
                            .padding(.leading, 1)
                    }
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8.5)
        .contentShape(Rectangle())

        return Group {
            if let action {
                Button(action: action) {
                    rowContent
                }
                .buttonStyle(AGPressableButtonStyle(pressedScale: 0.992, hoverOpacity: 1.0))
                .agHoverHighlight()
            } else {
                rowContent
            }
        }
    }
}
