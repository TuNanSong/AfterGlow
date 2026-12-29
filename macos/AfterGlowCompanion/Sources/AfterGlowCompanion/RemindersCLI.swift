import EventKit
import Foundation

// Unified native EventKit CLI mode invoked as:
//   AfterGlowCompanion --reminders-cli <status|request-access|reminder> ...
// Running inside the main AfterGlowCompanion binary ensures 100% shared macOS TCC identity (io.afterglow.companion).

enum RemindersCLI {
    private struct Envelope<T: Encodable>: Encodable {
        let success: Bool
        let output: T?
        let error: String?
    }

    private struct StatusPayload: Encodable {
        let running: Bool
        let authorized: Bool
        let status: String
        let backend: String
    }

    private struct ListPayload: Encodable {
        let id: String
        let title: String
    }

    private struct ReminderItemPayload: Encodable {
        let id: String
        let title: String
        let completed: Bool
        let list_id: String
        let due_date: String?
    }

    private struct CreatedPayload: Encodable {
        let id: String
        let title: String
    }

    private struct DeletedPayload: Encodable {
        let deleted: Bool
        let id: String
    }

    private final class LockedBox<T>: @unchecked Sendable {
        private let lock = NSLock()
        private var value: T
        init(_ initial: T) { self.value = initial }
        func set(_ newValue: T) {
            lock.lock(); defer { lock.unlock() }
            value = newValue
        }
        func get() -> T {
            lock.lock(); defer { lock.unlock() }
            return value
        }
    }

    static func run(args: [String]) -> Never {
        guard let cmd = args.first else {
            fail("usage: afterglow-reminders <status|request-access|reminder> ...")
        }
        let store = EKEventStore()

        switch cmd {
        case "status":
            let auth = authStatus()
            emit(Envelope(
                success: true,
                output: StatusPayload(running: auth.authorized, authorized: auth.authorized, status: auth.label, backend: "afterglow-reminders"),
                error: nil
            ))

        case "request-access":
            let granted = requestAccess(store: store)
            let auth = authStatus()
            emit(Envelope(
                success: granted && auth.authorized,
                output: StatusPayload(running: auth.authorized, authorized: auth.authorized, status: auth.label, backend: "afterglow-reminders"),
                error: granted ? nil : "reminders_access_denied"
            ), exitCode: (granted && auth.authorized) ? 0 : 1)

        case "reminder":
            guard args.count >= 2 else {
                fail("usage: afterglow-reminders reminder <info|create|delete> ...")
            }
            let auth = authStatus()
            guard auth.authorized else {
                fail("apple reminders access not granted (status=\(auth.label)); open AfterGlow Companion to authorize")
            }
            let sub = args[1]
            let subArgs = Array(args.dropFirst(2))
            handleReminderSubcommand(store: store, sub: sub, subArgs: subArgs)

        default:
            fail("unknown command: \(cmd)")
        }
    }

    private static func handleReminderSubcommand(store: EKEventStore, sub: String, subArgs: [String]) -> Never {
        switch sub {
        case "info":
            let kind = flagValue(subArgs, "--type") ?? "reminders"
            if kind == "lists" {
                let lists = store.calendars(for: .reminder).map {
                    ListPayload(id: $0.calendarIdentifier, title: $0.title)
                }
                emit(Envelope(success: true, output: lists, error: nil))
            } else if kind == "reminders" {
                let listID = flagValue(subArgs, "--list-id")
                let statusFilter = flagValue(subArgs, "--status")
                var calendars: [EKCalendar]? = nil
                if let lid = listID, !lid.isEmpty {
                    guard let cal = resolveCalendar(store: store, listID: lid) else {
                        fail("reminder list not found: \(lid)")
                    }
                    calendars = [cal]
                }
                let predicate: NSPredicate
                if statusFilter == "false" {
                    predicate = store.predicateForIncompleteReminders(withDueDateStarting: nil, ending: nil, calendars: calendars)
                } else if statusFilter == "true" {
                    predicate = store.predicateForCompletedReminders(withCompletionDateStarting: nil, ending: nil, calendars: calendars)
                } else {
                    predicate = store.predicateForReminders(in: calendars)
                }
                let sem = DispatchSemaphore(value: 0)
                let box = LockedBox<[EKReminder]?>(nil)
                store.fetchReminders(matching: predicate) { items in
                    box.set(items)
                    sem.signal()
                }
                if sem.wait(timeout: .now() + 15) == .timedOut {
                    fail("timed out fetching reminders from EventKit")
                }
                guard let fetched = box.get() else {
                    fail("EventKit returned nil while fetching reminders")
                }
                let iso = ISO8601DateFormatter()
                let mapped = fetched.map { rem -> ReminderItemPayload in
                    var dueStr: String? = nil
                    if let comps = rem.dueDateComponents, let date = Calendar.current.date(from: comps) {
                        dueStr = iso.string(from: date)
                    }
                    return ReminderItemPayload(
                        id: rem.calendarItemIdentifier,
                        title: rem.title ?? "",
                        completed: rem.isCompleted,
                        list_id: rem.calendar?.calendarIdentifier ?? "",
                        due_date: dueStr
                    )
                }
                emit(Envelope(success: true, output: mapped, error: nil))
            } else {
                fail("unsupported --type: \(kind)")
            }

        case "create":
            guard let title = flagValue(subArgs, "--title")?.trimmingCharacters(in: .whitespacesAndNewlines), !title.isEmpty else {
                fail("--title is required")
            }
            let listID = flagValue(subArgs, "--list-id")
            guard let cal = resolveCalendar(store: store, listID: listID) else {
                fail("no available Apple Reminders list found")
            }
            let reminder = EKReminder(eventStore: store)
            reminder.calendar = cal
            reminder.title = title
            if let notes = flagValue(subArgs, "--notes") {
                reminder.notes = notes
            }
            if let prioStr = flagValue(subArgs, "--priority"), let prio = Int(prioStr) {
                reminder.priority = max(0, min(9, prio))
            }
            if let dueRaw = flagValue(subArgs, "--due-date") {
                guard let dueDate = parseISO8601Date(dueRaw) else {
                    fail("invalid --due-date format: \(dueRaw)")
                }
                let comps = Calendar.current.dateComponents([.year, .month, .day, .hour, .minute, .second], from: dueDate)
                reminder.dueDateComponents = comps
                if subArgs.contains("--enable-alarm") {
                    reminder.addAlarm(EKAlarm(absoluteDate: dueDate))
                }
            }
            do {
                try store.save(reminder, commit: true)
                emit(Envelope(success: true, output: CreatedPayload(id: reminder.calendarItemIdentifier, title: title), error: nil))
            } catch {
                fail("failed to save reminder: \(error.localizedDescription)")
            }

        case "delete":
            guard subArgs.contains("--confirm") else {
                fail("--confirm is required to delete a reminder")
            }
            guard let remID = flagValue(subArgs, "--reminder-id")?.trimmingCharacters(in: .whitespacesAndNewlines), !remID.isEmpty else {
                fail("--reminder-id is required")
            }
            guard let item = store.calendarItem(withIdentifier: remID) as? EKReminder else {
                emit(Envelope(success: true, output: DeletedPayload(deleted: true, id: remID), error: nil))
            }
            do {
                try store.remove(item, commit: true)
                emit(Envelope(success: true, output: DeletedPayload(deleted: true, id: remID), error: nil))
            } catch {
                fail("failed to delete reminder: \(error.localizedDescription)")
            }

        default:
            fail("unknown reminder subcommand: \(sub)")
        }
    }

