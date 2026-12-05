import Foundation
import CryptoKit

// A finished slicer project (3MF from Snapmaker Space and the like): model,
// painting, plate and every setting are in the file. It is sliced as it is —
// only the filaments are replaced by what is loaded in the printer's heads,
// and a few settings may be changed afterwards.

enum Project3MF {
    /// 3MF projects are sliced by Snapmaker Orca, whatever the profile source:
    /// "ready", "missing" (not installed) or "old" (its command line slices
    /// from 2.4.1 on), with the version found.
    static var status: JSONObject {
        guard SnapmakerOrca.binary != nil else { return ["state": "missing", "version": "", "needs": "2.4.1"] }
        return ["state": SnapmakerOrca.cliWorks ? "ready" : "old", "version": SnapmakerOrca.version ?? "", "needs": "2.4.1"]
    }

    /// One entry of the archive (via /usr/bin/unzip, part of macOS).
    static func entry(_ name: String, of file: URL, limit: Int = 8_000_000) -> Data? {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/bin/unzip")
        p.arguments = ["-p", file.path, name]
        let out = Pipe()
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        guard (try? p.run()) != nil else { return nil }
        let data = out.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        guard p.terminationStatus == 0, !data.isEmpty, data.count <= limit else { return nil }
        return data
    }

    /// The start of an entry (the model file is tens of MB; its metadata is at the top).
    static func head(_ name: String, of file: URL, bytes: Int = 6000) -> String {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/bin/unzip")
        p.arguments = ["-p", file.path, name]
        let out = Pipe()
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        guard (try? p.run()) != nil else { return "" }
        let data = out.fileHandleForReading.readData(ofLength: bytes)
        p.terminate()
        return String(decoding: data, as: UTF8.self)
    }

    private static func strings(_ v: Any?) -> [String] {
        if let a = v as? [String] { return a }
        if let s = v as? String { return [s] }
        return []
    }

    /// Writes the loaded filaments into the project's own settings. (Handing
    /// them to Snapmaker Orca with --load-filaments put values on the wrong
    /// heads in projects that keep two values per filament — one per nozzle
    /// flow variant, as colour-mixing projects do: a PETG in head 4 was
    /// printed at the PLA temperature.) Every per-filament list of the project
    /// gets the preset's value at this filament's place; where the project
    /// has several values per filament, the preset's value for the same flow
    /// variant is taken, else its first.
    static func apply(_ presets: [Int: JSONObject], colours: [String], to project: inout JSONObject) {
        let n = (project["filament_colour"] as? [String])?.count ?? 0
        guard n > 0 else { return }
        let flows = project["filament_flow_support"] as? [String] ?? []
        for (i, preset) in presets where i < n {
            let own = preset["filament_flow_support"] as? [String] ?? []
            for (k, v) in preset where !k.hasPrefix("compatible_") && k != "filament_flow_support" && k != "filament_colour" {
                guard let list = v as? [String], !list.isEmpty, var mine = project[k] as? [String],
                      !mine.isEmpty, mine.count % n == 0 else { continue }
                let per = mine.count / n
                for j in 0..<per {
                    var pick = min(j, list.count - 1)
                    if per > 1 {
                        if flows.count == n * per, list.count == own.count, let at = own.firstIndex(of: flows[i * per + j]) { pick = at }
                        else if list.count < per { pick = 0 }
                    }
                    mine[i * per + j] = list[pick]
                }
                project[k] = mine
            }
            if var ids = project["filament_settings_id"] as? [String], i < ids.count, let name = preset["name"] as? String {
                ids[i] = name; project["filament_settings_id"] = ids
            }
            if var ids = project["filament_ids"] as? [String], i < ids.count, let id = preset["filament_id"] as? String, !id.isEmpty {
                ids[i] = id; project["filament_ids"] = ids
            }
        }
        if var cols = project["filament_colour"] as? [String] {
            for (i, c) in colours.enumerated() where i < cols.count && c.count == 7 { cols[i] = c }
            project["filament_colour"] = cols
        }
    }

    /// Replaces the settings inside the 3MF (zip is part of macOS).
    static func write(_ project: JSONObject, into file: URL, scratch: URL, extra: [String: Data] = [:]) throws {
        let dir = scratch.appendingPathComponent("Metadata")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        try JSONSerialization.data(withJSONObject: project, options: [.prettyPrinted])
            .write(to: dir.appendingPathComponent("project_settings.config"))
        for (path, data) in extra {
            let u = scratch.appendingPathComponent(path)
            try FileManager.default.createDirectory(at: u.deletingLastPathComponent(), withIntermediateDirectories: true)
            try data.write(to: u)
        }
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/bin/zip")
        p.arguments = ["-q", file.path, "Metadata/project_settings.config"] + extra.keys.sorted()
        p.currentDirectoryURL = scratch
        p.standardOutput = FileHandle.nullDevice; p.standardError = FileHandle.nullDevice
        try p.run(); p.waitUntilExit()
        guard p.terminationStatus == 0 else {
            throw SliceError.message(L("Die Projektdatei konnte nicht angepasst werden.", "The project file could not be adjusted."))
        }
    }

    /// Whether an object switches supports on by itself (model_settings
    /// `enable_support` = 1); nil when no object says anything about it.
    static func objectSupport(_ settings: String) -> Bool? {
        let values = settings.components(separatedBy: "key=\"enable_support\" value=\"").dropFirst().map { $0.prefix(1) }
        return values.isEmpty ? nil : values.contains("1")
    }

    /// Every object's own supports switch set to `on` — the app's "Supports"
    /// then means the whole project, not only its global default.
    static func supportPatched(_ settings: String, on: Bool) -> String {
        settings.replacingOccurrences(of: "key=\"enable_support\" value=\"[01]\"",
                                      with: "key=\"enable_support\" value=\"\(on ? 1 : 0)\"",
                                      options: .regularExpression)
    }

