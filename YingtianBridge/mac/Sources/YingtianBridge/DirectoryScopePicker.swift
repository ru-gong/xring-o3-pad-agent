import Darwin
import SwiftUI

/// Local folder choices only. The bridge revalidates and pins the applied scope.
struct DirectoryScope {
    let root: String

    struct Level {
        var names = [String]()
        var truncated = false
    }

    // Mirror internal/core/files.go checkPath. Whole-project access is granted
    // only by a separate confirmation, never by entering "." in the text box.
    private static let excluded: Set<String> = [
        "pad.json", "hermes_config.json", "state.enc", "settings.enc", "policy.enc", "pad_chat_token",
        "node_modules", "vendor", "secrets", "credentials", "__pycache__", "id_rsa", "id_ed25519", "keychains",
    ]
    private static let suffixes = [
        ".key", ".pem", ".p12", ".pfx", ".jks", ".keystore", ".sqlite", ".sqlite3", ".db", ".env", ".cer",
        ".crt", ".mobileprovision", ".token", ".kdbx", "credentials.json", "auth.json", "apikeys.json",
        "secrets.json", "passwords.txt", "config.toml", "config.yaml", "keychain-db",
    ]

    // POSIX paths use scalar separators even beside combining characters.
    static func parts(_ path: String) -> [String] {
        path.unicodeScalars.split(separator: "/", omittingEmptySubsequences: false).map(String.init)
    }

    static func allowed(_ path: String) -> Bool {
        guard !path.isEmpty, path.utf8.count <= 1024,
              !path.unicodeScalars.contains(where: {
                  $0 == "\\" || $0 == ":" || CharacterSet.controlCharacters.contains($0)
                      || CharacterSet.newlines.contains($0) || $0.properties.generalCategory == .format
              })
        else { return false }
        return parts(path).allSatisfy { part in
            let name = part.lowercased()
            return !name.isEmpty && part == part.trimmingCharacters(in: .whitespacesAndNewlines)
                && name.unicodeScalars.first != "." && name.unicodeScalars.first != "~"
                && !name.hasPrefix("yingtianpad-")
                && !excluded.contains(name) && !suffixes.contains(where: name.hasSuffix)
        }
    }

    // Open each directory relative to its verified parent. Never inspect the
    // contents of a link, even if a folder is replaced after opening the menu.
    private func directory(_ path: String) throws -> Int32 {
        let denied = CocoaError(.fileReadNoPermission)
        guard root.hasPrefix("/"), root != "/", !root.utf8.contains(0),
              Self.parts(root).dropFirst().allSatisfy({
                  !$0.isEmpty && $0.unicodeScalars.first != "." && !$0.lowercased().hasPrefix("yingtianpad-")
              }),
              path.isEmpty || Self.allowed(path) else { throw denied }
        let flags = O_DIRECTORY | O_RDONLY | O_CLOEXEC | O_NONBLOCK | O_NOFOLLOW_ANY
        var fd = open(root, flags)
        guard fd >= 0 else { throw denied }
        if path.isEmpty { return fd }
        for part in Self.parts(path) {
            let next = openat(fd, part, flags)
            close(fd)
            guard next >= 0 else { throw denied }
            var info = stat()
            guard fstat(next, &info) == 0, info.st_flags & UInt32(UF_HIDDEN) == 0 else {
                close(next)
                throw denied
            }
            fd = next
        }
        return fd
    }

    /// Enumerate just the selected level off the UI thread, including on large volumes.
    func list(_ path: String) async throws -> Level {
        let fd = try directory(path)
        guard let dir = fdopendir(fd) else {
            close(fd)
            throw CocoaError(.fileReadUnknown)
        }
        defer { closedir(dir) }
        var level = Level()
        var seen = 0
        while let entry = readdir(dir) {
            try Task.checkCancellation()
            seen += 1
            if seen > 8192 || level.names.count >= 256 {
                level.truncated = true
                break
            }
            let size = Int(entry.pointee.d_namlen) + 1
            let name = withUnsafePointer(to: &entry.pointee.d_name) {
                $0.withMemoryRebound(to: CChar.self, capacity: size) { String(validatingUTF8: $0) }
            }
            guard let name, Self.allowed(path.isEmpty ? name : path + "/" + name) else { continue }
            var info = stat()
            guard fstatat(fd, name, &info, AT_SYMLINK_NOFOLLOW) == 0,
                  info.st_mode & S_IFMT == S_IFDIR, info.st_flags & UInt32(UF_HIDDEN) == 0 else { continue }
            level.names.append(name)
        }
        level.names.sort { $0.localizedStandardCompare($1) == .orderedAscending }
        return level
    }

