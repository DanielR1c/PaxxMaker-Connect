import Foundation

/// Keeps Connect's folders small on its own: uploaded models and slice jobs
/// would otherwise pile up (a 3MF project is easily 20 MB, and every slice of
/// it keeps a copy).
///   • models: gone after 3 days without use (an upload or a slice touches them);
///     Connect's own settings templates stay
///   • jobs: gone after 24 hours (the G-code is on the printer by then)
///   • both together stay under 2 GB: the longest unused go first
/// Nothing younger than 30 minutes (models) or 2 hours (jobs) is touched, so
/// a slice running or a result not yet fetched is never pulled away; the app
/// uploads a model again whenever it slices.
enum Housekeeping {
    static let modelDays: Double = 3
    static let jobHours: Double = 24
    static let maxBytes: Int64 = 2 * 1024 * 1024 * 1024
    static let keepModelSeconds: Double = 30 * 60
    static let keepJobSeconds: Double = 2 * 3600

    private static let lock = NSLock()

    /// A model was used: it counts as fresh from now.
    static func touch(_ url: URL) {
        try? FileManager.default.setAttributes([.modificationDate: Date()], ofItemAtPath: url.path)
    }

    static func run(models: URL, jobs: URL) {
        lock.lock(); defer { lock.unlock() }
        let fm = FileManager.default
        let now = Date()
        struct Item { let url: URL; let used: Date; let bytes: Int64; let keep: Bool }
        var items: [Item] = []

        func size(_ u: URL) -> Int64 {
            var isDir: ObjCBool = false
            guard fm.fileExists(atPath: u.path, isDirectory: &isDir) else { return 0 }
            if !isDir.boolValue { return Int64((try? u.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0) }
            var total: Int64 = 0
            if let e = fm.enumerator(at: u, includingPropertiesForKeys: [.fileSizeKey]) {
                for case let f as URL in e { total += Int64((try? f.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0) }
            }
            return total
        }

        for f in (try? fm.contentsOfDirectory(at: models, includingPropertiesForKeys: [.contentModificationDateKey])) ?? [] {
            // Connect's own small helpers (settings templates, the conversion
            // cube) stay: made again they would cost a slice each.
            let name = f.lastPathComponent
            if name.hasPrefix("template-") || name.hasPrefix("paxx-") { continue }
            let used = (try? f.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? now
            let age = now.timeIntervalSince(used)
            if age > modelDays * 86400 { try? fm.removeItem(at: f); continue }
            items.append(Item(url: f, used: used, bytes: size(f), keep: age < keepModelSeconds))
        }
        for d in (try? fm.contentsOfDirectory(at: jobs, includingPropertiesForKeys: [.creationDateKey])) ?? [] {
            let made = (try? d.resourceValues(forKeys: [.creationDateKey]).creationDate) ?? now
            let age = now.timeIntervalSince(made)
            if age > jobHours * 3600 { try? fm.removeItem(at: d); continue }
            items.append(Item(url: d, used: made, bytes: size(d), keep: age < keepJobSeconds))
        }

        var total = items.reduce(0) { $0 + $1.bytes }
        guard total > maxBytes else { return }
        for it in items.sorted(by: { $0.used < $1.used }) where !it.keep {
            try? fm.removeItem(at: it.url)
            total -= it.bytes
            if total <= maxBytes { break }
        }
    }
}
