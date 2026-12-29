import AppKit
import CoreText
import SwiftUI

enum AGTheme {
    // Exact AfterGlow warm architectural parchment design tokens
    static let canvas = Color(red: 0.976, green: 0.965, blue: 0.941)         // #F9F6F0
    static let surface = Color(red: 1.000, green: 0.996, blue: 0.984)        // #FFFEFB
    static let surfaceSubtle = Color(red: 0.949, green: 0.929, blue: 0.894)  // #F2EDE4
    static let border = Color(red: 0.078, green: 0.086, blue: 0.122).opacity(0.085)
    static let borderStrong = Color(red: 0.078, green: 0.086, blue: 0.122).opacity(0.16)
    static let shellBorder = Color(red: 0.078, green: 0.086, blue: 0.122).opacity(0.14)

    static let ink = Color(red: 0.078, green: 0.086, blue: 0.122)            // #14161F
    static let inkSecondary = Color(red: 0.290, green: 0.306, blue: 0.361)   // #4A4E5C
    static let inkMuted = Color(red: 0.392, green: 0.408, blue: 0.459)       // #646875

    static let warm = Color(red: 0.784, green: 0.427, blue: 0.176)           // #C86D2D
    static let warmText = Color(red: 0.549, green: 0.271, blue: 0.086)       // #8C4516
    static let warmSoft = Color(red: 0.984, green: 0.949, blue: 0.910)       // #FBF2E8
    static let warmBorder = Color(red: 0.933, green: 0.843, blue: 0.745)     // #EED7BE

    static let success = Color(red: 0.118, green: 0.373, blue: 0.259)        // #1E5F42
    static let successSoft = Color(red: 0.929, green: 0.965, blue: 0.945)    // #EDF6F1
    static let successBorder = Color(red: 0.741, green: 0.875, blue: 0.808)  // #BDDFCE

    static let danger = Color(red: 0.624, green: 0.165, blue: 0.149)         // #9F2A26
    static let dangerSoft = Color(red: 0.992, green: 0.945, blue: 0.941)     // #FDF1F0
    static let dangerBorder = Color(red: 0.937, green: 0.780, blue: 0.773)   // #EFC7C5

    // Exact website `glow-text-sky` gradient stops (#2F5BEA -> #7C6BF5 -> #DE7428 -> #F59E0B)
    static let glowWordmarkGradient = LinearGradient(
        stops: [
            .init(color: Color(red: 0.184, green: 0.357, blue: 0.918), location: 0.00),
            .init(color: Color(red: 0.486, green: 0.420, blue: 0.961), location: 0.48),
            .init(color: Color(red: 0.871, green: 0.455, blue: 0.157), location: 0.84),
            .init(color: Color(red: 0.961, green: 0.620, blue: 0.043), location: 1.00),
        ],
        startPoint: .topLeading,
        endPoint: .bottomTrailing
    )

    static let transitionSpring = Animation.spring(response: 0.28, dampingFraction: 0.84)
    static let hoverEase = Animation.easeOut(duration: 0.14)
    static let appVersion = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "0.3.0"
    static let displayVersion: String = {
        guard let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String else {
            return appVersion
        }
        return "\(appVersion) (\(build))"
    }()

    @MainActor private static var fontRegistered = false

    /// Registers bundled Fraunces-SemiBold.ttf with CoreText once so SwiftUI matches the website wordmark 1:1.
    @MainActor
    static func registerBundledFonts(extraSearchURLs: [URL] = []) {
        guard !fontRegistered else { return }
        var candidates: [URL] = []
        if let resURL = Bundle.main.url(forResource: "Fraunces-SemiBold", withExtension: "ttf") {
            candidates.append(resURL)
        }
        candidates.append(
            Bundle.main.bundleURL.appendingPathComponent("Contents/Resources/Fraunces-SemiBold.ttf")
        )
        candidates.append(contentsOf: extraSearchURLs)

        for url in candidates where FileManager.default.fileExists(atPath: url.path) {
            var errRef: Unmanaged<CFError>?
            let registered = CTFontManagerRegisterFontsForURL(url as CFURL, .process, &errRef)
            if registered || NSFont(name: "Fraunces-SemiBold", size: 14) != nil {
                fontRegistered = true
                return
            }
        }
    }