    func adding(_ paths: [String], to current: [String]) throws -> [String] {
        guard !paths.isEmpty else { return current }
        var result = current.filter { $0 != "." }
        for path in paths {
            guard !path.isEmpty else { throw CocoaError(.fileReadInvalidFileName) }
            close(try directory(path))
            if !result.contains(path) { result.append(path) }
        }
        return result
    }
}

struct DirectoryScopePicker: View {
    let root: String
    @Binding var dirs: [String]
    @State private var cursor = ""
    @State private var revision = 0
    @State private var level: DirectoryScope.Level?
    @State private var manual = ""
    @State private var error = ""
    @State private var confirmWhole = false
    private var parent: String { DirectoryScope.parts(cursor).dropLast().joined(separator: "/") }

    var body: some View {
        Group {
            HStack {
                Button { browse(parent) } label: {
                    Label("上一级", systemImage: "arrow.turn.up.left")
                }.disabled(cursor.isEmpty)
                Menu(cursor.isEmpty ? "选择子目录…" : "选择下一级…") {
                    ForEach(level?.names ?? [], id: \.self) { name in
                        Button { browse(cursor.isEmpty ? name : cursor + "/" + name) } label: {
                            Text(verbatim: name)
                        }
                    }
                }.disabled(level?.names.isEmpty != false)
                Button { browse(cursor) } label: {
                    Label("刷新目录", systemImage: "arrow.clockwise").labelStyle(.iconOnly)
                }.help("刷新当前目录")
            }
            .task(id: revision) {
                do {
                    let next = try await DirectoryScope(root: root).list(cursor)
                    if !Task.isCancelled { level = next }
                } catch {
                    if !Task.isCancelled { self.error = "无法打开目录，请检查访问权限或刷新。" }
                }
            }
            if !cursor.isEmpty {
                HStack {
                    Text(verbatim: cursor).textSelection(.enabled)
                    Spacer()
                    Button(dirs.contains(cursor) ? "已添加" : "添加此目录") { add([cursor]) }
                        .disabled(dirs.contains(cursor) || level == nil)
                }
            }
            if let level, level.truncated || level.names.isEmpty {
                Text(level.truncated ? "列表仅显示部分目录，其余可手动添加。" : "此处没有可选的下级目录。")
                    .font(.callout).foregroundStyle(.secondary)
            }
            HStack {
                TextField("手动添加", text: $manual, prompt: Text("相对路径，如 资料/采购，每行一个"), axis: .vertical)
                    .lineLimit(1...5)
                Button("添加") { add(manual.components(separatedBy: .newlines).filter { !$0.isEmpty }, fromText: true) }
                    .disabled(manual.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            if !error.isEmpty { Text(error).font(.callout).foregroundStyle(.red) }
            if dirs.contains(".") {
                Label("已选择整个项目。添加子目录后将改为仅开放所列子目录。", systemImage: "exclamationmark.triangle")
                    .foregroundStyle(.orange)
            } else {
                HStack {
                    Text(dirs.isEmpty ? "未开放文件。只用下方快捷工具可留空" : "已选 \(dirs.count) 个目录，包含其下属内容")
                        .font(.callout).foregroundStyle(.secondary)
                    Spacer()
                    Button("选择整个项目…") { confirmWhole = true }.buttonStyle(.link)
                        .confirmationDialog("改为整个项目？", isPresented: $confirmWhole, titleVisibility: .visible) {
                            Button("替换为整个项目", role: .destructive) {
                                dirs = ["."]
                                error = ""
                            }
                        } message: {
                            Text("应用后平板可读取项目根目录和所有子目录中符合条件的文件。")
                        }
                }
            }
            ForEach(Array(dirs.enumerated()), id: \.offset) { _, path in
                HStack {
                    Text(verbatim: path == "." ? "整个项目" : path).textSelection(.enabled)
                    Spacer()
                    Button("移除") { dirs.removeAll { $0 == path } }
                }
            }
        }
    }

    private func browse(_ path: String) {
        level = nil
        cursor = path
        revision += 1
        error = ""
    }

    private func add(_ paths: [String], fromText: Bool = false) {
        do {
            dirs = try DirectoryScope(root: root).adding(paths, to: dirs)
            if paths.contains(cursor) { browse(parent) }
            else { error = "" }
            if fromText { manual = "" }
        } catch {
            self.error = "未添加。请填写项目内已存在的相对子目录，避开链接、隐藏目录或受保护路径。"
        }
    }
}