    /// What the app shows before slicing: who made the file, for which
    /// printer, its filaments, plates and the plate picture.
    static func inspect(_ file: URL) -> JSONObject {
        guard let raw = entry("Metadata/project_settings.config", of: file),
              let cfg = try? JSONSerialization.jsonObject(with: raw) as? JSONObject else {
            return ["usable": false, "reason": "no_project"]
        }
        let model = head("3D/3dmodel.model", of: file)
        func meta(_ key: String) -> String {
            guard let r = model.range(of: "name=\"\(key)\">") else { return "" }
            return String(model[r.upperBound...].prefix { $0 != "<" })
        }
        let creator = meta("Application")
        let colours = strings(cfg["filament_colour"])
        let types = strings(cfg["filament_type"])
        let ids = strings(cfg["filament_settings_id"])
        var filaments: [JSONObject] = []
        for i in colours.indices {
            filaments.append(["colour": colours[i], "type": types[safe: i] ?? types.first ?? "",
                              "profile": ids[safe: i] ?? ""])
        }
        let settings = String(decoding: entry("Metadata/model_settings.config", of: file) ?? Data(), as: UTF8.self)
        let plates = max(1, settings.components(separatedBy: "<plate>").count - 1)
        var plateName = ""
        if let r = settings.range(of: "key=\"plater_name\" value=\"") {
            plateName = String(settings[r.upperBound...].prefix { $0 != "\"" })
        }
        let printer = (cfg["printer_model"] as? String) ?? ""
        // U1 projects of Snapmaker Orca (and Snapmaker Space's, written as
        // Bambu Studio) slice as they are. Other printers' files, and
        // OrcaSlicer's, carry values its command line rejects: those are
        // converted — the U1's own printer and print settings take the place
        // of the file's (see `Conversion`).
        // Snapmaker Space exports its U1 projects as "BambuStudio-…": they are
        // U1 projects all the same and keep their settings (e.g. the colours
        // painted only 1 mm deep). Converting them lost those.
        let own = printer.contains("U1") && (creator.hasPrefix("Snapmaker_Orca") || creator.hasPrefix("BambuStudio"))
        let target = own ? nil : Conversion.target(for: cfg)
        var out: JSONObject = [
            "usable": own || target != nil, "creator": creator,
            "printer_model": own ? printer : (target != nil ? "Snapmaker U1" : printer),
            "printer_profile": own ? ((cfg["printer_settings_id"] as? String) ?? "") : (target?.machine ?? ""),
            "process": own ? ((cfg["print_settings_id"] as? String) ?? "") : (target?.process ?? ""),
            "converted": !own && target != nil, "source_printer": printer,
            "source_process": (cfg["print_settings_id"] as? String) ?? "",
            "title": meta("Title"), "plate_name": plateName, "plates": plates,
            "filaments": filaments,
            "nozzle": strings(cfg["nozzle_diameter"]).first ?? "",
            "layer_height": (cfg["layer_height"] as? String) ?? "",
            // Supports are often switched on per object (with painted
            // supports), while the project's own setting stays off — the
            // objects' setting wins when slicing, so that is what counts.
            "enable_support": ((cfg["enable_support"] as? String) == "1" || objectSupport(settings) == true) ? "1" : ((cfg["enable_support"] as? String) ?? ""),
            "support_type": (cfg["support_type"] as? String) ?? "",
            "sparse_infill_density": (cfg["sparse_infill_density"] as? String) ?? "",
            "wall_loops": (cfg["wall_loops"] as? String) ?? "",
            "brim_type": (cfg["brim_type"] as? String) ?? "",
            "bed_type": (cfg["curr_bed_type"] as? String) ?? "",
            "mixing": !strings(cfg["mixed_filament_definitions"]).joined().isEmpty,
            // The recipes of the mixed colours (Full Spectrum): the app shows what
            // they turn into with the colours loaded.
            "mixed_definitions": strings(cfg["mixed_filament_definitions"]).joined(separator: ";"),
        ]
        if !own && target == nil { out["reason"] = "foreign" }
        // Which filaments are really printed (a project may carry colours no
        // part uses) — overall and per plate.
        let usage = usage(of: file, settings: settings, config: cfg, count: colours.count)
        out["used_filaments"] = usage.all
        if let png = entry("Metadata/plate_1.png", of: file, limit: 2_000_000) {
            out["thumbnail"] = png.base64EncodedString()
        }
        // Every plate with its name and picture, for the app's plate choice.
        if plates > 1 {
            var list: [JSONObject] = []
            let blocks = settings.components(separatedBy: "<plate>").dropFirst()
            for (i, block) in blocks.prefix(12).enumerated() {
                func meta(_ key: String) -> String {
                    guard let r = block.range(of: "key=\"\(key)\" value=\"") else { return "" }
                    return String(block[r.upperBound...].prefix { $0 != "\"" })
                }
                let index = Int(meta("plater_id")) ?? (i + 1)
                var item: JSONObject = ["index": index, "name": meta("plater_name"),
                                        "objects": block.components(separatedBy: "<model_instance>").count - 1,
                                        "used": usage.perPlate[index] ?? usage.all]
                if let png = entry("Metadata/plate_\(index)_small.png", of: file, limit: 400_000) ?? entry("Metadata/plate_\(index).png", of: file, limit: 1_000_000) {
                    item["thumbnail"] = png.base64EncodedString()
                }
                list.append(item)
            }
            out["plate_list"] = list
        }
        return out
    }
}