    static func brandFont(size: CGFloat) -> Font {
        if NSFont(name: "Fraunces-SemiBold", size: size) != nil {
            return .custom("Fraunces-SemiBold", size: size)
        }
        if NSFont(name: "Fraunces SemiBold", size: size) != nil {
            return .custom("Fraunces SemiBold", size: size)
        }
        return .system(size: size, weight: .semibold, design: .serif)
    }

    static func serifFont(size: CGFloat, weight: Font.Weight = .medium) -> Font {
        if NSFont(name: "Songti SC", size: size) != nil {
            return .custom("Songti SC", size: size).weight(weight)
        }
        return .system(size: size, weight: weight, design: .serif)
    }
}

/// Tactile macOS hover + spring press feedback for buttons and interactive cards (respects Reduce Motion).
struct AGPressableButtonStyle: ButtonStyle {
    var pressedScale: CGFloat = 0.972
    var hoverOpacity: Double = 0.96
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        AGPressableLabel(
            configuration: configuration,
            pressedScale: pressedScale,
            hoverOpacity: hoverOpacity,
            reduceMotion: reduceMotion
        )
    }
}

private struct AGPressableLabel: View {
    let configuration: ButtonStyle.Configuration
    let pressedScale: CGFloat
    let hoverOpacity: Double
    let reduceMotion: Bool
    @State private var isHovered = false
    @State private var cursorPushed = false

    var body: some View {
        configuration.label
            .brightness(isHovered && !configuration.isPressed ? -0.025 : 0)
            .scaleEffect((configuration.isPressed && !reduceMotion) ? pressedScale : 1.0)
            .opacity(configuration.isPressed ? 0.90 : (isHovered ? hoverOpacity : 1.0))
            .animation(reduceMotion ? nil : .spring(response: 0.20, dampingFraction: 0.74), value: configuration.isPressed)
            .animation(reduceMotion ? nil : AGTheme.hoverEase, value: isHovered)
            .onHover { hovering in
                isHovered = hovering
                if hovering && !cursorPushed {
                    NSCursor.pointingHand.push()
                    cursorPushed = true
                } else if !hovering && cursorPushed {
                    NSCursor.pop()
                    cursorPushed = false
                }
            }
            .onDisappear {
                if cursorPushed {
                    NSCursor.pop()
                    cursorPushed = false
                }
            }
    }
}

/// Subtle warm row highlight on pointer hover for macOS native feel.
struct AGHoverSurfaceModifier: ViewModifier {
    var cornerRadius: CGFloat = 0
    var tint: Color = AGTheme.surfaceSubtle.opacity(0.65)
    @State private var isHovered = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func body(content: Content) -> some View {
        content
            .background(
                RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                    .fill(isHovered ? tint : Color.clear)
            )
            .animation(reduceMotion ? nil : AGTheme.hoverEase, value: isHovered)
            .onHover { hovering in
                isHovered = hovering
            }
    }
}

extension View {
    func agHoverHighlight(cornerRadius: CGFloat = 0, tint: Color = AGTheme.surfaceSubtle.opacity(0.55)) -> some View {
        modifier(AGHoverSurfaceModifier(cornerRadius: cornerRadius, tint: tint))
    }
}

/// Exact 1:1 SwiftUI recreation of the website `BrandMark` (white-to-cool tile + twilight gradient arch + warm sunset core + horizon bar).
struct AGArchMark: View {
    var size: CGFloat = 32
    var breathing: Bool = false

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var glowExpanded = false

