import AppKit
import Foundation

// Fast path: when invoked with `--reminders-cli`, run native EventKit helper inside this exact signed app binary
// so macOS TCC attributes Apple Reminders permissions uniformly to io.afterglow.companion.
let cliArgs = Array(CommandLine.arguments.dropFirst())
if cliArgs.first == "--reminders-cli" {
    RemindersCLI.run(args: Array(cliArgs.dropFirst()))
}

MainActor.assumeIsolated {
    let app = NSApplication.shared
    let delegate = AppDelegate()
    app.delegate = delegate
    app.run()
}