extension SliceRunner {
    /// Slices an uploaded project: `spec.project` names the file,
    /// `spec.filaments` one profile per project filament ("" = keep the
    /// project's own), `spec.filament_colours` the colours loaded,
    /// `spec.overrides` the fine tuning.
    /// `forceConversion`: a U1 project written by Bambu Studio that Snapmaker
    /// Orca refused as it is — sliced again, converted like a foreign one.
    func runProject(_ job: SliceJob, id: String, forceConversion: Bool = false, log: @escaping (String) -> Void) {
        job.state = "running"; job.stage = "prepare"; job.progress = 0.05
        job.error = nil; job.errorCode = nil
        do {
            let spec = job.spec
            guard SnapmakerOrca.cliWorks, let binary = SnapmakerOrca.binary else {
                throw SliceError.message(L("3MF-Projekte brauchen Snapmaker Orca 2.4.1 oder neuer auf diesem Computer.",
                                           "3MF projects need Snapmaker Orca 2.4.1 or newer on this computer."))
            }
            let src = modelsDir.appendingPathComponent(id)
            guard id.hasSuffix(".3mf"), !id.contains("/"), FileManager.default.fileExists(atPath: src.path) else {
                throw SliceError.message(L("Projekt fehlt — bitte noch einmal senden.", "Project missing — please send it again."))
            }
            let input = job.dir.appendingPathComponent("input.3mf")
            try? FileManager.default.removeItem(at: input)
            try FileManager.default.copyItem(at: src, to: input)
            Housekeeping.touch(src)
            log("Job \(job.id): " + L("3MF-Projekt, slicen mit ", "3MF project, slicing with ") + "Snapmaker Orca \(SnapmakerOrca.version ?? "")")

            // The loaded filaments, one file per project filament. A slot
            // without a profile keeps what the project has.
            // The loaded filaments (one profile per project filament, "" keeps
            // the project's own) and their colours go into the project itself.
            var project = (Project3MF.entry("Metadata/project_settings.config", of: input)
                .flatMap { try? JSONSerialization.jsonObject(with: $0) as? JSONObject }) ?? [:]
            // A project of another printer or slicer: the U1's settings replace its own.
            let creator = Project3MF.head("3D/3dmodel.model", of: input)
            let byOrca = creator.contains("name=\"Application\">Snapmaker_Orca")
            let byBambu = creator.contains("name=\"Application\">BambuStudio")
            // Snapmaker Space's U1 projects say "BambuStudio": kept as they are too.
            let own = !forceConversion && (byOrca || byBambu) && ((project["printer_model"] as? String) ?? "").contains("U1")
            var converted = false
            var original: JSONObject = [:]
            var completedKeys: [String] = []
            if own {
                job.stage = "prepare"; job.progress = 0.1
                (project, completedKeys) = Project3MF.Conversion.completed(project, runner: self, in: job.dir)
                if !completedKeys.isEmpty {
                    log("Job \(job.id): " + L("Projekt aus älterem Snapmaker Orca — ergänzt: ", "project from an older Snapmaker Orca — added: ") + completedKeys.joined(separator: ", "))
                }
            } else {
                job.stage = "convert"; job.progress = 0.1
                log("Job \(job.id): " + L("Projekt für ", "project for ") + "\((project["printer_model"] as? String) ?? "?")" + L(" — wird auf den Snapmaker U1 umgestellt", " — switching it to the Snapmaker U1"))
                original = project
                project = try Project3MF.Conversion.settings(for: project, runner: self, in: job.dir)
                converted = true
            }
            var presets: [Int: JSONObject] = [:]
            // The filament profiles may come from either program (many keep
            // theirs in OrcaSlicer only) — the slicing is Snapmaker Orca's.
            if let app = OrcaApp.named(spec["filament_app"] as? String ?? "snapmaker_orca") ?? OrcaApp.named("snapmaker_orca") {
                let idx = ProfileIndex(app: app)
                for (i, name) in (spec["filaments"] as? [String] ?? []).enumerated() where !name.isEmpty {
                    guard let f = idx.resolve(kind: "filament", name: name), f.missingParent == nil else {
                        throw SliceError.message(L("Filamentprofil nicht gefunden: ", "Filament profile not found: ") + name)
                    }
                    presets[i] = f.dict
                    try? JSONSerialization.data(withJSONObject: f.dict).write(to: job.dir.appendingPathComponent("filament_\(i).json"))
                }
            }
            let colours = (spec["filament_colours"] as? [String] ?? []).map { $0.hasPrefix("#") ? $0 : "#" + $0 }
            // "Supports" changed in the app: the project's setting and every
            // object's own one (objects override the project when slicing).
            let supportOverride: Bool? = {
                guard let v = (spec["overrides"] as? JSONObject)?["enable_support"] else { return nil }
                if let b = v as? Bool { return b }
                if let n = v as? Int { return n != 0 }
                if let s = v as? String { return s == "1" || s == "true" }
                return nil
            }()
            if converted || !completedKeys.isEmpty || !presets.isEmpty || !colours.isEmpty || supportOverride != nil {
                Project3MF.apply(presets, colours: colours, to: &project)
                var extra: [String: Data] = [:]
                if let on = supportOverride {
                    project["enable_support"] = on ? "1" : "0"
                    if let settings = Project3MF.entry("Metadata/model_settings.config", of: input) {
                        let text = String(decoding: settings, as: UTF8.self)
                        let patched = Project3MF.supportPatched(text, on: on)
                        if patched != text { extra["Metadata/model_settings.config"] = Data(patched.utf8) }
                    }
                }
                // A converted project's parts move onto the U1's plates.
                if converted, let model = Project3MF.entry("3D/3dmodel.model", of: input, limit: 200_000_000),
                   let settings = Project3MF.entry("Metadata/model_settings.config", of: input) {
                    let moved = Project3MF.relocated(String(decoding: model, as: UTF8.self), settings: String(decoding: settings, as: UTF8.self),
                                                     from: Project3MF.list(original["printable_area"]), to: Project3MF.list(project["printable_area"]))
                    if let moved { extra["3D/3dmodel.model"] = Data(moved.utf8) }
                }
                try Project3MF.write(project, into: input, scratch: job.dir.appendingPathComponent("patch"), extra: extra)
            }
            var args = [input.path, "--allow-newer-file"]
            if !colours.isEmpty, colours.allSatisfy({ $0.count == 7 }) {
                args.append("--filament-colour=" + colours.joined(separator: ";"))
            }
            let plate = max(1, spec["plate"] as? Int ?? 1)
            args += ["--slice", "\(plate)", "--outputdir", job.dir.path]
            let given = (spec["overrides"] as? JSONObject) ?? [:]
            for (key, fn) in Self.overrides {
                if let v = given[key], let a = fn(v) { args.append(a) }
            }
            try? (binary + " " + args.joined(separator: " ")).write(to: job.dir.appendingPathComponent("cmd.txt"), atomically: true, encoding: .utf8)

            job.stage = "slice"; job.progress = 0.2
            let logURL = job.dir.appendingPathComponent("orca.log")
            FileManager.default.createFile(atPath: logURL.path, contents: nil)
            let p = Process()
            p.executableURL = URL(fileURLWithPath: binary)
            p.arguments = args
            p.currentDirectoryURL = job.dir
            if let fh = try? FileHandle(forWritingTo: logURL) { p.standardOutput = fh; p.standardError = fh }
            try job.start(p)
            let stages: [(String, Double)] = [("Slicing", 0.3), ("Generating perimeters", 0.45), ("Infilling", 0.6),
                                              ("Generating support", 0.7), ("Generating G-code", 0.85), ("export_gcode finished", 0.95)]
            while p.isRunning {
                Thread.sleep(forTimeInterval: 0.4)
                if let txt = try? String(contentsOf: logURL, encoding: .utf8) {
                    let tail = String(txt.suffix(20000))
                    for (marker, v) in stages where tail.contains(marker) { job.progress = max(job.progress, v) }
                }
            }
            let gcode = (try? FileManager.default.contentsOfDirectory(at: job.dir, includingPropertiesForKeys: nil))?
                .first { $0.pathExtension == "gcode" }
            guard p.terminationStatus == 0, let gcode else {
                let code = Int(p.terminationStatus)
                let logText = (try? String(contentsOf: logURL, encoding: .utf8)) ?? ""
                job.errorCode = code
                // A Bambu Studio U1 project Snapmaker Orca would not take as it
                // is: once more, converted.
                if own, byBambu, !job.cancelled, logText.contains("Param values in 3mf/config error") {
                    log("Job \(job.id): " + L("Projekt so nicht lesbar — wird auf den U1 umgestellt und neu gesliced", "project not readable as it is — converting it to the U1 and slicing again"))
                    return runProject(job, id: id, forceConversion: true, log: log)
                }
                var msg = "Orca Exit \(code)"
                if logText.contains("Param values in 3mf/config error") {
                    msg += " – " + L("Die Einstellungen in dieser Datei passen nicht zu Snapmaker Orca (anderer Slicer oder anderer Drucker).",
                                     "The settings in this file do not fit Snapmaker Orca (another slicer or another printer).")
                } else if let reason = Self.validateReason(logText) { msg += " – " + reason }
                else if let known = Self.exitText(code) { msg += " – " + known }
                else {
                    let errs = logText.split(separator: "\n").filter { $0.lowercased().contains("error") && !$0.contains("calc_exclude_triangles") }.suffix(3)
                    if !errs.isEmpty { msg += ": " + errs.map { String($0.suffix(160)) }.joined(separator: " | ") }
                }
                throw SliceError.message(msg)
            }
            // The project's colours put on other heads than their own (the
            // app's "assign by colour" or a head chosen by hand).
            if let map = Project3MF.ToolMap(spec: spec) {
                do {
                    try map.apply(to: gcode)
                } catch let e as Project3MF.ToolMap.Unmapped {
                    let names = e.slots.map { String($0 + 1) }.joined(separator: ", ")
                    throw SliceError.message(L("Diese Platte druckt auch Filament \(names) — dafür ist kein Kopf gewählt. Ordne ihm in der App einen Kopf zu.",
                                               "This plate also prints filament \(names) — no head is chosen for it. Give it a head in the app."))
                }
                log("Job \(job.id): " + L("Köpfe zugeordnet: ", "heads assigned: ") + map.pairs)
            }
            var summary = Self.summary(of: gcode)
            summary["gcode"] = gcode.lastPathComponent
            summary["slicer"] = "Snapmaker Orca \(SnapmakerOrca.version ?? "")"
            summary["source"] = "snapmaker_orca"
            summary["project"] = true
            summary["converted"] = converted
            summary["size"] = (try? FileManager.default.attributesOfItem(atPath: gcode.path)[.size] as? Int) ?? 0
            job.result = summary
            job.state = "done"; job.progress = 1; job.stage = "done"
            log("Job \(job.id) " + L("fertig", "done") + ": \(summary["filament_g"] ?? 0) g, \(summary["time_s"] ?? 0) s")
        } catch {
            job.state = "failed"; job.error = job.cancelled ? "cancelled" : error.localizedDescription; job.stage = "failed"
            if !job.cancelled { log("Job \(job.id) " + L("fehlgeschlagen", "failed") + ": \(error.localizedDescription)") }
        }
    }
}