    var body: some View {
        ZStack {
            if breathing && !reduceMotion {
                RoundedRectangle(cornerRadius: size * 0.28, style: .continuous)
                    .fill(
                        RadialGradient(
                            colors: [
                                Color(red: 0.961, green: 0.620, blue: 0.043).opacity(glowExpanded ? 0.22 : 0.10),
                                Color(red: 0.486, green: 0.420, blue: 0.961).opacity(glowExpanded ? 0.14 : 0.05),
                                Color.clear,
                            ],
                            center: .center,
                            startRadius: size * 0.15,
                            endRadius: size * 0.78
                        )
                    )
                    .frame(width: size * 1.42, height: size * 1.42)
                    .allowsHitTesting(false)
                    .onAppear {
                        withAnimation(.easeInOut(duration: 3.4).repeatForever(autoreverses: true)) {
                            glowExpanded = true
                        }
                    }
            }

            ZStack {
                // Soft white-to-cool offwhite rounded tile (#FFFFFF -> #F6F7FB)
                RoundedRectangle(cornerRadius: size * 0.24, style: .continuous)
                    .fill(
                        LinearGradient(
                            colors: [
                                Color.white,
                                Color(red: 0.965, green: 0.969, blue: 0.984),
                            ],
                            startPoint: .topLeading,
                            endPoint: UnitPoint(x: 0.85, y: 1.0)
                        )
                    )

                // Arch + sunset core + horizon bar drawn in exact 120x120 SVG coordinate space
                Canvas { ctx, canvasSize in
                    let sx = canvasSize.width / 120.0
                    let sy = canvasSize.height / 120.0

                    // Arch path: M35 93 V54 A25 25 0 0 1 85 54 V93 Z
                    var arch = Path()
                    arch.move(to: CGPoint(x: 35 * sx, y: 93 * sy))
                    arch.addLine(to: CGPoint(x: 35 * sx, y: 54 * sy))
                    arch.addArc(
                        center: CGPoint(x: 60 * sx, y: 54 * sy),
                        radius: 25 * sx,
                        startAngle: .degrees(180),
                        endAngle: .degrees(0),
                        clockwise: false
                    )
                    arch.addLine(to: CGPoint(x: 85 * sx, y: 93 * sy))
                    arch.closeSubpath()

                    // Layer 1: Twilight vertical gradient (#3B82F6 -> #7C6BF5 -> #F59E0B -> #FDA4AF)
                    let twilight = Gradient(stops: [
                        .init(color: Color(red: 0.231, green: 0.510, blue: 0.965), location: 0.00),
                        .init(color: Color(red: 0.486, green: 0.420, blue: 0.961), location: 0.38),
                        .init(color: Color(red: 0.961, green: 0.620, blue: 0.043), location: 0.72),
                        .init(color: Color(red: 0.992, green: 0.643, blue: 0.686), location: 1.00),
                    ])
                    ctx.fill(
                        arch,
                        with: .linearGradient(
                            twilight,
                            startPoint: CGPoint(x: 60 * sx, y: 29 * sy),
                            endPoint: CGPoint(x: 60 * sx, y: 93 * sy)
                        )
                    )

                    // Layer 2: Warm radial sunset core (#FFF7ED 0.95 -> #FDE68A 0.58 -> #F59E0B 0.0)
                    let sunsetCore = Gradient(stops: [
                        .init(color: Color(red: 1.000, green: 0.969, blue: 0.929).opacity(0.95), location: 0.00),
                        .init(color: Color(red: 0.992, green: 0.902, blue: 0.541).opacity(0.58), location: 0.46),
                        .init(color: Color(red: 0.961, green: 0.620, blue: 0.043).opacity(0.00), location: 1.00),
                    ])
                    ctx.fill(
                        arch,
                        with: .radialGradient(
                            sunsetCore,
                            center: CGPoint(x: 60 * sx, y: 85 * sy),
                            startRadius: 0,
                            endRadius: 34 * sx
                        )
                    )

                    // Horizon baseline bar: x=28, y=93, w=64, h=3.5, rx=1.75, fill=#E2E8F0
                    let barRect = CGRect(x: 28 * sx, y: 93 * sy, width: 64 * sx, height: max(1.2, 3.5 * sy))
                    let barPath = Path(roundedRect: barRect, cornerRadius: max(0.6, 1.75 * sy))
                    ctx.fill(barPath, with: .color(Color(red: 0.886, green: 0.910, blue: 0.941)))
                }
            }
            .frame(width: size, height: size)
            .clipShape(RoundedRectangle(cornerRadius: size * 0.24, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: size * 0.24, style: .continuous)
                    .stroke(Color(red: 0.898, green: 0.906, blue: 0.922), lineWidth: 1) // #E5E7EB
            )
            .shadow(color: Color(red: 0.090, green: 0.098, blue: 0.137).opacity(0.08), radius: size * 0.14, x: 0, y: size * 0.05)
        }
        .frame(width: size, height: size)
    }
}