    private static func authStatus() -> (authorized: Bool, label: String) {
        let status = EKEventStore.authorizationStatus(for: .reminder)
        if #available(macOS 14.0, *) {
            switch status {
            case .fullAccess: return (true, "full_access")
            case .writeOnly: return (false, "write_only")
            case .denied: return (false, "denied")
            case .restricted: return (false, "restricted")
            case .notDetermined: return (false, "not_determined")
            @unknown default: return (false, "unknown")
            }
        } else {
            switch status {
            case .authorized: return (true, "authorized")
            case .denied: return (false, "denied")
            case .restricted: return (false, "restricted")
            case .notDetermined: return (false, "not_determined")
            default: return (false, "unknown")
            }
        }
    }

    private static func requestAccess(store: EKEventStore) -> Bool {
        let sem = DispatchSemaphore(value: 0)
        let box = LockedBox<Bool>(false)
        if #available(macOS 14.0, *) {
            store.requestFullAccessToReminders { granted, _ in
                box.set(granted)
                sem.signal()
            }
        } else {
            store.requestAccess(to: .reminder) { granted, _ in
                box.set(granted)
                sem.signal()
            }
        }
        _ = sem.wait(timeout: .now() + 60)
        return box.get()
    }

    private static func parseISO8601Date(_ raw: String) -> Date? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        let f1 = ISO8601DateFormatter()
        f1.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let d = f1.date(from: trimmed) { return d }
        let f2 = ISO8601DateFormatter()
        f2.formatOptions = [.withInternetDateTime]
        if let d = f2.date(from: trimmed) { return d }
        let df = DateFormatter()
        df.locale = Locale(identifier: "en_US_POSIX")
        df.timeZone = TimeZone.current
        df.dateFormat = "yyyy-MM-dd"
        if let d = df.date(from: trimmed) {
            return Calendar.current.date(bySettingHour: 10, minute: 0, second: 0, of: d) ?? d
        }
        return nil
    }

    private static func flagValue(_ args: [String], _ flag: String) -> String? {
        guard let idx = args.firstIndex(of: flag), idx + 1 < args.count else { return nil }
        return args[idx + 1]
    }

    private static func resolveCalendar(store: EKEventStore, listID: String?) -> EKCalendar? {
        let calendars = store.calendars(for: .reminder)
        if let lid = listID?.trimmingCharacters(in: .whitespacesAndNewlines), !lid.isEmpty {
            return calendars.first { $0.calendarIdentifier == lid }
        }
        return store.defaultCalendarForNewReminders() ?? calendars.first
    }

    private static func emit<T: Encodable>(_ value: T, exitCode: Int32 = 0) -> Never {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys]
        if let data = try? encoder.encode(value), let str = String(data: data, encoding: .utf8) {
            print(str)
        } else {
            print("{\"success\":false,\"error\":\"json_encode_failed\"}")
        }
        exit(exitCode)
    }

    private static func fail(_ message: String, code: Int32 = 1) -> Never {
        emit(Envelope<String>(success: false, output: nil, error: message), exitCode: code)
    }
}