extension Project3MF {
    /// A project made for another printer (Bambu Studio's X1C file, an
    /// OrcaSlicer project…): model, painting, the colour of every part and
    /// the plate stay — the printer and print settings become the U1's.
    ///
    /// Snapmaker Orca's command line refuses such a file as it is ("Param
    /// values in 3mf/config error") and crashes when the U1's settings are
    /// loaded on top. What works: a complete settings file written by Snapmaker
    /// Orca itself for the U1 (a small cube sliced with as many filaments as
    /// the project has, exported as a project) put in place of the file's own.
    enum Conversion {
        struct Target { let machine: String; let process: String; let filaments: [String] }

        /// What the author chose and the U1 can keep.
        static let kept = ["layer_height", "initial_layer_print_height", "wall_loops", "top_shell_layers", "bottom_shell_layers",
                           "sparse_infill_density", "enable_support", "support_type", "support_threshold_angle",
                           "support_on_build_plate_only", "brim_type", "brim_width"]

        private static func list(_ v: Any?) -> [String] {
            if let a = v as? [String] { return a }
            if let s = v as? String { return [s] }
            return []
        }

        /// The U1's printer, print and filament profiles that take the place
        /// of the project's — nil when Snapmaker Orca's U1 profiles are missing
        /// or the project needs more filaments than the U1 has heads.
        static func target(for project: JSONObject) -> Target? {
            guard SnapmakerOrca.cliWorks, let app = OrcaApp.named("snapmaker_orca") else { return nil }
            let idx = ProfileIndex(app: app)
            let n = list(project["filament_colour"]).count
            guard (1...4).contains(n) else { return nil }
            let nozzle = list(project["nozzle_diameter"]).first.flatMap { Double($0) } ?? 0.4
            let machines = [String(format: "Snapmaker U1 (%.1f nozzle)", nozzle), "Snapmaker U1 (0.4 nozzle)"]
            guard let machine = machines.first(where: { idx.resolve(kind: "machine", name: $0)?.missingParent == nil && idx.resolve(kind: "machine", name: $0) != nil }) else { return nil }
            let layer = (project["layer_height"] as? String).flatMap { Double($0) } ?? 0.2
            let tag = machine.replacingOccurrences(of: "Snapmaker U1 ", with: "")       // "(0.4 nozzle)"
            var processes: [String] = []
            for h in [layer, 0.2] {
                let t = String(format: "%.2f", h)
                processes += ["\(t)mm Standard @Snapmaker U1 \(tag)", "\(t) Standard @Snapmaker U1 \(tag)"]
            }
            guard let process = processes.first(where: { idx.resolve(kind: "process", name: $0) != nil }) else { return nil }
            // A generic filament of the same material where the U1 has one.
            let types = list(project["filament_type"])
            let filaments: [String] = (0..<n).map { i in
                let type = (types[safe: i] ?? types.first ?? "PLA").uppercased()
                let name = "Generic \(type)"
                if let f = idx.resolve(kind: "filament", name: name), f.missingParent == nil,
                   (idx.effectiveCompatible(kind: "filament", name: name) ?? [machine]).contains(machine) { return name }
                return "Generic PLA"
            }
            guard idx.resolve(kind: "filament", name: "Generic PLA") != nil else { return nil }
            return Target(machine: machine, process: process, filaments: filaments)
        }