/// Exact 1:1 SwiftUI recreation of the website `BrandWordmark` (`After` in ink + `Glow` in twilight-warm gradient, using bundled Fraunces SemiBold).
struct AGBrandWordmark: View {
    var size: CGFloat = 24
    var showCompanionSuffix: Bool = true

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: size * 0.22) {
            HStack(spacing: 0) {
                Text("After")
                    .font(AGTheme.brandFont(size: size))
                    .tracking(-size * 0.025)
                    .foregroundColor(AGTheme.ink)
                Text("Glow")
                    .font(AGTheme.brandFont(size: size))
                    .tracking(-size * 0.025)
                    .foregroundStyle(AGTheme.glowWordmarkGradient)
            }

            if showCompanionSuffix {
                Text("伴侣")
                    .font(AGTheme.serifFont(size: size * 0.78, weight: .medium))
                    .foregroundColor(AGTheme.inkSecondary)
            }
        }
    }
}

/// Ultra-minimal single monochrome template icon for the macOS menu bar (zero extra status dot).
enum AGMenuBarIcon {
    static func makeTemplateImage() -> NSImage {
        let size = NSSize(width: 18, height: 18)
        let img = NSImage(size: size, flipped: false) { rect in
            NSColor.labelColor.setStroke()
            NSColor.labelColor.setFill()

            let padX: CGFloat = 4.0
            let baseY: CGFloat = 3.5
            let archW: CGFloat = rect.width - padX * 2
            let radius: CGFloat = archW / 2.0
            let springY: CGFloat = 9.5

            let arch = NSBezierPath()
            arch.lineWidth = 1.65
            arch.lineCapStyle = .round
            arch.lineJoinStyle = .round
            arch.move(to: NSPoint(x: padX, y: baseY))
            arch.line(to: NSPoint(x: padX, y: springY))
            arch.appendArc(
                withCenter: NSPoint(x: rect.midX, y: springY),
                radius: radius,
                startAngle: 180,
                endAngle: 0,
                clockwise: true
            )
            arch.line(to: NSPoint(x: rect.width - padX, y: baseY))
            arch.stroke()

            let horizon = NSBezierPath()
            horizon.lineWidth = 1.4
            horizon.lineCapStyle = .round
            horizon.move(to: NSPoint(x: 2.5, y: baseY))
            horizon.line(to: NSPoint(x: rect.width - 2.5, y: baseY))
            horizon.stroke()

            // Subtle inner sun dot representing living pulse
            let dotSize: CGFloat = 2.8
            let dotRect = NSRect(x: rect.midX - dotSize / 2, y: baseY + 2.3, width: dotSize, height: dotSize)
            NSBezierPath(ovalIn: dotRect).fill()

            return true
        }
        img.isTemplate = true
        return img
    }
}