        /// The settings the converted project is sliced with.
        static func settings(for project: JSONObject, runner: SliceRunner, in dir: URL) throws -> JSONObject {
            let failed = SliceError.message(L("Dieses Projekt ist für einen anderen Drucker eingerichtet und ließ sich nicht auf den Snapmaker U1 umstellen.",
                                              "This project is set up for another printer and could not be switched to the Snapmaker U1."))
            guard var out = template(for: project, runner: runner, in: dir) else { throw failed }
            for k in kept {
                if let theirs = project[k] as? String, out[k] is String, !theirs.isEmpty { out[k] = theirs }
            }
            return out
        }

        /// A complete U1 settings file as this Snapmaker Orca writes it, for as
        /// many filaments (and of the same materials) as the project has. Kept
        /// on disk per printer, process, filaments and Snapmaker Orca version.
        static func template(for project: JSONObject, runner: SliceRunner, in dir: URL) -> JSONObject? {
            guard let t = target(for: project) else { return nil }
            let key = ([t.machine, t.process, SnapmakerOrca.version ?? ""] + t.filaments).joined(separator: "|")
            let hash = SHA256.hash(data: Data(key.utf8)).map { String(format: "%02x", $0) }.joined().prefix(20)
            let cached = runner.modelsDir.appendingPathComponent("template-\(hash).json")
            if let d = try? Data(contentsOf: cached), let o = try? JSONSerialization.jsonObject(with: d) as? JSONObject { return o }
            let cube = "paxx-conversion-cube.stl"
            let cubeURL = runner.modelsDir.appendingPathComponent(cube)
            if !FileManager.default.fileExists(atPath: cubeURL.path) { try? cubeSTL().write(to: cubeURL) }
            let spec: JSONObject = [
                "app": "snapmaker_orca", "machine": t.machine, "process": t.process, "filaments": t.filaments,
                "filament_colours": list(project["filament_colour"]), "multi": true,
                "objects": [["model": cube, "name": "cube", "extruder": 1,
                             "transform": [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 135, 135, 0, 1] as [Double]] as JSONObject],
            ]
            let helper = SliceJob(spec: spec, jobsDir: dir.appendingPathComponent("convert"))
            helper.exportProject = "template.3mf"
            runner.run(helper, log: { _ in })
            defer { try? FileManager.default.removeItem(at: helper.dir) }
            guard helper.state == "done",
                  let raw = entry("Metadata/project_settings.config", of: helper.dir.appendingPathComponent("template.3mf")),
                  let out = try? JSONSerialization.jsonObject(with: raw) as? JSONObject else { return nil }
            try? raw.write(to: cached)
            return out
        }

        /// A project saved by an older Snapmaker Orca lacks settings this one
        /// added since. Its command line then fills them with values that break
        /// the slice — Snapmaker Orca 2.4.0 projects lost every tool change
        /// ("no wipe tower block for adhesiveness category"): the whole model
        /// came out in one colour. The missing settings are taken from a
        /// current U1 settings file; everything the project has stays.
        static func completed(_ project: JSONObject, runner: SliceRunner, in dir: URL) -> (JSONObject, [String]) {
            guard let template = template(for: project, runner: runner, in: dir) else { return (project, []) }
            var out = project
            var added: [String] = []
            for (k, v) in template where out[k] == nil {
                out[k] = v; added.append(k)
            }
            return (out, added.sorted())
        }

        /// A 10 mm cube as binary STL.
        static func cubeSTL() -> Data {
            let v: [(Float, Float, Float)] = [(0, 0, 0), (10, 0, 0), (10, 10, 0), (0, 10, 0), (0, 0, 10), (10, 0, 10), (10, 10, 10), (0, 10, 10)]
            let t = [(0, 2, 1), (0, 3, 2), (4, 5, 6), (4, 6, 7), (0, 1, 5), (0, 5, 4), (1, 2, 6), (1, 6, 5), (2, 3, 7), (2, 7, 6), (3, 0, 4), (3, 4, 7)]
            var d = Data(count: 80)
            var count = UInt32(t.count).littleEndian
            d.append(Data(bytes: &count, count: 4))
            func put(_ f: Float) { var x = f.bitPattern.littleEndian; d.append(Data(bytes: &x, count: 4)) }
            for (a, b, c) in t {
                put(0); put(0); put(0)
                for i in [a, b, c] { put(v[i].0); put(v[i].1); put(v[i].2) }
                d.append(contentsOf: [0, 0])
            }
            return d
        }
    }
}

extension Project3MF {
    /// Which head prints which of the project's filaments. The project is
    /// sliced with its own numbering — filament i as tool i, each with the
    /// profile and colour of the head it goes to — and the G-code then speaks
    /// of the heads: tool changes, temperatures and the U1's own commands
    /// (EXTRUDER=, INDEX=), and the per-filament lists at the end (types,
    /// colours, grams …) put in head order, so the printer checks each head
    /// against what is loaded there.
    struct ToolMap {
        /// slot → head. Up to four filaments: a full permutation of 0…3.
        /// More (a project spread over plates, e.g. eight colours on four
        /// heads): one head per filament printed on this plate, -1 for the
        /// others; two filaments may share a head (printed with its spool).
        let to: [Int]
        let slots: Int
        /// More filaments than heads: the G-code names filaments T0…T31,
        /// its per-filament lists have one entry per filament.
        let wide: Bool
        let headTypes: [String]
        let headColours: [String]

        init?(spec: JSONObject) {
            guard let raw = (spec["tool_map"] as? [Any])?.compactMap({ ($0 as? Int) ?? ($0 as? Double).map(Int.init) }),
                  !raw.isEmpty, raw.count <= 32 else { return nil }
            headTypes = (spec["head_types"] as? [String]) ?? []
            headColours = ((spec["head_colours"] as? [String]) ?? []).map { $0.hasPrefix("#") ? $0 : "#" + $0 }
            if raw.count > 4 {
                guard raw.allSatisfy({ (-1..<4).contains($0) }), raw.contains(where: { $0 >= 0 }) else { return nil }
                to = raw; slots = raw.count; wide = true
                return
            }
            guard Set(raw).count == raw.count, raw.allSatisfy({ (0..<4).contains($0) }) else { return nil }
            var full = raw
            for h in 0..<4 where !full.contains(h) { full.append(h) }
            guard full != [0, 1, 2, 3] else { return nil }
            to = full
            slots = raw.count
            wide = false
        }

        var pairs: String { (0..<slots).filter { to[$0] >= 0 }.map { "\($0 + 1)→\(to[$0] + 1)" }.joined(separator: ", ") }

        private static let command = try! NSRegularExpression(pattern: "(?<![A-Za-z_0-9])(T|EXTRUDER=|INDEX=)([0-9]{1,2})(?![0-9])")
        /// Per-filament lists at the end of the file ("; key = a;b;c" / "; key: a,b,c").
        private static let listLine = try! NSRegularExpression(pattern: "^; (filament[ _][^=:]*|nozzle_temperature[a-z_]*|extruder_colour)( = |: )(.*)$")

        /// A filament printed in the G-code that no head was given for —
        /// the plate uses more colours than the app knew of.
        struct Unmapped: Error { let slots: [Int] }

        func apply(to url: URL) throws {
            let text = try String(contentsOf: url, encoding: .utf8)
            var out = String(); out.reserveCapacity(text.utf8.count + 4096)
            var missing = Set<Int>()
            for line in text.split(separator: "\n", omittingEmptySubsequences: false) {
                let s = String(line)
                if s.hasPrefix(";") {
                    out += list(s) ?? s
                } else if s.contains("T") || s.contains("EXTRUDER=") || s.contains("INDEX=") {
                    out += remap(s, missing: &missing)
                } else {
                    out += s
                }
                out += "\n"
            }
            if !missing.isEmpty { throw Unmapped(slots: missing.sorted()) }
            if out.hasSuffix("\n") && !text.hasSuffix("\n") { out.removeLast() }
            try out.write(to: url, atomically: true, encoding: .utf8)
        }

        func remap(_ s: String) -> String {
            var missing = Set<Int>()
            return remap(s, missing: &missing)
        }

        func remap(_ s: String, missing: inout Set<Int>) -> String {
            // Snapmaker Orca switches every head's heater off by the head's
            // own number ("M104 S0 T2 A0", all four) — not a filament.
            if wide, s.hasPrefix("M104 S0 T"), s.hasSuffix(" A0") { return s }
            let ns = s as NSString
            var result = ""
            var last = 0
            for m in Self.command.matches(in: s, range: NSRange(location: 0, length: ns.length)) {
                let kind = ns.substring(with: m.range(at: 1))
                guard let n = Int(ns.substring(with: m.range(at: 2))) else { continue }
                let head: Int
                if wide {
                    // EXTRUDER= names the U1's four heads themselves (start
                    // sequence: preheat, feed, calibrate every head) — kept.
                    if kind == "EXTRUDER=" { continue }
                    guard n < slots else { continue }
                    guard to[n] >= 0 else { missing.insert(n); continue }
                    head = to[n]
                } else {
                    guard n < 4 else { continue }
                    head = to[n]
                }
                result += ns.substring(with: NSRange(location: last, length: m.range(at: 2).location - last))
                result += String(head)
                last = m.range(at: 2).location + m.range(at: 2).length
            }
            result += ns.substring(from: last)
            return result
        }

        private func list(_ s: String) -> String? {
            let ns = s as NSString
            guard let m = Self.listLine.firstMatch(in: s, range: NSRange(location: 0, length: ns.length)) else { return nil }
            let key = ns.substring(with: m.range(at: 1)), sep = ns.substring(with: m.range(at: 2)), value = ns.substring(with: m.range(at: 3))
            let delimiter: String = value.contains(";") ? ";" : (value.contains(", ") ? ", " : ",")
            let items = value.components(separatedBy: delimiter)
            guard items.count == slots, slots > 1 || to[0] != 0 else { return nil }
            let width = wide ? 4 : max(items.count, (to.prefix(slots).max() ?? 0) + 1)
            var heads = [String?](repeating: nil, count: width)
            let amount = key.hasPrefix("filament used") || key.hasPrefix("filament cost") || key.hasPrefix("filament_used")
            for (slot, item) in items.enumerated() {
                let h = to[slot]
                guard h >= 0, h < width else { continue }
                if let have = heads[h] {
                    // Two filaments on one head: amounts add up, the rest is the first's.
                    if amount, let a = Double(have.trimmingCharacters(in: .whitespaces)), let b = Double(item.trimmingCharacters(in: .whitespaces)) {
                        heads[h] = String(format: "%.2f", a + b)
                    }
                } else {
                    heads[h] = item
                }
            }
            let filled: [String] = heads.enumerated().map { h, v in
                if let v { return v }
                // A head no filament of the project goes to: what is loaded there.
                if key == "filament_type" { return headTypes[safe: h].flatMap { $0.isEmpty ? nil : $0 } ?? items[0] }
                if key == "filament_colour" { return headColours[safe: h].flatMap { $0.count == 7 ? $0 : nil } ?? items[0] }
                if amount { return "0.00" }
                return items[0]
            }
            return "; " + key + sep + filled.joined(separator: delimiter)
        }
    }
}

extension Project3MF {
    static func list(_ v: Any?) -> [String] {
        if let a = v as? [String] { return a }
        if let s = v as? String { return [s] }
        return []
    }

    private static func groups(_ text: String, _ pattern: String) -> [[String]] {
        guard let re = try? NSRegularExpression(pattern: pattern, options: [.dotMatchesLineSeparators]) else { return [] }
        let ns = text as NSString
        return re.matches(in: text, range: NSRange(location: 0, length: ns.length)).map { m in
            (1..<m.numberOfRanges).map { m.range(at: $0).location == NSNotFound ? "" : ns.substring(with: m.range(at: $0)) }
        }
    }

    /// The painted states in an object's triangles ("4" = filament 1, "8" =
    /// 2, "0C" = 3, "1C" = 4 …; split triangles carry their children's).
    /// For each painted state, how many triangles carry it.
    static func paintStateCounts(_ codes: [String]) -> [Int: Int] {
        var count: [Int: Int] = [:]
        var memo: [String: Set<Int>] = [:]
        for code in codes {
            let states = memo[code] ?? { let s = paintStates([code]); memo[code] = s; return s }()
            for s in states { count[s, default: 0] += 1 }
        }
        return count
    }

    static func paintStates(_ codes: Set<String>) -> Set<Int> {
        var out = Set<Int>()
        for code in codes {
            let nibbles = code.reversed().compactMap { Int(String($0), radix: 16) }
            var i = 0
            while i < nibbles.count {
                let n = nibbles[i]; i += 1
                if n & 3 != 0 { continue }            // split: its children follow
                var state = n >> 2
                if state == 3, i < nibbles.count { state = nibbles[i] + 3; i += 1 }
                out.insert(state)
            }
        }
        return out
    }

    /// Filaments printed overall and per plate (0-based): the parts' own
    /// filaments, painted ones, and filaments set for walls, infill or
    /// supports. A project that mixes colours uses them all.
    static func usage(of file: URL, settings: String, config cfg: JSONObject, count n: Int) -> (all: [Int], perPlate: [Int: [Int]]) {
        let everything = Array(0..<n)
        guard n > 1 else { return (everything, [:]) }
        if !list(cfg["mixed_filament_definitions"]).joined().isEmpty { return (everything, [:]) }
        // Only supports take a filament of their own project-wide. Walls and
        // infill follow the object's (or the painted) filament — Orca sets
        // wall/infill_filament per region from it, the project's "1" is unused.
        var features = Set<Int>()
        for k in ["support_filament", "support_interface_filament"] {
            if let v = Int(list(cfg[k]).first ?? ""), v > 0 { features.insert(v) }
        }
        let main = String(decoding: entry("3D/3dmodel.model", of: file, limit: 200_000_000) ?? Data(), as: UTF8.self)
        // object id → the files its meshes live in.
        var files: [String: [String]] = [:]
        for g in groups(main, "<object id=\"(\\d+)\"[^>]*>(.*?)</object>") {
            let paths = groups(g[1], "p:path=\"/?([^\"]+)\"").map { $0[0] }
            files[g[0]] = paths.isEmpty ? ["3D/3dmodel.model"] : paths
        }
        // Per mesh file: the painted states, and whether a real part of it is
        // left unpainted (then the object's own filament is printed too).
        var statesOf: [String: (states: Set<Int>, bare: Bool)] = [:]
        func states(_ path: String) -> (states: Set<Int>, bare: Bool) {
            if let s = statesOf[path] { return s }
            let text = path == "3D/3dmodel.model" ? main : String(decoding: entry(path, of: file, limit: 400_000_000) ?? Data(), as: UTF8.self)
            let codes = groups(text, "paint_color=\"([0-9A-Fa-f]+)\"").map { $0[0] }
            let triangles = text.components(separatedBy: "<triangle ").count - 1
            // A colour on a few stray triangles (a slip of the brush, a few
            // left unpainted) prints nothing: it counts from 0.05 % of the
            // mesh, at least 3 triangles.
            let enough = max(3, Int((Double(triangles) * 0.0005).rounded(.up)))
            let bare = codes.isEmpty || triangles - codes.count >= enough
            let s = (Set(paintStateCounts(codes).filter { $0.value >= enough }.keys), bare)
            statesOf[path] = s
            return s
        }
        // model_settings: each object's filament, its parts', and the files.
        var used: [String: Set<Int>] = [:]
        for g in groups(settings, "<object id=\"(\\d+)\">(.*?)</object>") {
            let ext = groups(g[1], "key=\"extruder\" value=\"(\\d+)\"").compactMap { Int($0[0]) }
            // "0" means "the default": filament 1 for the object, the
            // object's own for a part.
            let own = max(1, ext.first ?? 1)
            // Parts' own filaments; the object's only where a part of it is
            // not painted over.
            var set = Set(ext.dropFirst().map { $0 == 0 ? own : $0 })
            let meshes = files[g[0]] ?? []
            if meshes.isEmpty { set.insert(own) }
            for path in meshes {
                let m = states(path)
                if m.bare { set.insert(own) }
                for st in m.states { set.insert(st == 0 ? own : st) }
            }
            used[g[0]] = set.union(features)
        }
        var perPlate: [Int: [Int]] = [:]
        var all = Set<Int>()
        for (i, block) in settings.components(separatedBy: "<plate>").dropFirst().enumerated() {
            let index = Int(groups(block, "key=\"plater_id\" value=\"(\\d+)\"").first?.first ?? "") ?? (i + 1)
            var set = Set<Int>()
            for o in groups(block, "key=\"object_id\" value=\"(\\d+)\"").map({ $0[0] }) { set.formUnion(used[o] ?? []) }
            let list = set.map { $0 - 1 }.filter { (0..<n).contains($0) }.sorted()
            perPlate[index] = list.isEmpty ? everything : list
            all.formUnion(set)
        }
        let overall = all.map { $0 - 1 }.filter { (0..<n).contains($0) }.sorted()
        return (overall.isEmpty ? everything : overall, perPlate)
    }

    /// The parts of a converted project moved onto the U1's plates: each
    /// stays where it was relative to its plate's centre (Bambu Studio and
    /// Orca lay plates out in a grid, a fifth of the bed apart — with the
    /// U1's bed the second plate starts somewhere else).
    static func relocated(_ model: String, settings: String, from old: [String], to new: [String]) -> String? {
        func area(_ a: [String]) -> (Double, Double, Double, Double)? {
            let pts = a.compactMap { p -> (Double, Double)? in
                let xy = p.split(separator: "x"); guard xy.count == 2, let x = Double(xy[0]), let y = Double(xy[1]) else { return nil }
                return (x, y)
            }
            guard pts.count >= 3 else { return nil }
            return (pts.map(\.0).min()!, pts.map(\.1).min()!, pts.map(\.0).max()!, pts.map(\.1).max()!)
        }
        guard let o = area(old), let n = area(new), (o.0, o.1, o.2, o.3) != (n.0, n.1, n.2, n.3) else { return nil }
        var plateOf: [String: Int] = [:]
        let blocks = Array(settings.components(separatedBy: "<plate>").dropFirst())
        for (i, b) in blocks.enumerated() {
            let index = (Int(groups(b, "key=\"plater_id\" value=\"(\\d+)\"").first?.first ?? "") ?? (i + 1)) - 1
            for obj in groups(b, "key=\"object_id\" value=\"(\\d+)\"").map({ $0[0] }) { plateOf[obj] = index }
        }
        let count = max(1, blocks.count)
        let root = Double(count).squareRoot()
        let cols = root > root.rounded() ? Int(root.rounded()) + 1 : Int(root.rounded())
        func origin(_ plate: Int, _ a: (Double, Double, Double, Double)) -> (Double, Double) {
            let w = a.2 - a.0, d = a.3 - a.1
            return (Double(plate % max(1, cols)) * w * 1.2, -Double(plate / max(1, cols)) * d * 1.2)
        }
        let oc = ((o.0 + o.2) / 2, (o.1 + o.3) / 2), nc = ((n.0 + n.2) / 2, (n.1 + n.3) / 2)
        guard let re = try? NSRegularExpression(pattern: "<item objectid=\"(\\d+)\"[^>]*?transform=\"([^\"]*)\"") else { return nil }
        let ns = model as NSString
        var out = ""; var last = 0; var changed = false
        for m in re.matches(in: model, range: NSRange(location: 0, length: ns.length)) {
            let obj = ns.substring(with: m.range(at: 1))
            var t = ns.substring(with: m.range(at: 2)).split(separator: " ").map(String.init)
            guard t.count == 12, let x = Double(t[9]), let y = Double(t[10]) else { continue }
            let plate = plateOf[obj] ?? 0
            let (ox, oy) = origin(plate, o), (nx, ny) = origin(plate, n)
            t[9] = String(format: "%.6f", nx + (x - ox) - oc.0 + nc.0)
            t[10] = String(format: "%.6f", ny + (y - oy) - oc.1 + nc.1)
            out += ns.substring(with: NSRange(location: last, length: m.range(at: 2).location - last)) + t.joined(separator: " ")
            last = m.range(at: 2).location + m.range(at: 2).length
            changed = true
        }
        guard changed else { return nil }
        return out + ns.substring(from: last)
    }
}
